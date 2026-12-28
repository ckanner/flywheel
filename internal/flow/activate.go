package flow

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/ckanner/flywheel/internal/task"
)

// Grant is the approval recorded by the judge. Installation may be retried
// after a restart; no path or command supplied by a planner is executed.
type Grant struct {
	Instance, Brief, Report, Version, Revision, ChoiceID string
	Choices                                              map[string]string
	Automatic                                            bool
	Level                                                string
}

func (g Grant) Key() string { return digest(g) }
func (b Brief) Install(ctx context.Context, home, dir string, g Grant) (task.Build, error) {
	var none task.Build
	r, e := ReadPlanReport(dir, g.Report)
	if e != nil {
		return none, e
	}
	if !task.ValidInstance(g.Instance) || g.Instance != r.Input.Instance || b.Digest() != g.Brief || g.Version != r.Input.Draft || g.Revision != r.Revision {
		return none, errors.New("批准对应的评审不符")
	}
	p, e := b.Proposal(home, r, g.Automatic, g.Level)
	if e != nil {
		return none, e
	}
	if e = CheckOrigin(home, p.Order.FromReport); e != nil {
		return none, e
	}
	if p.Revision != g.ChoiceID {
		return none, errors.New("开发档位或配置已经变化")
	}
	if p.Order.Map != nil && r.Input.Replaces != "" {
		if e = b.checkMapSources(ctx, p.Order.Map, r.MapSources); e != nil {
			return none, e
		}
	}
	var spec task.Spec
	if b.Amendment != "" && p.Order.Map == nil {
		spec, e = b.installRevision(ctx, home, p, g)
	} else {
		spec, e = p.approve(ctx, home, g.Choices, true)
	}
	if e != nil {
		return none, e
	}
	o, e := Load(home, b.Base.Task, spec)
	if e != nil {
		return none, e
	}
	archive := filepath.Join(dir, "contract", task.Num(o.Version))
	if o.Map != nil {
		archive = filepath.Join(dir, "contract", "maps", task.Num(o.Version))
	}
	if e = o.storeMap(archive); e != nil {
		return none, e
	}
	if e = writeOnce(archive, "task.md", []byte(o.Raw)); e != nil {
		return none, e
	}
	if e = writeOnce(archive, "approved.json", task.JSON(o)); e != nil {
		return none, e
	}
	if e = writeOnce(archive, "grant.json", task.JSON(g)); e != nil {
		return none, e
	}
	spec.Brief, spec.Plan = b.Digest(), b.Planner
	return spec.Build(), nil
}
