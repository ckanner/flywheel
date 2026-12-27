package main

import (
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

func noArgs(op string) bool {
	return slices.Contains([]string{"find", "release", "state", "pause", "stop", "retire"}, op)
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
	ok := d.Refusal == "" && j.control(d, *d.Message, w)
	if !ok && d.Refusal == "" {
		d.Refusal = "未收下，当前状态、编号或版本不符"
	}
	if ok && slices.Contains([]string{"answer", "decide", "ack", "rework", "merge", "contract"}, d.Message.Op) {
		j.MarkProgress("decision:" + d.ID)
	}
	j.Decisions[d.ID] = d.Refusal
	if d.Message.Op == "resume" && j.Gate.Done && len(d.Message.Args) == 0 {
		j.Decisions[d.ID] = "任务已合并"
	}
	return d.Refusal == ""
}

func keyMoment(m task.Message) task.Moment {
	return task.Moment{Boot: m.Boot, Born: m.Born}
}

func (j *runner) control(d *facts, m task.Message, w gate.Seen) bool {
	s, g, a := j.State, j.Gate, m.Args
	if s.Stopped {
		return m.Op == "stop"
	}
	if s.Parked != nil && m.Op != "stop" && m.Op != "retire" {
		d.Refusal = "这一块已移交，请查看总图"
		return false
	}
	if m.Op == "map-park" {
		if d.Carry == nil || !g.Paused || s.MapHold == "" || len(a) != 1 || a[0] != s.MapHold || m.View == "" {
			return false
		}
		s.Parked = d.Carry
		return true
	}
	if studyOp(m.Op) {
		if d.Study == nil || s.Study == nil || s.Stopped || task.Config.Inquiry == nil || task.Config.Inquiry.Study == nil {
			return false
		}
		s.Study = d.Study
		j.MarkProgress("study:" + d.ID)
		return true
	}
	if task.Config.Inquiry != nil && !slices.Contains([]string{"stop", "pause", "resume", "quota"}, m.Op) {
		return false
	}
	if s.Finished() && m.Op != "stop" && m.Op != "retire" {
		return false
	}
	if m.Op == "switch" {
		return j.switchProvider(*d)
	}
	if m.Op == "amend" {
		return j.enterAmend(d, w)
	}
	if planningOp(m.Op) {
		if d.Plan == nil || !j.Planning() || g.Paused || g.Quota {
			return false
		}
		j.planEvent(*d)
		return true
	}
	if j.Planning() && !slices.Contains([]string{"stop", "pause", "map-pause", "resume", "quota", "reopen", "retire"}, m.Op) {
		return false
	}
	var id int
	if len(a) > 0 {
		id = number(a[0])
	}
	at := keyMoment(m)
	obs := sessionObs{
		Gen: s.Seats["dev"].Gen, Launch: g.Launch,
		Awake: j.liveAwake, QuietMS: task.QuietWait().Milliseconds(), GraceMS: task.GraceWait().Milliseconds(),
		Now: at, HasDisk: d.Code != "", Disk: task.Snapshot{Code: d.Code, Table: d.Table},
	}
	if d.Session != nil {
		obs = d.Session.Obs
		obs.Awake = j.liveAwake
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
	case "pause", "map-pause":
		if m.Op == "map-pause" && (len(a) != 1 || m.View == "" || g.Paused || !strings.HasPrefix(a[0], "map:") || len(a[0]) != 68) {
			return false
		}
		out := j.runSessionStep(&sessionStepData{
			Event: sessionEvent{Kind: "pause", Born: at},
			Obs:   obs,
		}, *d, w)
		if slices.Contains(out.Notes, "older") {
			d.Refusal = "早就按过继续了"
			return false
		}
		s.MapHold = ""
		if m.Op == "map-pause" {
			s.MapHold = a[0]
		}
	case "resume":
		if d.MapPause != "" {
			if !g.Paused || s.MapHold != "" {
				return false
			}
			s.MapHold = d.MapPause
			return true
		}
		s.MapHold = ""
		if d.OriginChecked && canLiftHold(s, "origin", at) {
			holdAt(s, "origin", false, at)
		}
		if s.Service != nil && canLiftHold(s, "provider", at) {
			if s.Service.Kind == task.Quota || s.Service.Kind == task.Auth {
				b := *s.Service
				b.Start = task.Runtime{}
				b.Checked = false
				s.Service = &b
			} else {
				j.recoverService(true)
			}
		}
		if j.broken != nil && j.broken.ResetGen != "" && !obs.ChatChanged && canLiftHold(s, "read", at) {
			s.Stuck = false
			delete(s.Odd, j.broken.Path)
		}
		j.runSessionStep(&sessionStepData{
			Event: sessionEvent{Kind: "resume", Born: at, Seen: a},
			Obs:   obs,
		}, *d, w)
		if !slices.Contains(s.Held, "startup") {
			for _, seat := range s.Seats {
				seat.Early = 0
				seat.Since = time.Time{}
				seat.Reopens = 0
			}
			for _, role := range d.Dead {
				if seat := s.Seats[role]; seat != nil {
					seat.UserOpen = true
				}
			}
			s.StartupLine = ""
			s.Redelivery = false
			s.WriteHeld = slices.DeleteFunc(s.WriteHeld, func(x string) bool { return x == "startup" })
		}
		j.MarkRetry(d.ID)
		if !slices.Contains(s.Held, "jobs") {
			s.Failures = 0
			s.JobWarning = ""
			s.WriteHeld = slices.DeleteFunc(s.WriteHeld, func(x string) bool { return x == "jobs" })
		}
		if !slices.Contains(s.Held, "jobs") && !slices.Contains(s.Held, "seat") {
			s.Cleanup = false
		}
		if !s.Stuck && !slices.Contains(s.Held, "read") {
			if !s.Cleanup {
				s.Problem = ""
			}
			j.badReceipt = ""
			for source, r := range j.issues {
				if source == mailSource || (slices.Contains(s.Held, "seat") && strings.HasPrefix(source, "清理座位 ")) ||
					(slices.Contains(s.Held, "jobs") && r.receipt == "") {
					continue
				}
				delete(j.issues, source)
			}
			j.failed = len(j.issues)
			if j.failed == 0 {
				j.nextRetry = 0
			}
			if b := j.broken; b != nil && b.ResetGen != "" {
				if obs.ChatChanged {
					s.Chats[b.Path] = task.Cursor{Path: b.Path, Gen: b.ResetGen, Offset: obs.ChatSize, Digest: obs.ChatDigest}
					s.TurnAt = nil
					delete(j.scan.skip, b.Path)
					for line := range j.skipped {
						if line.Path == b.Path {
							delete(j.skipped, line)
						}
					}
				}
			} else if b != nil {
				if j.skipped == nil {
					j.skipped = make(map[badLine]bool)
				}
				j.skipped[*b] = true
			}
			j.broken = nil
		}
	case "quota":
		if len(a) != 1 || (a[0] != "out" && a[0] != "back") {
			return false
		}
		out := j.runSessionStep(&sessionStepData{
			Event: sessionEvent{Kind: "quota", QuotaOn: a[0] == "out", Born: at},
			Obs:   obs,
		}, *d, w)
		if slices.Contains(out.Notes, "older") {
			d.Refusal = "已经记过更新的额度状态"
			return false
		}
	case "reopen":
		if len(a) != 1 || !slices.Contains([]string{"dev", "plan"}, a[0]) {
			return false
		}
		if !canLiftHold(s, a[0], at) {
			return false
		}
		j.retryReceipt(a[0])
		j.runSessionStep(&sessionStepData{
			Event: sessionEvent{Kind: "reopen", ID: a[0], Born: at},
			Obs:   obs,
		}, *d, w)
		s.Reopen = a[0]
	case "shelve", "unshelve":
		if len(a) != 1 || id <= 0 || g.Wait == nil || g.Wait.Kind != "deliver" || g.Wait.ID != id || g.Paused || s.Session != "idle" || g.Wait.Key == nil || *g.Wait.Key != j.version(task.Snapshot{Code: w.Code, Table: w.Table}) {
			return false
		}
		if m.Op == "shelve" {
			s.Shelved = id
		} else {
			s.Shelved = 0
		}
	case "push", "pr":
		p := d.Public
		preview := *g
		if p == nil || p.Request != d.ID || !p.Pending || p.Op != m.Op || p.Code != w.Code || p.Page != id || len(a) != 1 || sessionProjection(s) != "idle" || !preview.Merge(id, w) {
			return false
		}
		s.Public = p
	case "merge":
		if task.Config.Order != "" {
			p := d.Delivery
			if p == nil || p.Status != task.Applied || s.Delivery == nil || s.Delivery.Status != task.Applying ||
				p.Request != d.ID || s.Delivery.Request != d.ID || s.Delivery.Transfer != p.Transfer || p.Code != w.Code || p.Page != id {
				d.Refusal = "没有这一页的 Git 交付回执"
				return false
			}
		}
		if len(a) != 1 || sessionProjection(s) != "idle" || !g.Merge(id, w) {
			return false
		}
		s.Delivered = w.Code
		if d.Delivery != nil {
			s.Delivery = d.Delivery
			s.Delivered = d.Delivery.Tree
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
		how, text := selectedAnswer(s.Question, a[1])
		if task.Config.Order != "" && how != "hold" && (d.Build == nil || d.Build.Order == "") {
			return false
		}
		if task.Config.Order != "" && how == "contract" {
			return g.Wait != nil && g.Wait.Kind == "question" && g.Wait.ID == id && j.enterAmend(d, w)
		}
		if !g.Answer(id, how, w) {
			return false
		}
		if how == "hold" {
			j.runSessionStep(&sessionStepData{
				Event: sessionEvent{Kind: "hold", Accepted: true, Born: at},
				Obs:   obs,
			}, *d, w)
		} else {
			s.Texts["answer "+task.Num(id)] = text
			if d.Build != nil {
				build := *d.Build
				s.CurrentBuild = &build
				task.Config.Activate(s.CurrentBuild)
			}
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
		if task.Config.Order != "" {
			d.Refusal = "请先重新批准约定"
			return false
		}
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
		holdAt(j.State, "read", false, task.Moment{})
	}
}
