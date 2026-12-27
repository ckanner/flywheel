package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/design"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

type PartDraft struct {
	Raw        string
	Design     *design.Choice `json:",omitempty"`
	Comparison *Comparison    `json:",omitempty"`
}

func (d PartDraft) ID() string { return digest(d) }
func (d PartDraft) Save(dir string) error {
	return writeOnce(filepath.Join(dir, "parts"), d.ID()+".draft", task.JSON(d))
}
func readPart(dir, id string) (PartDraft, error) {
	var d PartDraft
	if !hashID(id) {
		return d, errors.New("需要冻结的块约定")
	}
	raw, e := evidence.Read(filepath.Join(dir, "parts"), id+".draft", 2<<20)
	if e != nil || task.DecodeInput(raw, &d) != nil || d.ID() != id {
		return d, errors.New("块约定不符")
	}
	return d, nil
}

func (b Brief) ReadPart(ticket string) (PartDraft, error) {
	var d PartDraft
	if !task.ValidInstance(ticket) {
		return d, errors.New("总图规划轮次无效")
	}
	dir, prefix := b.PlanTree(), ".fw/draft/parts/"+ticket+"/"
	ready, e := evidence.Read(dir, prefix+"ready.json", 256)
	if e != nil {
		return d, e
	}
	type done struct {
		Ready bool `json:"ready"`
	}
	v, e := seat.DecodeAnswer[done](ready)
	if e != nil || !v.Ready {
		return d, errors.New("块约定未提交")
	}
	raw, e := evidence.Read(dir, prefix+"task.md", 256<<10)
	if e != nil || !utf8.Valid(raw) {
		return d, errors.New("缺少块约定")
	}
	d.Raw = string(raw)
	if data, e := evidence.Read(dir, prefix+"design.json", 1<<20); !os.IsNotExist(e) {
		if e != nil {
			return d, e
		}
		v, err := seat.DecodeAnswer[design.Choice](data)
		if err != nil {
			return d, err
		}
		d.Design = &v
	}
	if data, e := evidence.Read(dir, prefix+"comparison.json", 32<<10); !os.IsNotExist(e) {
		if e != nil {
			return d, e
		}
		v, err := seat.DecodeAnswer[Comparison](data)
		if err != nil {
			return d, err
		}
		d.Comparison = &v
	}
	return d, nil
}

type PartReview struct {
	Brief                Brief
	Draft, Basis, Report string
}

func (r PartReview) ID() string { return digest(r) }
func (r PartReview) save(dir string) error {
	return writeOnce(filepath.Join(dir, "parts"), r.ID()+".review", task.JSON(r))
}
func PartVersion(dir, id string) (PartReview, error) {
	var r PartReview
	if !hashID(id) {
		return r, errors.New("缺少块的评审")
	}
	raw, e := evidence.Read(filepath.Join(dir, "parts"), id+".review", task.JSONLimit)
	if e != nil || task.DecodeInput(raw, &r) != nil || r.ID() != id {
		return r, errors.New("块评审已变化")
	}
	return r, nil
}

type PartResult struct {
	Review, Proposal, Needs, Problem string
	Calls                            int
	Fault                            *task.Failure `json:",omitempty"`
}

func (j Job) startPart(ctx context.Context, b Brief, x atlas.Block, p *atlas.Part) (Prepare, Order, error) {
	site, ok := b.Sites[x.Repo]
	if !ok || p == nil || len(p.Slot) != 21 || p.Slot[0] != 'C' || !filepath.IsLocal(p.Slot) || filepath.Base(p.Slot) != p.Slot {
		return Prepare{}, Order{}, errors.New("未确认的仓库或块编号")
	}
	prep := Prepare{ID: p.Slot, Home: j.Home, User: j.User, Root: site.Root, ProjectPath: site.Config, Developer: b.Base.Developer, Reviewer: b.Base.Reviewer}
	o, e := prep.inspect(ctx)
	if e != nil {
		return prep, o, e
	}
	if o.Root != site.Root || digest(o.Project) != digest(site.Project) {
		return prep, o, errors.New("仓库或开工命令已变化，需要重新确认项目")
	}
	o.FromReport = b.Base.FromReport
	if e = CheckOrigin(j.Home, b.Base.FromReport); e != nil {
		return prep, o, e
	}
	return prep, o, nil
}

