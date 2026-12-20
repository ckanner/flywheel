package proc

import (
	"os"
	"os/exec"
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
		if !task.Read(args[1], &leader) || leader.PID != os.Getppid() || !leader.Alive() {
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
		leader.Kill(true)
		// 裁判没了也别长期留下空组的号码。中途被杀则由 Sweep 接手。
		var judge Record
		if task.Read(task.Dir+"judge.json", &judge) && !judge.Alive() {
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
	Out, Kind string
	done      chan struct{}
	stop      *os.File
}

func Start(kind string, cmd []string, dir, out string, env []string) *JobRun {
	r, w, e := os.Pipe()
	task.Must(e)
	defer r.Close()
	reader, output, e := os.Pipe()
	task.Must(e)
	defer output.Close()
	j := &JobRun{out, kind, make(chan struct{}), w}
	path := task.Dir + "jobs/" + task.Token() + ".json"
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
		// 组长或 worker 也可能被杀，裁判独立复核后才删登记。
		var rec Record
		if task.Read(path, &rec) {
			rec.Kill(true)
			task.Remove(path)
		}
		save()
		close(j.done)
	}()
	var rec Record
	for !task.Read(path, &rec) {
		if j.Done() {
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	task.Point("release")
	w.Write([]byte{1})
	return j
}
func (j *JobRun) Done() bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}
func (j *JobRun) Stop() {
	if !j.Done() {
		task.Point("cancel")
		j.stop.Close()
		<-j.done
	}
}
