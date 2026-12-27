package proc

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/ckanner/flywheel/internal/leftover"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

func TestBirthAndLock(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("run", "T1")
	task.Mk(task.Dir)
	me := Self()
	if !me.Alive() || me.PID != os.Getpid() {
		t.Fatal(me)
	}
	me.Born++
	if me.Alive() {
		t.Fatal("误认了同号进程")
	}
	path := task.Dir + "run.lock"
	f := MustLock(path, time.Time{})
	if other, err := Lock(path, time.Time{}); !errors.Is(err, unix.EWOULDBLOCK) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("重复上锁：%v", err)
	}
	f.Close()
	MustLock(path, time.Time{}).Close()
}

// fakeJudge 是测试程序扮的那一代裁判，代号照父进程给的参数。
func fakeJudge() Judge {
	return Judge{Record: Self(), Parent: Registration().Record, Gen: task.Generation(os.Args[4]), RunGen: task.Generation(os.Args[5])}
}

// lockFree 真的去拿一次锁再放开：没人拿着才算空。
func lockFree() bool {
	f, err := Lock(task.Dir+"run.lock", time.Time{})
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// 用测试程序扮演 run 的子进程，所有强杀都复核它自己写的登记。
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Getenv("FW_PROC_TEST") == "yes" && os.Args[1] != "query" { // 放行只读命令的入口在 leftover.Run 里
		role := os.Args[1]
		task.Init(role, os.Args[2])
		switch role {
		case "run":
			task.Save(task.Dir+"parent", Self())
			go func() { // 每 100 毫秒走一拍，见 beats
				task.Mk(task.Dir + "s3-beat")
				for n := 0; ; n++ {
					os.WriteFile(task.Dir+"s3-beat/"+task.Num(os.Getpid())+"-"+task.Num(n), nil, 0o600)
					time.Sleep(100 * time.Millisecond)
				}
			}()
			Run(task.Generation(os.Args[3]))
		case "judge":
			unix.CloseOnExec(3)
			WatchParent()
			if s3Judge() { // 第 3 段的监管测试：按文件指定这一次怎么样
				return
			}
			j := fakeJudge()
			stop := sync.OnceFunc(j.Listen())
			defer stop()
			if _, err := os.Stat(task.Dir + "s8-mute"); err == nil { // 父的一没就不再答话
				gone := task.ParentGone()
				go func() { <-gone; stop() }()
			}
			j.Enter("收件")
			task.Save(task.Dir+"child", Self())
			for !task.Orphaned() {
				if _, err := os.Stat(task.Dir + "quit"); err == nil {
					return
				}
				j.Answer(Answer{Ready: true}, 10*time.Millisecond)
			}
			s8Close(&j) // 第 8 段：收尾可以很慢
		case "client":
			ch := make(chan os.Signal, 1)
			signal.Notify(ch, unix.SIGTERM)
			task.Save(task.Dir+"client", Self())
			<-ch
			save, _ := time.ParseDuration(os.Getenv("FW_PROC_SAVE"))
			time.Sleep(save)
			task.Put(task.Dir+"saved", nil, 0600)
		case "job":
			Job(os.Args[3:])
		case "guard":
			task.LoadSpec()
			Guard("dev")
		case "seat":
			task.LoadSpec()
			r := Client{Record: Self(), Launch: 1}
			r.SeatGen = "dev1"
			task.Must(os.Setenv("FW_SEAT_GEN", string(r.SeatGen)))
			task.Save(task.Mail("dev.json"), r)
			task.Save(SeatPath("dev", 1), r)
			untilExec := GuardClient("dev")
			untilExec.Close() // 测试程序在这里替客户端接手
			task.Must(exec.Command(task.Self, "service", task.ID).Run())
		case "service":
			signal.Ignore(unix.SIGTERM)
			task.Save(task.Dir+"service", Self())
			time.Sleep(30 * time.Second)
		}
		return
	}
	os.Exit(leftover.Run(m.Run)) // 收场核对：这一次起过的进程，跑完一个都不许剩
}

func TestGuardAfterClientKilled(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_PROC_TEST", "yes")
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	// Match the real guard entry and put the seat in a different directory.
	// A guard reading a cwd-relative mailbox would miss its owner's record.
	task.Save(task.Dir+"spec.json", task.Spec{Tree: task.Dir})
	c := exec.Command(task.Self, "seat", task.ID)
	c.Dir = task.Dir + "client-cwd"
	task.Mk(c.Dir)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	task.Must(c.Start())
	var client, service, guard Record
	defer func() {
		client.Kill(false, soon())
		service.Kill(false, soon())
		c.Wait()
	}()
	waitFor(t, func() bool {
		return task.Read(task.Dir+".fw/mail/dev.json", &client) && client.Alive() &&
			task.Read(task.Dir+"service", &service) && service.Alive() &&
			task.Read(task.Dir+"dev-guard.json", &guard) && guard.Alive()
	})
	client.Kill(false, soon())
	waitFor(t, func() bool { return !guard.Alive() && !service.Alive() })
	if f, err := Lock(task.Dir+"dev.group.lock", time.Time{}); err != nil {
		t.Fatal("守护进程退出后锁仍被占用：", err)
	} else {
		f.Close()
	}
}

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	for end := time.Now().Add(12 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatal("进程状态没有按期改变")
}

