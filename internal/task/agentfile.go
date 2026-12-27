package task

import (
	"crypto/sha1" // Git object ids for the source repository.
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const AgentPath = ".agents/hooks.json"

// AgentFile records the exact preimage in Git and the digest of the generated
// hook. Neither accepting arbitrary JSON nor excluding the directory is safe.
type AgentFile struct {
	Original, Mode, Installed string
}

func fileDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func (a AgentFile) original(data []byte, mode fs.FileMode) bool {
	if a.Mode != "100644" && a.Mode != "100755" || (a.Mode == "100755") != (mode&0100 != 0) {
		return false
	}
	var h hash.Hash = sha1.New()
	if len(a.Original) == 64 {
		h = sha256.New()
	}
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return fmt.Sprintf("%x", h.Sum(nil)) == a.Original
}

func agentRead(dir string) ([]byte, fs.FileMode, error) {
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, 0, e
	}
	defer root.Close()
	st, e := root.Lstat(".agents")
	if e != nil {
		return nil, 0, e
	}
	if !st.IsDir() {
		return nil, 0, errors.New(".agents 必须是工作树里的目录")
	}
	f, e := root.OpenFile(AgentPath, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, 0, e
	}
	defer f.Close()
	st, e = f.Stat()
	if e != nil {
		return nil, 0, e
	}
	if !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return nil, 0, errors.New("钩子不是普通文件或超过 1 MiB")
	}
	raw, e := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if e != nil || int64(len(raw)) != st.Size() {
		return nil, 0, errors.New("钩子读取不完整")
	}
	return raw, st.Mode(), nil
}

func AgentImage(original, mode string, next []byte) AgentFile {
	return AgentFile{Original: original, Mode: mode, Installed: fileDigest(next)}
}

func (a AgentFile) check(dir string, allowOld bool) (bool, error) {
	b, m, e := agentRead(dir)
	if os.IsNotExist(e) && allowOld && a.Original == "" && a.Mode == "" {
		return false, nil
	}
	if e == nil && m.Perm() == 0600 && fileDigest(b) == a.Installed {
		return true, nil
	}
	if allowOld && e == nil && a.original(b, m) {
		return false, nil
	}
	return false, errors.New("工作树 .agents/hooks.json 与登记不符")
}

func (a AgentFile) Check(dir string) error { _, e := a.check(dir, false); return e }

// Install is idempotent across the approval crash window. Old project hooks
// stay in the Git object. They never execute alongside the judge's hook.
func (a AgentFile) Install(dir string, data []byte) error {
	if fileDigest(data) != a.Installed {
		return errors.New("钩子程序已变化，需要重新核对")
	}
	if done, e := a.check(dir, true); e != nil || done {
		return e
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return e
	}
	defer root.Close()
	if e = root.Mkdir(".agents", 0700); e != nil && !os.IsExist(e) {
		return e
	}
	st, e := root.Lstat(".agents")
	if e != nil || !st.IsDir() {
		return errors.New("工作树 .agents 不是目录")
	}
	d, e := root.OpenRoot(".agents")
	if e != nil {
		return e
	}
	defer d.Close()
	// Stage outside the code tree so interruption cannot add a candidate file.
	file, e := os.CreateTemp(filepath.Dir(dir), ".hook-*")
	if e != nil {
		return e
	}
	discard := true
	defer func() {
		if discard {
			os.Remove(file.Name())
		}
	}()
	if _, e = file.Write(data); e == nil {
		e = file.Sync()
	}
	if err := file.Close(); e == nil {
		e = err
	}
	if e != nil {
		return e
	}
	if done, e := a.check(dir, true); e != nil || done {
		return e
	}
	from, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return err
	}
	defer from.Close()
	src, e := from.Open(".")
	if e != nil {
		return e
	}
	defer src.Close()
	dst, e := d.Open(".")
	if e != nil {
		return e
	}
	defer dst.Close()
	flags := uint32(unix.RENAME_EXCL)
	if a.Original != "" {
		flags = unix.RENAME_SWAP
	}
	if e = unix.RenameatxNp(int(src.Fd()), filepath.Base(file.Name()), int(dst.Fd()), "hooks.json", flags); e != nil {
		return e
	}
	discard = false
	if a.Original != "" {
		// Keep the displaced inode outside the workspace if the file changed
		// between verification and the atomic swap.
		prior, err := from.OpenFile(filepath.Base(file.Name()), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer prior.Close()
		st, err := prior.Stat()
		if err != nil || !st.Mode().IsRegular() {
			return fmt.Errorf("原钩子已变化，保存在 %s", file.Name())
		}
		b, err := io.ReadAll(io.LimitReader(prior, (1<<20)+1))
		if err != nil || !a.original(b, st.Mode()) {
			return fmt.Errorf("原钩子已变化，保存在 %s", file.Name())
		}
		discard = true
	}
	return a.Check(dir)
}

func (a AgentFile) compare(dir string) error {
	b, m, e := agentRead(dir)
	if e != nil || !a.original(b, m) {
		return errors.New("副本中的项目钩子与原版不符")
	}
	return nil
}
