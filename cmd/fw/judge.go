package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

const (
	readLimit       = 3
	pageBusyWarning = "看不出这一轮结束没有，在开发那一格再说一句，或者在那一格里换个新会话"
	chatWaitText    = "等待对话记录读到头"
)

type observation struct {
	count      int
	lastChange int64
	reason     string
	path       string
	lock       bool
	hook       bool
	since      time.Time
	receipt    string
}

type pathRead struct {
	hook  string
	path  string
	start task.Cursor
	cur   task.Cursor
	lines []chatLine
}

type published struct {
	*task.State
	Warning string
}

type runner struct {
	// Rebuilt from the event stream. A successful startup sweep clears
	// Cleanup before find runs, but only find may lift this hold.
	cleanupJobs   bool
	callsChecked  bool
	watch         quietWatch
	planNext      int64
	observedTurns map[string]bool
	oversize      string
	logNote       string
	retentionNote string
	releasedNote  string
	content       contentScan
	scan          chatScan
	status        *proc.Judge
	*task.State
	h *host.Host
	// 只有裁判主循环决定是否收结果，后台只负责执行和收尾。
	noticeJob   *proc.JobRun
	noticeOff   int
	job         *proc.JobRun
	lateCleanup *proc.PendingCleanup
	cache       task.Cache
	// 一轮内只用开头的版本。开始事件也记这份，重启时从事件还原。
	view task.Snapshot
	// blocking 是还挡着客户端的钩子。Sent 记本次敲门后的空闲起点，
	// 钩子退出或上一轮结束时重置，避免把客户端忙碌的时间算成丢信。
	prompt               string
	blocking             proc.Record
	display              func(string)
	shown                string
	issues               map[string]observation
	Warning, WaitingLock string
	requestWait          string
	pageError            error
	failed               int
	badReceipt           string
	noticeSeen           bool
	broken               *badLine
	skipped              map[badLine]bool
	nextRetry            int64
	retire, stopping     bool

	mailOp, lockTimeout string
	liveAwake           int64
	sentAt              int64
	endAt               int64
	graceAt             int64
	unheardSince        map[string]int64
	blind               bool
	hookHeld            bool
	pendingPath         *pathRead
}

type inboxItem struct {
	path   string
	msg    task.Message
	moment task.Moment
}

func nowMoment() task.Moment {
	born, boot := task.Stamp()
	return task.Moment{Boot: boot, Born: born}
}

func hookLack(m task.Message) string {
	if m.InputError != "" {
		return m.InputError
	}
	if m.Born == 0 || m.Boot == "" {
		return "缺少 Born 或 Boot"
	}
	if m.ChatSize == nil {
		return "缺少 ChatSize"
	}
	if (m.Op == "start" || m.Op == "stop") && strings.TrimSpace(m.Turn) == "" {
		return "缺少 turn_id 或 prompt_id"
	}
	if (m.Op == "session" || m.Op == "start") && strings.TrimSpace(m.Session) == "" {
		return "缺少 session_id"
	}
	if (m.Op == "session" || m.Op == "start") && strings.TrimSpace(m.Path) == "" {
		return "缺少 transcript_path"
	}
	return ""
}

func isImmediateOp(op string) bool {
	return op == "stop" || op == "pause" || op == "find" || op == "release" || op == "retire"
}

func isPageOp(op string) bool {
	return isIrreversibleOp(op)
}

// The first ready answer can precede the regular status report. Both must
// distinguish a clean restart with an outstanding cleanup hold from one
// that only needs the asynchronous retry notice.
func (j *runner) readiness(a proc.Answer) proc.Answer {
	a.CleanupHold = j.cleanupJobs
	return a
}

func judge(parent int, status *proc.Judge) {
	status.Enter("重放 events.jsonl")
	j := replay(true)
	j.status = status
	j.display = proc.Display(os.Stdout)
	defer j.cancel()
	defer func() { j.stopReminder(time.Now().Add(proc.ExitWait)) }()
	defer status.Leaving()
	// 已经核对过原件。从第一次认领开始由 mail/result 按整次观察计数，
	// 一眼里面的每次 Current/ReadInstance 不应再各等三眼。
	task.PollReads()
	status.Enter("认领信箱")
	if len(status.Stops) != 0 || task.PendingStop() {
		j.mailOp = "stop"
	} else if !j.Gate.Done && !j.Stopped {
		j.bindMailbox()
	}
	status.Enter("发布现状")
	j.publish()
	if j.StopComplete {
		status.Enter(proc.Stopped)
		return
	}
	// 只有持有 run.lock 的新裁判可以追加交接记录。重放后按代号去重。
	for _, path := range task.Files("reaped") {
		var msg string
		if task.Read(path, &msg) {
			j.record("orphan.reap", facts{ID: filepath.Base(path), Problem: msg})
			task.Remove(path)
		}
	}
	j.record("restart", facts{})
	// 待办的停止会按自己的总期限收组，不先替它扫一遍。
	if j.Stopped || j.mailOp != "stop" {
		status.Enter("清理旧进程")
		j.recoverGroups()
	}
	if task.Orphaned() {
		return
	}
	if j.mailOp != "stop" {
		task.Check(j.recoverDelivery())
		if j.publishing() {
			j.finishPublic()
		}
	}
	lock := status.TakeInbox()
	if lock == nil {
		return
	}
	defer lock.Close()
	var next, nextGuards int64
	var schedule faultSchedule
	if os.Getppid() != parent {
		return
	}
	for !task.Orphaned() && task.Current() {
		schedule.beforeRead(j, next)
		var paths []string
		if !j.look("收件夹", func() {
			var err error
			paths, err = task.List("in")
			task.Check(err)
		}) {
			status.Enter("列收件夹")
			// 在这一秒里可以回答多次探针，但收到询问不能让下一次读提前。
			for end := time.Now().Add(time.Second); time.Now().Before(end) && !task.Orphaned(); {
				status.Answer(j.readiness(proc.Answer{Ready: j.h != nil, Waiting: true, Phase: j.Warning}), time.Until(end))
			}
			continue
		}
		if len(paths) > 0 {
			status.Enter(cmp.Or(j.requestWait, "处理请求"))
		} else if status.Phase == "轮询" {
			status.Enter("轮询")
		} else {
			status.Enter("收件")
		}
		due := len(paths) > 0 || (j.Mailbox == "" && task.Awake() >= next)
		stops := task.PendingStops(paths)
		status.Stops = stops
		if j.mailOp == "stop" {
			// 为停止重起的这一回不接普通请求，即使停不成也不恢复轮询。
			paths = stops
		} else if len(stops) != 0 {
			// 先停，旧请求就能按已停止答复，不必再列格。
			i := slices.Index(paths, stops[0])
			copy(paths[1:i+1], paths[:i])
			paths[0] = stops[0]
		} else if due && !j.Stopped && !j.Gate.Done && j.issues[mailSource].count == 0 && task.CheckInstance(false) != nil {
			j.mail("复核", nil)
		}
		j.input(paths)
		schedule.afterRead(j, next)
		if r := j.issues[mailSource]; r.count != 0 && time.Since(r.since) >= time.Second {
			// find 和 resume 的原件还在收件夹，只能由那条请求自己重试。
			if j.mailOp != "find" && j.mailOp != "resume" {
				j.mail(j.mailOp, nil)
			}
			j.refresh()
		}
		if j.failed > 0 && task.Awake() >= j.nextRetry {
			j.nextRetry = j.nextLook()
		}
		if task.Orphaned() {
			return
		}
		if j.Stopped || j.mailOp == "stop" {
			if j.Cleanup {
				status.Reason = j.Problem
				status.Enter("停止收尾")
			} else if j.StopComplete {
				status.Enter(proc.Stopped)
			}
			return
		}
		if j.retire {
			status.Recover()
			return
		}
		// 清理未完成时跳过业务轮询，但后台可能已经查明了具体原因。
		j.checkLateCleanup()
		// 即使不再轮询业务（包括已交付），守护和客户端都退出后也得有人核空。
		if (!j.Cleanup || !slices.Contains(j.Held, "seat")) && task.Awake() >= nextGuards {
			j.look("检查守护", j.collectGuards)
			j.sweepLeftovers()
			nextGuards = task.Awake() + 1000
		}
		if j.issues[mailSource].count == 0 && j.Mailbox == "" && task.Awake() >= next {
			started := task.Awake()
			if j.Problem == "" {
				if j.h == nil {
					status.Enter("认领窗格")
					j.claim()
				}
				if j.h != nil && !task.Orphaned() {
					var why string
					if slices.Contains(j.Held, "startup") {
						why = j.StartupLine
					}
					status.AnswerBeforePoll(j.readiness(proc.Answer{Ready: true, Phase: why}), schedule.readyWait())
					schedule.afterReady()
					status.Enter("轮询")
					j.tick()
				}
			} else if !j.Cleanup {
				if len(j.BadFiles) > 0 {
					j.look("坏文件", j.checkBadFiles)
				}
				// 停着时也要发现第二次更换，旧的“继续”不能批准一份没看过的记录。
				if j.Stuck && j.broken != nil && j.broken.Path == j.herePath() {
					j.look("对话记录", func() { j.readTranscriptTo(j.currentView(), j.broken.Path, j.broken.Offset) })
				}
			}
			next = schedule.afterPoll(j, j.afterHostScan(started, task.Awake(), j.nextLook()))
		}
		// 等信箱时已能收件。open 可以报告进度，find 仍要等认领的答复。
		why := cmp.Or(mailDisplay(j.State, j.Mailbox), j.Problem)
		if why == "" && slices.Contains(j.Held, "startup") {
			why = j.StartupLine
		}
		waiting := j.issues[mailSource].reason
		if waiting != "" {
			why = waiting
		}
		ready := j.h != nil || why != ""
		if !ready {
			why = cmp.Or(j.Warning, "等待认领窗格")
		} else if status.Recovered == 0 {
			status.Recover()
		}
		status.Answer(j.readiness(proc.Answer{Ready: ready, Mailbox: j.Mailbox != "" || waiting != "", Waiting: waiting != "", Phase: why, Cleanup: j.Cleanup}), 15*time.Millisecond)
	}
}

