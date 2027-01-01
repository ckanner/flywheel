package e2e

import (
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 落点：fw 每往盘上写一次、每往外做一件事之前，都报一个名字。先走一遍没人捣乱的，数清有几个；
// 再一个一个来：走到第 n 个就强杀自己，看最后的结果和没断过的是不是一样。

type point struct {
	role, inst, pid, name string
	place                 string // 动作名、从哪几行走到这里、裁判最近记下的是哪种事，见 internal/task/fault.go
}

// points 读没人捣乱那一遍的落点。记录有一点不对就不算：少了一行、半行，计划就悄悄变小，后面照样对得平。
// 半行、编号没定下来的、同一个编号是两个进程的，都报错；记录自己出过的错也报。
// 每个进程走到第几步另有一份（steps.log，每次都记在落点那一行后面，被杀也只会少记、不会多记）：
// 末尾几行没了、整个进程的都没了，和它对得出来。先读它，再读落点：读的时候还有进程在走，也不冤枉。
func points(home string) (all []point, err error) {
	if e := read(home + "/fault-errors"); e != "" {
		return nil, fmt.Errorf("记落点时出过错：%s", e)
	}
	steps := map[string]int{}
	for line := range strings.Lines(read(home + "/steps.log")) {
		inst, n, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if steps[inst], err = strconv.Atoi(n); err != nil {
			return nil, fmt.Errorf("步数那一份读不懂：%q", line)
		}
	}
	text := read(home + "/writes.log")
	if text != "" && !strings.HasSuffix(text, "\n") {
		return nil, fmt.Errorf("落点记录最后一行没写完：%q", text[strings.LastIndex(text, "\n")+1:])
	}
	pids, last := map[string]string{}, map[string]int{}
	for i, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if text == "" {
			break
		}
		f := strings.SplitN(line, " ", 5)
		if len(f) != 5 || f[4] == "" {
			return nil, fmt.Errorf("落点记录第 %d 行不完整：%q", i+1, line)
		}
		if !instName.MatchString(f[1]) {
			return nil, fmt.Errorf("落点记录第 %d 行的实例号没定下来：%q", i+1, line)
		}
		pid, seq, _ := strings.Cut(f[2], "/")
		if was, ok := pids[f[1]]; ok && was != pid {
			return nil, fmt.Errorf("实例 %s 是两个进程（%s、%s）", f[1], was, pid)
		}
		pids[f[1]] = pid
		if last[f[1]]++; seq != strconv.Itoa(last[f[1]]) { // 整行没了，别处看不出来：计划只是悄悄变小
			return nil, fmt.Errorf("落点记录第 %d 行是实例 %s 的第 %s 步，前面只有 %d 步：少了几行", i+1, f[1], seq, last[f[1]]-1)
		}
		all = append(all, point{f[0], f[1], pid, f[3], f[4]})
	}
	for inst, n := range last {
		if steps[inst] < n-1 { // 刚记完落点、还没记步数就被杀，差一步是正常的
			return nil, fmt.Errorf("实例 %s 记了 %d 步，步数那一份只到 %d：不能拿它核对有没有少", inst, n, steps[inst])
		}
	}
	for _, inst := range slices.Sorted(maps.Keys(steps)) {
		if last[inst] < steps[inst] {
			return nil, fmt.Errorf("实例 %s 走到过第 %d 步，落点记录里只有 %d 步：末尾少了，或者整个没了", inst, steps[inst], last[inst])
		}
	}
	return all, nil
}

// lasting 是每种进程走过的落点数。看几眼、有没有人来问每遍都不一样的那些不算。
func lasting(all []point) map[string]int {
	count := map[string]int{}
	for _, p := range all {
		if kind, _, _ := strings.Cut(p.inst, "#"); !p.polling() {
			count[kind]++
		}
	}
	return count
}

// instName 是“角色:做什么#第几个”，编号是数字。
var instName = regexp.MustCompile(`^[\w:-]+#[1-9][0-9]*$`)

// byInstance 是每个进程实例依次经过的落点。实例是“角色:做什么#第几个”，见 internal/task/fault.go。
func byInstance(all []point) map[string][]point {
	by := map[string][]point{}
	for _, p := range all {
		by[p.inst] = append(by[p.inst], p)
	}
	return by
}

// shrunk 拿这一遍和上回记下的数比：少了的都说出来；少掉一成以上，或者有一种进程整个不见了，bad 是真。
// 上回的数在 testdata/steps.json，一条路、一扇门、开不开 Rex 各一行。程序真的改少了，看过再把那一行换成新的。
func shrunk(last, now map[string]int) (say []string, bad bool) {
	for _, kind := range slices.Sorted(maps.Keys(last)) {
		if was, n := last[kind], now[kind]; n < was {
			say = append(say, fmt.Sprintf("%s 上回 %d 个、这回 %d 个", kind, was, n))
			// 挂着等的钩子，每一个醒来先走、还是先被下一个顶掉，差一两步，同一份程序几遍就不一样；它让到四分之一
			floor := was * 90
			if kind == "hook:wait" {
				floor = was * 75
			}
			bad = bad || n*100 < floor
		}
	}
	return say, bad
}

// notShrunk 核没断过的那一遍走到的落点没有比上回少：少了，计划就悄悄变小，后面照样对得平、全绿。
func notShrunk(t *testing.T, door string, long bool, all []point) {
	t.Helper()
	road := "平常路"
	if long {
		road = "长路"
	}
	key, now := fmt.Sprintf("%s %s %s", host(), road, door), lasting(all)
	b, _ := json.Marshal(now)
	line := fmt.Sprintf("  %q: %s", key, b)
	var last map[string]map[string]int
	if err := json.Unmarshal([]byte(read("testdata/steps.json")), &last); err != nil {
		t.Fatal(err)
	}
	if last[key] == nil {
		t.Errorf("%s 上回的数还没记过，没有东西可比，这一遍不算。看过没少，把这一行抄进 testdata/steps.json：%s", key, line)
		return
	}
	say, bad := shrunk(last[key], now)
	if len(say) > 0 {
		t.Logf("和上回对不上，%s 没断过的那一遍落点少了：%s。这一遍是：%s", key, strings.Join(say, "；"), line)
	}
	if bad {
		t.Fatalf("%s 没断过的那一遍，落点比上回少太多，照它排的计划不能算数。是程序改少了，看过再换 testdata/steps.json 里那一行", key)
	}
}

var refs sync.Map // 门、host、哪条路 → 没断过的那一遍

type ref struct {
	once     sync.Once
	all      []point
	happened string // 该发生的事
}

func reference(t *testing.T, door, host string, long bool) *ref {
	t.Helper()
	v, _ := refs.LoadOrStore(fmt.Sprint(door, host, long), new(ref))
	r := v.(*ref)
	r.once.Do(func() {
		l := newLab(t, door, host)
		l.write(l.home+"/writes.log", "")
		l.way(long)
		l.persist(long)
		var err error
		if r.all, err = points(l.home); err != nil { // 要在 settled 之前数：它自己还要按一次停止，强杀的那几遍走不到那里
			l.fail("没断过的那一遍，落点记录不可信：%v", err)
		}
		l.settled()
		l.verify(expect{})
		r.happened = l.happened()
		// 只单跑中断时也能留下本轮的完整参照。同一条路只由录制者写一次。
		r.export(t, door, long)
	})
	if len(r.all) == 0 {
		t.Fatal("没断过的那一遍没走完，数不出落点")
	}
	return r
}

