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
	"time"
)

type Cache struct {
	index string
	paths map[string]bool
}

// 只用用户的索引列出跟踪的路径。更新、写树、铺副本都用自己的索引。
func git(index, input string, args ...string) string {
	flags := []string{"--no-optional-locks", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.filemode=true", "-c", "core.trustctime=true", "-c", "core.splitIndex=false"}
	prepare := func(c *exec.Cmd) {
		c.Dir, c.Stdin = Config.Tree, strings.NewReader(input)
		// 启动飞轮时继承的 Git 环境可能指向别的仓库或索引。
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
	started := time.Now().Truncate(time.Second)
	if cache.index == "" {
		dir := indexDir()
		old, e := fs.Glob(FS(dir), "fw-*")
		Must(e)
		for _, file := range old {
			Remove(filepath.Join(dir, file))
		}
		cache.index = filepath.Join(dir, "fw-"+Token())
	}
	// 已跟踪的文件即使被忽略也要看。
	list := git("", "", "ls-files", "-t", "-z", "--cached", "--others", "--exclude-standard", "--", ".", ":(exclude,icase).fw")
	paths := map[string]bool{}
	var names strings.Builder
	check := ScanCheckpoint()
	for entry := range strings.SplitSeq(list, "\x00") {
		check()
		// 未跟踪的嵌套仓库以 / 结尾，已跟踪的文件变成目录则要另查。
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
		check()
		if !paths[p] {
			gone.WriteString(p + "\x00")
		}
	}
	if gone.Len() > 0 {
		// 删路径也可能重写索引。其余文件还没核对，先沿用上次扫描的时间。
		if index, err := Stat(cache.index); !os.IsNotExist(err) {
			Check(err)
			git(cache.index, gone.String(), "update-index", "--force-remove", "-z", "--stdin")
			Check(chtimes(cache.index, index.ModTime()))
		}
	}
	git(cache.index, names.String(), "update-index", "--add", "--replace", "-z", "--stdin")
	t := Snapshot{Code: strings.TrimSpace(git(cache.index, "", "write-tree"))}
	// 有的 Git 只比整秒。让下次扫描对本次扫描开始那一秒及以后改过的文件再比内容。
	Check(chtimes(cache.index, started))
	cache.paths = paths
	var cases map[string]string
	if ReadInput(Work("cases.json"), &cases) {
		for key, test := range cases {
			if strings.TrimSpace(key) == "" || strings.TrimSpace(test) == "" {
				Check(fmt.Errorf("%s/.fw/cases.json：用例名和测试名不能为空", Config.Tree))
			}
		}
		t.Table = string(JSON(cases))
	}
	return t
}

func indexDir() string {
	dir := PrivateDir("indexes")
	Mk(dir)
	return dir
}

func Receipt(n int) bool {
	var r struct {
		Letter int
		How    string
	}
	path := Mail("done/" + Num(n) + ".json")
	if !ReadInput(path, &r) {
		return false
	}
	if r.Letter != n || (r.How != "changed" && r.How != "explained") {
		Check(fmt.Errorf("%s：回执编号或处理方式无效", path))
	}
	return true
}

type Snapshot struct{ Code, Table string }

// 每次检查都有新目录。用树号重建索引，工作树和下一次扫描都不会影响它。
func (t Snapshot) Freeze(dir string) error {
	index := filepath.Join(dir, ".fw", "index")
	Mk(filepath.Dir(index))
	git(index, "", "read-tree", t.Code)
	// 绝对前缀会让 Git 在原目录被删后沿旧路径重新建目录。先进入本次独占的副本再铺文件。
	repo := strings.TrimSuffix(git("", "", "rev-parse", "--absolute-git-dir"), "\n")
	git(index, "", "-C", dir, "--git-dir="+repo, "--work-tree=.", "checkout-index", "--all", "--prefix=./")
	Remove(index)
	Put(dir+"/.fw/cases.json", []byte(t.Table), 0600)
	// 外部链接会让检查在副本中读到仍在改动的原件。
	tree := FS(dir)
	check := ScanCheckpoint()
	return fs.WalkDir(tree, ".", func(p string, f fs.DirEntry, err error) error {
		check()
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
