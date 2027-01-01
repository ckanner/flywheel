package main

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/task"
)

func deliveryPage(s *task.State) bool {
	p, w := s.Delivery, s.Gate.Wait
	return p != nil && w != nil && w.Kind == "deliver" && p.Page == w.ID && w.Key != nil && p.Code == w.Key.Code
}

func (j *runner) finishIntegration(d facts, w gate.Seen) {
	s, g := j.State, j.Gate
	if s.Stage != "integrate" || !deliveryPage(s) || *g.Wait.Key != j.version(task.Snapshot{Code: w.Code, Table: w.Table}) {
		task.Check(errors.New("合成结果不属于当前交付页"))
	}
	p := *s.Delivery
	if d.Output != "" {
		if s.Outputs == nil {
			s.Outputs = map[string]string{}
		}
		s.Outputs["integrate"] = d.Output
	}
	if c := d.Certificate; c != nil && d.Problem == "" {
		if c.Stage != "integrate" || c.Key != j.flowInput().Identity() {
			task.Check(errors.New("合成收据的内容不符"))
		}
		s.Reports[j.flowInput().Slot("integrate")] = *c
		p.Status = task.Reviewed
		if p.Confirm {
			if !g.Repage(p.Page, w) {
				task.Check(errors.New("合成版本无法重新摆页"))
			}
			p.Page = g.Wait.ID
		}
	} else {
		p.Status, p.Problem = task.Refused, d.Problem
		if p.Problem == "" {
			p.Problem = "合成版本复查中断"
		}
	}
	s.Delivery, s.Stage = &p, ""
}

func (j *runner) integrationProof(t task.Snapshot, p task.Transfer) flow.Input {
	return flow.Input{Order: task.Config.Order, Instance: task.Instance(), Stage: "integrate", Reports: j.Reports, Transfer: &p,
		Key: []string{task.Num(j.Gate.Segment), task.Num(j.Gate.Contract), p.Tree, agreement.Digest(t.Table), p.Head}}
}

func (j *runner) planDelivery(p task.Delivery) {
	j.record("delivery.plan", facts{Delivery: &p})
}

// An intent names the exact ref update and is durable before attempting
// it. Inspect the target on restart, before processing any more buttons.
// Never redo an update from this recovery path.
func (j *runner) recoverDelivery() error {
	if j.Delivery == nil || j.Delivery.Status != task.Applying || j.Gate.Done {
		return nil
	}
	p := *j.Delivery
	if !deliveryPage(j.State) || task.Config.Order == "" {
		return errors.New("无法核对未完成的交付")
	}
	repo := project.Git{Dir: task.Config.Main}
	ctx := context.Background()
	verified := false
	why := "上一次交付没有确认目标位置"
	if p.Folder != "" {
		o, err := flow.Load(task.Home, task.ID, task.Config)
		if err != nil || o.Folder == nil || o.Folder.Dir != p.Folder || p.End != p.Head && p.Backup != o.Folder.Backup(p) {
			return errors.New("文件夹交付记录与批准的任务不符")
		}
		verified, err = o.Folder.Recovered(ctx, task.Home, repo, p)
		if err != nil {
			why = err.Error()
		}
	} else {
		head, err := repo.Resolve(ctx, p.Branch)
		if err != nil {
			return err
		}
		verified = head == p.End
	}
	if !verified {
		p.Status, p.Problem = task.Refused, why
		j.planDelivery(p)
		return nil
	}
	p.Status = task.Applied
	key := j.Gate.Wait.Key
	j.record("ctl.merge", facts{ID: p.Request, Message: &task.Message{Op: "merge", Args: []string{task.Num(p.Page)}}, Code: p.Code, Table: key.Table, Delivery: &p})
	return nil
}

