package flow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

// Sites are selected by the user at intake. Never follow a path supplied by
// map.md. Recheck the actual settings and Git roots on every child hand-off.
type Site struct {
	Root, Config string
	Project      agreement.Project
}
type ProjectMap struct {
	Allocations []Allocation `json:",omitempty"`
	atlas.Map
	Document, First string
}

func (p Prepare) sites(ctx context.Context) (map[string]Site, error) {
	if len(p.Also) > 15 {
		return nil, errors.New("最多指定 15 个额外仓库")
	}
	root, e := project.Repository(ctx, p.Root)
	if e != nil {
		return nil, e
	}
	used := map[string]bool{root.Dir: true}
	sites := map[string]Site{}
	for name, dir := range p.Also {
		if name == "main" || !atlas.Alias(name) {
			return nil, fmt.Errorf("仓库别名无效或占用 main %q", name)
		}
		other := p
		other.Root = dir
		other.ProjectPath, e = DefaultConfig(ctx, p.Home, dir)
		if e != nil {
			return nil, e
		}
		o, e := other.inspect(ctx)
		if e != nil {
			return nil, e
		}
		if used[o.Root] {
			return nil, errors.New("同一仓库不能有多个别名")
		}
		used[o.Root] = true
		sites[name] = Site{o.Root, other.ProjectPath, o.Project}
	}
	return sites, nil
}

func (b Brief) projects() map[string]agreement.Project {
	sites := map[string]agreement.Project{"main": b.Base.Project}
	for k, v := range b.Sites {
		sites[k] = v.Project
	}
	return sites
}
func (b Brief) mapInstructions() string {
	if b.PartOf() {
		return ""
	}
	return `
需要多次交付才选超大。task.md 设置“交：总图”“大小：超大”“样子：不用 总图不改界面”，不写碰到，所有 R 编号都写上，各有 [评审] 验收，说明如何整体验证。超大也要比较另一稿，方向已固定则写清不出另一稿的理由。
同时写 .fw/draft/map.md，只放一个标明 json 的 Markdown 代码块。结构示例
{"goal":"最终可见的结果","why":"这样分的原因","interfaces":["两块约定的接口或独立的理由"],"blocks":[{"id":"B1","title":"第一块","repo":"main","after":[],"requirements":["R1"],"completion":"merge","what":"","days":0},{"id":"B2","title":"第二块","repo":"main","after":["B1"],"requirements":["R2"],"completion":"observe","what":"要观察的结果","days":3}],"excluded":[]}
每个 R 归一块。确实要留给用户确认不做的写在 excluded。completion 只用 merge（合并）、design（签收稿件）、observe（合并后观察，填 what 和 days，等待用户确认）。一块只用一个仓库。涉及多仓代码时，最后一个代码块要依赖其余所有代码块，联调写成它的操作验收。运行时会把前面仓库的版本放到 .fw/peers/别名/ 只读目录。别名和配置由用户指定，不能自己加。第一块依赖为空，第一份详细约定另写在 .fw/draft/first.md。使用普通约定，标题下加“属于：` + b.Base.Task + ` 第 1 块”，按 B 编号填写，R 沿用总图编号。后续收到总图反馈才写指定的块。依赖块发生变化时要核实接口并调整后续，漏做的要在新块补，不要替用户签收或合并。项目配置如下
` + string(task.JSON(b.projects()))
}
func (b Brief) PartOf() bool { return b.Base.Part != nil }
func document(raw string) (atlas.Map, error) {
	const open = "```json\n"
	t := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if len(t) < len(open)+4 || !strings.HasPrefix(t, open) || !strings.HasSuffix(t, "\n```") {
		return atlas.Map{}, errors.New("map.md 须为一个 json 围栏")
	}
	return seat.DecodeAnswer[atlas.Map]([]byte(t[len(open) : len(t)-4]))
}
func (b Brief) readMap(d *Draft) error {
	raw, e := evidence.Read(b.DraftDir(), "map.md", 128<<10)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	m, e := document(string(raw))
	if e != nil {
		return fmt.Errorf("map.md %w", e)
	}
	first, e := evidence.Read(b.DraftDir(), "first.md", 256<<10)
	if e != nil {
		return fmt.Errorf("请补第一块的约定 %w", e)
	}
	if !utf8.Valid(raw) || !utf8.Valid(first) {
		return errors.New("总图或第一块不是有效文字")
	}
	d.Map = &ProjectMap{Map: m, Document: string(raw), First: string(first)}
	if b.Amendment != "" {
		data, err := evidence.Read(b.DraftDir(), "split.json", 256<<10)
		if err != nil {
			return errors.New("改为分块须给出 split.json，写明每份已有改动放到哪块")
		}
		d.Map.Allocations, e = seat.DecodeAnswer[[]Allocation](data)
		if e != nil {
			return fmt.Errorf("请核对 split.json %w", e)
		}
	}
	return nil
}
func (b Brief) checkMap(m ProjectMap, p agreement.Page) error {
	sites := b.projects()
	if e := m.Validate(p, func(k string) bool { _, ok := sites[k]; return ok }); e != nil {
		return e
	}
	child, e := agreement.Parse(m.First)
	if e != nil {
		return e
	}
	return child.CheckProject(sites[m.Blocks[0].Repo])
}