// ReviewPart runs on the predecessor's candidate when it has not landed
// yet. No writable child exists, and no Git reference is updated here.
func (j Job) ReviewPart(ctx context.Context, b Brief, m Order, v *atlas.Board, id string) (res PartResult, err error) {
	x, ok := m.Map.Find(id)
	p := v.Part(id)
	if !ok || p == nil || p.Draft == "" || p.Basis == "" || p.Basis != v.Basis(x) || m.Digest() != v.Revision || m.Task != b.Base.Task {
		return res, errors.New("块评审的总图或起点不符")
	}
	d, e := readPart(j.Dir, p.Draft)
	if e != nil {
		return res, e
	}
	page, e := agreement.Parse(d.Raw)
	if e != nil {
		return res, e
	}
	if e = x.Check(m.Task, page); e != nil {
		return res, e
	}
	_, o, e := j.startPart(ctx, b, x, p)
	if e != nil {
		return res, e
	}
	for _, prev := range x.After {
		dep := v.Part(prev)
		bx, _ := m.Map.Find(prev)
		if dep.State == "candidate" && x.Repo == bx.Repo && dep.Tree != "" {
			o.Base = dep.Tree
		}
	}
	o.Part = &atlas.Link{Parent: m.Task, Instance: j.Instance, Revision: v.Revision, Block: id}
	o.Peers, e = b.partners(ctx, m.Map.Map, v, x)
	if e != nil {
		return res, e
	}
	if e = o.checkPeers(page); e != nil {
		return res, e
	}
	current := Brief{Base: o, Planner: b.Planner, Developer: b.Developer, Alternate: b.Alternate,
		Request: fmt.Sprintf("总图 %s %s\\n%s\\n%s\\n只做 %s 所属需求。\\n%s", m.Task, v.Revision, m.Raw, m.Map.Document, x.ID, b.Request)}
	if p.Carry != nil {
		previous, patch, e := j.transfer(ctx, p, o)
		if e != nil {
			return res, e
		}
		current.Request += fmt.Sprintf("\n这是重排后的同一块，核对原约定、保留的文件和未结项。不得沿用原结论。\n%s\n%s\n%s", previous.Raw, task.JSON(patch.Paths), task.JSON(p.Carry.Pending))
		current.Base.Initial, e = j.inherited(ctx, p, m, x, o, page)
		if e != nil {
			return res, e
		}
	}
	if d.Design != nil {
		assets, e := b.bound(j.Home, d.Design.ID)
		if e != nil {
			return res, e
		}
		if e = writeOnce(filepath.Join(j.Home, "drafts", p.Slot), d.Design.ID+".design", task.JSON(assets)); e != nil {
			return res, e
		}
	}
	draft := Draft{Brief: current.Digest(), Raw: d.Raw, Design: d.Design, Comparison: d.Comparison}
	if e = current.Freeze(j.Dir, draft); e != nil {
		return res, e
	}
	i := PlanInput{Retry: j.Retry, Allowance: j.Allowance, Brief: current.Digest(), Instance: j.Instance, Draft: draft.Digest(), Round: p.Round + 1}
	if p.Review != "" {
		last, e := PartVersion(j.Dir, p.Review)
		if e != nil {
			return res, e
		}
		if last.Brief.Digest() == current.Digest() && last.Basis == p.Basis {
			i.Prior = last.Report
		}
	}
	j.Source = filepath.Join(j.Source, "baseline")
	if e = (project.Git{Dir: o.Root}).Export(ctx, o.Base, j.Source); e != nil {
		return res, e
	}
	r, e := j.RunPlan(ctx, current, i)
	res.Calls, res.Fault = len(r.Calls), r.Fault
	if e != nil {
		return res, e
	}
	if e = r.Save(j.Dir); e != nil {
		return res, e
	}
	review := PartReview{Brief: current, Draft: p.Draft, Report: r.ID(), Basis: p.Basis}
	if e = review.save(j.Dir); e != nil {
		return res, e
	}
	res.Review = review.ID()
	if len(r.Blocks) > 0 {
		res.Problem = strings.Join(r.Blocks, "\n")
		return res, nil
	}
	prop, e := current.Proposal(j.Home, r, false, "")
	if e != nil {
		return res, e
	}
	res.Proposal = prop.Revision
	var needs []string
	for _, q := range prop.Order.Before.Questions {
		needs = append(needs, q.ID+" "+q.Text)
	}
	res.Needs = strings.Join(needs, "\n")
	return res, nil
}
func (j Job) VerifiedPart(b Brief, m Order, v *atlas.Board, id string) (Proposal, error) {
	var blank Proposal
	x, ok := m.Map.Find(id)
	p := v.Part(id)
	if !ok || p == nil || p.Slot == "" || m.Digest() != v.Revision || m.Task != b.Base.Task || p.Basis == "" || p.Basis != v.Basis(x) {
		return blank, errors.New("已经不是批准的总图或起点")
	}
	r, e := PartVersion(j.Dir, p.Review)
	if e != nil {
		return blank, e
	}
	report, e := ReadPlanReport(j.Dir, r.Report)
	if e != nil {
		return blank, e
	}
	proposal, e := r.Brief.Proposal(j.Home, report, false, "")
	if e != nil {
		return blank, e
	}
	o := proposal.Order
	if digest(o.FromReport) != digest(m.FromReport) || proposal.Revision != p.Proposal || o.Task != p.Slot || o.Part == nil || *o.Part != (atlas.Link{Parent: m.Task, Revision: v.Revision, Instance: j.Instance, Block: id}) || o.Root != b.Sites[x.Repo].Root || r.Basis != p.Basis || r.Draft != p.Draft {
		return blank, errors.New("下一块的批准已失效")
	}
	q, e := agreement.Parse(o.Raw)
	if e != nil {
		return blank, e
	}
	if e = x.Check(m.Task, q); e != nil {
		return blank, e
	}
	if m.FromReport != nil && m.FromReport.Possible && m.Map.Blocks[0].ID == id {
		if err := reproduction(q, m.FromReport.Version); err != nil {
			return blank, err
		}
	}
	return proposal, nil
}

