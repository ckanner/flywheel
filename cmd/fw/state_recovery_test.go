package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

func TestParkedParentPreservesUnreadableFailure(t *testing.T) {
	j := newJudge(t)
	task.Save(task.Dir+"state.json", j.State)
	task.Put(task.Dir+"failure.json", []byte("{"), 0600)
	defer s3Parked()()
	got := s3State(t)
	warning, _ := got["Warning"].(string)
	if got["line"] != "父进程说它停着" || !strings.Contains(warning, "failure.json") || got["needs_you"] != true {
		t.Errorf("父进程的原因和读错的文件要一起说，得到 %v / %q", got["line"], warning)
	}
}

// A nonblocking writer can open the FIFO only if state is already waiting for it.
func TestFinishedStateDoesNotScanInbox(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		t.Run(map[bool]string{true: "stopped", false: "unreadable"}[stopped], func(t *testing.T) {
			j := newJudge(t)
			j.Stopped, j.StopComplete = stopped, stopped
			task.Save(task.Dir+"state.json", j.State)
			if stopped {
				task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Record{PID: os.Getpid(), Born: 1}, Gen: "p1", Exit: proc.Stopped})
			} else {
				task.Put(task.Dir+"run.json", []byte("{"), 0600)
			}
			task.Mk(task.Dir + "in")
			file := task.Dir + "in/late.json"
			task.Must(unix.Mkfifo(file, 0600))
			done, waited := make(chan struct{}), make(chan bool, 1)
			go func() {
				for {
					select {
					case <-done:
						waited <- false
						return
					case <-time.After(150 * time.Millisecond):
						if fd, err := unix.Open(file, unix.O_WRONLY|unix.O_NONBLOCK, 0); err == nil {
							unix.Close(fd)
							waited <- true
							return
						}
					}
				}
			}()
			got := s3State(t)
			close(done)
			line, _ := got["line"].(string)
			if <-waited || stopped && line != "已停止" || !stopped && !strings.Contains(line, "run.json") {
				t.Errorf("查询现状不应等收件夹，得到 %q", line)
			}
		})
	}
}
