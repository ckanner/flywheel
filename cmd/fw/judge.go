package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

type runner struct {
	*task.State
	h     *host.Host
	job   *proc.JobRun
	cache task.Cache
	// 一轮内只用开头的版本。开始事件也记这份，重启时从事件还原。
	view task.Snapshot
	// 先看到记录就算忙，但等钩子验信才记入 Turns。没等到就用记录里的提示补。
	prompt string
	// blocking 是还挡着客户端的钩子。Sent 记本次敲门后的空闲起点，
	// 钩子退出或上一轮结束时重置，避免把客户端忙碌的时间算成丢信。
	blocking proc.Record
	// Opening 从带信启动到首次钩子或超时。Stage 记录该跑哪道检查，
	// 收到结果时推进，取消或做完时清空。job 只代表本进程实际启动的那一次。
	shown    string
	failed   int64
	retire   bool
	lastOpen map[string]int64
}

func judge(parent int) {
	j := replay(true)
	j.h = host.Claim()
	j.lastOpen = j.h.Opened
	defer j.cancel()
	task.Save(task.Dir+"judge.json", proc.Self())
	cleanTrees()
	j.bindMailbox()
	j.publish()
	j.record("restart", facts{})
	var next int64
	for os.Getppid() == parent {
		j.input(task.Files("in"))
		if j.retire || j.Stopped {
			if j.Stopped {
				j.sweep(true)
			}
			return
		}
		if j.Mailbox == "" && task.Now() >= next {
			if _, e := os.Stat(task.Dir); os.IsNotExist(e) {
				return
			}
			j.tick()
			next = task.Now() + int64(task.Config.MS.Poll)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func (j *runner) publish() {
	if j.Mailbox == "" && !j.Stopped {
		hook.Flush(j.State)
	}
	task.Save(task.Dir+"state.json", j.State)
	j.draw()
}
func (j *runner) input(paths []string) {
	for _, p := range paths {
		var m task.Message
		if !task.Read(p, &m) {
			continue
		}
		t := j.view
		name := filepath.Base(p)
		if j.Mailbox != "" && m.Op == "resume" && m.Launch == 0 {
			j.bindMailbox()
		}
		if m.Launch != 0 {
			role, launch := "dev", j.Gate.Launch
			if m.Op == "plan" {
				role, launch = "plan", 1
			}
			r := proc.Record{PID: m.HookPID, Born: m.HookBorn}
			// 开始钩子已退出时，客户端可能写到一半，交给对话记录补。
			if j.Mailbox == "" && m.Launch == launch && m.PID == j.seat(role, launch).PID &&
				(m.Op != "start" || r.Alive()) {
				// 排队的信可能紧跟着另一次改动，趁客户端还没读信先验版本。
				if m.Op == "start" && !j.Turns[m.Turn] && hook.Pending(j.State) {
					t = j.snapshot()
					if t.Code == "" || !r.Alive() {
						continue
					}
				}
				if m.Op == "stop" || m.Op == "start" && j.Turn != "" && j.Turn != m.Turn {
					j.transcript(t)
				}
				if j.Opening && m.Op != "plan" || m.Op == "stop" && j.Turn == m.Turn {
					j.blocking = r
				}
				d := j.observe(t)
				d.Message = &m
				j.record("hook."+m.Op, d)
			}
		} else {
			why := ""
			d := facts{ID: name, Message: &m}
			if j.Used["ctl/"+name] {
				j.retire = m.Op == "retire"
			} else if slices.Contains([]string{"merge", "ack", "rework"}, m.Op) && !j.page(&d) {
				why = "交付页暂不可用，请等会话空闲并确认窗格已打开"
			} else if j.record("ctl."+m.Op, d) == "reject" {
				why = "未收下，请核对当前状态、编号和版本"
			}
			if j.Gate.Paused || j.Gate.Quota {
				j.cancel()
			}
			if j.Stopped {
				j.sweep(true)
			}
			task.Save(task.Dir+"out/"+name, why)
		}
		task.Remove(p)
		if j.Stopped || j.retire {
			break
		}
	}
}
func (j *runner) snapshot() (t task.Snapshot) {
	defer func() {
		if e := recover(); e != nil {
			if j.failed == 0 {
				j.failed = task.Now()
			}
			if task.Now()-j.failed >= 10000 {
				j.record("unreadable", facts{ID: fmt.Sprint(e)})
			}
		}
	}()
	t = j.cache.Tree()
	j.failed = 0
	return
}
func (j *runner) page(d *facts) bool {
	if j.Mailbox != "" || j.Stopped || j.Gate.Done || j.Reopen != "" {
		return false
	}
	j.transcript(j.view)
	if j.Session != "idle" {
		return false
	}
	t := j.snapshot()
	if t.Code == "" || j.panes() == nil || j.Gate.Paused {
		return false
	}
	j.transcript(j.view)
	d.Code, d.Table = t.Code, t.Table
	return j.Session == "idle"
}

func (j *runner) panes() map[string]bool {
	s := j.State
	v := j.h.Visible(false)
	for role, id := range j.h.Blocks {
		if v != nil && role != s.Reopen && slices.Contains(s.Held, role) == v[id] {
			kind := "hold"
			if v[id] {
				kind = "resume"
			}
			j.record(kind, facts{ID: role})
		}
	}
	return v
}
func (j *runner) tick() {
	s, g := j.State, j.Gate
	v := j.panes()
	if g.Done {
		return
	}
	j.transcript(j.view)
	if s.Turn != "" && (s.End != 0 && task.Now()-s.End >= int64(task.Config.MS.Grace) || !j.seat("dev", g.Launch).Alive()) {
		j.record("timeout", j.observe(j.view))
	}
	if s.Session == "grace" && s.Turn == "" && task.Now() >= s.GraceUntil {
		j.record("grace.done", facts{})
	}
	t := j.view
	d := facts{Code: t.Code, Table: t.Table}
	if s.Turn == "" {
		// 先取回执，再扫代码。扫描中若有一轮开始，整批观察都留到停下再取。
		d = j.observe(t)
		t = j.snapshot()
		if t.Code == "" {
			if g.Paused {
				j.cancel()
			}
			return
		}
		j.transcript(j.view)
		if s.Turn != "" {
			return
		}
		d.Code, d.Table = t.Code, t.Table
	}
	if s.Stage != "" && !j.active(t) {
		j.cancel()
		j.record("cancel", facts{Code: t.Code, Table: t.Table})
	} else if g.Paused || g.Quota {
		j.cancel()
	} else if j.job != nil && j.job.Done() {
		out := j.job.Out
		j.cancel()
		var r result
		d := facts{}
		if _, e := os.Stat(out + "/ok"); e == nil && task.Read(out+"/result.json", &r) && r.valid(s.Stage) {
			d.Result = &r
		}
		j.record(s.Stage+".result", d)
	}
	if j.blocking.PID != 0 && !j.blocking.Alive() {
		j.blocking = proc.Record{}
		if hook.Pending(s) && s.Knock == g.Letter.Knock && s.Attempts["dev"] <= 1 {
			j.record("idle", facts{})
		}
	}
	for {
		if g.Wait != nil || g.Paused || g.Quota || s.Session != "idle" {
			d.Question, d.Dispute = nil, nil
		}
		d.Lost = j.blocking.PID == 0 && !s.Opening && hook.Pending(s) && g.Letter.Knock == s.Knock && task.Now()-s.Sent >= int64(task.Config.MS.Lost)
		switch j.record("step", d) {
		case "reject":
			d.Dispute = j.observe(t).Dispute
			continue
		case "return", "upgrade", "segment", "unpage", "drop":
			d.Question, d.Dispute = nil, nil
			continue
		}
		break
	}
	if j.job != nil && (j.job.Kind != s.Stage || !j.active(t)) {
		j.cancel()
	}
	if v != nil {
		j.clients(v)
		if !g.Paused && !g.Quota && s.Session == "idle" && j.job == nil && j.active(t) {
			j.start(t)
		}
	}
}
func (j *runner) seat(role string, n int) proc.Record {
	var r proc.Record
	p := hook.Path(role, n)
	if !task.Read(p, &r) || r.Born == 0 || r.PID <= 0 {
		if _, e := os.Stat(p); !os.IsNotExist(e) {
			j.record("hold", facts{ID: "seat"})
		}
		return proc.Record{}
	}
	return r
}
func (j *runner) sweep(all bool) {
	task.Mk(task.Config.Tree + "/.fw")
	for _, role := range []string{"dev", "plan"} {
		if !all && role != j.Reopen && role == "plan" {
			continue
		}
		lock := proc.Lock(task.Config.Tree+"/.fw/"+role+".lock", true)
		for _, p := range task.Files("seats") {
			if !strings.HasPrefix(filepath.Base(p), role+"-") {
				continue
			}
			if !all && role != j.Reopen && p == hook.Path(role, j.Gate.Launch) {
				continue
			}
			var r proc.Record
			if task.Read(p, &r) && r.Alive() {
				r.Terminate()
			}
		}
		if !all {
			var owner proc.Record
			ownerFile := task.Config.Tree + "/.fw/" + role + ".json"
			if task.Read(ownerFile, &owner) && owner.Alive() && owner != j.seat(role, j.Gate.Launch) {
				j.record("hold", facts{ID: "seat"})
			}
		}
		if all || role == j.Reopen {
			proc.GroupLock(role, true).Close()
		}
		lock.Close()
	}
	if all {
		mailbox(true)
	}
	if j.Reopen == "dev" && j.Turn != "" {
		j.record("timeout", j.observe(j.view))
	}
	if j.Reopen != "" {
		j.h.Close(j.Reopen)
		j.record("reopened", facts{})
	}
}
func (j *runner) clients(visible map[string]bool) {
	s, g := j.State, j.Gate
	j.sweep(false)
	for _, role := range []string{"dev", "plan"} {
		if role == "plan" && len(task.Config.Plan.Command) == 0 {
			continue
		}
		n := map[string]int{"dev": g.Launch, "plan": 1}[role]
		r := j.seat(role, n)
		alive := r.Alive()
		if !alive {
			lock := proc.GroupLock(role, false)
			if lock == nil {
				continue
			}
			lock.Close()
		}
		if r.Born != 0 && s.Attempts[role] != 0 && s.ObservedBorn[role] != r.Born && r.Healthy(role, alive) {
			j.record("healthy", facts{ID: role, Born: r.Born})
		}
		if !alive {
			opened := s.AwaitingSeat[role]
			if g.Paused || task.Now()-max(j.lastOpen[role], opened) < 1000 {
				continue
			}
			// 到重开时仍没有活客户端，哪怕登记没变，这次启动也只记一次。
			if opened != 0 {
				j.record("early.exit", facts{ID: role, Born: r.Born})
			}
			if s.Starts[role] >= 3 {
				j.record("hold", facts{ID: "startup"})
				return
			}
			j.h.Close(role)
			if role == "dev" && hook.Pending(s) {
				j.record("opening", facts{})
				task.Point("knock-open")
			}
			j.h.Open(role, n)
			j.record("launch", facts{ID: role, Born: r.Born})
			j.lastOpen[role] = task.Now()
		} else if visible[r.Block] && j.h.Blocks[role] != r.Block {
			// 开格时可能没存下返回值，只认本会话内的格号。
			delete(j.h.Pending, role)
			j.h.Blocks[role] = r.Block
			j.h.Save()
		} else if j.job == nil && !g.Paused && role == "dev" && hook.Pending(s) && s.Session == "idle" && s.Knock != g.Letter.Knock {
			if hook.Knock(s, r) {
				j.record("sent", facts{})
			} else {
				j.record("missing", facts{})
			}
		}
	}
}
