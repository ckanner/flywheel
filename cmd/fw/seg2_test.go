package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// soon 是测试里用的期限：在要用的那一刻才算。
func soon() time.Time { return time.Now().Add(3 * time.Second) }

func mustClaim(t *testing.T) *host.Host {
	t.Helper()
	h, err := host.ClaimFor("", os.Getenv("REX_BLOCK"))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// seatLockHeld 让别人拿着开发那一格的座位锁，测试结束时放掉。
func seatLockHeld(t *testing.T) (path string, release func()) {
	t.Helper()
	path = task.Config.Tree + "/.fw/dev.lock"
	task.Mk(mailDir())
	f := proc.MustLock(path, time.Time{})
	t.Cleanup(func() { f.Close() })
	return path, func() { f.Close() }
}

// 平常的一眼等座位锁有期限。等不到只跳过这一眼、提醒里说清在等哪把锁；连着三眼还等不到同一把，才停下来叫人。
// 提醒不记进流水，重放只恢复停下来这件事。
func TestSeatLockTimeoutHoldsOnThirdTry(t *testing.T) {
	j := newJudge(t)
	j.h = &host.Host{Mode: "none"}
	j.record("restart", facts{})
	path, _ := seatLockHeld(t)
	for n := 1; n <= readLimit; n++ {
		if j.sweep(false, time.Now().Add(100*time.Millisecond)) {
			t.Fatal("座位锁被别人拿着，这一眼却说收完了")
		}
		if last := n == readLimit; j.WaitingLock != path || j.Needs != last || !last && !strings.Contains(j.Warning, path) {
			t.Fatalf("第 %d 次等不到：在等 %q，叫人 %v，提醒 %q", n, j.WaitingLock, j.Needs, j.Warning)
		}
	}
	if j.Cleanup || !strings.Contains(j.Problem, path) {
		t.Fatalf("停下来该说是哪把锁，不是进程组没收完：%v %q", j.Cleanup, j.Problem)
	}
	if got := replay(true); got.Needs != j.Needs || got.Problem != j.Problem {
		t.Fatalf("重放出来的不一样：叫人 %v / %v，说的 %q / %q", got.Needs, j.Needs, got.Problem, j.Problem)
	}
	if log := string(task.Events(false)); strings.Contains(log, `"kind":"waiting"`) || strings.Contains(log, `"kind":"warning"`) {
		t.Fatal("临时等一下也记进了流水")
	}
}

// 等了一次锁，之后锁放了：等待记录要清掉，重放以后也清掉，不留暂停。清掉是在平常那一眼（clients）走完时做的；
// 先按暂停，这一眼就只收拾、不开客户端。
func TestSeatLockFreedClearsWait(t *testing.T) {
	j := newJudge(t)
	j.h = &host.Host{Mode: "none"}
	j.record("restart", facts{})
	j.record("ctl.pause", facts{ID: "p", Message: &task.Message{Op: "pause"}})
	path, release := seatLockHeld(t)
	j.clients(nil)
	if j.WaitingLock != path {
		t.Fatalf("没摆成要验的样子：该记下在等 %s，实际 %q", path, j.WaitingLock)
	}
	release()
	j.clients(nil)
	if got := replay(true); j.WaitingLock != "" || j.Warning != "" || got.Problem != "" || j.Cleanup {
		t.Fatalf("锁放了，等待记录还在：现在 %q %q，重放 %q，停下 %v", j.WaitingLock, j.Warning, got.Problem, j.Cleanup)
	}
}

// 你按了重开，可座位锁被别人拿着：这一眼等不到，就什么都别做。重开的请求留着，正在跑的那一轮不提前结掉。
func TestReopenWaitsForSeatLock(t *testing.T) {
	j := newJudge(t)
	j.h = &host.Host{Mode: "none"}
	j.record("restart", facts{})
	j.record("step", facts{Code: "A"})
	j.record("hook.start", facts{Code: "A", Message: &task.Message{Op: "start", Launch: 1, SeatGen: s10Gen, Turn: "a", PID: 1, Prompt: hook.Note(j.Gate.Letter)}})
	j.record("hold", facts{ID: "dev"})
	j.record("ctl.reopen", facts{Message: &task.Message{Op: "reopen", Args: []string{"dev"}}})
	if j.Reopen != "dev" {
		t.Fatalf("没摆成要验的样子：重开请求没收下（%q）", j.Reopen)
	}
	seatLockHeld(t)
	if j.sweep(false, time.Now().Add(200*time.Millisecond)) {
		t.Fatal("座位锁被别人拿着，这一眼却说收完了")
	}
	if j.Reopen != "dev" || j.Turn != "a" || j.Session != "busy" {
		t.Fatalf("等不到座位锁就动了手：重开请求 %q，这一轮 %q，会话 %s", j.Reopen, j.Turn, j.Session)
	}
}

// 停止时：座位登记没了，守护登记里的旧客户端还活着（守护已不在）。裁判不能崩，要答复，
// 把旧客户端报出来，登记留着，信箱不放。答复里说“没做到”的部分到第 6 段再查。
func TestStopKeepsLiveOrphanGuard(t *testing.T) {
	j := newJudge(t)
	j.h = &host.Host{Mode: "none"}
	j.bindMailbox()
	j.record("restart", facts{})
	c := exec.Command("sleep", "60")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	task.Must(c.Start())
	defer func() { c.Process.Kill(); c.Wait() }()
	old := proc.Lookup(c.Process.Pid)
	path := task.Dir + "dev-guard.json"
	task.Save(path, struct {
		proc.Record
		Leader proc.Record
	}{proc.Record{PID: os.Getpid(), Born: 1}, old})
	task.Save(task.Dir+"in/request.json", task.Message{Op: "stop"})
	j.input(task.Files("in"))
	var why, owner string
	if !task.Read(task.Dir+"out/request.json", &why) {
		t.Fatal("停止没有答复")
	}
	if !j.Cleanup || !strings.Contains(j.Problem, strconv.Itoa(old.PID)) {
		t.Fatalf("旧客户端 %d 还活着，该停下来、报出它，实际停下 %v，说的是 %q", old.PID, j.Cleanup, j.Problem)
	}
	if _, err := os.Stat(path); err != nil || !old.Alive() {
		t.Fatalf("守护登记该留着（%v）、旧客户端不该被动（活着 %v）", err, old.Alive())
	}
	if !task.Read(mailDir()+"mailbox.json", &owner) || owner == "" {
		t.Fatal("没收完就把信箱放了")
	}
}
