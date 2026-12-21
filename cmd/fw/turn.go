package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/task"
)

func readRequest(name string, used map[string]bool) *task.Request {
	var q task.Request
	path := task.Config.Tree + "/.fw/" + name + ".json"
	if !task.Read(path, &q) || used[q.ID] {
		return nil
	}
	if q.ID == "" {
		task.Check(&os.PathError{Op: "读取", Path: path, Err: fmt.Errorf("缺少编号")})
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

type badLine struct {
	Path   string
	Number int
	Text   string
}

func (b *badLine) Error() string {
	return fmt.Sprintf("%s 第 %d 行损坏，继续将跳过该行", b.Path, b.Number)
}

func (j *runner) transcript(t task.Snapshot) {
	if j.Transcript == "" {
		return
	}
	b, err := task.ReadFile(j.Transcript, 64<<20)
	if os.IsNotExist(err) {
		return
	}
	task.Check(err)
	number := 0
	for line := range bytes.Lines(b) {
		number++
		var e struct{ Type, Turn, Prompt, How string }
		err := json.Unmarshal(line, &e)
		missingTurn := (e.Type == "start" || e.Type == "end") && e.Turn == ""
		if err == nil && (e.Type == "" || missingTurn) {
			err = fmt.Errorf("对话记录缺少类型或轮次")
		}
		if err != nil {
			// 客户端可能还在追加这一行，下次从头读时再认。
			if line[len(line)-1] != '\n' {
				return
			}
			bad := badLine{j.Transcript, number, string(line)}
			if j.skipped[bad] {
				continue
			}
			task.Check(fmt.Errorf("%w：%v", &bad, err))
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
