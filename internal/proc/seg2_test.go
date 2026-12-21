package proc

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// soon 是测试里收拾自己起的进程用的期限：在要用的那一刻才算，不在 defer 写下的那一刻算。
func soon() time.Time { return time.Now().Add(3 * time.Second) }

// 第 2 段：等锁有期限。零值只试一次，锁忙就说“忙”；给了期限就等到期限，到了说“超时”和是哪把锁；放了就拿得到。
func TestLockDeadlineAndRetry(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	path := task.Dir + "x.lock"
	held := MustLock(path, time.Time{})
	if f, err := Lock(path, time.Time{}); err == nil || !errors.Is(err, unix.EWOULDBLOCK) {
		f.Close()
		t.Fatalf("锁拿着，只试一次该说“忙”，说的是：%v", err)
	}
	if f, err := Lock(path, time.Now().Add(-time.Second)); err == nil || !errors.Is(err, os.ErrDeadlineExceeded) || !strings.Contains(err.Error(), path) {
		f.Close()
		t.Fatalf("期限已过，该试一次就报超时、说是哪把锁，说的是：%v", err)
	}
	start := time.Now()
	if f, err := Lock(path, time.Now().Add(80*time.Millisecond)); err == nil || !errors.Is(err, os.ErrDeadlineExceeded) {
		f.Close()
		t.Fatalf("给了 80 毫秒，该等满了报超时，说的是：%v", err)
	}
	if waited := time.Since(start); waited < 60*time.Millisecond {
		t.Fatalf("给了 80 毫秒，%v 就放弃了", waited)
	}
	held.Close()
	f, err := Lock(path, time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("锁放了，再拿却拿不到：%v", err)
	}
	f.Close()
}

// 拿锁本身出了错（路径是个目录），要照实说出来，不能当成“锁忙”或“超时”：那样会让人以为有人在用、等一等就好。
func TestLockFailureIsNotContention(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir + "x.lock")
	_, err := Lock(task.Dir+"x.lock", time.Now().Add(100*time.Millisecond))
	if err == nil || errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("锁的路径是个目录，该照实报打不开，报的是：%v", err)
	}
}

// guard.go 以前在这里 panic：守护已经不在，登记里的旧客户端还活着。现在要报出来（带进程号）、登记留着、不动它。
func TestGroupFreeWithLiveOrphanLeader(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	c, r := ownGroup(t, "sleep 60")
	defer func() { c.Process.Kill(); c.Wait() }()
	path := task.Dir + "dev-guard.json"
	task.Save(path, guardRecord{Record{PID: os.Getpid(), Born: 1}, r})
	err := GroupFree("dev", true, soon())
	if err == nil || !strings.Contains(err.Error(), strconv.Itoa(r.PID)) {
		t.Fatalf("守护不在、旧客户端 %d 还活着，该报出来（带进程号），报的是：%v", r.PID, err)
	}
	if _, e := os.Stat(path); e != nil || !r.Alive() {
		t.Fatalf("登记该留着（%v）、旧客户端不该被动（活着 %v）", e, r.Alive())
	}
}

// 守护登记读不出：不能当成“没有守护、组已收完”。登记留着，报出是哪个文件。
func TestGroupFreeKeepsUnreadableGuard(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	path := task.Dir + "dev-guard.json"
	task.Put(path, []byte("{"), 0600)
	err := GroupFree("dev", true, soon())
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("守护登记读不出，该报出是哪个文件，报的是：%v", err)
	}
	if _, e := os.Stat(path); e != nil {
		t.Fatal("读不出的守护登记被删了")
	}
}

// 期限已经用完，两组检查都要至少收到一次信号：不能因为前一组超时，后一组一次都不发。
func TestExpiredSweepSignalsEveryGroup(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	var cmds []*exec.Cmd
	var groups []Record
	for _, name := range []string{"a", "b"} {
		c, r := ownGroup(t, "sleep 60")
		cmds, groups = append(cmds, c), append(groups, r)
		task.Save(task.Dir+"jobs/"+name+".json", s5Record(name, r))
	}
	defer func() {
		for _, c := range cmds {
			c.Process.Kill()
			c.Wait()
		}
	}()
	for _, r := range groups { // 开机后头一秒起的组不发信号，等过这一秒
		for time.Since(time.Unix(0, r.Born)) < 1100*time.Millisecond {
			time.Sleep(20 * time.Millisecond)
		}
	}
	err := SweepJobs(time.Now().Add(-time.Millisecond))
	for end := time.Now().Add(time.Second); (groups[0].Alive() || groups[1].Alive()) && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	if groups[0].Alive() || groups[1].Alive() {
		t.Fatalf("期限已过，一秒后组长还活着：第一组 %v，第二组 %v（报的是：%v）", groups[0].Alive(), groups[1].Alive(), err)
	}
}

// 期限已过也只对认得出的组发信号：号对上了、出生时间对不上的，是别人的，不动。
func TestExpiredDeadlineSparesReusedPID(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	c, r := ownGroup(t, "sleep 60")
	defer func() { c.Process.Kill(); c.Wait() }()
	for time.Since(time.Unix(0, r.Born)) < 1100*time.Millisecond {
		time.Sleep(20 * time.Millisecond)
	}
	old := r
	old.Born -= int64(time.Second) // 登记的是早一秒用过这个号的那个
	task.Save(task.Dir+"jobs/x.json", s5Record("x", old))
	SweepJobs(time.Now().Add(-time.Millisecond))
	time.Sleep(300 * time.Millisecond)
	if !r.Alive() {
		t.Fatal("期限已过，号相同、出生时间不同的别人的组被杀了")
	}
}
