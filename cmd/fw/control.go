package main

import (
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

func noArgs(op string) bool {
	return slices.Contains([]string{"find", "release", "state", "pause", "resume", "stop", "retire"}, op)
}

const noMailbox = "继续未能领到信箱"

func (j *runner) applyControl(d *facts, w gate.Seen) bool {
	if why, decided := j.Decisions[d.ID]; decided {
		return why == ""
	}
	if m := d.Message; d.Refusal == "" && noArgs(m.Op) && len(m.Args) != 0 {
		d.Refusal = "未收下，" + m.Op + " 不接受额外参数"
	}
	// 交付页当时可能不可用。重放时若再验一次，本来拒绝的命令就可能生效。
	if d.Refusal == "" && !j.control(*d.Message, w) {
		d.Refusal = "未收下，当前状态、编号或版本不符"
	}
	j.Decisions[d.ID] = d.Refusal
	if d.Message.Op == "resume" && j.Gate.Done && len(d.Message.Args) == 0 {
		j.Decisions[d.ID] = "任务已合并"
	} else if d.Message.Op == "resume" && j.Mailbox != "" && len(j.MailProof) == 0 {
		j.Decisions[d.ID] = strings.Replace(d.Refusal, noMailbox, noMailbox+"："+j.Mailbox, 1)
	}
	return d.Refusal == ""
}

func (j *runner) control(m task.Message, w gate.Seen) bool {
	s, g, a := j.State, j.Gate, m.Args
	if s.Stopped {
		return m.Op == "stop"
	}
	if g.Done && m.Op != "stop" && m.Op != "retire" {
		return false
	}
	var id int
	if len(a) > 0 {
		id = number(a[0])
	}
	switch m.Op {
	case "stop":
		s.Stopped = true
		delete(j.issues, mailSource)
		s.RetryCleanup()
		g.Pause()
		s.LaunchOpen = false
	case "retire":
		j.retire = true
	case "pause":
		s.Hold("user", true)
	case "resume":
		for _, seat := range s.Seats {
			seat.Early = 0
			seat.Since = time.Time{}
		}
		s.Redelivery = false
		for _, why := range []string{"user", "read", "jobs", "seat", "startup"} {
			s.Hold(why, false)
		}
		s.Failures = 0
		s.Problem, s.JobWarning, s.Cleanup = "", "", false
		j.badReceipt = ""
		j.hookHold = false
		clear(j.issues)
		j.failed, j.nextRetry = 0, 0
		if b := j.broken; b != nil && b.ResetGen != "" {
			s.Chats[b.Path] = task.Cursor{Path: b.Path, ResetGen: b.ResetGen}
			for line := range j.skipped {
				if line.Path == b.Path {
					delete(j.skipped, line)
				}
			}
		} else if b != nil {
			if j.skipped == nil {
				j.skipped = make(map[badLine]bool)
			}
			j.skipped[*b] = true
		}
		j.broken = nil
	case "quota":
		switch {
		case len(a) == 1 && a[0] == "out":
			g.QuotaOut()
		case len(a) == 1 && a[0] == "back":
			g.QuotaBack()
		default:
			return false
		}
	case "reopen":
		if len(a) != 1 || !slices.Contains([]string{"dev", "plan"}, a[0]) {
			return false
		}
		j.retryReceipt(a[0])
		s.Hold(a[0], false)
		s.Reopen = a[0]
	case "merge":
		if len(a) != 1 || s.Session != "idle" || !g.Merge(id, w) {
			return false
		}
		s.LaunchOpen = false
	case "ack":
		if len(a) != 2 {
			return false
		}
		_, known := g.Rework[a[1]]
		return known && g.Ack(id, a[1], w)
	case "rework":
		rid := task.Num(s.Seq + 1)
		if len(a) != 2 || strings.TrimSpace(a[1]) == "" || !g.AskRework(id, rid, w) {
			return false
		}
		s.Texts["rework "+rid] = a[1]
	case "answer":
		if len(a) != 2 || strings.TrimSpace(a[1]) == "" {
			return false
		}
		how, text := "ok", a[1]
		for _, o := range s.Question.Options {
			if o.Key == a[1] {
				how, text = o.Kind, o.Text
			}
		}
		if !g.Answer(id, how, w) {
			return false
		}
		if how == "hold" {
			s.Hold("user", true)
		} else {
			s.Texts["answer "+task.Num(id)] = text
		}
	case "decide":
		if len(a) < 2 || len(a) > 3 || (len(a) == 3 && strings.TrimSpace(a[2]) == "") || g.Wait == nil {
			return false
		}
		kind := map[string]string{"dev": "dispute", "review": "dispute", "keep": "stuck", "fresh": "stuck"}[a[1]]
		if kind == "" || g.Wait.Kind != kind {
			return false
		}
		issue := g.Wait.Arg
		word := task.Num(s.Seq + 1)
		if !g.Unstick(id, a[1], word, w) {
			return false
		}
		if kind == "stuck" {
			s.Texts["word "+word] = strings.Join(a[2:], " ")
		} else if len(a) == 3 {
			s.Rulings = append(s.Rulings, task.Ruling{
				Decision: id, Issue: issue, Original: s.Texts["review "+issue], Side: a[1], Text: a[2],
			})
		}
	case "contract":
		if len(a) != 2 && (len(a) != 4 || a[2] != "--drop") {
			return false
		}
		if id != g.Contract+1 || strings.TrimSpace(a[1]) == "" {
			return false
		}
		var drop []string
		if len(a) == 4 {
			drop = strings.Split(a[3], ",")
			for i, p := range drop {
				if p == "" || slices.Contains(drop[:i], p) || !slices.Contains(g.Open, p) {
					return false
				}
			}
		}
		g.ContractChanged(drop, w)
		if s.Stage == "appeal" {
			s.Stage = ""
		}
		s.Texts["contract "+task.Num(id)] = a[1]
	default:
		return false
	}
	return true
}

func (j *runner) retryReceipt(role string) {
	for source, r := range j.issues {
		if r.receipt == role {
			delete(j.issues, source)
		}
	}
	if !j.Cleanup && j.badReceipt == role {
		j.badReceipt = ""
		j.Problem = ""
		j.Hold("read", false)
	}
}
