package task

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/gate"
)

type file struct {
	name string
	data []byte
	mode os.FileMode
}
type Snapshot struct {
	Code, Table string
	files       []file
}

func Tree() Snapshot {
	c := exec.Command("git", "--no-optional-locks", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	c.Dir = Config.Tree
	c.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	Point("git")
	b, e := c.Output()
	Must(e)
	paths := strings.Split(string(b), "\x00")
	slices.Sort(paths)
	var t Snapshot
	h := sha256.New()
	for _, p := range slices.Compact(paths) {
		if p == "" || strings.EqualFold(strings.SplitN(p, "/", 2)[0], ".fw") {
			continue
		}
		path := filepath.Join(c.Dir, p)
		st, e := os.Lstat(path)
		if os.IsNotExist(e) {
			continue
		}
		Must(e)
		if st.IsDir() {
			continue
		}
		mode := st.Mode() & (os.ModeSymlink | 0111)
		var data []byte
		if mode&os.ModeSymlink != 0 {
			target, e := os.Readlink(path)
			Must(e)
			if filepath.IsAbs(target) || !filepath.IsLocal(filepath.Join(filepath.Dir(p), target)) {
				panic("链接超出副本范围 " + p)
			}
			data = []byte(target)
		} else {
			if !st.Mode().IsRegular() {
				panic("不支持的文件 " + p)
			}
			data, e = os.ReadFile(path)
			Must(e)
		}
		fmt.Fprintf(h, "%q %d %d:", p, mode, len(data))
		h.Write(data)
		t.files = append(t.files, file{p, data, mode})
	}
	t.Code = fmt.Sprintf("%x", h.Sum(nil))
	cases := map[string]string{}
	if b, e := os.ReadFile(c.Dir + "/.fw/cases.json"); !os.IsNotExist(e) {
		Must(e)
		Must(json.Unmarshal(b, &cases))
		t.Table = string(JSON(cases))
	}
	return t
}
func (t Snapshot) Seen(session string) gate.Seen {
	return gate.Seen{Code: t.Code, Table: t.Table, Session: session, Receipt: Receipt}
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
			Must(os.Symlink(string(f.data), path))
		} else {
			Put(path, f.data, 0600|f.mode)
		}
	}
	Put(dir+"/.fw/cases.json", []byte(t.Table), 0600)
}
