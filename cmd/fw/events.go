package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/notice"
	"github.com/ckanner/flywheel/internal/task"
)

type event struct {
	Seq  int    `json:"seq"`
	At   int64  `json:"at"`
	Kind string `json:"kind"`
	Data facts  `json:"data"`
}
type facts struct {
	Measurements  []gate.Reading      `json:",omitempty"`
	MapPause      string              `json:",omitempty"`
	Carry         *atlas.Carry        `json:",omitempty"`
	OriginChecked bool                `json:",omitempty"`
	Sample        *task.Sample        `json:",omitempty"`
	Block         *task.Blocked       `json:",omitempty"`
	Attempted     int                 `json:",omitempty"`
	NoUpgrade     bool                `json:",omitempty"`
	Runtime       *task.Runtime       `json:",omitempty"`
	Plan          *task.PlanState     `json:",omitempty"`
	Study         *task.Investigation `json:",omitempty"`
	Report        *task.Report        `json:",omitempty"`
	Build         *task.Build         `json:",omitempty"`
	Public        *task.Publication   `json:",omitempty"`
	Delivery      *task.Delivery      `json:",omitempty"`
	Certificate   *task.Certificate   `json:",omitempty"`
	HoldStage     bool                `json:",omitempty"`
	Output        string              `json:",omitempty"`
	Cursor        *task.Cursor        `json:",omitempty"`
	Gen           task.Generation     `json:",omitempty"`
	Letter        int                 `json:",omitempty"`
	Knock         int                 `json:",omitempty"`
	Items         []gate.Item         `json:",omitempty"`
	Code          string              `json:",omitempty"`
	Table         string              `json:",omitempty"`
	Receipt       int                 `json:",omitempty"`
	Lost          bool                `json:",omitempty"`
	HookExpired   bool                `json:",omitempty"`
	Progress      int                 `json:",omitempty"`
	Retry         string              `json:",omitempty"`
	Dead          []string            `json:",omitempty"`
	ID            string              `json:",omitempty"`
	Mail          *mailTrouble        `json:",omitempty"`
	Problem       string              `json:",omitempty"`
	WriteFail     bool                `json:",omitempty"`
	BadReceipt    string              `json:",omitempty"`
	Broken        *badLine            `json:",omitempty"`
	Refusal       string              `json:",omitempty"`
	Message       *task.Message       `json:",omitempty"`
	Result        *result             `json:",omitempty"`
	Question      *task.Request       `json:",omitempty"`
	Dispute       *task.Request       `json:",omitempty"`
	QuestionFile  *task.FileID        `json:",omitempty"`
	DisputeFile   *task.FileID        `json:",omitempty"`
	BadFile       *task.FileID        `json:",omitempty"`
	Moment        *task.Moment        `json:",omitempty"`
	Unread        string              `json:",omitempty"`
	Source        string              `json:",omitempty"`
	ChatSize      *int64              `json:",omitempty"`
	Session       *sessionStepData    `json:",omitempty"`
}

func mapCursor(c *task.Cursor, path func(string) string) *task.Cursor {
	if c == nil {
		return nil
	}
	cp := *c
	cp.Path = path(cp.Path)
	return &cp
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
		sd.Event.PreCursor = mapCursor(sd.Event.PreCursor, path)
		sd.Event.PathOwn = mapChatLines(sd.Event.PathOwn, path)
		sd.Event.PathLines = mapChatLines(sd.Event.PathLines, path)
		sd.Event.PathCursor = mapCursor(sd.Event.PathCursor, path)
		sd.Event.SwitchOwn = mapChatLines(sd.Event.SwitchOwn, path)
		sd.Event.SwitchLines = mapChatLines(sd.Event.SwitchLines, path)
		sd.Event.SwitchCursor = mapCursor(sd.Event.SwitchCursor, path)
		sd.Obs.RewatchLines = mapChatLines(sd.Obs.RewatchLines, path)
		d.Session = &sd
	}
	return d
}

func replay(repair bool) *runner {
	j := &runner{State: task.New(), unheardSince: map[string]int64{}}
	events := task.Events(repair)
	for b := range bytes.Lines(events) {
		var e event
		task.Must(json.Unmarshal(b, &e))
		if e.Kind == "" || e.Seq != j.Seq+1 {
			panic("事件类型缺失或编号不连续")
		}
		e.Data = e.Data.chatPaths(task.ChatPath)
		j.apply(&e)
		j.track(e)
		j.Seq = e.Seq
	}
	j.syncView()
	// Offline snapshots count only the complete events actually replayed.
	j.EventsBytes = int64(len(events))
	j.retire = false
	return j
}

