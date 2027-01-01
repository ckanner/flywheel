package proc

import (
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

type Record = task.Record

const ExitWait = task.ExitWait

func Lookup(pid int) Record { return task.Lookup(pid) }
func Self() Record          { return task.SelfRecord() }

func cleanRecord(r Record, path string, end time.Time) error {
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
	if err := CheckOriginal(); err != nil {
		if task.Role == "judge" && task.ReadIssue(err) {
			task.Check(err)
		}
		return nil, err
	}
	if task.Role == "run" {
		jobs = task.SweepQueries(end, nil)
	}
	for _, role := range []string{"dev", "plan"} {
		seat = errors.Join(seat, GroupFree(role, false, end))
	}
	return errors.Join(jobs, SweepJobs(end)), seat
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

// Screen is started only in the elected run process. Both callbacks must
// be bounded even if the terminal goes away while the child is running.
type Screen func() (notice func(string), close func())

func Run(g task.Generation) { RunWithScreen(g, nil) }

func RunWithScreen(g task.Generation, screen Screen) {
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
	done, err := ReadStop()
	if !stop {
		task.Check(err)
	}
	if done {
		fmt.Fprintln(os.Stderr, Stopped)
	} else if current() {
		supervise(lock, stop, screen)
	}
}
