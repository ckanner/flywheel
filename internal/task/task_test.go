package task

import (
	"bytes"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestReplayTornTail(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T1")
	Mk(Dir)
	Append([]byte(`{"seq":1}`))
	path := Dir + "events.jsonl"
	before := Events(false)
	Put(path, append(before, []byte(`{"seq":100`)...), 0600)
	if !bytes.Equal(Events(false), before) || !bytes.Equal(Events(true), before) {
		t.Fatal("读到了半行")
	}
	Append([]byte(`{"seq":2}`))
	if got := string(Events(false)); got != "{\"seq\":1}\n{\"seq\":2}\n" {
		t.Fatal(got)
	}
}
func TestSnapshot(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T2")
	dir := t.TempDir()
	Config.Tree = dir
	Must(exec.Command("git", "init", "-q", dir).Run())
	Put(dir+"/code", []byte("A"), 0600)
	Put(dir+"/.gitignore", []byte("ignore\n"), 0600)
	Put(dir+"/.fw/cases.json", []byte(`{"b":"x", "a": "y"}`), 0600)
	var cache Cache
	snap := cache.Tree()
	Put(dir+"/ignore", []byte("x"), 0600)
	Put(dir+"/.fw/cases.json", []byte(`{"a":"y","b":"x"}`), 0600)
	if next := cache.Tree(); snap.Code != next.Code || snap.Table != next.Table {
		t.Fatal("忽略文件或表顺序改变了指纹")
	}
	Must(os.Chmod(dir+"/code", 0700))
	if snap.Code == cache.Tree().Code {
		t.Fatal("漏了可执行位")
	}
	Put(dir+"/code", []byte("B"), 0600)
	copy := t.TempDir()
	Must(snap.Freeze(copy))
	if b, _ := os.ReadFile(copy + "/code"); string(b) != "A" {
		t.Fatal("副本跟着工作树变了")
	}
}

func TestCacheTracksReplacementAndDeletion(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T3")
	dir := t.TempDir()
	Config.Tree = dir
	Must(exec.Command("git", "init", "-q", dir).Run())
	path := dir + "/code"
	Put(path, []byte("A"), 0600)
	Must(exec.Command("git", "-C", dir, "-c", "core.hooksPath=/dev/null", "add", "code").Run())
	st, err := os.Stat(path)
	Must(err)
	var cache Cache
	before := cache.Tree()
	for _, update := range []func(){
		func() { Must(os.WriteFile(path, []byte("B"), 0600)) },
		func() { Put(path, []byte("C"), 0600) },
	} {
		update()
		Must(os.Chtimes(path, st.ModTime(), st.ModTime()))
		next := cache.Tree()
		if next.Code == before.Code {
			t.Fatal("漏掉同长度、同修改时间的改动")
		}
		before = next
	}
	Remove(path)
	if cache.Tree().Code != "4b825dc642cb6eb9a060e54bf8d69288fbee4904" {
		t.Fatal("没有认出删除")
	}
}

func TestPrivateIndex(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T4")
	dir := t.TempDir()
	Config.Tree = dir
	repo := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
		c.Dir = dir
		b, e := c.Output()
		Must(e)
		return string(b)
	}
	repo("init", "-q")
	Put(dir+"/tracked", []byte("staged"), 0600)
	repo("add", "tracked")
	Put(dir+"/.gitignore", []byte("tracked\n"), 0600)
	Put(dir+"/tracked", []byte("live"), 0600)
	Put(dir+"/new\nfile", []byte("untracked"), 0600)
	Put(dir+"/.fw/mail/inbox/1.md", []byte("private"), 0600)
	Put(dir+"/.git/hooks/post-index-change", []byte("#!/bin/sh\necho called > hook-ran\n"), 0700)
	index, e := os.ReadFile(dir + "/.git/index")
	Must(e)
	var c Cache
	first := c.Tree()
	if repo("cat-file", "-t", first.Code) != "tree\n" || repo("show", first.Code+":tracked") != "live" {
		t.Fatal("指纹没有指向工作树内容")
	}
	if got := repo("ls-tree", "-rz", "--name-only", first.Code); got != ".gitignore\x00new\nfile\x00tracked\x00" {
		t.Fatalf("树中路径 %q", got)
	}
	Put(dir+"/.gitignore", []byte("tracked\nnew*\n"), 0600)
	if got := repo("ls-tree", "-rz", "--name-only", c.Tree().Code); got != ".gitignore\x00tracked\x00" {
		t.Fatalf("忽略规则变化后 %q", got)
	}
	tree := t.TempDir()
	Must(first.Freeze(tree))
	if b, e := os.ReadFile(tree + "/new\nfile"); e != nil || string(b) != "untracked" {
		t.Fatal("没按原树铺副本")
	}
	if b, e := os.ReadFile(dir + "/.git/index"); e != nil || !bytes.Equal(index, b) {
		t.Fatal("用户的暂存区变了")
	}
	if _, e := os.Stat(dir + "/hook-ran"); !os.IsNotExist(e) {
		t.Fatal("触发了用户钩子")
	}
}

