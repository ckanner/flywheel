package flow

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

const bigMap = `# 拆成两次
原话：限幅库和调用方
交：总图
大小：超大
不出另一稿：指定分仓和接口
样子：不用 不改界面
## 要做
- R1 限幅库
- R2 调用方
## 验收
- A1 [评审] 限幅行为 （R1）
- A2 [评审] 联调通过 （R2）
`

func library() string {
	return strings.Replace(contract, "原话：", "属于：First 第 1 块\n原话：", 1)
}
func mapTrial(t *testing.T) (Brief, Order, *atlas.Board, Job) {
	t.Helper()
	ctx := t.Context()
	p := trial(t, "")
	q := trial(t, "")
	p.Also = map[string]string{"web": q.Root}
	spec, e := p.Begin(ctx, "限幅库和调用方", "claude", "", false)
	check(t, e)
	b, e := LoadBrief(p.Home, p.ID, spec)
	check(t, e)
	if b.Sites["web"].Root != q.Root {
		t.Fatal("extra repository missing")
	}
	m := atlas.Map{Goal: "两次上线", Why: "分仓", Interfaces: []string{"limit(n)"}, Blocks: []atlas.Block{
		{ID: "B1", Title: "库", Requirements: []string{"R1"}, Repo: "main", Completion: "merge", After: []string{}},
		{ID: "B2", Title: "联调", Requirements: []string{"R2"}, Repo: "web", Completion: "merge", After: []string{"B1"}},
	}, Excluded: []string{}}
	put(t, b.DraftDir(), "map.md", "\x60\x60\x60json\n"+string(task.JSON(m))+"\n\x60\x60\x60\n")
	put(t, b.DraftDir(), "task.md", bigMap)
	put(t, b.DraftDir(), "first.md", library())
	d, e := b.ReadDraft()
	check(t, e)
	root := p.Home + "/tasks/" + p.ID
	check(t, b.Freeze(root, d))
	i := PlanInput{Instance: task.Token(), Brief: b.Digest(), Draft: d.Digest(), Round: 1}
	j := Job{Input: Input{Instance: i.Instance}, Spec: spec, Home: p.Home, User: p.User, Dir: root, Source: spec.Tree, Out: root + "/report", Binary: "/bin/fw"}
	j.ask = func(ctx context.Context, r seat.Request, s []byte) (seat.Reply, error) {
		data, e := os.ReadFile(r.Tree + "/.fw/review.json")
		check(t, e)
		if !strings.Contains(string(data), "limit(n)") {
			t.Fatal("map not shown to reviewer")
		}
		a := PlanReply{Advice: []string{}}
		for _, v := range [][2]string{{"范围", "总图"}, {"取舍", "指定分仓"}, {"R1", "限幅库"}, {"R2", "调用方"}, {"A1", "限幅行为"}, {"A2", "联调通过"}} {
			a.Rows = append(a.Rows, PlanRow{v[0], v[1], "已检查", false})
		}
		return seat.Reply{Session: "review-map", Body: task.JSON(a)}, nil
	}
	r, e := j.RunPlan(ctx, b, i)
	check(t, e)
	check(t, r.Save(root))
	if _, e = b.Proposal(p.Home, r, true, ""); e == nil {
		t.Fatal("unattended map")
	}
	v, e := b.Proposal(p.Home, r, false, "")
	check(t, e)
	g := Grant{Instance: i.Instance, Brief: i.Brief, Report: r.ID(), Version: i.Draft, Revision: r.Revision, ChoiceID: v.Revision}
	build, e := b.Install(ctx, p.Home, root, g)
	check(t, e)
	o, e := MapOrder(p.Home, p.ID, build.Order)
	check(t, e)
	page, e := o.Page()
	check(t, e)
	board, e := (*atlas.Board)(nil).Adopt(i.Instance, build.Order, o.Map.Map, page)
	check(t, e)
	if _, e := os.Stat(spec.Tree + "/.fw"); !os.IsNotExist(e) {
		t.Fatal("opened developer on map")
	}
	return b, o, board, j
}

