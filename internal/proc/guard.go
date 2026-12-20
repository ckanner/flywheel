package proc

import (
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

type guardRecord struct {
	Record
	Leader Record
}

const startupWindow = 3 * time.Second

// 活着时裁判也能独立确认。已经退出的只能认守护进程留下的同一次启动凭据。
func (r Record) Healthy(role string, alive bool) bool {
	if alive {
		return time.Since(time.Unix(0, r.Born)) >= startupWindow
	}
	var healthy Record
	return task.Read(task.Dir+role+"-healthy.json", &healthy) && healthy == r
}

// guard 独立于前台会话。第 3 号描述符持有组锁，第 4 号专用于报就绪。
func Guard(role string) {
	if role != "dev" && role != "plan" {
		return
	}
	limitOutput()
	var leader Record
	if !task.Read(".fw/"+role+".json", &leader) || leader.PID != os.Getppid() || !leader.Alive() {
		return
	}
	path := task.Dir + role + "-guard.json"
	task.Save(path, guardRecord{Self(), leader})
	ready := os.NewFile(4, "ready")
	task.Point("ready")
	ready.Write([]byte{1})
	ready.Close()
	// 即使裁判一直不在，也留下活过启动期的凭据。
	deadline := time.Unix(0, leader.Born).Add(startupWindow)
	for time.Now().Before(deadline) && leader.Alive() {
		time.Sleep(min(20*time.Millisecond, time.Until(deadline)))
	}
	if leader.Alive() {
		task.Save(task.Dir+role+"-healthy.json", leader)
	}
	for leader.Alive() {
		time.Sleep(20 * time.Millisecond)
	}
	leader.clean(path)
}

// guard 在清组中途退出，下一位持锁者先接手它的登记。
func groupLock(role string, wait bool) (*os.File, error) {
	lock := Lock(task.Dir+role+".group.lock", wait)
	path := task.Dir + role + "-guard.json"
	var g guardRecord
	if lock == nil || !task.Read(path, &g) || g.Leader.PID == 0 {
		return lock, nil
	}
	if g.Leader.Alive() {
		lock.Close()
		if wait {
			panic("旧客户端还在运行")
		}
		return nil, nil
	}
	if err := g.Leader.clean(path); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}
func GroupFree(role string, wait bool) (bool, error) {
	lock, err := groupLock(role, wait)
	if lock != nil {
		lock.Close()
	} else if wait && err == nil {
		err = os.ErrDeadlineExceeded
	}
	return lock != nil, err
}

func GuardClient(role string) {
	if unix.Getpgrp() != os.Getpid() {
		panic("客户端需要独立进程组")
	}
	lock, err := groupLock(role, true)
	task.Must(err)
	defer lock.Close()
	cmd := exec.Command(task.Self, "guard", task.ID, role)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	ready, write, err := os.Pipe()
	task.Must(err)
	defer ready.Close()
	cmd.ExtraFiles = []*os.File{lock, write}
	defer logOutput(cmd, task.Dir+role+"-guard-"+task.Token()+".out").Close()
	task.Point("guard")
	task.Must(cmd.Start())
	write.Close()
	if _, err = ready.Read(make([]byte, 1)); err != nil {
		os.Exit(1)
	}
}
