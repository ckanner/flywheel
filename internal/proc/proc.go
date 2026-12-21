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

const ExitWait = 3 * time.Second

func waitForExit(end time.Time, alive func() bool) error {
	for alive() {
		if !time.Now().Before(end) {
			return os.ErrDeadlineExceeded
		}
		time.Sleep(min(10*time.Millisecond, time.Until(end)))
	}
	return nil
}

func (r Record) signal(sig unix.Signal, end time.Time) error {
	if !r.Alive() {
		return nil
	}
	if err := unix.Kill(r.PID, sig); err != nil && err != unix.ESRCH {
		return fmt.Errorf("向进程 %d 发 %s：%w", r.PID, sig, err)
	}
	if err := waitForExit(end, r.Alive); err != nil {
		return fmt.Errorf("等待进程 %d 退出：%w", r.PID, err)
	}
	return nil
}
func (r Record) Terminate(end time.Time) error {
	task.Point("term")
	grace := time.Now().Add(min(ExitWait, time.Until(end)))
	if err := r.signal(unix.SIGTERM, grace); err != nil {
		if killErr := r.Kill(true, end); killErr != nil {
			return errors.Join(err, killErr)
		}
	}
	return nil
}
func (r Record) Kill(group bool, end time.Time) error {
	task.Point("kill")
	if group {
		return r.drain(end)
	}
	return r.signal(unix.SIGKILL, end)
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

func (r Record) drain(end time.Time) error {
	if r.PID <= 1 || r.Born == 0 || r.PID == unix.Getpgrp() {
		return fmt.Errorf("无法核对进程组 %d", r.PID)
	}
	// 开机前的组号可能已经复用。校时会挪动开机时间，边界留一秒不发信号。
	if r.Born <= bootTime()+int64(time.Second) {
		return nil
	}
	end = time.Now().Add(min(ExitWait, time.Until(end)))
	attempted := false
	var cause error
	for quiet := 0; quiet < 3; time.Sleep(min(10*time.Millisecond, time.Until(end))) {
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
		if (attempted || err != nil) && time.Now().After(end) {
			return fmt.Errorf("组 %d 清理超时，剩余进程 %v：%w", r.PID, live, cmp.Or(err, cause, errors.New("已发信号，进程未退出")))
		}
		if err == nil {
			err = unix.Kill(-r.PID, unix.SIGKILL)
			// 期限已过也发一次。内核接收信号后进程未必已经退出，留一拍再核对。
			if !attempted && err == nil && time.Until(end) < time.Millisecond {
				time.Sleep(time.Millisecond)
			}
			attempted = true
		}
		cause = err
	}
	return nil
}

func (r Record) clean(path string, end time.Time) error {
	if err := r.Kill(true, end); err != nil {
		return err
	}
	task.Remove(path)
	return nil
}

// 零值只试一次，锁忙时返回 EWOULDBLOCK。给了期限就明确报告超时和锁的路径。
func Lock(path string, end time.Time) (*os.File, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		task.Point("lock")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if err != unix.EWOULDBLOCK || end.IsZero() {
			f.Close()
			return nil, &os.PathError{Op: "锁定", Path: path, Err: err}
		}
		if !time.Now().Before(end) {
			f.Close()
			return nil, &os.PathError{Op: "等待锁超时", Path: path, Err: os.ErrDeadlineExceeded}
		}
		time.Sleep(min(10*time.Millisecond, time.Until(end)))
	}
}

func MustLock(path string, end time.Time) *os.File {
	f, err := Lock(path, end)
	task.Must(err)
	return f
}

func Running() bool {
	f, err := Lock(task.Dir+"run.lock", time.Time{})
	if errors.Is(err, unix.EWOULDBLOCK) {
		return true
	}
	task.Must(err)
	f.Close()
	return false
}
func Sweep(end time.Time) (jobs, seat error) {
	for _, role := range []string{"dev", "plan"} {
		seat = errors.Join(seat, GroupFree(role, false, end))
	}
	return SweepJobs(end), seat
}

func SweepJobs(end time.Time) (jobs error) {
	for _, p := range task.Files("jobs") {
		var r Record
		if !task.Read(p, &r) {
			if _, err := os.Stat(p); os.IsNotExist(err) {
				continue // worker 刚收完这一组。
			}
			panic("无法读取进程登记")
		}
		jobs = errors.Join(jobs, r.clean(p, end))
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
	// 恢复的窗格可能先于旧裁判清理完毕。手动运行的第二份仍直接退出。
	var end time.Time
	if os.Getenv("REX_BLOCK") != "" {
		end = time.Now().Add(7 * time.Second)
	}
	lock, err := Lock(task.Dir+"run.lock", end)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return
	}
	task.Must(err)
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
		Sweep(time.Now().Add(ExitWait))
		if time.Since(start) > 10*time.Second {
			delay = time.Second
		}
		fmt.Fprintf(os.Stderr, "裁判意外退出，%d 秒后重试\n", delay/time.Second)
		time.Sleep(delay)
		delay = min(30*time.Second, delay*2)
	}
}
