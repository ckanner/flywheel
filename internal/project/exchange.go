package project

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// Both names are on the same volume. After an atomic exchange, the old
// directory (including empty directories, ACLs and extended attributes)
// stays under this sibling. Never automatically remove a backup.
func (f Folder) Backup(p task.Delivery) string {
	key := agreement.Digest(string(task.JSON([]any{f, p.Transfer, p.Request, p.Page})))
	return filepath.Join(filepath.Dir(f.Dir), ".fw-backup-"+key[:24], "original")
}

type exchange struct {
	Original, Candidate, Tree string
}

func (f Folder) validate(ctx context.Context, home string, g Git, p task.Delivery) error {
	src, e := g.FolderSource(home)
	if e != nil || src == "" || src != f.Dir || p.From != f.Commit || p.Head != p.From || p.Code != p.Tree || p.Branch != "main" || p.Request == "" || p.Page < 1 || p.Status != task.Applying {
		return errors.New("文件夹交付凭据无效")
	}
	if e = g.validate(ctx, p.Transfer); e != nil {
		return e
	}
	if p.Head == p.End {
		if err := f.Live(ctx, home, g, p.From); err != nil {
			return err
		}
	}
	return nil
}
func copyForExchange(ctx context.Context, src, dst string) error {
	args := []string{"-cRPp", src, dst}
	env := sandbox.Environment(os.TempDir())
	// Use the judge's existing registration and cancellation machinery.
	if task.Role == "judge" || task.Role == "wake" || task.Role == "stage" {
		_, e := task.Sync(ctx, 2*time.Minute, "/bin/cp", args, func(c *exec.Cmd) { c.Env = env })
		return e
	}
	n, _, e := evidence.Capture(ctx, filepath.Dir(dst), env, append([]string{"/bin/cp"}, args...), nil, 4096)
	if e != nil || n != 0 {
		return errors.New("无法保留文件夹属性，未交付")
	}
	return nil
}
func stageFiles(ctx context.Context, dir string, from, to snapshotDir) error {
	root, e := os.OpenRoot(dir)
	if e != nil {
		return e
	}
	defer root.Close()
	old := map[string]item{}
	for _, r := range from.List {
		old[r.Name] = r
		if _, ok := to.files[r.Name]; !ok && !r.Mode.IsDir() {
			if e = root.Remove(r.Name); e != nil {
				return e
			}
		}
	}
	for _, r := range to.List {
		if e = ctx.Err(); e != nil {
			return e
		}
		if r.Name == "." {
			continue
		}
		prior, had := old[r.Name]
		if r.Mode.IsDir() {
			if had && prior.Mode.IsDir() {
				continue
			}
			if e = root.Mkdir(r.Name, 0700); e != nil {
				return e
			}
			continue
		}
		if had && prior.Mode.IsDir() {
			return fmt.Errorf("不能覆盖原目录 %s", r.Name)
		}
		mode, flags := fs.FileMode(0600), os.O_WRONLY|unix.O_NOFOLLOW
		if had {
			mode = prior.Mode.Perm()
			if prior.Hash == r.Hash && mode&0100 == r.Mode&0100 {
				continue
			}
		} else {
			flags |= os.O_CREATE | os.O_EXCL
		}
		if r.Mode&0100 != 0 {
			mode |= 0100
		} else {
			mode &^= 0111
		}
		fd, e := root.OpenFile(r.Name, flags, mode)
		if e != nil {
			return e
		}
		st, err := fd.Stat()
		if err != nil || !st.Mode().IsRegular() {
			fd.Close()
			return errors.New("暂存文件已变化")
		}
		if e = fd.Truncate(0); e == nil {
			_, e = fd.Write(to.files[r.Name])
		}
		if e = errors.Join(e, fd.Chmod(mode), fd.Sync(), fd.Close()); e != nil {
			return e
		}
	}
	return nil
}

