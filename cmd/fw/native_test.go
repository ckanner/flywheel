package main

import (
	"github.com/ckanner/flywheel/internal/task"
	"testing"
)

// Codex writes task_started before invoking its start hook. Claude runs Stop
// before learning whether another hook vetoes completion.
func TestNativeStopNeedsMatchingEnd(t *testing.T) {
	for _, which := range []string{"normal", "veto", "late", "other", "newer", "exit"} {
		t.Run(which, func(t *testing.T) {
			s, o := stepState(), stepObs()
			o.Now = stepMoment(12)
			line := func(kind string, n int64) sessionEvent {
				return sessionEvent{Kind: "line", LineKind: kind, Turn: "t", LineHow: "done", LinePos: &task.LinePos{Path: stepPath, Offset: n}}
			}
			call := func(e sessionEvent) { e.HookAlive = true; s = stepDo(s, e, o).State }
			call(line("start", 101))
			call(stepHook("start", "t", "first", stepPath, 14, 130))
			k := turnKey(stepGen, "t", stepSID)
			stop := stepHook("stop", "t", "last", stepPath, 17, 200)
			stop.Provisional = true
			call(stop)
			if s.Turn != "t" || s.LastGate.Open[k] == nil || s.LastGate.Pending[k].ID != "last" || s.End != 0 {
				t.Fatalf("closed before proof: %+v %s", s.LastGate, s.Turn)
			}
			switch which {
			case "exit":
				call(sessionEvent{Kind: "exited"})
				if len(s.LastGate.Pending) != 0 {
					t.Fatal("inherited a previous seat")
				}
				return
			case "veto":
				call(line("start", 207))
				stop.ID, stop.Born = "finally", stepMoment(20)
				call(stop)
				if s.Turn != "t" || s.LastGate.Pending[k].ID != "finally" {
					t.Fatal("veto ended or lost turn")
				}
			case "late":
				call(line("end", 120))
				if s.LastGate.Open[k] == nil {
					t.Fatal("accepted end before hook")
				}
				return
			case "other":
				e := line("end", 220)
				e.LinePos.Path = "/other"
				call(e)
				if s.LastGate.Open[k] == nil {
					t.Fatal("matched another transcript")
				}
				return
			case "newer":
				call(stepHook("start", "t", "human", stepPath, 18, 206))
				call(line("end", 220))
				if s.LastGate.Open[k] == nil {
					t.Fatal("erased later user input")
				}
				return
			}
			call(line("end", 220))
			if s.Turn != "" || s.LastGate.Open[k] != nil || len(s.LastGate.Pending) > 0 {
				t.Fatalf("confirmed end did not settle: %+v %s", s.LastGate, s.Turn)
			}
		})
	}
}
