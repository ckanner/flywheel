package host

import (
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第四轮 1e：飞轮自己开的旧格，在两次列格之间被你挪了地方：先列甲时它在乙，列乙时它已经回到甲，
// 两边都没看到它。开新格之前又列了一次甲，这回看见了，还是照开，多出一格。
// 规则一：有开窗凭据的旧号要一直留着，直到确认关了；开格前复核看见了，就先按号关掉。
func TestOldPaneMovedBetweenTwoLists(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "rex")
	t.Setenv("FW_REX", t.TempDir()+"/simulator")
	t.Setenv("REX_SERVER", "private-test")
	t.Setenv("REX_BLOCK", "")
	task.Init("ctl", "T1")
	// 第一次列 orig：只有编辑那一格（旧格 wheel 这时在 other）。列 other：空的（wheel 已经挪回 orig）。
	// 之后再列 orig：wheel 在，直到它被关掉。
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
      if test ! -e listed; then touch listed; echo '{"blocks":[{"block_id":"editor"}]}'; exit 0; fi
      echo "{\"blocks\":[{\"block_id\":\"editor\"},{\"block_id\":\"user\"},$wheel]}"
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
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Record{PID: os.Getpid(), Born: 1, Block: "wheel"}, Gen: "p0", JudgeGen: "j0"})
	task.Config.MS.Run = 300 // 模拟的 Rex 不会真起 fw run，不用等满
	if err := task.Try(func() { h.Wake(true) }); err == nil || !strings.Contains(err.Error(), "run.json") {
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
		t.Errorf("旧格在两次列格之间挪了地方，开新格之前已经又看见了它，还是没关就开了新的，多出一格：\n%s", calls)
	}
	if strings.Contains(calls, "block close user") {
		t.Errorf("关了你自己开的格：\n%s", calls)
	}
}

// 第四轮 1g：飞轮自己开的那一格被关了，你在自己的终端里跑着飞轮。这个号一直不清，
// 平常的每一眼都因为“它不见了”去把所有会话列一遍；哪个会话偶尔列不出，这一眼就整个作废（返回 nil），
// 明明飞轮和开发那两格都在原来的会话里看得清清楚楚。
// 规则四：读不出、查不清不等于没有，可也不能因为一个不相干的会话列不出，把看清了的也一起丢掉。
func TestStaleOwnedPaneDoesNotVoidEveryLook(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "rex")
	t.Setenv("FW_REX", t.TempDir()+"/simulator")
	t.Setenv("REX_SERVER", "private-test")
	t.Setenv("REX_BLOCK", "")
	task.Init("judge", "T1")
	task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
cd "$FW_HOME" || exit 1
echo "$2 $3 $4 $5" >> calls
case "$2 $3" in
  "ls --json") echo '{"sessions":[{"session_id":"orig"},{"session_id":"other"}]}' ;;
  "block ls")
    if test "$5" = orig; then echo '{"blocks":[{"block_id":"editor"},{"block_id":"user"}]}'
    else exit 1; fi ;;
  *) exit 1 ;;
esac
`), 0700)
	h := FromEnv()
	h.Register()
	h.Session = "orig"
	h.Blocks["run"], h.Blocks["dev"] = "user", "editor"              // 飞轮在你的终端 user 里跑着
	h.Panes["run"] = Pane{Gen: "r1", Phase: "ready", Block: "wheel"} // 飞轮自己开过的那一格，早就关了
	h.Save()
	v := h.Visible()
	calls, _ := os.ReadFile(task.Home + "/calls")
	if v == nil {
		t.Fatalf("飞轮那一格 user、开发那一格 editor 在原来的会话里都看得见，只因为早关掉的那一格还记着、另一个会话列不出，这一眼整个作废：\n%s", calls)
	}
	if !v["user"] || !v["editor"] {
		t.Fatalf("看得见的格子丢了：%v\n%s", v, calls)
	}
}
