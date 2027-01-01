package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/task"
)

// Retirement is bound to the approved workspaces and the local merge
// receipt. It never discovers targets by scanning worktree names.
type Retirement struct {
	Agent                 *task.AgentFile `json:",omitempty"`
	Work, Instance, Order string
	Transfer              task.Transfer
	Base                  string
	Planning              bool
	Bring                 []string
}

func (r Retirement) Key() string { return agreement.Digest(string(task.JSON(r))) }

type workspace struct {
	agent                    *task.AgentFile
	path, moved, saved, tree string
	bring                    []string
}

func (g Git) checkRetired(ctx context.Context, w workspace, dir, base string) error {
	if st, e := os.Lstat(dir); e != nil || !st.IsDir() {
		return errors.New("工作树路径已改变")
	}
	if st, e := os.Lstat(dir + "/.git"); e != nil || !st.Mode().IsRegular() {
		return errors.New("工作树登记有变化")
	}
	if e := g.Verify(ctx, base, dir); e != nil {
		return e
	}
	work := Git{Dir: dir}
	if _, e := work.Run(ctx, "diff-index", "--cached", "--quiet", base, "--"); e != nil {
		return errors.New("工作树有额外暂存内容")
	}
	raw, e := g.Run(ctx, "ls-tree", "-rz", "--full-tree", w.tree)
	if e != nil {
		return e
	}
	return task.VerifyMounted(dir, raw, w.agent, func(name string, f fs.DirEntry) (bool, error) {
		switch name {
		case ".git":
			return f.Type().IsRegular(), nil
		case ".fw":
			if !f.IsDir() {
				return false, errors.New("工作树元数据不是目录")
			}
			if _, e := os.Lstat(w.saved); !os.IsNotExist(e) {
				return false, errors.New("工作树元数据备份已存在")
			}
			return true, nil
		}
		if slices.Contains(w.bring, name) {
			a, e := evidence.Read(g.Dir, name, 8<<20)
			if e != nil {
				return false, e
			}
			b, e := evidence.Read(dir, name, 8<<20)
			if e != nil || !bytes.Equal(a, b) {
				return false, fmt.Errorf("带入文件 %s 已变化", name)
			}
			return true, nil
		}
		return false, nil
	})
}

func (g Git) Retire(ctx context.Context, r Retirement, apply string) error {
	p := r.Transfer
	if !task.ValidInstance(r.Instance) || !filepath.IsAbs(r.Work) || !evidence.ObjectID(r.Base) || r.Order == "" || apply != "" && apply != r.Key() {
		return errors.New("清理版本不符")
	}
	st, e := os.Lstat(r.Work)
	if e != nil || !st.IsDir() {
		return errors.New("工作空间不存在或是链接")
	}
	if e = g.validate(ctx, p); e != nil {
		return e
	}
	if tree, err := g.Tree(ctx, p.From); err != nil || tree != r.Base {
		return errors.New("交付起点和基线不同")
	}
	if apply != "" {
		lock, e := g.lock(ctx)
		if e != nil {
			return e
		}
		defer lock.Close()
	}
	var places []workspace
	include := func(name, tree string, bring []string) error {
		path := filepath.Join(r.Work, name)
		w := workspace{nil, path, path + "-retiring", path + "-metadata", tree, bring}
		if name == "tree" {
			w.agent = r.Agent
		}
		old, err := os.Lstat(path)
		staged, ste := os.Lstat(w.moved)
		if !os.IsNotExist(err) && err != nil {
			return err
		}
		if !os.IsNotExist(ste) && ste != nil {
			return ste
		}
		if old == nil && staged == nil {
			if st, e := os.Lstat(w.saved); e != nil || !st.IsDir() {
				return errors.New("工作树已不在原处，缺少元数据备份")
			}
			return nil
		}
		if old != nil && staged != nil {
			return errors.New("工作树和清理目录同时存在")
		}
		if old == nil {
			w.path = w.moved
		}
		if err := g.checkRetired(ctx, w, w.path, p.From); err != nil {
			return err
		}
		if _, err := os.Lstat(w.path + "/.fw"); os.IsNotExist(err) {
			if st, e := os.Lstat(w.saved); e != nil || !st.IsDir() {
				return errors.New("工作树元数据缺失")
			}
		} else if err != nil {
			return err
		}
		places = append(places, w)
		return nil
	}
	if err := include("tree", p.Code, r.Bring); err != nil {
		return err
	}
	if r.Planning {
		if err := include("plan", r.Base, nil); err != nil {
			return err
		}
	}
	if apply == "" {
		return nil
	}
	// Keep both ends reachable even when the user's branch is later
	// deleted. Only create a missing direct ref, or verify our own.
	for _, oid := range []string{p.From, p.End, p.Code} {
		ref := "refs/fw/" + r.Instance + "/" + oid
		old, e := g.Run(ctx, "for-each-ref", "--format=%(refname):%(objectname):%(symref)", ref)
		if e != nil {
			return e
		}
		if old == "" {
			if _, e = g.Run(ctx, "update-ref", "--no-deref", ref, oid, ""); e != nil {
				return e
			}
		} else if old != ref+":"+oid+":" {
			return errors.New("交付引用已变化")
		}
	}
	for _, w := range places {
		if w.path != w.moved {
			if _, e := g.Run(ctx, "worktree", "move", w.path, w.moved); e != nil {
				return e
			}
		}
		// Moving first narrows the race with an editor saving a file to
		// its original path. Check all files again at the private path.
		if e := g.checkRetired(ctx, w, w.moved, p.From); e != nil {
			return e
		}
		if _, e := os.Lstat(w.moved + "/.fw"); e == nil {
			if e = os.Rename(w.moved+"/.fw", w.saved); e != nil {
				return e
			}
		} else if !os.IsNotExist(e) {
			return e
		}
		if e := g.checkRetired(ctx, w, w.moved, p.From); e != nil {
			return e
		}
		if _, e := g.Run(ctx, "worktree", "remove", "--force", w.moved); e != nil {
			return e
		}
	}
	return nil
}
