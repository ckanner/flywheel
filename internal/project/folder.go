package project

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// Folder binds an approved order to both the original directory and its
// contents. Git objects, worktrees and configuration stay in FW_HOME.
type Folder struct {
	Dir, Seal, Commit string
}

var errFolderChanged = errors.New("原文件夹或内容有变化，保留原件，请按新起点重新确认")

const folderLimit = 64 << 20

type item struct {
	Name            string
	Mode            fs.FileMode
	Hash            string
	Device          int32
	Inode           uint64
	Modified        int64
	UID, GID, Flags uint32
}
type snapshotDir struct {
	List  []item
	files map[string][]byte
}

func (s snapshotDir) seal() string { return agreement.Digest(string(task.JSON(s.List))) }

func inside(dir, path string) bool {
	rel, e := filepath.Rel(dir, path)
	return e == nil && filepath.IsLocal(rel)
}
func checkFolder(home, path string) (string, error) {
	if !filepath.IsAbs(home) || path == "" || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return "", errors.New("请明确选择本地项目文件夹")
	}
	dir, e := filepath.Abs(path)
	if e != nil {
		return "", e
	}
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() {
		return "", errors.New("请选择真实文件夹，不能是链接")
	}
	dir, e = filepath.EvalSymlinks(dir)
	if e != nil {
		return "", e
	}
	user, e := os.UserHomeDir()
	if e != nil {
		return "", e
	}
	if u, e := filepath.EvalSymlinks(user); e == nil {
		user = u
	}
	if h, e := filepath.EvalSymlinks(home); e == nil {
		home = h
	}
	if dir == "/" || filepath.Dir(dir) == "/" || inside(dir, user) || inside(dir, home) {
		return "", errors.New("请单独选择一个项目，不要选择主目录或数据目录")
	}
	for _, p := range sandbox.Private(user, home) {
		if inside(p, dir) || inside(dir, p) {
			return "", errors.New("文件夹与私有设置或任务目录重叠")
		}
	}
	// An unrecognized or broken Git checkout is not a plain directory.
	for p := dir; ; p = filepath.Dir(p) {
		if _, e = os.Lstat(filepath.Join(p, ".git")); !os.IsNotExist(e) {
			return "", errors.New("目录位于版本库或无法核对，请使用 --repo")
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return dir, nil
}
func folderName(name string) bool {
	n := strings.ToLower(name)
	if !utf8.ValidString(n) || strings.IndexFunc(n, unicode.IsControl) >= 0 || strings.ContainsAny(n, "\\:") || strings.HasSuffix(n, ".") || strings.HasSuffix(n, " ") {
		return false
	}
	if sandbox.Protected(n) || strings.HasPrefix(n, ".fw-") || strings.HasPrefix(n, ".env.") || strings.HasSuffix(n, ".key") || strings.HasSuffix(n, ".pem") {
		return false
	}
	return !slices.Contains([]string{".git", ".fw", ".gitattributes", ".gitmodules", ".env", ".aws", ".kube", ".config", ".ssh", ".gnupg", ".flywheel", ".lark-cli", ".npmrc", ".netrc", ".git-credentials", "id_rsa", "id_ed25519", "credentials.json", "node_modules", ".venv"}, n)
}
func scanFolder(ctx context.Context, dir string) (snapshotDir, error) {
	s := snapshotDir{files: map[string][]byte{}}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return s, e
	}
	defer root.Close()
	total := int64(0)
	e = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if len(s.List) >= 20000 || path != "." && !folderName(d.Name()) {
			return fmt.Errorf("文件夹过大或有保留、私密路径 %q", path)
		}
		st, e := root.Lstat(path)
		if e != nil {
			return e
		}
		a, ok := st.Sys().(*syscall.Stat_t)
		if !ok || !st.IsDir() && (!st.Mode().IsRegular() || a.Nlink != 1) || st.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 || a.Uid != uint32(os.Geteuid()) {
			return fmt.Errorf("只接受本人的普通文件和目录，不能包含链接、特殊权限或设备 %q", path)
		}
		row := item{Name: path, Mode: st.Mode(), Inode: a.Ino, Device: a.Dev, Modified: st.ModTime().UnixNano(), UID: a.Uid, GID: a.Gid, Flags: a.Flags}
		if !st.IsDir() {
			total += st.Size()
			if total > folderLimit || st.Size() > 16<<20 {
				return errors.New("文件夹最多 64 MiB，单个文件最多 16 MiB")
			}
			f, e := root.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
			if e != nil {
				return e
			}
			current, e := f.Stat()
			if e != nil || !os.SameFile(st, current) {
				f.Close()
				return errFolderChanged
			}
			b, e := io.ReadAll(io.LimitReader(f, st.Size()+1))
			after, err := f.Stat()
			f.Close()
			if e != nil || err != nil || int64(len(b)) != st.Size() || st.ModTime() != after.ModTime() || after.Size() != st.Size() {
				return errFolderChanged
			}
			row.Hash = fmt.Sprintf("%x", sha256.Sum256(b))
			s.files[path] = b
		}
		s.List = append(s.List, row)
		return nil
	})
	if e != nil {
		return s, e
	}
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || len(s.List) == 0 || st.Sys().(*syscall.Stat_t).Ino != s.List[0].Inode {
		return s, errFolderChanged
	}
	return s, nil
}

