package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// checked 仅在这一眼内共用。重启后再从内容读，不能把进程里的钟或缓存当成交付凭据。
type contentScan struct {
	checked                       task.Snapshot
	refreshed                     time.Time
	checking, warning, pinWarning string
	pinned                        string
	swept                         map[string]bool
	after                         bool
	changed                       bool
}

func (j *runner) readContent() (snap task.Snapshot) {
	j.content.checking = "正在核对工作目录内容"
	defer func() { j.content.checking = ""; j.refresh() }()
	j.refresh()
	defer func() {
		if e := recover(); e != nil {
			if cause, ok := e.(error); ok {
				task.Check(cause)
			}
			task.Check(fmt.Errorf("核对内容：%v", e))
		}
	}()
	snap = j.cache.Content()
	j.content.refreshed = time.Now()
	j.content.warning = ""
	return snap
}

func (j *runner) observedTree(need bool) (t task.Snapshot) {
	c := &j.content
	if need {
		j.result("取版本", task.Try(func() { t = j.readContent(); c.checked = t }))
		return
	}
	if c.refreshed.IsZero() {
		c.refreshed = time.Now()
	}
	if time.Since(c.refreshed) >= task.RefreshWait() {
		err := task.Try(func() { t = j.readContent() })
		if err == nil {
			j.result("取版本", nil)
			c.checked = t
			return
		}
		if errors.Is(err, context.Canceled) {
			return task.Snapshot{}
		}
		c.warning = "低频核对内容未完成：" + err.Error()
		c.refreshed = time.Now()
	}
	return j.snapshot()
}

// 有了检查结果、要冻结或摆页，先复读。内容变了就从下一眼重新取整组观察，
// 不能把复读后的内容和复读以前的信件或回执拼在一起。
func (j *runner) confirmCandidate(t task.Snapshot) bool {
	if j.content.checked != t && j.observedTree(true) != t {
		return false
	}
	return j.content.pinned == t.Code || j.look("固定候选", func() { j.pin(t.Code) })
}

func (j *runner) pin(code string) {
	task.PinTree(code)
	j.content.pinned = code
	j.content.swept = nil
}

func (j *runner) sweepPins() {
	c := &j.content
	if j.Cleanup || j.job != nil || task.Orphaned() {
		return
	}
	keep := map[string]bool{j.Delivered: true}
	// A pause cancels a check, not the candidate it was checking. Keep
	// the current pin until the next observation supersedes it.
	if !j.Stopped && !j.Gate.Done {
		keep[j.currentView().Code] = true
	}
	if j.Parked != nil {
		keep[j.Parked.Code] = true
	}
	if j.Plan != nil && j.Plan.SplitFrom != "" {
		keep[j.Plan.SplitFrom] = true
	}
	j.protectReports(keep)
	if j.Public != nil {
		keep[j.Public.End] = true
	}
	if w := j.Gate.Wait; w != nil && w.Key != nil {
		keep[w.Key.Code] = true
	}
	if k := j.Gate.Check; k != nil {
		keep[k.Key.Code] = true
	}
	if j.Stage != "" && j.DisputeKey != nil {
		keep[j.DisputeKey.Code] = true
	}
	if r := j.Gate.Last; r != nil && r.Stage == "pass" && r.Key.Code == j.currentView().Code {
		keep[r.Key.Code] = true
	}
	if maps.Equal(c.swept, keep) {
		return
	}
	if err := task.Try(func() { task.SweepPins(keep) }); err != nil {
		if !errors.Is(err, context.Canceled) {
			c.pinWarning = "清理旧候选：" + err.Error()
		}
		return
	}
	c.swept = keep
	c.pinWarning = ""
}

func (j *runner) deliveredTree() {
	if j.Delivered == "" || j.Stopped {
		return
	}
	var t task.Snapshot
	if err := task.Try(func() {
		if !j.content.after || time.Since(j.content.refreshed) >= task.RefreshWait() {
			t = j.readContent()
			j.content.after = true
		} else {
			t = j.tree()
		}
	}); err != nil {
		if !errors.Is(err, context.Canceled) {
			j.content.warning = "交付后无法核对工作目录：" + err.Error()
		}
		return
	}
	base := j.Delivered
	if j.Delivery != nil && j.Delivery.Status == task.Applied {
		base = j.Delivery.Code
	}
	j.content.changed = t.Code != base
	j.content.warning = ""
}
