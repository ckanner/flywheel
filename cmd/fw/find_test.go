package main

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// parentReports 扮新开的那一格里的 fw run：格子一开出来就拿锁、登记，直到测试完。模拟的 Rex 只会开格，不会真起它。
func parentReports(t *testing.T, opened func() bool) {
	t.Helper()
	done, gone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(gone)
		for !opened() {
			select {
			case <-done:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
		for {
			if lock, err := proc.Lock(task.Dir+"run.lock", time.Time{}); err == nil {
				stop := fakeReady("found")
				<-done
				stop()
				lock.Close()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	t.Cleanup(func() { close(done); <-gone })
}

// fakeReady 让测试自己当一对在场的父子裁判，问它就答“能办事”，投来的找回也照答。返回的函数停下答话。
func fakeReady(block string) func() {
	me := proc.Self()
	me.Block = block
	r := proc.RunRecord{Record: me, Gen: "p1", JudgeGen: "j1", Since: task.Now()}
	j := proc.Judge{Record: me, Parent: me, RunGen: r.Gen, Gen: r.JudgeGen}
	stop := j.Listen()
	j.Enter("收件")
	j.Recover()
	task.Save(task.Dir+"run.json", r) // 最后写：别人看见父的，就得问得到子的
	done, gone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(gone)
		for {
			select {
			case <-done:
				return
			default:
				j.Answer(proc.Answer{Ready: true}, 10*time.Millisecond)
				for _, p := range task.Files("in") {
					var m task.Message
					if task.Read(p, &m) && m.Op == "find" {
						task.Reply(p, "")
					}
				}
			}
		}
	}()
	return func() { close(done); <-gone; stop() }
}

func TestFindUsesRunningPane(t *testing.T) {
	j := newJudge(t)
	j.Gate.Done = true // tick 只查窗格，不开客户端。
	t.Setenv("FW_HOST", "rex")
	t.Setenv("FW_REX", task.Home+"/simulator")
	t.Setenv("REX_SERVER", "private-test")
	t.Setenv("REX_BLOCK", "current")
	task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
case "$2 $3" in
  "ls --json") echo '{"sessions":[{"session_id":"session"}]}' ;;
  "block ls") cat "$FW_HOME/visible" ;;
  "block close") echo "$4" > "$FW_HOME/closed" ;;
  "window new") touch "$FW_HOME/new"; echo '{"block_ids":["found"]}' ;;
  *) exit 1 ;;