// happened 是该发生的事，按种类数：办了哪些事、提了几个问题、申诉了几次、你做了哪些动作。
// 断过再接上，这些一件不能多、一件不能少。重跑的检查、重送的信不算：那是怎么做到的，不是做到了什么。
func (l *lab) happened() string {
	count := map[string]int{}
	for _, e := range l.log() {
		switch e.Ev {
		case "did":
			for _, i := range e.Items {
				kind, id, _ := strings.Cut(i, " ")
				if kind == "answer" || kind == "word" || kind == "rework" { // 编号是现发的
					id = ""
				}
				count["办 "+kind+" "+id]++
			}
		case "asked", "disputed":
			count[e.Ev]++
		case "user":
			count["你 "+strings.Fields(e.What)[0]]++
		}
	}
	var lines []string
	for _, k := range slices.Sorted(maps.Keys(count)) {
		lines = append(lines, fmt.Sprintf("%s×%d", k, count[k]))
	}
	return strings.Join(lines, "，")
}

// arm 上好一次强杀：这种角色的进程走到第 n 个落点。name 非空，只数叫这个名字的。
// who 是 parent，杀的是起它的那个。
func (l *lab) arm(role, name string, n int, who ...string) {
	l.Helper()
	l.write(l.home+"/writes.log", "")
	l.write(l.home+"/kill.json", fmt.Sprintf(`{"role": %q, "name": %q, "n": %d, "who": %q}`, role, name, n, strings.Join(who, "")))
}

// armAfter 同上，从这个进程走过叫 after 的那一步以后数起，杀在之后第 n 步。
func (l *lab) armAfter(role, after string, n int) {
	l.Helper()
	l.write(l.home+"/writes.log", "")
	l.write(l.home+"/kill.json", fmt.Sprintf(`{"role": %q, "after": %q, "n": %d}`, role, after, n))
}

// aim 是瞄准哪一个落点，字段照 internal/task/fault.go。
type aim struct {
	Anchor, Place string
	Times, N      int
	Loose, Stack  bool
	span
}

// span 是只在哪一段里数：裁判记下过 Since 这种事以后（空的从头数），记下过 Until 以前（空的数到底）。
type span struct{ Since, Until string }

// cut 把没断过的那一遍也只留下这一段，号跟着减。要杀的那一个不在这一段里，说不成。
func (s span) cut(steps []point, n int) ([]point, int, bool) {
	at := func(kind string) int {
		if i := slices.IndexFunc(steps, func(p point) bool { return strings.HasSuffix(p.place, "<"+kind) }); i >= 0 {
			return i
		}
		return len(steps)
	}
	if s.Until != "" && n > at(s.Until) {
		return nil, 0, false
	}
	if s.Since != "" {
		from := at(s.Since)
		return steps[from:], n - from, n > from
	}
	return steps, n, true
}

// codeOf 是位置里动作和代码行的那一段，和 fault.go 的 Code 一致：裁判的位置最后挂着最近记下的是哪种事，去掉它。
func codeOf(inst, place string) string {
	if !strings.HasPrefix(inst, "judge#") || !strings.Contains(place, "<") {
		return place
	}
	return place[:strings.LastIndex(place, "<")]
}

// polling 是只看不写、早晚和次数都不定的那些，和 fault.go 里的 Polling 一致：列工作树里的文件、列会话、列格子，
// 还有记 healthy 的那几步，和问“在不在”、答话的那几步（probe.go）。写索引、写树、取副本、关格都是真的动作，按原位置杀。
func (p point) probing() bool { return strings.Contains(p.place, "<probe.go:") }

func (p point) treeCommand() bool {
	return strings.Contains(p.place, "<tree.go:") && (p.name == "git" || p.name == "query" || p.name == "query-go")
}

func (p point) polling() bool {
	switch p.name {
	case "git":
		return strings.Contains(p.place, "<ls-files<")
	case "rex-ls":
		return true
	case "rex-block":
		return strings.HasPrefix(p.place, "rex-block<rex.go:90<rex.go:105<")
	}
	return strings.HasSuffix(p.place, "<healthy") || p.probing()
}

// aimAt 说清第 n 个落点在哪：它前面最近的那个不是“看一眼”的动作是路标（第几次走过它），
// 路标以后第几次到这个位置。
func aimAt(steps []point, n int) (a aim) {
	p := steps[n-1]
	a.Place, a.N = p.place, 1
	i := n - 2
	for ; i >= 0 && steps[i].polling(); i-- {
		if steps[i].place == p.place {
			a.N++
		}
	}
	if i < 0 {
		return a
	}
	a.Anchor = steps[i].place
	for _, q := range steps[:i+1] {
		if q.place == a.Anchor {
			a.Times++
		}
	}
	return a
}

// loose 是同一个位置的第几次，不管前面是哪个路标。事情先后差一点（记录和钩子谁先到），路标就对不上，位置还是那个位置。
func loose(steps []point, n int) aim {
	a := aim{Place: steps[n-1].place, Loose: true}
	for _, q := range steps[:n] {
		if q.place == a.Place {
			a.N++
		}
	}
	return a
}

// armInstance 上好一次强杀：这一个进程实例走到瞄准的那个落点。
func (l *lab) armInstance(inst string, a aim) {
	l.Helper()
	l.write(l.home+"/writes.log", "")
	b, err := json.Marshal(map[string]any{"inst": inst, "aim": a})
	l.ok(err)
	l.write(l.home+"/kill.json", string(b))
}

func (l *lab) killed() bool { _, err := os.Stat(l.home + "/killed"); return err == nil }

// victim 是杀的是谁、杀在哪一步上。
type victim struct {
	Pid               int
	Born              int64
	Inst, Name, Place string
}

func (l *lab) victim() (k victim) {
	json.Unmarshal([]byte(read(l.home+"/killed")), &k)
	return k
}

func (l *lab) wasKilled() {
	l.Helper()
	if !l.killed() {
		l.Fatal("没有杀到，这次不算")
	}
	k := l.victim()
	if k.Pid <= 0 || k.Born == 0 { // 这张记录有就是完整的
		l.fail("杀的是谁没记全：%q", read(l.home+"/killed"))
	}
	l.poll("被杀的那个真的死了", func() bool { return born(k.Pid) != k.Born }) // 在外面确认，不信它自己说的
}

// persist 像一个有耐心的你：动作没成就再按一次，飞轮没了就找回来。直到交付、合并。
// long 是长的那条路：答题、裁定、改约定、返工、点头都要你来。
func (l *lab) persist(long bool) {
	l.Helper()
	l.persistWithDelay(long, replyTiming{})
}

// 上一轮按合并、等答复可能跨过期限。到期只再看一眼现状，不能再找回、再投信。
// Done 只是停止轮询的条件，随后仍要核对合并答复、流水和实际结果。
func observeMerge(expired bool, nudge func(), read func() (status, bool)) (status, bool, error) {
	if !expired {
		nudge()
	}
	s, ok := read()
	if expired && (!ok || !s.Gate.Done) {
		return s, ok, fmt.Errorf("没能自己接上、走到合并")
	}
	return s, ok, nil
}

type replyTiming struct {
	delivery, question, dispute time.Duration
	scan                        string
}

