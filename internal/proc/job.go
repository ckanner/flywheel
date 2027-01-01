package proc

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

var JobRegistrationWait = 30 * time.Second

type JobRecord struct {
	Gen      string `json:"gen"`
	JudgeGen string `json:"judgeGen"`
	Kind     string `json:"kind"`
	Key      string `json:"key"`
	Out      string `json:"out"`
	Phase    string `json:"phase"`
	Reason   string `json:"reason,omitempty"`
	Leader   Record `json:"leader"`
	Worker   Record `json:"worker"`
}

func (r JobRecord) path() string { return task.Dir + "jobs/" + r.Gen + ".json" }

var errJobChanged = errors.New("任务归属已变")

func readJob(path string) (JobRecord, error) {
	return readJobBefore(path, time.Time{})
}
func readJobBefore(path string, end time.Time) (JobRecord, error) {
	return task.ReadOnceOrRetry(end, func() (JobRecord, error) { return loadJob(path) })
}
func loadJob(path string) (JobRecord, error) {
	var r JobRecord
	if err := task.ReadJSON(path, &r); err != nil {
		return r, err
	}
	if r.Gen != "" && r.path() != path {
		return r, fmt.Errorf("%s：%w", path, errJobChanged)
	}
	valid := r.Gen != "" && r.JudgeGen != "" && r.Key != "" && filepath.IsAbs(r.Out)
	switch r.Kind {
	case "check", "review", "verify", "appeal", "integrate", "queue", "draft", "approve", "part", "publish", "capacity", "inspect", "remind", "facts", "report", "report-review":
	default:
		valid = false
	}
	leader := r.Leader.PID > 1 && r.Leader.Born > 0
	worker := r.Worker.PID > 1 && r.Worker.Born > 0 && r.Worker.PID != r.Leader.PID
	switch r.Phase {
	case "planned":
		valid = valid && r.Leader == (Record{}) && r.Worker == (Record{})
	case "leader", "ready":
		valid = valid && leader && r.Worker == (Record{})
	case "stopping":
		valid = valid && leader && (worker || r.Worker == (Record{}))
	case "worker", "running", "success", "failed":
		valid = valid && leader && worker
	default:
		valid = false
	}
	if !valid {
		return r, fmt.Errorf("%s：任务登记不完整或阶段不符", path)
	}
	return r, nil
}

func (r JobRecord) current() (JobRecord, error) {
	got, err := readJob(r.path())
	if err == nil && (got.JudgeGen != r.JudgeGen || got.Kind != r.Kind || got.Key != r.Key || got.Out != r.Out ||
		(r.Leader.PID != 0 && got.Leader != r.Leader) || (r.Worker.PID != 0 && got.Worker != r.Worker)) {
		err = fmt.Errorf("%s：%w", r.path(), errJobChanged)
	}
	return got, err
}

// 启动方落盘后才发确认，中途退出则管道断开，子进程自行放弃。
// 子进程不能继承登记锁，否则卡在进入 Job 之前就会挡住清理。
func (r *JobRecord) spawn(lock, input, output *os.File, args []string, dir string, env []string, start func(*exec.Cmd) error) (task.Command, error) {
	ready, release, err := os.Pipe()
	if err != nil {
		return task.Command{}, err
	}
	defer ready.Close()
	defer release.Close()
	role, group := "job", &syscall.SysProcAttr{Setsid: true}
	if r.Phase == "ready" {
		// 先留在组长的会话里起命令。自己不能先当组长，否则随后无法 setsid。
		role, group = "worker", nil
		args = append([]string{"worker"}, args...)
	}
	var log *os.File
	defer func() {
		if log != nil {
			log.Close()
		}
	}()
	c, err := task.Launch(context.Background(), task.Self, append([]string{"job", task.ID}, args...), func(c *exec.Cmd) {
		c.Stdin, c.Dir, c.Env = input, dir, env
		c.SysProcAttr = group
		c.ExtraFiles = []*os.File{output, ready}
		log = logOutput(c, r.Out+"/"+role+".out")
		task.Point(role)
	}, start)
	if err != nil {
		return c, err
	}
	child := Lookup(c.PID)
	if child.Born == 0 {
		return c, fmt.Errorf("%s %d 在登记前退出", role, c.PID)
	}
	if role == "job" {
		r.Phase, r.Leader = "leader", child
	} else {
		r.Phase, r.Worker = "worker", child
	}
	if err := saveJob(*r); err != nil {
		return c, err
	}
	lock.Close()
	_, err = release.Write([]byte{1})
	return c, err
}

