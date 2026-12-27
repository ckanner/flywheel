package task

import (
	"crypto/sha1" // Git's default object format.
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// FreezeIntegrated compares the checkout to the actual merged tree. An
// upstream addition or deletion cannot be compared to the developer's
// directory. Reject filters that would make the tested bytes different.
func (t Snapshot) FreezeIntegrated(dir string) error {
	raw := git("", "", "ls-tree", "-rz", "--full-tree", t.Code)
	if err := t.Freeze(dir); err != nil {
		return err
	}
	return VerifyFiles(dir, raw, func(p string, f fs.DirEntry) (bool, error) { return p == ".fw/cases.json", nil })
}

// VerifyFiles compares every tracked byte, including symlink targets,
// directly to the object list and rejects unexpected files. The caller
// declares any separately preserved metadata explicitly.
func VerifyFiles(dir, raw string, except func(string, fs.DirEntry) (bool, error)) error {
	return VerifyMounted(dir, raw, nil, except)
}

// VerifyMounted accounts for an exact registered overlay during retirement.
func VerifyMounted(dir, raw string, agent *AgentFile, except func(string, fs.DirEntry) (bool, error)) error {
	type blob struct{ mode, oid string }
	entries := map[string]blob{}
	for row := range strings.SplitSeq(raw, "\x00") {
		if row == "" {
			continue
		}
		header, path, ok := strings.Cut(row, "\t")
		parts := strings.Fields(header)
		top, _, _ := strings.Cut(path, "/")
		if !ok || len(parts) != 3 || parts[1] != "blob" || !fs.ValidPath(path) || strings.EqualFold(top, ".fw") || strings.EqualFold(top, ".git") {
			return fmt.Errorf("不支持的合成路径 %q", path)
		}
		entries[path] = blob{parts[0], parts[2]}
	}
	if agent != nil {
		if err := agent.Check(dir); err != nil {
			return err
		}
		e := entries[AgentPath]
		if e.mode != agent.Mode || e.oid != agent.Original {
			return errors.New("工作树钩子的原始版本与交付不符")
		}
	}
	check := ScanCheckpoint()
	buf := make([]byte, 64<<10)
	err := fs.WalkDir(FS(dir), ".", func(p string, f fs.DirEntry, err error) error {
		check()
		if err != nil {
			return err
		}
		if p == AgentPath && agent != nil {
			delete(entries, p)
			return agent.Check(dir)
		}
		if _, tracked := entries[p]; !tracked {
			skip, e := except(p, f)
			if e != nil {
				return e
			}
			if skip {
				if f.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		if f.IsDir() {
			return nil
		}
		e, ok := entries[p]
		if !ok {
			return fmt.Errorf("合成副本多出文件 %q", p)
		}
		delete(entries, p)
		var h hash.Hash = sha1.New()
		if len(e.oid) == 64 {
			h = sha256.New()
		}
		path := filepath.Join(dir, p)
		if f.Type()&os.ModeSymlink != 0 {
			dest, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if e.mode != "120000" {
				return fmt.Errorf("合成副本链接类型不符 %q", p)
			}
			fmt.Fprintf(h, "blob %d\x00%s", len(dest), dest)
		} else if f.Type().IsRegular() {
			if err := hashBlob(path, e.mode, h, buf, check); err != nil {
				return fmt.Errorf("合成副本 %q：%w", p, err)
			}
		} else {
			return fmt.Errorf("合成副本文件类型无效 %q", p)
		}
		if fmt.Sprintf("%x", h.Sum(nil)) != e.oid {
			return fmt.Errorf("合成副本 %q 与提交的字节不符，请检查 Git 过滤器", p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for p := range entries {
		return fmt.Errorf("合成副本缺少 %q", p)
	}
	return nil
}

func hashBlob(path, mode string, h hash.Hash, buf []byte, check func()) error {
	f, err := OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || mode != "100644" && mode != "100755" || (mode == "100755") != (st.Mode()&0100 != 0) {
		return errors.New("文件类型或执行位不符")
	}
	fmt.Fprintf(h, "blob %d\x00", st.Size())
	for {
		check()
		n, e := f.Read(buf)
		h.Write(buf[:n])
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return e
		}
	}
}
