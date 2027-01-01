package proc

import (
	"errors"
	"fmt"
	"io"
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

type guardState struct {
	guardRecord
	Healthy bool `json:",omitempty"`
}

// A failed seat update needs evidence that outlives group cleanup. Keep
// at most one per role, separate from every record used to signal a process.
type startupProof struct{ Leader Record }

func proofPath(role string) string { return task.Dir + role + "-startup.json" }

func GuardHealthy(role string, leader Record) bool {
	if leader.PID <= 1 || leader.Born <= 0 || !leader.SeatGen.Valid() {
		return false
	}
	// Guards already running on the previous version recorded a bit here.
	var g guardState
	if task.Read(task.Dir+role+"-guard.json", &g) && g.Leader == leader && g.Healthy {
		return true
	}
	var proof startupProof
	return task.Read(proofPath(role), &proof) && proof.Leader == leader
}

const startupWindow = 3 * time.Second

type Client struct {
	Record
	Home    string `json:",omitempty"`
	Launch  int
	Healthy bool          `json:",omitempty"`
	History []task.Cursor `json:",omitempty"`
}

// 从头读过的新文件没有旧分界。换座位后仍要保留重读那一代自己的尾部。
func (c Client) Cuts(pos task.Cursor) []task.Cursor {
	if pos.ResetGen.Matches(c.SeatGen) {
		return nil
	}
	for i, cut := range c.History {
		if cut.Path == pos.Path && pos.ResetGen.Matches(cut.Gen) {
			return c.History[i:]
		}
	}
	return c.History
}

func SeatPath(role string, n int) string {
	return task.Dir + "seats/" + role + "-" + task.Num(n) + ".json"
}

func ClientAt(role string, n int) Client {
	var c Client
	path := SeatPath(role, n)
	if task.Read(path, &c) && (c.PID <= 1 || c.Born <= 0 || !c.SeatGen.Valid() || c.Launch != n) {
		task.Check(fmt.Errorf("%s：座位登记不完整或会话号不符", path))
	}
	for i := range c.History {
		c.History[i].Path = task.ChatPath(c.History[i].Path)
	}
	return c
}

// guard 独立于前台会话。3 持有组锁，4 报就绪，5 等客户端接手。
func Guard(role string) {
	if role != "dev" && role != "plan" {
		return
	}
	limitOutput()
	var owner Client
	if !task.Read(task.Mail(role+".json"), &owner) || owner.PID != os.Getppid() || !owner.Alive() {
		return
	}
	leader := owner.Record
	if !leader.SeatGen.Matches(task.Generation(os.Getenv("FW_SEAT_GEN"))) {
		return
	}
	path := task.Dir + role + "-guard.json"
	if err := Protect(func() { task.Save(path, guardRecord{Self(), leader}) }); err != nil {
		if MailIO(err) {
			task.Check(fmt.Errorf("%s：%w", WriteFailPrefix, err))
		}
		task.Check(err)
	}
	ready := os.NewFile(4, "ready")
	task.Point("ready")
	ready.Write([]byte{1})
	ready.Close()
	// 写端只在座位手里，exec 成功或座位退出时关闭。等锁、重放和起守护都不计时。
	started := os.NewFile(5, "等待客户端接手")
	_, err := started.Read(make([]byte, 1))
	started.Close()
	if err == io.EOF {
		window := task.Config.StartupWait(startupWindow)
		since := time.Now()
		var nextWrite time.Time
		marked := false
		for leader.Alive() {
			if time.Since(since) >= window && !time.Now().Before(nextWrite) {
				if !task.Current() {
					break
				}
				// 仍持组锁，后继者还不能改写登记。写不成也得留下来收组，并接着写。
				werr := Protect(func() {
					c := ClientAt(role, owner.Launch)
					if c.Record == leader {
						c.Healthy = true
						task.Save(SeatPath(role, owner.Launch), c)
					}
				})
				if werr == nil {
					break
				}
				if !marked {
					err := Protect(func() { task.Save(proofPath(role), startupProof{Leader: leader}) })
					marked = err == nil
					if err != nil && nextWrite.IsZero() {
						fmt.Fprintln(os.Stderr, err)
					}
				}
				if nextWrite.IsZero() {
					fmt.Fprintln(os.Stderr, werr)
				}
				if !MailIO(werr) {
					break
				}
				nextWrite = time.Now().Add(250 * time.Millisecond)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	for leader.Alive() {
		time.Sleep(20 * time.Millisecond)
	}
	task.WaitForHookExit(role)
	task.Check(cleanRecord(leader, path, time.Now().Add(ExitWait)))
}

// guard 在清组中途退出，下一位持锁者先接手它的登记。
func groupLock(role string, wait bool, end time.Time) (*os.File, error) {
	lockEnd := time.Now().Add(min(ExitWait, time.Until(end)))
	if !wait {
		lockEnd = time.Time{}
	}
	lock, err := Lock(task.Dir+role+".group.lock", lockEnd)
	if !wait && errors.Is(err, unix.EWOULDBLOCK) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	path := task.Dir + role + "-guard.json"
	var g guardRecord
	if err := task.ReadJSON(path, &g); err != nil {
		if os.IsNotExist(err) {
			return lock, nil
		}
		lock.Close()
		return nil, err
	}
	if g.Leader.PID <= 1 || g.Leader.Born <= 0 {
		lock.Close()
		return nil, fmt.Errorf("%s：守护登记缺少组长身份", path)
	}
	if g.Leader.Alive() {
		lock.Close()
		if wait {
			return nil, fmt.Errorf("%s：旧客户端 %d 还在运行", path, g.Leader.PID)
		}
		return nil, nil
	}
	if err := CheckOriginal(); err != nil {
		lock.Close()
		return nil, err
	}
	if err := cleanRecord(g.Leader, path, end); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func GroupFree(role string, wait bool, end time.Time) error {
	lock, err := groupLock(role, wait, end)
	if lock != nil {
		lock.Close()
	}
	return err
}

func GuardClient(role string) *os.File {
	sid, err := unix.Getsid(0)
	task.Must(err)
	if sid != os.Getpid() {
		panic("客户端需要由会话的头一个进程启动")
	}
	if unix.Getpgrp() != os.Getpid() {
		panic("客户端需要独立进程组")
	}
	lock, err := groupLock(role, true, time.Now().Add(ExitWait))
	task.Must(err)
	defer lock.Close()
	cmd := exec.Command(task.Self, "guard", task.ID, role)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	ready, write, err := os.Pipe()
	task.Must(err)
	defer ready.Close()
	started, untilExec, err := os.Pipe()
	task.Must(err)
	defer started.Close()
	cmd.ExtraFiles = []*os.File{lock, write, started}
	logPath := task.Dir + role + "-guard-" + task.Token() + ".out"
	defer logOutput(cmd, logPath).Close()
	task.Point("guard")
	task.Must(cmd.Start())
	write.Close()
	task.Must(ready.SetReadDeadline(time.Now().Add(task.SeatWait())))
	if _, err = ready.Read(make([]byte, 1)); err != nil {
		if errors.Is(err, io.EOF) {
			_ = cmd.Wait()
		}
		// The guard may have been killed in the middle of registration.
		// Fail this launch, retaining the seat diagnostic and the group lock
		// until its registration can be reclaimed by the next launch.
		untilExec.Close()
		failure := fmt.Errorf("等待 %s 守护进程 %d 就绪：%w", role, cmd.Process.Pid, err)
		if last := LastLine(logPath); last != "" {
			failure = fmt.Errorf("%w：%s", failure, last)
		}
		task.Check(failure)
	}
	return untilExec
}