func saveJob(r JobRecord) error {
	err := Protect(func() { task.Save(r.path(), r) })
	if err != nil && MailIO(err) {
		return fmt.Errorf("%s：%w", WriteFailPrefix, err)
	}
	return err
}

func permitted(f *os.File, wait time.Duration) bool {
	fds := []unix.PollFd{{Fd: int32(f.Fd()), Events: unix.POLLIN}}
	for end := time.Now().Add(wait); time.Now().Before(end); {
		// poll 的毫秒参数只有 32 位。醒来后按单调时钟复核期限。
		ms := min(time.Until(end).Milliseconds(), math.MaxInt32)
		n, err := unix.Poll(fds, max(1, int(ms)))
		if err == unix.EINTR || (err == nil && n == 0) {
			continue
		}
		if err != nil {
			return false
		}
		_, err = f.Read(make([]byte, 1))
		return err == nil
	}
	return false
}

func jobStartupLock(wait time.Duration) *os.File {
	lock, err := Lock(task.Dir+"jobs.lock", time.Now().Add(wait))
	if errors.Is(err, os.ErrDeadlineExceeded) {
		// 子进程与裁判都能先看到超时。相同的锁故障应有相同的定位信息。
		task.Check(fmt.Errorf("等待锁 %sjobs.lock 超时：%w", task.Dir, err))
	}
	task.Check(err)
	return lock
}

func Job(args []string) {
	output := os.NewFile(3, "command")
	defer output.Close()
	unix.CloseOnExec(3)
	ready := os.NewFile(4, "registered")
	wait := task.OptionalSpec().JobWait(JobRegistrationWait)
	if len(args) < 5 || !permitted(ready, wait) {
		return
	}
	ready.Close()
	limit := limitOutput()
	start := func(c *exec.Cmd) error { return startChild(c, limit) }
	worker := args[0] == "worker"
	if worker {
		args = args[1:]
	}
	r := JobRecord{Gen: args[0], JudgeGen: args[1], Kind: args[2], Key: args[3], Out: os.Getenv("FW_OUT")}
	me := Self()
	if worker {
		r.Worker = me
		r.runCommand(args[4:], output, start)
		return
	}
	if unix.Getpgrp() != me.PID {
		panic("检查没有独立进程组")
	}
	r.Leader = me
	task.Point("register")
	lock := jobStartupLock(wait)
	defer lock.Close()
	r, err := r.current()
	task.Must(err)
	if r.Phase != "leader" {
		return
	}
	r.Phase = "ready"
	task.Check(saveJob(r))
	lock.Close()
	if !permitted(os.Stdin, wait) {
		return
	}
	lock = jobStartupLock(wait)
	defer lock.Close()
	current, err := r.current()
	task.Must(err)
	if current != r || !r.judgeAlive() {
		return
	}
	c, err := r.spawn(lock, os.Stdin, output, args, "", nil, start)
	task.Must(err)
	<-c.Done
}

// InJob permits the internal stage command only in the current registered
// group, including the short interval before the worker saves "running".
func InJob(kind, out, key string) error {
	names, err := task.List("jobs")
	if err != nil {
		return err
	}
	for _, name := range names {
		r, e := readJob(name)
		if e != nil {
			return e
		}
		if (r.Phase == "worker" || r.Phase == "running") && r.Kind == kind && r.Out == out && r.Key == key &&
			r.Leader.PID == syscall.Getpgrp() && r.Worker.PID == os.Getppid() && r.Worker.Alive() && r.Leader.Alive() && r.judgeAlive() {
			return task.CheckInstance(false)
		}
	}
	return errors.New("检查必须由本次任务登记的进程启动")
}
func (r JobRecord) judgeAlive() bool {
	var j Judge
	return task.Read(task.Dir+"judge.json", &j) && j.Gen.Matches(task.Generation(r.JudgeGen)) && j.Alive()
}