// A missing pane can require enumerating every Rex session. When already
// waiting for a human, give the inbox at least the cost of one such scan,
// capped at the normal one-second poll. Commands and probes keep running.
func (j *runner) afterHostScan(started, now, next int64) int64 {
	if j.h != nil && j.h.Mode == "rex" && j.Gate.Paused && j.Reopen == "" && j.job == nil &&
		(slices.Contains(j.Held, "plan") || slices.Contains(j.Held, "dev")) {
		return max(next, now+min(now-started, 1000))
	}
	return next
}

func (j *runner) nextLook() int64 {
	delay := task.PollWait().Milliseconds()
	if j.failed > 0 {
		delay = max(delay, 1000)
	}
	return task.Awake() + delay
}

func (j *runner) claim() {
	err := task.Try(func() { j.claimFor(j.Reopen) })
	j.result("认领窗格", err)
	j.refresh()
}

func (j *runner) claimFor(retry string) {
	var block string
	if j.status != nil {
		block = j.status.Parent.Block
	}
	h, err := host.ClaimFor(retry, block)
	task.Check(err)
	j.h = h
	// 收件早于认领。先收到的继续或找回也确认了上一次的提醒。
	if j.noticeSeen {
		j.clearNotice()
	}
}

func (j *runner) publish() {
	if j.mailOp == "" && !j.Stopped && !j.Gate.Done {
		j.bindMailbox()
	}
	if !j.Stopped && !j.Gate.Done && j.Mailbox == "" && j.mailOp != "stop" && len(j.Mail) != 0 && j.issues[mailSource].count == 0 {
		j.mail("复核", nil)
	}
	syncHookProblem(j.State)
	j.Unread = j.computeUnread()
	j.writeState()
	j.draw()
}

func (j *runner) input(paths []string) {
	defer j.chatBatch()()
	j.requestWait = ""
	for p := range j.issues {
		if strings.HasPrefix(p, task.Dir+"in/") && !slices.Contains(paths, p) {
			j.result(p, nil)
		}
	}
	var immediate, timeline, pages []inboxItem
	hookBlocked := false
	for _, p := range paths {
		if task.Orphaned() {
			return
		}
		if j.issues[p].count > 0 && task.Awake() < j.nextRetry {
			if j.issues[p].hook {
				hookBlocked = true
			}
			continue
		}
		var m task.Message
		err := task.Try(func() {
			if !task.Read(p, &m) {
				p = ""
			}
		})
		if err != nil {
			j.result(p, err)
			continue
		}
		if p == "" {
			continue
		}
		if j.Mailbox != "" && (m.Op != "stop" || m.Launch != 0) && task.CheckInstance(false) != nil {
			continue
		}
		it := inboxItem{path: p, msg: m, moment: task.Moment{Boot: m.Boot, Born: m.Born}}
		switch {
		case m.Launch != 0:
			timeline = append(timeline, it)
		case isImmediateOp(m.Op):
			immediate = append(immediate, it)
		case isPageOp(m.Op):
			pages = append(pages, it)
		default:
			timeline = append(timeline, it)
		}
	}
	sortItems := func(list []inboxItem) {
		slices.SortStableFunc(list, func(a, b inboxItem) int {
			if c := compareMoment(a.moment, b.moment, j.Boots); c != 0 {
				return c
			}
			return cmp.Compare(filepath.Base(a.path), filepath.Base(b.path))
		})
	}
	for _, it := range immediate {
		if task.Orphaned() {
			return
		}
		j.result(it.path, task.Try(func() { j.receiveCtl(it) }))
		if j.retire {
			return
		}
	}
	j.hookHeld = hookBlocked
	if len(timeline) > 0 {
		sortItems(timeline)
		j.blind = false
		hasHooks := slices.ContainsFunc(timeline, func(it inboxItem) bool { return it.msg.Launch != 0 && it.msg.Op != "plan" })
		if hasHooks && !j.Stopped && j.mailBlind() {
			// 查不出文件身份时，钩子和排在它后面的变更都先留着，不插队。
			j.blind = true
			j.hookHeld = true
			return
		}
		for i, it := range timeline {
			if task.Orphaned() {
				return
			}
			if it.msg.Launch != 0 {
				if hookBlocked && it.msg.Op != "plan" {
					continue
				}
				incomplete := false
				err := task.Try(func() {
					if !j.Stopped {
						incomplete = !j.receiveHookItem(it, timeline[i:])
					}
					if !incomplete {
						if j.pendingPath != nil && j.pendingPath.hook == strings.TrimSuffix(filepath.Base(it.path), ".json") {
							j.pendingPath = nil
						}
						task.Remove(it.path)
						paceAfterSubmit(it.msg.Op)
					}
				})
				j.result(it.path, err)
				if it.msg.Op != "plan" && (err != nil || incomplete) {
					hookBlocked = true
					if err != nil && !errors.Is(err, context.Canceled) {
						if r, ok := j.issues[it.path]; ok {
							r.hook = true
							j.issues[it.path] = r
						}
					}
				}
				continue
			}
			if it.msg.Born == 0 || it.msg.Boot == "" {
				j.result(it.path, task.Try(func() {
					task.Reply(it.path, "缺少出生时刻或开机编号，请再按一次")
				}))
				continue
			}
			// 办人按的键之前先把当前记录读到下一条提到它的消息所见的长度。
			if !j.Stopped && !j.blind && !hookBlocked && j.Mailbox == "" && !(j.Stuck && it.msg.Op == "resume") {
				j.look("对话记录", func() {
					j.readTranscriptTo(j.currentView(), j.herePath(), j.uptoOffset(timeline[i+1:]))
				})
			}
			launch := j.Gate.Launch
			j.result(it.path, task.Try(func() { j.receiveCtl(it) }))
			if j.retire {
				return
			}
			if j.Gate.Launch != launch {
				// 换启动号以后，同一批后面的旧客户端消息留待 ours 过滤。
				continue
			}
		}
		if !j.Stopped && !j.blind && !hookBlocked && j.Mailbox == "" && !j.Isolated {
			j.look("对话记录", func() { j.transcript(j.currentView()) })
		}
	}
	j.hookHeld = hookBlocked
	if j.hookHeld && j.requestWait == "" {
		j.requestWait = "等待前面的钩子处理"
	}
	if j.Just && !j.Stopped {
		j.record("session.step", facts{
			Session: &sessionStepData{
				Event: sessionEvent{Kind: "look"},
				Obs:   sessionObs{Gen: j.Seats["dev"].Gen, Launch: j.Gate.Launch, Now: nowMoment()},
			},
		})
	}
	if len(pages) > 0 {
		sortItems(pages)
		j.servePages(pages)
	}
}

func (j *runner) receive(p string) {
	j.input([]string{p})
}

func (j *runner) receiveCtl(it inboxItem) {
	p, m := it.path, it.msg
	replied, err := task.Replied(p)
	task.Check(err)
	if replied {
		return
	}
	if m.Op != "stop" && m.Op != "retire" && m.Op != "find" && m.Op != "release" && (m.Born == 0 || m.Boot == "") {
		task.Reply(p, "缺少出生时刻或开机编号，请再按一次")
		return
	}
	if m.Op == "find" && len(m.Args) == 0 && m.NoteOnly {
		if !j.Stopped && !j.SeenRetry(filepath.Base(p)) {
			j.record("user.retry", facts{ID: filepath.Base(p), Dead: j.deadSeats()})
		}
		task.Remove(p)
		return
	}
	var reply string
	var decided bool
	if j.Stopped && m.Op != "stop" {
		reply, decided = proc.Stopped, true
		if j.Cleanup {
			reply = proc.StopFailure("停止收尾", j.Problem)
		} else if !j.StopComplete {
			reply = "任务正在停止"
		}
	} else if m.Op == "find" && len(m.Args) == 0 {
		if !j.SeenRetry(filepath.Base(p)) {
			j.record("user.retry", facts{ID: filepath.Base(p), Dead: j.deadSeats()})
		}
		reply, decided = j.find()
	} else {
		reply, decided = j.decide(filepath.Base(p), m)
	}
	if j.lockTimeout != "" {
		task.Reply(p, task.ControlReply{Waiting: j.lockTimeout})
		j.lockTimeout = ""
		return
	}
	if decided {
		if m.Op == "stop" && reply == "" {
			if j.Cleanup {
				reply = proc.StopFailure("停止收尾", j.Problem)
				if j.status != nil { // 父进程先记下这一回的失败再答。
					return
				}
			} else if j.stopping {
				// 停止已经收下，清理被交接打断。原件留给接手的裁判收完再答。
				return
			}
		}
		if m.Op == "resume" && j.Mailbox != "" {
			reply = strings.Replace(reply, noMailbox, noMailbox+"："+mailDisplay(j.State, j.Mailbox), 1)
		}
		task.Reply(p, reply)
	}
}

func (j *runner) receiveHook(m task.Message) {
	t := j.currentView()
	j.transcript(t)
	j.receiveHookItem(inboxItem{path: task.Dir + "in/" + task.Token() + ".json", msg: m, moment: task.Moment{Boot: m.Boot, Born: m.Born}}, nil)
}

