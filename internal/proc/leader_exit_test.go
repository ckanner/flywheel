package proc

import (
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

func TestLeaderCompletionIsFinal(t *testing.T) {
	s5Home(t)
	for _, phase := range []string{"success", "leader", "cancel"} {
		t.Run(phase, func(t *testing.T) {
			r := s5Record("exit-once", Self())
			if phase == "success" {
				r.Phase = phase
				r.Worker = Record{PID: r.Leader.PID + 1, Born: 1}
			}
			task.Save(r.path(), r)
			// Model the interval between sending Wait's single result and closing
			// its channel. The exit is already confirmed once it has been received.
			result := make(chan error, 1)
			defer close(result)
			j := &JobRun{Kind: r.Kind, cancel: make(chan time.Time, 1)}
			c := task.Command{PID: r.Leader.PID, Done: result}
			expired := time.Now().Add(-time.Second)
			if phase == "cancel" {
				j.cancel <- expired
			} else {
				result <- nil
			}
			end, err := j.wait(&r, &c, nil, time.Now().Add(time.Second), 0)
			if phase == "leader" {
				if err == nil || !strings.Contains(err.Error(), "启动完成前退出") {
					t.Fatal("lost startup failure", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			// A slow group sweep has exhausted its deadline. It must not make an
			// observed exit unknown. Cancellation still needs the missing result.
			j.finishLeader(c, expired)
			issue := j.cleanup.Load()
			if phase == "cancel" {
				if end != expired || issue == nil || !strings.Contains((*issue).Error(), "退出超时") {
					t.Fatal("unconfirmed leader was accepted", end, issue)
				}
			} else if !end.IsZero() || issue != nil {
				t.Fatal("waited twice for the same leader", end, issue)
			}
		})
	}
}
