//go:build fwtest

package main

import (
	"os"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func TestLateResultsLeaveTimeForProgress(t *testing.T) {
	t.Run("pending", checkObservationOrder)
	t.Run("submit", checkSubmitPacing)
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

func checkSubmitPacing(t *testing.T) {
	oldHome, oldDir := task.Home, task.Dir
	task.Home = t.TempDir()
	task.Dir = task.Home + "/"
	t.Cleanup(func() { task.Home, task.Dir = oldHome, oldDir })
	add := func(name string) {
		t.Helper()
		if err := os.WriteFile(task.Dir+name, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	add("read-after-submit")
	add("slow-rescan")
	if new(faultSchedule).waitForSubmit("start") {
		t.Fatal("waited outside a scripted replay")
	}
	add("pace-interruptions")
	var s faultSchedule
	if !s.waitForSubmit("start") || s.waitForSubmit("stop") || s.waitForSubmit("session") {
		t.Fatal("only the submit notification can start a wait")
	}
	start := task.Awake()
	paceAfterSubmit("start")
	if task.Awake()-start < 699 {
		t.Fatal("did not wait for the next notification")
	}
	if err := os.Mkdir(task.Dir+"in", 0700); err != nil {
		t.Fatal(err)
	}
	add("in/stop.json")
	paceAfterSubmit("start")
	if !pendingInput() {
		t.Fatal("pacing consumed the next notification")
	}
	add("killed")
	if s.waitForSubmit("start") || new(faultSchedule).waitForSubmit("start") {
		t.Fatal("paced recovery after interruption")
	}
}

func checkObservationOrder(t *testing.T) {
	oldHome, oldDir := task.Home, task.Dir
	task.Home = t.TempDir()
	task.Dir = task.Home + "/"
	t.Cleanup(func() { task.Home, task.Dir = oldHome, oldDir })
	marker := func(name string) {
		t.Helper()
		if err := os.WriteFile(task.Home+"/"+name, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	pending := func(name string) bool {
		_, err := os.Stat(task.Home + "/" + name)
		return err == nil
	}
	for _, flag := range []string{"pace-interruptions", "slow-rescan", "observe", "observe-job", "late-opening", "quiet-progress"} {
		marker(flag)
	}
	j := &runner{State: task.New(), job: &proc.JobRun{Kind: "review", Out: "one"}}
	var s faultSchedule
	if !s.enabled() {
		t.Fatal("inactive")
	}
	next := task.Awake() + 50
	s.afterPoll(j, next)
	if !pending("observe-job") {
		t.Fatal("released before a poll during the job")
	}
	started := task.Awake()
	s.afterRead(j, next)
	if task.Awake()-started < 1000 || !pending("observe-job") {
		t.Fatal("did not span a report interval")
	}
	j.job.Out = "two"
	s.afterPoll(j, next)
	if !pending("observe-job") {
		t.Fatal("wrong worker")
	}
	j.job.Out = "one"
	s.afterPoll(j, next)
	if pending("observe-job") {
		t.Fatal("did not release the waiting worker")
	}
	j.Opening, j.sentAt = true, task.Awake()
	if s.afterPoll(j, next) != next {
		t.Fatal("unexpected wait during review")
	}
	j.job.Kind = "check"
	if s.afterPoll(j, next) != j.sentAt+task.HookWait().Milliseconds() {
		t.Fatal("did not wait for the actual opening deadline")
	}
	j.Opening = false
	if s.afterPoll(j, next) != next {
		t.Fatal("waited after opening")
	}
	j.job = nil
	if !s.quietProgress {
		t.Fatal("inactive progress wait")
	}
	s.observe = false
	j.Unheard = map[string]map[string]task.Moment{"late": {"start": {}}}
	started = task.Awake()
	j.unheardSince = map[string]int64{"late": started}
	s.afterRead(j, next)
	if task.Awake()-started < 999 || len(j.Unheard) != 1 {
		t.Fatal("pending start did not get its original timeout before quiet poll")
	}
	j.Unheard = nil
	s.observe = true
	s.progressAt = task.Awake() + 6000
	s.afterRead(j, next)
	if s.progressAt == 0 {
		t.Fatal("reused quiet interval for another poll")
	}
	s.progressAt = task.Awake()
	started = task.Awake()
	s.afterRead(j, s.progressAt)
	if task.Awake()-started < 1000 || s.progressAt != 0 {
		t.Fatal("did not span one interval before the poll")
	}
	marker("observe-submit")
	j.Turn = "starting"
	started = task.Awake()
	s.beforeRead(j, next)
	if task.Awake()-started < 1000 || !pending("observe-submit") {
		t.Fatal("did not wait for progress before submit")
	}
	s.afterRead(j, next)
	s.afterPoll(j, next)
	if pending("observe-submit") {
		t.Fatal("did not release submit after the poll")
	}
	marker("observe-turn")
	j.Turn, s.turn = "new", "old"
	s.afterPoll(j, next)
	if !pending("observe-turn") {
		t.Fatal("wrong turn")
	}
	s.turn = "new"
	s.afterPoll(j, next)
	if pending("observe-turn") {
		t.Fatal("did not release the waiting writer")
	}
	marker("observe-turn")
	marker("killed")
	s.afterPoll(j, next)
	if !pending("observe-turn") {
		t.Fatal("paced recovery after interruption")
	}
}