func (j *runner) receiveHookItem(it inboxItem, remaining []inboxItem) bool {
	defer j.chatBatch()()
	m := it.msg
	id := strings.TrimSuffix(filepath.Base(it.path), ".json")
	task.PausedPoll = j.Gate.Paused
	defer func() { task.PausedPoll = false }()
	role, launch := "dev", j.Gate.Launch
	if m.Op == "plan" || m.Op == "meter" && m.PlanEvent == "plan" {
		role, launch = "plan", 1
	}
	r := proc.Record{PID: m.HookPID, Born: m.HookBorn, SeatGen: m.SeatGen}
	lack := hookLack(m)
	mailOff := j.Mailbox != ""
	current := func() bool {
		if m.Launch != launch {
			return false
		}
		client := j.seat(role, launch)
		if !client.SeatGen.Matches(m.SeatGen) && !j.Seats[role].Gen.Matches(m.SeatGen) {
			return false
		}
		// 客户端活着时核对进程号；已经退出时照样收完它留下的最后一条消息。
		return !client.Alive() || m.PID == client.PID
	}
	if !current() {
		return true
	}
	if m.Op == "meter" {
		sid, door := j.Thread, task.Config.Writer().Door
		if role == "plan" {
			sid, door = j.PlanThread, task.Config.Planner().Door
		}
		if m.Sample != nil && m.Sample.Door == door && m.Session != "" && (m.Session == sid || sid == "") {
			j.record("provider.meter", facts{Sample: m.Sample, ID: role, Moment: &it.moment})
		}
		return true
	}
	if role == "plan" {
		// 规划只报会话号，不参与开发信箱的验信和交付。
		j.record("hook.plan", facts{Message: &m})
		return true
	}
	if j.Handled[id] {
		return true
	}
	hookAlive := m.Op != "start" || lack != "" || r.Alive()
	size := int64(0)
	if m.ChatSize != nil {
		size = *m.ChatSize
	}
	born := task.Moment{Boot: m.Boot, Born: m.Born}
	here := j.herePath()
	// 信箱不可用时也收钩子记进最后一道关的账，只是不查 mail/、不验信、不收回执。
	hasPend := false
	if !mailOff {
		hasPend = j.hasPendingRequest()
	}
	ev := sessionEvent{
		Kind: "hook", ID: id, Op: m.Op, SID: m.Session, Turn: m.Turn, Path: m.Path,
		Source: m.Source, Lack: lack, ErrVal: m.Error, ChatSize: m.ChatSize,
		HookAlive: hookAlive, Provisional: m.Provisional, Quota: m.Error == "quota", Born: born,
		SeatGen: m.SeatGen, Launch: m.Launch,
	}
	if lack != "" {
		ev.Reminder = badHookReminder(m.Op, lack, m.Error, m.Session)
	} else if m.Op == "start" && !mailOff {
		ev.Knock = j.matchKnockByPrompt(m.Prompt)
	}
	curV := j.currentView()
	obs := sessionObs{
		Gen: j.Seats["dev"].Gen, Launch: launch,
		QuietMS: task.QuietWait().Milliseconds(), GraceMS: task.GraceWait().Milliseconds(),
		Now: nowMoment(), PendingRequest: hasPend,
		HasDisk: !mailOff && curV.Code != "", Disk: curV,
	}
	// 1) 一进来：坏钩子也先读它起来以前写下的行（PreLines），避免坏停下先办、行后读。
	upto := j.uptoOffset(remaining)
	var preNext, pathNext *task.Cursor
	chatCur := func(path string) task.Cursor {
		if pathNext != nil && path == pathNext.Path {
			return *pathNext
		}
		if preNext != nil && path == preNext.Path {
			return *preNext
		}
		return j.Chats[path]
	}
	if here != "" && !j.Isolated {
		cur := j.Chats[here]
		cur.Path = here
		lines, next, changed, exists, _, more := j.scanChat(here, cur, upto, false)
		if changed {
			// 记录读不通，活着的开始和停下仍是客户端的独立凭据。不能把钩子留在坏记录后面。
			j.result("对话记录", &badLine{Path: here, ResetGen: j.Seats["dev"].Gen, Offset: cur.Offset, Found: j.scan.found})
			obs.Verifying = true
		}
		if more && j.scan.warning != "" {
			obs.Verifying = true
		}
		if more && !obs.Verifying {
			if len(lines) > 0 || next != cur {
				j.applyChatLines(curV, here, lines, next, j.Seats["dev"].Gen)
			}
			j.requestWait = chatWaitText
			return false
		}
		if exists {
			ev.PreLines = lines
			next.Gen = j.Seats["dev"].Gen
			if next != cur {
				preNext = &next
				ev.PreCursor = &next
			}
		}
	}
	if lack == "" {
		edge := j.Base
		if j.First && j.Prior != nil {
			edge = *j.Prior
		}
		if !obs.Verifying && j.First && m.Op == "start" && m.Session == j.Thread && m.Path == here &&
			(compareMoment(born, j.Base, j.Boots) >= 0 || compareMoment(born, edge, j.Boots) > 0) {
			curOff := j.Chats[m.Path].Offset
			if j.allowBack(&obs, max(curOff, size)) {
				own, dim := ownLinesBack(m.Path, m.Turn, curOff, max(curOff, size), j.matchKnockByPrompt)
				ev.PreOwn = own
				ev.Dim = ev.Dim || dim
			}
		}
		// Verifying describes the file used by the hook. A damaged or
		// unfinished prefix on the old path must not suppress readable
		// rows on the new one. Keep the read hold and shared byte budget.
		if m.Path != here {
			obs.Verifying = false
		}
		// 2) 同会话换了一份记录。
		if m.Session == j.Thread && m.Path != "" && m.Path != here && compareMoment(born, j.PathAt, j.Boots) > 0 && !(m.Op == "session" && m.Source == "resume") {
			cur, existed := j.Chats[m.Path]
			cur.Path = m.Path
			if !existed && j.First {
				cur.Offset = size
				if m.Op == "start" && j.allowBack(&obs, size) {
					own, dim := ownLinesBack(m.Path, m.Turn, size, size, j.matchKnockByPrompt)
					ev.PathOwn = own
					ev.Dim = ev.Dim || dim
				}
			}
			pr := j.pendingPath
			if pr == nil || pr.hook != id || pr.path != m.Path || pr.start != cur {
				pr = &pathRead{hook: id, path: m.Path, start: cur, cur: cur}
			}
			lines, next, changed, exists, _, more := j.scanChat(m.Path, pr.cur, size, false)
			if more && j.scan.warning != "" {
				obs.Verifying = true
			}
			if changed || !exists || obs.Verifying {
				j.pendingPath = nil
			} else {
				pr.lines = append(pr.lines, lines...)
				pr.cur = next
				if more {
					j.pendingPath = pr
					j.requestWait = chatWaitText
					return false
				}
				j.pendingPath = nil
				ev.PathLines = pr.lines
				next.Gen = j.Seats["dev"].Gen
				if next != cur {
					pathNext = &next
					ev.PathCursor = &next
				}
			}
		}
		// 3) 换会话，或同会话 resume。
		sameResume := m.Session == j.Thread && m.Path != "" && compareMoment(born, j.PathAt, j.Boots) > 0 && m.Op == "session" && m.Source == "resume" &&
			(m.Path != here || !(j.Turn != "" && j.TurnBorn != nil))
		diffSID := m.Op != "stop" && m.Session != j.Thread
		if sameResume || diffSID {
			startLen := size
			if m.Source == "startup" || m.Source == "clear" {
				startLen = 0
			}
			cur := chatCur(m.Path)
			cur.Path = m.Path
			seen := cur.Offset
			if seen > 0 && m.Path != here {
				_, _, changed, _, _, more := j.scanChat(m.Path, cur, seen, false)
				if changed || more {
					obs.Verifying = true
				}
			}
			if !obs.Verifying && m.Source != "startup" && m.Source != "clear" && m.Source != "compact" && seen > startLen && j.allowBack(&obs, seen-startLen) {
				obs.RewatchLines, obs.LowCutShort = rewatchChat(m.Path, startLen, seen, j.matchKnockByPrompt)
			}
			if m.Op == "start" && j.allowBack(&obs, max(seen, startLen)) {
				endOff := max(seen, startLen)
				own, dim := ownLinesBack(m.Path, m.Turn, endOff, endOff, j.matchKnockByPrompt)
				ev.SwitchOwn = own
				ev.Dim = ev.Dim || dim
			}
			if startLen > cur.Offset {
				cur = task.Cursor{Path: m.Path, Offset: startLen}
			}
			if !obs.Verifying {
				lines, next, changed, exists, _, more := j.scanChat(m.Path, cur, size, false)
				if !changed && exists && !more {
					ev.SwitchLines = lines
					next.Gen = j.Seats["dev"].Gen
					if next != cur {
						ev.SwitchCursor = &next
					}
				} else if changed || more {
					obs.Verifying = true
				}
			}
		}
		// compact 尾行（压缩凭据）。
		if !obs.Verifying && m.Op == "session" && m.Source == "compact" && m.Path != "" {
			endOff := size
			if m.Session == j.Thread && chatCur(m.Path).Offset > 0 {
				endOff = chatCur(m.Path).Offset
			}
			if j.allowBack(&obs, endOff) {
				tk, tt, tp, dim, knownLast := compactTail(m.Path, endOff)
				ev.TailKind, ev.TailTurn, ev.TailPos = tk, tt, tp
				ev.Dim = ev.Dim || dim
				ev.KnownLast = knownLast
			}
		}
		if m.Op == "stop" && m.Session != j.Thread {
			if _, seen := j.Paths[m.Session]; !seen || compareMoment(born, j.Base, j.Boots) >= 0 {
				ev.Reminder = badHookReminder("stop", "没见过的轮号 "+m.Turn, m.Error, m.Session)
			}
		}
	}
	t := curV
	closing := false
	if lack == "" && !mailOff && current() {
		closing = j.Turn != "" && ((m.Op == "stop" && j.sameTurn(m.SeatGen, m.Turn)) ||
			(m.Op == "start" && m.Turn != j.Turn) ||
			(m.Op != "stop" && m.Session != j.Thread) ||
			(m.Op == "session" && m.Source != "compact" && m.Session == j.Thread))
		opening := m.Op == "start" && j.Turn == "" &&
			!j.Turns[turnKey(m.SeatGen, m.Turn, cmp.Or(m.Session, j.Thread))] &&
			j.Gate.Letter != nil && j.Gate.Letter.Launch == launch && j.Gate.Letter.State != "done" && j.Gate.Letter.State != "void"
		if closing || opening {
			t = j.tree()
			obs.HasDisk, obs.Disk = true, t
			// Only a matching, synchronous stop still waiting *after*
			// sampling disk orders these edits before the next turn.
			ev.StopBarrier = closing && m.Op == "stop" && !m.Provisional && r.Alive()
		}
	}
	d := facts{Code: t.Code, Table: t.Table}
	if !mailOff {
		if m.Op == "stop" || j.Turn != "" {
			// 一轮没结不看回执；停下或新轮/换会话顶掉旧轮时看回执，不解码可能写了一半的问题/申诉。
			if l := j.Gate.Letter; (m.Op == "stop" || closing) && l != nil && l.State != "done" && l.State != "void" {
				j.withMail(func() {
					if task.Receipt(l.ID) {
						d.Receipt = l.ID
					}
				})
			}
		} else {
			_ = task.Try(func() { d = j.observe(t) })
		}
	}
	d.Message = &m
	d.Session = &sessionStepData{Event: ev, Obs: obs}
	if !current() {
		return true
	}
	if lack == "" && (j.Opening || (m.Op == "stop" && j.sameTurn(m.SeatGen, m.Turn))) {
		j.blocking = r
	}
	kind := "hook." + m.Op
	if lack != "" {
		kind = "hook.bad"
		d.ID = id
		d.Problem = lack
	}
	j.record(kind, d)
	return true
}

