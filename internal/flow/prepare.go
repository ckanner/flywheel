package flow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

type Proposal struct {
	Order    Order
	Revision string
}
type Prepare struct {
	Incoming                               string
	Also                                   map[string]string
	Large                                  bool
	Alternate                              string
	ReportTask, ReportRevision             string
	DesignID                               string
	Home, User, ID, Root, Raw, ProjectPath string
	Developer, Reviewer                    task.Client
	CheckPlanner                           func(task.Client) error
}

func (p Prepare) begin(ctx context.Context) (Order, error) {
	var blank Order
	if !filepath.IsAbs(p.Home) || !filepath.IsAbs(p.User) || !filepath.IsLocal(p.ID) || p.ID == "." || filepath.Base(p.ID) != p.ID || strings.ContainsAny(p.ID, " \t\n\r") {
		return blank, errors.New("任务编号或目录无效")
	}
	o, e := p.inspect(ctx)
	if e != nil {
		return blank, e
	}
	tree, commit, repo := o.Tree, o.Commit, project.Git{Dir: o.Root}
	if _, e = os.Lstat(filepath.Join(p.Home, "tasks", p.ID)); !os.IsNotExist(e) {
		return blank, errors.New("任务编号已使用")
	}
	if _, e = os.Lstat(tree); os.IsNotExist(e) {
		if e = repo.Checkout(ctx, commit, tree); e != nil {
			return blank, e
		}
	} else if e = repo.Verify(ctx, commit, tree); e != nil {
		return blank, e
	}
	if e = clean(ctx, tree); e != nil {
		return blank, e
	}
	if _, e = os.Lstat(tree + "/.fw"); !os.IsNotExist(e) {
		return blank, errors.New("基线或副本占用了 .fw，须先处理")
	}
	return o, nil
}

func (p Prepare) inspect(ctx context.Context) (Order, error) {
	var blank Order
	runtimeConfig, e := seat.LoadConfig(p.Home)
	if e != nil {
		return blank, e
	}
	limits := runtimeConfig.Limits.Filled()
	repo, e := project.Repository(ctx, p.Root)
	if e != nil {
		return blank, e
	}
	data, e := evidence.Read(filepath.Dir(p.ProjectPath), filepath.Base(p.ProjectPath), 1<<20)
	if e != nil {
		return blank, e
	}
	pr, e := agreement.ProjectFile(data)
	if e != nil {
		return blank, e
	}
	commit, e := repo.Resolve(ctx, pr.Git.From)
	if e != nil {
		return blank, e
	}
	if _, e = repo.Resolve(ctx, pr.Git.Into); e != nil {
		return blank, e
	}
	base, e := repo.Tree(ctx, commit)
	if e != nil {
		return blank, e
	}
	folder, e := repo.BindFolder(ctx, p.Home, commit)
	if e != nil {
		return blank, e
	}
	if folder != nil && (pr.Git.From != "main" || pr.Git.Into != "main" || len(pr.Paths.Bring) > 0 || repo.Origin(ctx) != "") {
		return blank, errors.New("文件夹只使用私有 main 快照，不能外带文件或连接远端")
	}
	cfg, e := filepath.EvalSymlinks(p.ProjectPath)
	if e != nil {
		return blank, e
	}
	if cfg, e = filepath.Abs(cfg); e != nil {
		return blank, e
	}
	configRoot := repo.Dir
	if folder != nil {
		configRoot = folder.Dir
	}
	if rel, e := filepath.Rel(configRoot, cfg); e == nil && filepath.IsLocal(rel) {
		raw, err := repo.Run(ctx, "show", commit+":"+filepath.ToSlash(rel))
		if rel != "project.toml" || err != nil || raw != strings.TrimSuffix(string(data), "\n") {
			return blank, errors.New("仓库内的 project.toml 必须与起点提交一致")
		}
	}
	prefix := filepath.Join(p.Home, "work", p.ID)
	tree := prefix + "/tree"
	return Order{Folder: folder, Settings: cfg, Limits: &limits, Origin: repo.Origin(ctx), Task: p.ID, Root: repo.Dir, Tree: tree, Commit: commit, Base: base, Target: pr.Git.Into, Project: pr, Version: 1, Developer: p.Developer, Reviewer: p.Reviewer}, nil
}