func TestMapBindingAndActualBase(t *testing.T) {
	b, o, v, j := mapTrial(t)
	ctx := t.Context()
	x := o.Map.Blocks[0]
	p := v.Part(x.ID)
	d := PartDraft{Raw: library()}
	check(t, d.Save(j.Dir))
	p.Draft, p.Basis = d.ID(), v.Basis(x)
	j.Source = j.Dir + "/stage"
	j.Out = j.Dir + "/stage-reply"
	check(t, os.Mkdir(j.Source, 0700))
	j.ask = func(ctx context.Context, r seat.Request, s []byte) (seat.Reply, error) {
		if r.Client.Door != "codex" {
			t.Fatal(r.Client)
		}
		return seat.Reply{Session: "review-child", Body: task.JSON(approvedRows())}, nil
	}
	r, e := j.ReviewPart(ctx, b, o, v, x.ID)
	check(t, e)
	p.Review, p.Proposal, p.Needs, p.Round = r.Review, r.Proposal, r.Needs, 1
	prop, e := j.VerifiedPart(b, o, v, x.ID)
	check(t, e)
	if !AutomaticFirst(o, x, p, prop.Order) {
		t.Fatal("first proposal not bound", r)
	}
	if _, err := prop.Approve(ctx, j.Home, nil); err == nil {
		t.Fatal("opened without parent")
	}
	if _, e = os.Stat(prop.Order.Tree); !os.IsNotExist(e) {
		t.Fatal("development checkout before approval")
	}
	p.State = "approved"
	check(t, v.Reserve(o.Map.Map, p.ID))
	put(t, b.Base.Root, "clamp.py", "def limit(n): return max(n,1)\n")
	git(t, b.Base.Root, "commit", "-qam", "alter input")
	if _, e = j.AuthorizePart(ctx, b, o, v, p.ID); e == nil || !strings.Contains(e.Error(), "真实起点") {
		t.Fatal("scope change accepted", e)
	}
	git(t, b.Base.Root, "revert", "--no-edit", "HEAD")
	put(t, b.Base.Root, "doc", "unrelated")
	git(t, b.Base.Root, "add", "doc")
	git(t, b.Base.Root, "commit", "-qm", "docs")
	j.Source = j.Dir + "/stage2"
	check(t, os.Mkdir(j.Source, 0700))
	spec, e := j.AuthorizePart(ctx, b, o, v, p.ID)
	check(t, e)
	child, e := Load(j.Home, p.Task, spec)
	check(t, e)
	if child.Part.Parent != "First" || child.Commit != git(t, b.Base.Root, "rev-parse", "HEAD") || child.Commit == prop.Order.Commit {
		t.Fatal("stale child")
	}
	if _, e := os.Stat(child.Tree + "/doc"); e != nil {
		t.Fatal(e)
	}
	t.Run("move to actual base", func(t *testing.T) { testReorderedBase(t, b, o, v.Clone(), j, child) })
	v.Revision = task.Token()
	if _, e = j.VerifiedPart(b, o, v, p.ID); e == nil {
		t.Fatal("lost revision authority")
	}
}

