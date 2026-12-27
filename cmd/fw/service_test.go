package main

import (
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
	"slices"
	"testing"
)

func TestProviderWaitIsSeparate(t *testing.T) {
	j := newJudge(t)
	s := j.State
	s.Hold("user", true)
	sample := task.Sample{Door: "codex", Capacity: task.Capacity{Week: &task.Window{Percent: 100, Reset: 100}}, Fault: &task.Failure{Door: "codex", Kind: task.Limited}}
	j.record("provider.meter", facts{Sample: &sample})
	if s.Service == nil || s.Service.Kind != task.Quota || s.Service.Reset != 100 || !slices.Contains(s.Held, "provider") {
		t.Fatal(s.Service, s.Held)
	}
	now := task.RuntimeNow()
	j.finishProbe(*s.Service, seat.Availability{Capacity: task.Capacity{Short: &task.Window{Percent: 3}}}, now)
	if s.Service == nil {
		t.Fatal("missing window resumed")
	}
	j.finishProbe(*s.Service, seat.Availability{Capacity: task.Capacity{Short: &task.Window{Percent: 1}}}, now)
	if s.Service == nil {
		t.Fatal("a later incomplete probe forgot the original exhausted window")
	}
	j.finishProbe(*s.Service, seat.Availability{Capacity: task.Capacity{Week: &task.Window{Percent: 0}}}, now)
	if s.Service != nil || !s.Gate.Paused || !slices.Equal(s.Held, []string{"user"}) || s.Reopen != "dev" {
		t.Fatal(s.Service, s.Held, s.Reopen)
	}
	v := replay(false).State
	if v.Service != nil || v.Meters["codex"].Capacity.Week.Percent != 0 || v.Retrying == nil {
		t.Fatal(v.Service, v.Meters)
	}
}

func TestProviderBackoffBounded(t *testing.T) {
	for _, x := range []struct {
		kind string
		n    int
	}{{task.Server, 4}, {task.Network, 4}, {task.Limited, 4}, {task.Timeout, 4}, {task.Filter, 1}, {task.ContextFull, 1}, {task.Invalid, 0}, {task.Unknown, 0}} {
		j := newJudge(t)
		now := task.Runtime{Boot: "a", ActiveMS: 5000}
		for i := 0; i <= x.n; i++ {
			fail := task.Failure{Door: "claude", Kind: x.kind}
			j.record("provider.meter", facts{Sample: &task.Sample{Door: "claude", Fault: &fail}})
			b := j.Service
			if b == nil || b.Count != i+1 {
				t.Fatal(x, i, b)
			}
			if i == x.n && b.Delay() != 0 {
				t.Fatal("unbounded", x)
			}
			j.checkService(now) // reset on reboot
			if i == x.n {
				break
			}
			now.ActiveMS += b.Delay() - 1
			j.checkService(now)
			if j.Service == nil {
				t.Fatal("early", x, i)
			}
			now.ActiveMS++
			j.checkService(now)
			if j.Service != nil || j.Gate.Paused {
				t.Fatal(x, i, j.Service)
			}
		}
		if !j.Gate.Paused || j.Gate.Upgraded || j.Gate.Launch != 1 {
			t.Fatal(x, j.Gate)
		}
	}
}
