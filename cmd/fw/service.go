package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// account consumes exactly the rows included with a cursor advance, even
// when a hook caused that read. Rewatching an existing range is not usage.
func (j *runner) account(e *event) {
	s, d := j.State, e.Data
	if e.Kind == "provider.retry" {
		if d.Sample != nil {
			j.sample("probe", d.Sample, d.Runtime, task.Moment{})
		}
		j.recoverService(false)
		return
	}
	if e.Kind == "provider.probe" && d.Block != nil && s.Service != nil {
		s.Service = d.Block
	}
	if e.Kind == "provider.reopen" && d.Block != nil {
		s.Retrying = d.Block
		s.Reopen = d.Block.Stage
		return
	}
	if e.Kind == "provider.block" && d.Block != nil {
		s.Service = d.Block
		holdAt(s, "provider", true, zeroIfNil(d.Moment))
	}
	stamp := zeroIfNil(d.Moment)
	if d.Session != nil {
		v := d.Session.Event
		stamp = d.Session.Obs.Now
		for _, lines := range [][]chatLine{v.PreLines, v.PathLines, v.SwitchLines} {
			for _, l := range lines {
				j.sample("dev", l.Sample, d.Runtime, stamp)
			}
		}
	}
	if m := d.Message; m != nil && m.Sample != nil && strings.HasPrefix(e.Kind, "hook.") {
		stage := "dev"
		if e.Kind == "hook.plan" {
			stage = "plan"
		}
		j.sample(stage, m.Sample, d.Runtime, task.Moment{Boot: m.Boot, Born: m.Born})
	}
	if d.Sample != nil && e.Kind == "provider.meter" && d.Sample.Door == "claude" && d.Sample.Capacity.Known() && s.Service != nil && s.Service.Kind == task.Quota && s.Service.Door == "claude" && (d.ID == "dev" || d.ID == "plan") {
		if full, _ := d.Sample.Capacity.Exhausted(); !full && covers(s.Service.Required, d.Sample.Capacity) {
			j.recoverService(false)
		}
	}
	if d.Sample != nil {
		stage := "dev"
		if d.ID == "plan" || e.Kind == "plan.change" {
			stage = "plan"
		}
		if d.ID == "draft" {
			stage = "draft"
		}
		if strings.HasSuffix(e.Kind, ".result") {
			stage = strings.TrimSuffix(e.Kind, ".result")
		}
		j.sample(stage, d.Sample, d.Runtime, stamp)
	}
	if b := s.Retrying; b != nil && s.Service == nil {
		switch {
		case d.Certificate != nil && d.Certificate.Stage == b.Stage:
			s.Retrying = nil
		case b.Stage == "draft" && e.Kind == "plan.change" && d.Sample == nil && s.Plan != nil && s.Plan.Phase != task.PlanReview:
			s.Retrying = nil
		case b.Stage == "dev" && e.Kind == "end" && d.Session != nil && d.Session.Event.LineHow == "done" && d.Sample == nil:
			s.Retrying = nil
		case b.Stage == "plan" && e.Kind == "hook.plan" && d.Message != nil && d.Message.PlanEvent == "stop" && d.Message.Error == "":
			s.Retrying = nil
		}
	}
}

func (j *runner) sample(stage string, x *task.Sample, clock *task.Runtime, at task.Moment) {
	if x == nil || x.Door == "" {
		return
	}
	s := j.State
	if s.Meters == nil {
		s.Meters = map[string]task.Sample{}
	}
	last := s.Meters[x.Door]
	last.Door = x.Door
	if x.Capacity.Known() {
		last.Capacity = x.Capacity
	}
	if x.Tokens != nil {
		t := *x.Tokens
		if before := last.Tokens; before != nil {
			if t.Context == nil {
				t.Context = before.Context
			} else if t.Input == nil && t.Output == nil && t.CacheRead == nil && t.CacheWrite == nil {
				t.Input, t.Output, t.CacheRead, t.CacheWrite = before.Input, before.Output, before.CacheRead, before.CacheWrite
			}
		}
		last.Tokens = &t
	}
	s.Meters[x.Door] = last
	if x.Fault == nil || s.Stopped || s.Gate.Done {
		return
	}
	f := *x.Fault
	if f.Kind == task.Limited || f.Kind == task.Quota {
		if full, reset := last.Capacity.Exhausted(); full {
			f.Kind, f.Reset = task.Quota, max(f.Reset, reset)
		}
	}
	if s.Service != nil {
		return
	}
	b := task.Blocked{Failure: f, Stage: stage, Count: 1}
	if f.Kind == task.Quota {
		b.Required = last.Capacity
	}
	if p := s.Retrying; p != nil && p.Stage == stage && p.Door == x.Door && p.Kind == b.Kind {
		b.Count += p.Count
	}
	if clock != nil {
		b.Start = *clock
	}
	s.Service = &b
	holdAt(s, "provider", true, at)
}

func (j *runner) recoverService(manual bool) {
	s := j.State
	b := s.Service
	if b == nil {
		return
	}
	s.Service = nil
	if b.Kind == task.Budget && s.Usage != nil {
		s.Granted = s.Usage.Spent()
	}
	s.Retrying = b
	if manual {
		s.Retrying = nil
	}
	holdAt(s, "provider", false, task.Moment{})
	if b.Stage == "dev" || b.Stage == "plan" {
		s.Reopen = b.Stage
		if b.Kind == task.ContextFull {
			if b.Stage == "dev" {
				s.NewThread = true
			} else {
				s.PlanThread = ""
			}
		}
	}
}

const renewBudgetLabel = "再给同样额度"

// Use the task's frozen limits, including the same defaults as guardUsage.
func budgetPrompt(l *task.Limits) string {
	if l == nil {
		return "按原上限重新计算工作时间和调用次数，继续？"
	}
	n := l.Filled()
	return fmt.Sprintf("重新授予工作时间 %d 秒、调用次数 %d 次？", n.Work, n.Calls)
}

func providerText(b *task.Blocked) string {
	s := b.Failure.Error()
	switch {
	case b.Kind == task.Quota:
		if b.Reset > 0 {
			s += " · " + time.Unix(b.Reset, 0).Local().Format("01-02 15:04 MST") + " 到点复查"
		} else {
			s += " · 恢复时间未知"
		}
	case b.Kind == task.Auth:
		s += " · 请在官方客户端登录"
	case b.Delay() > 0:
		s += fmt.Sprintf(" · %d 秒后重试", b.Delay()/1000)
	}
	return s
}
func (j *runner) retryKind(stage string) string {
	if b := j.Retrying; b != nil && b.Stage == stage {
		return b.Kind
	}
	return ""
}