func (o Order) validateMembership(p agreement.Page) error {
	if (o.Part == nil) != (p.Belongs == "") || (o.Map == nil) != (p.Output != "总图") {
		return errors.New("所属总图或总图文件与约定不符")
	}
	if x := o.Part; x != nil {
		if x.Parent == "" || !task.ValidInstance(x.Instance) || !hashID(x.Revision) || p.Belongs != (atlas.Block{ID: x.Block}).Belongs(x.Parent) {
			return errors.New("约定对应的块号不符")
		}
	}
	if o.Map == nil {
		return nil
	}
	m := o.Map
	parsed, e := document(m.Document)
	if e != nil || digest(parsed) != digest(m.Map) {
		return errors.New("总图内容已变化")
	}
	if e = m.Validate(p, nil); e != nil {
		return e
	}
	first, e := agreement.Parse(m.First)
	if e != nil {
		return fmt.Errorf("第一块 %w", e)
	}
	return m.Blocks[0].Check(o.Task, first)
}

func MapOrder(home, parent, revision string) (Order, error) {
	o, e := approvedOrder(home, revision)
	if e != nil {
		return o, e
	}
	if o.Task != parent || o.Map == nil {
		return o, errors.New("找不到本任务批准的总图")
	}
	return o, nil
}

// A map rewrite is reviewed against the last approved order. IDs cannot be
// silently dropped. Use an explicit exclusion or a new block for a gap.
func (b Brief) mapChange(home string, m *ProjectMap, p agreement.Page, prior string) (Order, []string, error) {
	var old Order
	if prior == "" {
		return old, nil, nil
	}
	old, e := MapOrder(home, b.Base.Task, prior)
	if e != nil || m == nil || old.Root != b.Base.Root {
		return old, nil, errors.New("须从当前批准的总图修订")
	}
	before, e := old.Page()
	if e != nil {
		return old, nil, e
	}
	var diff []string
	for _, r := range before.Requirements {
		if !slices.ContainsFunc(p.Requirements, func(n agreement.Item) bool { return n.ID == r.ID }) {
			return old, nil, fmt.Errorf("不能直接删掉 %s，要明确列为不做", r.ID)
		}
	}
	for _, x := range old.Map.Blocks {
		y, ok := m.Find(x.ID)
		if !ok {
			diff = append(diff, "移除 "+x.ID+" "+x.Title)
			continue
		}
		if old.Map.Stamp(x, before) != m.Stamp(y, p) {
			diff = append(diff, "重核 "+x.ID+" "+x.Title+" → "+y.Title)
		}
	}
	for _, y := range m.Blocks {
		if _, ok := old.Map.Find(y.ID); !ok {
			diff = append(diff, "新增 "+y.ID+" "+y.Title)
		}
	}
	if digest(old.Map.Excluded) != digest(m.Excluded) {
		diff = append(diff, "不做 "+strings.Join(m.Excluded, "、"))
	}
	if digest(old.Map.Allocations) != digest(m.Allocations) {
		return old, nil, errors.New("原来分好的改动不能自行转给另一块")
	}
	if old.Map.First != m.First {
		diff = append(diff, "第一块约定有更新")
	}
	sort.Strings(diff)
	return old, diff, nil
}
func (o Order) storeMap(dir string) error {
	if o.Map == nil {
		return nil
	}
	if o.SplitFrom != "" {
		if e := writeOnce(dir, "split.json", task.JSON(o.Map.Allocations)); e != nil {
			return e
		}
	}
	if e := writeOnce(dir, "map.md", []byte(o.Map.Document)); e != nil {
		return e
	}
	return writeOnce(dir, "first.md", []byte(o.Map.First))
}
func (p Prepare) mainSite(o Order) (Site, error) {
	config, e := filepath.Abs(p.ProjectPath)
	return Site{o.Root, config, o.Project}, e
}

type Allocation struct {
	Path  string `json:"path"`
	Block string `json:"block"`
}

func (m ProjectMap) Assigned(block string) []string {
	var paths []string
	for _, x := range m.Allocations {
		if x.Block == block {
			paths = append(paths, x.Path)
		}
	}
	return paths
}

// Every changed path has one owner. The tree ID comes from the judge,
// never from a draft supplied by the planning client.
func (b Brief) distribute(ctx context.Context, m *ProjectMap, code string) error {
	if m == nil || b.Amendment == "" {
		if code != "" || m != nil && len(m.Allocations) > 0 {
			return errors.New("无正在移交的改动")
		}
		return nil
	}
	if b.Base.Part != nil || !evidence.ObjectID(code) {
		return errors.New("需要冻结原来那份改动")
	}
	g := project.Git{Dir: b.Base.Root}
	paths, e := g.Changed(ctx, b.Base.Base, code)
	if e != nil {
		return e
	}
	if len(paths) != len(m.Allocations) {
		return fmt.Errorf("请在 split.json 逐一写明已有改动的归属 %v", paths)
	}
	seen := map[string]bool{}
	for _, a := range m.Allocations {
		x, ok := m.Find(a.Block)
		if !ok || x.Repo != "main" || x.Completion == "design" || seen[a.Path] || !slices.Contains(paths, a.Path) || a.Path == task.AgentPath {
			return fmt.Errorf("改动归属重复、跨仓库或无效 %s", a.Path)
		}
		seen[a.Path] = true
	}
	return nil
}

func (o Order) portion(ctx context.Context, x atlas.Block, page agreement.Page, base, dir string) (string, error) {
	paths := o.Map.Assigned(x.ID)
	if len(paths) == 0 {
		return "", nil
	}
	bounds := page.Bounds(o.Project, paths, false)
	if x.Repo != "main" || len(bounds.Return) > 0 || len(bounds.Approve) > 0 {
		return "", errors.New("移交内容超出本块约定或涉及未准改的测试")
	}
	carry := project.Portion{From: o.Base, Code: o.SplitFrom, Paths: paths}
	return carry.Rebase(ctx, project.Git{Dir: o.Root}, base, dir)
}
