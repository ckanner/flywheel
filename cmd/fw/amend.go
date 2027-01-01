package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

// prepareAmend is called only for a new request. Replay consumes the
// prepared brief and instructions from the event, with no filesystem reads.
func (j *runner) prepareAmend(d *facts) error {
	g, m := j.Gate, d.Message
	if task.Config.Order == "" || j.Stopped || g.Done || j.Planning() || g.Paused || g.Quota || j.Cleanup || j.Mailbox != "" || len(j.Held) > 0 || len(m.Args) != 2 || m.Args[0] != task.Num(g.Contract) || j.Delivery != nil && j.Delivery.Status == task.Applying {
		return errors.New("当前不能修改这一版约定")
	}
	b, e := flow.Amend(context.Background(), task.Home, task.ID, task.Config, m.Args[1])
	if e != nil {
		return e
	}
	planner := b.Planner
	if task.Config.Team != nil && task.Config.Team.Plan != nil {
		planner = task.Config.Planner()
	}
	if e = checkClients(planner); e != nil {
		return e
	}
	if b.Base.Version != g.Contract {
		return errOldPanel
	}
	build := task.Config.Build()
	build.Brief, build.Plan = b.Digest(), &b.Planner
	p := task.PlanState{Phase: task.Chatting, Feedback: m.Args[1], Response: true, Problem: "正在商量改动"}
	if j.Plan != nil {
		p.Round, p.Report, p.Calls = j.Plan.Round, j.Plan.Report, j.Plan.Calls
	}
	// A new planner receives its instructions before the first SessionStart.
	if e = b.Feedback(b.FeedbackFor("", m.Args[1])); e != nil {
		return e
	}
	d.Build, d.Plan = &build, &p
	return nil
}

func (j *runner) enterAmend(d *facts, w gate.Seen) bool {
	if d.Plan == nil || d.Build == nil || d.Build.Order != task.Config.Order || d.Build.Brief == "" || j.Planning() || j.Gate.Paused || j.Gate.Quota {
		return false
	}
	g := j.Gate
	// Run the existing pause rule to void a pending knock. Keep the old
	// page on file until approval, with all its actions disabled.
	g.Pause()
	if a := g.Wait; a != nil && a.Key != nil {
		w.Code, w.Table = a.Key.Code, a.Key.Table
	}
	g.Step(w)
	g.Paused = false
	j.Stage = ""
	b, p := *d.Build, *d.Plan
	j.CurrentBuild, j.Plan = &b, &p
	task.Config.Activate(&b)
	return true
}

func (j *runner) bindAmendment(o flow.Order, b flow.Brief, p *task.PlanState) error {
	if o.Parent != task.Config.Order || b.Base.Digest() != o.Parent || o.Version != j.Gate.Contract+1 || o.Automatic {
		return errors.New("修订版已过期")
	}
	i := flow.Input{Instance: task.Instance(), Reports: j.Reports}
	_, pending, err := i.Inherit(task.Home, task.Dir, o, j.Gate.Segment)
	if err != nil {
		return err
	}
	p.Removed = slices.Clone(pending.Dropped)
	var text strings.Builder
	fmt.Fprintf(&text, "已重新批准第 %d 版，重读 .fw/task.md。用户改动说明 %s。", o.Version, b.Amendment)
	for _, c := range o.Changes {
		if c.How != "没变" {
			fmt.Fprintf(&text, " %s %s %s", c.From, c.How, c.To)
		}
	}
	p.Change = text.String()
	return nil
}

func (j *runner) changedPlan(p task.PlanState) {
	g := j.Gate
	g.ContractChanged(p.Removed, gate.Seen{})
	j.Stage, j.Delivery = "", nil
	j.Question, j.QuestionFile = task.Request{}, nil
	j.Dispute, j.DisputeFile, j.DisputeKey, j.Proof = task.Request{}, nil, nil, ""
	j.Texts["contract "+task.Num(g.Contract)] = p.Change
}
