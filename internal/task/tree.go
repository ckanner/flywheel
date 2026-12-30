package task

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	index   string // 只用用户的索引列出跟踪的路径。更新、写树、铺副本都用自己的索引。
	paths   map[string]fileTimes
	scanned int64 // 上次成功扫描的起始秒，也是私有索引的修改时间。
}

func git(index, input string, args ...string) string {
	out, why := gitOutput(index, input, args...)
	Check(why)
	return out
}

func gitOutput(index, input string, args ...string) (string, error) {
	var diag bytes.Buffer
	flags := []string{"--no-optional-locks", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.filemode=true", "-c", "core.trustctime=true", "-c", "core.splitIndex=false",
		"-c", "core.checkStat=default", "-c", "core.untrackedCache=false", "-c", "core.ignoreStat=false", "-c", "core.sparseCheckout=false", "-c", "index.sparse=false"}
	prepare := func(c *exec.Cmd) {
		c.Dir, c.Stdin = Config.Tree, strings.NewReader(input)
		c.Stderr = io.MultiWriter(c.Stderr, &diag)
		// 启动飞轮时继承的 Git 环境可能指向别的仓库或索引。
		c.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
		c.Env = append(c.Env, "LC_ALL=C")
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
	// 非 required 的过滤器失败时，Git 会照样退 0，不能把未经过滤的字节算成已核对。
	for line := range strings.Lines(diag.String()) {
		if strings.HasPrefix(line, "error:") || strings.HasPrefix(line, "fatal:") {
			return "", fmt.Errorf("git %s %s：%s", args[0], Config.Tree, strings.TrimSpace(diag.String()))
		}
	}
	return string(b), nil
}

func (cache *Cache) Tree() Snapshot { return cache.tree(false) }

// 用副索引核对，失败或取消都不能污染普通轮询正在用的那一份。
func (cache *Cache) Content() Snapshot {
	if cache.index == "" {
		// 首次没有可沿用的内容，本就从空索引开始。失败的索引不能混入下一眼。
		var cold Cache
		fresh := cold.tree(false)
		*cache = cold
		return fresh
	}
	work := Cache{index: filepath.Join(indexDir(), "fw-"+Token()), paths: cache.paths}
	defer func() {
		if cache.index != work.index {
			Unlink(work.index)
		}
		Unlink(work.index + ".lock")
	}()
	if f, err := OpenRead(cache.index); !os.IsNotExist(err) {
		Check(err)
		defer f.Close()
		dst, err := OpenFile(work.index, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		Check(err)
		_, err = io.Copy(dst, f)
		Check(errors.Join(err, dst.Close()))
	}
	fresh := work.tree(true)
	Remove(cache.index)
	*cache = work
	return fresh
}

func (cache *Cache) tree(content bool) Snapshot {
	started := time.Now().Truncate(time.Second)
	agent := Config.Dev.Agent
	if agent != nil {
		Check(agent.Check(Config.Tree))
	}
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
	paths := map[string]fileTimes{}
	var names, gone strings.Builder
	check := ScanCheckpoint()
	for entry := range strings.SplitSeq(list, "\x00") {
		check()
		// 未跟踪的嵌套仓库以 / 结尾，已跟踪的文件变成目录则要另查。
		if entry == "" || strings.HasSuffix(entry, "/") {
			continue
		}
		p := entry[2:]
		if agent != nil && p == AgentPath {
			continue
		}
		st, err := os.Lstat(filepath.Join(Config.Tree, p))
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) || err == nil && st.IsDir() {
			continue
		}
		Must(err)
		stat := st.Sys().(*syscall.Stat_t)
		times := fileTimes{stat.Mtimespec, stat.Ctimespec}
		// 完整核对把索引调到第一秒。更早的文件和轮询时仅凭整秒分不清的文件都要重加。
		if content && times.modified.Sec <= 1 || !content && cache.needsRead(p, times) {
			gone.WriteString(p + "\x00")
		}
		paths[p] = times
		names.WriteString(p + "\x00")
	}
	// 上次新添的文件可能已被删除或改为忽略。
	for p := range cache.paths {
		check()
		if _, present := paths[p]; !present {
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
	if content {
		if _, err := Stat(cache.index); !os.IsNotExist(err) {
			Check(err)
			Check(chtimes(cache.index, time.Unix(1, 0)))
		}
	}
	git(cache.index, names.String(), "update-index", "--add", "--replace", "-z", "--stdin")
	if agent != nil {
		Check(agent.Check(Config.Tree))
		if agent.Original != "" {
			git(cache.index, "", "update-index", "--add", "--cacheinfo", agent.Mode, agent.Original, AgentPath)
		}
	}
	if content {
		// update-index 已完成本次核对。write-tree 重写缓存树时会再次按时间读“可能同秒”的
		// 文件，重复触发过滤器。仅在这次写树期间让它看到一个晚于文件时间的副索引。
		Check(chtimes(cache.index, time.Unix(1<<32-1, 0)))
	}
	t := Snapshot{Code: strings.TrimSpace(git(cache.index, "", "write-tree"))}
	// 有的 Git 只比整秒。让下次扫描对本次扫描开始那一秒及以后改过的文件再比内容。
	Check(chtimes(cache.index, started))
	cache.paths, cache.scanned = paths, started.Unix()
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
func (t Snapshot) Freeze(dir string) error { return t.freeze(dir, false) }

// FreezeForCheck 在启动检查之前额外逐文件核对原始字节；单独恢复历史快照时原工作目录可能已经改了。
func (t Snapshot) FreezeForCheck(dir string) error { return t.freeze(dir, true) }

func (t Snapshot) freeze(dir string, compare bool) error {
	index := filepath.Join(dir, ".fw", "index")
	Mk(filepath.Dir(index))
	git(index, "", "read-tree", t.Code)
	// 绝对前缀会让 Git 在原目录被删后沿旧路径重新建目录。先进入本次独占的副本再铺文件。
	repo := strings.TrimSuffix(git("", "", "rev-parse", "--absolute-git-dir"), "\n")
	_, checkoutErr := gitOutput(index, "", "-C", dir, "--git-dir="+repo, "--work-tree=.", "checkout-index", "--all", "--prefix=./")
	Remove(index)
	Put(dir+"/.fw/cases.json", []byte(t.Table), 0600)
	// 外部链接会让检查在副本中读到仍在改动的原件。
	tree := FS(dir)
	check := ScanCheckpoint()
	var a, b [64 << 10]byte
	walkErr := fs.WalkDir(tree, ".", func(p string, f fs.DirEntry, err error) error {
		check()
		if err != nil || f.IsDir() || strings.HasPrefix(p, ".fw/") {
			return err
		}
		if a := Config.Dev.Agent; compare && a != nil && p == AgentPath {
			if e := a.Check(Config.Tree); e != nil {
				return e
			}
			return a.compare(dir)
		}
		if f.Type()&os.ModeSymlink == 0 {
			if compare || checkoutErr != nil {
				if err := compareCopy(dir, p, a[:], b[:], check); err != nil {
					return fmt.Errorf("副本 %s：%w", p, err)
				}
			}
			return nil
		}
		target, err := fs.ReadLink(tree, p)
		if err != nil {
			return err
		}
		if compare {
			orig, e := os.Readlink(filepath.Join(Config.Tree, p))
			if e != nil || orig != target {
				return fmt.Errorf("副本链接 %s 与工作目录不一致", p)
			}
		}
		if filepath.IsAbs(target) || !filepath.IsLocal(filepath.Join(filepath.Dir(p), target)) {
			return fmt.Errorf("链接超出副本范围 %s", p)
		}
		return nil
	})
	return errors.Join(walkErr, checkoutErr)
}

func compareCopy(dir, p string, a, b []byte, check func()) error {
	src, err := OpenFile(filepath.Join(Config.Tree, p), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := OpenFile(filepath.Join(dir, p), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer dst.Close()
	si, err := src.Stat()
	if err != nil {
		return err
	}
	di, err := dst.Stat()
	if err != nil {
		return err
	}
	if (si.Mode()^di.Mode())&0100 != 0 {
		return errors.New("执行权限与工作目录不一致")
	}
	for {
		check()
		n, x := io.ReadFull(src, a)
		m, y := io.ReadFull(dst, b)
		if n != m || !bytes.Equal(a[:n], b[:m]) {
			return errors.New("原始字节与工作目录不一致，请核对过滤器及并发修改")
		}
		if x == y && (x == io.EOF || x == io.ErrUnexpectedEOF) {
			return nil
		}
		if x != nil || y != nil {
			return errors.Join(x, y)
		}
	}
}

type fileTimes struct{ modified, changed syscall.Timespec }

// 有的 Git 只比较整秒。上次扫描开始后修改的文件，Git 自己会比内容。
// 更早的修改时间可能被保留或还原，整秒相同但修改时间或状态变化时间有变也要重读。
func (cache *Cache) needsRead(path string, now fileTimes) bool {
	old, seen := cache.paths[path]
	return seen && old != now && old.modified.Sec == now.modified.Sec && old.modified.Sec < cache.scanned
}
