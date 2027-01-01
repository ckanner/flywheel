package proc

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// A find can still be between probes when a new judge claims its panes.
// Give the first real request a chance before the first blocking poll.
// Phase announcements alone must never count as an answer.
func TestFirstPollServesPendingFind(t *testing.T) {
	r, j := s8Home(t)
	synctest.Test(t, func(t *testing.T) {
		stop := j.Listen()
		defer stop()
		got := make(chan Answer, 1)
		go func() {
			time.Sleep(40 * time.Millisecond)
			got <- r.Ask()
		}()
		j.AnswerBeforePoll(Answer{Ready: true, CleanupHold: true}, time.Millisecond)
		if a := <-got; !a.Ready || !a.CleanupHold || a.JudgeGen != j.Gen {
			t.Fatalf("first poll missed a pending request: %+v", a)
		}
		// The longer receive window is confined to the initial transition.
		start := time.Now()
		j.AnswerBeforePoll(Answer{Ready: true}, time.Millisecond)
		if elapsed := time.Since(start); elapsed != time.Millisecond {
			t.Fatalf("later poll waited %v", elapsed)
		}
		if a := r.Ask(); a.Ready || a.CleanupHold {
			t.Fatalf("later probe borrowed the first answer: %+v", a)
		}
	})
}

func TestFirstPollEndsWithoutRequester(t *testing.T) {
	_, j := s8Home(t)
	synctest.Test(t, func(t *testing.T) {
		stop := j.Listen()
		defer stop()
		start := time.Now()
		j.AnswerBeforePoll(Answer{Ready: true}, time.Millisecond)
		if elapsed := time.Since(start); elapsed > 120*time.Millisecond {
			t.Fatalf("initial poll stalled for %v", elapsed)
		}
	})
}

// The caller saw the parent before its child published judge.json.
// The supervisor will not answer parent probes while the judge is running.
func TestFirstPollWhileWaitingForParent(t *testing.T) {
	r, j := s8Home(t)
	task.Remove(task.Dir + "judge.json")
	synctest.Test(t, func(t *testing.T) {
		got := make(chan Answer, 1)
		go func() {
			got <- WaitReady(nil)
		}()
		// Let WaitReady send its parent probe before the judge is visible.
		synctest.Wait()
		paths, err := task.List("in/probe")
		var m task.Message
		if err != nil || len(paths) != 1 || !task.Read(paths[0], &m) || m.RunGen != r.Gen || m.JudgeGen != "" {
			t.Fatalf("expected parent probe: %v %v %+v", paths, err, m)
		}
		task.Save(task.Dir+"judge.json", j)
		stop := j.Listen()
		defer stop()
		j.AnswerBeforePoll(Answer{Ready: true}, time.Millisecond)
		select {
		case a := <-got:
			if !a.Ready || a.JudgeGen != j.Gen {
				t.Fatal(a)
			}
		case <-time.After(time.Second):
			// Finish the pending call so a missed first poll fails cleanly.
			j.Answer(Answer{Ready: true}, time.Second)
			<-got
			t.Error("missed the initial handover while waiting for the parent")
		}
	})
}

func TestParentProbeIgnoresAnotherRun(t *testing.T) {
	r, j := s8Home(t)
	j.RunGen = "previous-run"
	task.Save(task.Dir+"judge.json", j)
	synctest.Test(t, func(t *testing.T) {
		got := make(chan Answer, 1)
		go func() { got <- r.Ask() }()
		synctest.Wait()
		time.Sleep(50 * time.Millisecond)
		paths, err := task.List("in/probe")
		if err != nil || len(paths) != 1 {
			t.Fatalf("gave up on the active parent: %v %v", paths, err)
		}
		task.Reply(paths[0], Answer{RunGen: r.Gen, Held: true})
		if a := <-got; !a.Held || a.Ready || a.RunGen != r.Gen {
			t.Fatalf("lost parent answer: %+v", a)
		}
	})
}