// A read-only inquiry has no writable checkout. Never wait for Git or
// a developer session to validate a delivery action it cannot accept.
func (j *runner) unavailablePage() string {
	switch {
	case task.Config.Inquiry != nil:
		return "未收下，只读调查或评审没有代码交付页"
	case j.Planning():
		return "正在修订约定，旧交付页无效"
	case !j.Gate.Done && j.Finished():
		return "未收下，这项交付已结束"
	}
	return ""
}

func (j *runner) servePages(pages []inboxItem) {
	if j.Stopped || j.Gate.Done || j.unavailablePage() != "" {
		for _, it := range pages {
			j.result(it.path, task.Try(func() { j.receiveCtl(it) }))
		}
		return
	}
	var valid []inboxItem
	for _, it := range pages {
		replied, err := task.Replied(it.path)
		if err != nil {
			j.result(it.path, err)
			continue
		}
		if replied {
			continue
		}
		if it.msg.Born == 0 || it.msg.Boot == "" {
			j.result(it.path, task.Try(func() {
				task.Reply(it.path, "缺少出生时刻或开机编号，请再按一次")
			}))
			continue
		}
		valid = append(valid, it)
	}
	if len(valid) == 0 {
		return
	}
	var lastNonAck *inboxItem
	for i := range valid {
		if valid[i].msg.Op != "ack" {
			lastNonAck = &valid[i]
		}
	}
	if lastNonAck != nil && compareMoment(lastNonAck.moment, j.PageAt, j.Boots) < 0 {
		// 后按的早就答过了：先按的晚到不办。
		kept := valid[:0]
		for _, it := range valid {
			if it.msg.Op != "ack" {
				j.result(it.path, task.Try(func() { task.Reply(it.path, "已经被后按的顶掉了") }))
				continue
			}
			kept = append(kept, it)
		}
		valid = kept
		lastNonAck = nil
	}
	if lastNonAck != nil {
		// 同一页只办最后按的那个合并或返工。
		kept := valid[:0]
		for _, it := range valid {
			if it.msg.Op != "ack" && it.path != lastNonAck.path {
				j.result(it.path, task.Try(func() { task.Reply(it.path, "被后按的顶掉了") }))
				continue
			}
			kept = append(kept, it)
		}
		valid = kept
	}
	if len(valid) == 0 {
		return
	}
	recordPageAt := func() {
		if lastNonAck != nil && compareMoment(lastNonAck.moment, j.PageAt, j.Boots) > 0 {
			j.record("session.step", facts{
				Session: &sessionStepData{
					Event: sessionEvent{Kind: "page.at", Born: lastNonAck.moment},
					Obs:   sessionObs{Gen: j.Seats["dev"].Gen, Launch: j.Gate.Launch, Now: nowMoment()},
				},
			})
		}
	}
	const busyMsg = "交付页暂不可用，开发那一格看着还在忙；" + pageBusyWarning
	answerBusy := func() {
		for _, it := range valid {
			j.result(it.path, task.Try(func() { task.Reply(it.path, busyMsg) }))
		}
	}
	answerNow := func() {
		for _, it := range valid {
			j.result(it.path, task.Try(func() { j.receiveCtl(it) }))
		}
	}
	if j.Mailbox != "" || j.Reopen != "" {
		recordPageAt()
		answerNow()
		return
	}
	if j.blind || (j.hookHeld && !j.Gate.Paused && j.Problem == "") {
		return
	}
	if sessionProjection(j.State) != "idle" {
		recordPageAt()
		answerBusy()
		return
	}
	if j.Gate.Paused || j.Problem != "" {
		recordPageAt()
		answerNow()
		return
	}
	if why := j.pageWait(); why != "" {
		j.requestWait = why
		return
	}
	if j.h.Unsettled() {
		j.requestWait = "等待确认开关窗格的结果"
		return
	}
	recordPageAt()
	// 先重读记录，再重看盘上代码。
	verify := j.verifyChat
	if len(j.Unheard) > 0 || j.TailPending {
		verify = func() { j.transcript(j.currentView()) }
	}
	if err := task.Try(verify); err != nil {
		if errors.Is(err, context.Canceled) {
			j.requestWait = cmp.Or(j.scan.warning, chatWaitText)
		} else {
			j.result("对话记录", err)
			j.requestWait = "等待对话记录：" + err.Error()
		}
		return
	}
	if sessionProjection(j.State) != "idle" {
		answerBusy()
		return
	}
	if j.Gate.Paused || j.Problem != "" {
		answerNow()
		return
	}
	quiet := lastLacks(&j.LastGate, task.Awake(), task.QuietWait().Milliseconds()) != "安静"
	blocked, needAsk, _ := heldBack(j.State, quiet)
	if blocked && !needAsk {
		// 只差安静或有没着落的一轮：留在收件夹，下一眼自己办。
		return
	}
	if needAsk {
		j.record("session.step", facts{
			Session: &sessionStepData{
				Event: sessionEvent{Kind: "ask"},
				Obs:   sessionObs{Gen: j.Seats["dev"].Gen, Launch: j.Gate.Launch, Now: nowMoment(), QuietMS: task.QuietWait().Milliseconds(), Quiet: &quiet},
			},
		})
		msg := hookAskText(j.State)
		for _, it := range valid {
			j.result(it.path, task.Try(func() { task.Reply(it.path, msg) }))
		}
		return
	}
	for _, it := range valid {
		var left []string
		if it.msg.Op == "merge" {
			left = j.computeUnread()
		}
		j.result(it.path, task.Try(func() { j.receiveCtl(it) }))
		if it.msg.Op == "merge" && j.Gate.Done {
			for _, f := range left {
				j.record("unread", facts{Unread: f})
			}
		}
	}
}

func (j *runner) clearNotice() {
	j.noticeSeen = j.h == nil
	if j.h != nil && j.h.Notice != "" {
		j.h.Notice = ""
		j.h.Save()
		j.refresh()
	}
}

func (j *runner) find() (string, bool) {
	if !j.Cleanup {
		if err := j.sweepQueries(time.Now().Add(proc.ExitWait)); err != nil {
			j.report("jobs", err)
			return "找回未能收完进程：" + err.Error(), true
		}
	}
	if j.Gate.Done {
		return "", true
	}
	j.clearNotice()
	// 首轮轮询也可能崩。等恢复记录落盘再答复，不把找回记成业务指令。
	var f proc.Failure
	if task.Read(task.Dir+"failure.json", &f) && f.At != 0 && f.Recovered == 0 && j.Problem == "" {
		j.requestWait = "等待裁判恢复"
		return "", false
	}
	if j.Cleanup {
		j.retryCleanup()
		if task.Orphaned() {
			return "", false
		}
		if j.Cleanup {
			return "找回未能收完进程：" + j.Problem, true
		}
	}
	// 重启时收妥和原地重试一样。不能解除此前就有的检查暂停，
	// 也不能把只读到一部分登记当成收妥。
	if j.cleanupJobs && !j.Stopped && j.Failures < 2 && !slices.Contains(j.Held, "read") && !task.Orphaned() {
		j.record("resume", facts{ID: "jobs"})
	}
	if j.badReceipt != "" || j.issues["认领窗格"].receipt != "" ||
		j.issues["开窗回执"].receipt != "" || j.issues["轮询"].receipt != "" {
		if err := j.retryReceipts(); err != nil {
			if errors.Is(err, context.Canceled) {
				return "", false
			}
			if j.Problem == "" && j.Mailbox == "" {
				task.Check(err)
			}
			return "找回未能确认：" + err.Error(), true
		}
	}
	switch j.mail("find", nil) {
	case "等":
		return "", false
	case "搬停":
		return "", true
	}
	if j.Mailbox != "" {
		return "找回后信箱仍不可用：" + mailDisplay(j.State, j.Mailbox), true
	}
	if j.Problem != "" {
		return "找回后仍需处理：" + j.Problem, true
	}
	if why := j.seatIssue(); why != "" {
		j.requestWait = "等待核对座位：" + why
		return "", false
	}
	if why := j.pageWait(); why != "" {
		j.requestWait = why
		return "", false
	}
	return "", true
}

func (j *runner) retryReceipts() error {
	return task.Try(func() {
		if j.h == nil {
			j.claimFor("find")
		} else {
			task.Check(j.h.Reconcile(time.Now().Add(2*time.Second), "find"))
		}
		j.record("receipt.retry", facts{})
		j.refresh()
	})
}

func (j *runner) seatIssue() string {
	if slices.Contains(j.Held, "seat") {
		for _, role := range []string{"dev", "plan"} {
			if r, ok := j.issues["清理座位 "+role]; ok {
				return r.reason
			}
		}
	}
	return ""
}

func (j *runner) retryCleanup() {
	j.record("cleanup.retry", facts{})
	j.recoverGroups()
}

