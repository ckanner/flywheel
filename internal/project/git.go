// Package project owns operations on the user's local Git repository.
// No project-supplied name is evaluated by a shell.
package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/task"
)

type Git struct{ Dir string }

func (g Git) call(ctx context.Context, stdin []byte, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := []string{"/usr/bin/git", "--no-optional-locks", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "core.sparseCheckout=false", "-c", "submodule.recurse=false"}
	vars := append(sandbox.Environment(os.TempDir()), "LC_ALL=C", "GIT_NO_REPLACE_OBJECTS=1")
	if task.Role == "judge" || task.Role == "wake" {
		out, err := task.Sync(ctx, 2*time.Minute, cmd[0], append(cmd[1:], args...), func(c *exec.Cmd) {
			c.Dir, c.Env, c.Stdin = g.Dir, append(vars, env...), bytes.NewReader(stdin)
		})
		if err != nil {
			return "", fmt.Errorf("git %s %w", args[0], err)
		}
		return string(out), nil
	}
	n, b, e := evidence.Capture(ctx, g.Dir, append(vars, env...), append(cmd, args...), stdin, evidence.OutputLimit)
	if e != nil {
		return "", fmt.Errorf("git %s %w", args[0], e)
	}
	if n != 0 {
		return "", fmt.Errorf("git %s 退出 %d %s", args[0], n, strings.TrimSpace(string(b[:min(len(b), 2048)])))
	}
	return string(b), nil
}
func (g Git) Run(ctx context.Context, args ...string) (string, error) {
	out, e := g.call(ctx, nil, nil, args...)
	return strings.TrimSuffix(out, "\n"), e
}

// check-ignore rejects --literal-pathspecs. Use its unquoted protocol
// and reject magic on input as well as non-matching output.
func (g Git) Ignored(ctx context.Context, name string) bool {
	if name == "" || strings.HasPrefix(name, ":") || strings.ContainsRune(name, 0) {
		return false
	}
	in := name + "\x00"
	out, e := g.call(ctx, []byte(in), nil, "check-ignore", "-z", "--stdin")
	return e == nil && out == in
}

func Repository(ctx context.Context, dir string) (Git, error) {
	abs, e := filepath.Abs(dir)
	if e != nil {
		return Git{}, e
	}
	g := Git{Dir: abs}
	loc, e := g.Run(ctx, "rev-parse", "--show-toplevel")
	if e != nil {
		return Git{}, e
	}
	loc, e = filepath.EvalSymlinks(loc)
	if e != nil || !filepath.IsAbs(loc) || strings.ContainsAny(loc, "\n\r") {
		return Git{}, errors.New("项目根目录无效")
	}
	return Git{Dir: loc}, nil
}
func (g Git) Resolve(ctx context.Context, branch string) (string, error) {
	if branch == "" || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "refs/") || strings.HasPrefix(branch, "@") || branch == "HEAD" {
		return "", errors.New("需要本地分支短名")
	}
	name := "refs/heads/" + branch
	if _, err := g.Run(ctx, "check-ref-format", name); err != nil {
		return "", err
	}
	return g.object(ctx, name+"^{commit}")
}
func (g Git) object(ctx context.Context, expr string) (string, error) {
	id, e := g.Run(ctx, "rev-parse", "--verify", "--end-of-options", expr)
	if e != nil {
		return "", e
	}
	if !evidence.ObjectID(id) {
		return "", errors.New("无法确认 Git 对象")
	}
	return id, nil
}
func (g Git) Tree(ctx context.Context, commit string) (string, error) {
	if !evidence.ObjectID(commit) {
		return "", errors.New("提交编号无效")
	}
	return g.object(ctx, commit+"^{tree}")
}
func (g Git) Checkout(ctx context.Context, commit, dir string) error {
	if !evidence.ObjectID(commit) || !filepath.IsAbs(dir) {
		return errors.New("工作树位置或提交无效")
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return fmt.Errorf("工作树位置已使用 %s", dir)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if _, e := g.Run(ctx, "worktree", "add", "--quiet", "--detach", dir, commit); e != nil {
		return e
	}
	return g.Verify(ctx, commit, dir)
}
func (g Git) Verify(ctx context.Context, commit, dir string) error {
	work, e := Repository(ctx, dir)
	if e != nil {
		return e
	}
	real, e := filepath.EvalSymlinks(dir)
	if e != nil || work.Dir != real || real == g.Dir {
		return errors.New("任务需要独立工作树")
	}
	head, e := work.object(ctx, "HEAD")
	if e != nil || head != commit {
		return errors.New("独立工作树的提交已变化")
	}
	common := func(g Git) (string, error) {
		p, e := g.Run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if e != nil {
			return "", e
		}
		return filepath.EvalSymlinks(p)
	}
	repo, e := common(g)
	if e != nil {
		return e
	}
	own, e := common(work)
	if e != nil || repo != own {
		return errors.New("工作树不属于当前仓库")
	}
	out, e := work.Run(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	if e != nil || out != "HEAD" {
		return errors.New("任务工作树不能占用本地分支")
	}
	return nil
}

// Do not honor configured text conversion helpers when displaying a diff.
func (g Git) ChangeText(ctx context.Context, from, to string) (string, error) {
	if !evidence.ObjectID(from) || !evidence.ObjectID(to) {
		return "", errors.New("无效的改动版本")
	}
	return g.Run(ctx, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all", from, to, "--")
}