func (j *runner) currentView() task.Snapshot {
	if j.View != nil {
		return *j.View
	}
	return task.Snapshot{}
}

func (j *runner) syncView() {
	j.view = j.currentView()
}

// Capture the tier limit with the event. A later amendment can select
// another client. Replay must use the choices in effect at the time.
func (j *runner) atTop() bool {
	return task.Config.Writer().AtTop() || j.HigherLaunch > 0 && j.Gate != nil && j.HigherLaunch == j.Gate.Launch
}

// 先试算。只有状态改变才追加，确认落盘以后才更新信箱和对外的现状。
func (j *runner) record(kind string, d facts) string {
	d.NoUpgrade = j.atTop()
	e := event{j.Seq + 1, task.Now(), kind, d}
	before := task.JSON(j.State)
	beforeProgress, beforeRetry := j.Progress, j.LastRetry
	beforeTurn, beforeEnd, beforeGrace := j.Turn, j.End, j.GraceUntil
	j.liveAwake = task.Awake()
	defer func() { j.liveAwake = 0 }()
	if task.Config.Version() != "" {
		v := task.RuntimeNow()
		e.Data.Runtime = &v
	}
	if kind == "missing" && j.sentAt != 0 && j.liveAwake-j.sentAt >= task.LostWait().Milliseconds() {
		e.Data.Lost = true
	}
	if kind == "step" && j.State.Opening && j.sentAt != 0 && j.liveAwake-j.sentAt >= task.HookWait().Milliseconds() {
		e.Data.HookExpired = true
	}
	if e.Data.Session != nil {
		// 落盘前就把靠醒着的钟得出的结论定下来，活着和重放用同一份 obs。
		sd := *e.Data.Session
		if sd.Event.Since == nil && len(j.unheardSince) > 0 {
			sd.Event.Since = maps.Clone(j.unheardSince)
		}
		observeClock(j.State, sd.Event, &sd.Obs, j.liveAwake)
		e.Data.Session = &sd
	}
	action := j.apply(&e)
	if kind == "restart" {
		// 醒着的钟不随流水恢复，每次重起从头等 ms.quiet、宽限、敲门和开格等待。
		j.LastGate.Stir = j.liveAwake
		j.unheardSince = map[string]int64{}
		for k := range j.Unheard {
			j.unheardSince[k] = j.liveAwake
		}
		j.endAt, j.graceAt, j.sentAt = 0, 0, 0
		if j.End != 0 {
			j.endAt = j.liveAwake
		}
		if j.GraceUntil != 0 {
			j.graceAt = j.liveAwake + task.GraceWait().Milliseconds()
		}
		if j.Sent != 0 {
			j.sentAt = j.liveAwake
		}
	} else {
		if j.End == 0 {
			j.endAt = 0
		} else if beforeEnd == 0 || j.End != beforeEnd || j.Turn != beforeTurn {
			j.endAt = j.liveAwake
		}
		if j.GraceUntil == 0 {
			j.graceAt = 0
		} else if beforeGrace == 0 || j.GraceUntil != beforeGrace {
			j.graceAt = j.liveAwake + task.GraceWait().Milliseconds()
		}
	}
	if j.Progress > beforeProgress {
		e.Data.Progress = j.Progress
	}
	if j.LastRetry != "" && j.LastRetry != beforeRetry {
		e.Data.Retry = j.LastRetry
	}
	always := kind == "call.recovered" || kind == "unread" || kind == "hook.bad" || kind == "readable" || kind == "dispute.replaced" || kind == "boundary" || (kind == "missing" && d.Problem != "")
	if always || !bytes.Equal(before, task.JSON(j.State)) {
		if kind == "step" && action != "" {
			e.Kind = "gate." + action
		}
		if action == "knock" {
			l := j.Gate.Letter
			e.Data.Letter, e.Data.Knock, e.Data.Items = l.ID, l.Knock, l.Items
		}
		e.Data = e.Data.chatPaths(task.StoreChatPath)
		j.EventsBytes += task.Append(task.JSON(e))
		j.track(e)
		j.Seq = e.Seq
		j.publish()
	}
	return action
}

