package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

type installResult struct {
	Key, Problem string
	Build        task.Build
}

func brief() (flow.Brief, error) { return flow.LoadBrief(task.Home, task.ID, task.Config) }
func planStage(kind, key, out, tree string) error {
	b, e := brief()
	if e != nil {
		return e
	}
	ctx := context.Background()
	switch kind {
	case "draft":
		var i flow.PlanInput
		if e = task.ReadJSON(out+"/input.json", &i); e != nil {
			return e
		}
		if i.Key() != key || i.Instance != task.Instance() {
			return errors.New("约定评审已过期")
		}
		job := flow.Job{Input: flow.Input{Instance: i.Instance, Retry: i.Retry, Allowance: i.Allowance}, Spec: task.Config, Dir: task.Dir, Source: tree, Out: out, User: os.Getenv("HOME"), Home: task.Home, Binary: task.Self}
		rep, e := job.RunPlan(ctx, b, i)
		if e != nil {
			rep.Hold = e.Error()
		}
		if e = proc.InJob(kind, out, key); e != nil {
			return e
		}
		task.Save(out+"/report.json", rep)
	case "approve":
		var g flow.Grant
		if e = task.ReadJSON(out+"/input.json", &g); e != nil {
			return e
		}
		if g.Key() != key || g.Instance != task.Instance() {
			return errors.New("批准已过期")
		}
		result := installResult{Key: key}
		result.Build, e = b.Install(ctx, task.Home, task.Dir, g)
		if e != nil {
			result.Problem = e.Error()
		}
		if e = proc.InJob(kind, out, key); e != nil {
			return e
		}
		task.Save(out+"/report.json", result)
	default:
		return errors.New("未知的规划步骤")
	}
	return nil
}
func (j *runner) draftJob() (kind, key string, in any) {
	p := j.Plan
	if p.Phase == task.PlanReview {
		i := flow.PlanInput{SplitFrom: p.SplitFrom, Replaces: p.Board.Active(), Retry: j.retryKind("draft"), Allowance: j.callsLeft(), Brief: task.Config.Brief, Instance: task.Instance(), Draft: p.Version, Prior: p.Report, Round: p.Round}
		return "draft", i.Key(), i
	}
	if p.Phase == task.PlanInstalling {
		g := flow.Grant{Instance: task.Instance(), Brief: task.Config.Brief, Report: p.Report, Version: p.Version, Revision: p.Revision, ChoiceID: p.ChoiceID, Choices: p.Choices, Automatic: p.Automatic, Level: p.Level}
		return "approve", g.Key(), g
	}
	return "", "", nil
}
func (j *runner) startDraft(kind, key string, input any) error {
	dir := task.Dir + "rounds/" + task.Num(j.Plan.Round) + "/" + kind + "-" + task.Token()
	tree, out := dir+"/tree", dir+"/out"
	// Use the immutable object, not either user's open worktree.
	handed := false
	defer func() {
		if !handed {
			removeTree(tree)
		}
	}()
	if kind == "draft" {
		if e := (task.Snapshot{Code: task.Config.Base}).Freeze(tree); e != nil {
			return e
		}
	} else {
		task.Mk(tree)
	}
	task.Mk(out)
	task.Save(out+"/input.json", input)
	vars := append(hook.CleanEnv(true), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_OUT="+out)
	cmd := []string{task.Self, "stage", task.ID, kind, key}
	handed = true
	j.job = proc.Start(kind, cmd, tree, out, j.callEnv(vars), key)
	return nil
}
func (j *runner) finishDraft(b flow.Brief, p *task.PlanState) (*task.Build, error) {
	job := j.job
	ok, e := job.Result()
	if !ok || e != nil {
		return nil, fmt.Errorf("规划步骤未完成 %w", errors.Join(e, errors.New(job.Kind)))
	}
	if job.Kind == "approve" {
		var v installResult
		if e = task.ReadJSON(job.Out+"/report.json", &v); e != nil {
			return nil, e
		}
		if v.Key != job.Key {
			return nil, errors.New("批准回执已失效")
		}
		if v.Problem != "" {
			return nil, errors.New(v.Problem)
		}
		spec := task.Config
		v.Build.Team = spec.Team
		spec.Activate(&v.Build)
		o, err := flow.Load(task.Home, task.ID, spec)
		if err != nil {
			return nil, err
		}
		if b.Amendment != "" && o.Map == nil {
			if err = j.bindAmendment(o, b, p); err != nil {
				return nil, err
			}
		}
		if o.Map != nil {
			if o.Parent != p.Board.Active() || v.Build.Brief != b.Digest() || o.Automatic {
				return nil, errOldPanel
			}
			page, e := o.Page()
			if e != nil {
				return nil, e
			}
			board, e := p.Board.Adopt(task.Instance(), o.Digest(), o.Map.Map, page)
			if e != nil {
				return nil, e
			}
			p.Board, p.Phase, p.Problem, p.Feedback, p.Response, p.Sent = board, task.PlanManaging, "", "", false, false
			return nil, nil
		}
		if p.Board != nil {
			return nil, errOldPanel
		}
		if (b.Amendment == "" && o.Version != j.Gate.Contract) || o.Automatic != p.Automatic || o.ReviewID == "" || v.Build.Brief != b.Digest() {
			return nil, errors.New("批准与任务不符")
		}
		p.Signed = o.SignedID()
		p.Phase, p.Problem = task.PlanApproved, ""
		return &v.Build, nil
	}
	var r flow.PlanReport
	if e = task.ReadJSON(job.Out+"/report.json", &r); e != nil {
		return nil, e
	}
	if r.Input.Key() != job.Key || r.Input.Draft != p.Version {
		return nil, errors.New("评审回执已失效")
	}
	if e = r.Save(task.Dir); e != nil {
		return nil, e
	}
	p.Calls += len(r.Calls)
	if r.Fault == nil && len(r.Calls) > 0 {
		p.Report = r.ID()
	}
	if e = b.Live(p.Version); e != nil {
		p.Phase, p.Problem = task.Chatting, e.Error()
		return nil, nil
	}
	if r.Fault != nil {
		if r.Fault.Kind != task.Budget {
			p.Calls++
		}
		return nil, r.Fault
	}
	if r.Hold != "" {
		return nil, errors.New(r.Hold)
	}
	if len(r.Blocks) > 0 {
		p.Phase, p.Response, p.Sent = task.Chatting, true, false
		p.Feedback = strings.Join(r.Blocks, "\n")
		p.Problem = "请按评审意见补充草稿"
		return nil, nil
	}
	v, e := b.Proposal(task.Home, r, false, "")
	if e != nil {
		return nil, e
	}
	p.Phase, p.Revision, p.ChoiceID, p.Problem, p.Feedback = task.PlanWaiting, r.Revision, v.Revision, "", ""
	page, e := agreement.Parse(v.Order.Raw)
	if e != nil {
		return nil, e
	}
	if b.Unattended && task.Config.Team == nil && len(v.Order.Before.Questions) == 0 && page.CanStart(v.Order.Project, agreement.Permission{First: v.Order.Version == 1, ExplicitUnattended: true, BaselineClear: true}) {
		if e = checkClients(v.Order.Developer, v.Order.Reviewer); e == nil {
			approved, err := b.Proposal(task.Home, r, true, "")
			if err != nil {
				return nil, err
			}
			p.Phase, p.Automatic, p.ChoiceID = task.PlanInstalling, true, approved.Revision
		} else {
			p.Problem = e.Error()
		}
	}
	return nil, nil
}
func (j *runner) runDraft(b flow.Brief, p *task.PlanState) (*task.Build, error) {
	kind, key, in := j.draftJob()
	if j.job != nil && (j.job.Kind != kind || j.job.Key != key) {
		j.cancel()
		return nil, nil
	}
	if j.job == nil {
		return nil, j.startDraft(kind, key, in)
	}
	if !j.job.Done() {
		return nil, nil
	}
	defer j.cancel()
	return j.finishDraft(b, p)
}

func (j *runner) sendPlan(b flow.Brief, p *task.PlanState) error {
	if j.job != nil {
		if j.job.Kind != "queue" || !strings.HasPrefix(j.job.Key, "plan/") {
			j.cancel()
			return nil
		}
		if !j.job.Done() {
			return nil
		}
		defer j.cancel()
		ok, e := j.job.Result()
		if e != nil {
			return e
		}
		if !ok {
			return errors.New("规划反馈投递失败，请检查规划客户端")
		}
		p.Sent = true
		return nil
	}
	if !p.Response || p.Sent || p.Turn != "" {
		return nil
	}
	r := j.seat("plan", 1)
	if !r.Alive() || j.PlanThread == "" {
		return nil
	}
	note := p.Feedback
	if v := p.Board; v != nil && v.Audit == "missing" && p.Phase == task.Chatting {
		rows, e := flow.ViewAudit(task.Dir, task.Instance(), v.Revision, v.Proof)
		if e != nil {
			return e
		}
		note += auditReasons(rows)
	}
	if e := b.Feedback(b.FeedbackFor(p.Version, note)); e != nil {
		return e
	}
	if task.Config.Planner().Door == "codex" {
		j.job = hook.PlanQueue(j.State, r)
		return nil
	}
	ok, e := hook.PlanKnock(j.State, r)
	if ok {
		p.Sent = true
	}
	return e
}

func (j *runner) pollDraft(v map[string]bool) {
	if j.Plan.Phase == task.PlanManaging {
		j.pollMap(v)
		return
	}
	if j.Gate.Paused || j.Gate.Quota || j.Mailbox != "" {
		if j.job != nil {
			j.cancel()
		}
		return
	}
	if j.job != nil && j.job.Kind != "draft" && j.job.Kind != "approve" && !(j.job.Kind == "queue" && strings.HasPrefix(j.job.Key, "plan/")) {
		j.cancel()
		return
	}
	if !j.lookClients(v) || j.Gate.Paused || j.Cleanup {
		return
	}
	p := *j.Plan
	b, e := brief()
	var build *task.Build
	switch {
	case e != nil:
	case p.Phase == task.PlanReview || p.Phase == task.PlanInstalling:
		build, e = j.runDraft(b, &p)
	case p.Phase == task.PlanHeld:
		return
	default:
		if j.job != nil || p.Response && !p.Sent {
			e = j.sendPlan(b, &p)
			break
		}
		if j.planNext > task.Awake() {
			return
		}
		j.planNext = task.Awake() + 500
		if p.Phase == task.PlanWaiting {
			if err := b.Live(p.Version); err != nil {
				p.Phase, p.Problem = task.Chatting, err.Error()
			}
		} else if p.Turn == "" {
			d, err := b.ReadDraft()
			if err != nil && !os.IsNotExist(err) {
				e = err
				break
			}
			if err == nil && d.Digest() != p.Version {
				p.Version, p.Problem, p.Feedback = d.Digest(), "", ""
				p.Response, p.Sent = false, false
				if _, err = b.Validate(d); err != nil {
					p.Feedback, p.Problem, p.Response = err.Error(), err.Error(), true
				}
			}
			if err == nil && b.Unattended && b.Ready() && !p.Response && p.Feedback == "" && p.Problem == "" {
				if err = b.Freeze(task.Dir, d); err != nil {
					e = err
					break
				}
				submitPlan(&p, d.Digest())
			}
		}
	}
	var fail *task.Failure
	if errors.As(e, &fail) {
		j.record("plan.change", facts{Plan: &p, ID: "draft", Sample: &task.Sample{Door: fail.Door, Fault: fail}})
		return
	}
	if e != nil {
		p.Phase, p.Problem = task.PlanHeld, e.Error()
	}
	if build != nil || string(task.JSON(p)) != string(task.JSON(j.Plan)) {
		j.record("plan.change", facts{Plan: &p, Build: build})
	}
}