func TestIgnoredTrackedFileAndDirectoryReplacement(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T5")
	dir := t.TempDir()
	Config.Tree = dir
	Must(exec.Command("git", "init", "-q", dir).Run())
	Put(dir+"/.gitignore", []byte("*.log\n"), 0600)
	path := dir + "/src/debug.log"
	Put(path, []byte("a"), 0600)
	Must(exec.Command("git", "-C", dir, "-c", "core.hooksPath=/dev/null", "add", "-f", "src/debug.log").Run())

	var cache Cache
	first := cache.Tree()
	Put(path, []byte("b"), 0600)
	second := cache.Tree()
	if second.Code == first.Code {
		t.Fatal("没看到被忽略的跟踪文件发生了变化")
	}
	Remove(path)
	Remove(dir + "/src")
	Put(dir+"/src", []byte("file"), 0600)
	third := cache.Tree()
	for _, test := range []struct {
		snap       Snapshot
		path, want string
	}{
		{second, "src/debug.log", "b"},
		{third, "src", "file"},
	} {
		dst := t.TempDir()
		Must(test.snap.Freeze(dst))
		if b, e := os.ReadFile(dst + "/" + test.path); e != nil || string(b) != test.want {
			t.Fatalf("%s 得到 %q, %v", test.path, b, e)
		}
	}
}

// 两次写入的长度和修改时间都一样，且修改时间早于私有索引。
// 同时核对跟踪和未跟踪的文件，不能靠让每次轮询都重读整棵树来通过。
func TestPollNoticesRewritesWithOldTimes(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T1")
	Mk(Dir)
	root := t.TempDir()
	Config.Tree = root
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	log := t.TempDir() + "/reads"
	t.Setenv("FW_TEST_READS", log)
	run("config", "filter.count.clean", `echo read >> "$FW_TEST_READS"; cat`)
	Put(root+"/.git/info/attributes", []byte("untouched filter=count\n"), 0600)
	old := time.Unix(1700000000, 0)
	write := func(name, text string) {
		p := root + "/" + name
		Must(os.WriteFile(p, []byte(text), 0600))
		Must(os.Chtimes(p, old, old))
	}
	names := []string{"tracked", "new\nfile"}
	for _, p := range names {
		write(p, "A")
	}
	write("untouched", "keep")
	run("add", "tracked", "untouched")
	index, err := os.ReadFile(root + "/.git/index")
	Must(err)
	var c Cache
	first := c.Tree()
	for _, text := range []string{"B", "A"} {
		// 上轮完整读取确实经过了过滤器。
		Must(os.Remove(log))
		for _, p := range names {
			write(p, text)
		}
		next := c.Tree()
		if (next == first) != (text == "A") || c.Tree() != next {
			t.Fatalf("等长改写为 %q 后指纹不符或不稳定", text)
		}
		if _, err := os.Stat(log); !os.IsNotExist(err) {
			t.Fatalf("轮询重读了未改动文件，stat 返回 %v", err)
		}
		if c.Content() != next {
			t.Fatalf("等长改写为 %q 后轮询和完整核对不一致", text)
		}
		dst := t.TempDir() + "/copy"
		Must(next.FreezeForCheck(dst))
		for _, p := range names {
			if data, err := os.ReadFile(dst + "/" + p); err != nil || string(data) != text {
				t.Fatalf("冻结的 %q 得到 %q，期望 %q，错误 %v", p, data, text, err)
			}
		}
	}
	if got, err := os.ReadFile(root + "/.git/index"); err != nil || !bytes.Equal(index, got) {
		t.Fatal("用户的暂存区变了")
	}
}
