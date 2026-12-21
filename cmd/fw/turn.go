package main

import (
	"bytes"
	"encoding/json"
	"os"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/task"
)

func readRequest(name string, used map[string]bool) *task.Request {
	var q task.Request
	if !task.Read(task.Config.Tree+"/.fw/"+name+".json", &q) || q.ID == "" || used[q.ID] {
		return nil
	}
	return &q
}

func (j *runner) pendingDispute() bool {
	return j.Dispute.ID != "" && !j.UsedDisputes[j.Dispute.ID]
}

func (j *runner) observe(t task.Snapshot) facts {
	d := facts{Code: t.Code, Table: t.Table}
	if l := j.Gate.Letter; l != nil && l.State != "done" && l.State != "void" && task.Receipt(l.ID) {
		d.Receipt = l.ID
	}
	// 文件可能已被下一条申诉替换，先把核对中的这一条办完。
	if j.pendingDispute() {
		current := j.Dispute
		d.Dispute = &current
	} else {
		d.Question = readRequest("question", j.UsedQuestions)
		d.Dispute = readRequest("dispute", j.UsedDisputes)
	}
	return d
}
func (j *runner) stopped(quota bool, at int64, d facts, w gate.Seen) {
	if j.Turn == "" {
		return
	}
	j.confirmStart()
	j.Gate.TurnStopped(j.Turn, quota || d.Question != nil || d.Dispute != nil, w)
	if quota {
		j.Gate.QuotaOut()
	}
	if hook.Pending(j.State) {
		j.Sent = at
	}
	j.Turn, j.End, j.Session = "", 0, "idle"
	// 打断后可以继续聊天，后来的对话不能缩短留给用户的时间。
	if at < j.GraceUntil {
		j.Session = "grace"
	} else {
		j.GraceUntil = 0
	}
}

func (j *runner) accept(m task.Message, at int64, d facts, w gate.Seen) {
	if m.Op == "plan" {
		j.PlanThread = m.Session
		if m.Turn != "" {
			j.Attempts["plan"] = 0
		}
		return
	}
	if m.Session != "" {
		j.Transcript, j.Thread = m.Path, m.Session
	}
	if j.Opening {
		j.Opening = false
		if j.Attempts["dev"] <= 1 {
			j.Sent = at
		}
	}
	if m.Op == "stop" && j.Turn == m.Turn {
		j.stopped(m.Error == "quota", at, d, w)
	}
	if m.Op != "start" || m.Turn == "" || j.Turns[m.Turn] {
		return
	}
	if j.Turn != m.Turn {
		j.stopped(false, at, d, w)
	}
	j.view = task.Snapshot{Code: d.Code, Table: d.Table}
	j.Attempts["dev"] = 0
	j.prompt, j.Turn, j.Session = m.Prompt, m.Turn, "busy"
	if m.PID != 0 {
		w.Session = "grace"
		j.Gate.Step(w)
		j.confirmStart()
	}
}

func (j *runner) confirmStart() {
	if j.Turns[j.Turn] {
		return
	}
	j.Turns[j.Turn] = true
	if l := j.Gate.Letter; l != nil && l.Launch == j.Gate.Launch {
		for _, knock := range l.Knocks {
			if j.prompt == hook.Note(&gate.Letter{ID: l.ID, Knock: knock}) {
				j.Gate.TurnStarted(j.Turn, l.ID, knock)
				break
			}
		}
	}
}

func (j *runner) transcript(t task.Snapshot) {
	b, _ := os.ReadFile(j.Transcript)
	for line := range bytes.Lines(b) {
		var e struct{ Type, Turn, Prompt, How string }
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		if e.Type == "start" && e.Turn != j.Turn && !j.Turns[e.Turn] {
			d := j.observe(t)
			d.Message = &task.Message{Op: "start", Launch: j.Gate.Launch, Turn: e.Turn, Prompt: e.Prompt}
			j.record("transcript.start", d)
		}
		if e.Type == "end" && j.Turn == e.Turn && j.End == 0 {
			kind := "end"
			if e.How == "interrupted" {
				kind = "interrupted"
			}
			j.record(kind, facts{ID: e.Turn})
		}
	}
}
