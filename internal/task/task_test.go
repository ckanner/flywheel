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
	snap.Freeze(copy)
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
	if len(cache.Tree().files) != 0 {
		t.Fatal("没有认出删除")
	}
}
