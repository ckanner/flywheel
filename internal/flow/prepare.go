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
	"github.com/ckanner/flywheel/internal/task"
)

type Proposal struct {
	Order    Order
	Revision string
}
type Prepare struct {
	Home, User, ID, Root, Raw, ProjectPath string
	Developer, Reviewer                    task.Client
}

func (p Prepare) Prepare(ctx context.Context) (Proposal, error) {
	var blank Proposal
	if !filepath.IsAbs(p.Home) || !filepath.IsAbs(p.User) || !filepath.IsLocal(p.ID) || p.ID == "." || filepath.Base(p.ID) != p.ID || strings.ContainsAny(p.ID, " \t\n\r") {
		return blank, errors.New("任务编号或目录无效")
	}
	page, e := agreement.Parse(p.Raw)
	if e != nil {
		return blank, e
	}
	if page.Output != "代码" || len(page.Questions) != 0 {
		return blank, errors.New("请提供已逐条确认的代码约定")
	}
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
	if e = page.CheckProject(pr); e != nil {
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
	cfg, e := filepath.EvalSymlinks(p.ProjectPath)
	if e != nil {
		return blank, e
	}
	if cfg, e = filepath.Abs(cfg); e != nil {
		return blank, e
	}
	if rel, e := filepath.Rel(repo.Dir, cfg); e == nil && filepath.IsLocal(rel) {
		raw, err := repo.Run(ctx, "show", commit+":"+filepath.ToSlash(rel))
		if rel != "project.toml" || err != nil || raw != strings.TrimSuffix(string(data), "\n") {
			return blank, errors.New("仓库内的 project.toml 必须与起点提交一致")
		}
	}
	prefix := filepath.Join(p.Home, "work", p.ID)
	tree := prefix + "/tree"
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
	suite := evidence.Suite{Page: page, Project: pr, Original: tree, Lab: evidence.Lab{Home: p.Home, User: p.User, Dir: prefix, Hidden: []string{repo.Dir + "/.git"}}}
	before, e := suite.Baseline(ctx, base)
	if e != nil {
		return blank, e
	}
	o := Order{Task: p.ID, Root: repo.Dir, Tree: tree, Commit: commit, Base: base, Target: pr.Git.Into, Raw: p.Raw, Project: pr, Before: before, Version: 1, Developer: p.Developer, Reviewer: p.Reviewer}
	rev := o.Digest()
	// The approved digest binds all commands, model choices and observed results.
	if e = writeOnce(filepath.Join(p.Home, "drafts", p.ID), rev+".json", task.JSON(o)); e != nil {
		return blank, e
	}
	return Proposal{o, rev}, nil
}

func clean(ctx context.Context, tree string) error {
	v, e := (project.Git{Dir: tree}).Run(ctx, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored", "--", ".", ":(exclude,icase).fw")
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
	var none task.Spec
	o, err := Proposed(home, p.Order.Task, p.Revision)
	if err != nil {
		return none, err
	}
	if p.Order.Digest() != p.Revision {
		return none, errors.New("请核对当前版本")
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
	if e = clean(ctx, o.Tree); e != nil {
		return none, e
	}
	o.Decisions = choices
	spec, e := o.Spec()
	if e != nil {
		return none, e
	}
	// Validate every local transfer before touching the checkout. In
	// particular never put these bytes into an order or a Git object.
	local := map[string][]byte{}
	w := project.Git{Dir: o.Tree}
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
	if _, e = os.Lstat(o.Tree + "/.fw"); !os.IsNotExist(e) {
		return none, errors.New("批准前工作树里出现了 .fw，未写入约定")
	}
	if err := os.Mkdir(o.Tree+"/.fw", 0700); err != nil {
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
