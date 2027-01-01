package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

// 外层和规格的对拍（第五轮分段评审，原则三）。gate 的对拍管的是裁判自己，管不到外层把什么、什么时候交给它。
// testdata/outer.py 随机排操作，规格先走一遍；这里照着做，逐步比现状、比信和题的正文。走的是裁判真的那条路：
// 投进收件夹、写对话记录、写 .fw 里的文件，然后 input、tick（里面是 poll）。换掉的只有这几样（outerSeams）：落盘同步、时钟、
// 取代码指纹、检查和评审的进程、敲门、收旧进程组。每碰到一次“重起”，还要重放一遍，和重放前一字不差。串数：FW_OUTER，默认两百。

type outerView struct {
	Wait                           []string
	Shown                          string // 摆给你的题、送去评审的申诉，是哪一句
	Todo, Open, Ruled              []string
	Contract, Launch               int
	Paused, Quota, Check, Upgraded bool
	Letter                         string
	Tries, Lost                    int
	Session                        string
	Says                           []string // 有效的信里该有的原话
	Sent                           []string // 裁定时带的话里，已经跟着办完的信送到了的
	Done                           bool
	Doubt                          bool // 有一条坏了的开始还没着落
	Asked                          bool // 因为它停下来问你了
}

// outerOld 是换启动号之前，旧客户端最后留下的文件。
type outerOld struct {
	Name, How, ID, Issue, Text string
	Contract                   int
	Late                       bool // 决定换启动号以后才写下
	Dwell                      bool // 留下以后裁判看了好几眼
}

type outerOp struct {
	Op, Session              string
	Acts                     []string
	Want                     outerView
	Turn, Knock, Code, Table int
	Start, Lack, Stop, Of    string
	Gone                     string // 挪走的是哪一份：question 或 dispute
	To                       string // 切到了哪一个会话
	Late, Noise, Spoil       string // 迟到的是哪种钩子；干到一半来的坏钩子；搁过半份的是哪一个文件
	Extra                    int    // 切过去的会话在别处多了的那一轮
	Ended                    bool   // 那一轮写了结束没有
	Src, Name                string // 会话消息说的是哪种开场；写坏的是哪一份
	First                    bool   // 会话消息来的时候，记录里已经有它的第一轮
	NoEnd                    bool   // 记录里没写结束
	New, Quota, Receipt      bool
	Kept, Slow, No           bool
	Side, Proof, Text        string
	Rid, Race                int
	Drop                     []string
	Fails, Open              [][2]string
	Q, D                     *task.Request
	Old                      *outerOld
}

func outerState(j *runner) outerView {
	g := j.Gate
	v := outerView{Todo: []string{}, Open: slices.Clone(g.Open), Ruled: slices.Clone(g.Ruled), Contract: g.Contract, Launch: g.Launch,
		Paused: g.Paused, Quota: g.Quota, Check: g.Check != nil, Upgraded: g.Upgraded, Session: j.Session, Says: []string{}, Sent: []string{}, Done: g.Done, Asked: slices.Contains(j.Held, "hook")}
	if w := g.Wait; w != nil {
		v.Wait = []string{w.Kind, w.Arg}
		switch w.Kind {
		case "deliver":
			v.Wait[1] = ""
		case "question":
			v.Shown = j.Question.Question
		case "dispute", "appeal":
			v.Shown = j.Dispute.Evidence
		}
	}
	for _, i := range g.Todo {
		id := i.ID
		if !slices.Contains([]string{"fix", "ruled", "start", "contract"}, i.Kind) {
			id = "" // 两边发的号不是一套
		}
		v.Todo = append(v.Todo, i.Kind+":"+id)
	}
	for _, r := range j.Rulings {
		if r.Letter != 0 {
			v.Sent = append(v.Sent, r.Text)
		}
	}
	slices.Sort(v.Sent)
	if l := g.Letter; l != nil {
		v.Letter, v.Tries, v.Lost = l.State, l.Tries, l.Lost
	}
	return v
}

func TestOuterLayerFollowsSpec(t *testing.T) {
	runs := 200
	if v := os.Getenv("FW_OUTER"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			t.Fatalf("FW_OUTER 要正整数，给的是 %q", v)
		}
		runs = n
	}
	ok, out := outerDuel(t, runs, nil)
	if t.Log(out); !ok {
		t.Error("外层和规格不一样")
	}
}

