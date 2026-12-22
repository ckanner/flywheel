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
	Leader   Record `json:"leader"`
	Worker   Record `json:"worker"`
}

func (r JobRecord) path() string { return task.Dir + "jobs/" + r.Gen + ".json" }

func readJob(path string) (JobRecord, error) {
	var r JobRecord
	if err := task.ReadJSON(path, &r); err != nil {
		return r, err
	}
	valid := r.Gen != "" && r.path() == path && r.JudgeGen != "" && r.Key != "" && filepath.IsAbs(r.Out)
	switch r.Kind {
	case "check", "review", "verify", "appeal", "queue":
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
		err = fmt.Errorf("%s：任务归属已变", r.path())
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
		role, group = "worker", &syscall.SysProcAttr{Setpgid: true}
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
	task.Save(r.path(), r)
	lock.Close()
	_, err = release.Write([]byte{1})
	return c, err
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
	lock := MustLock(task.Dir+"jobs.lock", time.Now().Add(ExitWait))
	defer lock.Close()
	r, err := r.current()
	task.Must(err)
	if r.Phase != "leader" {
		return
	}
	r.Phase = "ready"
	task.Save(r.path(), r)
	lock.Close()
	if !permitted(os.Stdin, wait) {
		return
	}
	lock = MustLock(task.Dir+"jobs.lock", time.Now().Add(ExitWait))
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

func (r JobRecord) judgeAlive() bool {
	var j Judge
	return task.Read(task.Dir+"judge.json", &j) && j.Gen.Matches(task.Generation(r.JudgeGen)) && j.Alive()
}

func (r JobRecord) runCommand(args []string, output *os.File, start func(*exec.Cmd) error) {
	lock := MustLock(task.Dir+"jobs.lock", time.Now().Add(ExitWait))
	defer lock.Close()
	r, err := r.current()
	task.Must(err)
	task.Point("command")
	if r.Phase != "worker" || r.Leader.PID != os.Getppid() || !r.Leader.Alive() || !r.judgeAlive() {
		return
	}
	c, err := task.Launch(context.Background(), args[0], args[1:], func(c *exec.Cmd) {
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: r.Leader.PID}
		c.Stdout, c.Stderr = output, output
	}, start)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	r.Phase = "running"
	task.Save(r.path(), r)
	lock.Close()
	disconnected := make(chan struct{})
	go func() {
		os.Stdin.Read(make([]byte, 1))
		close(disconnected)
	}()
	var success bool
	select {
	case err := <-c.Done:
		success = err == nil
	case <-disconnected:
	}
	// 醒来后重新核对清理权。接手者要先确认 worker 退出，才能接管组号。
	lock = MustLock(task.Dir+"jobs.lock", time.Now().Add(ExitWait))
	defer lock.Close()
	current, err := r.current()
	if err != nil || current != r {
		return
	}
	r.Phase = "failed"
	if success {
		r.Phase = "success"
	}
	task.Save(r.path(), r)
	lock.Close()
	if err := r.Leader.Kill(true, time.Now().Add(ExitWait)); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

// 锁住交接再收，防止刚确认 worker 不在，组长又起了一个。
func cleanJob(path string, expected *JobRecord, end time.Time) (bool, error) {
	lock, err := Lock(task.Dir+"jobs.lock", end)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	var r JobRecord
	if expected != nil {
		r, err = expected.current()
	} else {
		r, err = readJob(path)
	}
	if err != nil {
		if expected == nil && os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	var workerErr, groupErr error
	if r.Worker.PID != 0 {
		if err := r.Worker.Kill(false, end); err != nil {
			workerErr = fmt.Errorf("worker：%w", err)
		}
	}
	// 期限耗尽时组长那一组也要收到信号。任何一方还在都保留登记。
	if r.Leader.PID != 0 {
		groupErr = r.Leader.Kill(true, end)
		if groupErr == nil && r.Leader.Alive() {
			groupErr = fmt.Errorf("组长 %d 仍在运行", r.Leader.PID)
		}
	}
	if err := errors.Join(workerErr, groupErr); err != nil {
		return false, fmt.Errorf("%s：%w", path, err)
	}
	task.Remove(path)
	return r.Phase == "success", nil
}

func SweepJobs(end time.Time) error {
	return StopJobs(nil, end)
}

func StopJobs(active *JobRun, end time.Time) error {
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
		_, err := cleanJob(path, nil, end)
		jobs = errors.Join(jobs, err)
	}
	return errors.Join(failed, jobs)
}