func testRun() *exec.Cmd {
	task.Save(task.Dir+"host.json", map[string]any{"Panes": map[string]any{"run": map[string]any{"Gen": "r2", "Phase": "ready", "Launch": 0}}})
	return exec.Command(task.Self, "run", "T1", "r2")
}

func TestSupervisor(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_PROC_TEST", "yes")
	task.Init("run", "T1")
	task.Mk(task.Dir)
	c := testRun()
	task.Must(c.Start())
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	var parent, child Record
	defer func() {
		if parent.Alive() {
			parent.Kill(false, soon())
		}
		if child.Alive() {
			child.Kill(false, soon())
		}
	}()
	waitFor(t, func() bool {
		return task.Read(task.Dir+"parent", &parent) && task.Read(task.Dir+"child", &child) && child.Alive()
	})
	first, was := child, Registration()
	child.Kill(false, soon())
	waitFor(t, func() bool { return task.Read(task.Dir+"child", &child) && child != first && child.Alive() })
	waitFor(t, func() bool { return Registration().Ask().Ready })
	if now := Registration(); lockFree() || now.Gen != was.Gen || now.JudgeGen == was.JudgeGen {
		t.Fatalf("重启后锁丢了，或者代号不对：%+v 变成 %+v", was, now)
	}
	parent.Kill(false, soon())
	<-done
	waitFor(t, func() bool { return !child.Alive() && lockFree() })
}

func TestJobGroup(t *testing.T) {
	t.Run("stop", func(t *testing.T) { checkJobGroup(t, false) })
	t.Run("leader-killed", func(t *testing.T) { checkJobGroup(t, true) })
}

func checkJobGroup(t *testing.T, killLeader bool) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_PROC_TEST", "yes")
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	s5Judge()
	env := append(os.Environ(), "FW_OUT="+task.Dir)
	j := Start("check", []string{"sh", "-c", "sleep 90 & echo $$ $! > child; wait"}, task.Dir, task.Dir, env, "K1")
	defer func() { j.Stop(soon()) }()
	var command, child Record
	waitFor(t, func() bool {
		b, _ := os.ReadFile(task.Dir + "child")
		var shellPID, childPID int
		if _, err := fmt.Sscan(string(b), &shellPID, &childPID); err != nil {
			return false
		}
		command, child = Lookup(shellPID), Lookup(childPID)
		return command.Alive() && child.Alive()
	})
	if killLeader {
		var r JobRecord
		paths := task.Files("jobs")
		if len(paths) != 1 || !task.Read(paths[0], &r) || !r.Leader.Alive() || !r.Worker.Alive() {
			t.Fatalf("组长和 worker 没有都登记着：%+v", r)
		}
		r.Leader.Kill(false, soon())
		// 裁判还没收尾，命令及其子进程也应当跟着组长退出。
		waitFor(t, func() bool { return !command.Alive() && !child.Alive() })
	}
	if err := j.Stop(soon()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !command.Alive() && !child.Alive() })
	if len(task.Files("jobs")) != 0 {
		t.Fatal("登记未清理")
	}
}

func TestRestoredRunWaitsForHandover(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_PROC_TEST", "yes")
	t.Setenv("FW_HOST", "none")
	t.Setenv("REX_BLOCK", "same")
	task.Init("run", "T1")
	task.Mk(task.Dir)
	start := func() Record {
		c := testRun()
		task.Must(c.Start())
		go c.Wait()
		var parent Record
		waitFor(t, func() bool { return task.Read(task.Dir+"parent", &parent) && parent.PID == c.Process.Pid })
		return parent
	}
	defer task.Put(task.Dir+"quit", nil, 0600)
	old := start()
	var first, current Record
	waitFor(t, func() bool { return task.Read(task.Dir+"child", &first) && first.Alive() })
	next := start()
	time.Sleep(250 * time.Millisecond)
	if !next.Alive() || !old.Alive() || !task.Read(task.Dir+"run.json", &current) || current != old {
		t.Fatal("交接前抢锁或提前退出")
	}
	task.Must(unix.Kill(old.PID, unix.SIGHUP))
	waitFor(t, func() bool {
		return task.Read(task.Dir+"run.json", &current) && current == next && !first.Alive() && task.Read(task.Dir+"child", &current) && current != first && current.Alive()
	})
	task.Put(task.Dir+"quit", nil, 0600)
	waitFor(t, func() bool { return !next.Alive() && lockFree() })
}

