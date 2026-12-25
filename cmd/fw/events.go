package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/task"
)

type event struct {
	Seq  int    `json:"seq"`
	At   int64  `json:"at"`
	Kind string `json:"kind"`
	Data facts  `json:"data"`
}
type facts struct {
	Cursor     *task.Cursor     `json:",omitempty"`
	Gen        task.Generation  `json:",omitempty"`
	Letter     int              `json:",omitempty"`
	Knock      int              `json:",omitempty"`
	Items      []gate.Item      `json:",omitempty"`
	Code       string           `json:",omitempty"`
	Table      string           `json:",omitempty"`
	Receipt    int              `json:",omitempty"`
	Lost       bool             `json:",omitempty"`
	ID         string           `json:",omitempty"`
	Mail       *mailTrouble     `json:",omitempty"`
	Problem    string           `json:",omitempty"`
	BadReceipt string           `json:",omitempty"`
	Broken     *badLine         `json:",omitempty"`
	Refusal    string           `json:",omitempty"`
	Message    *task.Message    `json:",omitempty"`
	Result     *result          `json:",omitempty"`
	Question   *task.Request    `json:",omitempty"`
	Dispute    *task.Request    `json:",omitempty"`
	Moment     *task.Moment     `json:",omitempty"`
	Unread     string           `json:",omitempty"`
	Source     string           `json:",omitempty"`
	ChatSize   *int64           `json:",omitempty"`
	Session    *sessionStepData `json:",omitempty"`
}

func mapChatLines(lines []chatLine, path func(string) string) []chatLine {
	if len(lines) == 0 {
		return lines
	}
	out := slices.Clone(lines)
	for i := range out {
		if out[i].Pos != nil {
			p := *out[i].Pos
			p.Path = path(p.Path)
			out[i].Pos = &p
		}
	}
	return out
}

// 事件会引用正在读取的游标和原消息，落盘时不能改动它们。
func (d facts) chatPaths(path func(string) string) facts {
	if d.Cursor != nil {
		c := *d.Cursor
		c.Path = path(c.Path)
		d.Cursor = &c
	}
	if d.Message != nil && d.Message.Path != "" {
		m := *d.Message
		m.Path = path(m.Path)
		d.Message = &m
	}
	if d.Broken != nil {
		b := *d.Broken
		b.Path = path(b.Path)
		d.Broken = &b
	}
	if d.Session != nil {
		sd := *d.Session
		sd.Event.Path = path(sd.Event.Path)
		sd.Event.RewritePath = path(sd.Event.RewritePath)
		if sd.Event.LinePos != nil {
			p := *sd.Event.LinePos
			p.Path = path(p.Path)
			sd.Event.LinePos = &p
		}
		if sd.Event.TailPos != nil {
			p := *sd.Event.TailPos
			p.Path = path(p.Path)
			sd.Event.TailPos = &p
		}
		sd.Event.PreOwn = mapChatLines(sd.Event.PreOwn, path)
		sd.Event.PreLines = mapChatLines(sd.Event.PreLines, path)
		sd.Event.PathOwn = mapChatLines(sd.Event.PathOwn, path)
		sd.Event.PathLines = mapChatLines(sd.Event.PathLines, path)
		sd.Event.SwitchOwn = mapChatLines(sd.Event.SwitchOwn, path)
		sd.Event.SwitchLines = mapChatLines(sd.Event.SwitchLines, path)
		sd.Obs.RewatchLines = mapChatLines(sd.Obs.RewatchLines, path)
		d.Session = &sd
	}
	return d
}

func replay(repair bool) *runner {
	j := &runner{State: task.New()}
	for b := range bytes.Lines(task.Events(repair)) {
		var e event
		task.Must(json.Unmarshal(b, &e))
		if e.Kind == "" || e.Seq != j.Seq+1 {
			panic("事件类型缺失或编号不连续")
		}
		e.Data = e.Data.chatPaths(task.ChatPath)
		j.apply(&e)
		j.Seq = e.Seq
	}
	if j.View != nil {
		j.view = *j.View
	}
	j.retire = false
	return j
}

