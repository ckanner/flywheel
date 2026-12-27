//go:build fwtest

package main

import (
	"os"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/task"
)

// An unloaded reference machine and a fully loaded kill machine can see
// different interleavings of exactly the same commands. Give independent
// processes the same opportunities to finish *before* the observation. Only
// delay this observer. Never change the clock, insert an event, consume a
// request, or choose the outcome of a client, a job or a kill.
type faultSchedule struct {
	checked, active bool
	waited          string
	turn            string
}

func (s *faultSchedule) enabled() bool {
	if !s.checked {
		s.checked = true
		_, e := os.Stat(task.Home + "/pace-interruptions")
		s.active = e == nil
	}
	if !s.active {
		return false
	}
	if _, e := os.Stat(task.Home + "/killed"); !os.IsNotExist(e) {
		s.active = false
	}
	return s.active
}

func pendingInput() bool {
	entries, _ := os.ReadDir(task.Dir + "in")
	for _, f := range entries {
		if strings.HasSuffix(f.Name(), ".json") {
			return true
		}
	}
	return false
}

// Check and review finish asynchronously. A queue invocation also starts the
// next turn. Its submit request belongs to that same observation. For a
// delivered page the controller submits a real response through fw ctl.
func (s *faultSchedule) beforeRead(j *runner, next int64) {
	if !s.enabled() || j.Stopped || j.Gate.Done || task.Orphaned() {
		return
	}
	if job := j.job; job != nil && !job.Done() {
		for end := time.Now().Add(2 * time.Second); !job.Done() && time.Now().Before(end) && s.enabled() && !task.Orphaned(); {
			time.Sleep(3 * time.Millisecond)
		}
	}
	var key string
	switch {
	case j.job != nil && j.job.Kind == "queue":
		key = "queue/" + j.job.Out
	case j.Gate.Wait != nil:
		key = "control/" + string(task.JSON(j.Gate.Wait))
	case j.Opening:
		key = "launch/" + task.Num(j.Gate.Launch)
	case hook.Pending(j.State) && j.Knock == j.Gate.Letter.Knock && j.Turn == "":
		key = "submit/" + string(task.JSON(j.Gate.Letter))
	}
	if key != "" && key != s.waited {
		s.waited = key
		s.awaitInput(350 * time.Millisecond)
	}
	// Catch request and tick on one pass, including when a fast client has
	// already replied. Do not postpone startup, teardown or failure retries.
	if pendingInput() {
		s.awaitTick(next)
	}
}

func (s *faultSchedule) awaitInput(wait time.Duration) {
	for end := time.Now().Add(wait); time.Now().Before(end) && !pendingInput() && s.enabled() && !task.Orphaned(); {
		time.Sleep(3 * time.Millisecond)
	}
}
func (s *faultSchedule) awaitTick(next int64) {
	if ms := next - task.Awake(); ms > 0 && ms <= task.PollWait().Milliseconds() {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
}

// Submit is synchronous. Once its reply is published, let the scripted
// client finish typing and send Stop. The ordinary transcript scan then
// observes the final line, and the next inbox pass still handles the hook.
func (s *faultSchedule) afterRead(j *runner, next int64) {
	if !s.active || j.Turn == "" || s.turn == j.Turn || !s.enabled() || j.Stopped {
		return
	}
	s.turn = j.Turn
	s.awaitInput(350 * time.Millisecond)
	s.awaitTick(next)
}