// 客户端和真的一样自成一组：宽限给得不够，强杀就打得着它，会话存不下来。
func TestTerminateAllowsSaving(t *testing.T) {
	for what, c := range map[string]struct{ save, within time.Duration }{
		"一会儿就存完":     {75 * time.Millisecond, 3 * time.Second},
		"期限两秒，要存一秒多": {1200 * time.Millisecond, 2 * time.Second},
	} {
		t.Run(what, func(t *testing.T) {
			t.Setenv("FW_HOME", t.TempDir())
			t.Setenv("FW_PROC_TEST", "yes")
			t.Setenv("FW_PROC_SAVE", c.save.String())
			task.Init("run", "T1")
			task.Mk(task.Dir)
			cmd := exec.Command(task.Self, "client", "T1")
			// 带竞态检测编的程序，退出时自己多睡一秒，等别的协程把竞态报出来；算进期限里就不够它存了。只给它一个关掉。
			cmd.Env = append(os.Environ(), "GORACE="+os.Getenv("GORACE")+" atexit_sleep_ms=0")
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			task.Must(cmd.Start())
			var client Record
			waitFor(t, func() bool { return task.Read(task.Dir+"client", &client) && client.Alive() })
			if err := client.Terminate(time.Now().Add(c.within)); err != nil {
				t.Error(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Errorf("没等它存完就强杀了：%v", err)
			}
			if _, err := os.Stat(task.Dir + "saved"); err != nil || client.Alive() {
				t.Error("没有等会话保存退出")
			}
		})
	}
}

// 自成一组的小命令，测试自己起、自己收。和飞轮起的一样，另开一个会话。
func ownGroup(t *testing.T, script string) (*exec.Cmd, Record) {
	t.Helper()
	return group(t, script, &syscall.SysProcAttr{Setsid: true})
}

// shellGroup 是终端里敲的一条命令：自成一组，会话还是外面那个 shell 的。
func shellGroup(t *testing.T, script string) (*exec.Cmd, Record) {
	t.Helper()
	return group(t, script, &syscall.SysProcAttr{Setpgid: true})
}

func group(t *testing.T, script string, how *syscall.SysProcAttr) (*exec.Cmd, Record) {
	t.Helper()
	c := exec.Command("sh", "-c", script)
	c.Dir = task.Dir
	c.SysProcAttr = how
	task.Must(c.Start())
	r := Lookup(c.Process.Pid)
	if r.Born == 0 {
		t.Fatal("刚起的进程查不到")
	}
	return c, r
}

// 组长死了，组里还有人：清登记的时候也要收掉，不能因为组长不在就只删登记。
func TestSweepAfterLeaderDied(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("run", "T1")
	task.Mk(task.Dir + "jobs")
	c, leader := ownGroup(t, "sleep 60 & echo $! > child; wait")
	var child Record
	waitFor(t, func() bool {
		b, _ := os.ReadFile(task.Dir + "child")
		pid, _ := strconv.Atoi(string(bytes.TrimSpace(b)))
		child = Lookup(pid)
		return child.Alive()
	})
	defer func() { child.Kill(false, soon()) }()
	task.Save(task.Dir+"jobs/x.json", s5Record("x", leader))
	leader.Kill(false, soon()) // 只杀组长一个
	c.Wait()
	if !child.Alive() {
		t.Fatal("子进程跟着没了，这次什么也没验到")
	}
	Sweep(soon())
	if child.Alive() {
		t.Error("组长死了以后，组里剩下的没人收")
	}
	if len(task.Files("jobs")) != 0 {
		t.Error("登记未清理")
	}
}

// 登记的那一组早就空了，号被别人拿去用：一个也不许碰，也不许一直等它空。
func TestSweepSparesStrangers(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("run", "T1")
	task.Mk(task.Dir + "jobs")
	c, stranger := ownGroup(t, "sleep 60 & echo $! > child; wait")
	// 确认子进程也已经进组，避免清场信号和 shell 的 fork 擦肩而过。
	var member Record
	defer func() {
		if stranger.Alive() {
			unix.Kill(-stranger.PID, unix.SIGKILL)
		}
		c.Wait()
		if member.Alive() {
			task.Must(member.Kill(false, soon()))
		}
	}()
	waitFor(t, func() bool {
		b, _ := os.ReadFile(task.Dir + "child")
		pid, _ := strconv.Atoi(string(bytes.TrimSpace(b)))
		member = Lookup(pid)
		return member.Alive()
	})
	old := stranger
	old.Born -= int64(time.Minute) // 登记的是一分钟前用过这个号的那个
	task.Save(task.Dir+"jobs/x.json", s5Record("x", old))
	done := make(chan struct{})
	go func() { Sweep(soon()); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("一直在等别人的组空掉")
	}
	if !stranger.Alive() || !member.Alive() {
		t.Error("杀了别人的进程")
	}
	if len(task.Files("jobs")) != 0 {
		t.Error("登记未清理")
	}
}

// 登记是这次开机之前写的：那一组早没了，号要是给别人用过、那一组的组长又先走了，光看“组长不在”分不出来。
// 一个也不许碰，登记照删。
func TestSweepSparesGroupsAfterReboot(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("run", "T1")
	task.Mk(task.Dir + "jobs")
	c, leader := ownGroup(t, "sleep 60 & echo $! > child; wait")
	var child Record
	waitFor(t, func() bool {
		b, _ := os.ReadFile(task.Dir + "child")
		pid, _ := strconv.Atoi(string(bytes.TrimSpace(b)))
		child = Lookup(pid)
		return child.Alive()
	})
	defer func() { child.Kill(false, soon()) }()
	leader.Kill(false, soon())
	c.Wait()
	boot, err := unix.SysctlTimeval("kern.boottime")
	task.Must(err)
	old := Record{PID: leader.PID, Born: time.Unix(boot.Sec, 0).Add(-time.Hour).UnixNano()}
	task.Save(task.Dir+"jobs/x.json", s5Record("x", old))
	Sweep(soon())
	if !child.Alive() {
		t.Error("开机之前的登记，杀了现在别人的进程")
	}
	if len(task.Files("jobs")) != 0 {
		t.Error("登记未清理")
	}
}

// 同一次开机里，登记的号被别人的一组拿去用，那一组的组长又先退了：终端里 git log | less 就是这样，
// git 先走，less 还开着。查不到组长，不等于剩下的是自己的。检查、客户端两种登记都一样。
func TestSweepSparesLeaderlessStrangers(t *testing.T) {
	for _, kind := range []string{"job", "client"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("FW_HOME", t.TempDir())
			task.Init("run", "T1")
			task.Mk(task.Dir + "jobs")
			c, leader := shellGroup(t, "sleep 60 & echo $! > child; exit 0")
			c.Wait()
			var child Record
			waitFor(t, func() bool {
				b, _ := os.ReadFile(task.Dir + "child")
				pid, _ := strconv.Atoi(string(bytes.TrimSpace(b)))
				child = Lookup(pid)
				return child.Alive()
			})
			defer func() {
				if child.Alive() {
					unix.Kill(child.PID, unix.SIGKILL)
				}
			}()
			old := Record{PID: leader.PID, Born: leader.Born - int64(time.Second)} // 早一点用过这个号的，是飞轮起的
			if kind == "job" {
				task.Save(task.Dir+"jobs/x.json", s5Record("x", old))
			} else {
				task.Save(task.Dir+"dev-guard.json", guardRecord{Record{PID: os.Getpid(), Born: 1}, old})
			}
			jobs, seat := Sweep(soon())
			if !child.Alive() {
				t.Error("组长先退了的别人的组，被当成自己的杀了")
			}
			if jobs != nil || seat != nil {
				t.Errorf("认出是别人的，不归这里管，却说没收完：%v %v", jobs, seat)
			}
			for _, name := range []string{"jobs/x.json", "dev-guard.json"} {
				if _, err := os.Stat(task.Dir + name); !os.IsNotExist(err) {
					t.Errorf("认出是别人的，登记 %s 该删掉：%v", name, err)
				}
			}
		})
	}
}

