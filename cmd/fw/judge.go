package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

type runner struct {
	*task.State
	h           *host.Host
	job         *proc.JobRun
	blocking    proc.Record
	prev, shown string
	retire      bool
	opening     map[string]int64
}

func judge(parent int) {
	j := &runner{State: task.Replay(true), h: host.Load(false), opening: map[string]int64{}}
	defer j.cancel()
	task.Save(task.Dir+"judge.json", proc.Self())
	j.prev = string(task.JSON(j.State))
	j.adopt()
	hook.Flush(j.State)
	task.Save(task.Dir+"state.json", j.State)
	j.Gate.Restart()
	j.LaunchOpen = !j.Stopped && !j.Gate.Done
	if j.Gate.Wait != nil && j.Gate.Wait.Kind == "appeal" {
		j.Stage = "appeal"
	} else {
		j.Stage = ""
	}
	j.save()
	for os.Getppid() == parent {
		if _, e := os.Stat(task.Dir); os.IsNotExist(e) {
			return
		}
		if j.tick() {
			return
		}
		j.wait(parent)
	}
}

// 等待命令或钩子时只轮询收件夹和进程。即使没有通知，也定期重看工作树和对话。
func (j *runner) wait(parent int) {
	ms := task.Config.MS
	deadline := task.Now() + int64(min(500, ms.Grace, ms.Lost))
	for {
		time.Sleep(time.Duration(ms.Poll) * time.Millisecond)
		if os.Getppid() != parent || len(task.Files("in")) > 0 {
			return
		}
		if j.blocking.Alive() && task.Now() < deadline+int64(ms.Hook) {
			continue
		}
		if task.Now() >= deadline {
			return
		}
		if j.job != nil {
			if j.job.Done() {
				return
			}
		} else if !j.Opening && j.Session != "busy" && !(hook.Pending(j.State) && j.Sent > 0) {
			return
		}
	}
}

// 上次开格后还没拿到返回值就崩了，也可以从客户端登记找回格号。
func (j *runner) adopt() {
	if j.h.Mode == "none" {
		return
	}
	for role, n := range map[string]int{"dev": j.Gate.Launch, "plan": 1} {
		r := j.seat(role, n)
		if r.Block != "" && r.Alive() && j.h.Blocks[role] != r.Block {
			j.h.Blocks[role] = r.Block
			j.h.Save()
		}
	}
}
func (j *runner) save() {
	hook.Mail(j.State, j.Gate.Letter)
	j.panel()
	if data := string(task.JSON(j.State)); data != j.prev {
		j.Commit()
		j.prev = string(task.JSON(j.State))
		hook.Flush(j.State)
		task.Save(task.Dir+"state.json", j.State)
	}
}
func (j *runner) input(w gate.Seen) {
	for _, p := range task.Files("in") {
		var m task.Message
		if !task.Read(p, &m) {
			continue
		}
		name := filepath.Base(p)
		why := ""
		if j.Used["ctl/"+name] {
			j.retire = m.Op == "retire"
		} else {
			if m.Launch == 0 && slices.Contains([]string{"merge", "ack", "rework"}, m.Op) {
				w = j.snapshot().Seen(j.Session)
			}
			if !j.accept(m, w) {
				why = "未收下，请核对当前状态、编号和版本"
			}
			if m.Launch == 0 && why == "" {
				j.Used["ctl/"+name] = true
			}
			// 一次只确认一条，重启后按最后一条输入的编号补回话。
			j.save()
		}
		if j.Stopped {
			j.cancel()
			j.sweep(true)
		}
		task.Save(task.Dir+"out/"+name, why)
		task.Remove(p)
		if j.Stopped || j.retire {
			break
		}
	}
}

