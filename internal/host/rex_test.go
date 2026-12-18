package host

import (
	"os"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func TestHeadlessOutput(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "none")
	task.Init("ctl", "T1")
	h := Load(true)
	old := task.Self
	t.Cleanup(func() { task.Self = old })
	task.Self = task.Home + "/simulator"
	task.Put(task.Self, []byte("#!/bin/sh\necho \"$*\"\necho 错误 >&2\n"), 0700)
	for _, tc := range []struct{ role, file, args string }{
		{"run", "run.out", "run T1"},
		{"dev", "seat-dev.out", "seat T1 dev 2"},
		{"plan", "seat-plan.out", "seat T1 plan 2"},
	} {
		path := task.Dir + tc.file
		task.Put(path, []byte("旧输出\n"), 0600)
		h.Open(tc.role, 2)
		want := "旧输出\n" + tc.args + "\n错误\n"
		for end := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) == want {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("%s 收到 %q，期望 %q", tc.file, got, want)
			}
		}
	}
}

func TestHostMismatch(t *testing.T) {
	t.Setenv("FW_HOST", "none")
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("REX_SERVER", "")
	task.Init("ctl", "T1")
	Load(true)
	if Load(false).Mode != "none" {
		t.Fatal("没有记住界面")
	}
	t.Setenv("FW_HOST", "rex")
	defer func() {
		if recover() == nil {
			t.Fatal("接受了另一个界面")
		}
	}()
	Load(false)
}

func TestRecoverUnrecordedRun(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "rex")
	t.Setenv("FW_REX", t.TempDir()+"/simulator")
	t.Setenv("REX_SERVER", "private-test")
	t.Setenv("REX_BLOCK", "restored")
	task.Init("ctl", "T1")
	task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
case "$2" in
 ls) echo '[{"session_id":"other"},{"session_id":"ours"}]' ;;
 block) if test "$5" = ours; then
   echo '{"blocks":[{"block_id":"restored"}]}'
 else
   echo '{"blocks":[{"block_id":"unrelated"}]}'
 fi ;;
 *) exit 1 ;;
esac
`), 0700)
	Load(true)
	task.Init("judge", "T1")
	h := Claim()
	if h.Session != "ours" || h.Blocks["run"] != "restored" {
		t.Fatal(h)
	}
	task.Init("ctl", "T1")
	if Load(false).Session != "ours" {
		t.Fatal("找回后没存下来")
	}
}

func TestClaimWaitsForOpen(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "rex")
	t.Setenv("FW_REX", t.TempDir()+"/simulator")
	t.Setenv("REX_SERVER", "private-test")
	t.Setenv("REX_BLOCK", "mine")
	task.Init("judge", "T1")
	task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false && test "$5" = latest || exit 1
echo '{"blocks":[{"block_id":"mine"}]}'
`), 0700)
	h := Load(true)
	lock := proc.Lock(task.Dir+"host.lock", true)
	defer lock.Close()
	claimed := make(chan *Host, 1)
	go func() { claimed <- Claim() }()
	select {
	case <-claimed:
		t.Fatal("开窗还没完成就认领了")
	case <-time.After(50 * time.Millisecond):
	}
	h.Session = "latest"
	h.Blocks["dev"], h.Blocks["run"] = "editor", "other"
	h.Save()
	lock.Close()
	for _, got := range []*Host{<-claimed, Load(false)} {
		if got.Session != "latest" || got.Blocks["dev"] != "editor" || got.Blocks["run"] != "mine" {
			t.Fatalf("登记丢失 %+v", got)
		}
	}
}