// 继续会解除暂停。先核实上次没办完的清理和信箱，失败时保留原来的暂停原因。
func (j *runner) prepareResume(d *facts) bool {
	j.clearNotice()
	at := keyMoment(*d.Message)
	if slices.Contains(j.Held, "read") && canLiftHold(j.State, "read", at) && !j.Cleanup && j.job == nil {
		// 上次清扫可能只读到部分登记。收妥以前不能解除暂停，也不能开启新的工作。
		if issue := j.recoverGroups(); issue != "" {
			d.Refusal = "继续未能核对进程：" + issue
			return true
		}
	}
	if j.Cleanup && canLiftHold(j.State, "jobs", at) && canLiftHold(j.State, "seat", at) {
		j.retryCleanup()
	} else if !j.Cleanup && j.Problem != "" && j.Mailbox == "" && slices.Contains(j.Held, "seat") && canLiftHold(j.State, "seat", at) {
		j.sweepRoles(false, time.Now().Add(proc.ExitWait))
	}
	if task.Orphaned() {
		return false
	}
	// 清组和等锁期间归属可能改变，不能沿用暂停前的认领结果。
	if j.mail("resume", nil) == "等" {
		return false
	}
	if j.Mailbox != "" {
		d.Refusal = noMailbox
	}
	if j.Cleanup {
		d.Refusal = strings.TrimSpace(d.Refusal + "\n继续未能收完进程：" + j.Problem)
	}
	if d.Refusal != "" {
		return true
	}
	if why := j.seatIssue(); why != "" {
		if j.Problem != "" {
			d.Refusal = "继续未能核对座位：" + why
			return true
		}
		j.requestWait = "等待核对座位：" + why
		return false
	}
	if b := j.broken; b != nil && b.ResetGen != "" {
		if !canLiftHold(j.State, "read", at) {
			d.Refusal = "继续按在发现对话记录变化之前，请重新确认"
			return true
		}
		// 停着时可以换会话。旧记录留到回去时再核，不能把它的末尾移到当前记录上。
		if b.Path != j.herePath() {
			return true
		}
		replacement, changed, exists, ready := j.replacement(b.Path)
		if !ready {
			return false
		}
		size := replacement.Offset
		if changed || !exists {
			if b.Found != "" && j.scan.found != b.Found {
				next := *b
				next.Found = j.scan.found
				m := nowMoment()
				j.record("unreadable", facts{ID: next.Error(), Broken: &next, Moment: &m})
				d.Refusal = "对话记录又有变化，请重新确认"
				return true
			}
			d.Problem = fmt.Sprintf("%s 内容已变，放弃原位置 %d，从末尾 %d 接着读", b.Path, b.Offset, size)
			d.Session = &sessionStepData{Obs: sessionObs{Gen: j.Seats["dev"].Gen, Launch: j.Gate.Launch, ChatChanged: true, ChatExists: exists, ChatSize: size, ChatDigest: replacement.Digest, Now: nowMoment()}}
		}
	} else if b != nil {
		d.Problem = fmt.Sprintf("跳过 %s 第 %d 行，原文见读取失败记录", j.broken.Path, j.broken.Number)
	}
	return true
}

func (j *runner) prepareReopen(role string, d *facts) bool {
	pending := j.badReceipt == role || j.issues["认领窗格"].receipt == role
	if j.h != nil {
		pending = j.h.Panes[role].Unsettled()
	}
	if !j.Stopped && !j.Gate.Done && j.Mailbox == "" && j.Problem == "" {
		// Reopen 只放得下一格，不能让后来的请求盖掉已经答应的那一格。
		if j.Reopen != "" && j.Reopen != role {
			j.requestWait = "等待重开 " + j.Reopen
			return false
		}
		if why := j.paneWait(); !pending && why != "" {
			j.requestWait = why
			return false
		}
	} else if j.Reopen != "" && j.Reopen != role {
		d.Refusal = "尚未完成重开 " + j.Reopen
	}
	if !pending && !slices.Contains(j.Held, role) {
		d.Refusal = "未收下，要重开的窗格不对"
	}
	return true
}

func (j *runner) decide(name string, m task.Message) (string, bool) {
	// 决定落盘后，写答复和删原件之间也可能断线。重收时只补答复。
	if why, decided := j.Decisions[name]; decided {
		return why, true
	}
	if m.View != "" && !j.matchesView(m) && !(m.Op == "merge" && deliveryPage(j.State) && j.Delivery.Request == name) {
		j.record("ctl."+m.Op, facts{ID: name, Message: &m, Refusal: "这一版已经变了"})
		return j.Decisions[name], true
	}
	if m.Op == "merge" && task.Config.Order != "" && !j.Stopped && !j.Gate.Done {
		if err := j.recoverDelivery(); err != nil {
			j.requestWait = err.Error()
			return "", false
		}
		if reply, ok := j.Decisions[name]; ok {
			return reply, true
		}
		if j.Stage == "integrate" && deliveryPage(j.State) && !j.Gate.Paused && j.Problem == "" {
			j.requestWait = "正在核对合成版本"
			return "", false
		}
	}
	d := facts{ID: name, Message: &m}
	if j.publishing() && (isPageOp(m.Op) || m.Op == "amend") {
		d.Refusal = "上次远端操作还在核对"
	}
	if d.Refusal == "" && (m.Op == "map-pause" || m.Op == "map-park" || task.Config.Order != "" && (m.Op == "merge" || m.Op == "resume" || m.Op == "amend")) {
		if e := j.checkParent(&d); e != nil {
			d.Refusal = planReason(e)
		}
	}
	if studyOp(m.Op) && d.Refusal == "" {
		p, e := j.studyControl(m)
		if e != nil {
			d.Refusal = planReason(e)
		} else {
			d.Study = p
		}
	}
	if m.Op == "switch" && d.Refusal == "" {
		if e := j.prepareSwitch(&d); e != nil {
			d.Refusal = "换家版本或客户端已经不可用"
		}
	}
	if m.Op == "amend" && d.Refusal == "" {
		if err := j.prepareAmend(&d); err != nil {
			d.Refusal = planReason(err)
		}
	}
	if isPageOp(m.Op) && d.Refusal == "" {
		d.Refusal = j.unavailablePage()
	}
	if m.Op == "answer" && task.Config.Order != "" {
		j.prepareAnswer(&d)
	}
	if planningOp(m.Op) {
		p, err := j.planControl(m)
		if err != nil {
			d.Refusal = planReason(err)
		} else {
			d.Plan = p
		}
	}
	if m.Op == "retire" {
		switch {
		case j.status == nil || !j.status.Gen.Matches(m.JudgeGen):
			d.Refusal = "退场请求不属于这一代裁判"
		case m.Sender.PID <= 1 || !m.Sender.Alive():
			d.Refusal = "找回进程已退出，保留当前裁判"
		case j.status.Parent.Block != "" && j.h != nil && j.h.Mode != "none":
			if err := task.Try(func() {
				if j.h.HasBlock(j.status.Parent.Block) {
					d.Refusal = runRestored
				}
			}); err != nil {
				d.Refusal = "未能确认飞轮那一格已关：" + err.Error()
			}
			if !m.Sender.Alive() {
				d.Refusal = "找回进程已退出，保留当前裁判"
			}
		}
	}
	if m.Op == "resume" && !j.Stopped && !j.Gate.Done && d.MapPause == "" && d.Refusal == "" {
		if slices.Contains(j.Held, "origin") {
			if e := flow.CheckOrigin(task.Home, task.Config.FromReport); e != nil {
				d.Refusal = e.Error()
			} else {
				d.OriginChecked = true
			}
		}
		if !j.prepareResume(&d) {
			return "", false
		}
		if d.Refusal == "" {
			d.Dead = j.deadSeats()
		}
	}
	if !j.Gate.Done && m.Op == "reopen" && len(m.Args) == 1 && !j.prepareReopen(m.Args[0], &d) {
		return "", false
	}
	if !j.Gate.Done && isPageOp(m.Op) && j.oversize != "" {
		d.Refusal = j.oversize
	} else if !j.Gate.Done && isPageOp(m.Op) && d.Refusal == "" {
		ready, wait := j.checkPage(&d)
		if wait != "" {
			j.requestWait = wait
			return "", false
		}
		if !ready && d.Refusal == "" {
			d.Refusal = "交付页暂不可用，会话未空闲或窗格未就绪"
		}
	}
	if publishOp(m.Op) && d.Refusal == "" {
		if err := j.publicIntent(&d); err != nil {
			d.Refusal = err.Error()
		}
	}
	if m.Op == "merge" && task.Config.Order != "" && !j.Gate.Done && d.Refusal == "" {
		wait, err := j.mergeApproved(&d)
		if wait {
			if err != nil {
				j.requestWait = err.Error()
			}
			return "", false
		}
		if err != nil {
			d.Refusal = err.Error()
		}
	}
	if task.Orphaned() {
		return "", false
	}
	stopped := j.Stopped
	j.record("ctl."+m.Op, d)
	if publishOp(m.Op) && j.Decisions[name] == "" && j.publishing() && j.Public.Request == name {
		j.startPublic()
	}
	if (j.retire || j.Stopped) && j.status != nil {
		j.status.Leaving()
	}
	if !stopped && j.Stopped {
		j.recoverGroups()
	} else if j.retire || j.Gate.Paused || j.Gate.Quota {
		j.cancel()
	}
	if j.publishing() && (j.Stopped || j.Gate.Paused || j.Gate.Quota || j.retire) {
		j.finishPublic()
	}
	return j.Decisions[name], true
}

func (j *runner) tree() task.Snapshot {
	defer func() {
		if e := recover(); e != nil {
			j.cache = task.Cache{}
			if cause, ok := e.(error); ok {
				task.Check(cause)
			}
			task.Check(fmt.Errorf("读取工作树：%v", e))
		}
	}()
	return j.cache.Tree()
}

func (j *runner) snapshot() (t task.Snapshot) {
	j.result("取版本", task.Try(func() { t = j.tree() }))
	return t
}

func (j *runner) paneWait() string {
	if j.WaitingLock != "" {
		return "等待锁 " + j.WaitingLock
	}
	if why := j.issues[mailSource].reason; why != "" {
		return why
	}
	if j.h == nil {
		return "等待认领窗格"
	}
	for _, source := range []string{"开窗回执", "列格"} {
		if r, ok := j.issues[source]; ok {
			return "等待" + source + "：" + r.reason
		}
	}
	return ""
}

func (j *runner) pageWait() string {
	if why := j.paneWait(); why != "" {
		return why
	}
	for _, source := range []string{"对话记录", "取版本"} {
		if r, ok := j.issues[source]; ok {
			return "等待" + source + "：" + r.reason
		}
	}
	return ""
}

func (j *runner) checkPage(d *facts) (ready bool, wait string) {
	if j.Session != "idle" || j.Gate.Paused || j.Gate.Done || j.Stopped ||
		j.Mailbox != "" || j.Problem != "" || j.Reopen != "" {
		return false, ""
	}
	if why := j.pageWait(); why != "" {
		return false, why
	}
	if j.h.Unsettled() {
		return false, "等待确认开关窗格的结果"
	}
	if j.pageError == nil {
		j.pageError = task.Try(func() { ready = j.page(d) })
	}
	if j.pageError != nil {
		if errors.Is(j.pageError, context.Canceled) {
			return false, chatWaitText
		}
		return false, "等待核对交付页：" + j.pageError.Error()
	}
	return ready, ""
}