// 工作树暂时读不全时不能接受旧结论。仍要能处理停止和继续。
func (j *runner) snapshot() (t task.Snapshot) {
	defer func() {
		if e := recover(); e != nil {
			j.Hold("jobs", true)
			j.Problem = fmt.Sprint(e)
		}
	}()
	t = task.Tree()
	j.Problem = ""
	return
}
func (j *runner) tick() bool {
	s, g := j.State, j.Gate
	v := j.h.Visible()
	for role, id := range j.h.Blocks {
		if v != nil && role != s.Reopen {
			s.Hold(role, !v[id])
		}
	}
	var t task.Snapshot
	if !s.Stopped && !g.Done {
		t = j.snapshot()
	}
	w := t.Seen(s.Session)
	j.input(w)
	if j.retire || s.Stopped {
		j.cancel()
		if s.Stopped {
			j.sweep(true)
		}
		return true
	}
	if g.Done {
		return false
	}
	if t.Code == "" {
		j.cancel()
		s.Hold("jobs", true)
		j.save()
		return false
	}
	j.transcript(w)
	if s.Turn != "" && !j.seat("dev", g.Launch).Alive() {
		j.stopped(false)
	}
	w.Session = s.Session
	// 过期的敲门可能紧跟着本轮开始，先认上一轮交的回执。
	if s.Session == "busy" && hook.Pending(s) && task.Receipt(g.Letter.ID) {
		paused := w
		paused.Session = "grace"
		g.Step(paused)
	}
	if !j.active(w) {
		// 忙着时 Step 尚未走到第 7 条。被取消的检查不能在代码退回原版后继续占位。
		if s.Stage == "check" || s.Stage == "review" {
			g.Check = nil
		}
		j.cancel()
		s.Stage = ""
	} else if g.Paused || g.Quota {
		j.cancel()
	} else if j.job != nil && j.job.Done() {
		j.finish(w)
	}
	j.step(w)
	if !j.active(w) {
		j.cancel()
		s.Stage = ""
	}
	j.save()
	if v == nil {
		return false
	}
	j.clients()
	if !g.Paused && !g.Quota && s.Session == "idle" && j.job == nil && s.Stage != "" {
		j.start(t)
	}
	return false
}
func (j *runner) step(w gate.Seen) {
	s, g := j.State, j.Gate
	for {
		if g.Wait == nil && !g.Paused && !g.Quota && w.Session == "idle" {
			q, d := request("question"), request("dispute")
			if q.ID != "" && !s.Used[q.ID] {
				s.Question = q
				w.Question = &gate.Question{Contract: q.Contract}
			} else if d.ID != "" && !s.Used[d.ID] {
				if d.ID != s.Dispute.ID {
					s.Dispute, s.Proof = d, ""
				}
				if d.Contract != g.Contract || !slices.Contains(g.Open, d.Issue) || slices.Contains(g.Ruled, d.Issue) {
					s.Proof = "不成立"
				}
				if s.Proof == "" {
					if s.Stage != "verify" {
						j.cancel()
						g.Check = nil
						s.Stage = "verify"
					}
					return
				}
				w.Dispute = &gate.Dispute{Issue: d.Issue, Proof: s.Proof, Contract: d.Contract}
			}
		}
		old := g.Letter
		// 停钩子尚未退出时，排队的话还轮不到客户端处理。
		blocked := j.blocking.Alive()
		if j.blocking.PID != 0 && !blocked {
			if hook.Pending(s) && s.Knock == old.Knock {
				s.Sent = task.Now()
			}
			j.blocking = proc.Record{}
		}
		if s.Opening && task.Now()-s.Sent >= int64(task.Config.MS.Hook) {
			s.Opening = false
		}
		w.Lost = !blocked && !s.Opening && hook.Pending(s) && old.Knock == s.Knock && task.Now()-s.Sent >= int64(task.Config.MS.Lost)
		action := g.Step(w)
		hook.Mail(s, old)
		if w.Question != nil {
			s.Used[s.Question.ID] = true
			w.Question = nil
		}
		if w.Dispute != nil {
			s.Used[s.Dispute.ID] = true
			w.Dispute = nil
		}
		if s.Launch != g.Launch {
			s.Launch, s.Thread, s.Transcript, s.Turn, s.Session = g.Launch, "", "", "", "idle"
		}
		switch action {
		case "check":
			s.Stage, s.Failures = "check", 0
			s.Rounds++
		case "appeal":
			s.Stage, s.Failures = "appeal", 0
		case "knock":
			s.Sent, s.Opening = 0, false
		case "return", "upgrade", "segment", "unpage", "drop", "reject":
			continue
		}
		return
	}
}

func (j *runner) seat(role string, n int) proc.Record {
	var r proc.Record
	p := hook.Path(role, n)
	if !task.Read(p, &r) || r.Born == 0 || r.PID <= 0 {
		if _, e := os.Stat(p); !os.IsNotExist(e) {
			j.Hold("seat", true)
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
				r.Kill(false)
			}
		}
		if !all {
			var owner proc.Record
			ownerFile := task.Config.Tree + "/.fw/" + role + ".json"
			if task.Read(ownerFile, &owner) && owner.Alive() && owner != j.seat(role, j.Gate.Launch) {
				j.Hold("seat", true)
			}
		}
		lock.Close()
	}
	if j.Reopen != "" {
		j.h.Close(j.Reopen)
		j.Reopen = ""
		j.save()
	}
}
func (j *runner) clients() {
	s, g := j.State, j.Gate
	j.sweep(false)
	j.save()
	for _, role := range []string{"dev", "plan"} {
		n := g.Launch
		if role == "plan" {
			if len(task.Config.Plan.Command) == 0 {
				continue
			}
			n = 1
		}
		r := j.seat(role, n)
		if !r.Alive() {
			if g.Paused || task.Now()-j.opening[role] < 1000 {
				continue
			}
			j.h.Close(role)
			if role == "dev" && hook.Pending(s) {
				task.Point("knock-open")
				s.Opening, s.Sent, s.Knock = true, task.Now(), g.Letter.Knock
				j.save()
			}
			j.h.Open(role, n)
			j.opening[role] = task.Now()
		} else if j.job == nil && !g.Paused && role == "dev" && hook.Pending(s) && s.Session == "idle" && s.Knock != g.Letter.Knock {
			task.Point("knock")
			sent := hook.Knock(s, r)
			if s.Sent == 0 {
				s.Sent = task.Now()
			}
			if sent || task.Now()-s.Sent >= int64(task.Config.MS.Lost) {
				s.Knock = g.Letter.Knock
			}
			j.save()
		}
	}
}