// outerDuel 每一步都要落盘，等磁盘占了九成多的时间：另编一份去掉落盘同步的来跑（只在这份测试程序里，正式的不动），
// 分几个进程一起走。edit 是要改坏的那几处：文件名（和这里同一个目录）、原文、改成什么。
func outerDuel(t *testing.T, runs int, edit [][3]string) (bool, string) {
	t.Helper()
	bin := outerBuild(t, slices.Concat(edit, fuzzReady()))
	const parts = 4
	var wg sync.WaitGroup
	var said [parts]string
	var good, finished [parts]bool
	each := (runs + parts - 1) / parts
	for p := range parts {
		wg.Go(func() {
			c := exec.Command(bin, "-test.run=^TestOuterPart$", "-test.v", "-test.timeout=60m")
			c.Env = append(os.Environ(), fmt.Sprintf("FW_OUTER_PART=%d %d", p*each, each))
			out, err := c.CombinedOutput()
			said[p] = strings.TrimSpace(string(out))
			match, complete := outerPartResult(said[p], c.ProcessState.ExitCode())
			good[p], finished[p] = match, complete
			if !complete {
				t.Errorf("对照或收场没完成：%v\n%s", err, out)
			}
		})
	}
	wg.Wait()
	if slices.Contains(finished[:], false) {
		t.FailNow()
	}
	return !slices.Contains(good[:], false), strings.Join(said[:], "\n")
}

// 测试本身可以通过，随后 TestMain 的收场仍会失败。没有正常结束的对照不能算抓到了变异。
func outerPartResult(out string, exit int) (match, complete bool) {
	if !strings.Contains(out, "不一样的在哪种操作上") || strings.Contains(out, "FAIL 收场核对") {
		return false, false
	}
	pass := strings.Contains(out, "--- PASS: TestOuterPart (")
	fail := strings.Contains(out, "--- FAIL: TestOuterPart (")
	if pass && !fail && exit == 0 {
		return true, true
	}
	return false, fail && !pass && exit == 1
}

func TestOuterRequiresCleanExit(t *testing.T) {
	const summary = "不一样的在哪种操作上："
	const pass = summary + "map[]\n--- PASS: TestOuterPart (0.10s)"
	const fail = summary + "map[talk:1]\n--- FAIL: TestOuterPart (0.10s)"
	for _, tc := range []struct {
		out             string
		exit            int
		match, complete bool
	}{
		{pass, 0, true, true},
		{fail, 1, false, true},
		{pass, 1, false, false},
		{fail, 0, false, false},
		{pass + "\nFAIL 收场核对：遗留进程", 1, false, false},
		{fail + "\nFAIL 收场核对：遗留进程", 1, false, false},
		{fail, -1, false, false},
		{"--- PASS: TestOuterPart (0.10s)", 0, false, false},
	} {
		if matched, complete := outerPartResult(tc.out, tc.exit); matched != tc.match || complete != tc.complete {
			t.Fatalf("退出 %d 得到 %t %t：%s", tc.exit, matched, complete, tc.out)
		}
	}
}

// outerBuild 编出换好替身的那一份测试程序。
func outerBuild(t *testing.T, edit [][3]string) string {
	t.Helper()
	over := struct{ Replace map[string]string }{map[string]string{}}
	if file := os.Getenv("FW_OVERLAY"); file != "" { // 正在验改坏的那一版：在它的基础上换
		b, err := os.ReadFile(file)
		task.Must(err)
		task.Must(json.Unmarshal(b, &over))
	}
	dir := t.TempDir()
	for _, e := range slices.Concat(edit, outerSeams) {
		path, err := filepath.Abs(e[0])
		task.Must(err)
		b, err := os.ReadFile(cmp.Or(over.Replace[path], path))
		task.Must(err)
		if n := strings.Count(string(b), e[1]); n != 1 {
			t.Fatalf("原文在 %s 里出现 %d 次，要正好一次；程序改了，这里要跟着改：%s", e[0], n, e[1])
		}
		over.Replace[path] = dir + "/" + filepath.Base(filepath.Dir(path)) + "-" + filepath.Base(path)
		task.Must(os.WriteFile(over.Replace[path], []byte(strings.Replace(string(b), e[1], e[2], 1)), 0o600))
	}
	task.Must(os.WriteFile(dir+"/overlay.json", task.JSON(over), 0o600))
	if out, err := exec.Command("go", "test", "-c", "-overlay", dir+"/overlay.json", "-o", dir+"/outer", ".").CombinedOutput(); err != nil {
		t.Fatalf("编不出来：%v\n%s", err, out)
	}
	return dir + "/outer"
}

