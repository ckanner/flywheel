package task

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestReplayTornTail(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T1")
	Mk(Dir)
	s := Replay(true)
	s.Hold("run", true)
	s.Hold("user", true)
	s.Hold("run", false)
	s.Commit()
	Save(Dir+"state.json", s)
	Remove(Dir + "state.json")
	path := Dir + "events.jsonl"
	before, _ := os.ReadFile(path)
	Put(path, append(before, []byte(`{"seq":100`)...), 0600)
	got := Replay(true)
	if got.Seq != 1 || !got.Gate.Paused || strings.Join(got.Held, ",") != "user" {
		t.Fatal(got)
	}
	if b, _ := os.ReadFile(path); string(b) != string(before) {
		t.Fatal("未截掉半行")
	}
	got.Hold("user", false)
	got.Commit()
	if Replay(false).Gate.Paused {
		t.Fatal("续写失败")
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
	snap := Tree()
	Put(dir+"/ignore", []byte("x"), 0600)
	Put(dir+"/.fw/cases.json", []byte(`{"a":"y","b":"x"}`), 0600)
	if next := Tree(); snap.Code != next.Code || snap.Table != next.Table {
		t.Fatal("忽略文件或表顺序改变了指纹")
	}
	Must(os.Chmod(dir+"/code", 0700))
	if snap.Code == Tree().Code {
		t.Fatal("漏了可执行位")
	}
	Put(dir+"/code", []byte("B"), 0600)
	copy := t.TempDir()
	snap.Freeze(copy)
	if b, _ := os.ReadFile(copy + "/code"); string(b) != "A" {
		t.Fatal("副本跟着工作树变了")
	}
}
