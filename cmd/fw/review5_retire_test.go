package main

import (
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 找回时飞轮那一格正好在两次列格之间挪了地方，看成没了，投了退场；裁判十秒没空答，找回失败走了。
// 裁判缓过来才读到这封退场信：格子明明看得见，也没有人等着接手，不能照旧退出（原则六，第五轮评审 G-F33）。
// 要真等满投信的十秒。
func TestAbandonedRetireDoesNotStopJudge(t *testing.T) {
	j := newJudge(t)
	j.Gate.Done = true
	t.Setenv("FW_HOST", "rex")
	t.Setenv("FW_REX", task.Home+"/simulator")
	t.Setenv("REX_SERVER", "private-test")
	t.Setenv("REX_BLOCK", "current")
	// 先列 A：没有（它在 B）。再列 B：没有（已经挪回 A）。以后列 A 都有。
	task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
cd "$FW_HOME" || exit 1
case "$2 $3" in
  "ls --json") echo '{"sessions":[{"session_id":"A"},{"session_id":"B"}]}' ;;
  "block ls")
    if test "$5" = B; then echo '{"blocks":[]}'
    elif test -e moving; then rm moving; echo '{"blocks":[]}'
    else echo '{"blocks":[{"block_id":"current"}]}'; fi ;;
  *) echo "$2 $3" >> actions; exit 1 ;;
esac
`), 0o700)
	h := host.FromEnv()
	h.Register()
	h.Session, h.Blocks["run"] = "A", "current"
	h.Save()
	lock := proc.MustLock(task.Dir+"run.lock", soon())
	defer lock.Close()
	me := proc.Self() // REX_BLOCK 是 current
	j.status = &proc.Judge{Record: me, Parent: me, Gen: "j0", RunGen: "p0", Phase: "轮询", Since: task.Now()}
	task.Save(task.Dir+"judge.json", j.status)
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: me, Gen: "p0", JudgeGen: "j0"})
	j.h = mustClaim(t)

	task.Put(task.Home+"/moving", nil, 0o600)
	var failed any
	func() { // 裁判正在删副本，十秒里不收件
		defer func() { failed = recover() }()
		ctl("find", nil)
	}()
	exit, ok := failed.(hook.Exit)
	if !ok || exit.Code != 5 || len(task.Files("in")) != 1 {
		t.Fatalf("没摆成要验的样子：找回该等不到答复就走，得到 %v，收件夹 %v", failed, task.Files("in"))
	}
	if !j.h.HasBlock("current") {
		t.Fatal("没摆成要验的样子：格子该看得见")
	}
	j.input(task.Files("in")) // 裁判缓过来了
	if b, _ := os.ReadFile(task.Home + "/actions"); j.retire {
		t.Errorf("找回早就失败走了（%s），飞轮那一格也看得见，裁判还是退了场；动过格子 %q", strings.TrimSpace(exit.Reason), b)
	}
}