// outerSeams 只在对拍自己编的那一份里换。judge.go 里的几处换成 outer_seam_test.go 里的替身。
var outerSeams = [][3]string{
	{"../../internal/task/proc.go", "return r.Born != 0 && Lookup(", "return r.Born != 0 && r.PID == os.Getpid() || r.Born != 0 && Lookup("}, // 还等着的钩子也一条比一条晚生
	{"../../internal/task/task.go", "\tmustWrite(dir, parent.Sync())\n", ""},
	{"../../internal/task/task.go", "f.Sync()", "error(nil)"},
	{"../../internal/task/task.go", "return time.Now().UnixMilli()", `n, _ := strconv.ParseInt(os.Getenv("FW_OUTER_SKEW"), 10, 64); return time.Now().UnixMilli() + n`},
	{"judge.go", "return j.cache.Tree()", "return outerTree()"},
	{"content.go", "snap = j.cache.Content()", "snap = outerTree()"},
	{"content.go", "task.PinTree(code)", "_ = code"},
	{"content.go", "task.SweepPins(keep)", "_ = keep"},
	{"judge.go", "result := j.completed()", "result := outerDone(j)"},
	{"judge.go", "\t\tj.start(t)\n", "\t\touterStart(j)\n"},
	{"judge.go", "func() { j.clients(v) }", "func() { outerClients(j) }"},
	{"judge.go", "ok, err := hook.Knock(s, r)", "ok, err := true, error(nil)"},
	{"judge.go", `"等组锁 "+role, "seat", proc.GroupFree(role, true, end)`, `"等组锁 "+role, "seat", nil`},
	{"judge.go", "case \"reject\", \"drop\":\n", "case \"reject\", \"drop\":\n\t\t\touterMid(j)\n"},
	{"jobs.go", "job.Stop(time.Now().Add(proc.ExitWait))", "error(nil)"},
}

// outerMutants 每一处故意改坏，对拍都该抓到。
var outerMutants = map[string][][3]string{
	"申诉排到问题前面": {
		{"events.go", "if q != nil && d.QuestionFile != nil && !s.UsedFiles[d.QuestionFile.String()] {", "if q != nil && d.QuestionFile != nil && !s.UsedFiles[d.QuestionFile.String()] && (r == nil || d.DisputeFile == nil || s.UsedFiles[d.DisputeFile.String()]) {"},
	},
	"还在等的时候就把编号记成用过": {
		{"events.go", `if w.Question != nil && (action == "ask" || action == "drop") {`, "if w.Question != nil {"},
		// 等着你的时候本来连文件都不读，两道一起拆才改得坏
		{"requests.go", "canDecode := j.Gate.Wait == nil && !j.Gate.Paused", "canDecode := !j.Gate.Paused"},
	},
	// 下面九处是评审时改坏的，那时的对拍只抓到两处。
	"换启动号不退旧请求": {
		{"events.go", "\n\t\tj.retireRequests(d)\n", "\n"},
		// 起新客户端以前还会把盘上的两份再记一次作废，两道一起拆才改得坏
		{"events.go", "		if d.QuestionFile != nil {\n\t\t\ts.UsedFiles[", "		if false {\n\t\t\ts.UsedFiles["},
		{"events.go", "		if d.DisputeFile != nil {\n\t\t\ts.UsedFiles[", "		if false {\n\t\t\ts.UsedFiles["},
	},
	"关格再开、接回同一个会话也退旧请求": {
		{"judge.go", "		d.Gen = gen\n		j.record(\"launch\", d)", "		d.Gen = gen\n		if role == \"dev\" {\n			j.readFiles(&d)\n			j.retireRequests(d)\n		}\n		j.record(\"launch\", d)"},
	},
	"旧客户端还没退就读它的文件": {
		{"requests.go", "	if j.betweenSessions() {\n\t\treturn\n\t}\n\t// 先核对", "	// 先核对"},
	},
	"代码变了就撤掉正在等的申诉": {
		{"events.go", "			s.DisputeKey = &key\n\t\t\tbreak\n", "			s.DisputeKey = &key\n\t\t\tg.Wait = nil\n\t\t\tbreak\n"},
	},
	"再看一眼时连回执一起换": {
		{"judge.go", "			next := d\n\t\t\tj.readRequests(&next)", "			next := j.observe(t)"},
	},
	"信作废了，裁定的原话没放回来": {
		{"../../internal/hook/hook.go", "				r.Pending = 0\n", "				r.Pending = l.ID\n"},
	},
	"认一轮不带会话": {
		{"turn.go", "	return task.SourceKey(gen, cmp.Or(session...), turn)", "	_ = cmp.Or(session...)\n\treturn task.SourceKey(gen, \"\", turn)"},
	},
	"摆出来的题没有正文": {
		{"events.go", "		s.Question, s.QuestionFile = *q, d.QuestionFile\n", "		s.Question, s.QuestionFile = task.Request{ID: q.ID}, d.QuestionFile\n"},
	},
	"轮询不管核对、申诉的版本变没变": {
		{"judge.go", "	if s.Stage != \"\" && !j.active(t) {\n\t\tj.cancel()", "	if false {\n\t\tj.cancel()"},
	},
	"裁定的原话没记下": {
		{"control.go", "} else if len(a) == 3 {", "} else if len(a) == 9 {"},
	},
	"Esc 留的那一分钟被后来的对话缩短": {
		{"session.go", "\t\ts.Just = true\n\t\tact(sessionAction{Kind: \"K\"", "\t\ts.Just, s.Esc = true, false\n\t\tact(sessionAction{Kind: \"K\""},
	},
}