func TestMidflightSplitCarriesOnlyApprovedPaths(t *testing.T) {
	ctx := t.Context()
	prep := trial(t, "")
	prior, e := prep.Prepare(ctx)
	check(t, e)
	spec, e := prior.Approve(ctx, prep.Home, nil)
	check(t, e)
	put(t, spec.Tree, "clamp.py", "def limit(n): return max(n, 1)\n")
	put(t, spec.Tree, "later.py", "todo=1\n")
	git(t, spec.Tree, "add", "clamp.py", "later.py")
	code := git(t, spec.Tree, "write-tree")
	b, e := Amend(ctx, prep.Home, prep.ID, spec, "分两次交付")
	check(t, e)
	m := atlas.Map{Goal: "两次", Why: "分开验收", Interfaces: []string{"limit(n)"}, Blocks: []atlas.Block{
		{ID: "B1", Title: "库", Requirements: []string{"R1"}, Repo: "main", Completion: "merge", After: []string{}},
		{ID: "B2", Title: "联调", Requirements: []string{"R2"}, Repo: "main", Completion: "merge", After: []string{"B1"}},
	}, Excluded: []string{}}
	dir := prep.Home + "/tasks/" + prep.ID
	dst := b.DraftDir()
	put(t, dst, "task.md", bigMap)
	put(t, dst, "first.md", library())
	put(t, dst, "map.md", "\x60\x60\x60json\n"+string(task.JSON(m))+"\n\x60\x60\x60")
	put(t, dst, "changes.json", `[{"from":"R1","how":"改写","to":"R1"},{"from":"A1","how":"改写","to":"A1"},{"from":"A1.1","how":"删除","to":""},{"from":"N1","how":"删除","to":""},{"from":"A2","how":"改写","to":"A2"}]`)
	put(t, dst, "split.json", `[{"path":"clamp.py","block":"B1"}]`)
	d, e := b.ReadDraft()
	check(t, e)
	if b.distribute(ctx, d.Map, code) == nil {
		t.Fatal("lost unassigned edit")
	}
	put(t, dst, "split.json", `[{"path":"clamp.py","block":"B1"},{"path":"later.py","block":"B2"}]`)
	d, e = b.ReadDraft()
	check(t, e)
	check(t, b.Freeze(dir, d))
	i := PlanInput{SplitFrom: code, Draft: d.Digest(), Brief: b.Digest(), Instance: task.Token(), Round: 1}
	j := Job{Input: Input{Instance: i.Instance}, Dir: dir, Home: prep.Home, User: prep.User, Source: b.PlanTree(), Out: dir + "/out", Binary: "/bin/fw"}
	j.ask = func(_ context.Context, r seat.Request, _ []byte) (seat.Reply, error) {
		a := PlanReply{Advice: []string{}}
		for _, v := range [][2]string{{"范围", "总图"}, {"取舍", "指定分仓"}, {"R1", "限幅库"}, {"R2", "调用方"}, {"A1", "限幅行为"}, {"A2", "联调通过"}} {
			a.Rows = append(a.Rows, PlanRow{v[0], v[1], "已检查", false})
		}
		return respond(a), nil
	}
	rep, e := j.RunPlan(ctx, b, i)
	check(t, e)
	check(t, rep.Save(dir))
	grant := Grant{Instance: i.Instance, Brief: i.Brief, Report: rep.ID(), Version: i.Draft, Revision: rep.Revision, ChoiceID: rep.Revision}
	build, e := b.Install(ctx, prep.Home, dir, grant)
	check(t, e)
	order, e := MapOrder(prep.Home, prep.ID, build.Order)
	check(t, e)
	if order.SplitFrom != code || git(t, spec.Tree, "write-tree") != code {
		t.Fatal("not bound to split point")
	}
	raw, e := os.ReadFile(spec.Tree + "/.fw/task.md")
	check(t, e)
	if string(raw) != contract {
		t.Fatal("destroyed original task")
	}
	page, e := order.Page()
	check(t, e)
	board, e := (*atlas.Board)(nil).Adopt(i.Instance, order.Digest(), m, page)
	check(t, e)
	part := board.Part("B1")
	pd := PartDraft{Raw: library()}
	check(t, pd.Save(dir))
	part.Draft, part.Basis = pd.ID(), board.Basis(m.Blocks[0])
	j.Source = dir + "/preview"
	j.Out = dir + "/answer"
	check(t, os.Mkdir(j.Source, 0700))
	j.ask = func(_ context.Context, r seat.Request, _ []byte) (seat.Reply, error) {
		return respond(approvedRows()), nil
	}
	res, e := j.ReviewPart(ctx, b, order, board, "B1")
	check(t, e)
	part.Review, part.Proposal, part.State = res.Review, res.Proposal, "approved"
	check(t, board.Reserve(m, "B1"))
	created, e := j.AuthorizePart(ctx, b, order, board, "B1")
	check(t, e)
	got, e := os.ReadFile(created.Tree + "/clamp.py")
	check(t, e)
	if string(got) != "def limit(n): return max(n, 1)\n" {
		t.Fatal("failed to carry")
	}
	if _, e = os.Stat(created.Tree + "/later.py"); !os.IsNotExist(e) {
		t.Fatal("applied later change early")
	}
	if next, e := Load(prep.Home, part.Task, created); e != nil || next.Before.Observed["A1"].OK {
		t.Fatal("preflight ran on the changes", e)
	}
}

