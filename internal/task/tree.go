package task

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

type file struct {
	name, ref string
	mode      os.FileMode
}
type Snapshot struct {
	Code, Table string
	files       []file
}

// 只留上一轮的文件身份和摘要。ctime 也参与比较，改回 mtime 不能冒充原文件。
type Cache struct {
	files map[syscall.Stat_t]string
	cases syscall.Stat_t
	table string
}

func stamp(st os.FileInfo) syscall.Stat_t {
	k := *st.Sys().(*syscall.Stat_t)
	k.Atimespec = syscall.Timespec{}
	return k
}
func (cache *Cache) Tree() Snapshot {
	next := map[syscall.Stat_t]string{}
	c := exec.Command("git", "--no-optional-locks", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "ls-files", "-z", "-t", "--deleted", "--cached", "--others", "--exclude-standard")
	c.Dir = Config.Tree
	c.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	Point("git")
	b, e := c.Output()
	Must(e)
	// 已删除的跟踪文件也有缓存条目。只有 Git 已标明删除的才允许缺席。
	deleted := map[string]bool{}
	for _, entry := range strings.Split(string(b), "\x00") {
		if entry != "" {
			name := entry[2:]
			deleted[name] = deleted[name] || entry[0] == 'R'
		}
	}
	var t Snapshot
	h := sha256.New()
	for _, p := range slices.Sorted(maps.Keys(deleted)) {
		if strings.EqualFold(strings.SplitN(p, "/", 2)[0], ".fw") {
			continue
		}
		path := filepath.Join(c.Dir, p)
		st, e := os.Lstat(path)
		if os.IsNotExist(e) && deleted[p] {
			continue
		}
		Must(e)
		if st.IsDir() {
			continue
		}
		mode := st.Mode() & (os.ModeSymlink | 0111)
		key := stamp(st)
		ref := cache.files[key]
		if mode&os.ModeSymlink != 0 {
			if ref == "" {
				ref, e = os.Readlink(path)
				Must(e)
			}
			if filepath.IsAbs(ref) || !filepath.IsLocal(filepath.Join(filepath.Dir(p), ref)) {
				panic("链接超出副本范围 " + p)
			}
		} else if ref == "" {
			if !st.Mode().IsRegular() {
				panic("不支持的文件 " + p)
			}
			data, e := os.ReadFile(path)
			Must(e)
			after, e := os.Lstat(path)
			Must(e)
			if stamp(after) != key {
				panic("读取时文件变了 " + p)
			}
			ref = fmt.Sprintf("%x", sha256.Sum256(data))
			if _, e := os.Stat(Dir + "objects/" + ref); os.IsNotExist(e) {
				Put(Dir+"objects/"+ref, data, 0600)
			}
		}
		next[key] = ref
		fmt.Fprintf(h, "%q %d %q\n", p, mode, ref)
		t.files = append(t.files, file{p, ref, mode})
	}
	cache.files = next
	t.Code = fmt.Sprintf("%x", h.Sum(nil))
	path := c.Dir + "/.fw/cases.json"
	if st, e := os.Stat(path); !os.IsNotExist(e) {
		Must(e)
		if k := stamp(st); cache.cases != k {
			b, e := os.ReadFile(path)
			Must(e)
			cases := map[string]string{}
			Must(json.Unmarshal(b, &cases))
			cache.cases, cache.table = k, string(JSON(cases))
		}
		t.Table = cache.table
	}
	return t
}
func Receipt(n int) bool {
	var r struct {
		Letter int
		How    string
	}
	return Read(Config.Tree+"/.fw/done/"+Num(n)+".json", &r) && r.Letter == n && (r.How == "changed" || r.How == "explained")
}
func (t Snapshot) Freeze(dir string) {
	Mk(dir)
	for _, f := range t.files {
		path := filepath.Join(dir, f.name)
		if f.mode&os.ModeSymlink != 0 {
			Mk(filepath.Dir(path))
			Point("symlink")
			Must(os.Symlink(f.ref, path))
		} else {
			data, e := os.ReadFile(Dir + "objects/" + f.ref)
			Must(e)
			Put(path, data, 0600|f.mode)
		}
	}
	Put(dir+"/.fw/cases.json", []byte(t.Table), 0600)
}
