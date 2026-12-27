package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// The child is the only writer of its own state. The parent may request a
// pause or a snapshot, but a stale view can never lift a manual pause.
func (j *runner) checkParent(d *facts) error {
	m := d.Message
	fromPlan := m.Op == "map-pause" || m.Op == "map-park"
	if fromPlan && (len(m.Args) != 1 || m.View == "" || task.Config.Order == "") {
		return errOldPanel
	}
	o, e := flow.Load(task.Home, task.ID, task.Config)
	if e != nil {
		return e
	}
	link := o.Part
	if link == nil {
		if fromPlan {
			return errOldPanel
		}
		return nil
	}
	if !filepath.IsLocal(link.Parent) || filepath.Base(link.Parent) != link.Parent || link.Parent == "." {
		return errOldPanel
	}
	dir := filepath.Join(task.Home, "tasks", link.Parent)
	var current published
	var instance string
	if paletteRead(dir, "mailbox.json", &instance) != nil || instance != link.Instance ||
		paletteRead(dir, "state.json", &current) != nil || current.State == nil || current.Gate == nil || current.Stopped || current.Plan == nil ||
		current.Plan.Board == nil || current.Plan.Board.Finished ||
		paletteRead(dir, "mailbox.json", &instance) != nil || instance != link.Instance {
		return errOldPanel
	}
	b := current.Plan.Board
	p := b.Part(link.Block)
	if p == nil || p.Task != task.ID || p.Instance != task.Instance() {
		return errors.New("总图还没有接回这一版子任务")
	}
	parent, e := flow.MapOrder(task.Home, link.Parent, b.Revision)
	if e != nil {
		return e
	}
	x, ok := parent.Map.Find(p.ID)
	if !ok {
		return errOldPanel
	}
	token := mapHold(link.Parent, instance, p)
	if fromPlan {
		op := b.Operation
		if op == nil || op.ID != p.ID || p.Manual || m.Args[0] != token || m.View != p.View {
			return errOldPanel
		}
		if m.Op == "map-pause" && op.Kind == "hold" && !j.Gate.Paused {
			return nil
		}
		if m.Op != "map-park" || op.Kind != "amend" || !p.Changed || !p.Held || j.MapHold != token || !j.Gate.Paused || current.Gate.Paused || b.Waiting(x) != "" || j.Planning() || j.Stopped || j.Cleanup || j.publishing() || j.Gate.Done || j.Gate.Quota || j.Turn != "" || j.job != nil || len(j.Held) > 0 {
			return errOldPanel
		}
		if j.Parked != nil {
			return errOldPanel
		}
		// Take immutable bytes before stopping. Preserve unresolved review items
		// for the new planner. No former test result will be reused.
		pending := slices.Clone(j.Gate.Open)
		for _, i := range j.Gate.Todo {
			if i.Kind != "start" {
				pending = append(pending, i.Kind+" "+i.ID)
			}
		}
		files := j.readContent()
		j.pin(files.Code)
		if files != j.readContent() {
			return errors.New("移交时工作树发生变化")
		}
		d.Carry = &atlas.Carry{Revision: b.Revision, Task: p.Task, Instance: p.Instance, Order: o.Digest(), Code: files.Code, Pending: pending}
		return nil
	}
	if m.Op == "resume" && j.MapHold == "" && j.Gate.Paused {
		// A human may lift their own hold. If the map also needs a hold,
		// transfer ownership of the pause without running a turn in between.
		if p.Changed || b.Waiting(x) != "" || current.Gate.Paused {
			d.MapPause = token
			return nil
		}
	}
	if current.Gate.Paused || p.Changed || b.Waiting(x) != "" || p.Manual && m.Op != "resume" || p.State == "cancelled" || p.State == "stopped" {
		return errors.New("请先核对总图和前块交付")
	}
	if m.Op == "resume" && j.MapHold != "" {
		if op := b.Operation; op == nil || op.Kind != "recheck" || op.ID != p.ID || m.View != p.View || j.MapHold != token {
			return errOldPanel
		}
	}
	if m.Op == "merge" {
		page, err := o.Page()
		if err != nil || x.Check(link.Parent, page) != nil {
			return errors.New("这一版约定还没有覆盖本块")
		}
		if current.Plan.Phase != task.PlanManaging || current.Plan.Board.Problem != "" {
			return errors.New("总图还在修订或有待核对的问题")
		}
	}
	return flow.CheckOrigin(task.Home, parent.FromReport)
}

// Park and close the old task before reserving any successor. A restart
// at either boundary reuses the same pinned snapshot and original ID.
func reorderPart(ctx context.Context, in partInput, b flow.Brief, m flow.Order, out string) (*atlas.Carry, error) {
	v := in.Board
	p := v.Part(v.Operation.ID)
	x, ok := m.Map.Find(p.ID)
	if !ok || !p.Held || p.Manual || !p.Changed || v.Waiting(x) != "" {
		return nil, errOldPanel
	}
	child, e := readChild(task.Home, task.ID, in.Instance, p)
	if e != nil || child.state == nil || child.spec.Main != b.Sites[x.Repo].Root {
		return nil, errors.New("原仓库或任务已变化，不能自动移交改动")
	}
	if child.state.Parked == nil {
		if child.view != p.View || child.state.MapHold != mapHold(task.ID, in.Instance, p) {
			return nil, errOldPanel
		}
		if e = proc.InJob("part", out, in.key()); e != nil {
			return nil, e
		}
		if e = invokePart(ctx, child.view, "map-park", p.Task, child.state.MapHold); e != nil {
			return nil, e
		}
		child, e = readChild(task.Home, task.ID, in.Instance, p)
		if e != nil || child.state == nil {
			return nil, errOldPanel
		}
	}
	c := child.state.Parked
	if c == nil || c.Task != p.Task || c.Instance != p.Instance || c.Order != child.spec.Order || c.Revision != v.Revision || strings.TrimSpace(c.Code) == "" {
		return nil, errOldPanel
	}
	if e = proc.InJob("part", out, in.key()); e != nil {
		return nil, e
	}
	if e = invokePart(ctx, "", "stop", p.Task); e != nil {
		return nil, fmt.Errorf("请核对前一版收尾 %w", e)
	}
	return c, nil
}
