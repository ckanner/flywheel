package main

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// s3State 跑一次 fw ctl state 打印的那一段，读回来。输出不是合法 JSON 就算不过。
func s3State(t *testing.T) map[string]any {
	t.Helper()
	r, w, err := os.Pipe()
	task.Must(err)
	stdout := os.Stdout
	os.Stdout = w
	func() {
		defer func() { os.Stdout = stdout }()
		printState()
	}()
	w.Close()
	out, _ := io.ReadAll(r)
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("fw ctl state 打的不是合法 JSON：%v\n%s", err, out)
	}
	return got
}

// s3Live 把父子登记都写成活着的，子的那一份说自己是 gen 这一代。没有人答话。
func s3Live(gen task.Generation) {
	me := proc.Self()
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: me, Gen: "p1", JudgeGen: "j1"})
	task.Save(task.Dir+"judge.json", proc.Judge{Record: me, Parent: me, RunGen: "p1", Gen: gen, Since: task.Now(), Recovered: task.Now()})
}

// s8Busy 是在场、可主循环正忙着（比如等一条很慢的 git）的裁判：旁听的答得出在哪一步。
func s8Busy() func() {
	s3Live("j1")
	var j proc.Judge
	task.Must(task.ReadJSON(task.Dir+"judge.json", &j))
	stop := j.Listen()
	j.Enter("轮询")
	return stop
}

// 第 3 段：裁判已经不在了，fw ctl state 照样给最后写下的现状，但要标明这是最后快照，不是现在。
func TestStateMarksDeadJudgeSnapshot(t *testing.T) {
	j := newJudge(t)
	j.Line = "在写 · 第 1 次"
	task.Save(task.Dir+"state.json", j.State)
	cases := []struct {
		name string
		set  func() func()
		snap bool
	}{
		{"没有父子登记", func() func() { return func() {} }, true},
		{"父子不是同一次启动", func() func() { s3Live("j0"); return func() {} }, true},
		{"父进程已经没了", func() func() {
			s3Live("j1")
			task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Record{PID: os.Getpid(), Born: 1}, Gen: "p1", JudgeGen: "j1"})
			return func() {}
		}, true},
		{"在场，答得出能办事", func() func() { return fakeReady("") }, false},
		{"在场，正等一条很慢的命令", s8Busy, false},
		{"登记都在，一时没人答", func() func() { s3Live("j1"); return func() {} }, false},
	}
	for _, c := range cases {
		os.Remove(task.Dir + "run.json")
		os.Remove(task.Dir + "judge.json")
		stop := c.set()
		got := s3State(t)
		stop()
		if got["snapshot"] != c.snap || got["line"] != j.Line {
			t.Errorf("%s：snapshot 该是 %v，看到 %v；现状该照旧是 %q，看到 %q", c.name, c.snap, got["snapshot"], j.Line, got["line"])
		}
		if warn, _ := got["Warning"].(string); strings.Contains(c.name, "没人答") != strings.Contains(warn, "尚未确认") {
			t.Errorf("%s：没问到的才说还没确认，说的是 %q", c.name, warn)
		}
	}
}

// 第 3 段：现状文件没了、事件又重放不出来：不崩，照样打合法的 JSON，说清重放坏在哪，要你来；
// 有还没恢复的故障时，先说那个故障。
func TestStateShowsFailureWhenReplayBreaks(t *testing.T) {
	newJudge(t)
	task.Config.Segments = 1
	task.Save(task.Dir+"spec.json", task.Config)
	task.Put(task.Dir+"events.jsonl", []byte(`{"seq":1,"kind":"restart","data":{}}`+"\n"+`{"seq":"坏的"}`+"\n"), 0o600)
	got := s3State(t)
	if got["needs_you"] != true || got["line"] != "无法重建现状" || !strings.Contains(got["Problem"].(string), "重放") || got["snapshot"] != true {
		t.Fatalf("重放坏了，现状没说清：%v", got)
	}
	f := proc.Failure{Role: "judge", Phase: "重放 events.jsonl", Reason: "坏的事件", Count: 3, Held: true, At: task.Now()}
	task.Save(task.Dir+"failure.json", f)
	got = s3State(t)
	fail, _ := got["failure"].(map[string]any)
	if got["needs_you"] != true || got["line"] != f.String() || fail == nil || fail["Phase"] != f.Phase || fail["Reason"] != f.Reason {
		t.Fatalf("有没恢复的故障，现状该先说它：%v", got)
	}
}

// 第 3 段：故障已经恢复、父子都在：不是最后快照，旧故障留着给你查，但不再当成现在要你来。
func TestStateKeepsRecoveredFailure(t *testing.T) {
	j := newJudge(t)
	j.Line = "在写 · 第 1 次"
	task.Save(task.Dir+"state.json", j.State)
	defer fakeReady("")()
	task.Save(task.Dir+"failure.json", proc.Failure{Role: "judge", Phase: "轮询", Reason: "崩过一次", Count: 1, At: task.Now() - 5000, Recovered: task.Now()})
	got := s3State(t)
	if got["snapshot"] != false || got["needs_you"] != false || got["line"] != j.Line || got["failure"] == nil {
		t.Fatalf("恢复了的旧故障被当成了现在的：%v", got)
	}
}

// 登记对、人活着，只是这一下没答上（机器忙）：不能说它不在，也不能当没事，要说一句还没确认；原来的提醒照留。
func TestStateUnansweredJudgeIsUncertain(t *testing.T) {
	j := newJudge(t)
	j.Line = "在写 · 第 1 次"
	task.Save(task.Dir+"state.json", published{State: j.State, Warning: "原来的提醒"})
	s3Live("j1")
	got := s3State(t)
	warning, _ := got["Warning"].(string)
	if got["snapshot"] != false || got["line"] != j.Line || !strings.Contains(warning, "尚未确认") || !strings.Contains(warning, "原来的提醒") {
		t.Fatalf("没答上的裁判，现状说成了 %v", got)
	}
}