// 先试算。只有状态改变才追加，确认落盘以后才更新信箱和对外的现状。
func (j *runner) record(kind string, d facts) string {
	// fresh 可以在两眼之间到达。把旧会话最后留下的两份原件一起记进换会话的决定。
	if kind == "ctl.decide" && len(d.Message.Args) >= 2 && d.Message.Args[1] == "fresh" {
		j.readFiles(&d)
	}
	e := event{j.Seq + 1, task.Now(), kind, d}
	before := task.JSON(j.State)
	j.liveAwake = task.Awake()
	defer func() { j.liveAwake = 0 }()
	if kind == "session.step" && e.Data.Session != nil {
		// 落盘前就把靠醒着的钟得出的结论定下来，活着和重放用同一份 obs。
		sd := *e.Data.Session
		observeClock(j.State, sd.Event, &sd.Obs, j.liveAwake)
		e.Data.Session = &sd
	}
	action := j.apply(&e)
	if kind == "restart" {
		// 醒着的钟不随流水恢复，每次重起从头等 ms.quiet。
		j.LastGate.Stir = j.liveAwake
	}
	// 丢信期限内可以重试多次，每次排队失败都有自己的诊断。
	if kind == "unread" || kind == "hook.bad" || kind == "hook.unclear" || (kind == "missing" && d.Problem != "") || !bytes.Equal(before, task.JSON(j.State)) {
		if kind == "step" && action != "" {
			e.Kind = "gate." + action
		}
		if action == "knock" {
			l := j.Gate.Letter
			e.Data.Letter, e.Data.Knock, e.Data.Items = l.ID, l.Knock, l.Items
		}
		e.Data = e.Data.chatPaths(task.StoreChatPath)
		task.Append(task.JSON(e))
		j.Seq = e.Seq
		j.publish()
	}
	return action
}
func (j *runner) apply(e *event) string {
	s, g, d := j.State, j.Gate, e.Data
	w := gate.Seen{Code: d.Code, Table: d.Table, Session: s.Session, Lost: d.Lost, Receipt: func(n int) bool { return n == d.Receipt }}
	old, launch := g.Letter, g.Launch
	if c := d.Cursor; c != nil {
		s.Chats[c.Path] = *c
		s.Transcript = c.Path
	}
	action := ""
	switch e.Kind {
	case "mailbox":
		s.Mailbox, s.MailProof = "", nil
		if d.Mail != nil {
			s.Mailbox, s.MailProof = d.Mail.Error(), task.JSON(d.Mail)
		}
		s.Hold("mailbox", s.Mailbox != "")
	case "launch":
		if d.ID == "dev" && j.betweenSessions() {
			j.retireRequests(d)
		}
		seat := s.Seats[d.ID]
		seat.Gen, seat.Phase, seat.Since = d.Gen, "starting", time.Time{}
	case "early.exit", "healthy":
		seat := s.Seats[d.ID]
		if seat.Gen.Matches(d.Gen) && seat.Phase == "starting" {
			seat.Phase = e.Kind
			if e.Kind == "healthy" {
				seat.Early = 0
			} else {
				seat.Early++
				if seat.Early >= 3 {
					s.Hold("startup", true)
				}
			}
		}
	case "restart":
		g.Restart()
		s.RetryCleanup()
		s.LaunchOpen = !s.Stopped && !g.Done
		s.Stage = ""
		s.LastGate.Stir = 0
		if j.pendingDispute() && s.Proof == "" {
			s.Stage = "verify"
		}
		if g.Wait != nil && g.Wait.Kind == "appeal" {
			s.Stage = "appeal"
		}
	case "unread":
		// 交付页摆着合并时，每份未读问题或申诉只留一条事实流水。
	case "session.step":
		if d.Session != nil {
			obs := d.Session.Obs
			obs.Awake = j.liveAwake
			out := sessionStep(sessionInput{State: s, Event: d.Session.Event, Obs: obs})
			*s = *out.State
			if out.View != nil {
				j.view = *out.View
			}
		}
	case "hook.bad":
		if d.Message != nil {
			var born task.Moment
			if d.Moment != nil {
				born = *d.Moment
			}
			lack := d.Problem
			if lack == "" {
				lack = "bad"
			}
			ev := sessionEvent{
				Kind: "hook", ID: d.ID, Op: d.Message.Op, SID: d.Message.Session, Turn: d.Message.Turn,
				Path: d.Message.Path, Source: d.Source, ChatSize: d.ChatSize, Lack: lack,
				Born: born, SeatGen: d.Message.SeatGen, Launch: d.Message.Launch, KnownLast: d.Lost,
			}
			obs := sessionObs{Gen: d.Message.SeatGen, Launch: d.Message.Launch, Awake: j.liveAwake}
			*s = *sessionStep(sessionInput{State: s, Event: ev, Obs: obs}).State
		}
	case "hold", "resume":
		s.Hold(d.ID, e.Kind == "hold")
	case "receipt.retry":
		for _, role := range []string{"run", "dev", "plan"} {
			j.retryReceipt(role)
		}
	case "reopened":
		if d.ID != "" {
			s.Seats[d.ID].Phase = "closed"
		}
		s.Reopen = ""
	case "stopped":
		s.ReleaseWarning, s.MailProof = "", nil
		if d.Mail != nil {
			s.ReleaseWarning, s.MailProof = "任务已停止，信箱没放开。"+d.Mail.Error(), task.JSON(d.Mail)
		}
		s.Mailbox = ""
		s.Held = slices.DeleteFunc(s.Held, func(h string) bool { return h == "mailbox" })
		j.stopped(false, e.At, d, w)
		s.StopComplete = true
	case "cleanup.retry":
		s.RetryCleanup()
	case "cleanup":
		s.Hold(d.ID, true)
		s.Problem, s.Cleanup = d.Problem, true
	case "unreadable":
		if !s.Cleanup {
			j.hookHold = j.unclear != nil && d.Gen.Matches(j.unclear.SeatGen)
			s.Problem = d.ID
			j.badReceipt = d.BadReceipt
			j.broken = d.Broken
			if d.Broken != nil {
				s.Transcript = d.Broken.Path
			}
		}
		s.Hold("read", true)
	case "cancel":
		// 等候属于规格。只换后台评审所看的版本，仍答同一次申诉。
		if s.Stage == "appeal" && g.Wait != nil && g.Wait.Kind == "appeal" {
			key := j.version(task.Snapshot{Code: d.Code, Table: d.Table})
			s.DisputeKey = &key
			break
		}
		g.Check = nil
		s.Stage = ""
	case "opening", "sent", "missing":
		s.Opening = e.Kind == "opening"
		s.Redelivery = s.Opening && s.Sent != 0
		if s.Sent == 0 {
			s.Sent = e.At
		}
		if e.Kind != "missing" || e.At-s.Sent >= task.LostWait().Milliseconds() {
			s.Knock = old.Knock
		}
	case "idle":
		s.Sent = e.At
	case "hook.unclear":
		m := d.Message
		// 缺字段的停止也可能属于上一轮，不能拿它替换尚未查清的开始。
		if m.Op == "stop" && j.unclear != nil && j.unclear.Op == "start" {
			break
		}
		j.unclear, s.HookProblem = m, d.Problem
		// 问题出现以前已经开始的那一轮，迟到的结束不能证明下一轮也结束了。
		j.unclearBefore = ""
		if m.Op == "start" && j.Turn != "" && !j.sameHookTurn(*m) {
			j.unclearBefore = j.currentTurn()
		}
		if m.Path != "" {
			s.Transcript = m.Path
		}
		if m.Op == "stop" && j.End != 0 && j.TurnGen.Matches(m.SeatGen) {
			// 对话记录已经确认这一轮结束，仍按原来的宽限等停止。
			j.clearHook(m.SeatGen)
		} else if s.Session == "idle" {
			s.Session = "unknown"
		}
	case "hook.closed":
		j.clearHook(d.Gen)
	case "transcript.read":
	case "end", "interrupted":
		if !j.sameTurn(d.Gen, d.ID) {
			break
		}
		j.confirmStart()
		if j.currentTurn() != j.unclearBefore {
			j.clearHook(d.Gen)
		}
		s.End, s.Session = e.At, "grace"
		if e.Kind == "interrupted" {
			s.GraceUntil = e.At + task.GraceWait().Milliseconds()
		}
	case "grace.done":
		s.GraceUntil, s.Session = 0, "idle"
	case "timeout":
		if j.sameTurn(d.Gen, d.ID) {
			j.stopped(false, e.At, d, w)
		}
	case "check.result", "review.result", "verify.result", "appeal.result":
		j.finish(d.Result, w)
		s.JobWarning = d.Problem
		if s.Failures >= 2 && d.Problem != "" {
			s.Problem = d.Problem
		}
	default:
		if m := d.Message; m == nil {
			action = j.step(d, w, e.At)
		} else if m.Launch != 0 {
			j.accept(*m, e.At, d, w)
		} else if !j.applyControl(&e.Data, w) {
			return "reject"
		}
	}
	if m := j.unclear; m != nil {
		replaced := e.Kind == "launch" && d.ID == "dev" && d.Gen != m.SeatGen
		if replaced || launch != g.Launch {
			j.clearHook(m.SeatGen)
		}
	}
	if launch != g.Launch {
		j.retireRequests(d)
		j.stopped(false, e.At, d, w)
		s.Seats["dev"] = &task.SeatStart{}
		s.Thread, s.Transcript, s.Session = "", "", "idle"
		s.End, s.GraceUntil = 0, 0
	}
	// 意见撤销后编号可以复用，未送出的裁定原话只留作记录。
	for i := range s.Rulings {
		r := &s.Rulings[i]
		if r.Side == "review" && r.Letter == 0 && !r.Withdrawn && !slices.Contains(g.Open, r.Issue) {
			r.Withdrawn = true
		}
	}
	hook.Mail(s, old)
	hook.Mail(s, g.Letter)
	j.stopping = s.Stopped && !s.StopComplete
	j.panel()
	return action
}

