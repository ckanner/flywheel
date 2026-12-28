package main

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func capacityStage(key, out, tree string) error {
	var q task.Blocked
	if e := task.ReadJSON(out+"/input.json", &q); e != nil {
		return e
	}
	cfg, e := seat.LoadConfig(task.Home)
	if e != nil {
		return e
	}
	req := seat.Request{Tree: tree, Home: task.Home, User: os.Getenv("HOME"), Client: cfg.Select(q.Door, "", "")}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result := req.Availability(ctx, q.Kind)
	if e = proc.InJob("capacity", out, key); e != nil {
		return e
	}
	task.Save(out+"/report.json", result)
	return nil
}

func (j *runner) startProbe(b task.Blocked) {
	key := task.Token()
	dir := task.Dir + "rounds/probe-" + key
	tree, out := filepath.Join(dir, "tree"), filepath.Join(dir, "out")
	task.Mk(tree)
	task.Mk(out)
	task.Save(out+"/input.json", b)
	vars := append(hook.CleanEnv(true), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_OUT="+out)
	j.job = proc.Start("capacity", []string{task.Self, "stage", task.ID, "capacity", key}, tree, out, vars, key)
}

func (j *runner) finishProbe(b task.Blocked, v seat.Availability, now task.Runtime) {
	d := facts{}
	if v.Capacity.Known() {
		d.Sample = &task.Sample{Door: b.Door, Capacity: v.Capacity}
	}
	full, next := v.Capacity.Exhausted()
	if b.Kind == task.Auth && v.LoggedIn || b.Kind == task.Quota && !full && v.Capacity.Known() && covers(b.Required, v.Capacity) {
		j.record("provider.retry", d)
		return
	}
	if full {
		b.Reset = next
		if w := v.Capacity.Short; w != nil && w.Percent >= 100 {
			b.Required.Short = w
		}
		if w := v.Capacity.Week; w != nil && w.Percent >= 100 {
			b.Required.Week = w
		}
	}
	b.Start, b.Checked = now, true
	d.Block = &b
	j.record("provider.probe", d)
}

func covers(old, fresh task.Capacity) bool {
	for _, v := range [][2]*task.Window{{old.Short, fresh.Short}, {old.Week, fresh.Week}} {
		if v[0] != nil && v[0].Percent >= 100 && v[1] == nil {
			return false
		}
	}
	return true
}

func (j *runner) checkService(now task.Runtime) bool {
	if j.job != nil && j.job.Kind == "capacity" {
		if j.Service == nil || j.Stopped {
			j.cancel()
			return true
		}
		if !j.job.Done() {
			return true
		}
		var v seat.Availability
		if ok, e := j.job.Result(); ok && e == nil {
			if e = task.ReadJSON(j.job.Out+"/report.json", &v); e != nil {
				v = seat.Availability{}
			}
		}
		j.cancel()
		j.finishProbe(*j.Service, v, now)
		return true
	}
	if j.Service == nil {
		return false
	}
	b := *j.Service
	if b.Kind == task.Stalled && b.Count == 1 {
		j.record("provider.retry", facts{})
		return true
	}
	if j.job != nil {
		j.cancel()
		return true
	}
	auth := b.Kind == task.Auth || b.Kind == task.Quota
	if b.Start.Boot != now.Boot || now.ActiveMS < b.Start.ActiveMS {
		if !auth || b.Start.Boot != "" {
			b.Start = now
			j.record("provider.probe", facts{Block: &b})
			return true
		}
	}
	since := now.ActiveMS - b.Start.ActiveMS
	if !auth {
		if d := b.Delay(); d > 0 && since >= d && (j.Reopen == "" || j.Reopen == b.Stage) {
			j.record("provider.retry", facts{})
		}
		return true
	}
	// Claude quota is reported by the status line of the live session.
	// No prompt, simulated refill or extra model call is used to test it.
	if b.Kind == task.Quota && b.Door == "claude" {
		return true
	}
	if (b.Start.Boot == "" || since >= 30000) && (b.Start.Boot == "" || seat.CheckDate(b.Reset)) {
		j.startProbe(b)
	}
	return true
}