func TestOuterMutants(t *testing.T) {
	for name, edits := range outerMutants {
		for _, e := range edits {
			if b, err := os.ReadFile(e[0]); err != nil || strings.Count(string(b), e[1]) != 1 {
				t.Errorf("%s：原文对不上了：%s", name, e[1])
			}
		}
	}
	if t.Failed() {
		return
	}
	if os.Getenv("FW_MUTANTS") == "" {
		t.Skip("只核对了改法还对得上原文，没有真的改坏再跑。要跑：FW_MUTANTS=1")
	}
	if ok, out := outerDuel(t, 200, nil); !ok {
		t.Fatalf("没改的都过不了，下面不用看了：\n%s", out)
	}
	for name, edits := range outerMutants {
		if one := os.Getenv("FW_MUTANT_ONLY"); one != "" && one != name {
			continue
		}
		ok, out := outerDuel(t, 200, edits)
		t.Logf("%s：抓到=%v", name, !ok)
		if ok {
			t.Errorf("%s：没抓到", name)
		} else if strings.Contains(out, "panic:") {
			t.Errorf("%s：是崩了，不是比出来的：\n%s", name, out)
		}
	}
}

func TestOuterPart(t *testing.T) {
	var first, runs int
	if fmt.Sscan(os.Getenv("FW_OUTER_PART"), &first, &runs); runs == 0 {
		t.Skip("由 TestOuterLayerFollowsSpec 来叫")
	}
	c := exec.Command("python3", "-B", "testdata/outer.py", strconv.Itoa(first), strconv.Itoa(runs))
	c.Stderr = os.Stderr
	out, err := c.Output()
	if err != nil {
		t.Fatalf("规格那边没走完：%v", err)
	}
	read, steps, gated, bad := 0, 0, 0, map[string]int{}
	for line := range bytes.Lines(out) {
		var run struct {
			Seed int
			Ops  []outerOp
		}
		task.Must(json.Unmarshal(line, &run))
		read++
		n, why := outerRun(t, run.Ops)
		steps += n
		gated += outer.gated
		if why != "" {
			bad[run.Ops[n].Op]++
			t.Fail()
			if bad[run.Ops[n].Op] == 1 && len(bad) <= 3 {
				t.Logf("种子 %d 第 %d 步：%s", run.Seed, n, why)
			}
		}
	}
	if read != runs || steps == 0 {
		t.Fatalf("说好 %d 串，只读到 %d 串、%d 步", runs, read, steps)
	}
	t.Logf("种子 %d 起 %d 串 %d 步，不一样的在哪种操作上：%v；最后一道关单独问了 %d 回，替人按了继续", first, read, steps, bad, gated)
	if gated > 2+runs/200 { // 规格里没有这道关，问的都替人按掉了：问多了就是程序在没来由地问，不能悄悄按过去。好程序 1,000 串问 1 回
		t.Errorf("最后一道关问了 %d 回，太多了", gated)
	}
}