// execActions 在 apply 里统一执行 sessionStep 产出的规格动作，活着和重放完全一致。
func (j *runner) execActions(actions []sessionAction, d facts, w gate.Seen) {
	s, g := j.State, j.Gate
	for _, a := range actions {
		switch a.Kind {
		case "knock":
			if l := g.Letter; l != nil && l.Launch == g.Launch {
				s.PendingKnocks = append(s.PendingKnocks, task.PendingKnock{Letter: l.ID, Knock: a.Knock})
			}
		case "V":
			for _, pk := range s.PendingKnocks {
				g.TurnStarted(a.Turn, pk.Letter, pk.Knock)
			}
			s.PendingKnocks = nil
		case "F":
			if g.Wait != nil && g.Wait.Kind == "deliver" && g.Wait.Key == nil {
				continue
			}
			wf := w
			v := j.currentView()
			wf.Code, wf.Table = cmp.Or(v.Code, w.Code), cmp.Or(v.Table, w.Table)
			wf.Session = "grace"
			g.Step(wf)
		case "K":
			wk := w
			v := j.currentView()
			wk.Code, wk.Table = cmp.Or(v.Code, w.Code), cmp.Or(v.Table, w.Table)
			if l := g.Letter; a.Excused && a.Quota.Zero() && l != nil && l.State == "received" && l.Turn == a.Turn {
				// A question or dispute was filed. Another notification may
				// already be queued for this same letter. Keep the original
				// items and any late receipt until the gate decides what to do.
				s.DeferredMail = &task.PendingKnock{Letter: l.ID, Knock: l.Knock}
			}
			g.TurnStopped(a.Turn, a.Excused, wk)
			s.PendingKnocks = nil
			if hook.Pending(s) {
				s.Sent = 1
				if j.liveAwake > 0 {
					j.sentAt = j.liveAwake
				}
			}
		case "quota":
			if a.How == "out" {
				g.QuotaOut()
			} else {
				g.QuotaBack()
			}
		case "pause":
			g.Pause()
		case "resume", "clear":
			if len(s.Held) == 0 {
				g.Resume()
			}
		}
	}
}

func (j *runner) runSessionStep(sd *sessionStepData, d facts, w gate.Seen) sessionOutput {
	s := j.State
	ev := sd.Event
	if ev.Since == nil && len(j.unheardSince) > 0 {
		ev.Since = maps.Clone(j.unheardSince)
	}
	obs := sd.Obs
	obs.Awake = j.liveAwake
	if obs.GraceMS == 0 {
		obs.GraceMS = task.GraceWait().Milliseconds()
	}
	out := sessionStep(sessionInput{State: s, Event: ev, Obs: obs})
	// 大记录换回时，要把跳过的那一段也算进去。没核完的钩子照收，
	// 用原件里的长度约束下一眼，不能先覆盖旧摘要。重放也走这里。
	if obs.Verifying && ev.Kind == "hook" && ev.Path != "" {
		prev := s.Chats[ev.Path]
		if c := out.State.Chats[ev.Path]; c.Offset > prev.Offset && c.Digest == "" {
			if j.scan.skip == nil {
				j.scan.skip = map[string]int64{}
			}
			j.scan.skip[ev.Path] = max(j.scan.skip[ev.Path], c.Offset)
			prev.Path = ev.Path
			out.State.Chats[ev.Path] = prev
		}
	}
	// 保持 s.Gate 为同一个指针，避免 apply 手里拿着旧的 g/Letter 副本。
	oldGate := s.Gate
	*s = *out.State
	if oldGate != nil && s.Gate != nil {
		*oldGate = *s.Gate
		s.Gate = oldGate
	}
	j.syncView()
	if j.liveAwake > 0 && out.Since != nil {
		j.unheardSince = out.Since
	}
	j.execActions(out.Actions, d, w)
	s.Session = sessionProjection(s)
	return out
}

func addWriteHeld(s *task.State, why string) {
	if !slices.Contains(s.WriteHeld, why) {
		s.WriteHeld = append(s.WriteHeld, why)
	}
}

