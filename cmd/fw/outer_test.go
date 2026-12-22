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

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/task"
)

// 外层和规格的对拍（第五轮分段评审，原则三）。gate 的对拍管的是裁判自己，管不到外层把什么、什么时候交给它。
// testdata/outer.py 随机排操作，规格先走一遍；这里照着做，走真的 observe → advance → record、真的文件，逐步比现状。
// 每碰到一次“重起”，还要重放一遍，和重放前一字不差。串数：FW_OUTER，默认两百。

type outerView struct {
	Wait                           []string
	Todo, Open, Ruled              []string
	Contract, Launch               int
	Paused, Quota, Check, Upgraded bool
	Letter                         string
	Tries                          int
}

type outerOp struct {
	Op                  string
	Acts                []string
	Want                outerView
	Turn, Code, Table   int
	Receipt, Kept, Slow bool
	Side, Proof         string
	Drop, Open          []string
	Q, D                *task.Request
}

func outerState(g *gate.State) outerView {
	v := outerView{Todo: []string{}, Open: slices.Clone(g.Open), Ruled: slices.Clone(g.Ruled), Contract: g.Contract, Launch: g.Launch,
		Paused: g.Paused, Quota: g.Quota, Check: g.Check != nil, Upgraded: g.Upgraded}
	if w := g.Wait; w != nil {
		v.Wait = []string{w.Kind, w.Arg}
		if w.Kind == "deliver" {
			v.Wait[1] = ""
		}
	}
	for _, i := range g.Todo {
		id := i.ID
		if !slices.Contains([]string{"fix", "ruled", "start", "contract"}, i.Kind) {
			id = "" // 两边发的号不是一套
		}
		v.Todo = append(v.Todo, i.Kind+":"+id)
	}
	if l := g.Letter; l != nil {
		v.Letter = map[string]string{"knocked": "有效", "received": "有效", "new": "有效", "void": "作废", "done": "已办"}[l.State]
		v.Tries = l.Tries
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
	over := struct{ Replace map[string]string }{map[string]string{}}
	if file := os.Getenv("FW_OVERLAY"); file != "" { // 正在验改坏的那一版：在它的基础上换
		b, err := os.ReadFile(file)
		task.Must(err)
		task.Must(json.Unmarshal(b, &over))
	}
	dir := t.TempDir()
	for _, e := range append([][3]string{
		{"../../internal/task/task.go", "\tMust(parent.Sync())\n", ""},
		{"../../internal/task/task.go", "f.Sync()", "error(nil)"},
	}, edit...) {
		path, err := filepath.Abs(e[0])
		task.Must(err)
		b, err := os.ReadFile(cmp.Or(over.Replace[path], path))
		task.Must(err)
		if n := strings.Count(string(b), e[1]); n != 1 {
			t.Fatalf("原文在 %s 里出现 %d 次，要正好一次；程序改了，这里要跟着改：%s", e[0], n, e[1])
		}
		over.Replace[path] = dir + "/" + filepath.Base(path)
		task.Must(os.WriteFile(over.Replace[path], []byte(strings.Replace(string(b), e[1], e[2], 1)), 0o600))
	}
	task.Must(os.WriteFile(dir+"/overlay.json", task.JSON(over), 0o600))
	if out, err := exec.Command("go", "test", "-c", "-overlay", dir+"/overlay.json", "-o", dir+"/outer", ".").CombinedOutput(); err != nil {
		t.Fatalf("编不出来：%v\n%s", err, out)
	}
	const parts = 4
	var wg sync.WaitGroup
	var said [parts]string
	var good [parts]bool
	each := (runs + parts - 1) / parts
	for p := range parts {
		wg.Go(func() {
			c := exec.Command(dir+"/outer", "-test.run=^TestOuterPart$", "-test.v", "-test.timeout=60m")
			c.Env = append(os.Environ(), fmt.Sprintf("FW_OUTER_PART=%d %d", p*each, each))
			out, err := c.CombinedOutput()
			said[p] = strings.TrimSpace(string(out))
			good[p] = strings.Contains(said[p], "--- PASS: TestOuterPart") // 收场核对由外面这一层做；沙箱里列不出进程，不算比出来的
			if !strings.Contains(said[p], "不一样的在哪种操作上") {                  // 没走完，不能当成比过了
				t.Errorf("没比完：%v\n%s", err, out)
			}
		})
	}
	wg.Wait()
	return !slices.Contains(good[:], false), strings.Join(said[:], "\n")
}

// outerMutants 每一处故意改坏，对拍都该抓到。
var outerMutants = map[string][][3]string{
	"申诉排到问题前面": {
		{"events.go", "if q != nil && !s.UsedQuestions[q.Key()] {", "if q != nil && !s.UsedQuestions[q.Key()] && (r == nil || s.UsedDisputes[r.Key()]) {"},
	},
	"还在等的时候就把编号记成用过": {
		{"events.go", `if w.Question != nil && (action == "ask" || action == "drop") {`, "if w.Question != nil {"},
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
		ok, out := outerDuel(t, 200, edits)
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
	read, steps, bad := 0, 0, map[string]int{}
	for line := range bytes.Lines(out) {
		var run struct {
			Seed int
			Ops  []outerOp
		}
		task.Must(json.Unmarshal(line, &run))
		read++
		n, why := outerRun(t, run.Ops)
		steps += n
		if why != "" {
			bad[run.Ops[n].Op]++
			t.Fail()
			if bad[run.Ops[n].Op] == 1 && len(bad) <= 3 {
				t.Logf("种子 %d 第 %d 步：%s", run.Seed, n, why)
			}
		}
	}
	if read != runs || steps == 0 {
		t.Errorf("说好 %d 串，只读到 %d 串、%d 步", runs, read, steps)
	}
	t.Logf("种子 %d 起 %d 串 %d 步，不一样的在哪种操作上：%v", first, read, steps, bad)
}

// outerRun 走一串。返回一样的有几步，和头一处不一样。
func outerRun(t *testing.T, ops []outerOp) (done int, why string) {
	defer func() { // 外层不肯读、不肯办，也是和规格不一样
		if e := recover(); e != nil {
			why = fmt.Sprintf("外层停下来了：%v\n%s", e, task.JSON(ops[done]))
		}
	}()
	task.Home = t.TempDir()
	task.Dir = task.Home + "/tasks/T1/"
	task.Mk(task.Dir)
	task.Config.Tree = t.TempDir()
	task.Config.Segments = 1
	box := task.Config.Tree + "/.fw/"
	j := &runner{State: task.New()}
	j.record("restart", facts{})

	code, table, asked := 0, 0, 0
	proofs, slow := map[string]string{}, map[string]bool{}
	view := func() task.Snapshot { return task.Snapshot{Code: fmt.Sprint("c", code), Table: fmt.Sprint("t", table)} }
	at := func() facts { v := view(); return facts{Code: v.Code, Table: v.Table} }
	message := func(op string, turn int) *task.Message {
		return &task.Message{Op: op, Launch: j.Gate.Launch, SeatGen: j.Seats["dev"].Gen, Turn: fmt.Sprint(turn), PID: os.Getpid(),
			Session: fmt.Sprint("s", j.Gate.Launch), Path: task.Dir + "chat"}
	}
	sit := func() { // 开一代座位，它的会话报上来
		j.record("launch", facts{ID: "dev", Gen: task.Generation(fmt.Sprint("g", j.Gate.Launch))})
		d := at()
		d.Message = message("session", 0)
		j.record("hook.session", d)
	}
	sit()
	prove := func() {
		d := at()
		d.Result = &result{Proof: proofs[j.Dispute.Evidence]}
		j.record("verify.result", d)
	}
	settle := func() bool {
		for range 60 {
			seq, v := j.Seq, view()
			if j.Stage != "" && !j.active(v) {
				j.record("cancel", facts{Code: v.Code, Table: v.Table})
			} else {
				j.advance(j.observe(v), v)
			}
			if j.Stage == "verify" && j.active(v) && !slow[j.Dispute.Evidence] && j.Gate.Wait == nil && !j.Gate.Paused && !j.Gate.Quota && j.Session == "idle" {
				prove()
			}
			if j.Seq == seq {
				return true
			}
		}
		return false
	}
	control := func(op string, a ...string) bool {
		asked++
		id := fmt.Sprint("ask", asked)
		d := at()
		d.ID, d.Message = id, &task.Message{Op: op, Args: a}
		j.record("ctl."+op, d)
		return j.Decisions[id] == ""
	}

	var trail []string
	for n, o := range ops {
		done = n
		launch, wait, ok := j.Gate.Launch, "0", true
		if w := j.Gate.Wait; w != nil {
			wait = task.Num(w.ID)
		}
		before := at() // 这一步开头的代码
		if o.Q != nil {
			task.Save(box+"question.json", o.Q)
		}
		if o.D != nil {
			proofs[o.D.Evidence], slow[o.D.Evidence] = o.Proof, o.Slow
			task.Save(box+"dispute.json", o.D)
		}
		if o.Code+o.Table != 0 {
			code, table = o.Code, o.Table
		}
		switch o.Op {
		case "begin", "files", "edit":
		case "turn":
			d := j.observe(view())
			d.Message = message("start", o.Turn)
			d.Message.Prompt = hook.Note(j.Gate.Letter)
			j.record("hook.start", d)
			ok = j.Session == "busy"
		case "stop":
			if o.Receipt {
				id := j.Gate.Letter.ID
				task.Save(box+"done/"+task.Num(id)+".json", map[string]any{"letter": id, "how": "changed"})
			}
			d := j.observe(task.Snapshot{Code: before.Code, Table: before.Table}) // 停下的钩子到时，扫过的还是开头那一份
			d.Message = message("stop", o.Turn)
			j.record("hook.stop", d)
			ok = j.Session == "idle"
		case "prove":
			if ok = j.Stage == "verify"; ok {
				prove()
			}
		case "check":
			if ok = j.Stage == "check"; ok {
				d := at()
				d.Result = &result{Fails: []issue{}}
				j.record("check.result", d)
				open := []issue{}
				for _, p := range o.Open {
					open = append(open, issue{p, p + "的说明"})
				}
				d = at()
				d.Result = &result{Open: open}
				j.record("review.result", d)
			}
		case "reply":
			if ok = j.Stage == "appeal"; ok {
				d := at()
				d.Result = &result{Kept: &o.Kept}
				j.record("appeal.result", d)
			}
		case "answer":
			ok = control("answer", wait, "好")
		case "hold":
			ok = control("pause") // 题里没写“先停下”那一项，效果一样：暂停，题留着
		case "decide", "stuck":
			ok = control("decide", wait, o.Side)
		case "rework":
			ok = control("rework", wait, "再改改")
		case "contract":
			a := []string{task.Num(j.Gate.Contract + 1), "新约定"}
			if len(o.Drop) > 0 {
				a = append(a, "--drop", strings.Join(o.Drop, ","))
			}
			ok = control("contract", a...)
		case "pause", "resume":
			ok = control(o.Op)
		case "out", "back":
			ok = control("quota", o.Op)
		case "restart":
			was := string(task.JSON(j.State))
			if j = replay(true); string(task.JSON(j.State)) != was {
				return n, fmt.Sprintf("重放出来的不一样\n原来 %s\n重放 %s", was, task.JSON(j.State))
			}
			j.record("restart", facts{})
		default:
			t.Fatalf("不认得的操作 %q", o.Op)
		}
		settled := settle()
		if launch != j.Gate.Launch {
			sit() // 真的次序：先走完这一眼，才开新的座位
			settled = settle() && settled
		}
		trail = append(trail, fmt.Sprintf("%s 题=%s 申诉=%s 规格做了 %v", o.Op, task.JSON(o.Q), task.JSON(o.D), o.Acts))
		if want, got := string(task.JSON(o.Want)), string(task.JSON(outerState(j.Gate))); !ok || !settled || got != want {
			return n, fmt.Sprintf("照办了=%v，停得下来=%v，阶段 %q\n最近几步：\n  %s\n规格 %s\n外层 %s", ok, settled, j.Stage,
				strings.Join(trail[max(0, len(trail)-6):], "\n  "), want, got)
		}
	}
	return len(ops), ""
}
