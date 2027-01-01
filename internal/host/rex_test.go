package host

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func TestHeadlessOutput(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "none")
	task.Init("ctl", "T1")
	h := FromEnv()
	h.Register()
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
		first, err := h.Activity(tc.role, "")
		if (err == nil) != (tc.role != "run") {
			t.Fatal(tc.role, first, err)
		}
		h.Open(tc.role, 2)
		want := "旧输出\n" + tc.args + " " + string(h.Panes[tc.role].Gen) + "\n错误\n"
		for end := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) == want {
				if tc.role != "run" {
					next, err := h.Activity(tc.role, "")
					if err != nil || next == "" || next == first {
						t.Fatal(first, next, err)
					}
					if _, err = h.Activity(tc.role, "foreign"); err == nil {
						t.Fatal("an unrelated block counted as a local seat")
					}
				}
				break
			}
			if time.Now().After(end) {
				t.Fatalf("%s 收到 %q，期望 %q", tc.file, got, want)
			}
		}
	}
}

func TestHostIsFixedAtOpen(t *testing.T) {
	t.Setenv("FW_HOST", "none")
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("REX_SERVER", "")
	task.Init("ctl", "T1")
	FromEnv().Register()
	if Load().Mode != "none" {
		t.Fatal("没有记住界面")
	}
	// 以后只用记下的，环境里写什么都不看。
	t.Setenv("FW_HOST", "rex")
	t.Setenv("REX_SERVER", "private-test")
	if h := Load(); h.Mode != "none" || h.Server != "" {
		t.Fatalf("开的时候定下不用 Rex，后来改用了环境里的：%+v", h)
	}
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
 ls) echo '{"sessions":[{"session_id":"other"},{"session_id":"ours"}]}' ;;
 block) if test "$5" = ours; then
   echo '{"blocks":[{"block_id":"restored"}]}'
 else
   echo '{"blocks":[{"block_id":"unrelated"}]}'
 fi ;;
 *) exit 1 ;;
esac
`), 0700)
	FromEnv().Register()
	t.Setenv("REX_SERVER", "") // 裁判的环境里没有，也要指明登记的那一个
	task.Init("judge", "T1")
	h, err := ClaimFor("", os.Getenv("REX_BLOCK"))
	if err != nil {
		t.Fatal(err)
	}
	if h.Session != "ours" || h.Blocks["run"] != "restored" {
		t.Fatal(h)
	}
	task.Init("ctl", "T1")
	if Load().Session != "ours" {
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
	h := FromEnv()
	h.Register()
	lock := proc.MustLock(task.Dir+"host.lock", time.Now().Add(3*time.Second))
	defer lock.Close()
	claimed := make(chan *Host, 1)
	go func() {
		h, err := ClaimFor("", os.Getenv("REX_BLOCK"))
		if err != nil {
			t.Error(err)
		}
		claimed <- h
	}()
	select {
	case <-claimed:
		t.Fatal("开窗还没完成就认领了")
	case <-time.After(50 * time.Millisecond):
	}
	h.Session = "latest"
	h.Blocks["dev"], h.Blocks["run"] = "editor", "other"
	h.Save()
	lock.Close()
	for _, got := range []*Host{<-claimed, Load()} {
		if got.Session != "latest" || got.Blocks["dev"] != "editor" || got.Blocks["run"] != "mine" {
			t.Fatalf("登记丢失 %+v", got)
		}
	}
}

// 叫醒、找回都只许留一个飞轮格：飞轮自己开的旧格还在，就先关它再开新的。两种容易漏的：
// moved 上一个叫醒的人记下“旧格待关”就被杀了，那一格早被你挪到别的会话；
// unreadable 找回时头一次列格没列出来。
func TestWakeLeavesNoSecondPane(t *testing.T) {
	for _, scenario := range []string{"moved", "unreadable"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("FW_HOME", t.TempDir())
			t.Setenv("FW_HOST", "rex")
			t.Setenv("FW_REX", t.TempDir()+"/simulator")
			t.Setenv("REX_SERVER", "private-test")
			t.Setenv("REX_BLOCK", "")
			t.Setenv("SCENARIO", scenario)
			task.Init("ctl", "T1")
			task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
cd "$FW_HOME" || exit 1
echo "$2 $3 $4 $5" >> calls
wheel='{"block_id":"wheel"}'
if grep -q "block close wheel" calls; then wheel='{"block_id":"unrelated"}'; fi
case "$2 $3" in
  "ls --json") echo '{"sessions":[{"session_id":"orig"},{"session_id":"other"}]}' ;;
  "block ls")
    if test "$5" = orig; then
      if test "$SCENARIO" = unreadable && test ! -e retried; then touch retried; exit 1; fi
      if test "$SCENARIO" = moved; then echo '{"blocks":[{"block_id":"editor"}]}'
      else echo "{\"blocks\":[{\"block_id\":\"editor\"},{\"block_id\":\"user\"},$wheel]}"; fi
    elif test "$SCENARIO" = moved; then echo "{\"blocks\":[$wheel]}"
    else echo '{"blocks":[]}'; fi ;;
  "block close") ;;
  "split -s"|"window new") echo '{"block_ids":["wheel2"]}' ;;
  *) exit 1 ;;
esac
`), 0700)
			h := FromEnv()
			h.Register()
			h.Session = "orig"
			h.Blocks["run"], h.Blocks["dev"] = "wheel", "editor"
			h.Panes["run"] = Pane{Gen: "r1", Phase: "ready", Block: "wheel"}
			task.Save(h.Panes["run"].Starting(), proc.Record{PID: os.Getpid(), Born: 1, Block: "wheel"}) // 它早退了
			h.Save()
			last := proc.RunRecord{Record: proc.Record{PID: os.Getpid(), Born: 1, Block: "wheel"}, Gen: "p0", JudgeGen: "j0"}
			task.Save(task.Dir+"run.json", last)
			if scenario == "moved" {
				h.Panes["run"] = Pane{Gen: "r1", Phase: "closing", Block: "wheel"}
				delete(h.Blocks, "run")
				h.Save()
			}
			task.Config.MS.Run = 300 // 模拟的 Rex 不会真起 fw run，不用等满
			if err := task.Try(func() { h.Wake(scenario != "moved") }); err == nil || !strings.Contains(err.Error(), "run.json") {
				t.Fatalf("开了格没人报到，该说清楚，得到 %v", err)
			}
			b, _ := os.ReadFile(task.Home + "/calls")
			calls := string(b)
			opened := max(strings.Index(calls, "split -s"), strings.Index(calls, "window new"))
			closed := strings.Index(calls, "block close wheel")
			if opened < 0 {
				t.Fatalf("没有开新格：\n%s", calls)
			}
			if closed < 0 || closed > opened {
				t.Errorf("旧格没关就开了新的：\n%s", calls)
			}
			if strings.Contains(calls, "block close user") {
				t.Errorf("关了你自己开的格：\n%s", calls)
			}
		})
	}
}

func TestUnknownTerminalCannotFallBackToRex(t *testing.T) {
	t.Setenv("FW_HOST", "future")
	t.Setenv("REX_SERVER", t.TempDir()+"/private")
	if task.Try(func() { FromEnv() }) == nil {
		t.Fatal("unknown host accepted")
	}
	if task.Try(func() {
		h := Host{Mode: "future", Home: "home", Task: task.ID, Blocks: map[string]string{}, Panes: map[string]Pane{}, Server: "private"}
		h.validate()
	}) == nil {
		t.Fatal("unknown registration accepted")
	}
}