esac
`), 0700)
	visible := func(id string) {
		task.Save(task.Home+"/visible", map[string]any{"blocks": []any{map[string]string{"block_id": id}}})
	}
	visible("current")
	old := host.FromEnv()
	old.Register()
	old.Session, old.Blocks["run"] = "session", "old"
	old.Save()
	lock := proc.MustLock(task.Dir+"run.lock", soon())
	defer lock.Close()
	j.status = &proc.Judge{Gen: "j0", RunGen: "p0"}
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Self(), Gen: "p0", JudgeGen: "j0"})
	j.h = mustClaim(t)
	j.tick()
	if len(j.Held) != 0 || host.Load().Blocks["run"] != "current" {
		t.Fatal("旧格关闭影响了新裁判")
	}
	visible("old")
	j.tick()
	if !slices.Contains(j.Held, "run") {
		t.Fatal("没有发现当前格关闭")
	}
	old.Save() // 模拟 find 读到的还是旧登记。
	done := make(chan struct{})
	go func() {
		defer close(done)
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			j.input(task.Files("in"))
			if j.retire {
				os.Remove(task.Dir + "run.json") // 旧父也退了
				lock.Close()
				return
			}
		}
	}()
	parentReports(t, func() bool { _, err := os.Stat(task.Home + "/new"); return err == nil })
	ctl("find", nil)
	<-done
	if !j.retire || host.Load().Blocks["run"] != "found" {
		t.Fatal("找回时没让隐藏的裁判退出并开新格")
	}
	if b, _ := os.ReadFile(task.Home + "/closed"); string(b) == "old\n" {
		t.Fatal("误关了仍然可见的旧格")
	}
	t.Setenv("REX_BLOCK", "found")
	visible("found")
	j.h = mustClaim(t)
	j.tick()
	if len(j.Held) != 0 {
		t.Fatal("找回后仍然停着")
	}
}

func rexFixture(t *testing.T, scenario string) *runner {
	t.Helper()
	j := newJudge(t)
	t.Setenv("FW_HOST", "rex")
	t.Setenv("FW_REX", task.Home+"/simulator")
	t.Setenv("REX_SERVER", "private-test")
	t.Setenv("SCENARIO", scenario)
	task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
cd "$FW_HOME" || exit 1
case "$2 $3" in
  "block ls")
    test "$SCENARIO" != offline || exit 1
    if test "$SCENARIO" = listed && test ! -e failed; then touch failed; exit 1; fi
    if test "$5" = old; then
      test "$SCENARIO" != gone && test ! -e gone || exit 1
    elif test "$5" = other; then echo '{"blocks":[]}'; exit 0 # 别的会话列得出，里面确实没有
    elif test "$5" != fresh; then exit 1; fi
    if test -e opened; then cat opened
    elif test "$SCENARIO" = crashed && test ! -e closed; then
      echo '{"blocks":[{"block_id":"editor"},{"block_id":"wheel"}]}'
    elif test "$SCENARIO" = crashed; then echo '{"blocks":[{"block_id":"editor"}]}'
    elif test "$SCENARIO" = split || test "$SCENARIO" = lost-anchor; then
      echo '{"blocks":[{"block_id":"editor"}]}'
    else echo '{"blocks":[]}'; fi ;;
  "ls --json")
    test "$SCENARIO" != offline || exit 1
    if test "$SCENARIO" = gone || test -e gone; then
      echo '{"sessions":[{"session_id":"other"}]}'
    else echo '{"sessions":[{"session_id":"old"}]}'; fi ;;
  *)
    echo "$2" >> actions
    case "$2" in
      split)
        if test "$6" = found && test "$7" = --split=left; then
          echo '{"blocks":[{"block_id":"found"},{"block_id":"reopened"}]}' > opened
          echo '{"block_ids":["reopened"]}'
          exit 0
        fi
        test "$6" = editor && test "$SCENARIO" = split || exit 1 ;;
      window) if test "$SCENARIO" = lost-session; then touch gone; exit 1; fi ;;
      block) test "$SCENARIO" = crashed && test "$3 $4" = "close wheel" || exit 1; touch closed; exit 0 ;;
      new) test ! -e created || exit 1; touch created ;;
      *) exit 1 ;;
    esac
    echo '{"blocks":[{"block_id":"found"}]}' > opened
    if test "$2" = new; then
      echo '{"session_id":"fresh","initial_windows":[{"block_ids":["found"]}]}'
    else echo '{"block_ids":["found"]}'; fi ;;
esac
`), 0700)
	j.h = host.FromEnv()
	j.h.Register()
	j.h.Session = "old"
	j.h.Blocks["run"], j.h.Blocks["dev"] = "wheel", "editor"
	j.h.Save()
	return j
}

func TestFindMissingPanes(t *testing.T) {
	for scenario, commands := range map[string]string{
		"split": "split", "empty": "window", "gone": "new", "listed": "window",
		"lost-anchor": "split window", "lost-session": "window new",
	} {
		t.Run(scenario, func(t *testing.T) {
			j := rexFixture(t, scenario)
			parentReports(t, func() bool { _, err := os.Stat(task.Home + "/opened"); return err == nil })
			ctl("find", nil)
			b, _ := os.ReadFile(task.Home + "/actions")
			if strings.Join(strings.Fields(string(b)), " ") != commands {
				t.Fatalf("开窗顺序 %q，期望 %q", b, commands)
			}
			j.h = host.Load()
			if j.h.Blocks["run"] != "found" {
				t.Fatal("新格未登记")
			}
			if strings.HasSuffix(commands, "new") && (j.h.Session != "fresh" || j.h.Blocks["dev"] != "") {
				t.Fatal("沿用了旧会话的编号", j.h)
			}
			if scenario == "split" {
				return
			}
			task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
			j.tick()
			if !slices.Equal(j.Held, []string{"dev"}) || !j.Gate.Paused {
				t.Fatal("应当只等用户重开开发格", j.Held)
			}
			born, boot := task.Stamp()
			j.record("ctl.reopen", facts{Message: &task.Message{Op: "reopen", Args: []string{"dev"}, Born: born, Boot: boot}})
			j.tick()
			if host.Load().Blocks["dev"] != "reopened" || j.Gate.Paused {
				t.Fatal("重开后仍在等旧格")
			}
		})
	}
}