func (j *runner) applyRetry(name string, dead []string) {
	if !j.MarkRetry(name) {
		return
	}
	s := j.State
	if len(s.WriteHeld) > 0 {
		for _, why := range s.WriteHeld {
			holdAt(s, why, false, task.Moment{})
			switch why {
			case "jobs":
				s.Failures = 0
				s.JobWarning = ""
				if !s.Cleanup {
					s.Problem = ""
				}
			case "startup":
				for _, seat := range s.Seats {
					seat.Early = 0
					seat.Since = time.Time{}
					seat.Reopens = 0
				}
				s.StartupLine = ""
				s.Redelivery = false
			}
		}
		s.WriteHeld = nil
	}
	for _, seat := range s.Seats {
		seat.Reopens = 0
	}
	for _, role := range dead {
		if seat := s.Seats[role]; seat != nil {
			seat.UserOpen = true
		}
	}
}

func (j *runner) apply(e *event) string {
	s, g, d := j.State, j.Gate, e.Data
	w := gate.Seen{NoUpgrade: d.NoUpgrade, Code: d.Code, Table: d.Table, Session: s.Session, Lost: d.Lost, Receipt: func(n int) bool { return n == d.Receipt }}
	old, launch := g.Letter, g.Launch
	oldWasDone := old != nil && old.State == "done"
	if c := d.Cursor; c != nil {
		s.Chats[c.Path] = *c
		if c.Offset >= j.scan.skip[c.Path] {
			delete(j.scan.skip, c.Path)
		}
		s.Transcript = c.Path
	}
	action := ""
	switch e.Kind {
	case "call.recovered":
		if d.Attempted <= 0 {
			task.Check(errors.New("缺少后台调用次数"))
		}
		// Usage is projected by track after the event is committed.
	case "notice.intent", "notice.result":
		if n := s.Notice; n != nil && task.Num(n.Since) == d.ID {
			if e.Kind == "notice.intent" {
				n.Target = d.Output
				n.Status = "sending"
				n.Tries++
			} else {
				n.Status = d.Output
			}
		}
	case "study.result", "facts.result", "report.result", "report-review.result":
		if d.Study == nil || task.Config.Inquiry == nil || task.Config.Inquiry.Study == nil {
			task.Check(errors.New("没有调查回执"))
		}
		s.Study = d.Study
		if d.Sample == nil || d.Sample.Fault == nil {
			s.Retrying = nil
		}
		j.MarkProgress("study:" + studyKey(d.Study))
	case "inspect.result":
		if d.Report != nil {
			s.Report = d.Report
			s.Retrying = nil
		}
	case "plan.change":
		j.planEvent(d)
	case "publish.result":
		j.adoptPublic(d)
	case "delivery.repage":
		p := *d.Delivery
		if !g.Repage(p.Page, w) {
			task.Check(errors.New("无法重新核对交付页"))
		}
		p.Page = g.Wait.ID
		s.Delivery = &p
	case "delivery.plan":
		s.Delivery = d.Delivery
		if d.Delivery.Status == task.Integrating {
			s.Stage = "integrate"
		}
	case "integrate.result":
		j.finishIntegration(d, w)
	case "mailbox":
		s.Mailbox, s.MailProof = "", nil
		if d.Mail != nil {
			s.Mailbox, s.MailProof = d.Mail.Error(), task.JSON(d.Mail)
		}
		holdAt(s, "mailbox", s.Mailbox != "", zeroIfNil(d.Moment))
	case "launch":
		if d.ID == "dev" && j.betweenSessions() {
			j.retireRequests(d)
		}
		seat := s.Seats[d.ID]
		if seat.Phase == "healthy" && !seat.UserOpen {
			seat.Reopens++
		}
		seat.UserOpen = false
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
					s.StartupLine = ""
					if d.Problem != "" {
						cmd := task.Ctl("resume", task.ID, task.Home)
						if d.WriteFail {
							addWriteHeld(s, "startup")
							cmd = task.Ctl("find", task.ID, task.Home)
						}
						s.StartupLine = fmt.Sprintf("%s 客户端启动后连续退出（%d 次）：%s。请执行 %s", d.ID, seat.Early, d.Problem, cmd)
					}
					holdAt(s, "startup", true, zeroIfNil(d.Moment))
				}
			}
		}
	case "reopen.limit":
		seat := s.Seats[d.ID]
		if seat.Gen.Matches(d.Gen) && seat.Phase == "healthy" {
			seat.Phase = e.Kind
			s.StartupLine = fmt.Sprintf("%s 客户端自己重开了 %d 次，事情没往前走，请执行 %s", d.ID, seat.Reopens, task.Ctl("resume", task.ID, task.Home))
			holdAt(s, "startup", true, zeroIfNil(d.Moment))
		}
	case "user.retry":
		j.applyRetry(d.ID, d.Dead)
	case "restart":
		g.Restart()
		s.RetryCleanup()
		s.LaunchOpen = !s.Stopped && !g.Done
		s.Stage = ""
		s.LastGate.Stir = 0
		if s.Delivery != nil && s.Delivery.Status == task.Integrating && deliveryPage(s) {
			s.Stage = "integrate"
		}
		if j.pendingDispute() && s.Proof == "" {
			s.Stage = "verify"
		}
		if g.Wait != nil && g.Wait.Kind == "appeal" {
			s.Stage = "appeal"
		}
	case "unread":
		// 交付页摆着合并时，每份未读问题或申诉只留一条事实流水。
	case "readable":
		delete(s.BadFiles, d.ID)
		if len(s.BadFiles) == 0 && !s.Cleanup && j.badReceipt == "" && j.broken == nil && !s.Stuck {
			s.Problem = ""
			holdAt(s, "read", false, task.Moment{})
		} else if len(s.BadFiles) > 0 {
			for p := range s.BadFiles {
				s.Problem = p + "：仍无法读取"
				break
			}
		}
	case "dispute.replaced":
		s.Dispute, s.DisputeFile, s.DisputeKey, s.Proof = task.Request{}, nil, nil, ""
		if s.Stage == "verify" {
			s.Stage = ""
		}
	case "boundary":
		if s.UsedFiles == nil {
			s.UsedFiles = map[string]bool{}
		}
		if d.QuestionFile != nil {
			s.UsedFiles[d.QuestionFile.String()] = true
		}
		if d.DisputeFile != nil {
			s.UsedFiles[d.DisputeFile.String()] = true
		}
		s.Boundary = d.Letter
		s.Question, s.QuestionFile = task.Request{}, nil
		s.Dispute, s.DisputeFile, s.DisputeKey, s.Proof = task.Request{}, nil, nil, ""
		if s.Stage == "verify" {
			s.Stage = ""
		}
		for p := range s.BadFiles {
			delete(s.BadFiles, p)
		}
		if len(s.BadFiles) == 0 && !s.Cleanup && j.badReceipt == "" && j.broken == nil && !s.Stuck && slices.Contains(s.Held, "read") {
			s.Problem = ""
			holdAt(s, "read", false, task.Moment{})
		}
	case "session.step", "hook.start", "hook.stop", "hook.session", "transcript.start", "end", "interrupted", "grace.done", "timeout", "chat.odd", "chat.adopt", "leaving", "exited":
		if d.Session != nil {
			j.runSessionStep(d.Session, d, w)
			if s.NewThread && e.Kind == "hook.session" && d.Message != nil && d.Message.Session == s.Thread {
				s.NewThread = false
			}
		}
	case "hook.plan":
		if m := d.Message; m != nil {
			if m.InputError != "" {
				j.PlanWarning = "plan 钩子：" + m.InputError
			} else {
				j.PlanThread = m.Session
				if m.Path != "" {
					j.PlanPath = m.Path
				}
				j.planTurn(*m)
				j.PlanWarning = ""
			}
		}
	case "hook.bad":
		if d.Session != nil {
			j.runSessionStep(d.Session, d, w)
		} else if d.Message != nil {
			var born task.Moment
			if d.Moment != nil {
				born = *d.Moment
			}
			lack := cmp.Or(d.Problem, "bad")
			ev := sessionEvent{
				Kind: "hook", ID: d.ID, Op: d.Message.Op, SID: d.Message.Session, Turn: d.Message.Turn,
				Path: d.Message.Path, Source: d.Source, ChatSize: d.ChatSize, Lack: lack,
				Reminder: badHookReminder(d.Message.Op, lack, d.Message.Error, d.Message.Session),
				ErrVal:   d.Message.Error, Born: born, SeatGen: d.Message.SeatGen, Launch: d.Message.Launch, KnownLast: d.Lost,
			}
			obs := sessionObs{Gen: d.Message.SeatGen, Launch: d.Message.Launch, Awake: j.liveAwake}
			j.runSessionStep(&sessionStepData{Event: ev, Obs: obs}, d, w)
		}
	case "hold", "resume":
		holdAt(s, d.ID, e.Kind == "hold", zeroIfNil(d.Moment))
	case "receipt.retry":
		for _, role := range []string{"run", "dev", "plan"} {
			j.retryReceipt(role)
		}
	case "reopened":
		j.finishSwitch(d.ID, d, w)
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
		delete(s.HeldAt, "mailbox")
		j.closeTurnOnStop(false, e.At, d, w)
		s.StopComplete = true
	case "orphan.reap":
		s.LastOrphan = d.ID
	case "query.spared":
		s.QueryWarning = d.Problem
	case "cleanup.retry":
		s.RetryCleanup()
	case "cleanup":
		if d.ID == "jobs" && !slices.Contains(s.Held, "jobs") {
			j.cleanupJobs = true
		}
		if !s.Cleanup {
			s.BeforeCleanup = s.Problem
		}
		holdAt(s, d.ID, true, zeroIfNil(d.Moment))
		s.Problem, s.Cleanup = d.Problem, true
	case "unreadable":
		if !s.Cleanup {
			s.Problem = d.ID
			j.badReceipt = d.BadReceipt
			j.broken = d.Broken
			if d.Broken != nil {
				if d.Broken.ResetGen != "" {
					s.Stuck = true
					s.TurnAt = nil
					s.OddAt = zeroIfNil(d.Moment)
					if s.Odd == nil {
						s.Odd = map[string]bool{}
					}
					s.Odd[d.Broken.Path] = true
				}
				s.Transcript = d.Broken.Path
			}
			if d.BadFile != nil && d.Source != "" {
				if s.BadFiles == nil {
					s.BadFiles = map[string]task.FileID{}
				}
				s.BadFiles[d.Source] = *d.BadFile
			}
		}
		holdAt(s, "read", true, zeroIfNil(d.Moment))
	case "cancel":
		if s.Stage == "integrate" {
			s.Delivery = nil
		}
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
			s.Sent = 1
			if j.liveAwake > 0 {
				j.sentAt = j.liveAwake
			}
		}
		if e.Kind == "missing" && d.Problem != "" {
			s.JobWarning = d.Problem
		} else if e.Kind == "sent" && strings.HasPrefix(s.JobWarning, "queue ") {
			s.JobWarning = ""
		}
		if e.Kind != "missing" || d.Lost {
			s.Knock = old.Knock
		}
	case "idle":
		s.Sent = 1
		if j.liveAwake > 0 {
			j.sentAt = j.liveAwake
		}
	case "transcript.read", "provider.meter", "provider.retry", "provider.probe", "provider.block", "provider.reopen":
	case "check.result", "review.result", "verify.result", "appeal.result":
		if d.Output != "" {
			if s.Outputs == nil {
				s.Outputs = map[string]string{}
			}
			if s.Stage == "check" {
				delete(s.Outputs, "verify")
				delete(s.Outputs, "appeal")
			}
			if s.Stage == "review" {
				delete(s.Outputs, "review")
			}
			s.Outputs[s.Stage] = d.Output
		}
		if d.HoldStage {
			if d.Sample != nil && d.Sample.Fault != nil {
				break
			}
			s.JobWarning, s.Problem = d.Problem, d.Problem
			holdAt(s, "jobs", true, zeroIfNil(d.Moment))
			break
		}
		task.Check(adopt(s, d))
		if d.Certificate != nil && s.Stage == "check" && g.Check != nil && d.Result != nil && len(d.Result.Fails) == 0 {
			s.OpenReview = g.Check.N
		}
		if s.Stage == "review" && d.Result != nil {
			s.OpenReview = 0
		}
		j.finish(d.Result, d.Measurements, w, zeroIfNil(d.Moment))
		s.JobWarning = d.Problem
		if d.WriteFail && d.Result == nil && s.Stage != "verify" {
			holdAt(s, "jobs", true, zeroIfNil(d.Moment))
			addWriteHeld(s, "jobs")
		}
		if (s.Failures >= 2 || d.WriteFail) && d.Problem != "" {
			s.Problem = d.Problem
		}
	default:
		if m := d.Message; m == nil {
			action = j.step(d, w)
		} else if !j.applyControl(&e.Data, w) {
			return "reject"
		}
	}
	if old != nil && !oldWasDone && (old.State == "done" || (g.Letter != nil && g.Letter.ID == old.ID && g.Letter.State == "done")) {
		s.MarkProgress("letter:" + task.Num(old.ID))
	}
	if launch != g.Launch {
		if action == "upgrade" {
			s.HigherLaunch = g.Launch
		} else {
			s.HigherLaunch = 0
		}
		j.retireRequests(d)
		// 换启动号：通过 sessionStep 结掉旧轮并进入隔离，不直接改 session 字段。
		var now task.Moment
		if d.Moment != nil {
			now = *d.Moment
		}
		j.runSessionStep(&sessionStepData{
			Event: sessionEvent{Kind: "leaving"},
			Obs:   sessionObs{Gen: s.Seats["dev"].Gen, Launch: launch, Awake: j.liveAwake, Now: now, HasDisk: d.Code != "", Disk: task.Snapshot{Code: d.Code, Table: d.Table}},
		}, d, w)
		s.Seats["dev"] = &task.SeatStart{}
	}
	// 意见撤销后编号可以复用，未送出的裁定原话只留作记录。
	for i := range s.Rulings {
		r := &s.Rulings[i]
		if r.Side == "review" && r.Letter == 0 && !r.Withdrawn && !slices.Contains(g.Open, r.Issue) {
			r.Withdrawn = true
		}
	}
	if !slices.Contains(s.Held, "jobs") {
		j.cleanupJobs = false
	}
	j.account(e)
	hook.Mail(s, old)
	hook.Mail(s, g.Letter)
	j.stopping = s.Stopped && !s.StopComplete
	j.panel()
	if task.Config.Version() != "" {
		notice.Update(s, e.Seq, e.At)
	}
	return action
}