func (l *lab) persistWithDelay(long bool, timing replyTiming) {
	l.Helper()
	spec := l.dir + "/spec.json"
	l.writeSpec(spec)
	l.ctl("open", spec)
	var gone time.Time
	nudge := func() {
		if !l.noRun() {
			gone = time.Time{}
			return
		}
		if gone.IsZero() {
			gone = time.Now()
		}
		if time.Since(gone) < 700*time.Millisecond {
			return
		}
		gone = time.Time{}
		if code, _ := l.ctl("find"); code != 0 {
			l.ctl("open", spec)
		}
	}
	told, acked, refused := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var merges []pressed                       // 每一次按合并
	once := func(key string, args ...string) { // 按几次都行，账上只记一件
		l.ctl(args...)
		if !told[key] {
			told[key] = true
			l.user(args...)
		}
	}
	for end := time.Now().Add(90 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		s, ok, err := observeMerge(time.Now().After(end), nudge, l.tryState)
		if err != nil {
			l.fail("%v", err)
		}
		if !ok { // 开一件事那一步被杀了，可能还没有现状：接着推，不算失败
			continue
		}
		if s.Gate.Done {
			if timing.delivery > 0 && !l.killed() {
				time.Sleep(timing.delivery)
			}
			break
		}
		id := ""
		if s.Gate.Wait != nil {
			id = strconv.Itoa(s.Gate.Wait.ID)
		}
		switch s.wait() {
		case "question":
			if timing.question > 0 && !told["answer "+id] && !l.killed() {
				time.Sleep(timing.question)
			}
			if timing.scan != "" && !told["answer "+id] {
				l.waitForQuestionScan(timing.scan)
			}
			once("answer "+id, "answer", id, "1")
		case "dispute":
			if timing.dispute > 0 && !told["decide "+id] && !l.killed() {
				time.Sleep(timing.dispute)
			}
			once("decide "+id, "decide", id, "review")
		case "stuck":
			if s.Gate.Wait.Arg != "nodoor" {
				l.fail("卡住了：%s", s.Gate.Wait.Arg)
			}
			// 杀的是挂着等的那个钩子，门就没了：照方案停下来请你说一句话，你说了、让它接着来
			if !told["在 "+id] {
				l.say(rule{"text": "在"})
			}
			once("在 "+id, "decide", id, "keep", "再敲")
		case "deliver":
			if timing.delivery > 0 && !told["seen "+id] && !l.killed() {
				told["seen "+id] = true
				time.Sleep(timing.delivery)
			}
			// 办过哪几件返工，看假客户端自己的账，不问裁判
			var reworked []string
			changed := false
			for _, e := range l.log() {
				for _, i := range e.Items {
					if rid, ok := strings.CutPrefix(i, "rework "); ok && e.Ev == "did" {
						reworked = append(reworked, rid)
					}
					changed = changed || e.Ev == "did" && strings.HasPrefix(i, "contract ")
				}
			}
			switch {
			case long && !changed:
				once("contract", "contract", strconv.Itoa(s.Gate.Contract+1), "多一条")
			case long && len(reworked) == 0:
				once("rework", "rework", id, "再大一点")
			default:
				for _, rid := range reworked {
					if acked[id+" "+rid] {
						continue
					}
					// 没点头就按合并，要被挡住。按的那一下也可能正好被杀，那就没有答复，再按
					if !refused[rid] {
						code, out := l.ctl("merge", id)
						if code == 0 {
							l.fail("返工 %s 办完了还没点头，合并就收下了：%s", rid, out)
						}
						refused[rid] = mergeRefused(code, out)
					}
					if !refused[rid] {
						break
					}
					if code, _ := l.ctl("ack", id, rid); code == 0 {
						acked[id+" "+rid] = true
						if !told["ack "+rid] {
							told["ack "+rid] = true
							l.user("ack", id, rid)
						}
					}
				}
				if !slices.ContainsFunc(reworked, func(rid string) bool { return !acked[id+" "+rid] }) {
					p := pressed{page: id, before: l.mergesTaken("")}
					p.code, _ = l.ctl("merge", id)
					merges = append(merges, p)
				}
			}
		}
	}
	for i := range merges { // 断在半路的那几下，看它按出去以后流水里有没有新收下一条合并这一页的
		for name := range l.mergesTaken(merges[i].page) {
			if !merges[i].before[name] {
				merges[i].taken = append(merges[i].taken, name)
			}
		}
	}
	if !mergeAnswered(merges) { // 记进你的账的，只能是真的按出去、收下了的那一下
		l.fail("裁判说做完了，可按合并的那几下没有一下答复成了，流水里也没有一下收下了：%+v", merges)
	}
	l.user("merge")
	for range 2 { // 停了以后又按一次停止：会再叫起一个裁判来回话，那一段也要数进落点、也要杀
		for try := 1; ; try++ { // 每一轮都要真的答复一次“停了”。按的那一下可能正好被杀，再按
			code, out := l.ctl("stop")
			if code == 0 {
				break
			}
			if try == 3 {
				l.fail("按了三次停止都没有收到答复，最后一次退出 %d：%s", code, out)
			}
		}
		l.poll("飞轮退了", l.noRun) // 回完话以后还有几步收尾，也在数里
	}
}

// mergeRefused 是这一下合并被挡住，是因为“还没点头”：裁判明确说没收下。
// 退出 4 也可能是交付页这会儿不可用（会话没空闲、窗格不在），那一下什么也没证明。
func mergeRefused(code int, out string) bool {
	return code == 4 && strings.Contains(out, "未收下")
}

// pressed 是按了一次合并：按的哪一页、退出码；按之前流水里已经有哪几条收下的合并，按了以后新有的是哪几条。
type pressed struct {
	page   string
	code   int
	before map[string]bool
	taken  []string
}

// mergeAnswered 是按合并的那几下里有没有一下真的成了：答复成功的；或者没等到答复（按的那一下被杀了、裁判没来得及回话），
// 可流水里有这一下按出去以后才收下的那一条。还没投进收件夹就被杀的，流水里没有它：裁判再怎么说做完了，也不替你记这一笔。
func mergeAnswered(all []pressed) bool {
	return slices.ContainsFunc(all, func(p pressed) bool { return p.code == 0 || p.code != 4 && len(p.taken) > 0 })
}

// mergesTaken 是流水里收下了的合并，按那条请求自己的文件名认；page 非空，只要合并这一页的。
func (l *lab) mergesTaken(page string) map[string]bool {
	return mergesTaken(read(l.home+"/tasks/"+l.task+"/events.jsonl"), page)
}

func mergesTaken(events, page string) map[string]bool {
	taken := map[string]bool{}
	for line := range strings.Lines(events) {
		var e struct {
			Kind string
			Data struct {
				ID, Refusal string
				Message     struct{ Args []string }
			}
		}
		if json.Unmarshal([]byte(line), &e) == nil && e.Kind == "ctl.merge" && e.Data.ID != "" && e.Data.Refusal == "" && (page == "" || slices.Equal(e.Data.Message.Args, []string{page})) {
			taken[e.Data.ID] = true
		}
	}
	return taken
}

// longWay 把会往盘上写东西的事都走一遍。
func (l *lab) longWay() {
	l.book("turn", rule{"when": "contract", "code": "丙"}, rule{"when": "rework", "code": "丁"}, rule{"when": "start 1", "times": 1, "do": "question"},
		rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "dispute", "issue": "意见1"}, rule{"when": "意见1", "code": "乙"})
	l.book("check", rule{"when": "丙|", "times": 1, "child": true})
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
	l.book("appeal", rule{"kept": true})
}

// 逐点强杀要几个钟头，计划有没有悄悄变小，不用等它：没断过的那几遍先走一回。
func TestReferenceIsNotSmaller(t *testing.T) {
	for _, long := range []bool{false, true} {
		for _, door := range []string{"claude", "codex"} {
			t.Run(fmt.Sprintf("%s/长路=%v", door, long), func(t *testing.T) {
				t.Parallel()
				r := reference(t, door, host(), long)
				notShrunk(t, door, long, r.all)
			})
		}
	}
}

// 每两次写文件之间杀一次。
func TestKillEverywhere(t *testing.T) { killAll(t, false, 9, "乙") }

// 长的那条路也杀一遍：答题、申诉、裁定、改约定、返工、点头，每一步的写盘都在里面。
func TestKillLongWay(t *testing.T) { killAll(t, true, 31, "丁") }

