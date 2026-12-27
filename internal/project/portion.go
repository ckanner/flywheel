package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/task"
)

// Portion is a subset of a pinned pre-split tree. Nothing from the old
// working directory or its mutable index is read at replay time.
type Portion struct {
	From, Code string
	Paths      []string
}

func (g Git) Changed(ctx context.Context, from, to string) ([]string, error) {
	var paths []string
	if !evidence.ObjectID(from) || !evidence.ObjectID(to) {
		return nil, errors.New("缺少起点或候选")
	}
	raw, e := g.call(ctx, nil, nil, "diff", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "-z", from, to, "--")
	if e != nil {
		return nil, e
	}
	for _, name := range strings.Split(raw, "\x00") {
		if name == "" {
			continue
		}
		if !reviewable(name) {
			return nil, fmt.Errorf("不可移交的文件 %q", name)
		}
		paths = append(paths, name)
	}
	return paths, nil
}
func (g Git) patch(ctx context.Context, from, to string, paths []string) (string, error) {
	if !evidence.ObjectID(from) || !evidence.ObjectID(to) {
		return "", errors.New("移交缺少起点或候选")
	}
	args := []string{"--literal-pathspecs", "diff", "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/", from, to, "--"}
	for i, k := range paths {
		if !reviewable(k) || slices.Contains(paths[:i], k) {
			return "", errors.New("移交文件名重复或无效")
		}
	}
	return g.call(ctx, nil, nil, append(args, paths...)...)
}

// Resolve three-way conflicts against the real starting tree in a private
// index before making the first change in the child's worktree.
func (p Portion) Rebase(ctx context.Context, g Git, base, dir string) (string, error) {
	if len(p.Paths) == 0 || !evidence.ObjectID(base) || !filepath.IsAbs(dir) {
		return "", errors.New("未选择移交文件")
	}
	raw, e := g.patch(ctx, p.From, p.Code, p.Paths)
	if e != nil || raw == "" {
		return "", errors.Join(e, errors.New("原改动已不存在"))
	}
	index := filepath.Join(dir, "partial-"+task.Token())
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, e = g.call(ctx, nil, env, "read-tree", base); e != nil {
		return "", e
	}
	if _, e = g.call(ctx, []byte(raw), env, "apply", "--cached", "--3way", "--whitespace=nowarn", "-"); e != nil {
		return "", fmt.Errorf("先前改动与实际起点冲突，未写入 %w", e)
	}
	text, e := g.call(ctx, nil, env, "write-tree")
	if e != nil {
		return "", e
	}
	tree := strings.TrimSpace(text)
	paths, e := g.Changed(ctx, base, tree)
	if e != nil {
		return "", e
	}
	for _, k := range paths {
		if !slices.Contains(p.Paths, k) {
			return "", errors.New("移交路径扩出了已批准的清单")
		}
	}
	return tree, nil
}
func (g Git) ApplyPortion(ctx context.Context, base, tree string) error {
	if base == tree {
		return nil
	}
	data, e := g.patch(ctx, base, tree, nil)
	if e != nil {
		return e
	}
	if data == "" {
		return errors.New("移交补丁为空")
	}
	if _, e = g.call(ctx, []byte(data), nil, "apply", "--check", "--whitespace=nowarn", "-"); e != nil {
		// A crash after applying must not apply the reverse edit, or accept
		// a merely similar tree. Compare every tracked and untracked path.
		return errors.Join(e, errors.New("已有改动与移交内容不符"))
	}
	_, e = g.call(ctx, []byte(data), nil, "apply", "--whitespace=nowarn", "-")
	return e
}
func (g Git) IsPortion(ctx context.Context, base, tree string) bool {
	if !evidence.ObjectID(base) || !evidence.ObjectID(tree) {
		return false
	}
	index := filepath.Join(filepath.Dir(g.Dir), "verify-"+task.Token())
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, e := g.call(ctx, nil, env, "read-tree", base); e != nil {
		return false
	}
	if _, e := g.call(ctx, nil, env, "add", "-A", "--", ".", ":(exclude,icase).fw"); e != nil {
		return false
	}
	result, e := g.call(ctx, nil, env, "write-tree")
	return e == nil && strings.TrimSpace(result) == tree
}
