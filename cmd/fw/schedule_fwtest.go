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
	checked, active, ready, slow, lateReview bool
	lateJobs                                 bool
	review, deferred                         string
	last                                     int
	waited                                   string
	turn                                     string
}

func (s *faultSchedule) enabled() bool {
	if !s.checked {
		s.checked = true
		_, e := os.Stat(task.Home + "/pace-interruptions")
		s.active = e == nil
		if s.active {
			_, err := os.Stat(task.Home + "/slow-rescan")
			s.slow = err == nil
			_, err = os.Stat(task.Home + "/late-review")
			s.lateReview = err == nil
			_, err = os.Stat(task.Home + "/late-jobs")
			s.lateJobs = err == nil
		}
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
	if !s.active || !s.enabled() || j.Stopped {
		return
	}
	// A second start notification may still be waiting for its one-second
	// match. Let that real interval finish before starting another job.
	// Otherwise an identical notification expires during verify on one host
	// and during appeal on another. Inbox input always interrupts this wait.
	// Keep the immediate observation on an alternate retry.
	if j.Turn == "" && j.job == nil && (!s.slow || s.lateJobs) {
		var until int64
		for k := range j.Unheard {
			until = max(until, j.unheardSince[k]+1000)
		}
		if until > 0 {
			if ms := until - task.Awake(); ms > 0 && ms <= 1000 {
				s.awaitInput(time.Duration(ms) * time.Millisecond)
			}
		}
	}
	if j.Turn == "" || s.turn == j.Turn {
		return
	}
	s.turn = j.Turn
	s.awaitInput(350 * time.Millisecond)
	s.awaitTick(next)
}

// Let the real "open" request reach the existing readiness responder before
// the first poll. The responder still has to check the actual generation.
func (s *faultSchedule) readyWait() time.Duration {
	if !s.ready && s.enabled() {
		return 265 * time.Millisecond
	}
	return time.Millisecond
}
func (s *faultSchedule) afterReady() {
	if s.ready || !s.enabled() {
		return
	}
	s.ready = true
	for end := time.Now().Add(45 * time.Millisecond); time.Now().Before(end) && s.enabled() && !task.Orphaned(); {
		entries, e := os.ReadDir(task.Dir + "in/probe")
		if e != nil || len(entries) == 0 {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// In a retry run, allow a genuinely idle interval following a passing
// review. Keep accepting probes and control input. A late periodic progress
// write can then be reached even on a host where the check cost most of the
// quiet period. No deadline, event, clock reading or kill criterion changes.
func (s *faultSchedule) afterPoll(j *runner, next int64) int64 {
	// A fast worker can finish before the next periodic progress write.
	// On selected retries leave each result pending across one real report
	// interval. The inbox, probes and worker keep running. Never slide the
	// deadline forward on subsequent polls of the same invocation.
	if job := j.job; s.lateJobs && job != nil && job.Out != s.deferred && !j.Stopped && s.enabled() {
		switch job.Kind {
		case "check", "review", "verify", "appeal":
			s.deferred = job.Out
			next = max(next, task.Awake()+1050)
		}
	}
	// A review may finish on either side of the quiet interval. A fast
	// replay must also exercise a result collected after that interval.
	// New inbox items still interrupt the wait in the ordinary way.
	if s.lateReview && j.job != nil && j.job.Kind == "review" && s.review != j.job.Out && !j.Stopped && s.enabled() {
		s.review = j.job.Out
		return max(next, j.LastGate.Stir+task.QuietWait().Milliseconds())
	}
	if !s.slow || j.Rounds <= s.last || !s.enabled() || j.Stopped || j.Gate.Paused || j.Gate.Done || !j.awaitingQuiet(facts{}, j.currentView()) {
		return next
	}
	s.last = j.Rounds
	return max(next, task.Awake()+task.QuietWait().Milliseconds()+300)
}

// On a loaded host the open client's first status probe can be answered
// before the judge has recorded restart. Give the real listener that same
// opportunity on one of the retry schedules. It still has to receive and
// answer the correct generation's request. Never create a probe or reply.
func paceReplayStart() {
	var s faultSchedule
	if s.enabled() && s.slow && !s.lateJobs {
		s.awaitInput(350 * time.Millisecond)
	}
}