func killAll(t *testing.T, long bool, step int, final string) {
	t.Parallel()
	if os.Getenv("FW_KILL_ALL") != "" {
		step = 1
	}
	if n, err := strconv.Atoi(os.Getenv("FW_KILL_STEP")); err == nil && n > 0 { // 每 n 个落点杀一个
		step = n
	}
	if bad := listProblems(unreached); len(bad) > 0 { // 名单不对，后面放过的都不算数：不用等跑几个钟头才知道
		t.Fatalf("放过的名单不对：%s", strings.Join(bad, "；"))
	}
	for _, door := range []string{"claude", "codex"} {
		ref := killBaseline(t, door, long)
		notShrunk(t, door, long, ref.all)
		insts := byInstance(ref.all)
		if wide := listWidth(insts); len(wide) > 0 {
			t.Fatalf("放过的名单不对：%s", strings.Join(wide, "；"))
		}
		var plan, probes []target
		seen, left := map[string]int{}, 0
		short := map[string]bool{} // 短的那条路上问过、答过的每一处代码
		if long {
			for inst, steps := range byInstance(killBaseline(t, door, false).all) {
				for _, p := range steps {
					if p.probing() {
						short[strings.SplitN(inst, "#", 2)[0]+" "+codeOf(inst, p.place)] = true
					}
				}
			}
		}
		for _, inst := range slices.Sorted(maps.Keys(insts)) {
			for n, p := range insts[inst] {
				// 问在不在、答话的次数跟着测试自己看现状的次数变，每遍都不一样：每种进程的每一处代码只留头一次，单独排，都杀。
				// 长的那条路只排短的那条没走过的：短的已经一处一处杀过了。
				if p.probing() {
					key := strings.SplitN(inst, "#", 2)[0] + " " + codeOf(inst, p.place)
					if seen[key]++; seen[key] == 1 && !short[key] {
						probes = append(probes, target{inst, n + 1})
					} else {
						left++
					}
					continue
				}
				plan = append(plan, target{inst, n + 1})
			}
		}
		whole := len(probes) + (len(plan)+step-1)/step // 该杀几次，排之前就定了
		t.Run(door, func(t *testing.T) {
			part := batch(t, door, long, ref, whole, step)
			whole := part.size()
			var mu sync.Mutex
			planned, exact, earlier := 0, 0, 0
			var targets, missed, loosened, first []string // 杀得不准的，一个一行：要杀的和真杀的各是哪种局面
			var spared []sparedPoint
			t.Cleanup(func() {
				part.write(t, targets, len(missed), len(spared))
				slices.Sort(missed)
				for _, line := range spareReport(door, spared) { // 单独几行，一行一个：交卷时要看的就是这几行
					t.Log(line)
				}
				if n := len(spareCodes(spared)); n > maxUnreached {
					t.Errorf("放过的落点有 %d 处代码，最多 %d 处", n, maxUnreached)
				}
				for what, lines := range map[string][]string{"不看前一步是什么、按这个位置第几次杀的（算杀到）": loosened, "这一处代码头一次走到就杀的（不算杀到，照没走到办）": first} {
					slices.Sort(lines)
					for i, line := range lines {
						t.Logf("%s（%s）%d/%d：%s", what, door, i+1, len(lines), line)
					}
				}
				t.Logf("%s：%d 个进程实例、%d 个落点，计划杀 %d 次（每 %d 个杀一个，另加问在不在的 %d 次，同一处再来的 %d 次不排）。每次都核对过是同一个实例、同一个动作、同一处代码：杀在原位置 %d 次；同一段等待里取了靠前的一眼 %d 次；不看前一步是什么、按这个位置第几次 %d 次；没走到、在名单上、放过的 %d 个（上面一行一个）；没走到、也不能放过的 %d 个：%s",
					door, len(insts), len(plan)+len(probes)+left, planned, step, len(probes), left, exact, earlier, len(loosened), len(spared), len(missed), strings.Join(missed, "、"))
				if pick := flag.Lookup("test.run").Value.String(); planned != whole && strings.Count(pick, "/") < 2 && !t.Failed() {
					t.Errorf("该杀 %d 次，真去杀的只有 %d 次", whole, planned)
				}
				if planned != exact+earlier+len(loosened)+len(missed)+len(spared) && !t.Failed() {
					t.Errorf("对不上：计划 %d，原位置 %d，靠前 %d，放宽 %d，没走到 %d，放过 %d", planned, exact, earlier, len(loosened), len(missed), len(spared))
				}
				if len(missed) > 0 && !t.Failed() {
					t.Errorf("有 %d 个落点十二遍都没走到，计划和杀到的对不上", len(missed))
				}
			})
			var picked []target
			for i := 0; i < len(plan); i += step {
				picked = append(picked, plan[i])
			}
			for i, p := range append(picked, probes...) {
				if !part.includes(i) {
					continue
				}
				steps := insts[p.inst]
				name := steps[p.n-1].name
				t.Run(fmt.Sprintf("%s-%d-%s", p.inst, p.n, strings.ReplaceAll(name, "/", "_")), func(t *testing.T) {
					mu.Lock()
					planned++ // 真跑到这一项才算进计划：用 -run 只挑几项时，汇总照样对得上
					mu.Unlock()
					t.Parallel()
					how, hit := killOne(t, door, steps, p.inst, p.n, func(l *lab) { l.way(long) }, long, final, ref.happened, false, span{})
					what, by := fmt.Sprintf("%s 第 %d 步 %s", p.inst, p.n, steps[p.n-1].place), "" // 不从计划里减：按实例列出来，写进汇总
					if how == "" || how == "first" {
						t.Logf("十二遍都没走到 %s 的第 %d 个落点（%s），目标 %s，其他位置 %s", p.inst, p.n, name, steps[p.n-1].place, hit)
						by = sparedBy(t, door, p.inst, steps[p.n-1].place)
					}
					mu.Lock()
					defer mu.Unlock()
					// Count a target only after its interruption and recovery
					// assertions return, not when the subtest is scheduled.
					targets = append(targets, fmt.Sprintf("%s/%d", p.inst, p.n))
					switch how {
					case "loosened":
						loosened = append(loosened, what+"，真杀的是 "+hit)
					case "earlier":
						earlier++
					case "exact":
						exact++
					default:
						if how == "first" {
							first = append(first, what+"，真杀的是 "+hit)
						}
						if by != "" { // 在名单上（arranged_test.go 的 unreached）：放过，照样列出来
							spared = append(spared, sparedPoint{p.inst, p.n, roundAt(steps, p.n), steps[p.n-1].place, by})
						} else {
							missed = append(missed, what)
						}
					}
				})
			}
		})
	}
}

// 独立进程的首次投递可能落在启动记录的两侧。给其中一遍按原路标、
// 一遍按出现次数的重试留出相反的时序。参照、目标位置和先前事件不变。
func (l *lab) paceOpening(inst string, p point, try int) {
	if inst != "judge#1" {
		return
	}
	if (try == 4 || try == 7) && p.probing() && strings.HasSuffix(p.place, "<restart") {
		l.write(l.home+"/late-probe", "")
	}
	if (try == 3 || try == 6) && strings.HasSuffix(p.place, "<exited") {
		l.write(l.home+"/late-session", "")
	}
}

