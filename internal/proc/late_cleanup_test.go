package proc

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// A caller that has only the timeout must be able to distinguish a
// pending report from a completed cleanup with no additional error.
func TestPendingCleanupReport(t *testing.T) {
	s5Home(t)
	newJob := func() *JobRun {
		return &JobRun{Kind: "check", path: "jobs/j.json", done: make(chan struct{}), cancel: make(chan time.Time, 1)}
	}
	expired := time.Now().Add(-time.Second)
	stuck := errors.New("check group blocked")
	for _, late := range []bool{false, true} {
		j := newJob()
		err := j.Stop(expired)
		var p *PendingCleanup
		if !errors.As(err, &p) || !errors.Is(err, os.ErrDeadlineExceeded) || !strings.Contains(err.Error(), j.path) {
			t.Fatalf("missing timeout identity: %v", err)
		}
		if ready, e := p.Poll(); ready || e != nil {
			t.Fatalf("premature cleanup: %v %v", ready, e)
		}
		var want error
		if late {
			j.noteCleanup(stuck)
			want = stuck
			if ready, e := p.Poll(); !ready || !errors.Is(e, want) {
				t.Fatalf("error unavailable until output closed: %v %v", ready, e)
			}
		}
		close(j.done)
		if ready, e := p.Poll(); !ready || !errors.Is(e, want) {
			t.Fatalf("wrong final report: %v %v", ready, e)
		}
	}
	j := newJob()
	j.noteCleanup(stuck)
	var pending *PendingCleanup
	if e := j.Stop(expired); !errors.Is(e, stuck) || !errors.Is(e, os.ErrDeadlineExceeded) || errors.As(e, &pending) {
		t.Fatalf("reported error must not be queued again: %v", e)
	}
	close(j.done)
	if e := j.Stop(expired); e != stuck {
		t.Fatalf("finished failure: %v", e)
	}
	ok := newJob()
	close(ok.done)
	if e := ok.Stop(expired); e != nil {
		t.Fatal(e)
	}
}
