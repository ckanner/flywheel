package proc

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

type Record struct {
	PID   int    `json:"pid"`
	Born  int64  `json:"born"`
	Block string `json:"block"`
}

func Lookup(pid int) Record {
	if pid <= 0 {
		return Record{}
	}
	k, e := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if e == unix.EIO || e == unix.ESRCH {
		return Record{}
	}
	task.Must(e)
	if int(k.Proc.P_pid) != pid || k.Proc.P_stat == 5 {
		return Record{}
	}
	return Record{PID: pid, Born: k.Proc.P_starttime.Nano()}
}
func Self() Record {
	r := Lookup(os.Getpid())
	if r.Born == 0 {
		panic("无法核对进程")
	}
	r.Block = os.Getenv("REX_BLOCK")
	return r
}
func (r Record) Alive() bool { return r.Born != 0 && Lookup(r.PID).Born == r.Born }
func (r Record) Terminate() {
	task.Point("term")
	if r.Alive() {
		unix.Kill(r.PID, unix.SIGTERM)
		for end := task.Now() + 3000; r.Alive() && task.Now() < end; {
			time.Sleep(30 * time.Millisecond)
		}
		r.Kill(false)
	}
}
func (r Record) Kill(group bool) {
	task.Point("kill")
	if group {
		r.drain()
		return
	}
	if r.Alive() {
		if e := unix.Kill(r.PID, unix.SIGKILL); e != nil && e != unix.ESRCH {
			// 组长可能已经在自行退出。复核后仍是同一进程才报告错误。
			time.Sleep(50 * time.Millisecond)
			if r.Alive() {
				task.Must(e)
			}
		}
		for r.Alive() {
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func bootTime() int64 {
	if boot, err := unix.SysctlTimeval("kern.boottime"); err == nil {
		return boot.Nano()
	}
	// 沙箱可能不允许读开机时间。先取运行时长再取当前时间，估计值宁晚勿早。
	var uptime unix.Timespec
	task.Must(unix.ClockGettime(unix.CLOCK_MONOTONIC, &uptime))
	return time.Now().UnixNano() - uptime.Nano()
}

// 组长退出后组号仍保留。每次发信号前复核，防止空组的号码已被复用。
func (r Record) drain() {
	if r.PID <= 1 || r.Born == 0 {
		panic("无法核对进程组")
	}
	// 开机前的组号可能已经复用。校时会挪动开机时间，边界留一秒不发信号。
	if r.Born <= bootTime()+int64(time.Second) {
		return
	}
	for quiet := 0; quiet < 3; time.Sleep(5 * time.Millisecond) {
		group, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", r.PID)
		task.Must(err)
		if now := Lookup(r.PID); now.Born != 0 && now.Born != r.Born {
			return
		}
		if r.PID == unix.Getpgrp() {
			panic("不能从组内清理进程组")
		}
		quiet++
		for _, k := range group {
			if k.Proc.P_stat == 5 {
				continue
			}
			// 列完到发信号之间可能只剩僵尸，下一遍再看。
			err = unix.Kill(-r.PID, unix.SIGKILL)
			if err != unix.ESRCH && err != unix.EPERM {
				task.Must(err)
			}
			quiet = 0
			break
		}
	}
}

func Lock(path string, wait bool) *os.File {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		task.Point("lock")
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	task.Must(e)
	how := unix.LOCK_EX
	if !wait {
		how |= unix.LOCK_NB
	}
	if e = unix.Flock(int(f.Fd()), how); e == unix.EWOULDBLOCK {
		f.Close()
		return nil
	}
	task.Must(e)
	return f
}
func Running() bool {
	f := Lock(task.Dir+"run.lock", false)
	if f == nil {
		return true
	}
	f.Close()
	return false
}
func Sweep() {
	for _, role := range []string{"dev", "plan"} {
		var g guardRecord
		if task.Read(task.Dir+role+"-guard.json", &g) && !g.Leader.Alive() {
			if lock := GroupLock(role, false); lock != nil {
				lock.Close()
			}
		}
	}
	for _, p := range task.Files("jobs") {
		var r Record
		if !task.Read(p, &r) {
			if _, err := os.Stat(p); os.IsNotExist(err) {
				continue // worker 刚收完这一组。
			}
			panic("无法读取进程登记")
		}
		r.Kill(true)
		task.Remove(p)
	}
}
func Run() {
	// 终端消失时交还锁。撤销期内的关格没有挂断信号。
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		<-hup
		os.Exit(0)
	}()
	lock := Lock(task.Dir+"run.lock", false)
	// 恢复的窗格可能先于旧裁判清理完毕。手动运行的第二份仍直接退出。
	for end := task.Now() + 7000; lock == nil && os.Getenv("REX_BLOCK") != "" && task.Now() < end; {
		time.Sleep(80 * time.Millisecond)
		lock = Lock(task.Dir+"run.lock", false)
	}
	if lock == nil {
		return
	}
	defer lock.Close()
	task.Save(task.Dir+"run.json", Self())
	delay := time.Second
	for {
		Sweep()
		c := exec.Command(task.Self, "judge", task.ID, task.Num(os.Getpid()))
		c.ExtraFiles = []*os.File{lock}
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		task.Point("judge")
		start := time.Now()
		err := c.Run()
		Sweep()
		if _, e := os.Stat(task.Dir); err == nil || os.IsNotExist(e) {
			return
		}
		if time.Since(start) > 10*time.Second {
			delay = time.Second
		}
		fmt.Fprintf(os.Stderr, "裁判意外退出，%d 秒后重试\n", delay/time.Second)
		time.Sleep(delay)
		delay = min(30*time.Second, delay*2)
	}
}