func (j *runner) page(d *facts) bool {
	j.panes()
	if j.Gate.Paused {
		return false
	}
	// 列格期间编辑器也能改代码。Git 运行期间又可能开始新一轮。
	j.transcript(j.currentView())
	if j.Session != "idle" {
		return false
	}
	t := j.readContent()
	j.verifyChat()
	d.Code, d.Table = t.Code, t.Table
	// 是否放行由 gate.onPage 判断。这里只为版本过期给出具体的拒绝原因。
	if page := j.Gate.Wait; page != nil && page.Kind == "deliver" && *page.Key != j.version(t) {
		d.Refusal = "交付页对应的代码、用例表或约定已变，交付页已失效"
		return false
	}
	if d.Message != nil && d.Message.Op == "merge" && j.Session == "idle" && j.Gate.Wait != nil && j.Gate.Wait.Kind == "deliver" {
		j.pin(t.Code)
	}
	return j.Session == "idle"
}

func (j *runner) panes() map[string]bool {
	s := j.State
	v := j.h.Visible()
	for role, id := range j.h.Blocks {
		if role != s.Reopen && slices.Contains(s.Held, role) == v[id] {
			kind := "hold"
			if v[id] {
				kind = "resume"
			}
			m := nowMoment()
			j.record(kind, facts{ID: role, Moment: &m})
		}
	}
	return v
}

func (j *runner) waitingForLock(r *observation) bool {
	elapsed := time.Since(r.since)
	switch {
	case strings.HasSuffix(r.path, "/receipt.json"):
		// CLI 持锁时还在开关格，至少给它完整的登记等待时间。
		return elapsed < max(task.SeatWait(), task.RexWait())
	case r.path == task.Dir+"host.lock":
		// 叫醒者持锁等 Rex，还会等父进程报到。
		return elapsed < task.RexWait()+task.RunWait()
	}
	for role, seat := range j.Seats {
		if seat.Phase != "starting" || r.path != task.Work(role+".lock") {
			continue
		}
		if seat.Gen.Valid() {
			var starter proc.Record
			err := starter.Load(seat.Gen.Starting())
			if err == nil && starter.Alive() {
				// 等活着的本代起动者放锁，只提醒，不给它攒失败次数。
				r.count = 0
				return true
			}
			if err != nil && !os.IsNotExist(err) {
				r.reason += "，" + err.Error()
			}
		}
		return elapsed < task.SeatWait()
	}
	return false
}

func (j *runner) result(source string, err error) {
	if task.Orphaned() || errors.Is(err, context.Canceled) {
		return
	}
	r := j.issues[source]
	if err == nil {
		if r.since.IsZero() {
			return
		}
		delete(j.issues, source)
	} else {
		if j.issues == nil {
			j.issues = make(map[string]observation)
		}
		var file *os.PathError
		path := ""
		if errors.As(err, &file) {
			path = file.Path
		}
		var broken *badLine
		if errors.As(err, &broken) {
			path = broken.Path
			if broken.ResetGen != "" {
				if old := j.broken; j.Stuck && old != nil && old.Path == path && old.ResetGen != "" && old.Found != broken.Found {
					m := nowMoment()
					j.record("unreadable", facts{ID: broken.Error(), Broken: broken, Moment: &m})
				}
				if r.path == path && r.count != 0 && task.Awake()-r.lastChange < 1000 {
					return
				}
			}
		}
		var receipt *host.BadReceipt
		var role string
		if errors.As(err, &receipt) {
			role, path = receipt.Role, receipt.Path
		}
		trouble, mail := err.(mailTrouble)
		if mail {
			path = trouble.Kind
			r.since = time.Now()
		}
		if r.since.IsZero() || r.path != path || r.receipt != role {
			r = observation{path: path, since: time.Now(), receipt: role}
		}
		r.lock = file != nil && file.Err == os.ErrDeadlineExceeded
		if broken != nil && broken.ResetGen != "" {
			r.lastChange = task.Awake()
		}
		r.count++
		r.reason = err.Error()
		pending := r.lock && j.waitingForLock(&r)
		j.issues[source] = r
		if mail && r.count >= readLimit {
			delete(j.issues, source)
			trouble.Issue = fmt.Sprintf("连续 %d 次未能确认信箱：%s", r.count, trouble.Issue)
			if path == "等" && (j.mailOp == "resume" || j.mailOp == "find") {
				j.lockTimeout = mailReason(trouble.MailEvidence, path)
			}
			j.record("mailbox", trouble.facts())
			j.cancel()
		} else if !pending && r.count >= readLimit && j.Problem == "" {
			m := nowMoment()
			d := facts{ID: fmt.Sprintf("连续 %d 次失败，最近一次：%s", r.count, r.reason), BadReceipt: role, Broken: broken, Moment: &m}
			// 坏了的问题/申诉文件单独记下身份，修好或挪走时能自动解开它自己那一项停。
			if strings.HasPrefix(path, task.Mail("")) && (strings.HasSuffix(path, "/question.json") || strings.HasSuffix(path, "/dispute.json")) {
				if info, statErr := task.Stat(path); statErr == nil {
					fid := task.FileIDOf(info)
					d.BadFile, d.Source = &fid, path
				}
			}
			j.record("unreadable", d)
			j.cancel()
		}
	}
	j.refresh()
}

func (j *runner) refresh() {
	if j.warnings() != j.Warning {
		j.publish()
	}
}

func (j *runner) warnings() string {
	var reasons []string
	j.failed = len(j.issues)
	j.WaitingLock = ""
	for _, r := range j.issues {
		reasons = append(reasons, r.reason)
		if r.lock {
			j.WaitingLock = r.path
		}
	}
	if j.Gate.Wait != nil && j.Gate.Wait.Kind == "deliver" && j.Session != "idle" {
		reasons = append(reasons, pageBusyWarning)
	}
	if j.HookProblem != "" {
		reasons = append(reasons, j.HookProblem)
	}
	if slices.Contains(j.Held, "hook") {
		reasons = append(reasons, hookAskText(j.State))
	}
	if j.PlanWarning != "" {
		reasons = append(reasons, j.PlanWarning)
	}
	for _, msg := range []string{j.content.checking, j.content.warning, j.content.pinWarning, j.logNote, j.releasedNote, j.retentionNote} {
		if msg != "" {
			reasons = append(reasons, msg)
		}
	}
	if j.content.changed {
		reasons = append(reasons, "合并后工作目录又变了，交付的仍是 "+shortCode(j.Delivered))
	}
	if j.scan.warning != "" {
		reasons = append(reasons, j.scan.warning)
	}
	if j.QueryWarning != "" {
		reasons = append(reasons, j.QueryWarning)
	}
	if j.JobWarning != "" {
		reasons = append(reasons, j.JobWarning)
	}
	if j.h != nil && j.h.Notice != "" {
		reasons = append(reasons, j.h.Notice)
	}
	for role, seat := range j.Seats {
		if seat.Phase == "starting" && !seat.Since.IsZero() && time.Since(seat.Since) >= task.SeatWait() {
			msg := fmt.Sprintf("%s 座位超过 %s 仍未确认登记", role, task.SeatWait())
			if j.h != nil {
				if p := j.h.Panes[role]; p.Block != "" && p.Gen.Matches(seat.Gen) {
					msg += fmt.Sprintf("。请先查看窗格 %s，确认没有程序在运行才关掉，再执行 %s", p.Block, task.Ctl("reopen", task.ID, task.Home, role))
				}
			}
			reasons = append(reasons, msg)
		}
	}
	slices.Sort(reasons)
	return strings.Join(slices.Compact(reasons), "\n")
}

func (j *runner) look(source string, fn func()) bool {
	if task.Orphaned() {
		return false
	}
	err := task.Try(fn)
	j.result(source, err)
	return err == nil && !task.Orphaned()
}

func (j *runner) tick() {
	j.content.checked = task.Snapshot{}
	j.content.pinned = ""
	defer j.chatBatch()()
	task.PausedPoll = j.Gate.Paused
	defer func() { task.PausedPoll = false }()
	// 同一眼里的交付请求共用一次失败，只有正常轮询按来源累计失败次数。
	j.pageError = nil
	var v map[string]bool
	if !j.look("开窗回执", func() {
		task.Check(j.h.Reconcile(time.Now().Add(time.Second), j.Reopen))
		if j.status != nil {
			j.h.CloseLost(j.status)
		}
	}) || !j.look("列格", func() { v = j.panes() }) {
		return
	}
	j.look("轮询", func() { j.poll(v) })
	if !task.Orphaned() && (j.Notice != nil || j.noticeJob != nil) {
		j.look("提醒", j.remind)
	}
	if j.Gate.Done {
		j.deliveredTree()
	}
	j.sweepPins()
	if task.Orphaned() {
		return
	}
	j.refreshDelivery()
	j.h.Collect(false)
}

// 交付前只差安静时，仍看对话、控制、信箱和客户端。不要为了一个绝不可能
// 生效的动作反复重写 Git 索引。到期后从头取整组观察，不能凭上回的版本摆页。
func (j *runner) awaitingQuiet(d facts, t task.Snapshot) bool {
	s, g := j.State, j.Gate
	if s.Stage != "" || j.job != nil || s.Session != "idle" || g.Wait != nil ||
		g.Last == nil || g.Last.Stage != "pass" || d.Dispute != nil || d.Question != nil ||
		d.Receipt != 0 || len(s.Doubt)+len(s.Unheard) > 0 || t.Code == "" ||
		lastLacks(&s.LastGate, task.Awake(), task.QuietWait().Milliseconds()) != "安静" {
		return false
	}
	action, _ := gatePreview(g, gate.Seen{NoUpgrade: j.atTop(), Code: t.Code, Table: t.Table, Session: s.Session})
	return action == "deliver"
}

func (j *runner) lookClients(v map[string]bool) bool {
	return j.look("客户端", func() { j.clients(v) })
}

