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
	for _, want := range []string{"editor", "关掉", task.Ctl("reopen", task.ID, task.Home, role)} {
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

// 开开发那一格，命令交给 Rex 以后自己被杀，没留下回执：格子可能已经开了。裁判往后一眼一眼地看，都不再开一格，
// 现状里说得出是开发那一格、照抄哪一条命令；照着敲了才重开（原则六，第五轮评审 G-F06，交叉审 AU07）。
func TestUnconfirmedPaneWaitsForYou(t *testing.T) {
	for _, op := range []string{"find", "reopen"} {
		t.Run(op, func(t *testing.T) {
			j := s4Judge(t)
			t.Setenv("FW_HOST", "sim")
			t.Setenv("REX_SERVER", "private-test")
			t.Setenv("FW_REX", task.Home+"/simulator")
			task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
cd "$FW_HOME" || exit 1
case "$2 $3" in
  "ls --json") echo '{"sessions":[{"session_id":"s"}]}' ;;
  "block ls") if test -e actions; then echo '{"blocks":[{"block_id":"wheel"},{"block_id":"new"}]}'; else echo '{"blocks":[{"block_id":"wheel"}]}'; fi ;;
  *) echo "$2" >> actions; if test ! -e once; then touch once; kill -9 $$; fi; echo '{"block_ids":["new2"]}' ;;
esac
`), 0o700)
			j.h = host.FromEnv()
			j.h.Register()
			j.h.Session, j.h.Blocks["run"] = "s", "wheel"
			j.h.Save()
			j.record("step", facts{Code: j.snapshot().Code})
			opened := func() int { b, _ := os.ReadFile(task.Home + "/actions"); return strings.Count(string(b), "\n") }
			for end := time.Now().Add(30 * time.Second); opened() == 0 && time.Now().Before(end); { // 忙的时候头几眼可能还没轮到开
				v5Looks(j, 1)
			}
			if b, err := os.ReadFile(j.h.Panes["dev"].Receipt()); opened() == 0 || err == nil && len(b) != 0 {
				t.Fatalf("没摆成要验的样子：动过 %d 次格子，回执 %q %v，%s", opened(), b, err, v5Show(j))
			}
			v5Looks(j, 2*readLimit)
			if n := opened(); n != 1 {
				t.Fatalf("说不清开没开，自己又开了：一共 %d 次，%s %q", n, v5Show(j), j.Warning)
			}
			var s published
			task.Must(task.ReadJSON(task.Dir+"state.json", &s))
			said := s.Problem + "\n" + s.Warning
			find, reopen := task.Ctl("find", task.ID, task.Home), task.Ctl("reopen", task.ID, task.Home, "dev")
			if !strings.Contains(said, "dev") && !strings.Contains(said, "开发") && !strings.Contains(said, string(j.h.Panes["dev"].Gen)) || !strings.Contains(said, find) && !strings.Contains(said, reopen) {
				t.Errorf("现状里该说是开发那一格，给一条照抄就成的命令（%q 或 %q）：%q", find, reopen, said)
			}
			m := task.Message{Op: op}
			if op == "reopen" {
				m.Args = []string{"dev"}
			}
			saveIn(task.Dir+"in/r.json", m)
			for end := time.Now().Add(90 * time.Second); opened() == 1 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) { // 等座位（ms.seat）就要三十秒
				v5Looks(j, 1)
			}
			v5Looks(j, 2)
			if n := opened(); n != 2 {
				t.Errorf("你明确按了 %s，该正好再开一格，一共动过 %d 次：%s %q", op, n, v5Show(j), j.Warning)
			}
		})
	}
}
