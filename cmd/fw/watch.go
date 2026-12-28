package main

import (
	"strconv"

	"github.com/ckanner/flywheel/internal/task"
)

// Live observations cannot be inherited across sleep/reboot or a judge
// restart. The decision that a reopen was spent, in contrast, is durable.
type quietWatch struct {
	key         string
	picture     string
	bytes       int64
	since, next int64
}

func (w *quietWatch) inactive(now, limit int64, key, picture string, size int64) bool {
	if key == "" || picture == "" {
		*w = quietWatch{}
		return false
	}
	if w.key != key || w.picture != picture || w.bytes != size || now < w.since {
		w.key, w.picture, w.bytes, w.since = key, picture, size, now
	}
	w.next = now + max(250, min(5000, limit/4))
	return now-w.since >= limit
}

func (j *runner) guardUsage(now task.Runtime) bool {
	s := j.State
	l := task.Config.Limits.Filled()
	if s.Gate.Paused || s.Gate.Quota || s.Stopped || s.Gate.Done || s.Service != nil || s.Usage == nil {
		j.watch = quietWatch{}
		return false
	}
	u := s.Usage.Measured(now)
	left := l.Remaining(s.Granted, u.Spent())
	if u.Mode == "work" && (left.WorkMS == 0 || left.Calls == 0 && s.Turn == "" && (!s.Planning() || s.Plan.Turn == "") && j.job == nil) {
		// A new allowance must be explicit. A delayed resume sent before this
		// event cannot grant another interval.
		detail := "调用次数 " + strconv.Itoa(l.Calls)
		if left.WorkMS == 0 {
			detail = "工作秒数 " + strconv.FormatInt(l.Work, 10)
		}
		at := nowMoment()
		j.record("provider.block", facts{Moment: &at, Block: &task.Blocked{
			Failure: task.Failure{Door: "飞轮", Kind: task.Budget, Detail: detail}, Stage: "budget", Count: 1, Start: now,
		}})
		return true
	}
	role, n, turn, path, door := "dev", s.Gate.Launch, s.Turn, j.herePath(), task.Config.Writer().Door
	if s.Planning() {
		role, n, turn, path, door = "plan", 1, s.Plan.Turn, s.PlanPath, task.Config.Planner().Door
	} else if s.Session != "busy" || s.End != 0 {
		turn = ""
	}
	if u.Mode != "work" || turn == "" || s.Reopen != "" || j.h == nil || s.Mailbox != "" || j.blind || j.hookHeld {
		j.watch = quietWatch{}
		return false
	}
	if now.ActiveMS < j.watch.next {
		return false
	}
	j.watch.next = now.ActiveMS + min(5000, l.Stall*1000)
	r := j.seat(role, n)
	if r.Block == "" && j.h.Mode != "none" || !r.Alive() {
		j.watch.key = ""
		return false
	}
	size := task.ChatSizePtr(path)
	if path == "" || size == nil {
		j.watch.key = ""
		return false
	}
	picture, err := j.h.Activity(role, r.Block)
	if err != nil || r != j.seat(role, n) || !r.Alive() {
		j.watch.key = ""
		return false
	}
	key := task.SourceKey(r.SeatGen, r.Block, turn)
	if !j.watch.inactive(now.ActiveMS, 1000*l.Stall, key, picture, *size) {
		return false
	}
	// A transcript advance or seat replacement during the sampling call
	// wins. A failed read is not evidence of a hung client.
	if curr := task.ChatSizePtr(path); curr == nil || *curr != *size || j.hasPendingRequest() {
		j.watch = quietWatch{}
		return false
	}
	j.watch = quietWatch{}
	j.stalled(role, door, now)
	return true
}

// Only recheck after the current turn and worker have ended. An in-flight
// turn may use its last call, and its activity is sampled at poll entry.
func (j *runner) pauseBeforeDispatch() bool {
	return task.Config.Limits != nil && j.Turn == "" && j.job == nil && j.guardUsage(task.RuntimeNow())
}

func (j *runner) stalled(role, door string, now task.Runtime) {
	count := 1
	if b := j.Retrying; b != nil && b.Kind == task.Stalled && b.Stage == role {
		count = b.Count + 1
	}
	at := nowMoment()
	kind := "provider.block"
	if count == 1 {
		kind = "provider.reopen"
	}
	j.record(kind, facts{Moment: &at, Block: &task.Blocked{Failure: task.Failure{Kind: task.Stalled, Door: door}, Stage: role, Count: count, Start: now}})
}

func (j *runner) callsLeft() *int {
	if task.Config.Limits == nil || j.Usage == nil {
		return nil
	}
	available := task.Config.Limits.Filled().Remaining(j.Granted, j.Usage.Spent()).Calls
	return &available
}

// Only a registered, serial worker may consume this starting balance.
// Interactive seats are already counted by their generation and turn.
func (j *runner) callEnv(env []string) []string {
	base := 0
	if j.Usage != nil {
		base = j.Usage.Calls
	}
	j.callsChecked = false
	return append(env, "FW_CALL_BASE="+strconv.Itoa(base))
}

func (j *runner) reconcileCalls() {
	if j.job != nil {
		return
	}
	n, err := task.ReservedCalls()
	task.Check(err)
	if j.Usage != nil {
		n -= j.Usage.Calls
	}
	if n > 0 {
		j.record("call.recovered", facts{Attempted: n})
	}
	j.callsChecked = true
}
