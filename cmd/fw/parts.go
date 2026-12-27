package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

type partInput struct {
	Instance, Brief, Retry string
	Allowance              *int
	Board                  *atlas.Board
}

func (i partInput) key() string { return agreement.Digest(string(task.JSON(i))) }

type partResult struct {
	Carry                                         *atlas.Carry
	Refresh                                       bool
	Key, Problem, Message, Order, Instance, Proof string
	Missing                                       []string
	Review                                        flow.PartResult
	Calls                                         int
	Fault                                         *task.Failure
}
type child struct {
	spec            task.Spec
	inst, dir, view string
	order           flow.Order
	state           *task.State
}

// A child may have changed its own approved contract. Always bind the
// immutable opening first, then resolve the currently installed version.
func readChild(home, parent, instance string, p *atlas.Part) (child, error) {
	var c child
	if p.Task == "" || p.Slot != p.Task || !filepath.IsLocal(p.Task) || filepath.Base(p.Task) != p.Task {
		return c, errOldPanel
	}
	c.dir = filepath.Join(home, "tasks", p.Task)
	st, e := os.Lstat(c.dir)
	if e != nil {
		return c, e
	}
	if !st.IsDir() || paletteRead(c.dir, "mailbox.json", &c.inst) != nil || !task.ValidInstance(c.inst) || p.Instance != "" && c.inst != p.Instance || paletteRead(c.dir, "spec.json", &c.spec) != nil || p.Order != "" && c.spec.Order != p.Order {
		return c, errOldPanel
	}
	order, e := flow.Load(home, p.Task, c.spec)
	if e != nil || order.Part == nil || order.Part.Block != p.ID || order.Part.Instance != instance || order.Part.Parent != parent {
		return c, errOldPanel
	}
	c.order = order
	var s published
	if e = paletteRead(c.dir, "state.json", &s); e != nil {
		if os.IsNotExist(e) && p.Instance == "" {
			return c, nil
		}
		return c, errOldPanel
	}
	if s.State == nil || s.Gate == nil {
		return c, errOldPanel
	}
	c.spec.Activate(s.CurrentBuild)
	if c.spec.Order != order.Digest() {
		c.order, e = flow.Load(home, p.Task, c.spec)
		if e != nil || c.order.Part == nil || *c.order.Part != *order.Part {
			return c, errOldPanel
		}
	}
	c.state = s.State
	c.view = pageVersion(c.inst, c.spec.Version(), c.state)
	var again string
	if paletteRead(c.dir, "mailbox.json", &again) != nil || again != c.inst {
		return c, errOldPanel
	}
	return c, nil
}
func candidate(inst, order string, page int, code string) string {
	return agreement.Digest(string(task.JSON([]any{inst, order, page, code})))
}
func mapHold(parent, instance string, p *atlas.Part) string {
	return "map:" + agreement.Digest(parent+"/"+instance+"/"+p.Task)
}

