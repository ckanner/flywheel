package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func (j *runner) flowInput() flow.Input {
	i := flow.Input{Retry: j.retryKind(j.Stage), Allowance: j.callsLeft(), Order: task.Config.Order, Instance: task.Instance(), Stage: j.Stage, Key: j.jobKey(), Reports: j.Reports}
	if j.Stage == "integrate" {
		p := j.Delivery.Transfer
		i.Transfer = &p
	}
	if j.Stage == "appeal" || j.Stage == "verify" {
		d := j.Dispute
		i.Dispute = &d
	}
	return i
}

// A direct invocation cannot adopt a receipt. It must also fail before
// reading a model request, opening the repository or running any commands.
func stage(args []string) error {
	if len(args) != 2 {
		return errors.New("缺少检查登记")
	}
	kind, key := args[0], args[1]
	out := os.Getenv("FW_OUT")
	if !strings.HasPrefix(out, task.Dir+"rounds/") || filepath.Clean(out) != out || filepath.Base(out) != "out" {
		return errors.New("检查目录无效")
	}
	if err := proc.InJob(kind, out, key); err != nil {
		return err
	}
	task.LoadSpec()
	tree := filepath.Join(filepath.Dir(out), "tree")
	if kind == "remind" {
		return reminderStage(key, out)
	}
	if kind == "facts" || kind == "report" || kind == "report-review" {
		return studyStage(kind, key, out, tree)
	}
	if kind == "inspect" {
		return inspectStage(key, out, tree)
	}
	if kind == "capacity" {
		return capacityStage(key, out, tree)
	}
	if kind == "publish" {
		return publishStage(key, out, tree)
	}
	if kind == "part" {
		return partStage(key, out, tree)
	}
	if kind == "draft" || kind == "approve" {
		return planStage(kind, key, out, tree)
	}
	var input flow.Input
	if err := task.ReadJSON(out+"/input.json", &input); err != nil {
		return err
	}
	if !input.Valid() || input.Stage != kind || input.Identity() != key || input.Instance != task.Instance() || input.Order != task.Config.Order {
		return errors.New("检查已过期")
	}
	cwd, e := os.Stat(".")
	if e != nil {
		return e
	}
	st, e := os.Stat(tree)
	if e != nil || !os.SameFile(cwd, st) {
		return errors.New("不在登记的候选副本中")
	}
	job := flow.Job{Input: input, Spec: task.Config, Dir: task.Dir, Source: tree, Out: out, User: os.Getenv("HOME"), Home: task.Home, Binary: task.Self,
		RestoreTree: func(code, path string) error { return (task.Snapshot{Code: code}).Freeze(path) }}
	rec, err := job.Run(context.Background())
	if err != nil {
		return err
	}
	if err = proc.InJob(kind, out, key); err != nil {
		return err
	}
	return rec.Save(out, input)
}
func (j *runner) readReceipt(d *facts, out string) error {
	input := j.flowInput()
	record, cert, err := flow.Inspect(task.Dir, out, input)
	if err != nil {
		return err
	}
	if record.Hold != "" {
		d.Attempted = len(record.Calls)
		if record.Fault != nil {
			d.Sample = &task.Sample{Door: record.Fault.Door, Fault: record.Fault}
			if record.Fault.Kind != task.Budget {
				d.Attempted++
			}
		}
		d.HoldStage = true
		if record.Fault == nil {
			d.Problem = record.Hold
		}
		return nil
	}
	if record.Stage == "integrate" || record.Stage == "review" {
		order, err := flow.Load(task.Home, task.ID, task.Config)
		if err != nil {
			return err
		}
		if err = record.CheckOperations(order, task.Config, input); err != nil {
			return err
		}
	}
	if record.Stage == "integrate" {
		d.Certificate = &cert
		return nil
	}
	r := result{Proof: record.Proof, Kept: record.Kept}
	var list []issue
	for _, f := range record.Failures() {
		list = append(list, issue{ID: f.ID, Text: f.Text})
	}
	switch record.Stage {
	case "check":
		if record.Checks == nil {
			return errors.New("缺少检查明细")
		}
		order, e := flow.Load(task.Home, task.ID, task.Config)
		if e != nil {
			return e
		}
		page, e := order.Page()
		if e != nil {
			return e
		}
		d.Measurements, e = readings(page.ForSegment(j.Gate.Segment), order.Project, order.Before, *record.Checks)
		if e != nil {
			return e
		}
		r.Fails = append([]issue{}, list...)
	case "review":
		r.Open = append([]issue{}, list...)
	}
	if err = r.check(record.Stage); err != nil {
		return fmt.Errorf("%s 结果无效 %w", record.Stage, err)
	}
	d.Certificate = &cert
	d.Result = &r
	return nil
}

func adopt(s *task.State, d facts) error {
	c := d.Certificate
	if c == nil {
		return nil
	}
	stage := s.Stage
	prefix := task.Num(s.Gate.Segment) + "/" + task.Num(s.Gate.Contract) + "/"
	if c.Stage != stage || !strings.HasPrefix(c.Key, prefix+d.Code+"/") || d.Result == nil {
		return errors.New("检查事件版本不符")
	}
	if s.Reports == nil {
		s.Reports = map[string]task.Certificate{}
	}
	s.Reports[prefix+stage] = *c
	if stage == "appeal" {
		s.Reports[prefix+"review"] = *c
	}
	return nil
}
func (j *runner) protectReports(keep map[string]bool) {
	if task.Config.Order == "" {
		return
	}
	keep[task.Config.Base] = true
	if deliveryPage(j.State) || j.Delivery != nil && j.Delivery.Status == task.Applied {
		keep[j.Delivery.From] = true
		keep[j.Delivery.Code] = true
		keep[j.Delivery.Tree] = true
		keep[j.Delivery.End] = true
	}
	for _, c := range j.Reports {
		for _, p := range c.Pins {
			if p != "" {
				keep[p] = true
			}
		}
	}
}
func validateSpec() error {
	if task.Config.SignedPart != "" && (task.Config.Order == "" || task.Config.Brief != "" || task.Config.Inquiry != nil) {
		return errors.New("签收任务缺少批准")
	}
	if task.Config.Inquiry != nil {
		return flow.ValidateInquiry(task.Home, task.ID, task.Config)
	}
	if task.Config.Brief != "" && task.Config.Order == "" {
		if task.Config.Segments != 1 || len(slices.Concat(task.Config.Check, task.Config.Review, task.Config.Verify, task.Config.Appeal)) != 0 {
			return errors.New("规划不能预先指定开发步骤")
		}
		b, e := brief()
		if e != nil {
			return e
		}
		if b.Base.Tree != task.Config.Tree || !b.Planner.Native {
			return errors.New("规划客户端和工作树不符")
		}
		return nil
	}
	if task.Config.Order == "" {
		return nil
	}
	o, e := flow.Load(task.Home, task.ID, task.Config)
	if e != nil {
		return e
	}
	if len(slices.Concat(task.Config.Check, task.Config.Review, task.Config.Appeal, task.Config.Verify)) != 0 {
		return errors.New("已批准的任务不能另外指定检查或评审程序")
	}
	if o.Map != nil {
		return errors.New("总图没有开发任务")
	}
	if task.Config.SignedPart != "" {
		if o.Part == nil || o.SignedID() != task.Config.SignedPart {
			return errors.New("签收稿件不符")
		}
		return nil
	}
	page, e := task.ReadFile(task.Work("task.md"), 1<<20)
	if e != nil {
		return e
	}
	if string(page) != o.Raw {
		return errors.New("工作树中没有本次批准的原始约定")
	}
	return nil
}