func (j *runner) poll(v map[string]bool) {
	s, g := j.State, j.Gate
	if j.publishing() {
		if j.job != nil && !j.job.Done() {
			return
		}
		j.finishPublic()
	}
	if !s.Cleanup && j.job == nil && !j.callsChecked && task.Config.Limits != nil {
		j.reconcileCalls()
	}
	if s.Finished() || s.Cleanup {
		return
	}
	// 先查坏文件是否已修好或挪走（只解开它自己引起的停）。
	j.checkBadFiles()
	if src := task.Config.FromReport; src != nil && !slices.Contains(s.Held, "origin") && flow.CheckOrigin(task.Home, src) != nil {
		at := nowMoment()
		j.record("hold", facts{ID: "origin", Moment: &at})
	}
	if j.hookHeld {
		return
	}
	if (j.Service != nil || j.job != nil && j.job.Kind == "capacity") && j.checkService(task.RuntimeNow()) {
		return
	}
	if task.Config.Limits != nil && j.guardUsage(task.RuntimeNow()) {
		return
	}
	if task.Config.Inquiry != nil {
		if task.Config.Inquiry.Study != nil {
			j.pollStudy()
			return
		}
		j.pollInspection()
		return
	}
	if j.Planning() {
		j.pollDraft(v)
		return
	}
	// 等交付时没有信件可读，信箱仍可能被换掉。
	if s.Turn != "" || g.Wait != nil {
		j.withMail(func() {})
	}
	readChat := func() { j.transcript(j.currentView()) }
	if !j.look("对话记录", readChat) {
		return
	}
	// 没着落的轮各等各的一秒（醒着的钟）。
	if len(s.Unheard) > 0 {
		j.record("session.step", facts{
			Session: &sessionStepData{
				Event: sessionEvent{Kind: "tick", Since: j.unheardSince},
				Obs:   sessionObs{Gen: j.Seats["dev"].Gen, Launch: g.Launch, Blind: j.blind, Now: nowMoment()},
			},
		})
	}
	if s.Turn != "" {
		client := j.seat("dev", g.Launch)
		if !s.TurnGen.Matches(client.SeatGen) || !client.Alive() {
			if j.mailBlind() {
				j.blind = true
			} else {
				j.blind = false
				j.timeout()
			}
		} else if s.End != 0 && j.endAt != 0 && task.Awake()-j.endAt >= task.GraceWait().Milliseconds() {
			if j.mailBlind() {
				j.blind = true
			} else {
				j.blind = false
				hasPend := j.hasPendingRequest()
				snap := j.tree()
				j.record("grace.done", facts{
					Code: snap.Code, Table: snap.Table,
					Session: &sessionStepData{
						Event: sessionEvent{Kind: "grace.done"},
						Obs:   sessionObs{Gen: j.Seats["dev"].Gen, Launch: g.Launch, Now: nowMoment(), PendingRequest: hasPend, HasDisk: snap.Code != "", Disk: snap},
					},
				})
			}
		}
	}
	if s.Session == "grace" && s.Turn == "" && j.graceAt != 0 && task.Awake() >= j.graceAt {
		j.record("grace.done", facts{
			Session: &sessionStepData{
				Event: sessionEvent{Kind: "grace.done"},
				Obs:   sessionObs{Gen: j.Seats["dev"].Gen, Launch: g.Launch, Now: nowMoment()},
			},
		})
	}
	// 正在核对或挂着的申诉，随时看它那一份文件有没有换。
	if j.pendingDispute() {
		j.checkDisputeFile(g.Wait == nil && !g.Paused && !g.Quota && s.Session == "idle")
	}
	result := j.completed()
	t := j.currentView()
	d := facts{Code: t.Code, Table: t.Table}
	if s.Turn == "" {
		// 先取回执，再扫代码。扫描中若有一轮开始，整批观察都留到停下再取。
		if !j.look("信箱", func() { d = j.observe(t) }) {
			return
		}
		if j.awaitingQuiet(d, t) {
			j.checkBlocking()
			j.lookClients(v)
			return
		}
		t = j.observedTree(result != nil || j.job == nil && s.Stage != "" && !g.Paused && !g.Quota)
		if t.Code == "" {
			if g.Paused {
				j.cancel()
			}
			return
		}
		if !j.look("对话记录", readChat) || s.Turn != "" {
			return
		}
		// 扫描期间新到的回执不能和扫描前的代码拼成一次观察。
		var after facts
		if !j.look("复核信箱", func() { after = j.observe(t) }) {
			return
		}
		d.Code, d.Table = t.Code, t.Table
		if !reflect.DeepEqual(d, after) {
			return
		}
	}
	if s.Stage != "" && !j.active(t) {
		j.cancel()
		j.record("cancel", facts{Code: t.Code, Table: t.Table})
		return
	}
	if j.job != nil && (g.Paused || g.Quota || !j.currentJob(t)) {
		j.cancel()
		return
	}
	if j.job != nil && j.job.Kind == "queue" && j.job.Done() {
		ok, err := j.job.Result()
		j.cancel()
		if s.Cleanup || task.Orphaned() {
			return
		}
		if err != nil {
			j.record("missing", facts{Problem: err.Error()})
		} else {
			j.knocked(ok)
		}
	}
	if result != nil {
		if !j.look("对话记录", j.verifyChat) || s.Session != "idle" {
			return
		}
		kind := j.job.Kind
		// 已经 Done，释放时不必等进程。删副本放在决定之后，避免沿用删除前的版本。
		tree := j.releaseJob()
		if tree == "" {
			return
		}
		defer removeTree(tree)
		result.Code, result.Table = t.Code, t.Table
		m := nowMoment()
		result.Moment = &m
		j.record(kind+".result", *result)
	}
	if task.Orphaned() {
		return
	}
	j.checkBlocking()
	j.advance(d, t)
	if j.job != nil && !j.currentJob(t) {
		j.cancel()
		return
	}
	if !j.lookClients(v) {
		return
	}
	if s.Cleanup {
		j.cancel()
	} else if j.WaitingLock == "" && !g.Paused && !g.Quota && s.Session == "idle" && j.job == nil && j.active(t) {
		if j.confirmCandidate(t) && j.look("对话记录", j.verifyChat) && s.Session == "idle" {
			j.start(t)
		}
	}
}

func (j *runner) checkBlocking() {
	s, g := j.State, j.Gate
	if j.blocking.PID != 0 && !j.blocking.SeatGen.Matches(j.seat("dev", g.Launch).SeatGen) {
		j.blocking = proc.Record{}
	}
	if j.blocking.PID != 0 && !j.blocking.Alive() {
		j.blocking = proc.Record{}
		if hook.Pending(s) && s.Knock == g.Letter.Knock && !s.Redelivery {
			j.record("idle", facts{})
		}
	}
}

func (j *runner) advance(d facts, t task.Snapshot) {
	s, g := j.State, j.Gate
	for {
		d.Lost = j.blocking.PID == 0 && !s.Opening && hook.Pending(s) && g.Letter.Knock == s.Knock && j.sentAt != 0 && task.Awake()-j.sentAt >= task.LostWait().Milliseconds()
		// 换启动号、摆新交付页之前，先过最后一道关和坏开始闸。
		w := gate.Seen{NoUpgrade: j.atTop(), Code: d.Code, Table: d.Table, Session: s.Session, Lost: d.Lost, Receipt: func(n int) bool { return n == d.Receipt }}
		if d.Question != nil && d.QuestionFile != nil && !s.UsedFiles[d.QuestionFile.String()] {
			w.Question = &gate.Question{Contract: d.Question.Contract}
		} else if d.Dispute != nil && d.DisputeFile != nil && !s.UsedFiles[d.DisputeFile.String()] && g.Wait == nil &&
			!g.Done && !g.Paused && !g.Quota && s.Session == "idle" {
			w.Dispute = &gate.Dispute{Issue: d.Dispute.Issue, Proof: s.Proof, Contract: d.Dispute.Contract}
		}
		action, risky := gatePreview(g, w)
		if (action == "check" || action == "deliver" || action == "appeal" || action == "segment") && !j.confirmCandidate(t) {
			return
		}
		if risky {
			if !j.look("对话记录", j.verifyChat) || s.Session != "idle" {
				return
			}
			quiet := lastLacks(&s.LastGate, task.Awake(), task.QuietWait().Milliseconds()) != "安静"
			blocked, needAsk, _ := heldBack(s, quiet)
			if needAsk {
				j.record("session.step", facts{
					Session: &sessionStepData{
						Event: sessionEvent{Kind: "ask"},
						Obs:   sessionObs{Gen: s.Seats["dev"].Gen, Launch: g.Launch, Now: nowMoment(), QuietMS: task.QuietWait().Milliseconds(), Quiet: &quiet},
					},
				})
				return
			}
			if blocked {
				return
			}
		}
		// Reading the transcript or accepting a job result can finish the
		// last allowed call during this poll. Do not issue a fresh knock
		// before the next poll gets a chance to observe that boundary.
		if j.pauseBeforeDispatch() {
			return
		}
		switch j.record("step", d) {
		case "reject", "drop":
			// 只移走规格已经处理的输入。重新读两种来源，新来的问题仍排在申诉前。
			// 回执只能与这一眼同时取得的代码配对。
			next := d
			j.readRequests(&next)
			if d.Dispute != nil && d.DisputeFile != nil && !s.UsedFiles[d.DisputeFile.String()] {
				next.Dispute, next.DisputeFile = d.Dispute, d.DisputeFile
			}
			d = next
			continue
		case "unpage":
			j.readRequests(&d)
			continue
		case "return", "upgrade", "segment":
			continue
		}
		break
	}
}

func (j *runner) deadSeats() []string {
	var dead []string
	for _, role := range []string{"dev", "plan"} {
		seat := j.Seats[role]
		if seat == nil || (role == "plan" && len(task.Config.Planner().Command) == 0) {
			continue
		}
		n := 1
		if role == "dev" {
			n = j.Gate.Launch
		}
		var alive bool
		if err := task.Try(func() { alive = j.seat(role, n).Alive() }); err != nil {
			continue
		}
		if !alive {
			dead = append(dead, role)
		}
	}
	return dead
}

func (j *runner) seat(role string, n int) proc.Record {
	c := proc.ClientAt(role, n)
	if c.SeatGen.Matches(j.Seats[role].Gen) {
		return c.Record
	}
	return proc.Record{}
}

func (j *runner) sweepRole(role string, all bool, end time.Time) error {
	clearRole := all || role == j.Reopen
	if !clearRole && role == "plan" {
		return nil
	}
	lockEnd := time.Now().Add(min(2*time.Second, time.Until(end)))
	lock, err := proc.Lock(task.Work(role+".lock"), lockEnd)
	if err == nil {
		defer lock.Close()
	} else if !all || errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	// 等座位锁时原件可能刚恢复。备份里 seats/ 的进程号仍指向原件。
	if err := proc.CheckOriginal(); err != nil {
		return err
	}

	paths, failed := task.List("seats")
	for _, p := range paths {
		if !strings.HasPrefix(filepath.Base(p), role+"-") {
			continue
		}
		if !clearRole && p == hook.Path(role, j.Gate.Launch) {
			continue
		}
		var r proc.Record
		if err := r.Load(p); err != nil {
			if !os.IsNotExist(err) {
				failed = errors.Join(failed, err)
			}
			continue
		}
		if r.Alive() {
			if err := r.Terminate(end); err != nil {
				failed = errors.Join(failed, err)
			}
		}
	}
	if clearRole {
		failed = errors.Join(failed, proc.GroupFree(role, true, end))
	}
	return failed
}