func (c child) observe(p *atlas.Part, x atlas.Block, parent, instance string, now int64) error {
	s := c.state
	if s == nil {
		return nil
	}
	g := s.Gate
	p.View, p.Original = c.view, c.spec.Order
	if p.Changed && s.Parked != nil {
		p.State, p.Held, p.Manual, p.Message = "running", true, false, "正在移交原改动"
		return nil
	}
	if s.Stopped {
		p.State, p.Message = "stopped", "子任务已停，恢复、重排或取消"
		return nil
	}
	if s.Finished() {
		if x.Completion == "design" && s.Plan != nil && s.Plan.Signed != "" && s.Plan.Signed == c.order.SignedID() && s.Plan.Signed == c.spec.SignedPart {
			p.State, p.Candidate, p.Message = "done", s.Plan.Signed, "已签收"
			return nil
		}
		d := s.Delivery
		if !g.Done || d == nil || d.Status != task.Applied || d.Code == "" || d.End == "" || d.Tree == "" || x.Completion == "design" {
			return errors.New("子任务没有约定的交付回执")
		}
		p.State, p.Tree, p.End, p.Page = "done", d.Tree, d.End, d.Page
		p.Candidate = candidate(c.inst, c.spec.Order, d.Page, d.Tree)
		p.Message = "已合并"
		if s.Delivery != nil && s.Delivery.Folder != "" {
			p.Message = "已交付到文件夹"
		}
		if x.Completion == "observe" {
			p.State, p.Message = "observe", x.What
			if p.Due == 0 {
				p.Due = now + int64(x.Days)*86400000
			}
		}
		return nil
	}
	p.Manual = g.Paused && (s.MapHold != mapHold(parent, instance, p) || p.Changed && (s.Turn != "" || len(s.Held) > 0 || g.Quota || s.Planning()))
	p.Held = g.Paused
	p.State, p.Tree, p.Candidate, p.Page = "running", "", "", 0
	if p.Manual {
		p.Message = "手动暂停或有问题待处理"
		return nil
	}
	if !p.Changed && !p.Held {
		p.Message = ""
	}
	if w := g.Wait; w != nil && w.Kind == "deliver" && w.Key != nil && !s.Planning() && !g.Quota && !g.Paused && s.Stage == "" && s.Service == nil {
		p.State, p.Tree, p.Page = "candidate", w.Key.Code, w.ID
		if d := s.Delivery; d != nil && d.Page == w.ID && d.Status == task.Reviewed && d.Code == w.Key.Code {
			p.Tree = d.Tree
		}
		p.Candidate = candidate(c.inst, c.spec.Order, w.ID, p.Tree)
	}
	return nil
}

// Run every operation through the child's public mailbox with the exact
// displayed view. The parent never writes the child's event log or state.
func invokePart(ctx context.Context, version string, argv ...string) error {
	h := host.Load()
	ctx, cancel := context.WithTimeout(ctx, 95*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, task.Self, append([]string{"ctl"}, argv...)...)
	c.Dir = task.Home
	c.Env = append(slices.DeleteFunc(hook.CleanEnv(), func(s string) bool { return strings.HasPrefix(s, "FW_OUT=") }),
		"FW_HOME="+task.Home, "REX_SERVER="+h.Server, "FW_HOST="+h.Mode, "FW_REX="+h.Rex, panelEnv+"="+version)
	c.WaitDelay = time.Second
	if e := c.Run(); e != nil {
		return fmt.Errorf("子任务 %s 未确认 %s，请核对最新一页 %w", argv[1], argv[0], e)
	}
	return nil
}
func openPart(ctx context.Context, j flow.Job, b flow.Brief, m flow.Order, in partInput, p *atlas.Part, out string) (string, string, error) {
	exists := func() (string, string, error) {
		c, e := readChild(j.Home, m.Task, in.Instance, p)
		if e != nil {
			return "", "", e
		}
		var spec task.Spec
		if paletteRead(c.dir, "spec.json", &spec) != nil {
			return "", "", errOldPanel
		}
		o, e := flow.Load(j.Home, p.Slot, spec)
		if e != nil || o.Part == nil || o.Part.Revision != in.Board.Revision {
			return "", "", errOldPanel
		}
		v, e := j.VerifiedPart(b, m, in.Board, p.ID)
		if e != nil || v.Order.ReviewID != o.ReviewID || v.Order.Raw != o.Raw || o.Root != v.Order.Root {
			return "", "", errOldPanel
		}
		return c.inst, spec.Order, nil
	}
	if inst, id, e := exists(); !os.IsNotExist(e) {
		return inst, id, e
	}
	spec, e := j.AuthorizePart(ctx, b, m, in.Board, p.ID)
	if e != nil {
		return "", "", e
	}
	o, e := flow.Load(j.Home, p.Slot, spec)
	if e != nil {
		return "", "", e
	}
	if spec.SignedPart == "" {
		if e = checkClients(o.Developer, o.Reviewer); e != nil {
			return "", "", e
		}
	}
	path := filepath.Join(out, "approved.spec")
	task.Save(path, spec)
	if e = proc.InJob("part", out, in.key()); e != nil {
		return "", "", e
	}
	sent := invokePart(ctx, "", "open", p.Task, path)
	inst, id, e := exists()
	if e != nil {
		return "", "", errors.Join(e, sent)
	}
	return inst, id, nil
}
func sendPart(ctx context.Context, in partInput, o flow.Order, out string) error {
	op := in.Board.Operation
	p := in.Board.Part(op.ID)
	c, e := readChild(task.Home, task.ID, in.Instance, p)
	if e != nil || c.state == nil {
		return errOldPanel
	}
	if c.state.Finished() {
		if op.Kind == "ship" && c.state.Delivery != nil && c.state.Delivery.Status == task.Applied {
			return nil
		}
		return errOldPanel
	}
	if op.Kind == "hold" && c.state.Gate.Paused {
		return nil
	}
	if op.Kind == "recheck" && !c.state.Gate.Paused {
		return nil
	}
	if c.view != p.View {
		return errOldPanel
	}
	args := []string{}
	switch op.Kind {
	case "ship":
		w := c.state.Gate.Wait
		if w == nil || w.Kind != "deliver" || w.Key == nil || w.ID != p.Page || p.Candidate != candidate(c.inst, c.spec.Order, w.ID, p.Tree) {
			return errOldPanel
		}
		if op.Joint != nil {
			expected, e := in.Board.Joint(o.Map.Map, p.ID, op.Next)
			if e != nil || !op.Joint.Valid(expected) {
				return errOldPanel
			}
		}
		args = []string{"merge", p.Task, task.Num(p.Page)}
	case "hold":
		args = []string{"map-pause", p.Task, mapHold(o.Task, in.Instance, p)}
	case "recheck":
		if p.Manual || c.state.MapHold != mapHold(o.Task, in.Instance, p) || p.Changed {
			return errOldPanel
		}
		args = []string{"resume", p.Task}
	default:
		return errOldPanel
	}
	if e = proc.InJob("part", out, in.key()); e != nil {
		return e
	}
	return invokePart(ctx, c.view, args...)
}