func (r JobRecord) runCommand(args []string, output *os.File, start func(*exec.Cmd) error) {
	task.Point("worker-lock")
	lock := jobStartupLock(task.OptionalSpec().JobWait(JobRegistrationWait))
	defer lock.Close()
	r, err := r.current()
	task.Must(err)
	task.Point("command")
	if r.Phase != "worker" || r.Leader.PID != os.Getppid() || !r.Leader.Alive() || !r.judgeAlive() {
		return
	}
	task.Check(task.CheckInstance(false))
	var box *os.File
	if r.Kind == "queue" {
		box, err = UseMail()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return
		}
	}
	c, err := task.Launch(context.Background(), args[0], args[1:], func(c *exec.Cmd) {
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: r.Leader.PID}
		c.Stdout, c.Stderr = output, output
		if r.Kind != "queue" {
			c.Env = task.ChildEnv(true)
		}
	}, start)
	if box != nil {
		box.Close()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	// 仍持启动锁，清理者还不能收组。只另建进程组时，组长一退，
	// 系统会给停住的孤儿组发 HUP 和 CONT，收组到一半就会失去后备。
	if _, err := unix.Setsid(); err != nil {
		task.Must(unix.Setpgid(0, 0))
		fmt.Fprintln(os.Stderr, err)
	}
	r.Phase = "running"
	// 命令已经起了。即使登记 running 时出错，也要放开登记锁再收组。
	var outcome, reason string
	disconnected := make(chan struct{})
	defer func() { r.finishCommand(outcome, reason, disconnected) }()
	err = saveJob(r)
	lock.Close()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	go func() {
		os.Stdin.Read(make([]byte, 1))
		close(disconnected)
	}()
	select {
	case result := <-c.Done:
		outcome = "failed"
		if result == nil {
			outcome = "success"
		} else {
			reason = result.Error()
		}
	case <-disconnected:
	}
}