// Make a tree from the bytes that were read. Neither git add nor a Git
// filter is ever run in the source directory. Include ignored files too.
func (s snapshotDir) tree(ctx context.Context, g Git) (string, error) {
	dir, e := os.MkdirTemp(g.Dir, ".import-")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(dir)
	base := filepath.Join(dir, "tree")
	for _, row := range s.List {
		target := filepath.Join(base, row.Name)
		if row.Mode.IsDir() {
			e = os.Mkdir(target, 0700)
		} else {
			mode := fs.FileMode(0600)
			if row.Mode&0100 != 0 {
				mode = 0700
			}
			e = os.WriteFile(target, s.files[row.Name], mode)
		}
		if e != nil {
			return "", e
		}
	}
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index"), "GIT_ATTR_NOSYSTEM=1"}
	_, e = g.call(ctx, nil, env, "-C", base, "--git-dir="+filepath.Join(g.Dir, ".git"), "--work-tree=.", "-c", "core.filemode=true", "-c", "core.autocrlf=false", "-c", "core.attributesfile=/dev/null", "add", "-f", "-A", "--", ".")
	if e != nil {
		return "", e
	}
	raw, e := g.call(ctx, nil, env, "write-tree")
	id := strings.TrimSpace(raw)
	if e != nil || !evidence.ObjectID(id) {
		return "", errors.New("生成文件夹快照失败")
	}
	return id, nil
}
func privateDirs(root string, names ...string) (string, error) {
	if e := os.MkdirAll(root, 0700); e != nil {
		return "", e
	}
	dir, e := filepath.EvalSymlinks(root)
	if e != nil {
		return "", e
	}
	for _, name := range names {
		dir = filepath.Join(dir, name)
		if e = os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
			return "", e
		}
		st, e := os.Lstat(dir)
		if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return "", errors.New("快照目录必须是本人的私有目录")
		}
	}
	return dir, nil
}