func partStage(key, out, tree string) error {
	var in partInput
	if e := task.ReadJSON(out+"/input.json", &in); e != nil {
		return e
	}
	b, e := brief()
	if e != nil || in.Board == nil || in.Board.Operation == nil || in.Instance != task.Instance() || in.Brief != b.Digest() || key != in.key() {
		return errOldPanel
	}
	m, e := flow.MapOrder(task.Home, task.ID, in.Board.Revision)
	if e != nil {
		return e
	}
	op := in.Board.Operation
	p := in.Board.Part(op.ID)
	j := flow.Job{Input: flow.Input{Instance: in.Instance, Retry: in.Retry, Allowance: in.Allowance}, Spec: task.Config, Dir: task.Dir, Source: tree, Out: out, User: os.Getenv("HOME"), Home: task.Home, Binary: task.Self}
	r := partResult{Key: key}
	ctx := context.Background()
	switch {
	case op.Kind == "audit":
		audit, err := j.AuditMap(ctx, b, m, in.Board)
		r.Proof, r.Missing, r.Calls, r.Fault, e = audit.Proof, audit.Missing, audit.Calls, audit.Fault, err
	case p == nil:
		return errOldPanel
	case op.Kind == "ask":
		r.Message, e = j.PartPrompt(ctx, b, m, in.Board, p.ID)
	case op.Kind == "review":
		r.Review, e = j.ReviewPart(ctx, b, m, in.Board, p.ID)
		r.Calls, r.Fault = r.Review.Calls, r.Review.Fault
	case op.Kind == "amend":
		r.Carry, e = reorderPart(ctx, in, b, m, out)
	case op.Kind == "launch":
		r.Instance, r.Order, e = openPart(ctx, j, b, m, in, p, out)
	default:
		e = sendPart(ctx, in, m, out)
	}
	if e != nil {
		r.Refresh = errors.Is(e, flow.ErrPartRefresh)
		r.Problem = e.Error()
	}
	if e = proc.InJob("part", out, key); e != nil {
		return e
	}
	task.Save(out+"/report.json", r)
	return nil
}
