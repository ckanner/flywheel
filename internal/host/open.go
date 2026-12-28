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
		// 等旧窗格关完时，恢复的父进程可能已经接手。
		if role == "run" && proc.Registration().Alive() {
			return
		}
		p = Pane{Gen: gen, Phase: "opening", Launch: n}
		if h.Mode == "none" {
			p.Phase = "local"
		} else {
			task.Put(p.Receipt(), nil, 0600)
		}
		h.checkCurrent()
		h.retire(role)
		delete(h.Blocks, role)
		h.Panes[role] = p
		h.Save()
	})
	return p
}

func CheckOpening() {
	// 停妥后原件就会撤走，先看原件再查停妥的事实。
	pending := task.PendingStop()
	if proc.StopComplete() {
		task.Check(errors.New(proc.Stopped))
	}
	if pending {
		// 投信的人可能已经退出。没有父进程接手时也只能接着停。
		if !proc.Registration().Alive() {
			StartStop()
		}
		task.Check(errors.New("任务正在停止"))
	}
}

func (h *Host) Open(role string, n int) error {
	return h.OpenWith(role, n, nil)
}

func (h *Host) OpenWith(role string, n int, before func(task.Generation)) error {
	check := func(p Pane) {
		// 命令还没发出去，不能让停止把这份空回执当成格号未确认。
		if err := task.Try(CheckOpening); err != nil {
			p.Phase = "closed"
			h.Panes[role] = p
			h.Save()
			task.Check(err)
		}
	}
	issue := func() Pane {
		p := h.issue(role, n)
		if p.Gen != "" && before != nil {
			check(p)
			before(p.Gen)
		}
		return p
	}
	args := []string{"run", task.ID}
	if role != "run" {
		args = []string{"seat", task.ID, role, task.Num(n)}
	}
	return h.terminal().launch(role, args, issue, check)
}