// 忙的时候，停下的钩子可能先于结束记录被看到，轮询也可能赶在检查完成之前。
// 只给按前一步和按出现次数的重试各一次机会。哪一次提交、哪一次检查该等，
// 由先前发生过的事推得。不给裁判指定落点、时钟或事件。
func (l *lab) pacePoll(steps []point, try int, long bool, timing *replyTiming) {
	if (try != 3 && try != 6) || len(steps) == 0 || steps[len(steps)-1].inst != "judge#1" {
		return
	}
	p := steps[len(steps)-1]
	if p.probing() || strings.HasSuffix(p.place, "<healthy") {
		return
	}
	// supervisor also starts jobs. Only a judge status write is progress.
	progress := (p.name == "write" || p.name == "rename") && strings.Contains(p.place, "<supervisor.go:") && !strings.Contains(p.place, "<jobrun.go:")
	kind := ""
	var turns int
	started, launched := false, false
	previous, origin := "", ""
	jobs := map[string]int{}
	for _, q := range steps {
		event := q.place[strings.LastIndexByte(q.place, '<')+1:]
		switch event {
		case "healthy":
			continue
		case "hook.start":
			if !started {
				turns++
			}
		case "gate.knock":
			kind = ""
		case "gate.check":
			kind = "check"
		case "check.result":
			kind = "review"
		case "gate.verify":
			kind = "verify"
		case "gate.appeal":
			kind = "appeal"
		}
		started = event == "hook.start"
		if event != previous {
			launched = false
			origin, previous = previous, event
		}
		if q.name == "output" && strings.Contains(q.place, "<jobrun.go:") && kind != "" {
			jobs[kind]++
			launched = true
		}
	}
	if l.door == "codex" && turns == 0 && strings.HasSuffix(p.place, "<transcript.start") && progress {
		l.waitOnPoll("submit", 1)
	}
	if strings.HasSuffix(p.place, "<review.result") && progress {
		l.write(l.home+"/quiet-progress", "")
	}
	if started && !strings.Contains(p.place, "<turn.go:") {
		l.waitOnPoll("turn", turns)
	}
	if launched && (strings.HasSuffix(p.place, "<gate."+kind) || kind == "review" && strings.HasSuffix(p.place, "<check.result")) &&
		(progress || strings.Contains(p.place, "<content.go:")) {
		l.waitOnPoll(kind, jobs[kind])
	}
	// The next poll may scan the tree before reporting progress. Both
	// need the original page to stay open. A pin operation during the
	// transition to that page is not a poll.
	scan := p.treeCommand() && strings.Contains(p.place, "<content.go:") && !strings.Contains(p.place, "<pins.go:")
	if long && previous == "step" && (progress || scan) {
		switch origin {
		case "gate.ask":
			timing.question = 6300 * time.Millisecond // 5s startup and one report
		case "appeal.result":
			timing.dispute = 2200 * time.Millisecond // two successive reports
			// A transcript can precede its start hook on Codex. Let
			// unmatched starts settle on the ordinal retry. Slowing
			// the appeal worker itself moves the step before its reply.
			if scan && l.door == "codex" && try == 6 {
				l.write(l.home+"/observe", "")
			}
		}
	}
	if !long && (previous == "step" && origin == "check.result" || p.name == "event" && strings.HasSuffix(p.place, "<check.result")) {
		l.write(l.home+"/late-opening", "")
		if progress {
			l.write(l.home+"/late-jobs", "")
		}
	}
}

func (l *lab) waitOnPoll(kind string, n int) {
	actor := "job"
	if kind == "turn" || kind == "submit" {
		actor = kind
	}
	var rules []rule
	if n > 1 {
		rules = append(rules, rule{"when": kind, "times": n - 1})
	}
	l.write(l.home+"/observe", "")
	l.book("observe", append(rules, rule{"when": kind, "times": 1, "poll": l.home + "/observe-" + actor})...)
}