func (r JobRecord) finishCommand(outcome, reason string, disconnected <-chan struct{}) {
	// 醒来后重新核对清理权。接手者要先确认 worker 退出，才能接管组号。
	current, err := r.current()
	// 收组会让组长退出，裁判随即来取结果。只有本代 worker 写结果。
	// 断线没有可交付的结果，直接收组。
	if outcome != "" && err == nil && current == r {
		r.Phase, r.Reason = outcome, reason
	retry:
		for end := time.Now().Add(task.OptionalSpec().JobWait(JobRegistrationWait)); ; {
			e := saveJob(r)
			if e == nil {
				break
			}
			if !MailIO(e) || !task.Current() || !time.Now().Before(end) {
				fmt.Fprintln(os.Stderr, e)
				break
			}
			select {
			case <-disconnected:
				fmt.Fprintln(os.Stderr, e)
				break retry
			case <-time.After(min(250*time.Millisecond, time.Until(end))):
			}
			if cur, ce := r.current(); ce != nil {
				err = ce
				break
			} else if cur != current {
				if cur == r {
					break
				}
				break
			}
		}
		if err == nil {
			_, err = r.current()
		}
	}
	// 正常撤登记要先等 worker 退出。自己还活着而登记不见了，仍得收组。
	if errors.Is(err, errJobChanged) {
		return
	}
	if err := r.Leader.Kill(true, time.Now().Add(ExitWait)); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func (r JobRecord) stopProcesses(end time.Time) error {
	// 清理者随时可能被杀。组还没空时必须留下组外的 worker 接手。
	if err := r.Leader.Kill(true, end); err != nil {
		return err
	}
	if r.Leader.Alive() {
		return fmt.Errorf("组长 %d 仍在运行", r.Leader.PID)
	}
	if r.Worker.PID != 0 {
		if err := r.Worker.Kill(false, end); err != nil {
			return fmt.Errorf("worker：%w", err)
		}
	}
	return nil
}

func (r JobRecord) revokeStart() error {
	switch r.Phase {
	case "leader", "ready", "worker":
		r.Phase = "stopping"
		return Protect(func() { task.Save(r.path(), r) })
	}
	return nil
}

func cleanJob(path string, expected *JobRecord, end time.Time, note func(error)) (bool, string, string, error) {
	var reported error
	report := func(e error) {
		if e == nil {
			return
		}
		reported = errors.Join(reported, e)
		if note != nil {
			note(e)
		}
	}
	// 卡住的持锁者可能正是要收的进程。先试锁，收完再等锁核对、撤登记。
	lockPath := task.Dir + "jobs.lock"
	lock, lockErr := Lock(lockPath, time.Time{})
	if lock != nil {
		defer lock.Close()
	}
	var r JobRecord
	var err error
	if expected != nil {
		r, err = expected.current()
	} else {
		r, err = readJobBefore(path, end)
	}
	if err != nil {
		if !os.IsNotExist(err) {
			if !task.ReadIssue(err) || !errors.Is(lockErr, unix.EWOULDBLOCK) {
				report(lockErr)
			}
			report(err)
		}
		// 登记已丢时只认自己手里的身份。清理可以成功，执行结果不能采信。
		if expected != nil && expected.Leader.PID != 0 && !errors.Is(err, errJobChanged) {
			if lock != nil {
				lock.Close()
			}
			if stopErr := expected.stopProcesses(end); stopErr != nil {
				if os.IsNotExist(err) {
					report(lockErr)
					report(err)
				}
				report(stopErr)
				return false, "", "", reported
			}
		}
		if os.IsNotExist(err) {
			return false, "", "", nil
		}
		return false, "", "", reported
	}
	// 没拿到锁时可能还看不到组长或 worker。只在补齐身份时再收一遍。
	for lock == nil || r.Leader.PID != 0 {
		if lock != nil {
			// 未撤掉放行资格就不能放锁，否则迟到的 worker 仍能起命令。
			if err := r.revokeStart(); err != nil {
				report(fmt.Errorf("%s：%w", path, err))
				if stopErr := r.stopProcesses(end); stopErr != nil {
					report(fmt.Errorf("%s：%w", path, stopErr))
				}
				return false, "", r.Phase, reported
			}
			lock.Close()
		}
		if r.Leader.PID != 0 {
			if err := r.stopProcesses(end); err != nil {
				report(fmt.Errorf("%s：%w", path, errors.Join(lockErr, err)))
				return false, "", r.Phase, reported
			}
		}
		lock, lockErr = Lock(lockPath, end)
		if lockErr != nil {
			report(lockErr)
			return false, "", r.Phase, reported
		}
		defer lock.Close()
		current, err := r.current()
		if err != nil {
			if os.IsNotExist(err) {
				return false, "", "", nil
			}
			report(err)
			return false, "", r.Phase, reported
		}
		if current.Leader == r.Leader && current.Worker == r.Worker {
			break
		}
		r = current
	}
	task.Remove(path)
	return r.Phase == "success", r.Reason, r.Phase, nil
}

func SweepJobs(end time.Time) error {
	return StopJobs(nil, end)
}

func StopJobs(active *JobRun, end time.Time) error {
	// 原盘可能中途挂回，备份里的 jobs/ 仍指向原件。
	if err := CheckOriginal(); err != nil {
		return err
	}
	var failed error
	if active != nil {
		failed = active.Stop(end)
	}
	paths, jobs := task.List("jobs")
	for _, path := range paths {
		// 后台已经收过的那一组不再花第二份期限。超时还没交回结果的仍要尝试。
		if active != nil && path == active.path && active.Done() {
			continue
		}
		var err error
		fault := Protect(func() { _, _, _, err = cleanJob(path, nil, end, nil) })
		jobs = errors.Join(jobs, err, fault)
	}
	return errors.Join(failed, jobs)
}

// ActiveReviews only returns live workers belonging to the current judge.
// It never unblocks, removes or replaces a registration.
func ActiveReviews() ([]JobRecord, error) {
	files, err := task.List("jobs")
	if err != nil {
		return nil, err
	}
	var out []JobRecord
	for _, f := range files {
		r, e := loadJob(f)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if (r.Kind == "review" || r.Kind == "integrate") && r.Phase == "running" && r.Worker.Alive() && r.Leader.Alive() && r.judgeAlive() {
			out = append(out, r)
		}
	}
	return out, nil
}
