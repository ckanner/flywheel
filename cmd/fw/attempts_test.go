package main

import (
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func TestInterruptedAttemptsSurviveReplay(t *testing.T) {
	j := newJudge(t)
	task.Config.Order = "approved"
	task.Config.Limits = &task.Limits{Calls: 3}
	j.mailOp = "stop"
	task.Save(task.Dir+"mailbox.json", mailMine)
	t.Setenv("FW_TASK_ROOT", mailMine)
	j.record("restart", facts{})
	reserve := func(n int) {
		t.Helper()
		vars := j.callEnv(nil)
		t.Setenv("FW_CALL_BASE", strings.TrimPrefix(vars[0], "FW_CALL_BASE="))
		task.Role = "stage"
		defer func() { task.Role = "judge" }()
		for range n {
			if err := task.ReserveCall(); err != nil {
				t.Fatal(err)
			}
		}
	}
	reserve(1)
	// Simulate the ordinary certificate already included in the projection.
	j.track(event{Data: facts{Certificate: &task.Certificate{Calls: 1}}})
	before := j.Seq
	j.reconcileCalls()
	if j.Seq != before || j.Usage.Calls != 1 {
		t.Fatal("double count", j.Usage)
	}
	reserve(2)
	j.job = &proc.JobRun{}
	j.reconcileCalls()
	if j.Usage.Calls != 1 {
		t.Fatal("adopted a running batch")
	}
	// Lose both replies and restart before committing the ordinary result.
	j = replay(false)
	j.mailOp = "stop"
	j.reconcileCalls()
	if j.Usage.Calls != 3 || *j.callsLeft() != 0 || j.Usage.Reviews != 0 {
		t.Fatal(j.Usage)
	}
	n := j.Seq
	j = replay(false)
	j.mailOp = "stop"
	j.reconcileCalls()
	if n != j.Seq || j.Usage.Calls != 3 || !j.guardUsage(task.RuntimeNow()) || j.Service == nil || j.Service.Kind != task.Budget {
		t.Fatal(j.Usage, j.Service)
	}
	j.recoverService(true)
	if *j.callsLeft() != 3 {
		t.Fatal("wrong new allowance")
	}
	reserve(1)
	j.reconcileCalls()
	if j.Usage.Calls != 4 || *j.callsLeft() != 2 {
		t.Fatal(j.Usage)
	}
}

func TestUntrustedAttemptCountCannotStartClient(t *testing.T) {
	newJudge(t)
	task.Config.Limits = &task.Limits{Calls: 2}
	task.Save(task.Dir+"mailbox.json", mailMine)
	t.Setenv("FW_TASK_ROOT", mailMine)
	task.Role = "stage"
	defer func() { task.Role = "judge" }()
	t.Setenv("FW_CALL_BASE", "bad")
	if task.ReserveCall() == nil {
		t.Fatal("invalid start")
	}
	t.Setenv("FW_CALL_BASE", "7")
	if err := task.ReserveCall(); err != nil {
		t.Fatal(err)
	}
	if n, err := task.ReservedCalls(); err != nil || n != 8 {
		t.Fatal(n, err)
	}
	task.Save(task.Dir+"call-count.json", map[string]any{"Calls": 9, "Instance": task.Token()})
	if task.ReserveCall() == nil {
		t.Fatal("wrong instance")
	}
	task.Put(task.Dir+"call-count.json", []byte("{"), 0600)
	if task.ReserveCall() == nil {
		t.Fatal("broken count")
	}
}

func TestStudyAndReadyDraftWaitOutsideWork(t *testing.T) {
	j := newJudge(t)
	task.Config.Brief = "planning"
	tick := func(n int64) { j.track(event{Data: facts{Runtime: &task.Runtime{Boot: "boot", ActiveMS: n}}}) }
	j.Plan = &task.PlanState{Phase: task.Chatting, Version: "draft"}
	tick(1)
	j.Plan.Turn = "turn"
	tick(101)
	j.Plan = nil
	j.Study = &task.Investigation{Phase: task.Interrupted}
	tick(111)
	j.Study.Phase = task.Unreviewed
	tick(211)
	j.Study.Phase = task.Recheck
	tick(311)
	tick(321)
	if u := j.Usage; u.WorkMS != 20 || u.WaitMS != 300 {
		t.Fatal(u)
	}
}