func TestPollDuringTurnAndJob(t *testing.T) {
	at := func(site string) point {
		name, _, _ := strings.Cut(site, "<")
		return point{inst: "judge#1", name: name, place: site}
	}
	first := at("write<task.go:1<supervisor.go:7<judge.go:2<transcript.start")
	submit := at("write<task.go:1<judge.go:2<hook.start")
	stopped := at("event<events.go:3<judge.go:2<hook.stop")
	began := at("write<task.go:1<turn.go:4<transcript.start")
	end := at("event<task.go:5<turn.go:6<hook.start")
	check := at("output<output.go:57<jobrun.go:7<gate.check")
	review := at("output<output.go:57<jobrun.go:7<check.result")
	other := at("output<output.go:57<jobrun.go:7<gate.knock")
	query := at("query<query.go:44<tree.go:47<content.go:64<judge.go:2<check.result")
	enter := at("rename<task.go:1<supervisor.go:7<judge.go:2<gate.check")
	expiry := at("event<task.go:5<judge.go:2<check.result")
	step := at("write<task.go:1<judge.go:2<step")
	progress := at("write<task.go:1<supervisor.go:7<judge.go:2<step")
	scan := at("git<tree.go:45<ls-files<tree.go:60<content.go:64<judge.go:2<step")
	lookup := at("query<query.go:44<command.go:1<tree.go:47<content.go:64<judge.go:2<step")
	launch := at("query-go<query.go:54<command.go:1<tree.go:47<content.go:64<judge.go:2<step")
	pin := at("git<tree.go:45<pins.go:25<content.go:118<judge.go:2<step")
	decided := at("write<task.go:1<judge.go:2<ctl.decide")
	question := at("event<task.go:5<judge.go:2<gate.ask")
	appeal := at("event<task.go:5<judge.go:2<appeal.result")
	quiet := at("write<task.go:1<supervisor.go:7<judge.go:2<review.result")
	healthy := at("event<events.go:2<healthy")
	duringJob := at("write<task.go:1<jobrun.go:8<supervisor.go:7<jobrun.go:5<step")
	duringStart := at("query<probe.go:2<hook.start")
	wrong := query
	wrong.inst = "judge#2"
	for _, c := range []struct {
		points  []point
		actor   string
		ordinal int
		wait    string
	}{
		{nil, "", 0, ""},
		{[]point{began}, "", 0, ""},
		{[]point{began, first}, "submit", 1, ""},
		{[]point{submit, stopped, began, first}, "", 0, ""},
		{[]point{submit}, "turn", 1, ""},
		{[]point{submit, healthy}, "", 0, ""},
		{[]point{submit, duringStart}, "", 0, ""},
		{[]point{submit, end}, "", 0, ""},
		{[]point{submit, stopped}, "", 0, ""},
		{[]point{submit, submit, stopped, submit}, "turn", 2, ""},
		{[]point{submit, healthy, submit}, "turn", 1, ""},
		{[]point{enter}, "", 0, ""},
		{[]point{check, enter}, "check", 1, ""},
		{[]point{check, review, other, check, enter}, "check", 2, ""},
		{[]point{check, review, other, check, review, check, review, query}, "review", 3, ""},
		{[]point{check, review, wrong}, "", 0, ""},
		{[]point{check, review, other, query}, "", 0, ""},
		{[]point{check, at("output<output.go:57<other.go:2<check.result"), query}, "", 0, ""},
		{[]point{review, at("query<query.go:44<tree.go:47<content.go:64<judge.go:2<restart")}, "", 0, ""},
		{[]point{check, expiry}, "", 0, "expire"},
		{[]point{check, expiry, step}, "", 0, "expire"},
		{[]point{check, expiry, duringJob}, "", 0, "expire"},
		{[]point{check, expiry, step, progress}, "", 0, "job"},
		{[]point{question, step, healthy, progress}, "", 0, "question"},
		{[]point{question, step, appeal, step, progress}, "", 0, "dispute"},
		{[]point{appeal, step, healthy, scan}, "", 0, "dispute-scan"},
		{[]point{question, step, appeal, step, scan, lookup}, "", 0, "dispute-scan"},
		{[]point{appeal, step, pin, lookup, healthy, launch}, "", 0, "dispute-scan"},
		{[]point{appeal, step, question, step, scan}, "", 0, "question"},
		{[]point{question, step, lookup}, "", 0, "question"},
		{[]point{question, step, scan, lookup, launch}, "", 0, "question"},
		{[]point{appeal, step, pin}, "", 0, ""},
		{[]point{lookup}, "", 0, ""},
		{[]point{appeal, step, decided, lookup}, "", 0, ""},
		{[]point{check, step, scan}, "", 0, ""},
		{[]point{appeal, step, query}, "", 0, ""},
		{[]point{appeal, query}, "", 0, ""},
		{[]point{question, query}, "", 0, ""},
		{[]point{question, step, at("query<query.go:44<content.go:64<step")}, "", 0, ""},
		{[]point{appeal, step, at("query-go<query.go:54<tree.go:47<step")}, "", 0, ""},
		{[]point{appeal, step, at("write<tree.go:47<content.go:64<step")}, "", 0, ""},
		{[]point{appeal, question, progress}, "", 0, "question"},
		{[]point{check, step, progress}, "", 0, ""},
		{[]point{check, review, quiet}, "", 0, "quiet"},
	} {
		for _, long := range []bool{false, true} {
			for try := range 12 {
				dir := t.TempDir()
				l := &lab{T: t, home: dir, dev: dir, door: "codex"}
				var timing, want replyTiming
				l.pacePoll(c.points, try, long, &timing)
				once := try == 3 || try == 6
				has := func(file string) bool { _, err := os.Stat(dir + "/" + file); return err == nil }
				if has("late-opening") != (once && !long && (c.wait == "expire" || c.wait == "job")) {
					t.Fatalf("错误的启动等待，%v 长路=%t 重试=%d", c.points, long, try)
				}
				if has("late-jobs") != (once && !long && c.wait == "job") || has("quiet-progress") != (once && c.wait == "quiet") {
					t.Fatalf("进度没落在该等的阶段，%v 长路=%t 重试=%d", c.points, long, try)
				}
				if once && long {
					switch c.wait {
					case "dispute", "dispute-scan":
						want.dispute = 2200 * time.Millisecond
					case "question":
						want.question = 6300 * time.Millisecond
					}
				}
				if timing != want {
					t.Fatalf("答复时机不对，%v 长路=%t 重试=%d 得到 %v 要 %v", c.points, long, try, timing, want)
				}
				if !once || c.actor == "" {
					matchStarts := long && try == 6 && c.wait == "dispute-scan"
					if has("observe") != matchStarts || has("observe.json") {
						t.Fatalf("不该改变时序，%v 重试=%d", c.points, try)
					}
					continue
				}
				var rules []struct {
					When, Poll string
					Times      int
				}
				if !has("observe") || json.Unmarshal([]byte(read(dir+"/observe.json")), &rules) != nil || len(rules) == 0 {
					t.Fatalf("缺少等待，%+v", c)
				}
				if c.ordinal > 1 {
					if len(rules) != 2 || rules[0].When != c.actor || rules[0].Times != c.ordinal-1 || rules[0].Poll != "" {
						t.Fatalf("等错第几次，%+v，%v", c, rules)
					}
					rules = rules[1:]
				}
				actor := "job"
				if c.actor == "turn" || c.actor == "submit" {
					actor = c.actor
				}
				if len(rules) != 1 || rules[0].When != c.actor || rules[0].Times != 1 || rules[0].Poll != dir+"/observe-"+actor {
					t.Fatalf("等错了工作，%+v，%v", c, rules)
				}
			}
		}
	}
	// Only the reply is delayed on Claude. Check the judge's marker
	// and the worker's script in their separate directories.
	for _, try := range []int{3, 6} {
		l := &lab{T: t, home: t.TempDir(), dev: t.TempDir(), door: "claude"}
		var timing replyTiming
		l.pacePoll([]point{appeal, step, lookup}, try, true, &timing)
		if timing != (replyTiming{dispute: 2200 * time.Millisecond}) {
			t.Fatalf("Claude 申诉答复时机不对，重试=%d %v", try, timing)
		}
		for _, path := range []string{l.home + "/observe", l.dev + "/observe.json"} {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("Claude 不该等待额外通知，重试=%d", try)
			}
		}
	}
	// Claude posts the start hook before its first line.
	// It cannot wait for a poll after that line to send the hook.
	for _, try := range []int{3, 6} {
		dir := t.TempDir()
		l := &lab{T: t, home: dir, dev: dir, door: "claude"}
		l.pacePoll([]point{began, first}, try, false, &replyTiming{})
		for _, name := range []string{"observe", "observe.json"} {
			if _, err := os.Stat(dir + "/" + name); !os.IsNotExist(err) {
				t.Fatalf("Claude 首次提交不能等写完对话才发钩子，重试=%d", try)
			}
		}
	}
}

// A synchronous submit can finish writing its turn between the removal
// of the inbox file and the next transcript scan. Match that sequence
// through the target, allowing intervening liveness probes.
func readAfterSubmit(steps []point) bool {
	sawLine := false
	for i := len(steps) - 1; i >= 0; i-- {
		p := steps[i]
		if p.inst != "judge#1" {
			return false
		}
		if p.probing() {
			if i == len(steps)-1 {
				return false
			}
			continue
		}
		event := p.place[strings.LastIndexByte(p.place, '<')+1:]
		if p.name == "remove" {
			return sawLine && event == "hook.start" && strings.Contains(p.place, "<judge.go:")
		}
		if p.name != "event" && p.name != "write" && p.name != "rename" {
			return false
		}
		if event == "end" && strings.Contains(p.place, "<supervisor.go:") && !strings.Contains(p.place, "<jobrun.go:") {
			continue
		}
		if !strings.Contains(p.place, "<turn.go:") || (event != "hook.start" && event != "transcript.start" && event != "end") {
			return false
		}
		sawLine = true
	}
	return false
}

// 第一行记录可能在裁判查树之前或之后到达。若参照先查树，
// 重放这次查树本身和紧随其后的记录时，都要给它同样的机会。
func (l *lab) paceTranscript(steps []point, try int) {
	p := steps[len(steps)-1]
	if p.inst != "judge#1" || (try != 4 && try != 7) {
		return
	}
	if (l.door == "claude" || l.door == "codex") && readAfterSubmit(steps) {
		l.write(l.home+"/read-after-submit", "")
		return
	}
	if l.door != "codex" {
		return
	}
	session := strings.HasSuffix(p.place, "<hook.session")
	inScan := session && p.treeCommand()
	firstLine := (session || strings.HasSuffix(p.place, "<transcript.start")) && strings.Contains(p.place, "<turn.go:")
	if !inScan && !firstLine {
		return
	}
	// 第一次 git 也可能就是要中断的那一步。参照以当前目标为止。
	for _, step := range steps {
		if step.inst == p.inst && strings.HasPrefix(step.place, "git<tree.go:") && strings.HasSuffix(step.place, "<hook.session") {
			l.book("turn-hooks", rule{"times": 1, "scan": l.home + "/writes.log"})
			return
		}
	}
}