func folderMarker(g Git) string { return filepath.Join(g.Dir, ".git", "fw-folder.json") }
func (g Git) FolderSource(home string) (string, error) {
	h, e := filepath.EvalSymlinks(home)
	if e != nil && !os.IsNotExist(e) {
		return "", e
	}
	if h == "" {
		h = home
	}
	if filepath.Dir(g.Dir) != filepath.Join(h, "folders") {
		return "", nil
	}
	var dir string
	if task.ReadJSON(folderMarker(g), &dir) != nil || agreement.Digest(dir) != filepath.Base(g.Dir) {
		return "", errors.New("无法确认文件夹来源")
	}
	src, e := checkFolder(home, dir)
	if e != nil || src != dir {
		return "", errFolderChanged
	}
	return dir, nil
}
func OpenFolder(ctx context.Context, home, path string) (Git, error) {
	var g Git
	dir, e := checkFolder(home, path)
	if e != nil {
		return g, e
	}
	s, e := scanFolder(ctx, dir)
	if e != nil {
		return g, e
	}
	g.Dir, e = privateDirs(home, "folders", agreement.Digest(dir))
	if e != nil {
		return g, e
	}
	guard, e := os.OpenFile(filepath.Join(g.Dir, ".init.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_EXLOCK|unix.O_NONBLOCK, 0600)
	if e != nil {
		return g, errors.New("快照正在初始化，请稍后再试")
	}
	defer guard.Close()
	if st, e := os.Lstat(filepath.Join(g.Dir, ".git")); os.IsNotExist(e) {
		if _, e = g.Run(ctx, "init", "-q", "--template=", "--initial-branch=main"); e != nil {
			return g, e
		}
		if e = folderWrite(folderMarker(g), task.JSON(dir)); e != nil {
			return g, e
		}
	} else if e != nil || !st.IsDir() {
		return g, errors.New("快照数据目录不正确")
	}
	if got, e := g.FolderSource(home); e != nil || got != dir {
		return g, errors.New("已有快照不属于这个文件夹")
	}
	guard2, e := g.lock(ctx)
	if e != nil {
		return g, e
	}
	defer guard2.Close()
	tree, e := s.tree(ctx, g)
	if e != nil {
		return g, e
	}
	head := ""
	refs, e := g.Run(ctx, "for-each-ref", "--format=%(refname)", "refs/heads")
	if e != nil {
		return g, e
	}
	if refs != "" {
		if refs != "refs/heads/main" {
			return g, errors.New("文件夹快照有多余分支")
		}
		if head, e = g.Resolve(ctx, "main"); e != nil {
			return g, e
		}
		prev, e := g.Tree(ctx, head)
		if e != nil {
			return g, e
		}
		if tree == prev {
			return g, nil
		}
	}
	if current, e := scanFolder(ctx, dir); e != nil || current.seal() != s.seal() {
		return g, errFolderChanged
	}
	id, e := g.commit(ctx, tree, head, "chore: import local folder snapshot")
	if e != nil {
		return g, e
	}
	_, e = g.Run(ctx, "update-ref", "--no-deref", "refs/heads/main", id, head)
	return g, e
}
func (g Git) BindFolder(ctx context.Context, home, commit string) (*Folder, error) {
	src, e := g.FolderSource(home)
	if e != nil || src == "" {
		return nil, e
	}
	s, e := scanFolder(ctx, src)
	if e != nil {
		return nil, e
	}
	tree, e := s.tree(ctx, g)
	if e != nil {
		return nil, e
	}
	wanted, e := g.Tree(ctx, commit)
	if e != nil || wanted != tree {
		return nil, errFolderChanged
	}
	return &Folder{Dir: src, Seal: s.seal(), Commit: commit}, nil
}
func (f *Folder) Live(ctx context.Context, home string, g Git, commit string) error {
	src, e := g.FolderSource(home)
	if e != nil {
		return e
	}
	if f == nil {
		if src != "" {
			return errFolderChanged
		}
		return nil
	}
	if f.Dir != src || f.Commit != commit || !evidence.ObjectID(commit) {
		return errFolderChanged
	}
	s, e := scanFolder(ctx, src)
	if e != nil || s.seal() != f.Seal {
		return errFolderChanged
	}
	return nil
}
func folderWrite(path string, b []byte) error {
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(b)
	return errors.Join(e, f.Sync(), f.Close())
}