func (p Prepare) Prepare(ctx context.Context) (Proposal, error) {
	var blank Proposal
	page, e := agreement.Parse(p.Raw)
	if e != nil {
		return blank, e
	}
	if page.Size == "大" {
		return blank, errors.New("多段任务请用 fw start 先完成方案对照和约定评审")
	}
	if page.Belongs != "" || page.Output != "代码" || len(page.Questions) != 0 {
		return blank, errors.New("请提供已逐条确认的代码约定")
	}
	o, e := p.begin(ctx)
	if e != nil {
		return blank, e
	}
	o.Raw = p.Raw
	return measure(ctx, p.Home, p.User, o, page, o.Tree)
}

// Baselines always run on the original revision. The editable draft and
// the developer's checkout are never used as evidence for a new version.
func measure(ctx context.Context, home, user string, o Order, page agreement.Page, original string) (Proposal, error) {
	if e := page.CheckProject(o.Project); e != nil {
		return Proposal{}, e
	}
	if err := o.repairRule(page); err != nil {
		return Proposal{}, err
	}
	if err := CheckOrigin(home, o.FromReport); err != nil {
		return Proposal{}, err
	}
	if err := o.Design.Validate(page); err != nil {
		return Proposal{}, err
	}
	if page.Output == "设计稿" || page.Output == "总图" {
		return propose(home, o)
	}
	suite := evidence.Suite{Page: page, Project: o.Project, Original: original, Lab: evidence.Lab{Home: home, User: user, Dir: filepath.Dir(o.Tree), Hidden: []string{o.Root + "/.git"}}}
	before, e := suite.Baseline(ctx, o.Base)
	if e != nil {
		return Proposal{}, e
	}
	o.Before = before
	if e := o.freezeExaminers(home); e != nil {
		return Proposal{}, e
	}
	return propose(home, o)
}
func propose(home string, o Order) (Proposal, error) {
	if o.Map == nil && o.SignedID() == "" && o.Developer.Door == "agy" && o.Developer.Agent == nil {
		src, err := (project.Git{Dir: o.Root}).Run(context.Background(), "ls-tree", "-z", o.Base, "--", task.AgentPath)
		if err != nil {
			return Proposal{}, err
		}
		var id, mode string
		if src != "" {
			s, f, ok := strings.Cut(src, "\t")
			p := strings.Fields(s)
			if !ok || f != task.AgentPath+"\x00" || len(p) != 3 || p[1] != "blob" || !evidence.ObjectID(p[2]) || (p[0] != "100644" && p[0] != "100755") {
				return Proposal{}, errors.New("工作树钩子含链接或不支持的类型")
			}
			mode, id = p[0], p[2]
		}
		a := task.AgentImage(id, mode, seat.AgyHooks(task.Self))
		o.Developer.Agent = &a
	}
	rev := o.Digest()
	// The approved digest binds all commands, model choices and observed results.
	if e := writeOnce(filepath.Join(home, "drafts", o.Task), rev+".json", task.JSON(o)); e != nil {
		return Proposal{}, e
	}
	return Proposal{o, rev}, nil
}

func clean(ctx context.Context, tree string) error { return cleanWork(ctx, tree, nil) }
func cleanWork(ctx context.Context, tree string, a *task.AgentFile) error {
	args := []string{"status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored", "--", ".", ":(exclude,icase).fw"}
	if a != nil && a.Check(tree) == nil {
		if _, e := (project.Git{Dir: tree}).Run(ctx, "diff-index", "--quiet", "--cached", "HEAD", "--", task.AgentPath); e != nil {
			return errors.New("钩子路径有额外暂存内容")
		}
		args = append(args, ":(exclude,literal)"+task.AgentPath)
	}
	v, e := (project.Git{Dir: tree}).Run(ctx, args...)
	if e != nil {
		return e
	}
	if v != "" {
		return errors.New("工作树已改动，请用新编号重新准备")
	}
	return nil
}
func Proposed(home, id, rev string) (Order, error) {
	if !hashID(rev) || id == "." || !filepath.IsLocal(id) || filepath.Base(id) != id {
		return Order{}, errors.New("待批准编号无效")
	}
	raw, e := evidence.Read(filepath.Join(home, "drafts", id), rev+".json", task.JSONLimit)
	if e != nil {
		return Order{}, e
	}
	var o Order
	if task.DecodeInput(raw, &o) != nil || o.Digest() != rev || o.Task != id || o.Tree != filepath.Join(home, "work", id, "tree") {
		return Order{}, errors.New("待批准版本已变化")
	}
	return o, nil
}
func (p Proposal) Approve(ctx context.Context, home string, choices map[string]string) (task.Spec, error) {
	return p.approve(ctx, home, choices, false)
}

