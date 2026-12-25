package proc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

type Record struct {
	PID     int             `json:"pid"`
	Born    int64           `json:"born"`
	Block   string          `json:"block"`
	SeatGen task.Generation `json:"seatGen,omitempty"`
}

func (r *Record) Load(path string) error {
	*r = Record{}
	if err := task.ReadJSON(path, r); err != nil {
		return err
	}
	if r.PID <= 1 || r.Born <= 0 {
		return fmt.Errorf("%s：缺少有效进程号或出生时间", path)
	}
	return nil
}

func (r *Record) Read(path string) bool {
	err := r.Load(path)
	if os.IsNotExist(err) {
		return false
	}
	task.Check(err)
	return true
}

func Lookup(pid int) Record {
	if pid <= 0 {
		return Record{}
	}
	k, e := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if e == unix.EIO || e == unix.ESRCH {
		return Record{}
	}
	task.Check(e)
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
		return fmt.Errorf("向进程 %d 发 %s：%v", r.PID, sig, err)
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

var getsid = unix.Getsid

// 组长不在时，自己的组仍属于它创建的会话。成员可能在列举后退出，查不准就重试。
func session(pids []int) (int, error) {
	sid := 0
	for _, pid := range pids {
		id, err := getsid(pid)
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
			if kerr := unix.Kill(-r.PID, unix.SIGKILL); kerr != nil {
				err = errors.New(kerr.Error())
			} else if !attempted && time.Until(end) < time.Millisecond {
				// 期限已过也发一次。内核接收信号后进程未必已经退出，留一拍再核对。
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
	if _, err := task.Stat(path); os.IsNotExist(err) {
		task.Point("lock")
	}
	return OpenLocked(path, os.O_CREATE|os.O_RDWR, end)
}

// 只来核对回执的进程不能创建丢失的回执。
func OpenLocked(path string, flags int, end time.Time) (*os.File, error) {
	gone := task.ParentGone()
	f, err := task.OpenFile(path, flags, 0600)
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
		select {
		case <-gone:
			f.Close()
			return nil, context.Canceled
		case <-time.After(min(10*time.Millisecond, time.Until(end))):
		}
	}
}

func MustLock(path string, end time.Time) *os.File {
	f, err := Lock(path, end)
	task.Must(err)
	return f
}

func Sweep(end time.Time) (jobs, seat error) {
	// 子裁判运行期间原盘可能重新挂载。父进程重启前也会按旧登记收组。
	if err := task.RetryRead(time.Time{}, CheckOriginal); err != nil {
		if task.Role == "judge" && task.ReadIO(err) {
			task.Check(err)
		}
		return nil, err
	}
	for _, role := range []string{"dev", "plan"} {
		seat = errors.Join(seat, GroupFree(role, false, end))
	}
	return SweepJobs(end), seat
}

func Starting(role string, launch int, id task.Generation) bool {
	if !id.CurrentPane(role, launch) {
		return false
	}
	task.Save(id.Starting(), Self())
	if os.Getenv("REX_BLOCK") != "" {
		task.Remove(id.ExecPID())
	}
	return true
}

type LostRun struct {
	Record
	Winner task.Generation
}

func reportOtherRun(g task.Generation) {
	var run RunRecord
	var alive bool
	err := Protect(func() {
		run = Registration()
		alive = run.Alive()
		if alive && os.Getenv("REX_BLOCK") != "" && g.CurrentPane("run", 0) {
			me := Self()
			task.Save(g.Lost(), LostRun{me, run.Gen})
			var starter Record
			if starter.Read(g.Starting()) && starter == me {
				task.Remove(g.Starting())
			}
		}
	})
	switch {
	case err != nil && !os.IsNotExist(err):
		fmt.Fprintf(os.Stderr, "已有一份在运行或交接中，无法核对登记：%v\n", err)
	case !alive:
		fmt.Fprintln(os.Stderr, "已有一份在运行或交接中，尚未确认当前进程")
	case run.Block != "":
		fmt.Fprintf(os.Stderr, "已有一份在运行或交接中（窗格 %s，进程号 %d）\n", run.Block, run.PID)
	default:
		fmt.Fprintf(os.Stderr, "已有一份在运行或交接中（进程号 %d）\n", run.PID)
	}
}

// 停机专用的父进程没有窗格，只能接手已经投递的停止请求。
func StopRun() task.Generation { return task.Generation("--stop=" + task.Instance()) }

func Run(g task.Generation) {
	current := task.PendingStop
	stop := strings.HasPrefix(string(g), "--stop=")
	if stop {
		if !current() {
			fmt.Fprintln(os.Stderr, "没有待办的停止，请用", task.Ctl("stop", task.ID, task.Home))
			return
		}
	} else {
		if !Starting("run", 0, g) {
			task.ExpiredPane()
		}
		current = func() bool { return g.CurrentPane("run", 0) }
	}
	// 终端消失时交还锁。撤销期内的关格没有挂断信号。
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		<-hup
		os.Exit(0)
	}()
	lock, err := takeRun(!stop)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, os.ErrDeadlineExceeded) {
		reportOtherRun(g)
		return
	}
	task.Must(err)
	defer lock.Close()
	done, err := ReadStopRetry(time.Time{})
	if !stop {
		task.Check(err)
	}
	if done {
		fmt.Fprintln(os.Stderr, Stopped)
	} else if current() {
		supervise(lock, stop)
	}
}
