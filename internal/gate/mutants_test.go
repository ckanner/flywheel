package gate

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 把规则逐条改坏：换掉 gate.go 里的几行重新编译，再和小模型逐步对照，每一条都要对不上。
// 名字和 next_step.py 的 RULES 一样。每段原文必须正好出现一次，gate.go 改了这里就会报错，不会悄悄变成没改。
//
// letter_version 不在这里：它管的是“问题算哪一版约定，看信上写的，不看交出来的时候”，
// 规则落在读文件的那一层，由 internal/e2e 的 TestRuntimeMutants 改坏那一行来验。
var mutants = map[string][][2]string{
	"wait_means_wait": {{`if waiting || w.Session == "busy"`, `if w.Session == "busy"`}},
	"grace":           {{` || w.Session == "grace"`, ``}},
	"void_exhausted":  {{`w.Session != "busy" && l.Tries >= 2`, `false`}},
	"confirm_first":   {{`if !w.Lost {`, `if false {`}},
	"stale_letter":    {{`if l != nil && (l.State == "knocked" || l.State == "new") && (waiting`, `if false && (waiting`}},
	"todo_kept": {{"l.State = \"void\"\n\t}\n\tif s.Wait != nil",
		"l.State = \"void\"\n\t\ts.Todo = slices.DeleteFunc(s.Todo, func(i Item) bool { return slices.Contains(l.Items, i) })\n\t}\n\tif s.Wait != nil"}},
	"receipt":        {{`|| !w.received(l.ID) {`, `|| !w.received(l.ID) && l.State != "new" {`}},
	"receipt_resets": {{`l.State, l.Tries, l.Lost = "done", 0, 0`, `l.State = "done"`}},
	"tries_by_turn": {{`s.Letter.State, s.Letter.Knock = "knocked", s.num()`, "s.Letter.State, s.Letter.Knock = \"knocked\", s.num()\n\t\ts.Letter.Tries++"},
		{`if !excused && !w.received(l.ID) {`, `if false {`}},
	"lost_in_a_row":     {{`l.State, l.Turn, l.Lost = "received", turn, 0`, `l.State, l.Turn = "received", turn`}},
	"key_segment":       {{`Key{s.Segment, `, `Key{0, `}},
	"pause_stops_check": {{`s.Paused, s.Check = true, nil`, `s.Paused = true`}},
	"revive":            {{"Restart() {\n", "Restart() {\n\tif true {\n\t\treturn\n\t}\n"}},
	"withdraw_own": {{"withdraw(p string) {\n\ts.drop(p)\n", "withdraw(p string, w Seen) {\n\ts.drop(p)\n\ts.Last = &Result{s.key(w), \"pass\", []string{}, []string{}, false}\n\tif true {\n\t\treturn\n\t}\n"},
		{"} else {\n\t\t\ts.withdraw(a.Arg)", "} else {\n\t\t\ts.withdraw(a.Arg, w)"}, {"if how == \"dev\" {\n\t\t\ts.withdraw(a.Arg)", "if how == \"dev\" {\n\t\t\ts.withdraw(a.Arg, w)"}},
	"kept_asks":         {{`s.Wait = &Wait{Kind: "dispute", ID: s.num(), Arg: a.Arg}`, ``}},
	"same_fail":         {{`return b.Checks != nil && len(minus(b.Checks, r.Fails)) == 0`, `return false`}},
	"no_close":          {{`len(b.Left) > 0 && len(gone) == 0 || `, ``}},
	"recur":             {{` || len(minus(b.Closed, r.Open)) < len(b.Closed)`, ``}},
	"upgrade_remembers": {{"s.Upgraded = true\n\t\ts.fresh()", "s.Upgraded = true\n\t\ts.fresh()\n\t\ts.Base = emptyBase()"}},
	"one_upgrade":       {{`if s.Upgraded {`, `if false {`}},
	"carry_open":        {{"s.Upgraded = true\n\t\ts.fresh()", "s.Upgraded = true\n\t\ts.Launch++"}},
	"page_bound": {{`s.Wait.Kind == "deliver" && *s.Wait.Key != k {`, `s.Wait.Kind == "deliver" && false {`},
		{` && *s.Wait.Key == s.key(w)`, ``}},
	"page_number":     {{`s.accepts(page, "deliver")`, `s.Wait != nil && s.accepts(s.Wait.ID, "deliver")`}},
	"ack_needed":      {{`if k == nil || *k != s.key(w) {`, `if false && k == nil {`}},
	"ack_bound":       {{`if k == nil || *k != s.key(w) {`, `if k == nil {`}},
	"question_number": {{`if !s.accepts(question, "question") {`, `if s.Wait == nil || !s.accepts(s.Wait.ID, "question") {`}},
	"decision_number": {{`if !s.accepts(question, "stuck") && !s.accepts(question, "dispute") {`, `if s.Wait == nil || !s.accepts(s.Wait.ID, "stuck") && !s.accepts(s.Wait.ID, "dispute") {`}},
	"contract_clears": {{`if q.Contract != s.Contract {`, `if false {`}, {`s.Ruled, s.Wait = []string{}, nil`, `s.Ruled = []string{}`},
		{`s.add(Item{"answer"`, "s.Wait = nil\n\ts.add(Item{\"answer\""}},
	"dropped_gone":    {{"for _, p := range dropped {\n\t\ts.drop(p)", "for _, p := range dropped {\n\t\t_ = p"}},
	"user_resets":     {{"reset() {\n", "reset() {\n\tif true {\n\t\treturn\n\t}\n"}},
	"quota_apart":     {{"{ s.Quota, s.Check = true, nil }", "{\n\ts.Quota = s.Quota || s.Wait == nil && !s.Paused\n\tif s.Quota {\n\t\ts.Check = nil\n\t}\n}"}},
	"dispute_checked": {{`d.Contract != s.Contract || !slices.Contains(s.Open, d.Issue) || `, ``}},
	"turn_id":         {{` && l.Turn == turn`, ``}},
	"knock_code":      {{`!slices.Contains(l.Knocks, knock) || `, ``}},
	"attempt_id":      {{`c != nil && c.N == n`, `c != nil`}},
	"appeal_new_id":   {{`s.Wait = &Wait{Kind: "appeal", ID: s.num(), Arg: a.Arg}`, ``}},
	"latest_only": {{`func emptyBase()`, "var old = map[*State]map[Key]*Result{}\nvar oldLock sync.Mutex\n\nfunc (s *State) results() map[Key]*Result {\n\toldLock.Lock()\n\tdefer oldLock.Unlock()\n\tif old[s] == nil {\n\t\told[s] = map[Key]*Result{}\n\t}\n\treturn old[s]\n}\n\nfunc emptyBase()"},
		{`"strconv"`, "\"strconv\"\n\t\"sync\""},
		{"r := s.Last\n\tif r == nil || r.Key != k {", "r := s.results()[k]\n\tif r == nil {"},
		{`s.Last = &Result{c.Key, stage, union(nil, fails), union(nil, open), false}`, "s.Last = &Result{c.Key, stage, union(nil, fails), union(nil, open), false}\n\t\ts.results()[c.Key] = s.Last"}},
	"old_check_stops": {{`if s.Check != nil && s.Check.Key != k {`, `if false {`}},
	"told_once":       {{`s.tell(union(r.Fails, r.Open))`, `s.tell(union(s.Fails, s.Open))`}},
	"pass_counts":     {{`s.Base = Base{nil, []string{}, union(s.Base.Left, s.Base.Closed)}`, ``}},
	"ruling_told":     {{`if slices.Contains(s.Ruled, p) {`, `if false {`}},
	"ruled_once":      {{` || slices.Contains(s.Ruled, d.Issue)`, ``}},
	"ruling_expires":  {{"s.Ruled, s.Wait = []string{}, nil\n\ts.retag()", `s.Wait = nil`}},
	"ruling_closes": {{`s.Ruled = slices.DeleteFunc(s.Ruled, func(p string) bool { return !slices.Contains(s.Open, p) })`, ``},
		{`s.Open, s.Fails, s.Ruled = []string{}, []string{}, []string{}`, `s.Open, s.Fails = []string{}, []string{}`}},
	"receipt_by_id": {{`return i == j || i.issue() && j.issue() && i.ID == j.ID`, `return i == j`}},
	// 第一轮返工加的五条
	"late_ok": {{`(l.State != "knocked" && l.State != "new")`, `l.State != "knocked"`}, {`!slices.Contains(l.Knocks, knock) || `, `knock != l.Knock || `},
		{`if !slices.Contains(l.Used, l.Knock) {`, `if false {`}},
	"void_new":          {{`(l.State == "knocked" || l.State == "new") && (waiting`, `l.State == "knocked" && (waiting`}},
	"turn_once":         {{` || slices.Contains(l.Turns, turn)`, ``}},
	"wait_sticks":       {{"s.readReceipt(w)\n\tl, k :=", "if s.Wait != nil && s.Wait.Kind == \"question\" {\n\t\ts.Wait = nil\n\t}\n\ts.readReceipt(w)\n\tl, k :="}},
	"quota_stops_check": {{`s.Quota, s.Check = true, nil`, `s.Quota = true`}},
}

