package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// 第 9 段：叫醒不能因为叫的人走了就半途而废；很多人一起叫，只起一份；找回要在场的裁判再收一次。

// s9Waking 是这会儿替人去叫醒的那些进程。
func (l *lab) s9Waking() (workers []proc) {
	for _, p := range l.procs() {
		if strings.HasPrefix(p.Args, l.fw+" --wake "+l.task+" ") {
			workers = append(workers, p)
		}
	}
	return workers
}

// hook.stop 已经记账时，投递钩子的进程还可能在投信循环里。
// 这时杀掉父子，它也会去叫醒，不能把它的那一趟算在后来按的键上。
func (l *lab) s9StopReturned() bool {
	for line := range strings.Lines(read(l.taskDir() + "/events.jsonl")) {
		var e struct {
			Kind string
			Data struct {
				Message struct {
					HookPID  int
					HookBorn int64
				}
			}
		}
		if json.Unmarshal([]byte(line), &e) == nil && e.Kind == "hook.stop" {
			m := e.Data.Message
			return m.HookPID > 0 && m.HookBorn > 0 && born(m.HookPID) != m.HookBorn
		}
	}
	return false
}

// s9Gone 让裁判父子都没了，再占住开格的锁：叫醒的进程起得来，办不下去。
func (l *lab) s9Gone() (release func()) {
	l.Helper()
	l.r4Idle()
	l.poll("投递停下的钩子已退出", l.s9StopReturned)
	l.killBoth()
	l.poll("裁判父子都没了", l.noRun)
	return sync.OnceFunc(l.flock(l.home + "/tasks/" + l.task + "/host.lock"))
}

// 叫的人（按暂停的、按找回的）等到一半被杀了，叫醒照样办完：不用再有第二个人来叫。
func TestWakeSurvivesCallerExit(t *testing.T) {
	for _, op := range []string{"pause", "find"} {
		t.Run(op, func(t *testing.T) {
			s3Doors(t, func(t *testing.T, l *lab) {
				release := l.s9Gone()
				defer release()
				c := exec.CommandContext(t.Context(), l.fw, "ctl", op, l.task)
				c.Env = l.env()
				l.ok(c.Start())
				defer func() {
					if c.ProcessState == nil {
						_ = c.Process.Kill()
						_ = c.Wait()
					}
				}()
				l.poll("这次调用起的唯一一份叫醒正在等开格锁", func() bool {
					workers := l.s9Waking()
					return len(workers) == 1 && workers[0].Parent == c.Process.Pid &&
						waitsAt(workers[0].Pid, l.taskDir()+"/host.lock")
				})
				l.ok(c.Process.Kill())
				if c.Wait() == nil || c.ProcessState == nil || c.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
					l.fail("调用方未经强杀就已返回：%v", c.ProcessState)
				}
				release()
				l.poll("没人再来叫，裁判也起来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
				if op == "pause" {
					l.until("那一次暂停没丢", func(s status) bool { return s.Gate.Paused })
					if n := l.s5Events("ctl.pause"); n != 1 {
						l.fail("一次暂停记了 %d 次", n)
					}
				}
				l.poll("叫醒的进程办完就走", func() bool { return len(l.s9Waking()) == 0 })
				l.settled()
			})
		})
	}
}

// 叫的人还在等，替它办事的那个进程却被杀了：再起一份接着办，不能守着死了的那一趟等到底。
func TestWakeWorkerKilledIsReplaced(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		release := l.s9Gone()
		type answer struct {
			code int
			out  string
		}
		got := make(chan answer, 1)
		go func() { code, out := l.ctl("pause"); got <- answer{code, out} }()
		defer release()
		var pid int
		var birth int64
		l.poll("叫醒的进程起来了", func() bool {
			workers := l.s9Waking()
			if len(workers) != 1 {
				return false
			}
			pid = workers[0].Pid
			birth = born(pid)
			return birth != 0 && waitsAt(pid, l.taskDir()+"/host.lock")
		})
		l.kill(pid, birth)
		release()
		if a := <-got; a.code != 0 {
			l.fail("叫醒的进程被杀以后，还在等的人没再叫：退出 %d，%s", a.code, a.out)
		}
		if p, j := l.runs(); p == 0 || j == 0 {
			l.fail("说收下了，父 %d、裁判 %d", p, j)
		}
		l.settled()
	})
}

// 八个人同时来：办叫醒的一直只有一份，格子不多开，每一封都有答复。
func TestConcurrentWakeOnce(t *testing.T) {
	r4Doors(t, host(), func(t *testing.T, l *lab) {
		release := l.s9Gone()
		before := 0
		if l.host == "rex" {
			before = len(l.blocks())
		}
		var wg sync.WaitGroup
		codes := make([]int, 8)
		for i := range codes {
			wg.Go(func() { codes[i], _ = l.ctl("pause") })
		}
		// The observation window covers contention for the lock, starting
		// with the first worker. Keep the peak even on that first sample.
		most := 0
		defer release()
		l.poll("八个叫醒请求中已有人等开格锁", func() bool {
			most = max(most, len(l.s9Waking()))
			return most > 0
		})
		for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			most = max(most, len(l.s9Waking()))
		}
		release()
		wg.Wait()
		if most != 1 {
			l.fail("八个人同时叫，办叫醒的最多时有 %d 份", most)
		}
		for i, c := range codes {
			if c != 0 {
				l.fail("第 %d 个人的暂停退出 %d", i+1, c)
			}
		}
		if l.host == "rex" {
			if after := len(l.blocks()); after > before {
				l.fail("格子从 %d 个变成 %d 个", before, after)
			}
		}
		l.settled()
	})
}

// 2e 的另一半：还是收不动，按找回就说是哪一组、退出非 0，登记留着，你按的暂停也还在；等收得动了再按，才算好。
func TestFindCleanupStillFails(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		unkillable := l.useStubborn()
		l.book("check", rule{"when": "", "times": 1, "hold": "查着"})
		l.open()
		l.untilLog("正查着", 1, holding("查着"))
		check := l.find1(func(e entry) bool { return e.Ev == "job" })
		unkillable("refused", check)
		l.must("pause")
		l.until("停下来说收不动", func(s status) bool { return s.NeedsYou && l.says(check.Pgid, check.Pid) })
		parent, judge := l.runs()
		code, out, _ := l.r4Timed("find")
		if code == 0 || !strings.Contains(out, "组") || l.r4Jobs() == 0 {
			l.fail("还是收不动，找回退出 %d，登记 %d 份，说的是：%s", code, l.r4Jobs(), out)
		}
		l.ok(os.Remove(l.home + "/unkillable"))
		if code, out, _ := l.r4Timed("find"); code != 0 || l.r4Jobs() != 0 {
			l.fail("收得动了，找回退出 %d，登记还有 %d 份：%s", code, l.r4Jobs(), out)
		}
		if s := l.state(); !s.Gate.Paused {
			l.fail("找回把你按的暂停也解开了：%s", s.Line)
		}
		if p, j := l.runs(); p != parent || j != judge {
			l.fail("在场的裁判再收一次就行，父子却换了：%d %d → %d %d", parent, judge, p, j)
		}
		l.release("查着")
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	})
}