// 组长登记完、裁判还没放行就断了线：命令没起过。接手的把这份登记收掉，留着只会等到号被别人拿去。
func TestUnreleasedJobLeavesNoRecord(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_PROC_TEST", "yes")
	task.Init("judge", "T1")
	task.Mk(task.Dir + "jobs")
	s5Judge()
	ran := task.Dir + "ran"
	r := s5Record("x", Record{})
	r.Phase = "planned"
	task.Save(r.path(), r)
	input, release, err := os.Pipe()
	task.Must(err)
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	task.Must(err)
	defer null.Close()
	lock := MustLock(task.Dir+"jobs.lock", soon())
	c, err := r.spawn(lock, input, null, []string{r.Gen, r.JudgeGen, r.Kind, r.Key, "touch", ran}, task.Dir, append(os.Environ(), "FW_OUT="+task.Dir), (*exec.Cmd).Start)
	task.Must(err)
	input.Close()
	waitFor(t, func() bool { got, err := r.current(); return err == nil && got.Phase == "ready" })
	release.Close() // 裁判没了
	<-c.Done
	if _, err := os.Stat(ran); err == nil {
		t.Error("没放行，命令却跑了")
	}
	if err := SweepJobs(soon()); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(r.path()); !os.IsNotExist(err) {
		t.Error("没放行过的登记还留着")
	}
}