func TestFindOffline(t *testing.T) {
	j := rexFixture(t, "offline")
	j.Gate.Done = true
	j.tick()
	for who, ask := range map[string]func(){"钩子叫醒": func() { j.h.Wake(false) }, "找回": func() { ctl("find", nil) }} {
		if err := task.Try(ask); err == nil || !strings.Contains(err.Error(), "Rex 查询") {
			t.Errorf("%s：连不上服务，没有说出来：%v", who, err)
		}
	}
	if _, err := os.Stat(task.Home + "/actions"); !os.IsNotExist(err) || len(j.Held) != 0 || j.h.Session != "old" || j.h.Blocks["dev"] != "editor" {
		t.Fatal("断线时错误地开关了窗格或清空登记")
	}
}

func TestClientPaneFallback(t *testing.T) {
	for _, role := range []string{"dev", "plan"} {
		for _, scenario := range []string{"empty", "gone"} {
			t.Run(role+"/"+scenario, func(t *testing.T) {
				j := rexFixture(t, scenario)
				j.h.Open(role, 1)
				h := host.Load()
				if h.Blocks[role] != "found" || (scenario == "gone") != (h.Session == "fresh") {
					t.Fatal(h)
				}
			})
		}
	}
}

func TestPageNeedsVisibleDev(t *testing.T) {
	j := rexFixture(t, "empty")
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	if j.page(&facts{}) || !slices.Contains(j.Held, "dev") {
		t.Fatal("没有及时发现开发格关闭")
	}
}

func TestAbsentPaneDoesNotWake(t *testing.T) {
	j := rexFixture(t, "empty")
	if j.h.Wake(false) {
		t.Fatal("找不到裁判却还在等")
	}
	if _, err := os.Stat(task.Home + "/actions"); !os.IsNotExist(err) {
		t.Fatal("钩子开了用户关掉的窗格")
	}
}

// 飞轮死在自己那一格里，八个钩子一起叫醒：旧格只关一次，新的只开一格，不碰你自己的格。
func TestManyWakesOpenOnce(t *testing.T) {
	j := rexFixture(t, "crashed")
	j.h.Blocks = map[string]string{"run": "wheel"}
	j.h.Panes["run"] = host.Pane{Gen: "r1", Phase: "ready", Block: "wheel"}
	j.h.Save()
	task.Save(j.h.Panes["run"].Starting(), proc.Record{PID: os.Getpid(), Born: 1, Block: "wheel"}) // 它早退了
	ready := make(chan bool, 8)
	for range cap(ready) {
		go func() { ready <- j.h.Wake(false) }()
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(task.Home + "/opened"); err == nil {
			break
		}
	}
	time.Sleep(150 * time.Millisecond)
	lock := proc.MustLock(task.Dir+"run.lock", soon())
	defer lock.Close()
	defer fakeReady("found")()
	for range cap(ready) {
		if !<-ready {
			t.Error("未等到新的裁判")
		}
	}
	if b, _ := os.ReadFile(task.Home + "/actions"); string(b) != "block\nwindow\n" {
		t.Fatalf("关了用户的窗格或重复开窗 %q", b)
	}
}

func TestFollowMovedTab(t *testing.T) {
	for _, old := range []string{"present", "gone"} {
		t.Run(old, func(t *testing.T) {
			j := rexFixture(t, old)
			task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
case "$2 $3" in
 "block ls")
   if test "$5" = new; then echo '{"blocks":[{"block_id":"editor"},{"block_id":"wheel"}]}'
   elif test "$SCENARIO" = gone; then exit 1
   else echo '{"blocks":[{"block_id":"plan"}]}'; fi ;;
 "ls --json")
   if test "$SCENARIO" = gone; then echo '{"sessions":[{"session_id":"new"}]}'
   else echo '{"sessions":[{"session_id":"old"},{"session_id":"new"}]}'; fi ;;
 *) exit 1 ;;
esac
`), 0700)
			if old == "present" {
				j.h.Blocks["plan"] = "plan"
			}
			for range 2 {
				v := j.panes()
				if !v["editor"] || !v["wheel"] || len(j.Held) != 0 || host.Load().Session != "new" {
					t.Fatalf("没跟上新会话 %+v %+v", v, j.Held)
				}
			}
		})
	}
}