var ErrPartRefresh = errors.New("真实起点变化，需要重审")

// AuthorizePart repeats the baseline at the actual ref. A stale approval
// never applies to an overlapping change, new question, or missing ref.
func (j Job) AuthorizePart(ctx context.Context, b Brief, m Order, v *atlas.Board, id string) (task.Spec, error) {
	var none task.Spec
	prop, e := j.VerifiedPart(b, m, v, id)
	if e != nil {
		return none, e
	}
	old := prop.Order
	x, _ := m.Map.Find(id)
	peers, e := b.partners(ctx, m.Map.Map, v, x)
	if e != nil {
		return none, e
	}
	if !slices.Equal(old.Peers, peers) {
		return none, fmt.Errorf("%w，联调仓库的版本已变", ErrPartRefresh)
	}
	p := v.Part(id)
	if p.Task != p.Slot || p.State != "reserved" || v.Waiting(x) != "" || p.Manual || p.Changed {
		return none, errors.New("尚未登记或还在等前块")
	}
	_, o, e := j.startPart(ctx, b, x, p)
	if e != nil {
		return none, e
	}
	if old.Origin != o.Origin || old.Root != o.Root || digest(old.Project) != digest(o.Project) {
		return none, errors.New("仓库身份或配置变化，请重新送审")
	}
	repo := project.Git{Dir: o.Root}
	var approved gate.Joint
	for _, k := range x.After {
		dep := v.Part(k)
		base, _ := m.Map.Find(k)
		if dep.End != "" && base.Repo == x.Repo && !repo.Includes(ctx, o.Commit, dep.End) {
			return none, errors.New("实际起点还没有包含前一块的交付")
		}
		if p.Approval != nil && dep.Candidate == p.Approval.Candidate {
			approved = gate.Joint{Candidate: dep.Candidate, Revision: v.Revision, Next: p.Slot, Agreement: p.Proposal}
		}
	}
	page, e := agreement.Parse(old.Raw)
	if e != nil {
		return none, e
	}
	touched, e := repo.Touched(ctx, old.Base, o.Base, func(path string) bool {
		return agreement.Matches(page.Scope, path) || agreement.Matches(page.Protected, path)
	})
	if e != nil {
		return none, e
	}
	original := filepath.Join(j.Source, "actual")
	if e = repo.Export(ctx, o.Base, original); e != nil {
		return none, e
	}
	current := old
	current.Base, current.Commit, current.Folder = o.Base, o.Commit, o.Folder
	current.Initial, e = j.inherited(ctx, p, m, x, current, page)
	if e != nil {
		return none, e
	}
	fresh, e := measure(ctx, j.Home, j.User, current, page, original)
	if e != nil {
		return none, e
	}
	healthy := len(fresh.Order.Before.Questions) == 0
	for _, measurement := range fresh.Order.Before.Observed {
		healthy = healthy && measurement.OK
	}
	if touched || p.Approval != nil && !p.Approval.Start(approved, &healthy, &touched) {
		return none, fmt.Errorf("%w，检查或改动范围需要重新批准", ErrPartRefresh)
	}
	for _, item := range fresh.Order.Before.Questions {
		prior, ok := old.Before.Observed[item.ID]
		if !ok || digest(prior) != digest(fresh.Order.Before.Observed[item.ID]) {
			return none, fmt.Errorf("%w，基线问题发生变化，请重新选择", ErrPartRefresh)
		}
	}
	if e = fresh.Order.Before.Confirm(page, o.Base, p.Choices); e != nil && fresh.Order.SignedID() == "" {
		return none, errors.Join(ErrPartRefresh, e)
	}
	if fresh.Order.SignedID() == "" {
		if _, e = os.Lstat(o.Tree); os.IsNotExist(e) {
			if e = repo.Checkout(ctx, o.Commit, o.Tree); e != nil {
				return none, e
			}
		} else if e = repo.Verify(ctx, o.Commit, o.Tree); e != nil {
			return none, e
		}
		if entries, err := os.ReadDir(o.Tree + "/.fw"); err == nil && len(entries) > 0 {
			raw, err := evidence.Read(o.Tree, ".fw/task.md", 1<<20)
			if err != nil || string(raw) != old.Raw {
				return none, errors.New("已存在的工作树被占用")
			}
		}
	}
	spec, e := fresh.approve(ctx, j.Home, p.Choices, true)
	if e == nil {
		spec.SignedPart = fresh.Order.SignedID()
	}
	return spec, e
}

