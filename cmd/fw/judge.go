package main

import (
	"errors"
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
	display  func(string)
	shown    string
	failed   int64
	retire   bool
	lastOpen map[string]int64
}

func judge(parent int, status *proc.Judge) {
	status.Phase = "重放 events.jsonl"
	j := replay(true)
	j.display = proc.Display(os.Stdout)
	defer j.cancel()
	status.Phase = "认领信箱"
	j.bindMailbox()
	status.Phase = "发布现状"
	j.publish()
	j.record("restart", facts{})
	status.Phase = "清理旧进程"
	j.recoverGroups()
	var next int64
	first := true
	for os.Getppid() == parent {
		if j.h == nil && !j.Cleanup && !j.Stopped {
			status.Phase = "认领窗格"
			h, err := host.Claim()
			if err != nil {
				j.lockResult("seat", err)
			} else {
				j.h, j.lastOpen = h, h.Opened
				j.lockResult("seat", nil)
			}
		}
		if first {
			lock := status.TakeInbox()
			if lock == nil {
				return
			}
			defer lock.Close()
		}
		status.Phase = "处理请求"
		j.input(task.Files("in"))
		if j.retire || j.Stopped {
			proc.Recovered()
			return
		}
		if j.h != nil && j.Mailbox == "" && task.Now() >= next {
			if _, e := os.Stat(task.Dir); os.IsNotExist(e) {
				return
			}
			status.Phase = "轮询"
			j.tick()
			next = task.Now() + int64(task.Config.MS.Poll)
		}
		if first {
			proc.Recovered()
			first = false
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
		if m.Launch != 0 {
			t := j.view
			role, launch := "dev", j.Gate.Launch
			if m.Op == "plan" {
				role, launch = "plan", 1
			}
			r := proc.Record{PID: m.HookPID, Born: m.HookBorn}
			// 开始钩子已退出时，客户端可能写到一半，交给对话记录补。
			if j.Mailbox == "" && m.Launch == launch && m.PID == j.seat(role, launch).PID &&
				(m.Op != "start" || r.Alive()) {
				// 排队的信可能紧跟着另一次改动，趁客户端还没读信先验版本。
				if l := j.Gate.Letter; m.Op == "start" && !j.Turns[m.Turn] &&
					l != nil && l.Launch == launch && (l.State == "new" || l.State == "knocked") {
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
			name := filepath.Base(p)
			out := task.Dir + "out/" + name
			var reply string
			if err := task.ReadJSON(out, &reply); os.IsNotExist(err) {
				if m.Op == "find" {
					// 首轮轮询也可能崩。等恢复记录落盘再答复，不把找回记成业务指令。
					var f proc.Failure
					task.Must(task.ReadJSON(task.Dir+"failure.json", &f))
					if f.Recovered == 0 {
						continue
					}
				} else {
					reply = j.decide(name, m)
				}
				task.Save(out, reply)
			} else {
				task.Must(err)
			}
		}
		task.Remove(p)
		if j.Stopped || j.retire {
			break
		}
	}
}

func (j *runner) decide(name string, m task.Message) string {
	// 决定落盘后，写答复和删原件之间也可能断线。重收时只补答复。
	if why, decided := j.Decisions[name]; decided {
		return why
	}
	if j.Mailbox != "" && m.Op == "resume" {
		j.bindMailbox()
	}
	d := facts{ID: name, Message: &m}
	if slices.Contains([]string{"merge", "ack", "rework"}, m.Op) && !j.page(&d) {
		d.Refusal = "交付页暂不可用，请等会话空闲并确认窗格已打开"
	}
	stopped := j.Stopped
	retry := j.Cleanup && m.Op == "resume"
	j.record("ctl."+m.Op, d)
	why := j.Decisions[name]
	if !stopped && why == "" && (j.Stopped || retry) {
		j.recoverGroups()
	} else if j.Gate.Paused || j.Gate.Quota {
		j.cancel()
	}
	return why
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
	if j.h == nil || j.WaitingLock != "" || j.Mailbox != "" || j.Stopped || j.Gate.Done || j.Reopen != "" {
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
			j.record(map[bool]string{true: "resume", false: "hold"}[v[id]], facts{ID: role})
		}
	}
	return v
}
func (j *runner) tick() {
	s, g := j.State, j.Gate
	v := j.panes()
	if g.Done || s.Cleanup {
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
		if s.Cleanup {
			return
		}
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
	if v != nil && !s.Cleanup {
		j.clients(v)
		if s.Cleanup {
			j.cancel()
		} else if s.WaitingLock == "" && !g.Paused && !g.Quota && s.Session == "idle" && j.job == nil && j.active(t) {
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

// 临时占锁只跳过这一眼。下一眼仍在等同一把锁才停下，期间照常收控制请求。
func (j *runner) lockResult(kind string, err error) {
	if err == nil {
		if j.WaitingLock != "" {
			j.record("waiting", facts{})
		}
		return
	}
	lock, ok := err.(*os.PathError)
	if ok && lock.Err == os.ErrDeadlineExceeded && !j.Stopped && !j.Cleanup && j.WaitingLock != lock.Path {
		j.record("waiting", facts{ID: lock.Path})
	} else {
		j.report(kind, err)
	}
}

func (j *runner) sweepRole(role string, all bool, end time.Time) error {
	clearRole := all || role == j.Reopen
	if !clearRole && role == "plan" {
		return nil
	}
	lockEnd := time.Now().Add(min(2*time.Second, time.Until(end)))
	lock, err := proc.Lock(task.Config.Tree+"/.fw/"+role+".lock", lockEnd)
	if err != nil {
		return err
	}
	defer lock.Close()

	var failed error
	for _, p := range task.Files("seats") {
		if !strings.HasPrefix(filepath.Base(p), role+"-") {
			continue
		}
		if !clearRole && p == hook.Path(role, j.Gate.Launch) {
			continue
		}
		var r proc.Record
		if task.Read(p, &r) && r.Alive() {
			if err := r.Terminate(end); err != nil {
				failed = errors.Join(failed, err)
			}
		}
	}
	var owner proc.Record
	if !all && task.Read(task.Config.Tree+"/.fw/"+role+".json", &owner) && owner.Alive() && owner != j.seat(role, j.Gate.Launch) {
		j.record("hold", facts{ID: "seat"})
	}
	if failed != nil || !clearRole {
		return failed
	}
	return proc.GroupFree(role, true, end)
}

func (j *runner) sweep(all bool, end time.Time) bool {
	task.Mk(task.Config.Tree + "/.fw")
	for _, role := range []string{"dev", "plan"} {
		if err := j.sweepRole(role, all, end); err != nil {
			j.lockResult("seat", err)
			if !all {
				return false
			}
		}
	}
	if all && !j.Cleanup {
		if why := mailbox(true, end); why != "" {
			j.record("cleanup", facts{ID: "seat", Problem: why})
		}
	} else if !j.Cleanup && j.Reopen != "" {
		if j.Reopen == "dev" && j.Turn != "" {
			j.record("timeout", j.observe(j.view))
		}
		j.h.Close(j.Reopen)
		j.record("reopened", facts{})
	}
	return !j.Cleanup
}
func (j *runner) clients(visible map[string]bool) {
	s, g := j.State, j.Gate
	turn := s.Turn
	end := time.Now().Add(2 * time.Second)
	if !j.sweep(false, end) || turn != s.Turn {
		return
	}
	for _, role := range []string{"dev", "plan"} {
		if role == "plan" && len(task.Config.Plan.Command) == 0 {
			continue
		}
		n := map[string]int{"dev": g.Launch, "plan": 1}[role]
		r := j.seat(role, n)
		alive := r.Alive()
		if !alive {
			// 等座位锁时客户端也可能退出。先结旧轮，下一次按新状态重算。
			if role == "dev" && s.Turn != "" {
				j.record("timeout", j.observe(j.view))
				return
			}
			if err := proc.GroupFree(role, true, end); err != nil {
				j.lockResult("seat", err)
				return
			}
		}
		if r.Born != 0 && s.ObservedBorn[role] != r.Born && r.Healthy(role, alive) {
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
			if err := j.h.Open(role, n); err != nil {
				j.lockResult("seat", err)
				return
			}
			j.record("launch", facts{ID: role, Born: r.Born})
			j.lastOpen[role] = task.Now()
		} else if visible[r.Block] && j.h.Blocks[role] != r.Block {
			// 开格时可能没存下返回值，只认本会话内的格号。
			delete(j.h.Pending, role)
			j.h.Blocks[role] = r.Block
			j.h.Save()
		} else if j.job == nil && !g.Paused && role == "dev" && hook.Pending(s) && s.Session == "idle" && s.Knock != g.Letter.Knock {
			if ok, err := hook.Send(s, r); err != nil {
				j.lockResult("jobs", err)
				return
			} else if ok {
				j.record("sent", facts{})
			} else {
				j.record("missing", facts{})
			}
		}
	}
	j.lockResult("seat", nil)
}
