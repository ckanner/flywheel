package main

import (
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestRequiresTwoSilentSignals(t *testing.T) {
	w := quietWatch{}
	for _, s := range []struct {
		at         int64
		key, frame string
		offset     int64
		inactive   bool
	}{
		{0, "a", "X", 10, false}, {1000, "a", "X", 11, false}, {1999, "a", "X", 11, false},
		{2000, "a", "Y", 11, false}, {3000, "b", "Y", 11, false}, {4000, "b", "", 11, false},
		{5000, "b", "Y", 11, false}, {5999, "b", "Y", 11, false}, {6000, "b", "Y", 11, true},
		{1, "b", "Y", 11, false}, {1000, "b", "Y", 11, false}, {1001, "b", "Y", 11, true},
	} {
		if w.inactive(s.at, 1000, s.key, s.frame, s.offset) != s.inactive {
			t.Fatal(s, w)
		}
	}
}
func TestBudgetNeedsHumanExtension(t *testing.T) {
	for _, byTime := range []bool{false, true} {
		j := newJudge(t)
		task.Config.Limits = &task.Limits{Calls: 2, Work: 2}
		u := &task.Usage{Mode: "wait", Clock: task.Runtime{Boot: "a", ActiveMS: 1}, Turns: 1}
		j.Usage = u
		now := task.Runtime{Boot: "a", ActiveMS: 100001}
		*u = u.Measured(now)
		if j.guardUsage(now) || u.WorkMS != 0 || *j.callsLeft() != 1 {
			t.Fatal(u)
		}
		u.Mode = "work"
		now.ActiveMS += 1999
		*u = u.Measured(now)
		if j.guardUsage(now) {
			t.Fatal("early")
		}
		if byTime {
			now.ActiveMS++
		} else {
			u.Calls++
		}
		*u = u.Measured(now)
		if !j.guardUsage(now) || j.Service == nil || j.Service.Kind != task.Budget || !j.Gate.Paused {
			t.Fatal(j.Service)
		}
		j.recoverService(true)
		if j.Gate.Paused || j.Service != nil || j.Granted != u.Spent() || j.guardUsage(now) || *j.callsLeft() != 2 {
			t.Fatal(j.Granted, j.Service)
		}
	}
}

// The turn or worker can finish between the poll's first limit check
// and the next gate decision. Resume must keep the unissued work.
func TestBudgetBeforeNextLetter(t *testing.T) {
	for _, byTurn := range []bool{true, false} {
		j := newJudge(t)
		task.Config.Limits = &task.Limits{Calls: 1}
		j.Usage = &task.Usage{Mode: "work"}
		if byTurn {
			j.Turn = "last"
			j.Usage.Turns = 1
		}
		if j.guardUsage(task.RuntimeNow()) {
			t.Fatal("blocked before the last result")
		}
		if byTurn {
			j.Turn = ""
		} else {
			j.Usage.Calls++
		}
		d, tree := facts{Code: "A"}, task.Snapshot{Code: "A"}
		j.advance(d, tree)
		if j.Service == nil || j.Service.Kind != task.Budget || !j.Gate.Paused || j.Gate.Letter != nil {
			t.Fatalf("expected a budget stop before dispatch, got %+v, %+v", j.Service, j.Gate.Letter)
		}
		j.recoverService(true)
		j.advance(d, tree)
		if j.Service != nil || j.Gate.Paused || j.Gate.Letter == nil || j.Gate.Letter.State != "knocked" || j.Granted.Calls != 1 {
			t.Fatal("explicit allowance did not resume the same work")
		}
	}
}
