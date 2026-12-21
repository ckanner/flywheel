package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 每次调用 Rex 都用新代号，连 split 失败后改用 window 也不复用回执。
func (h *Host) issue(role string, n int) Pane {
	old := h.Panes[role]
	var p Pane
	old.Gen.Next(func() {
		old.check(role)
		if old.Phase == "closing" {
			old.close(h, role)
		}
	}, func(gen task.Generation) {
		p = Pane{Gen: gen, Phase: "opening", Launch: n}
		if h.Mode == "none" {
			p.Phase = "local"
		} else {
			task.Put(p.Receipt(), nil, 0600)
		}
		h.checkCurrent()
		delete(h.Blocks, role)
		h.Panes[role] = p
		h.Save()
	})
	return p
}

func (h *Host) Open(role string, n int) error {
	args := []string{"run", task.ID}
	if role != "run" {
		args = []string{"seat", task.ID, role, task.Num(n)}
	}
	if h.Mode == "none" {
		name := "run.out"
		if role != "run" {
			name = "seat-" + role + ".out"
		}
		task.Point("output")
		log, err := os.OpenFile(task.Dir+name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		task.Must(err)
		defer log.Close()
		c := exec.Command(task.Self, args...)
		c.Stdout, c.Stderr = log, log
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		p := h.issue(role, n)
		c.Env = append(os.Environ(), "FW_HOME="+h.Home, "FW_HOST=none", "FW_PANE_GEN="+string(p.Gen))
		task.Point(role)
		task.Must(c.Start())
		go c.Wait()
		return nil
	}
	h.Panes[role].reconcile(h, role, time.Now().Add(time.Second), false)
	if p := h.Panes[role]; p.Phase == "ready" || p.Phase == "attached" {
		p.check(role)
		return nil
	}
	v := h.Visible()
	var failed error
	open := func(cmd ...string) bool {
		h.attach(role)
		if h.Panes[role].Phase == "attached" {
			return true
		}
		p := h.issue(role, n)
		f := p.lock(role, time.Now().Add(time.Second))
		defer f.Close()
		cmd = append(cmd, "-c", task.Config.Tree, "--keep-open", "--shell=none",
			"--env", "FW_HOME="+h.Home, "--env", "REX_SERVER="+h.Server,
			"--env", "FW_HOST="+h.Mode, "--env", "FW_PANE_GEN="+string(p.Gen),
			"--json", "--", task.Self)
		_, failed = h.rex(context.Background(), f, append(cmd, args...)...)
		if interrupted(failed) {
			task.Check(fmt.Errorf("%s：Rex %s：%w", f.Name(), cmd[0], failed))
		}
		if p.resolve(h, role, false, failed == nil) {
			return true
		}
		var exit *exec.ExitError
		if !errors.As(failed, &exit) || exit.ExitCode() < 0 {
			task.Check(fmt.Errorf("%s：Rex %s 未返回开窗回执：%w", f.Name(), cmd[0], failed))
		}
		return false
	}
	ok := false
	if role == "dev" && v[h.Blocks["run"]] {
		ok = open("split", "-s", h.Session, "-b", h.Blocks["run"], "--split=left", "--ratio", "66", "--focus=false")
	} else if role == "run" && v[h.Blocks["dev"]] {
		ok = open("split", "-s", h.Session, "-b", h.Blocks["dev"], "--split=right", "--ratio", "34", "--focus=false")
	}
	title := map[string]string{"run": "做", "dev": "做", "plan": "聊"}[role]
	if !ok && h.Session != "" {
		ok = open("window", "new", title, "-s", h.Session, "--focus=false")
		if !ok {
			h.Visible()
		}
	}
	if !ok && h.Session == "" {
		if !open("new", task.ID+" "+task.Config.Name, "--window", title) {
			return fmt.Errorf("Rex 无法新建会话：%w", failed)
		}
	} else if !ok {
		return fmt.Errorf("Rex 无法打开窗格：%w", failed)
	}
	return nil
}

// 只允许找回动作重新打开用户关掉的裁判格。
func (h *Host) Wake(force bool) bool {
	end := time.Now().Add(3 * time.Second)
	defer proc.MustLock(task.Dir+"host.lock", end).Close()
	if proc.Running() {
		return true
	}
	h = Load(false)
	if h.Mode != "none" {
		// 别的格子回执坏了，仍要能叫醒裁判来接停止和重开。
		h.Panes["run"].reconcile(h, "run", end, force)
		p := h.Panes["run"]
		id := h.Blocks["run"]
		if !force && !p.Unsettled() && (id == "" || !h.HasBlock(id)) {
			return false
		}
		if p.Phase == "ready" || p.Phase == "attached" {
			var starter proc.Record
			if starter.Read(p.Starting()) {
				if starter.Alive() {
					return waitRun()
				}
			} else if p.Block != "" && h.HasBlock(p.Block) && waitRun() {
				return true
			}
		}
		if proc.Running() {
			return true
		}
		h.Close("run")
	}
	task.Must(h.Open("run", 0))
	return waitRun()
}

func waitRun() bool {
	// run 先拿锁、登记，裁判才等这里的 host.lock。只看锁可能碰上另一位查询者。
	var registration error
	for end := time.Now().Add(task.RunWait()); ; time.Sleep(20 * time.Millisecond) {
		if proc.Running() {
			var run proc.Record
			registration = run.Load(task.Dir + "run.json")
			if registration == nil && run.Alive() {
				return true
			}
		}
		if !time.Now().Before(end) {
			break
		}
	}
	if !os.IsNotExist(registration) {
		task.Check(registration)
	}
	return false
}
