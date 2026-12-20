package proc

import (
	"cmp"
	"errors"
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

// 每个裁判只管一件事。停止时所有清理共用一个期限，其他进程仍按每组计时。
var StopBy time.Time

func deadline() time.Time {
	end := time.Now().Add(3 * time.Second)
	if !StopBy.IsZero() && StopBy.Before(end) {
		return StopBy
	}
	return end
}
func waitForExit(alive func() bool) error {
	for end := deadline(); alive(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			return os.ErrDeadlineExceeded
		}
	}
	return nil
}
func (r Record) signal(sig unix.Signal) error {
	if r.Alive() {
		unix.Kill(r.PID, sig)
	}
	return waitForExit(r.Alive)
}
func (r Record) Terminate() error {
	task.Point("term")
	if r.signal(unix.SIGTERM) != nil {
		return r.Kill(true)
	}
	return nil
}
func (r Record) Kill(group bool) error {
	task.Point("kill")
	if group {
		return r.drain()
	}
	return r.signal(unix.SIGKILL)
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

// 组长不在时，自己的组仍属于它创建的会话。成员可能在列举后退出，查不准就重试。
func session(pids []int) (int, error) {
	sid := 0
	for _, pid := range pids {
		id, err := unix.Getsid(pid)
		if err != nil {
			return 0, fmt.Errorf("无法核对进程 %d 的会话：%w", pid, err)
		}
		if sid != 0 && sid != id {
			return 0, errors.New("成员会话号不一致")
		}
		sid = id
	}
	return sid, nil
}

func (r Record) drain() error {
	if r.PID <= 1 || r.Born == 0 || r.PID == unix.Getpgrp() {
		return fmt.Errorf("无法核对进程组 %d", r.PID)
	}
	// 开机前的组号可能已经复用。校时会挪动开机时间，边界留一秒不发信号。
	if r.Born <= bootTime()+int64(time.Second) {
		return nil
	}
	end := deadline()
	var cause error
	for quiet := 0; quiet < 3; time.Sleep(10 * time.Millisecond) {
		group, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", r.PID)
		if err != nil {
			return fmt.Errorf("无法列出组 %d：%w", r.PID, err)
		}
		var live []int
		for _, k := range group {
			if k.Proc.P_stat != 5 {
				live = append(live, int(k.Proc.P_pid))
			}
		}
		if len(live) == 0 {
			quiet++
			continue
		}
		quiet = 0
		now := Lookup(r.PID)
		if now.Born != 0 && now.Born != r.Born {
			return nil
		}
		if now.Born == 0 {
			var sid int
			if sid, err = session(live); err == nil && sid != r.PID {
				return nil
			}
		}
		if time.Now().After(end) {
			return fmt.Errorf("组 %d 清理超时，剩余进程 %v：%w", r.PID, live, cmp.Or(err, cause, errors.New("已发信号，进程未退出")))
		}
		if err == nil {
			err = unix.Kill(-r.PID, unix.SIGKILL)
		}
		cause = err
	}
	return nil
}

func (r Record) clean(path string) error {
	if err := r.Kill(true); err != nil {
		return err
	}
	task.Remove(path)
	return nil
}

func Lock(path string, wait bool) *os.File {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		task.Point("lock")
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	task.Must(e)
	how := unix.LOCK_EX
	if !wait || !StopBy.IsZero() {
		how |= unix.LOCK_NB
	}
	for e = unix.Flock(int(f.Fd()), how); e == unix.EWOULDBLOCK; e = unix.Flock(int(f.Fd()), how) {
		if !wait || time.Now().After(StopBy) {
			f.Close()
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	task.Must(e)
	return f
}
func Running() bool {
	f := Lock(task.Dir+"run.lock", false)
	if f != nil {
		f.Close()
	}
	return f == nil
}
func Sweep() (jobs, seat error) {
	if StopBy.IsZero() {
		for _, role := range []string{"dev", "plan"} {
			_, err := GroupFree(role, false)
			seat = errors.Join(seat, err)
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
		jobs = errors.Join(jobs, r.clean(p))
	}
	return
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
		c := exec.Command(task.Self, "judge", task.ID, task.Num(os.Getpid()))
		c.ExtraFiles = []*os.File{lock}
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		task.Point("judge")
		start := time.Now()
		err := c.Run()
		if _, e := os.Stat(task.Dir); err == nil || os.IsNotExist(e) {
			return
		}
		Sweep()
		if time.Since(start) > 10*time.Second {
			delay = time.Second
		}
		fmt.Fprintf(os.Stderr, "裁判意外退出，%d 秒后重试\n", delay/time.Second)
		time.Sleep(delay)
		delay = min(30*time.Second, delay*2)
	}
}
