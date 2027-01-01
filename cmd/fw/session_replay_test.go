package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

// 裁判死了重放出来的，和它活着时算出来的要一样：每走一步比一回。最后一次动静是醒着的钟，本来就不恢复，不在比的里面。
func TestReplayWalksTheSameSteps(t *testing.T) {
	hook := func(op, turn, id string, born int64) sessionEvent {
		e := stepHook(op, turn, id, stepPath, born, 100)
		e.HookAlive = true
		return e
	}
	k := turnKey(stepGen, "一", stepSID)
	line := sessionEvent{Kind: "line", LineKind: "end", Turn: "一", LineHow: "done", LinePos: &task.LinePos{Path: stepPath, Offset: 120}}
	gone := hook("start", "一", "钩一", 500)
	gone.HookAlive = false
	bad := hook("start", "二", "坏二", 600)
	bad.ChatSize, bad.Lack = nil, "size"
	for name, steps := range map[string][]sessionEvent{
		"开始又停":         {hook("start", "一", "钩一", 500), hook("stop", "一", "钩二", 700)},
		"记录里写了结束":      {hook("start", "一", "钩一", 500), line},
		"没着落的等满一秒":     {gone, {Kind: "tick", Since: map[string]int64{k: 1}}},
		"结束没有凭据，按了合并":  {{Kind: "page", Born: stepMoment(800), PageWait: &gate.Wait{Kind: "deliver", ID: 1}}},
		"坏开始，按了合并，又继续": {bad, {Kind: "page", Born: stepMoment(800), PageWait: &gate.Wait{Kind: "deliver", ID: 1}}, {Kind: "resume", Born: stepMoment(900), Seen: []string{"坏二"}}},
	} {
		t.Run(name, func(t *testing.T) {
			j := newJudge(t)
			j.record("restart", facts{})
			j.Thread, j.Transcript, j.Paths = stepSID, stepPath, map[string]string{stepSID: stepPath}
			j.Gate.Wait = &gate.Wait{Kind: "deliver", ID: 1}
			if name == "结束没有凭据，按了合并" { // 外层看着闲，关的账上还开着一轮
				j.LastGate.Open = map[string]*task.LastOpen{k: {SID: stepSID, Turn: "一", When: stepMoment(400), Heard: true}}
			}
			from := task.JSON(j.State)
			for i, e := range steps {
				o := stepObs()
				j.LastGate.Stir -= 10_000 // 当作安静早就满了
				j.record("session.step", facts{Session: &sessionStepData{Event: e, Obs: o}})
				again := &runner{State: task.New()}
				task.Must(json.Unmarshal(from, again.State))
				// The initial state is synthetic. Only apply the recorded
				// session steps, but account for every byte in the durable log,
				// including the restart before the fixture was installed.
				raw := task.Events(false)
				for _, l := range splitEvents(raw) {
					if l.Kind == "session.step" {
						again.apply(&l)
						again.Seq = l.Seq
					}
				}
				again.EventsBytes = int64(len(raw))
				live, replayed := stateFields(j.State), stateFields(again.State)
				for f := range live {
					if live[f] != replayed[f] {
						t.Errorf("第 %d 步（%s）以后，%s 活着是 %s，重放出来是 %s", i+1, e.Kind, f, live[f], cutTo(replayed[f]))
					}
				}
				for f := range replayed {
					if _, ok := live[f]; !ok {
						t.Errorf("第 %d 步（%s）以后，%s 活着没有，重放出来是 %s", i+1, e.Kind, f, cutTo(replayed[f]))
					}
				}
			}
		})
	}
}

func cutTo(s string) string {
	if len(s) > 200 {
		return s[:200]
	}
	return s
}

func stateFields(s *task.State) map[string]string {
	var m map[string]json.RawMessage
	task.Must(json.Unmarshal(task.JSON(s), &m))
	out := map[string]string{}
	for k, v := range m {
		out[k] = string(v)
	}
	return out
}

func splitEvents(b []byte) (all []event) {
	for l := range bytes.Lines(b) {
		var e event
		task.Must(json.Unmarshal(l, &e))
		all = append(all, e)
	}
	return all
}

// 记录变了停下来，你看过、按了继续：那一处停要放开，不能还停着没人说为什么。
func TestResumeLiftsTheStopForAChangedTranscript(t *testing.T) {
	s := stepDo(stepState(), sessionEvent{Kind: "rewrite", RewritePath: stepPath}, stepObs()).State
	if !s.Stuck || !s.Gate.Paused {
		t.Fatal("没摆成：记录变了却没停")
	}
	s = stepDo(s, sessionEvent{Kind: "resume", Born: stepMoment(2000)}, stepObs()).State
	if s.Stuck || s.Gate.Paused || len(s.Held) != 0 {
		t.Errorf("按了继续，还停着 %v，Stuck=%v，Paused=%v", s.Held, s.Stuck, s.Gate.Paused)
	}
}

// 认下变了的记录，只解开因为它停的那一样：你自己按的暂停还在，等你自己按继续（BL12）。
func TestAdoptingATranscriptKeepsYourPause(t *testing.T) {
	s := stepDo(stepState(), sessionEvent{Kind: "pause", Born: stepMoment(900)}, stepObs()).State
	s = stepDo(s, sessionEvent{Kind: "rewrite", RewritePath: stepPath}, stepObs()).State
	if !slices.Contains(s.Held, "user") || !slices.Contains(s.Held, "read") {
		t.Fatalf("没摆成：停着 %v", s.Held)
	}
	s = stepDo(s, sessionEvent{Kind: "adopt"}, stepObs()).State
	if !slices.Equal(s.Held, []string{"user"}) || !s.Gate.Paused {
		t.Errorf("该只剩你按的暂停，实际停着 %v，Paused=%v", s.Held, s.Gate.Paused)
	}
}