func (j *runner) checked(source, kind string, err error) bool {
	var lock *os.PathError
	if err != nil && !task.ReadIssue(err) && (!errors.As(err, &lock) || lock.Err != os.ErrDeadlineExceeded) {
		j.report(kind, err)
		return false
	}
	j.result(source, err)
	return err == nil && !task.Orphaned()
}

func (j *runner) collectGuards() {
	end := time.Now().Add(proc.ExitWait)
	for _, role := range []string{"dev", "plan"} {
		_, err := task.Lstat(task.Dir + role + "-guard.json")
		if os.IsNotExist(err) {
			continue
		}
		task.Check(err)
		err = proc.GroupFree(role, false, end)
		if task.ReadIssue(err) {
			task.Check(err)
		}
		j.report("seat", err)
	}
}

func (j *runner) sweepRoles(all bool, end time.Time) bool {
	ready := true
	for _, role := range []string{"dev", "plan"} {
		if all {
			j.report("seat", j.sweepRole(role, true, end))
			continue
		}
		source := "清理座位 " + role
		var err error
		if e := task.Try(func() { err = j.sweepRole(role, false, end) }); e != nil {
			j.result(source, e)
			ready = false
		} else if !j.checked(source, "seat", err) {
			ready = false
		}
	}
	return ready && !j.Cleanup && !task.Orphaned()
}

func (j *runner) sweep(all bool, end time.Time) bool {
	if !j.sweepRoles(all, end) {
		return false
	}
	if !all && j.Reopen != "" {
		if j.Reopen == "dev" {
			j.transcript(j.currentView())
			j.timeout()
		}
		role := j.Reopen
		n := 1
		if role == "dev" {
			n = j.Gate.Launch
		}
		j.checkHealth(role, proc.ClientAt(role, n))
		j.h.Close(role)
		at := nowMoment()
		j.record("reopened", facts{ID: role, Moment: &at})
	}
	return !j.Cleanup
}
func (j *runner) clients(visible map[string]bool) {
	s, g := j.State, j.Gate
	if j.Plan != nil && !j.Planning() {
		task.Check(j.h.Follow(visible))
	}
	turn, gen, reopen := s.Turn, s.TurnGen, s.Reopen
	end := time.Now().Add(2 * time.Second)
	// 开窗回执坏了仍可能有座位登记。能核对到活着的客户端就认回这一格。
	launch := map[string]int{"dev": g.Launch, "plan": 1}
	if p := j.h.Panes[reopen]; j.Rotation == nil && (p.Phase == "unknown" || p.Phase == "attached") {
		r := j.seat(reopen, launch[reopen])
		if r.Block != "" && r.Alive() {
			if j.adopt(reopen, launch[reopen], r) {
				j.record("reopened", facts{})
				return
			}
			// 两次观察不一致，下一眼再决定是否清掉这个座位。
			if visible[r.Block] {
				return
			}
		}
	}
	if !j.sweep(false, end) || turn != s.Turn || gen != s.TurnGen {
		return
	}
	for _, role := range []string{"dev", "plan"} {
		if role == "dev" && j.Planning() || role == "plan" && (len(task.Config.Planner().Command) == 0 || j.Plan != nil && !j.Planning()) {
			continue
		}
		n := launch[role]
		r := j.seat(role, n)
		if !r.Alive() {
			if role == "dev" && s.Turn != "" {
				if j.mailBlind() {
					return
				}
				j.timeout()
				return
			}
			j.replaceSeat(role, n, role == reopen, end)
			if j.Cleanup || j.issues["启动座位 "+role].count > 0 || j.issues["等组锁 "+role].count > 0 || slices.Contains(s.Held, "startup") {
				return
			}
			continue
		}
		j.result("启动座位 "+role, nil)
		j.result("等组锁 "+role, nil)
		j.checkHealth(role, proc.ClientAt(role, n))
		if j.h.Mode != "none" && r.Block != "" && j.h.Blocks[role] != r.Block {
			j.adopt(role, n, r)
		} else if role == "dev" && !j.knock(r) {
			return
		}
	}
}

// 等待钩子锁时可能已经换了客户端，迟到的成败都不能算到新座位上。
func (j *runner) knock(r proc.Record) bool {
	s, g := j.State, j.Gate
	if j.job != nil || g.Paused || s.Session != "idle" || !hook.Pending(s) || s.Knock == g.Letter.Knock {
		return true
	}
	current := func() bool { return r == j.seat("dev", g.Launch) && r.Alive() }
	if task.Config.Writer().Door == "codex" {
		if !current() {
			return false
		}
		if s.Thread == "" {
			j.knocked(false)
		} else {
			j.withMail(func() { j.job = hook.Queue(s, r) })
		}
		return true
	}
	var sent bool
	var failure error
	j.withMail(func() {
		ok, err := hook.Knock(s, r)
		sent, failure = ok, err
	})
	if !j.checked("敲门", "jobs", failure) || !current() {
		return false
	}
	j.knocked(sent)
	return true
}

func (j *runner) adopt(role string, n int, r proc.Record) bool {
	if !j.h.HasBlock(r.Block) || !r.Alive() || r != j.seat(role, n) {
		return false
	}
	j.h.Blocks[role] = r.Block
	j.h.Save()
	return true
}

func (j *runner) checkHealth(role string, c proc.Client) {
	seat := j.Seats[role]
	if seat.Phase != "starting" || !seat.Gen.Matches(c.SeatGen) {
		return
	}
	seat.Since = time.Time{}
	if c.Healthy || proc.GuardHealthy(role, c.Record) {
		j.record("healthy", facts{ID: role, Gen: c.SeatGen})
	}
}

// Antigravity can accept a new instruction on its command line or from
// a synchronous Stop hook. Starting an empty client during a review would
// create neither. This applies only after the old process has exited.
func deferGeminiStart(s *task.State, door, role string, reopen bool) bool {
	return role == "dev" && door == "agy" && !reopen && !hook.Pending(s)
}

func (j *runner) replaceSeat(role string, n int, reopen bool, end time.Time) {
	lock, err := proc.Lock(task.Work(role+".lock"), end)
	if err == nil {
		defer lock.Close()
	}
	if !j.checked("启动座位 "+role, "seat", err) {
		return
	}
	j.withMail(func() {})
	// 等锁期间可能有座位刚登记。
	c := proc.ClientAt(role, n)
	seat := j.Seats[role]
	if c.Alive() {
		if !seat.Gen.Matches(c.SeatGen) {
			j.report("seat", c.Terminate(end))
		}
		return
	}
	if !j.checked("等组锁 "+role, "seat", proc.GroupFree(role, true, end)) {
		return
	}
	// 健康登记可能在等旧组收完的期间才落盘。
	c = proc.ClientAt(role, n)
	if role == "dev" {
		// 旧客户端可能在裁判等座位锁期间才写下开始，换代之前读完最后这段。
		j.transcript(j.currentView())
		j.timeout()
		if j.pauseBeforeDispatch() {
			return
		}
		// 启动号变了时，用 changeSource 确认是否提交分界再起新客户端。
		if j.Gate.Launch > 1 && j.Boundary < j.Gate.Launch {
			act := changeSource(changeInput{
				Launch: j.Boundary, Target: j.Gate.Launch, Boundary: j.Boundary,
				OldGroupOff: true, HasProof: true, Blind: false, NewSeatUp: false, Paused: j.Gate.Paused,
			})
			if act == changeCommit && !j.commitBoundary() {
				return
			}
		}
	}
	j.checkHealth(role, c)
	if j.Gate.Paused && !(reopen && slices.Equal(j.Held, []string{"run"})) {
		return
	}
	p := j.h.Panes[role]
	if id := j.h.Blocks[role]; !reopen && id != "" && !j.h.HasBlock(id) {
		m := nowMoment()
		j.record("hold", facts{ID: role, Moment: &m})
		return
	}
	if !reopen && p.Gen.Matches(seat.Gen) && seat.Phase == "starting" {
		exited := c.SeatGen.Matches(seat.Gen)
		if !exited {
			var known bool
			exited, known, err = p.StarterExited()
			task.Check(err)
			if seat.Since.IsZero() {
				seat.Since = time.Now()
			}
			// 活进程和回执已确认的格子不能靠超时判死。只剩启动意图时才能换代重试。
			if !exited && (known || p.Block != "" || time.Since(seat.Since) < task.SeatWait()) {
				return
			}
		}
		if exited {
			m := nowMoment()
			var why string
			if seat.Gen.Valid() {
				why = proc.LastLine(seat.Gen.SeatOut())
			}
			j.record("early.exit", facts{ID: role, Gen: seat.Gen, Moment: &m, Problem: why, WriteFail: strings.Contains(why, proc.WriteFailPrefix)})
			if j.Gate.Paused {
				return
			}
		}
	}
	if deferGeminiStart(j.State, nativeDoor(), role, reopen) {
		return
	}
	if !reopen && seat.Phase == "healthy" && !seat.UserOpen && seat.Reopens >= task.ReopenLimit() {
		m := nowMoment()
		j.record("reopen.limit", facts{ID: role, Gen: seat.Gen, Moment: &m})
		return
	}
	j.h.Close(role)
	if role == "dev" && hook.Pending(j.State) {
		j.record("opening", facts{})
		task.Point("knock-open")
	}
	d := facts{ID: role}
	task.Check(j.h.OpenWith(role, n, func(gen task.Generation) {
		d.Gen = gen
		j.record("launch", d)
		if role == "dev" {
			// 新座位登记以后才解除隔离、重置会话界线和最后一道关。
			exists, size := false, int64(0)
			if p := j.herePath(); p != "" {
				if info, err := task.Stat(p); err == nil {
					exists, size = true, info.Size()
				}
			}
			j.record("exited", facts{
				Session: &sessionStepData{
					Event: sessionEvent{Kind: "exited"},
					Obs: sessionObs{
						Gen: gen, Launch: n, Now: nowMoment(),
						ChatExists: exists, ChatSize: size,
					},
				},
			})
		}
	}))
}
