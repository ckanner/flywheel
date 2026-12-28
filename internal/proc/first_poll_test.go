package proc

import (
	"testing"
	"testing/synctest"
	"time"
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