func (j *runner) step(d facts, w gate.Seen, at int64) string {
	s, g := j.State, j.Gate
	j.view = task.Snapshot{Code: d.Code, Table: d.Table}
	q, r := d.Question, d.Dispute
	if q != nil && !s.UsedQuestions[q.Key()] {
		w.Question = &gate.Question{Contract: q.Contract}
	} else if r != nil && !s.UsedDisputes[r.Key()] && g.Wait == nil &&
		!g.Done && !g.Paused && !g.Quota && s.Session == "idle" {
		if r.Key() != s.Dispute.Key() || !j.sameEvidence(j.view) {
			key := j.version(j.view)
			key.Contract = r.Contract
			s.Dispute, s.DisputeKey, s.Proof = *r, &key, ""
		}
		if r.Contract == g.Contract && slices.Contains(g.Open, r.Issue) && !slices.Contains(g.Ruled, r.Issue) && s.Proof == "" {
			// 核对期间先让规格收回执、撤旧信，不能越过申诉先敲门。
			w.Session = "grace"
			g.Step(w)
			j.remember("dispute", *r)
			g.Check, s.Stage = nil, "verify"
			return "verify"
		}
		w.Dispute = &gate.Dispute{Issue: r.Issue, Proof: s.Proof, Contract: r.Contract}
	}
	if s.Opening && at-s.Sent >= task.HookWait().Milliseconds() {
		s.Opening = false
	}
	action := g.Step(w)
	if w.Question != nil && (action == "ask" || action == "drop") {
		s.Question = *q
		j.remember("question", *q)
		s.UsedQuestions[q.Key()] = true
	}
	if w.Dispute != nil && (action == "ask" || action == "appeal" || action == "reject") {
		j.remember("dispute", *r)
		s.UsedDisputes[r.Key()] = true
	}
	switch action {
	case "check":
		s.Stage, s.Failures = "check", 0
		s.Rounds++
	case "appeal":
		s.Stage, s.Failures = "appeal", 0
	case "knock":
		s.Sent, s.Opening = 0, false
	}
	return action
}