func (j *runner) step(d facts, w gate.Seen) string {
	s, g := j.State, j.Gate
	view := task.Snapshot{Code: d.Code, Table: d.Table}
	s.View = &view
	j.syncView()
	q, r := d.Question, d.Dispute
	if q != nil && d.QuestionFile != nil && !s.UsedFiles[d.QuestionFile.String()] {
		w.Question = &gate.Question{Contract: q.Contract}
	} else if r != nil && d.DisputeFile != nil && !s.UsedFiles[d.DisputeFile.String()] && g.Wait == nil &&
		!g.Done && !g.Paused && !g.Quota && s.Session == "idle" {
		if s.DisputeFile == nil || *d.DisputeFile != *s.DisputeFile || !j.sameEvidence(view) {
			key := j.version(view)
			key.Contract = r.Contract
			s.Dispute, s.DisputeFile, s.DisputeKey, s.Proof = *r, d.DisputeFile, &key, ""
		}
		if r.Contract == g.Contract && slices.Contains(g.Open, r.Issue) && !slices.Contains(g.Ruled, r.Issue) && s.Proof == "" {
			// 核对期间先让规格收回执、撤旧信，不能越过申诉先敲门。
			w.Session = "grace"
			g.Step(w)
			g.Check, s.Stage = nil, "verify"
			return "verify"
		}
		w.Dispute = &gate.Dispute{Issue: r.Issue, Proof: s.Proof, Contract: r.Contract}
	}
	if s.Opening && d.HookExpired {
		s.Opening = false
	}
	action := g.Step(w)
	if w.Question != nil && (action == "ask" || action == "drop") {
		s.Question, s.QuestionFile = *q, d.QuestionFile
		if s.UsedFiles == nil {
			s.UsedFiles = map[string]bool{}
		}
		s.UsedFiles[d.QuestionFile.String()] = true
	}
	if w.Dispute != nil && (action == "ask" || action == "appeal" || action == "reject") {
		if s.UsedFiles == nil {
			s.UsedFiles = map[string]bool{}
		}
		s.UsedFiles[d.DisputeFile.String()] = true
	}
	switch action {
	case "check":
		s.Stage, s.Failures = "review", 0
		c := s.Reports[task.Num(g.Segment)+"/"+task.Num(g.Contract)+"/check"]
		if s.OpenReview <= 0 || c.Stage != "check" || c.Key != strings.Join(j.jobKey(), "/") {
			s.OpenReview = 0
			s.Stage = "check"
			s.Rounds++
		}
	case "appeal":
		s.Stage, s.Failures = "appeal", 0
	case "knock":
		s.Sent, s.Opening = 0, false
		j.sentAt = 0
	case "segment":
		s.MarkProgress("segment:" + task.Num(g.Segment))
	case "deliver":
		if g.Wait != nil && g.Wait.Key != nil {
			s.MarkProgress("deliver:" + checkVersionKey(*g.Wait.Key))
		}
	}
	return action
}
