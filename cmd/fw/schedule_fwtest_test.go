//go:build fwtest

package main

import (
	"os"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func TestLateResultsLeaveTimeForProgress(t *testing.T) {
	old := task.Home
	task.Home = t.TempDir()
	t.Cleanup(func() { task.Home = old })
	marker := func(name string) {
		t.Helper()
		if err := os.WriteFile(task.Home+"/"+name, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	j := &runner{State: &task.State{}, job: &proc.JobRun{Kind: "check", Out: "one"}}
	unchanged := func(s *faultSchedule) {
		t.Helper()
		next := task.Awake() + 50
		if s.afterPoll(j, next) != next {
			t.Fatalf("unexpected delay for %v", j.job)
		}
	}
	marker("pace-interruptions")
	unchanged(new(faultSchedule))
	marker("late-jobs")
	var s faultSchedule
	if !s.enabled() {
		t.Fatal("pacing not active")
	}
	for _, kind := range []string{"check", "review", "verify", "appeal", "check"} {
		j.job.Kind, j.job.Out = kind, j.job.Out+"x"
		at := task.Awake()
		next := s.afterPoll(j, at+50)
		if next < at+1000 || next > task.Awake()+1100 {
			t.Fatalf("%s: next poll in %dms", kind, next-at)
		}
		unchanged(&s) // still the same invocation, even if observed twice
	}
	j.job.Kind, j.job.Out = "queue", "submit"
	unchanged(&s)
	j.job.Kind, j.job.Out = "check", "slow"
	later := task.Awake() + 5000
	if s.afterPoll(j, later) != later {
		t.Fatal("brought an existing deadline forward")
	}
	j.job.Out = "stopping"
	j.Stopped = true
	unchanged(&s)
	j.Stopped = false
	marker("killed")
	unchanged(&s)
}
