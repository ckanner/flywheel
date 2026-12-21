package task

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

type Snapshot struct{ Code, Table string }

type Cache struct {
	index string
	paths map[string]bool
}

// 只用用户的索引列出跟踪的路径。更新、写树、铺副本都用自己的索引。
func git(index, input string, args ...string) string {
	flags := []string{"--no-optional-locks", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.filemode=true", "-c", "core.trustctime=true", "-c", "core.splitIndex=false"}
	prepare := func(c *exec.Cmd) {
		c.Dir, c.Stdin = Config.Tree, strings.NewReader(input)
		c.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
		if index != "" {
			c.Env = append(c.Env, "GIT_INDEX_FILE="+index)
		}
	}
	Point("git")
	gitWait := commandWait(Config.MS.Git, defaultGitMS)
	b, err := Sync(context.Background(), gitWait, "git", append(flags, args...), prepare)
	if err != nil {
		Check(fmt.Errorf("git %s %s：%w", args[0], Config.Tree, err))
	}
	return string(b)
}

func (cache *Cache) Tree() Snapshot {
	if cache.index == "" {
		Mk(Dir + "indexes")
		old, e := fs.Glob(os.DirFS(Dir), "indexes/fw-*")
		Must(e)
		for _, file := range old {
			Remove(Dir + file)
		}
		cache.index = Dir + "indexes/fw-" + Token()
	}
	// 未跟踪的嵌套仓库以 / 结尾。已跟踪的路径即使被忽略也要看，
	// 但索引里的文件可能已经在工作树中变成了目录。
	list := git("", "", "ls-files", "-t", "-z", "--cached", "--others", "--exclude-standard", "--", ".", ":(exclude,icase).fw")
	paths := map[string]bool{}
	var names strings.Builder
	for entry := range strings.SplitSeq(list, "\x00") {
		if entry == "" || strings.HasSuffix(entry, "/") {
			continue
		}
		p := entry[2:]
		if entry[0] != '?' {
			st, err := os.Lstat(filepath.Join(Config.Tree, p))
			if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) || err == nil && st.IsDir() {
				continue
			}
			Must(err)
		}
		paths[p] = true
		names.WriteString(p + "\x00")
	}
	// 上次新添的文件可能已被删除或改为忽略。
	var gone strings.Builder
	for p := range cache.paths {
		if !paths[p] {
			gone.WriteString(p + "\x00")
		}
	}
	if gone.Len() > 0 {
		git(cache.index, gone.String(), "update-index", "--force-remove", "-z", "--stdin")
	}
	git(cache.index, names.String(), "update-index", "--add", "--replace", "-z", "--stdin")
	cache.paths = paths
	t := Snapshot{Code: strings.TrimSpace(git(cache.index, "", "write-tree"))}
	var cases map[string]string
	if Read(Config.Tree+"/.fw/cases.json", &cases) {
		t.Table = string(JSON(cases))
	}
	return t
}
func Receipt(n int) bool {
	var r struct {
		Letter int
		How    string
	}
	path := Config.Tree + "/.fw/done/" + Num(n) + ".json"
	if !Read(path, &r) {
		return false
	}
	if r.Letter != n || (r.How != "changed" && r.How != "explained") {
		Check(fmt.Errorf("%s：回执编号或处理方式无效", path))
	}
	return true
}

// 每次检查都有新目录。用树号重建索引，工作树和下一次扫描都不会影响它。
func (t Snapshot) Freeze(dir string) error {
	index := filepath.Join(dir, ".fw", "index")
	Mk(filepath.Dir(index))
	git(index, "", "read-tree", t.Code)
	git(index, "", "checkout-index", "--all", "--prefix="+dir+"/")
	Remove(index)
	Put(dir+"/.fw/cases.json", []byte(t.Table), 0600)
	// 外部链接会让检查在副本中读到仍在改动的原件。
	tree := os.DirFS(dir)
	return fs.WalkDir(tree, ".", func(p string, f fs.DirEntry, err error) error {
		if err != nil || f.Type()&os.ModeSymlink == 0 {
			return err
		}
		target, err := fs.ReadLink(tree, p)
		if filepath.IsAbs(target) || !filepath.IsLocal(filepath.Join(filepath.Dir(p), target)) {
			return fmt.Errorf("链接超出副本范围 %s", p)
		}
		return err
	})
}
