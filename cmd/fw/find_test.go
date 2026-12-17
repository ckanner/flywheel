package main

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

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
  "block ls") cat "$FW_HOME/visible" ;;
  "block close") echo "$4" > "$FW_HOME/closed" ;;
  "window new") echo '{"block_ids":["found"]}' ;;
  *) exit 1 ;;
esac
`), 0700)
	visible := func(id string) {
		task.Save(task.Home+"/visible", map[string]any{"blocks": []any{map[string]string{"block_id": id}}})
	}
	visible("current")
	old := host.Load(true)
	old.Session, old.Blocks["run"] = "session", "old"
	old.Save()
	lock := proc.Lock(task.Dir+"run.lock", true)
	defer lock.Close()
	task.Save(task.Dir+"run.json", proc.Self())
	j.h = host.Claim()
	j.tick()
	if len(j.Held) != 0 || host.Load(false).Blocks["run"] != "current" {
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
				lock.Close()
				return
			}
		}
	}()
	ctl("find", nil)
	<-done
	if !j.retire || host.Load(false).Blocks["run"] != "found" {
		t.Fatal("找回时没让隐藏的裁判退出并开新格")
	}
	if b, _ := os.ReadFile(task.Home + "/closed"); string(b) == "old\n" {
		t.Fatal("误关了仍然可见的旧格")
	}
	t.Setenv("REX_BLOCK", "found")
	visible("found")
	j.h = host.Claim()
	j.tick()
	if len(j.Held) != 0 {
		t.Fatal("找回后仍然停着")
	}
}