func TestMutants(t *testing.T) {
	model, err := os.ReadFile("testdata/next_step.py")
	if err != nil {
		t.Fatal(err)
	}
	rules := strings.Fields(regexp.MustCompile(`(?s)RULES = """(.*?)"""`).FindStringSubmatch(string(model))[1])
	for _, r := range rules {
		if mutants[r] == nil && r != "letter_version" {
			t.Errorf("规则 %s 没有对应的改法", r)
		}
	}
	if len(rules) != len(mutants)+1 {
		t.Fatalf("小模型有 %d 条规则，这里改坏 %d 条", len(rules), len(mutants))
	}
	source, err := os.ReadFile("gate.go")
	if err != nil {
		t.Fatal(err)
	}
	broken := map[string]string{}
	for rule, edits := range mutants {
		text := string(source)
		for _, e := range edits {
			if n := strings.Count(text, e[0]); n != 1 {
				t.Errorf("%s：原文出现 %d 次，要正好一次：%s", rule, n, e[0])
			}
			text = strings.Replace(text, e[0], e[1], 1)
		}
		broken[rule] = text
	}
	if t.Failed() {
		return
	}
	if os.Getenv("FW_MUTANTS") == "" {
		t.Skip("只核对了改法还对得上原文，没有真的逐条改坏再跑。要跑：FW_MUTANTS=1")
	}
	run := func(text string, n string) (string, error) {
		dir := t.TempDir()
		file, overlay := filepath.Join(dir, "gate.go"), filepath.Join(dir, "overlay.json")
		here, _ := filepath.Abs("gate.go")
		list, _ := json.Marshal(map[string]any{"Replace": map[string]string{here: file}})
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			return "", err
		}
		if err := os.WriteFile(overlay, list, 0o600); err != nil {
			return "", err
		}
		c := exec.Command("go", "test", "-overlay", overlay, "-count=1", "-run", "^TestLockstep$", ".")
		c.Env = append(os.Environ(), "FW_CHOICE=1", "FW_LOCKSTEP="+n, "FW_MUTANTS=")
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if out, err := run(string(source), "6000"); err != nil {
		t.Fatalf("没改的都过不了，下面不用看了：%v\n%s", err, out)
	}
	caught := 0
	for _, rule := range rules {
		if mutants[rule] == nil {
			continue
		}
		out, err := run(broken[rule], "60000")
		switch {
		case err == nil:
			t.Errorf("没抓到 %s", rule)
		case !strings.Contains(out, "种子 ") || !strings.Contains(out, "小模型："):
			t.Errorf("%s 没跑起来，不算抓到：\n%s", rule, out)
		default:
			caught++
			t.Logf("抓到了 %s", rule)
		}
	}
	t.Logf("改坏 %d 条，抓到 %d 条", len(mutants), caught)
}
