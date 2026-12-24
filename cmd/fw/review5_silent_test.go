package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 格子开出来了，里面的程序连进程号都没来得及写就没了：飞轮分不清它是没起来、还是机器忙得还没轮到它，不能自己关掉重开
// （关错了就是停掉一个活的）。过了 ms.seat 就要把话说全：哪一格，看过里面确实什么都没在跑就把它关掉，再敲哪一条；照着做得成（第五轮评审 G-F45）。
func TestSilentPaneSaysWhatToDo(t *testing.T) {
	for _, role := range []string{"dev", "plan"} {
		t.Run(role, func(t *testing.T) { r5Silent(t, role) })
	}
}

func r5Silent(t *testing.T, role string) {
	j := s4Judge(t)
	launch := j.Gate.Launch
	if role == "plan" {
		was := task.Config.Plan
		t.Cleanup(func() { task.Config.Plan = was })
		task.Config.Plan = task.Client{Door: "claude", Command: []string{"true"}}
		launch = 1
	}
	t.Setenv("FW_HOST", "sim")
	t.Setenv("REX_SERVER", "private-test")
	t.Setenv("FW_REX", task.Home+"/simulator")
	task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
case "$2 $3" in
  "ls --json") echo '{"sessions":[{"session_id":"s"}]}' ;;
  "block ls") if test -e "$FW_HOME/closed"; then echo '{"blocks":[{"block_id":"wheel"}]}'; else echo '{"blocks":[{"block_id":"wheel"},{"block_id":"editor"}]}'; fi ;;
  "block close") echo "$2 $3" >> "$FW_HOME/actions"; touch "$FW_HOME/closed"; echo '{}' ;;
  *) echo "$2" >> "$FW_HOME/actions"; echo '{"block_ids":["new"]}' ;;
esac
`), 0o700)
	j.h = host.FromEnv()
	j.h.Register()
	j.record("step", facts{Code: j.snapshot().Code})
	j.record("launch", facts{ID: role, Gen: "1000-dev"})
	if role == "plan" { // 开发那一格好好的
		s10Seat(j, proc.Self())
	}
	p := host.Pane{Gen: "1000-dev", Phase: "ready", Block: "editor", Launch: launch}
	j.h.Session, j.h.Blocks["run"], j.h.Blocks[role], j.h.Panes[role] = "s", "wheel", "editor", p
	j.h.Save()
	task.Put(p.Receipt(), []byte(`{"block_ids":["editor"]}`), 0o600)
	j.Seats[role].Since = time.Now().Add(-time.Hour)
	j.tick()
	for _, want := range []string{"editor", "关掉", "fw ctl reopen T1 " + role} {
		if !strings.Contains(j.Warning, want) {
			t.Errorf("提醒里没有“%s”：%q", want, j.Warning)
		}
	}
	if !regexp.MustCompile(`(没|不)[^，。；]{0,8}在(跑|运行)|没有[^，。；]{0,8}(进程|程序)`).MatchString(j.Warning) {
		t.Errorf("没说先看过里面确实什么都没在跑，照着做会关掉一个活的：%q", j.Warning)
	}
	if b, _ := os.ReadFile(task.Home + "/actions"); len(b) != 0 {
		t.Fatalf("分不清它还在不在，就动了格子：%q", b)
	}
	task.Put(task.Home+"/closed", nil, 0o600) // 你看过，照话里说的把它关掉
	j.tick()
	saveIn(task.Dir+"in/r.json", task.Message{Op: "reopen", Args: []string{role}})
	j.input(task.Files("in"))
	j.tick()
	if b, _ := os.ReadFile(task.Home + "/actions"); string(b) != map[string]string{"dev": "split\n", "plan": "window\n"}[role] { // 规划在自己的标签里
		t.Errorf("照着做了，该开一格新的，实际：%q（停着 %v，%q）", b, j.Held, j.Problem)
	}
}
