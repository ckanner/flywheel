package proc

import (
	"fmt"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 第 3 号描述符把命令输出直接送给组外的裁判，组长和 worker 各有自己的日志。
func Job(args []string) {
	output := os.NewFile(3, "command")
	defer output.Close()
	unix.CloseOnExec(3)
	limit := limitOutput()
	if len(args) > 2 && args[0] == "worker" {
		var leader Record
		if !leader.Read(args[1]) || leader.PID != os.Getppid() || !leader.Alive() {
			return
		}
		cmd := exec.Command(args[2], args[3:]...)
		// worker 留在组外。命令回到组长那一组，裁判断线或命令结束都由 worker 收。
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: leader.PID}
		cmd.Stdout, cmd.Stderr = output, output
		task.Point("command")
		if startChild(cmd, limit) != nil {
			return
		}
		done := make(chan bool, 1)
		go func() { done <- cmd.Wait() == nil }()
		go func() {
			os.Stdin.Read(make([]byte, 1))
			done <- false
		}()
		if <-done {
			task.Put(os.Getenv("FW_OUT")+"/ok", nil, 0600)
		}
		// 裁判没了也别长期留下空组的号码。中途被杀则由 Sweep 接手。
		var judge Record
		if leader.Kill(true, time.Now().Add(ExitWait)) == nil && judge.Read(task.Dir+"judge.json") && !judge.Alive() {
			task.Remove(args[1])
		}
		return
	}
	r := Self()
	if unix.Getpgrp() != r.PID || len(args) == 0 {
		panic("检查没有独立进程组")
	}
	task.Save(args[0], r)
	if _, e := os.Stdin.Read(make([]byte, 1)); e != nil || len(args) < 2 {
		task.Remove(args[0])
		return
	}
	c := exec.Command(task.Self, append([]string{"job", task.ID, "worker"}, args...)...)
	c.Stdin = os.Stdin
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.ExtraFiles = []*os.File{output}
	defer logOutput(c, os.Getenv("FW_OUT")+"/worker.out").Close()
	task.Point("worker")
	if startChild(c, limit) == nil {
		c.Wait()
	}
}

type JobRun struct {
	Out, Kind, path string
	leader          Record
	done            atomic.Bool
	stop            *os.File
}

func Start(kind string, cmd []string, dir, out string, env []string) *JobRun {
	r, w, e := os.Pipe()
	task.Must(e)
	defer r.Close()
	reader, output, e := os.Pipe()
	task.Must(e)
	defer output.Close()
	path := task.Dir + "jobs/" + task.Token() + ".json"
	j := &JobRun{Out: out, Kind: kind, path: path, stop: w}
	c := exec.Command(task.Self, append([]string{"job", task.ID, path}, cmd...)...)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	c.Stdin, c.Dir, c.Env = r, dir, env
	c.ExtraFiles = []*os.File{output}
	defer logOutput(c, out+"/job.out").Close()
	task.Point("job")
	task.Must(c.Start())
	save := capture(reader, out+"/command.out")
	go func() {
		c.Wait()
		w.Close()
		save()
		j.done.Store(true)
	}()
	for {
		err := j.leader.Load(path)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) {
			w.Close()
			task.Check(err)
		}
		if j.Done() {
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	task.Point("release")
	w.Write([]byte{1})
	return j
}
func (j *JobRun) Done() bool { return j.done.Load() }
func (j *JobRun) Stop(end time.Time) error {
	end = time.Now().Add(min(ExitWait, time.Until(end)))
	if !j.Done() {
		task.Point("cancel")
		j.stop.Close()
	}
	// 组长也可能收不到信号，不能先等它退出。
	if j.leader.Born != 0 {
		if err := j.leader.clean(j.path, end); err != nil {
			return err
		}
	}
	if err := waitForExit(end, func() bool { return !j.Done() }); err != nil {
		return fmt.Errorf("等待 %s 组长 %d 退出和输出收尾：%w", j.Kind, j.leader.PID, err)
	}
	return nil
}
