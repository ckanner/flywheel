package main

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/notice"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

type notified struct{ Key, Status string }

func reminderStage(key, out string) error {
	var s task.State
	if e := task.ReadJSON(task.Dir+"state.json", &s); e != nil {
		return e
	}
	if s.Stopped || !s.Needs || s.Notice == nil || key != notice.Key(task.Instance(), *s.Notice) || s.Notice.Status != "sending" {
		return errors.New("这次提醒已经过期")
	}
	cfg, e := seat.LoadConfig(task.Home)
	status := "changed"
	if e == nil && cfg.Notify != nil && cfg.Notify.Digest() == s.Notice.Target {
		if e = proc.InJob("remind", out, key); e != nil {
			return e
		}
		status = cfg.Notify.Send(context.Background(), task.Instance(), task.ID, *s.Notice)
	}
	task.Save(out+"/report.json", notified{key, status})
	return nil
}
func (j *runner) stopReminder(end time.Time) {
	if j.noticeJob != nil {
		job := j.noticeJob
		j.noticeJob = nil
		j.report("jobs", job.Stop(end))
	}
}
func (j *runner) remind() {
	n := j.Notice
	if job := j.noticeJob; job != nil {
		if n == nil || j.Stopped || job.Key != notice.Key(task.Instance(), *n) {
			j.stopReminder(time.Now().Add(proc.ExitWait))
			return
		}
		if !job.Done() {
			return
		}
		var v notified
		ok, e := job.Result()
		if !ok || e != nil || task.ReadJSON(job.Out+"/report.json", &v) != nil || v.Key != job.Key || !slices.Contains([]string{"failed", "sent", "unconfirmed", "confirmation", "changed"}, v.Status) {
			v.Status = "unconfirmed"
		}
		j.stopReminder(time.Now().Add(proc.ExitWait))
		j.record("notice.result", facts{ID: task.Num(n.Since), Output: v.Status})
		return
	}
	if n == nil || j.Stopped || j.noticeOff == n.Since {
		return
	}
	if n.Status != "" && n.Status != "sending" {
		return
	}
	end := func(status string) { j.record("notice.result", facts{ID: task.Num(n.Since), Output: status}) }
	if n.Status == "sending" && !notice.Retry(*n, task.Now()) {
		end("unconfirmed")
		return
	}
	c, e := seat.LoadConfig(task.Home)
	if e != nil || c.Notify == nil {
		j.noticeOff = n.Since
		if e != nil || n.Status == "sending" {
			end("changed")
		}
		return
	}
	target := c.Notify.Digest()
	if n.Target != "" && target != n.Target {
		end("changed")
		return
	}
	// Bind the destination before dispatch. A crash during dispatch permits
	// one retry with the same provider key inside a five-minute window.
	j.record("notice.intent", facts{ID: task.Num(n.Since), Output: target})
	key := notice.Key(task.Instance(), *n)
	dir := task.Dir + "rounds/notice-" + task.Token()
	tree, out := dir+"/tree", dir+"/out"
	task.Mk(tree)
	task.Mk(out)
	env := append(hook.CleanEnv(true), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_OUT="+out)
	j.noticeJob = proc.Start("remind", []string{task.Self, "stage", task.ID, "remind", key}, tree, out, env, key)
}