func TestReadAfterSubmit(t *testing.T) {
	dir := t.TempDir()
	flag := dir + "/read-after-submit"
	at := func(site string) point {
		name, _, _ := strings.Cut(site, "<")
		return point{inst: "judge#1", name: name, place: site}
	}
	removed := at("remove<task.go:381<judge.go:476<hook.start")
	first := at("event<events.go:262<turn.go:225<judge.go:514<hook.start")
	wrote := at("write<visible.go:125<turn.go:225<judge.go:514<transcript.start")
	last := at("rename<visible.go:125<turn.go:225<judge.go:514<end")
	report := at("write<supervisor.go:172<judge.go:298<end")
	probe := at("remove<probe.go:242<hook.start")
	for _, tc := range []struct {
		steps []point
		wait  bool
	}{
		{[]point{removed, first}, true},
		{[]point{removed, probe, first, wrote}, true},
		{[]point{removed, first, last}, true},
		{[]point{removed, first, last, report}, true},
		{[]point{removed, first, last, report, at("rename<supervisor.go:172<judge.go:298<end")}, true},
		{[]point{removed, first, at("write<jobrun.go:12<supervisor.go:5<jobrun.go:14<end")}, false},
		{[]point{removed, first, probe}, false},
		{[]point{probe, first}, false},
		{[]point{removed, report}, false},
		{[]point{at("remove<judge.go:476<hook.stop"), first}, false},
		{[]point{removed, at("git<tree.go:45<hook.start"), first}, false},
		{[]point{removed, at("write<visible.go:125<judge.go:379<hook.start")}, false},
		{[]point{removed, at("write<turn.go:225<judge.go:514<hook.session")}, false},
	} {
		for _, door := range []string{"claude", "codex", "other"} {
			for _, inst := range []string{"judge#1", "judge#2", "guard#1"} {
				for try := range 12 {
					l := &lab{T: t, home: dir, dev: dir, door: door}
					steps := slices.Clone(tc.steps)
					steps[0].inst = inst
					l.paceTranscript(steps, try)
					want := tc.wait && door != "other" && inst == "judge#1" && (try == 4 || try == 7)
					if err := os.Remove(flag); want && err != nil || !want && !os.IsNotExist(err) {
						t.Fatalf("%s %s attempt %d %v: want wait=%v, remove=%v", door, inst, try+1, steps, want, err)
					}
				}
			}
		}
	}
}

func TestFirstScanBeforeTranscript(t *testing.T) {
	at := func(name, site string) point {
		return point{inst: "judge#1", name: name, place: name + "<" + site}
	}
	tree := at("git", "tree.go:45<judge.go:1865<hook.session")
	query := at("query", "query.go:44<tree.go:47<judge.go:1865<hook.session")
	release := at("query-go", "query.go:54<tree.go:47<judge.go:1865<hook.session")
	line := at("event", "task.go:888<turn.go:225<hook.session")
	written := at("rename", "task.go:432<turn.go:225<transcript.start")
	other := tree
	other.inst = "judge#2"
	dir := t.TempDir()
	const existing = "unchanged"
	path := dir + "/turn-hooks.json"
	for _, c := range []struct {
		path []point
		wait bool
	}{
		{[]point{tree}, true},
		{[]point{tree, query}, true},
		{[]point{tree, query, release}, true},
		{[]point{tree, line}, true},
		{[]point{tree, line, written}, true},
		{[]point{line}, false},
		{[]point{line, written}, false},
		{[]point{other}, false},
		{[]point{query}, false},
		{[]point{other, query}, false},
		{[]point{at("git", "tree.go:45<restart"), line}, false},
		{[]point{tree, at("query", "query.go:44<tree.go:47<restart")}, false},
		{[]point{tree, at("query", "query.go:44<checkout.go:10<hook.session")}, false},
		{[]point{tree, at("remove", "task.go:381<tree.go:47<hook.session")}, false},
	} {
		for _, door := range []string{"claude", "codex"} {
			for try := range 12 {
				l := &lab{T: t, home: dir, dev: dir, door: door}
				l.write(path, existing)
				l.paceTranscript(c.path, try)
				text := read(path)
				if !c.wait || door != "codex" || (try != 4 && try != 7) {
					if text != existing {
						t.Fatalf("%s 第 %d 遍，%v：不该改写客户端剧本", door, try+1, c.path)
					}
					continue
				}
				var rules []struct {
					Scan  string
					Times int
				}
				if json.Unmarshal([]byte(text), &rules) != nil || len(rules) != 1 || rules[0].Scan != dir+"/writes.log" || rules[0].Times != 1 {
					t.Fatalf("第 %d 遍，%v：应该只让第一条记录等查树，收到 %q", try+1, c.path, text)
				}
			}
		}
	}
}

// 参照里第一题出来后，答复可能比下一眼查树早，也可能比它晚。
// 后一种会多出一次 step，连后面同一位置是第几次都跟着变。
func questionScan(steps []point) string {
	for _, p := range steps {
		if p.inst != "judge#1" || strings.HasSuffix(p.place, "<ctl.answer") {
			break
		}
		if p.name == "git" && strings.HasPrefix(p.place, "git<tree.go:") && strings.HasSuffix(p.place, "<gate.ask") {
			return p.place
		}
	}
	return ""
}

func sawQuestionScan(log, scan string) bool {
	for line := range strings.Lines(log) {
		if strings.HasPrefix(line, "judge judge#1 ") && strings.HasSuffix(line, " git "+scan+"\n") {
			return true
		}
	}
	return false
}

func TestQuestionScanBeforeAnswer(t *testing.T) {
	const site = "git<tree.go:45<ls-files<gate.ask"
	scan := point{inst: "judge#1", name: "git", place: site}
	ask := point{inst: "judge#1", name: "write", place: "write<task.go:1<gate.ask"}
	answer := point{inst: "judge#1", name: "write", place: "write<task.go:1<ctl.answer"}
	for _, c := range []struct {
		path []point
		want string
	}{
		{[]point{ask}, ""},
		{[]point{ask, scan}, site},
		{[]point{ask, scan, answer}, site},
		{[]point{ask, answer, scan}, ""},
		{[]point{{inst: "judge#2", name: "git", place: site}}, ""},
		{[]point{{inst: "judge#1", name: "git", place: "git<tree.go:45<ls-files<gate.knock"}}, ""},
		{[]point{{inst: "judge#1", name: "git", place: "git<other.go:45<gate.ask"}}, ""},
	} {
		if got := questionScan(c.path); got != c.want {
			t.Errorf("查树的时机 %v：要 %q，得 %q", c.path, c.want, got)
		}
	}
	line := "judge judge#1 42/175 git " + site + "\n"
	old := strings.Replace(line, "judge#1 ", "judge#10 ", 1)
	for _, other := range []string{old, strings.TrimSpace(line), strings.Replace(line, "gate.ask", "restart", 1), strings.Replace(line, "45", "46", 1)} {
		if sawQuestionScan(other, site) {
			t.Errorf("错认了别的一眼：%q", other)
		}
	}
	if !sawQuestionScan(old+line+"judge judge#1 42/176", site) {
		t.Fatal("已经走过参照里的查树，没认出来")
	}
}

// 只等实际查树，不等中断。等不到也要照常答题，命中与否仍由原来的规则核对。
func (l *lab) waitForQuestionScan(scan string) {
	for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end) && !l.killed(); time.Sleep(5 * time.Millisecond) {
		if sawQuestionScan(read(l.home+"/writes.log"), scan) {
			return
		}
	}
}