func AutomaticFirst(m Order, x atlas.Block, p *atlas.Part, proposal Order) bool {
	return m.Version == 1 && m.Map.Blocks[0].ID == x.ID && p.Round == 1 && proposal.Raw == m.Map.First && p.Needs == "" && proposal.SignedID() == "" && proposal.Design == nil && proposal.Compared == nil && len(proposal.Before.Questions) == 0
}

// transfer checks the preceding task, its repository, and the immutable
// snapshot acknowledged by the owning child. A carry never crosses repos.
func (j Job) transfer(ctx context.Context, p *atlas.Part, o Order) (Order, project.Portion, error) {
	var old Order
	var patch project.Portion
	c := p.Carry
	if c == nil {
		return old, patch, nil
	}
	if c.Task == "" || c.Task != p.Prior || !task.ValidInstance(c.Instance) || !evidence.ObjectID(c.Code) || !hashID(c.Revision) || !filepath.IsLocal(c.Task) || filepath.Base(c.Task) != c.Task || c.Task == "." {
		return old, patch, errors.New("旧任务的移交记录不完整")
	}
	dir := filepath.Join(j.Home, "tasks", c.Task)
	var state struct {
		Parked  *atlas.Carry
		Stopped bool
	}
	var inst string
	if readLink(dir, "mailbox.json", &inst) != nil || inst != c.Instance || readLink(dir, "state.json", &state) != nil || !state.Stopped || digest(state.Parked) != digest(c) {
		return old, patch, errors.New("旧任务还未完成移交")
	}
	old, e := approvedOrder(j.Home, c.Order)
	if e != nil || old.Task != c.Task || old.Part == nil || old.Part.Instance != j.Instance || old.Part.Block != p.ID || old.Root != o.Root || old.SignedID() != "" {
		return old, patch, errors.New("旧约定、工作树或原仓库不一致")
	}
	g := project.Git{Dir: o.Root}
	paths, e := g.Changed(ctx, old.Base, c.Code)
	if e != nil {
		return old, patch, e
	}
	return old, project.Portion{From: old.Base, Code: c.Code, Paths: paths}, nil
}
func (j Job) inherited(ctx context.Context, p *atlas.Part, m Order, x atlas.Block, o Order, page agreement.Page) (string, error) {
	if p.Carry == nil {
		return m.portion(ctx, x, page, o.Base, j.Source)
	}
	_, patch, e := j.transfer(ctx, p, o)
	if e != nil || len(patch.Paths) == 0 {
		return "", e
	}
	bounds := page.Bounds(o.Project, patch.Paths, false)
	if o.SignedID() != "" || len(bounds.Return) != 0 || len(bounds.Approve) != 0 {
		return "", errors.New("原改动未被当前范围全部覆盖，保留原任务，请调整下一版约定")
	}
	return patch.Rebase(ctx, project.Git{Dir: o.Root}, o.Base, j.Source)
}
