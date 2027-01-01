package main

import (
	"slices"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

// 这几条只看纯判断和重放，不起进程。场面都照 testdata/model.py 里同名的那一步写。

const (
	stepGen  = task.Generation("g1")
	stepPath = "/记录/甲.jsonl"
	stepSID  = "会话甲"
)

func stepMoment(n int64) task.Moment { return task.Moment{Boot: "开机一", Born: n} }

func stepState() *task.State {
	s := task.New()
	s.Thread, s.Transcript = stepSID, stepPath
	s.Paths = map[string]string{stepSID: stepPath}
	s.Chats[stepPath] = task.Cursor{Path: stepPath, Offset: 100, Line: 3}
	s.Boots = []string{"开机一"}
	return s
}

func stepObs() sessionObs {
	return sessionObs{Gen: stepGen, Launch: 1, Awake: 60_000, QuietMS: 5000, Now: stepMoment(1000), ChatExists: true, ChatSize: 400}
}

func stepHook(op, turn, id, path string, born, size int64) sessionEvent {
	return sessionEvent{Kind: "hook", ID: id, Op: op, SID: stepSID, Turn: turn, Path: path, ChatSize: &size, Born: stepMoment(born), SeatGen: stepGen, Launch: 1}
}

func stepDo(s *task.State, e sessionEvent, o sessionObs) sessionOutput {
	return sessionStep(sessionInput{State: s, Event: e, Obs: o})
}

// 因为闸停着问人，这时客户端退了、换了一代：要护的没了，停也跟着解开（模型 look 里“客户端换了”那一句）。你自己按的暂停不动。
func TestExitLiftsTheStopItAskedFor(t *testing.T) {
	for _, user := range []bool{false, true} {
		s := stepState()
		if user {
			s.Hold("user", true)
		}
		s.Doubt, s.Asked = []string{"坏一"}, true
		s.Hold("hook", true)
		got := stepDo(s, sessionEvent{Kind: "exited"}, stepObs()).State
		if slices.Contains(got.Held, "hook") || slices.Contains(got.Held, "user") != user || got.Gate.Paused != user {
			t.Errorf("你按过暂停=%v：客户端换了代，还停着 %v，Paused=%v", user, got.Held, got.Gate.Paused)
		}
	}
}

// 同一个启动号再开一格，接回原来的会话：还是那一份记录，以前写的都算历史，从末尾接着读（模型 exited）。
func TestExitKeepsReadingTheSameTranscript(t *testing.T) {
	o := stepObs()
	got := stepDo(stepState(), sessionEvent{Kind: "exited"}, o).State
	if got.Transcript != stepPath || got.Paths[stepSID] != stepPath || got.Chats[stepPath].Offset != o.ChatSize {
		t.Errorf("换代以后读的是 %q，登记的是 %q，那一份读到 %d，要从 %d 接着读", got.Transcript, got.Paths[stepSID], got.Chats[stepPath].Offset, o.ChatSize)
	}
}

// 记一条动静进流水，安静就得从这一刻重新等。重放出来的不算。
func TestARecordedStirIsNotQuiet(t *testing.T) {
	step := func(e sessionEvent) facts { return facts{Session: &sessionStepData{Event: e, Obs: stepObs()}} }
	stop := stepHook("stop", "一", "甲", stepPath, 5, 10)
	stop.HookAlive = true
	at, size := stepMoment(5), int64(10)
	for name, c := range map[string]struct {
		kind string
		d    facts
	}{
		"钩子":  {"session.step", step(stop)},
		"记录":  {"session.step", step(sessionEvent{Kind: "line", LineKind: "end", Turn: "一", LineHow: "done", LinePos: &task.LinePos{Path: stepPath, Offset: 120}})},
		"坏钩子": {"hook.bad", facts{ID: "甲", Message: &task.Message{Op: "stop", Session: stepSID, Turn: "一", Path: stepPath}, Moment: &at, ChatSize: &size}},
	} {
		j := newJudge(t)
		j.record("restart", facts{})
		j.Thread, j.Transcript, j.Paths = stepSID, stepPath, map[string]string{stepSID: stepPath}
		j.LastGate.Stir -= 100_000 // 当作安静早就满了
		was := task.Awake()
		j.record(c.kind, c.d)
		if lack := lastLacks(&j.LastGate, task.Awake(), 60_000); lack != "安静" || j.LastGate.Stir < was {
			t.Errorf("%s：刚有过动静，还缺的却是 %q（最后一次动静 %d，现在 %d）", name, lack, j.LastGate.Stir, was)
		}
	}
}

// 你看过变了的记录、按了继续，没着落的那几轮往回翻看不清：照坏开始问人，就不再留在没着落里（模型 adopt 的最后一行）。
func TestAdoptedUnclearTurnIsAskedOnce(t *testing.T) {
	s := stepState()
	k := turnKey(stepGen, "二", stepSID)
	s.Stuck, s.Odd = true, map[string]bool{stepPath: true}
	s.Unheard = map[string]map[string]task.Moment{k: {"钩二": stepMoment(9)}}
	got := stepDo(s, sessionEvent{Kind: "adopt", Dim: true, UnheardIDs: []string{"钩二"}, Since: map[string]int64{k: 1}}, stepObs()).State
	if !slices.Equal(got.Doubt, []string{"钩二"}) || len(got.Unheard) != 0 {
		t.Errorf("问的是 %v，没着落的还有 %v", got.Doubt, got.Unheard)
	}
}

// 你看过变了的记录、按了继续：写着的都是历史，从现在的末尾接着读。挪位置是走这一步的事，不留给叫它的人（模型 adopt 的头一行）。
func TestAdoptedTranscriptIsReadFromItsEnd(t *testing.T) {
	s := stepState()
	s.Stuck, s.Odd = true, map[string]bool{stepPath: true}
	s.Chats = map[string]task.Cursor{stepPath: {Path: stepPath, Offset: 999}}
	o := stepObs()
	o.ChatExists, o.ChatSize = true, 321
	got := stepDo(s, sessionEvent{Kind: "adopt"}, o).State
	if c := got.Chats[stepPath]; c.Offset != 321 || got.Stuck || got.Odd[stepPath] {
		t.Errorf("该从 321 接着读，实际读到 %d；还停着=%v，还算变了=%v", c.Offset, got.Stuck, got.Odd[stepPath])
	}
}

// 隔离的那一代收干净、起了新客户端：不再隔离，新客户端的话才算数（模型 look 里“旧组核空”那一段）。
func TestIsolationEndsWithTheNewClient(t *testing.T) {
	s := stepState()
	s = stepDo(s, sessionEvent{Kind: "leaving"}, stepObs()).State
	if !s.Isolated {
		t.Fatal("没摆成：启动号变了却没隔离")
	}
	o := stepObs()
	o.Gen, o.Launch = "g2", 2
	s = stepDo(s, sessionEvent{Kind: "exited"}, o).State
	e := stepHook("start", "一", "新一", stepPath, 2000, 400)
	e.SeatGen, e.Launch, e.HookAlive = "g2", 2, true
	s = stepDo(s, e, o).State
	s = stepDo(s, sessionEvent{Kind: "line", LineKind: "end", Turn: "一", LineHow: "done", LinePos: &task.LinePos{Path: stepPath, Offset: 420}}, o).State
	if s.Isolated || s.End == 0 {
		t.Errorf("新客户端干完了一轮，还隔离着=%v，看见它结束了=%v", s.Isolated, s.End != 0)
	}
}

// 结束是几时看见的，要拿观察里的“现在”，宽限从那一刻数起。
func TestAnEndIsStampedWhenSeen(t *testing.T) {
	s := stepState()
	e := stepHook("start", "一", "钩一", stepPath, 500, 100)
	e.HookAlive = true
	s = stepDo(s, e, stepObs()).State
	s = stepDo(s, sessionEvent{Kind: "line", LineKind: "end", Turn: "一", LineHow: "done", LinePos: &task.LinePos{Path: stepPath, Offset: 120}}, stepObs()).State
	if s.End <= 1 {
		t.Errorf("结束记成了 %d，宽限一算就过了", s.End)
	}
}
