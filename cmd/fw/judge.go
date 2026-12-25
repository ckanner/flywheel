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

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

const readLimit = task.ReadLimit

type observation struct {
	count   int
	reason  string
	path    string
	lock    bool
	since   time.Time
	receipt string
}

type published struct {
	*task.State
	Warning string
}

type runner struct {
	status *proc.Judge
	*task.State
	h *host.Host
	// 只有裁判主循环决定是否收结果，后台只负责执行和收尾。
	job   *proc.JobRun
	cache task.Cache
	// 一轮内只用开头的版本。开始事件也记这份，重启时从事件还原。
	view task.Snapshot
	// 先看到记录就算忙，但等钩子验信才记入 Turns。没等到就用记录里的提示补。
	prompt        string
	unclear       *task.Message
	unclearBefore string
	hookHold      bool
	// blocking 是还挡着客户端的钩子。Sent 记本次敲门后的空闲起点，
	// 钩子退出或上一轮结束时重置，避免把客户端忙碌的时间算成丢信。
	blocking             proc.Record
	display              func(string)
	shown                string
	issues               map[string]observation
	requests             map[string]task.Request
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
}

func judge(parent int, status *proc.Judge) {
	status.Enter("重放 events.jsonl")
	var j *runner
	retryCall(time.Time{}, func() { j = replay(true) })
	j.status = status
	j.display = proc.Display(os.Stdout)
	defer j.cancel()
	defer status.Leaving()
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
	j.record("restart", facts{})
	// 待办的停止会按自己的总期限收组，不先替它扫一遍。
	if j.Stopped || j.mailOp != "stop" {
		status.Enter("清理旧进程")
		j.recoverGroups()
	}
	if task.Orphaned() {
		return
	}
	lock := status.TakeInbox()
	if lock == nil {
		return
	}
	defer lock.Close()
	var next int64
	if j.failed > 0 {
		next = j.nextLook()
	}
	if os.Getppid() != parent {
		return
	}
	for !task.Orphaned() && task.Current() {
		if r := j.issues["收件夹"]; r.count > 0 && time.Since(r.since) < task.ReadGap {
			status.Answer(proc.Answer{Ready: j.h != nil || j.Problem != "", Phase: cmp.Or(j.Problem, j.Warning)}, 15*time.Millisecond)
			continue
		}
		paths, err := task.List("in")
		j.result("收件夹", err)
		if err != nil {
			if task.ReadIO(err) {
				continue
			}
			task.Must(err)
		}
		if len(paths) > 0 {
			status.Enter(cmp.Or(j.requestWait, "处理请求"))
		} else if status.Phase == "轮询" {
			status.Enter("轮询")
		} else {
			status.Enter("收件")
		}
		due := len(paths) > 0 || (j.Mailbox == "" && task.Now() >= next)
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
		if r := j.issues[mailSource]; r.count != 0 && time.Since(r.since) >= task.ReadGap {
			// find 和 resume 的原件还在收件夹，只能由那条请求自己重试。
			if j.mailOp != "find" && j.mailOp != "resume" {
				j.mail(j.mailOp, nil)
			}
			j.refresh()
		}
		if j.failed > 0 && task.Now() >= j.nextRetry {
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
		if j.issues[mailSource].count == 0 && j.Mailbox == "" && j.Problem == "" && task.Now() >= next {
			if j.retrySweep() {
				if j.h == nil {
					status.Enter("认领窗格")
					j.claim()
				}
				if j.h != nil && !task.Orphaned() {
					status.Answer(proc.Answer{Ready: true}, time.Millisecond)
					status.Enter("轮询")
					j.tick()
				}
			}
			next = j.nextLook()
		}
		// 等信箱时已能收件。open 可以报告进度，find 仍要等认领的答复。
		why := cmp.Or(mailDisplay(j.State, j.Mailbox), j.Problem)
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
		status.Answer(proc.Answer{Ready: ready, Mailbox: j.Mailbox != "" || waiting != "", Waiting: waiting != "", Phase: why, Cleanup: j.Cleanup}, 15*time.Millisecond)
	}
}

func (j *runner) nextLook() int64 {
	delay := task.PollWait().Milliseconds()
	if j.failed > 0 {
		delay = max(delay, task.ReadGap.Milliseconds())
	}
	return task.Now() + delay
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
	j.Warning = j.warnings()
	task.Save(task.Dir+"state.json", published{j.State, j.Warning})
	j.draw()
}

func (j *runner) input(paths []string) {
	j.requestWait = ""
	for p := range j.issues {
		if strings.HasPrefix(p, task.Dir+"in/") && !slices.Contains(paths, p) {
			j.result(p, nil)
		}
	}
	for _, p := range paths {
		if task.Orphaned() {
			return
		}
		if r := j.issues[p]; r.count > 0 && (time.Since(r.since) < task.ReadGap || task.Now() < j.nextRetry) {
			continue
		}
		j.result(p, task.Try(func() { j.receive(p) }))
		if j.retire {
			break
		}
	}
}

func (j *runner) receive(p string) {
	var m task.Message
	if !task.Read(p, &m) {
		return
	}
	if j.Mailbox != "" && (m.Op != "stop" || m.Launch != 0) && task.CheckInstance(false) != nil {
		return
	}
	if m.Launch != 0 {
		if !j.Stopped {
			j.receiveHook(m)
		}
		task.Remove(p)
		return
	}
	replied, err := task.Replied(p)
	task.Check(err)
	if replied {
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
	task.PausedPoll = j.Gate.Paused
	defer func() { task.PausedPoll = false }()
	t := j.view
	role, launch := "dev", j.Gate.Launch
	if m.Op == "plan" {
		role, launch = "plan", 1
	}
	r := proc.Record{PID: m.HookPID, Born: m.HookBorn, SeatGen: m.SeatGen}
	if (m.Op == "start" || m.Op == "stop") && strings.TrimSpace(m.Turn) == "" && m.InputError == "" {
		m.InputError = "缺少 turn_id 或 prompt_id"
	}
	// 开始钩子已退出时，客户端可能写到一半，交给对话记录补。缺字段的消息仍要报告。
	current := func() bool {
		if j.Mailbox != "" || m.Launch != launch {
			return false
		}
		client := j.seat(role, launch)
		return m.PID == client.PID && client.SeatGen.Matches(m.SeatGen) && client.Alive() && (m.Op != "start" || m.InputError != "" || r.Alive())
	}
	if !current() {
		return
	}
	if role == "plan" {
		// 规划只报会话号，不参与开发信箱的验信和交付。
		j.record("hook.plan", facts{Message: &m})
		return
	}
	j.transcript(t)
	if m.InputError != "" && m.Path != "" && m.Path != j.Transcript {
		j.readTranscript(t, m.Path)
	}
	if !current() {
		return
	}
	if j.Turn != "" && !j.TurnGen.Matches(m.SeatGen) {
		j.timeout()
	}
	if m.InputError != "" {
		j.record("hook.unclear", facts{Problem: m.Op + " 钩子：" + m.InputError, Message: &m})
		return
	}

	// 上一轮的停止钩子可能还在路上。先补记录，等到最后再验信。
	if l := j.Gate.Letter; m.Op == "start" && j.HookProblem == "" && !j.seenStart(m) &&
		l != nil && l.Launch == launch && l.State != "done" && l.State != "void" && current() {
		t = j.tree()
	}
	d := j.observe(t)
	if current() {
		if j.Opening || (m.Op == "stop" && j.sameHookTurn(m)) {
			j.blocking = r
		}
		d.Message = &m
		j.record("hook."+m.Op, d)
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
	if j.Gate.Done {
		return "", true
	}
	j.clearNotice()
	// 首轮轮询也可能崩。等恢复记录落盘再答复，不把找回记成业务指令。
	var f proc.Failure
	if task.Read(task.Dir+"failure.json", &f) && f.Recovered == 0 && j.Problem == "" {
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
		// 连续两次检查失败也会暂停，找回只撤掉清理引起的那一项。
		if j.Failures < 2 && slices.Contains(j.Held, "jobs") {
			j.record("resume", facts{ID: "jobs"})
		}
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
	if j.Cleanup {
		j.retryCleanup()
	} else if j.Problem != "" && j.Mailbox == "" && slices.Contains(j.Held, "seat") {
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
		if j.Transcript == b.Path {
			j.timeout()
		}
		d.Problem = fmt.Sprintf("%s 已变短，放弃原位置 %d，从头读", b.Path, b.Offset)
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
	d := facts{ID: name, Message: &m}
	if m.Op == "retire" && (j.status == nil || !j.status.Gen.Matches(m.JudgeGen)) {
		d.Refusal = "退场请求不属于这一代裁判"
	}
	if m.Op == "resume" && len(m.Args) == 0 && !j.Stopped && !j.Gate.Done && !j.prepareResume(&d) {
		return "", false
	}
	if !j.Gate.Done && m.Op == "reopen" && len(m.Args) == 1 && !j.prepareReopen(m.Args[0], &d) {
		return "", false
	}
	if !j.Gate.Done && slices.Contains([]string{"merge", "ack", "rework"}, m.Op) {
		ready, wait := j.checkPage(&d)
		if wait != "" {
			j.requestWait = wait
			return "", false
		}
		if !ready && d.Refusal == "" {
			d.Refusal = "交付页暂不可用，会话未空闲或窗格未就绪"
		}
	}
	if task.Orphaned() {
		return "", false
	}
	stopped := j.Stopped
	j.record("ctl."+m.Op, d)
	if (j.retire || j.Stopped) && j.status != nil {
		j.status.Leaving()
	}
	if !stopped && j.Stopped {
		j.recoverGroups()
	} else if j.retire || j.Gate.Paused || j.Gate.Quota {
		j.cancel()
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
	if j.HookProblem != "" && j.Problem == "" && !j.Gate.Paused && !j.Stopped {
		return false, j.HookProblem
	}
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
	j.transcript(j.view)
	if j.Session != "idle" {
		return false
	}
	t := j.tree()
	j.transcript(j.view)
	d.Code, d.Table = t.Code, t.Table
	// 是否放行由 gate.onPage 判断。这里只为版本过期给出具体的拒绝原因。
	if page := j.Gate.Wait; page != nil && page.Kind == "deliver" && *page.Key != j.version(t) {
		d.Refusal = "交付页对应的代码、用例表或约定已变，交付页已失效"
		return false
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
			j.record(kind, facts{ID: role})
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
		ioErr, now := !mail && task.ReadIO(err), time.Now()
		if source == "铺检查副本" {
			path = source
		}
		if r.since.IsZero() || r.path != path || r.receipt != role {
			r = observation{path: path, since: now, receipt: role}
		} else if ioErr && r.count > 0 && now.Sub(r.since) < task.ReadGap {
			return
		}
		if ioErr {
			r.since = now
		}
		r.lock = file != nil && file.Err == os.ErrDeadlineExceeded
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
			d := facts{ID: fmt.Sprintf("连续 %d 次失败，最近一次：%s", r.count, r.reason), BadReceipt: role, Broken: broken}
			if source == "钩子" && j.unclear != nil {
				d.Gen = j.unclear.SeatGen
			}
			j.record("unreadable", d)
			if source != "收件夹" {
				j.cancel()
			}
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
	if j.HookProblem != "" {
		reasons = append(reasons, j.HookProblem)
	}
	if j.PlanWarning != "" {
		reasons = append(reasons, j.PlanWarning)
	}
	if j.JobWarning != "" {
		reasons = append(reasons, j.JobWarning)
	}
	if j.h != nil && j.h.Notice != "" {
		reasons = append(reasons, j.h.Notice)
	}
	for role, seat := range j.Seats {
		if seat.Phase == "starting" && !seat.Since.IsZero() && time.Since(seat.Since) >= task.SeatWait() {
			reasons = append(reasons, fmt.Sprintf("%s 座位超过 %s 仍未确认登记", role, task.SeatWait()))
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
	if task.Orphaned() {
		return
	}
	j.refresh()
	j.h.Collect(false)
}

func (j *runner) poll(v map[string]bool) {
	s, g := j.State, j.Gate
	if g.Done || s.Cleanup {
		return
	}
	if s.Turn != "" || j.unclear != nil {
		j.withMail(func() {})
	}
	readChat := func() { j.transcript(j.view) }
	if !j.look("对话记录", readChat) {
		return
	}
	if m := j.unclear; m != nil {
		client := j.seat("dev", g.Launch)
		if client.SeatGen.Matches(m.SeatGen) && client.Alive() {
			// 记录已经写下开始时，长时间没写结束是正常的忙，不能按轮询次数判错。
			chatStarted := s.Turn != "" && s.TurnGen.Matches(m.SeatGen) && !s.Turns[j.currentTurn()]
			if m.Op != "start" || !chatStarted {
				j.result("钩子", errors.New(s.HookProblem))
			}
			return
		}
		j.record("hook.closed", facts{Gen: m.SeatGen})
	}
	if s.Turn != "" {
		client := j.seat("dev", g.Launch)
		if !s.TurnGen.Matches(client.SeatGen) || !client.Alive() || (s.End != 0 && task.Now()-s.End >= task.GraceWait().Milliseconds()) {
			j.timeout()
		}
	}
	if s.Session == "grace" && s.Turn == "" && task.Now() >= s.GraceUntil {
		j.record("grace.done", facts{})
	}
	if j.job != nil && j.job.NeedsReclean() {
		j.report("jobs", j.job.Reclean(time.Now().Add(proc.ExitWait)))
		return
	}
	result := j.completed()
	t := j.view
	d := facts{Code: t.Code, Table: t.Table}
	if s.Turn == "" {
		// 先取回执，再扫代码。扫描中若有一轮开始，整批观察都留到停下再取。
		if !j.look("信箱", func() { d = j.observe(t) }) {
			return
		}
		t = j.snapshot()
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
		kind := j.job.Kind
		// 已经 Done，释放时不必等进程。删副本放在决定之后，避免沿用删除前的版本。
		tree := j.releaseJob()
		if tree == "" {
			return
		}
		defer removeTree(tree)
		result.Code, result.Table = t.Code, t.Table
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
	if !j.look("客户端", func() { j.clients(v) }) {
		return
	}
	if s.Cleanup {
		j.cancel()
	} else if j.WaitingLock == "" && (len(j.issues) == 0 || len(j.issues) == 1 && j.issues["铺检查副本"].count > 0) &&
		!g.Paused && !g.Quota && s.Session == "idle" && j.job == nil && j.active(t) {
		j.start(t)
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
		d.Lost = j.blocking.PID == 0 && !s.Opening && hook.Pending(s) && g.Letter.Knock == s.Knock && task.Now()-s.Sent >= task.LostWait().Milliseconds()
		switch j.record("step", d) {
		case "reject", "drop":
			// 只移走规格已经处理的输入。重新读两种来源，新来的问题仍排在申诉前。
			// 回执只能与这一眼同时取得的代码配对。
			next := d
			j.readRequests(&next)
			if d.Dispute != nil && !s.UsedDisputes[d.Dispute.Key()] {
				next.Dispute = d.Dispute
			}
			d = next
			continue
		case "return", "upgrade", "segment", "unpage":
			continue
		}
		break
	}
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
	if err != nil && !allReadIO(err) && (!errors.As(err, &lock) || lock.Err != os.ErrDeadlineExceeded) {
		j.report(kind, err)
		return false
	}
	j.result(source, err)
	return err == nil && !task.Orphaned()
}

func (j *runner) sweepRoles(all bool, end time.Time) bool {
	ready := true
	for _, role := range []string{"dev", "plan"} {
		if all {
			j.report("seat", task.RetryRead(end, func() error { return j.sweepRole(role, true, end) }))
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
			j.transcript(j.view)
			j.timeout()
		}
		role := j.Reopen
		n := 1
		if role == "dev" {
			n = j.Gate.Launch
		}
		j.checkHealth(role, proc.ClientAt(role, n))
		j.h.Close(role)
		j.record("reopened", facts{ID: role})
	}
	return !j.Cleanup
}
func (j *runner) clients(visible map[string]bool) {
	s, g := j.State, j.Gate
	turn, gen, reopen := s.Turn, s.TurnGen, s.Reopen
	end := time.Now().Add(2 * time.Second)
	// 开窗回执坏了仍可能有座位登记。能核对到活着的客户端就认回这一格。
	launch := map[string]int{"dev": g.Launch, "plan": 1}
	if p := j.h.Panes[reopen]; p.Phase == "unknown" || p.Phase == "attached" {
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
		if role == "plan" && len(task.Config.Plan.Command) == 0 {
			continue
		}
		n := launch[role]
		r := j.seat(role, n)
		if !r.Alive() {
			if role == "dev" && s.Turn != "" {
				j.timeout()
				return
			}
			j.replaceSeat(role, n, role == reopen, end)
			if j.Cleanup || slices.Contains(s.Held, "startup") {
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
	if task.Config.Dev.Door == "codex" {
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
	if c.Healthy {
		j.record("healthy", facts{ID: role, Gen: c.SeatGen})
	}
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
		j.transcript(j.view)
		j.timeout()
	}
	j.checkHealth(role, c)
	if j.Gate.Paused && !(reopen && slices.Equal(j.Held, []string{"run"})) {
		return
	}
	p := j.h.Panes[role]
	if id := j.h.Blocks[role]; !reopen && id != "" && !j.h.HasBlock(id) {
		j.record("hold", facts{ID: role})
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
			j.record("early.exit", facts{ID: role, Gen: seat.Gen})
			if j.Gate.Paused {
				return
			}
		}
	}
	j.h.Close(role)
	if role == "dev" && hook.Pending(j.State) {
		j.record("opening", facts{})
		task.Point("knock-open")
	}
	d := facts{ID: role}
	if role == "dev" && j.betweenSessions() {
		// 已收完旧组并持有座位锁，补记旧客户端在换会话决定之后才留下的文件。
		j.readFiles(&d)
	}
	task.Check(j.h.OpenWith(role, n, func(gen task.Generation) {
		d.Gen = gen
		j.record("launch", d)
	}))
}
