package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

var ErrMoved = errors.New("目标分支已变化，需要重新合成再核对")

// Respect repository-local identity. The isolated runner never reads a
// user's global Git configuration or signs with an inherited credential.
func (g Git) commit(ctx context.Context, tree, parent, subject string) (string, error) {
	name, err := g.Run(ctx, "config", "--default=Flywheel", "--get", "user.name")
	if err != nil {
		return "", err
	}
	email, err := g.Run(ctx, "config", "--default=flywheel@localhost", "--get", "user.email")
	if err != nil {
		return "", err
	}
	args := []string{"-c", "user.name=" + name, "-c", "user.email=" + email, "commit-tree", "--no-gpg-sign", tree}
	if parent != "" {
		args = append(args, "-p", parent)
	}
	id, err := g.Run(ctx, append(args, "-m", subject)...)
	if err != nil {
		return "", err
	}
	if !evidence.ObjectID(id) {
		return "", errors.New("无法确认交付提交")
	}
	return id, nil
}

// Prepare performs the three-way merge in Git's object database. No
// checkout, branch or user index is changed. Only the final single-parent
// commit will be reachable from the destination.
func (g Git) Prepare(ctx context.Context, branch, from, code, subject string) (task.Transfer, error) {
	p := task.Transfer{Branch: branch, From: from, Code: code, Tree: code}
	if !evidence.ObjectID(from) || !evidence.ObjectID(code) || strings.TrimSpace(subject) == "" || strings.ContainsAny(subject, "\x00\r\n") {
		return p, errors.New("交付的起点、内容或标题无效")
	}
	head, err := g.Resolve(ctx, branch)
	if err != nil {
		return p, err
	}
	p.Head = head
	if head != from {
		side, err := g.commit(ctx, code, from, subject)
		if err != nil {
			return p, err
		}
		out, err := g.Run(ctx, "merge-tree", "--write-tree", "--merge-base="+from, head, side)
		if err != nil {
			return p, fmt.Errorf("合成失败或存在冲突：%w", err)
		}
		if !evidence.ObjectID(out) {
			return p, errors.New("合成没有给出唯一的树")
		}
		p.Tree = out
	}
	current, err := g.object(ctx, head+"^{tree}")
	if err != nil {
		return p, err
	}
	if current == p.Tree {
		p.End = head
		return p, nil
	}
	p.End, err = g.commit(ctx, p.Tree, head, subject)
	return p, err
}

func (g Git) commonDir(ctx context.Context) (string, error) {
	dir, err := g.Run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("Git 公共目录无效")
	}
	return filepath.EvalSymlinks(dir)
}

// Serialize deliveries from separate tasks, including linked worktrees.
// A process death releases the advisory lock. Never unlink its inode.
func (g Git) lock(ctx context.Context) (*os.File, error) {
	dir, err := g.commonDir(ctx)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "fw-delivery.lock"), os.O_CREATE|os.O_RDWR|unix.O_EXLOCK|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, fmt.Errorf("无法独占交付，稍后重试：%w", err)
	}
	return f, nil
}

func (g Git) checkoutFor(ctx context.Context, ref, head string) (Git, error) {
	b, err := g.Run(ctx, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return Git{}, err
	}
	var at Git
	for part := range strings.SplitSeq(b, "\x00\x00") {
		if part == "" {
			continue
		}
		fields := strings.Split(part, "\x00")
		path, ok := strings.CutPrefix(fields[0], "worktree ")
		if !ok || !filepath.IsAbs(path) {
			return Git{}, errors.New("无法核实分支所在检出")
		}
		for _, line := range fields[1:] {
			if line != "branch "+ref {
				continue
			}
			if at.Dir != "" {
				return Git{}, errors.New("同一目标分支有多个检出")
			}
			if fields[1] != "HEAD "+head {
				return Git{}, ErrMoved
			}
			work, err := Repository(ctx, path)
			if err != nil {
				return Git{}, err
			}
			a, err := g.commonDir(ctx)
			if err != nil {
				return Git{}, err
			}
			w, err := work.commonDir(ctx)
			if err != nil || w != a {
				return Git{}, errors.New("分支所在检出不属于这个仓库")
			}
			at = work
		}
	}
	return at, nil
}

func (g Git) validate(ctx context.Context, p task.Transfer) error {
	for _, id := range []string{p.From, p.Code, p.Head, p.Tree, p.End} {
		if !evidence.ObjectID(id) {
			return errors.New("交付记录不完整")
		}
	}
	detail, err := g.Run(ctx, "show", "-s", "--no-show-signature", "--format=%T %P", p.End)
	if err != nil {
		return err
	}
	tree, parents, _ := strings.Cut(detail, " ")
	if tree != p.Tree || p.End != p.Head && parents != p.Head {
		return errors.New("交付提交和验过的内容或目标分支不一致")
	}
	return nil
}

// Apply is idempotent after a lost receipt. For a checked out branch Git
// must update the checkout and ref itself. A fast-forward alone cannot
// detect a rewind, so check both HEAD and the symbolic name again.
func (g Git) Apply(ctx context.Context, p task.Transfer) error {
	f, err := g.lock(ctx)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = g.validate(ctx, p); err != nil {
		return err
	}
	head, err := g.Resolve(ctx, p.Branch)
	if err != nil {
		return err
	}
	ref := "refs/heads/" + p.Branch
	direct, err := g.Run(ctx, "for-each-ref", "--format=%(refname):%(symref)", ref)
	if err != nil || direct != ref+":" {
		return errors.New("需要直接指向提交的目标分支")
	}
	if head == p.End {
		return nil
	}
	if head != p.Head {
		return ErrMoved
	}
	at, err := g.checkoutFor(ctx, ref, p.Head)
	if err != nil {
		return err
	}
	if at.Dir == "" {
		_, err = g.Run(ctx, "update-ref", "--no-deref", ref, p.End, p.Head)
	} else {
		// A repository may request --squash or --no-commit for a normal
		// merge. That can change files without advancing the branch.
		opts, e := at.Run(ctx, "config", "--default=", "--get", "branch."+p.Branch+".mergeoptions")
		if e != nil {
			return e
		}
		if opts != "" {
			return errors.New("目标分支配置了额外的合并选项，未改动检出")
		}
		branch, e := at.Run(ctx, "symbolic-ref", "-q", "HEAD")
		if e != nil || branch != ref {
			return ErrMoved
		}
		tip, e := at.object(ctx, "HEAD")
		if e != nil || tip != p.Head {
			return ErrMoved
		}
		_, err = at.Run(ctx, "-c", "merge.autoStash=false", "merge", "--quiet", "--no-edit", "--no-overwrite-ignore", "--no-autostash", "--no-stat", "--no-squash", "--ff-only", p.End)
	}
	if err != nil {
		return fmt.Errorf("目标检出未能安全更新：%w", err)
	}
	tip, err := g.Resolve(ctx, p.Branch)
	if err != nil || tip != p.End {
		return errors.New("交付后的分支位置无法确认")
	}
	return nil
}