// killOne 在一块块新场地上，杀这个进程实例走到的第 n 个落点：时机差一点，走的就是另一段，没走到就换一块场地再来，最多十二遍。
// 杀到了核对结果，返回是按哪种瞄法杀到的、真杀在哪一处；十二遍都没走到返回空。"first" 只是同一处代码，局面不对：结果照样核对，不算杀到。setup 摆好这块场地的剧本。
// strict 是裁判最近记下的是哪种事也不许差：摆出来的用例要证明的就是那一种局面，杀在同一行代码、别的局面上不算。
func killOne(t *testing.T, door string, steps []point, inst string, n int, setup func(l *lab), long bool, final, want string, strict bool, in span) (how, hit string) {
	t.Helper()
	steps, n, ok := in.cut(steps, n)
	if !ok {
		t.Logf("要杀的那一个不在说好的那一段里（%+v）", in)
		return "", ""
	}
	for try := range 12 { // 时机差一点，走的就是另一段：没走到就换一块场地再来
		how := aimAt(steps, n)
		switch {
		case try >= 8 && !strict: // 还够不着：这一处代码头一次走到就杀，不看裁判最近记下的是哪种事（那个每遍先后会差一点）
			how = aim{Place: steps[n-1].place, N: 1, Loose: true, Stack: true}
		case try >= 6:
			if how = loose(steps, n); steps[n-1].polling() {
				how.N = 1
			}
		case try >= 3 && steps[n-1].polling(): // 这一段等待里看了几眼每遍不一样，够不着就取头一眼
			how.N = 1
		}
		how.span = in
		l := newLab(t, door, host())
		setup(l)
		// After three misses, try a slow rescan as well. The original
		// reference and all positions, identities and checks stay fixed.
		var timing replyTiming
		if try >= 3 && try < 8 && host() == "none" {
			l.write(l.home+"/slow-rescan", "")
			l.paceOpening(inst, steps[n-1], try)
			if !strict {
				l.paceTranscript(steps[:n], try)
				l.pacePoll(steps[:n], try, long, &timing)
			}
			// When the successful review and delivery share a poll, even
			// the deferred check-tree removal has a different last event.
			// Vary the observation time and the user's reaction independently.
			if try == 5 || try == 7 {
				l.write(l.home+"/late-review", "")
			}
			if try == 4 || try == 7 {
				l.write(l.home+"/late-jobs", "")
				timing.delivery = 700 * time.Millisecond
				if long && !strict {
					timing.scan = questionScan(steps[:n])
				}
			}
			if try == 7 {
				// Let a real progress report fall between delivery and reply.
				timing.delivery = 1100 * time.Millisecond
			}
		}
		l.armInstance(inst, how)
		l.persistWithDelay(long, timing)
		if !l.killed() { // 没杀到也是完整的一遍：结果和残留照样核对，再换一块场地
			l.settled()
			l.noPane()
			l.verify(expect{})
			if got := read(l.tree + "/code.txt"); got != final {
				l.fail("没杀到的这一遍，最后的代码是 %q，该是 %q", got, final)
			}
			if got := l.happened(); got != want {
				l.fail("没杀到的这一遍，该发生的事对不上：\n这一遍：%s\n没断过：%s", got, want)
			}
			continue
		}
		l.wasKilled()
		if k := l.victim(); k.Inst != inst || k.Place != steps[n-1].place && !(how.Stack && codeOf(inst, k.Place) == codeOf(inst, steps[n-1].place)) {
			l.fail("要杀的是 %s 的 %s，杀在了 %s 的 %s", inst, steps[n-1].place, k.Inst, k.Place)
		}
		l.settled()
		l.noPane()
		x := expect{hookDies: strings.HasPrefix(inst, "hook:")}
		got := l.happened()
		if l.stucks["nodoor"] && l.doorKilled() { // 门真的被杀了，照方案停下来请你说过一次话
			x.stuck = []string{"nodoor"}
			got = withoutDoorKnock(got)
		}
		l.verify(x)
		if got := read(l.tree + "/code.txt"); got != final {
			l.fail("最后的代码是 %q，没断过的是 %q", got, final)
		}
		if got != want {
			l.fail("该发生的事对不上：\n断过的：%s\n没断过：%s", got, want)
		}
		switch {
		case how.Stack:
			return "first", l.victim().Place
		case how.Loose:
			return "loosened", l.victim().Place
		case how.N != aimAt(steps, n).N:
			return "earlier", ""
		}
		return "exact", ""
	}
	return "", ""
}

// sparedPoint 是没走到、放过了的一个落点：哪个进程的第几步、第几轮、哪一处、凭什么放过。
type sparedPoint struct {
	inst            string
	n, round        int
	place, coverage string
}

// spareCodes 是放过的落点一共落在几处代码上，不管最近记的是哪种事、是第几轮。
func spareCodes(spared []sparedPoint) map[string]bool {
	codes := map[string]bool{}
	for _, s := range spared {
		codes[codeOf(s.inst, s.place)] = true
	}
	return codes
}

// spareReport 是小结里“放过了哪几个落点”那几行：头一行说一共几个，一个也没有也说；后面一行一个，按先后排。
func spareReport(door string, spared []sparedPoint) []string {
	spared = slices.Clone(spared)
	slices.SortFunc(spared, func(a, b sparedPoint) int { return cmp.Or(strings.Compare(a.inst, b.inst), a.n-b.n) })
	lines := []string{fmt.Sprintf("放过了的落点（%s）：一共 %d 个，在 %d 处代码上", door, len(spared), len(spareCodes(spared)))}
	for i, s := range spared {
		lines = append(lines, fmt.Sprintf("放过了的落点（%s）%d/%d：第 %d 轮，%s 第 %d 步 %s（%s）", door, i+1, len(spared), s.round, s.inst, s.n, s.place, s.coverage))
	}
	return lines
}

// roundAt 是第 n 个落点在第几轮：这个裁判前面收过几次评审的结果，再加一。
func roundAt(steps []point, n int) int {
	round, was := 1, false
	for _, p := range steps[:n] {
		if strings.HasSuffix(p.place, "<healthy") { // 夹在中间的一笔，不算换了事
			continue
		}
		is := strings.HasSuffix(p.place, "<review.result")
		if was && !is {
			round++
		}
		was = is
	}
	return round
}

func (l *lab) way(long bool) {
	// Use the same paced external inputs for reference and interrupted runs.
	// Independent interleaving tests and the real Rex path remain unpaced.
	if host() == "none" {
		l.write(l.home+"/pace-interruptions", "")
	}
	if long {
		l.longWay()
	} else {
		l.oneReturn()
	}
}

// withoutDoorKnock 去掉“没门可敲时你说一句、让它接着来”带来的那两样：你多做的一次决定、信里多出的一句话
func withoutDoorKnock(happened string) string {
	var keep []string
	for _, part := range strings.Split(happened, "，") {
		k, n, _ := strings.Cut(part, "×")
		if k == "你 decide" || k == "办 word " {
			count, _ := strconv.Atoi(n)
			if count--; count == 0 {
				continue
			}
			part = fmt.Sprintf("%s×%d", k, count)
		}
		keep = append(keep, part)
	}
	return strings.Join(keep, "，")
}

// doorKilled 是凭假客户端的账看：杀的真是这一次丢掉的那扇门。别的落点报没门，是程序错了。
func (l *lab) doorKilled() bool { return doorWasKilled(l.log(), l.victim(), l.noDoorAt) }

// doorWasKilled：被杀的那个挂着等的钩子，是现在这个客户端在“没门可敲”之前挂上的最后一个；
// 它以后没有别的门再挂上、也没有哪一扇门接到过敲门；看到“没门”的时候一个等着的都没有。
// 只证明“曾经杀过一个等着的钩子”不够：先杀了早的那个、后来另一个照常接了信，那时报没门就是裁判错了。
func doorWasKilled(log []entry, k victim, noDoorAt int64) bool {
	waiting := map[int]bool{}
	var last entry   // 现在这个客户端最后挂上的那扇门
	knocked := false // 它挂上以后，有门接到过敲门
	for _, e := range log {
		if e.T > noDoorAt {
			break
		}
		switch e.Ev {
		case "open": // 换了客户端，上一个挂着的都跟着没了，没人替它们记退出
			clear(waiting)
			last, knocked = entry{}, false
		case "waiter":
			waiting[e.Pid] = true
			last, knocked = e, false
		case "waiter-exit":
			delete(waiting, e.Of)
		case "knocked":
			knocked = true
		}
	}
	return last.Pid == k.Pid && last.Born == k.Born && k.Pid != 0 && !knocked && len(waiting) == 0
}