func testReorderedBase(t *testing.T, b Brief, m Order, v *atlas.Board, j Job, old Order) {
	ctx := t.Context()
	x := m.Map.Blocks[0]
	p := v.Part(x.ID)
	dir := j.Home + "/tasks/" + p.Task
	check(t, os.MkdirAll(dir, 0700))
	p.Instance = task.Token()
	put(t, dir, "mailbox.json", string(task.JSON(p.Instance)))
	put(t, old.Tree, "clamp.py", "def limit(n): return max(n, 2)\n")
	git(t, old.Tree, "add", "clamp.py")
	c := &atlas.Carry{Revision: m.Digest(), Task: p.Task, Instance: p.Instance, Order: old.Digest(), Code: git(t, old.Tree, "write-tree"), Pending: []string{"R1"}}
	p.Continue(j.Instance, c)
	if p.Task != "" || p.Slot == c.Task || p.Prior != c.Task || p.State != "empty" || p.Review != "" || p.Proposal != "" {
		t.Fatal("reused old slot or approval")
	}
	if _, _, e := j.transfer(ctx, p, old); e == nil {
		t.Fatal("accepted an unconfirmed handoff")
	}
	state := task.State{Parked: c, Stopped: true}
	put(t, dir, "state.json", string(task.JSON(state)))
	put(t, b.Base.Root, "landed", "independent upstream change")
	git(t, b.Base.Root, "add", "landed")
	git(t, b.Base.Root, "commit", "-qm", "merge predecessor")
	_, current, e := j.startPart(ctx, b, x, p)
	check(t, e)
	page, e := agreement.Parse(library())
	check(t, e)
	tree, e := j.inherited(ctx, p, m, x, current, page)
	check(t, e)
	if tree == old.Base || tree == c.Code || tree == current.Base || git(t, old.Root, "show", tree+":landed") != "independent upstream change" || !strings.Contains(git(t, old.Root, "show", tree+":clamp.py"), "max(n, 2)") {
		t.Fatal("lost work or merged against wrong tree")
	}
	current.Root = t.TempDir()
	if _, _, e = j.transfer(ctx, p, current); e == nil {
		t.Fatal("moved an edit into a different project")
	}
	if _, e = (project.Git{Dir: old.Root}).Run(ctx, "show", old.Base+":landed"); e == nil {
		t.Fatal("original base mutated")
	}
	put(t, dir, "mailbox.json", string(task.JSON(task.Token())))
	if _, _, e = j.transfer(ctx, p, old); e == nil {
		t.Fatal("retired instance accepted")
	}
}
func TestMapFromPossibleFindingRequiresIndependentReproduction(t *testing.T) {
	_, m, _, _ := mapTrial(t)
	page, e := m.Page()
	check(t, e)
	m.FromReport = &task.ReportLink{Task: "Q9", Instance: task.Token(), Version: 2, Paper: strings.Repeat("e", 64), Commit: m.Commit, Possible: true}
	if err := m.repairRule(page); err == nil {
		t.Fatal("accepted a possible cause as a fact")
	}
	m.Map.First = strings.Replace(m.Map.First, "原话：", "原话：可能原因 ", 1)
	check(t, m.repairRule(page))
	m.Map.Blocks[0].Repo = "web"
	if err := m.repairRule(page); err == nil {
		t.Fatal("unrelated baseline")
	}
}