// A live task already owns .fw and has a registered mailbox lock.
func (p Proposal) approve(ctx context.Context, home string, choices map[string]string, registered bool) (task.Spec, error) {
	var none task.Spec
	o, err := Proposed(home, p.Order.Task, p.Revision)
	if err != nil {
		return none, err
	}
	if p.Order.Digest() != p.Revision || o.Part != nil && !registered {
		return none, errors.New("请核对当前版本")
	}
	if e := CheckOrigin(home, o.FromReport); e != nil {
		return none, e
	}
	if err = o.Folder.Live(ctx, home, project.Git{Dir: o.Root}, o.Commit); err != nil {
		return none, err
	}
	if e := o.verifyArt(home); e != nil {
		return none, e
	}
	if o.Map != nil {
		if !registered {
			return none, errors.New("请在总图的批准页确认")
		}
		o.Decisions = choices
		spec, err := o.Spec()
		if err == nil {
			_, err = Seal(home, o)
		}
		return spec, err
	}
	if o.SignedID() != "" {
		if !registered || len(choices) != 0 {
			return none, errors.New("只在签收页确认稿件")
		}
		spec, err := o.Spec()
		if err == nil {
			_, err = Seal(home, o)
		}
		return spec, err
	}
	repo := project.Git{Dir: o.Root}
	current, e := repo.Resolve(ctx, o.Project.Git.From)
	if e != nil {
		return none, e
	}
	if current != o.Commit {
		return none, errors.New("起点分支已更新，先重新准备基线")
	}
	if e = repo.Verify(ctx, o.Commit, o.Tree); e != nil {
		return none, e
	}
	w := project.Git{Dir: o.Tree}
	installed := false
	if e = cleanWork(ctx, o.Tree, o.Developer.Agent); e != nil {
		if o.Initial == "" || !registered || !w.IsPortion(ctx, o.Base, o.Initial) {
			return none, e
		}
		installed = true
	}
	o.Decisions = choices
	spec, e := o.Spec()
	if e != nil {
		return none, e
	}
	// Validate every local transfer before touching the checkout. In
	// particular never put these bytes into an order or a Git object.
	local := map[string][]byte{}
	total := 0
	for _, name := range o.Project.Paths.Bring {
		if !agreement.Local(name) || !w.Ignored(ctx, name) {
			return none, fmt.Errorf("带入 %s 必须是项目已忽略的本地文件", name)
		}
		b, err := evidence.Read(o.Root, name, 8<<20)
		if err != nil {
			return none, fmt.Errorf("带入 %s %w", name, err)
		}
		total += len(b)
		if total > 64<<20 {
			return none, errors.New("带入文件合计超过 64 MiB")
		}
		local[name] = b
	}
	if st, err := os.Lstat(o.Tree + "/.fw"); os.IsNotExist(err) {
		if err = os.Mkdir(o.Tree+"/.fw", 0700); err != nil {
			return none, err
		}
	} else if err != nil || !registered || !st.IsDir() {
		return none, errors.New("批准前工作树里出现了 .fw，未写入约定")
	}
	if o.Initial != "" && !installed {
		if e = w.ApplyPortion(ctx, o.Base, o.Initial); e != nil {
			return none, e
		}
		if !w.IsPortion(ctx, o.Base, o.Initial) {
			return none, errors.New("移交后内容与批准不符，已保留副本")
		}
	}
	if err := o.attach(home); err != nil {
		return none, err
	}
	if err := writeOnce(o.Tree+"/.fw", "task.md", []byte(o.Raw)); err != nil {
		return none, err
	}
	for _, name := range o.Project.Paths.Bring {
		if err := bring(o, name, local[name]); err != nil {
			return none, fmt.Errorf("带入 %s %w", name, err)
		}
	}
	if a := o.Developer.Agent; a != nil {
		if err := a.Install(o.Tree, seat.AgyHooks(task.Self)); err != nil {
			return none, err
		}
	}
	if _, e = Seal(home, o); e != nil {
		return none, e
	}
	return spec, nil
}
func bring(o Order, name string, b []byte) error {
	root, e := os.OpenRoot(o.Tree)
	if e != nil {
		return e
	}
	defer root.Close()
	if e = root.MkdirAll(filepath.Dir(name), 0700); e != nil {
		return e
	}
	f, e := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(e) {
		v, err := evidence.Read(o.Tree, name, 8<<20)
		if err == nil && bytes.Equal(v, b) {
			return nil
		}
	}
	if e != nil {
		return e
	}
	if _, e = f.Write(b); e != nil {
		f.Close()
		return e
	}
	return f.Close()
}
