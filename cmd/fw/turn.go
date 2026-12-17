package main

import (
	"bytes"
	"encoding/json"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"os"
)

func request(name string) task.Request {
	var q task.Request
	if !task.Read(task.Config.Tree+"/.fw/"+name+".json", &q) {
		return task.Request{}
	}
	return q
}
func (j *runner) stopped(quota bool) {
	s := j.State
	if s.Turn == "" {
		return
	}
	q, d := request("question"), request("dispute")
	excused := quota || q.ID != "" && !s.Used[q.ID] || d.ID != "" && !s.Used[d.ID]
	s.Gate.TurnStopped(s.Turn, excused, gate.Seen{Receipt: task.Receipt})
	if quota {
		s.Gate.QuotaOut()
	}
	if hook.Pending(s) {
		s.Sent = task.Now()
	}
	s.Turn, s.End, s.Session = "", 0, "idle"
}

func (j *runner) begin(id, prompt string, w gate.Seen, live bool) {
	s := j.State
	if id == "" || s.Turns[id] {
		return
	}
	j.stopped(false)
	s.Turns[id], s.Turn, s.Session = true, id, "busy"
	l := s.Gate.Letter
	if l != nil && prompt == hook.Note(l) && l.Launch == s.Gate.Launch {
		// 同步开始钩子还挡着客户端，此时能在读信之前撤掉过期的信。
		if live {
			w.Session = "grace"
			s.Gate.Step(w)
		}
		s.Gate.TurnStarted(id, l.ID, l.Knock)
	}
}
func (j *runner) transcript(w gate.Seen) {
	s := j.State
	b, _ := os.ReadFile(s.Transcript)
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		var e struct{ Type, Turn, Prompt string }
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		if e.Type == "start" {
			j.begin(e.Turn, e.Prompt, w, false)
		}
		if e.Type == "end" && s.Turn == e.Turn && s.End == 0 {
			s.End = task.Now()
			s.Session = "grace"
		}
	}
	if s.End != 0 && task.Now()-s.End >= int64(task.Config.MS.Grace) {
		j.stopped(false)
	}
}
func (j *runner) accept(m task.Message, w gate.Seen) bool {
	s := j.State
	if m.Launch == 0 {
		return j.control(m, w)
	}
	if m.Op == "plan" {
		if j.seat("plan", 1).PID == m.PID {
			s.PlanThread = m.Session
		}
		return true
	}
	if m.Launch != s.Gate.Launch || m.PID != j.seat("dev", m.Launch).PID {
		return false
	}
	s.Transcript, s.Thread = m.Path, m.Session
	if s.Opening {
		j.blocking = proc.Record{PID: m.HookPID, Born: m.HookBorn}
		s.Opening = false
		s.Sent = task.Now()
	}
	if m.Op == "start" {
		j.begin(m.Turn, m.Prompt, w, true)
	}
	j.transcript(w)
	if m.Op == "stop" && s.Turn == m.Turn {
		j.blocking = proc.Record{PID: m.HookPID, Born: m.HookBorn}
		j.stopped(m.Error == "quota")
	}
	return true
}
