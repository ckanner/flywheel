package task

import (
	"bytes"
	"os"
	"os/exec"
	"testing"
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