func (j *runner) mergeApproved(d *facts) (wait bool, err error) {
	if err = flow.CheckOrigin(task.Home, task.Config.FromReport); err != nil {
		return false, err
	}
	ctx := context.Background()
	g := j.Gate
	m := d.Message
	t := task.Snapshot{Code: d.Code, Table: d.Table}
	preview := *g
	if len(m.Args) != 1 || g.Quota || j.Session != "idle" || !preview.Merge(number(m.Args[0]), gate.Seen{Code: t.Code, Table: t.Table, Session: j.Session}) {
		return false, errors.New("当前交付页、版本或返工确认不符")
	}
	if j.Stage != "" || j.job != nil {
		return true, nil
	}
	o, err := flow.Load(task.Home, task.ID, task.Config)
	if err != nil {
		return false, err
	}
	if err = validateSpec(); err != nil {
		return false, err
	}
	page, err := o.Page()
	if err != nil {
		return false, err
	}
	repo := project.Git{Dir: o.Root}
	if err = o.Folder.Live(ctx, task.Home, repo, o.Commit); err != nil {
		return false, err
	}
	if err = repo.Verify(ctx, o.Commit, o.Tree); err != nil {
		return false, err
	}
	prior := j.Delivery
	same := deliveryPage(j.State)
	if same && prior.Status == task.Refused && prior.Request == d.ID {
		return false, errors.New(prior.Problem)
	}
	proof := j.integrationProof(t, task.Transfer{Code: t.Code})
	if err = proof.FinalProof(task.Dir, t.Code, page); err != nil {
		return false, err
	}

	// Re-read the branch on each pass, including the pass after a long
	// integration run. A target rewind can also change a previously seen page.
	head, err := repo.Resolve(ctx, o.Target)
	if err != nil {
		return false, err
	}
	if o.Folder != nil && head != o.Commit {
		return false, errors.New("文件夹已有新的交付，需重新确认")
	}
	p := task.Delivery{Page: g.Wait.ID, Request: d.ID}
	if same && prior.Head == head && prior.Status == task.Reviewed {
		p.Transfer = prior.Transfer
		if p.NeedsCheck() {
			if err = j.integrationProof(t, p.Transfer).Integrated(task.Dir); err != nil {
				return false, err
			}
		}
	} else {
		p.Transfer, err = repo.Prepare(ctx, o.Target, o.Commit, t.Code, "feat: "+page.Title)
		if err != nil {
			return false, err
		}
		p.Confirm = len(g.Rework) != 0 || slices.ContainsFunc(page.Criteria, func(c agreement.Criterion) bool { return c.Kind == agreement.Human })
		if p.NeedsCheck() {
			task.PinTree(p.Tree)
			task.PinTree(p.End)
			p.Status = task.Integrating
			j.planDelivery(p)
			return true, nil
		}
		if same && prior.Status == task.Reviewed && prior.Tree != p.Tree && p.Confirm {
			p.Status = task.Reviewed
			j.record("delivery.repage", facts{Delivery: &p, Code: t.Code, Table: t.Table})
			return false, errors.New("目标分支再次变化，已更新交付页")
		}
	}
	if p.Branch != o.Target || p.From != o.Commit || p.Code != t.Code {
		return false, errors.New("交付计划已经失效")
	}
	task.PinTree(p.From)
	task.PinTree(p.End)
	// Check the live material again after all potentially slow work.
	if ready, why := j.checkPage(d); why != "" {
		j.requestWait = why
		return true, nil
	} else if !ready || d.Code != t.Code || d.Table != t.Table || j.Gate.Paused || j.Gate.Quota {
		return false, errors.New("交付页在合成期间已失效")
	}
	if blocked, _, _ := heldBack(j.State, lastLacks(&j.LastGate, task.Awake(), task.QuietWait().Milliseconds()) != "安静"); blocked || task.Orphaned() || task.ControlPending(task.Dir+"in/", false) {
		return true, nil
	}
	if err = o.CheckPeers(ctx); err != nil {
		return false, err
	}
	p.Status = task.Applying
	if o.Folder != nil {
		p.Folder = o.Folder.Dir
		if p.Head != p.End {
			p.Backup = o.Folder.Backup(p)
		}
	}
	j.planDelivery(p)
	task.Point("delivery-before-apply")
	if o.Folder == nil {
		err = repo.Apply(ctx, p.Transfer)
	} else {
		err = o.Folder.Apply(ctx, task.Home, repo, p)
	}
	if err != nil {
		// ErrMoved is returned only before any write. Keep the old review
		// available for comparison, then replan against the actual head.
		// A lost receipt, on the other hand, must never trigger a retry.
		if errors.Is(err, project.ErrMoved) {
			p.Status = task.Reviewed
			j.planDelivery(p)
			return true, nil
		}
		if resolveErr := j.recoverDelivery(); resolveErr != nil {
			return true, fmt.Errorf("合并结果待核实 %w", resolveErr)
		}
		if j.Gate.Done {
			return true, nil
		}
		return false, err
	}
	task.Point("delivery-applied")
	p.Status = task.Applied
	d.Delivery = &p
	return false, nil
}
