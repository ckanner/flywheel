package main

import (
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/notice"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/task"
)

// Update strictly after recording an event, never during a tentative step.
// The same projection is rebuilt on replay from event timestamps.
func (j *runner) track(e event) {
	if task.Config.Version() == "" {
		return
	}
	s := j.State
	if m := e.Data.Message; m != nil && m.Session != "" && m.Session == s.Thread && m.ChatSize != nil && *m.ChatSize > 0 {
		s.ObservedChat = true
	}
	if c := e.Data.Cursor; c != nil && c.Offset > 0 {
		s.ObservedChat = true
	}
	if s.Usage == nil {
		s.Usage = &task.Usage{}
	}
	u := s.Usage
	rememberCorrection(u, e)
	if e.Data.Runtime != nil {
		*u = u.Measured(*e.Data.Runtime)
	}
	u.Calls += e.Data.Attempted
	mode := "work"
	switch {
	case s.StopComplete || s.Finished():
		mode = "done"
	case s.Service != nil && s.Service.Kind == task.Quota:
		mode = "quota"
	case s.Study != nil && !s.Study.Active():
		mode = "wait"
	case s.Planning() && s.Plan.Phase == task.Chatting && s.Plan.Version != "" && s.Plan.Turn == "" && !s.Plan.Response:
		mode = "wait"
	case s.Gate.Paused || len(s.Held) > 0 || s.Planning() && (s.Plan.Phase == task.PlanWaiting || s.Plan.Phase == task.PlanHeld || s.Plan.Phase == task.PlanManaging && s.Plan.Board != nil && s.Plan.Board.Operation == nil && s.Plan.Turn == ""):
		mode = "wait"
	case s.Gate.Quota:
		mode = "quota"
	case !s.Planning() && s.Gate.Wait != nil && s.Gate.Wait.Kind != "appeal":
		mode = "wait"
	}
	if mode != u.Mode {
		u.ModeStart = u.Elapsed
		u.Mode = mode
	}
	if ev := e.Data.Session; ev != nil {
		a := ev.Event
		if a.Turn != "" && (a.Kind == "line" && a.LineKind == "start" || a.Kind == "hook" && a.Op == "start" && a.Lack == "") {
			sid := a.SID
			if sid == "" {
				sid = s.Thread
			}
			key := task.SourceKey(ev.Obs.Gen, sid, a.Turn)
			if j.observedTurns == nil {
				j.observedTurns = map[string]bool{}
			}
			if !j.observedTurns[key] {
				u.Turns++
				j.observedTurns[key] = true
			}
		}
	}
	if p := e.Data.Plan; p != nil && p.Calls > u.PlanCalls {
		u.Calls += p.Calls - u.PlanCalls
		u.PlanCalls = p.Calls
	}
	if e.Kind == "hook.plan" && e.Data.Message != nil && e.Data.Message.PlanEvent == "start" {
		u.PlanTurns++
	}
	if c := e.Data.Certificate; c != nil {
		u.Calls += c.Calls
		if c.Stage == "review" && e.Data.Result != nil {
			u.Reviews++
			if u.Reviews == 1 {
				u.FirstReview = "通过"
				if len(e.Data.Result.Open) > 0 {
					u.FirstReview = "退回"
				}
			}
		}
	}
	if strings.HasPrefix(e.Kind, "ctl.") && e.Data.Refusal == "" && e.Data.Message != nil &&
		slices.Contains([]string{"answer", "ack", "decide", "rework", "merge", "approve", "revise", "amend", "baseline", "tier", "contract"}, e.Data.Message.Op) {
		u.Decisions++
	}
	if e.Kind == "gate.check" && s.OpenReview == 0 {
		if len(u.History) >= 64 {
			u.History = slices.Clone(u.History[len(u.History)-63:])
		}
		u.History = append(u.History, task.RoundTime{Number: s.Rounds, Started: u.Elapsed})
	}
	if len(u.History) == 0 {
		return
	}
	r := &u.History[len(u.History)-1]
	if r.Finished != 0 {
		return
	}
	switch {
	case e.Kind == "check.result" && e.Data.Result != nil && len(e.Data.Result.Fails) > 0:
		r.Outcome = "检查退回"
	case e.Kind == "review.result" && e.Data.Result != nil:
		r.Outcome = "通过"
		if len(e.Data.Result.Open) > 0 {
			r.Outcome = "评审退回"
		}
	case e.Kind == "gate.knock" || e.Kind == "gate.contract" || e.Kind == "ctl.contract" && e.Data.Refusal == "" || e.Kind == "stopped":
		r.Outcome = "已撤下"
	default:
		return
	}
	r.Finished = u.Elapsed
}
func paintUsage(p *panel.Page, s *task.State, now task.Runtime) {
	if s.Usage == nil {
		return
	}
	u := s.Usage.Measured(now)
	ms := time.Millisecond
	p.Work, p.Idle = time.Duration(u.WorkMS)*ms, time.Duration(u.WaitMS)*ms
	p.Calls = u.Calls + u.Turns + u.PlanTurns
	if txt := notice.Label(s.Notice); txt != "" {
		p.Sections = append(p.Sections, panel.Section{Title: "飞轮 " + notice.Alias(p.ID), Rows: []panel.Row{{Text: txt}}})
	}
	if len(s.Meters) > 0 {
		section := panel.Section{Title: "最近一次用量"}
		for _, door := range []string{"claude", "codex", "agy"} {
			m, ok := s.Meters[door]
			if !ok {
				continue
			}
			section.Rows = append(section.Rows, panel.Row{Text: door + " · " + m.Capacity.String()})
			if v := m.Tokens; v != nil {
				section.Rows = append(section.Rows, panel.Row{Text: v.String()})
			}
		}
		if len(section.Rows) > 0 {
			p.Sections = append(p.Sections, section)
		}
	}
	if u.Mode == "wait" && !s.Stopped && u.ModeStart > 0 {
		p.Badge = "等了 " + panel.Duration(time.Duration(u.Elapsed-u.ModeStart)*ms)
	}
	for _, r := range u.History {
		state, end, label := panel.Returned, r.Finished, r.Outcome
		if label == "通过" {
			state = panel.Verified
		}
		if label == "已撤下" {
			state = panel.Paused
		}
		if end == 0 {
			state = panel.Working
			label = "正在核对"
			end = u.Elapsed
		}
		p.History = append(p.History, panel.Round{ID: r.Number, State: state, Result: label, Duration: ms * time.Duration(max(0, end-r.Started))})
	}
}
