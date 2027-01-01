package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 找回时飞轮那一格正好在两次列格之间挪了地方，看成没了，投了退场；裁判没空答，找回的人没等到就走了（这里是被杀，来不及撤信）。
// 裁判缓过来才读到这封退场信：格子明明看得见，也没有人等着接手，不能照旧退出（原则六，第五轮评审 G-F33）。格子真没了也一样：人走了，过期的信不许单独叫它退。
// 反过来，格子真没了、找回的人还等着，照旧得退：不然那一格再也找不回来。
func TestAbandonedRetireDoesNotStopJudge(t *testing.T) {
	if os.Getenv("_R5_FIND") != "" { // 找回的那个人，另一个进程
		task.Init("ctl", "T1")
		task.Attach()
		ctl("find", nil)
		return
	}
	t.Run("人走了，格子看得见", func(t *testing.T) { r5Retire(t, true, true) })
	t.Run("人走了，格子也没了", func(t *testing.T) { r5Retire(t, true, false) }) // 没有人接手：退了，这件事就停在那儿
	t.Run("人还等着，格子真没了（对照）", func(t *testing.T) { r5Retire(t, false, false) })
}

func r5Retire(t *testing.T, abandoned, visible bool) {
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
    elif test -e gone; then echo '{"blocks":[]}'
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

	sign := map[bool]string{true: "/moving", false: "/gone"}[visible]
	task.Put(task.Home+sign, nil, 0o600)
	self, err := os.Executable()
	task.Must(err)
	find := exec.Command(self, "-test.run=^TestAbandonedRetireDoesNotStopJudge$")
	var said strings.Builder
	find.Env, find.Stdout, find.Stderr = append(os.Environ(), "_R5_FIND=1"), &said, &said
	task.Must(find.Start())
	defer func() { find.Process.Kill(); find.Wait() }()
	for end := time.Now().Add(9 * time.Second); len(task.Files("in")) == 0; time.Sleep(10 * time.Millisecond) { // 裁判正在删副本，不收件
		if time.Now().After(end) {
			t.Fatalf("没摆成要验的样子：找回没投退场信：%s", said.String())
		}
	}
	if abandoned {
		find.Process.Kill()
		find.Wait()
	}
	if len(task.Files("in")) != 1 || j.h.HasBlock("current") != visible {
		t.Fatalf("没摆成要验的样子：收件夹 %v", task.Files("in"))
	}
	for range 20 { // 裁判缓过来了
		if j.input(task.Files("in")); j.retire {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	b, _ := os.ReadFile(task.Home + "/actions")
	if abandoned && j.retire {
		t.Errorf("找回的人早就走了，没有人接手，裁判还是退了场（飞轮那一格看得见=%v）；动过格子 %q", visible, b)
	}
	if !abandoned && !j.retire {
		t.Errorf("飞轮那一格没了，找回的人在等着接手，裁判却不退：答的是 %v", j.Decisions)
	}
}