func folderDir(dir string) (*os.File, error) {
	return os.OpenFile(dir, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_DIRECTORY, 0)
}
func (f Folder) Apply(ctx context.Context, home string, g Git, p task.Delivery) error {
	return f.exchange(ctx, home, g, p, nil)
}
func (f Folder) exchange(ctx context.Context, home string, g Git, p task.Delivery, before func()) error {
	lock, e := g.lock(ctx)
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = f.validate(ctx, home, g, p); e != nil {
		return e
	}
	if head, e := g.Resolve(ctx, p.Branch); e != nil || head != p.Head {
		return errFolderChanged
	}
	if e = f.Live(ctx, home, g, p.From); e != nil || p.End == p.Head {
		return e
	}
	scratch, e := os.MkdirTemp(g.Dir, ".delivery-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(scratch)
	candidate := filepath.Join(scratch, "reviewed")
	if e = g.Export(ctx, p.Tree, candidate); e != nil {
		return e
	}
	next, e := scanFolder(ctx, candidate)
	if e != nil {
		return e
	}
	original, e := scanFolder(ctx, f.Dir)
	if e != nil || original.seal() != f.Seal {
		return errFolderChanged
	}
	parent, e := folderDir(filepath.Dir(f.Dir))
	if e != nil {
		return e
	}
	defer parent.Close()
	backup := f.Backup(p)
	container := filepath.Dir(backup)
	if e = os.Mkdir(container, 0700); e != nil {
		return fmt.Errorf("备份位置不可用，保留原件 %w", e)
	}
	target, e := folderDir(container)
	if e != nil {
		return e
	}
	defer target.Close()
	if e = copyForExchange(ctx, f.Dir, backup); e != nil {
		return e
	}
	if _, e = scanFolder(ctx, backup); e != nil {
		return e
	}
	if e = stageFiles(ctx, backup, original, next); e != nil {
		return e
	}
	staged, e := scanFolder(ctx, backup)
	if e != nil {
		return e
	}
	tree, e := staged.tree(ctx, g)
	if e != nil || tree != p.Tree {
		return errors.New("暂存结果与验收代码不符，未替换原文件夹")
	}
	receipt := exchange{f.Seal, staged.seal(), tree}
	if e = folderWrite(filepath.Join(container, "exchange.json"), task.JSON(receipt)); e != nil {
		return e
	}
	if e = errors.Join(target.Sync(), parent.Sync()); e != nil {
		return e
	}
	if before != nil {
		before()
	}
	if e = f.Live(ctx, home, g, p.From); e != nil {
		return e
	}
	if current, e := scanFolder(ctx, backup); e != nil || current.seal() != receipt.Candidate {
		return errors.New("暂存目录有变化")
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	// There is no copy-in-place fallback. Either the two directory entries
	// exchange in one filesystem operation, or the source stays untouched.
	if e = unix.RenameatxNp(int(parent.Fd()), filepath.Base(f.Dir), int(target.Fd()), "original", unix.RENAME_SWAP); e != nil {
		return fmt.Errorf("文件系统不能交换这两个目录，未覆盖原件 %w", e)
	}
	task.Point("folder-exchanged")
	if e = errors.Join(target.Sync(), parent.Sync()); e != nil {
		return e
	}
	ok, e := f.confirm(ctx, g, p)
	if e != nil || !ok {
		return fmt.Errorf("请核对原目录和备份 %s，暂未确认交付", backup)
	}
	return nil
}

// Recover only confirms a completed exchange. No lost acknowledgment can
// trigger a second swap. A new local edit cannot be mistaken for delivery.
func (f Folder) Recovered(ctx context.Context, home string, g Git, p task.Delivery) (bool, error) {
	lock, e := g.lock(ctx)
	if e != nil {
		return false, e
	}
	defer lock.Close()
	if e = f.validate(ctx, home, g, p); e != nil {
		return false, e
	}
	return f.confirm(ctx, g, p)
}
func (f Folder) confirm(ctx context.Context, g Git, p task.Delivery) (bool, error) {
	head, e := g.Resolve(ctx, p.Branch)
	if e != nil {
		return false, e
	}
	if p.End == p.Head {
		return head == p.End, nil
	}
	backup := f.Backup(p)
	var proof exchange
	path := filepath.Join(filepath.Dir(backup), "exchange.json")
	b, e := evidence.Read(filepath.Dir(path), filepath.Base(path), 16<<10)
	if os.IsNotExist(e) {
		return false, nil
	}
	if e != nil || task.DecodeInput(b, &proof) != nil || proof.Tree != p.Tree || proof.Original != f.Seal || len(proof.Candidate) != 64 {
		return false, errors.New("未能核对文件夹交付记录")
	}
	current, e := scanFolder(ctx, f.Dir)
	if e != nil {
		return false, e
	}
	if current.seal() == f.Seal {
		return false, nil
	}
	old, e := scanFolder(ctx, backup)
	if e != nil || old.seal() != proof.Original || current.seal() != proof.Candidate {
		return false, errors.New("有并发编辑，请核对当前目录和备份 " + backup)
	}
	if got, e := current.tree(ctx, g); e != nil || got != proof.Tree {
		return false, errors.New("实际写入的内容未通过复核")
	}
	if head == p.End {
		return true, nil
	}
	if head != p.Head {
		if g.Includes(ctx, head, p.End) {
			return true, nil
		}
		return false, errors.New("快照分支已变化，请核对 " + backup)
	}
	_, e = g.Run(ctx, "update-ref", "--no-deref", "refs/heads/main", p.End, p.Head)
	return e == nil, e
}
