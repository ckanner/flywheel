package e2e

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A find already queued when a competing stop fails must report that attempt.
// Only a new request after the failure may take over and retry cleanup.
func TestFindQueuedBeforeStopFailure(t *testing.T) {
	for _, when := range []string{"stopping", "failed", "host"} {
		t.Run(when, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.r5One()
				l.killBoth()
				release := l.flock(l.tree + "/.fw/plan.lock")
				defer release()
				lock := l.taskDir() + "/wake.lock"
				if when == "host" {
					lock = l.taskDir() + "/host.lock"
				}
				unlock := l.flock(lock)
				defer unlock()
				var out bytes.Buffer
				c := exec.CommandContext(t.Context(), l.fw, "ctl", "find", l.task)
				c.Dir, c.Env, c.Stdout, c.Stderr = l.dir, l.env(), &out, &out
				l.ok(c.Start())
				done := make(chan error, 1)
				go func() { done <- c.Wait() }()
				l.poll("找回排在锁上", func() bool {
					if when == "host" {
						workers := l.s9Waking()
						return len(workers) == 1 && workers[0].Parent == c.Process.Pid && waitsAt(workers[0].Pid, lock)
					}
					return waitsAt(c.Process.Pid, lock)
				})
				halt := l.later("stop", l.task)
				l.poll("停机的那一份正在收座位", l.stopRuns)
				stopFailed := func() {
					if code, s := halt(); code == 0 || !strings.Contains(s, "停止未能确认") {
						l.fail("预设停机失败，退出 %d：%s", code, s)
					}
					l.poll("停止专用的父子退出", l.noRun)
				}
				if when != "stopping" {
					stopFailed()
				}
				before := read(l.taskDir() + "/events.jsonl")
				start := time.Now()
				unlock()
				select {
				case <-done:
				case <-time.After(12 * time.Second):
					_ = c.Process.Kill()
					<-done
					l.fail("找回一直没有收到停止结果")
				}
				took := time.Since(start)
				if when == "stopping" {
					stopFailed()
				}
				events := strings.TrimPrefix(read(l.taskDir()+"/events.jsonl"), before)
				t.Logf("耗时 %v，新增 %d 个 restart，退出 %d", took, strings.Count(events, `"kind":"restart"`), c.ProcessState.ExitCode())
				if c.ProcessState.ExitCode() != 4 || took > 5*time.Second || !(strings.Contains(out.String(), "停止未能确认") || when == "stopping" && strings.Contains(out.String(), "正在停止")) {
					t.Errorf("找回应及时说明停机进度，退出 %d：%s", c.ProcessState.ExitCode(), out.String())
				}
				if strings.Contains(events, `"kind":"restart"`) || !l.noRun() || l.stopDone() {
					t.Error("这次找回不应再重启或确认停止")
				}
				release()
				if code, s := l.halt(); code != 0 || !l.stopDone() {
					l.fail("核对后再次停止，退出 %d：%s", code, s)
				}
			})
		})
	}
}