func (headless) launch(role string, args []string, issue func() Pane, check func(Pane)) error {
	name := "run.out"
	if role != "run" {
		name = "seat-" + role + ".out"
	}
	task.Point("output")
	log, err := task.OpenFile(task.Dir+name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	task.Must(err)
	defer log.Close()
	c := exec.Command(task.Self, args...)
	c.Stdout, c.Stderr = log, log
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	CheckOpening()
	p := issue()
	if p.Gen == "" {
		return nil
	}
	c.Args = append(c.Args, string(p.Gen))
	c.Env = append(task.ChildEnv(false), "FW_HOME="+task.Home)
	task.Point(role)
	check(p)
	task.Must(c.Start())
	go c.Wait()
	return nil
}

func (r rexTerminal) launch(role string, args []string, issue func() Pane, check func(Pane)) error {
	h := r.Host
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
		CheckOpening()
		p := issue()
		if p.Gen == "" {
			return true
		}
		f := p.lock(role, time.Now().Add(time.Second))
		defer f.Close()
		if role == "run" && os.Getenv("FW_REDUCE_MOTION") == "1" {
			cmd = append(cmd, "--env", "FW_REDUCE_MOTION=1")
		}
		cmd = append(cmd, "-c", task.Config.Tree, "--keep-open", "--shell=none")
		cmd = append(h.paneEnv(cmd), "--env", task.InstanceEnv(), "--json", "--")
		// 起动登记本身也可能只写到一半。exec 保留进程号，先给这一格留下线索。
		cmd = append(cmd, "/bin/sh", "-c", `printf '%s\n' "$$" > "$0.tmp" && /bin/mv -f "$0.tmp" "$0" || exit 1; exec "$@"`, p.Gen.ExecPID())
		cmd = append(cmd, task.Self)
		cmd = append(cmd, args...)
		check(p)
		_, failed = h.rex(context.Background(), p.Gen, f, append(cmd, string(p.Gen))...)
		if interrupted(failed) {
			task.Check(fmt.Errorf("%s：Rex %s：%w", p.Receipt(), cmd[0], failed))
		}
		if p.resolve(h, role, false, failed == nil) {
			// 等回执期间可能已经停妥。先记格号，关格的才能接手。
			CheckOpening()
			return true
		}
		var exit *exec.ExitError
		if !errors.As(failed, &exit) || exit.ExitCode() < 0 {
			task.Check(fmt.Errorf("%s：Rex %s 未返回开窗回执：%w", p.Receipt(), cmd[0], failed))
		}
		return false
	}
	ok := false
	if role == "plan" && h.Chat && !h.WorkLayout && v[h.Blocks["run"]] {
		ok = open("split", "-s", h.Session, "-b", h.Blocks["run"], "--split=left", "--ratio", "66", "--focus=false")
	} else if role == "run" && h.Chat && !h.WorkLayout && v[h.Blocks["plan"]] {
		ok = open("split", "-s", h.Session, "-b", h.Blocks["plan"], "--split=right", "--ratio", "34", "--focus=false")
	} else if role == "dev" && (!h.Chat || h.WorkLayout) && v[h.Blocks["run"]] {
		ok = open("split", "-s", h.Session, "-b", h.Blocks["run"], "--split=left", "--ratio", "66", "--focus=false")
	} else if role == "run" && v[h.Blocks["dev"]] {
		ok = open("split", "-s", h.Session, "-b", h.Blocks["dev"], "--split=right", "--ratio", "34", "--focus=false")
	}
	title := map[string]string{"run": "做", "dev": "做", "plan": "聊"}[role]
	if h.Chat && !h.WorkLayout && role == "run" {
		title = "聊"
	}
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

func StartStop() <-chan error {
	task.Check(task.CheckInstance(true))
	log, err := task.OpenFile(task.Dir+"run.out", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	task.Check(err)
	defer log.Close()
	task.Point("run")
	cmd, err := task.Launch(context.Background(), task.Self, []string{"run", task.ID, string(proc.StopRun())}, func(c *exec.Cmd) {
		c.Env = append(task.ChildEnv(false), "REX_BLOCK=")
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		c.Stdout, c.Stderr = log, log
	}, (*exec.Cmd).Start)
	task.Check(err)
	return cmd.Done
}

// 只等父进程报到，确认用户关了窗格才返回 false。交回 host.lock 后再问裁判就绪。
func (h *Host) Wake(force bool) bool {
	if force {
		return h.WakeAt(task.Now())
	}
	return h.WakeAt(0)
}

// WakeAt takes the original find time in Unix milliseconds, or zero for
// automatic delivery. A queued find cannot retry a competing failed stop.
func (h *Host) WakeAt(started int64) bool {
	force := started != 0
	checkStop := func() {
		if force {
			if why := proc.StopStatus(started); why != "" {
				task.Check(errors.New(why))
			}
		}
	}
	checkStop()
	r := proc.Registration()
	// A startup or failed-stop status can be cleared while the probe is
	// outstanding. Recheck that same generation instead of waiting for its
	// healthy, non-closing process to die. Never carry an answer to a new run.
	until := time.Now().Add(task.RunWait())
	for !r.StopOnly && r.Exit == "" && r.Alive() {
		a := r.Ask()
		current := proc.Registration()
		if a.Phase == proc.Closing || current.Record != r.Record || current.Gen != r.Gen || current.JudgeGen != r.JudgeGen {
			break
		}
		if current == r && r.Alive() {
			return true
		}
		if !time.Now().Before(until) {
			task.Check(fmt.Errorf("父进程登记持续变化，未确认是否收尾"))
		}
		r = current
	}
	r.WaitExit()
	end := time.Now().Add(task.WakeWait())
	defer proc.MustLock(task.Dir+"host.lock", end).Close()
	r = proc.Registration()
	checkStop()
	CheckOpening()
	if r.Alive() {
		return true
	}
	task.Check(task.CheckInstance(false))
	h = Load()
	if h.Mode == "none" {
		p := h.Panes["run"]
		if p.Phase == "local" {
			exited, known, err := p.StarterExited()
			task.Check(err)
			if known && !exited {
				proc.RequireParent()
				return true
			}
		}
	} else {
		h.Panes["run"].reconcile(h, "run", end, force)
		p := h.Panes["run"]
		id := h.Blocks["run"]
		if !force && !p.Unsettled() && (id == "" || !h.HasBlock(id)) {
			// 旧位置消失时，也可能已经有人从另一格接手。
			return proc.Registration().Alive()
		}
		if p.Phase == "ready" || p.Phase == "attached" {
			exited, known, err := p.StarterExited()
			if !known {
				block := p.Block
				if p.Phase == "attached" {
					block = id
				}
				exited = !h.HasBlock(block)
				if !exited {
					task.Check(err)
				}
			}
			if !exited {
				proc.RequireParent()
				return true
			}
		}
		if proc.Registration().Alive() {
			return true
		}
		CheckOpening()
		h.Close("run")
	}
	task.Must(h.Open("run", 0))
	proc.RequireParent()
	return true
}
