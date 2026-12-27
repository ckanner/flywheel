package project

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/task"
)

// Export materializes a reviewed tree in a new directory inside a registered
// job. It never changes the working copy, its index, or its refs.
func (g Git) Export(ctx context.Context, tree, dst string) error {
	if !evidence.ObjectID(tree) || !filepath.IsAbs(dst) {
		return errors.New("缺少冻结的项目起点")
	}
	kind, e := g.Run(ctx, "cat-file", "-t", tree)
	if e != nil || kind != "tree" {
		return errors.New("起点不是当前仓库的代码树")
	}
	if e = os.Mkdir(dst, 0700); e != nil {
		return e
	}
	repo, e := g.Run(ctx, "rev-parse", "--absolute-git-dir")
	if e != nil {
		return e
	}
	index := filepath.Join(filepath.Dir(dst), "index-"+task.Token())
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, e = g.call(ctx, nil, env, "read-tree", tree); e != nil {
		return e
	}
	if _, e = g.call(ctx, nil, env, "-C", dst, "--git-dir="+repo, "--work-tree=.", "checkout-index", "--all", "--prefix=./"); e != nil {
		return e
	}
	return fs.WalkDir(os.DirFS(dst), ".", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if strings.EqualFold(d.Name(), ".fw") || strings.EqualFold(d.Name(), ".git") {
			return errors.New("副本内有保留目录")
		}
		if d.Type()&fs.ModeSymlink != 0 {
			to, e := os.Readlink(filepath.Join(dst, p))
			if e != nil {
				return e
			}
			if filepath.IsAbs(to) || !filepath.IsLocal(filepath.Join(filepath.Dir(p), to)) {
				return errors.New("不能使用指向副本外的链接")
			}
		}
		return nil
	})
}

// Touched reports a path-level overlap with a proposed scope. Unknown
// outputs must not silently authorize the next task.
func (g Git) Touched(ctx context.Context, from, to string, match func(string) bool) (bool, error) {
	if !evidence.ObjectID(from) || !evidence.ObjectID(to) {
		return false, errors.New("缺少比较起点")
	}
	raw, e := g.call(ctx, nil, nil, "diff", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "-z", from, to, "--")
	if e != nil {
		return false, e
	}
	for _, v := range strings.Split(raw, "\x00") {
		if v != "" && match(v) {
			return true, nil
		}
	}
	return false, nil
}
func (g Git) Includes(ctx context.Context, commit, ancestor string) bool {
	if !evidence.ObjectID(commit) || !evidence.ObjectID(ancestor) {
		return false
	}
	_, e := g.Run(ctx, "merge-base", "--is-ancestor", ancestor, commit)
	return e == nil
}
