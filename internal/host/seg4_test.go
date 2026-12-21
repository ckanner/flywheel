package host

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// s4Rex 摆一个脚本扮的 Rex：列会话照常，列格子跑 blocks 这一句，别的都记进 actions。
func s4Rex(t *testing.T, blocks string) *Host {
	t.Helper()
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "rex")
	t.Setenv("REX_SERVER", "private-test")
	t.Setenv("REX_BLOCK", "")
	task.Init("ctl", "T1")
	t.Setenv("FW_REX", task.Home+"/simulator")
	task.Put(task.Home+"/simulator", []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
cd "$FW_HOME" || exit 1
case "$2 $3" in
  "ls --json") echo '[{"session_id":"s"}]' ;;
  "block ls") `+blocks+` ;;
  *) echo "$2 $3" >> actions; echo '{"block_ids":["new"]}' ;;
esac
`), 0o700)
	h := Load(true)
	h.Session, h.Blocks["run"], h.Blocks["dev"] = "s", "wheel", "editor"
	h.Save()
	return h
}

func s4Actions() string { b, _ := os.ReadFile(task.Home + "/actions"); return string(b) }

// 列格的回话不全，就是查不清：不能据此说格子没了、清掉登记、开关格子。空列表才是确认没有。
func TestIncompletePaneLists(t *testing.T) {
	for name, reply := range map[string]string{
		"null":     `null`,
		"缺列表":      `{"ok":true}`,
		"列表是 null": `{"blocks":null}`,
		"缺编号":      `{"blocks":[{"title":"x"}]}`,
		"编号重复":     `{"blocks":[{"block_id":"a"},{"block_id":"a"}]}`,
		"半截":       `{"blocks":[{"block_id":"a"`,
		"列表是空的":    `{"blocks":[]}`,
	} {
		h := s4Rex(t, "echo '"+reply+"'")
		before, _ := os.ReadFile(task.Dir + "host.json")
		awake := true
		err := task.Try(func() { awake = h.Wake(false) })
		if clear := name == "列表是空的"; clear != (err == nil) || awake && err == nil {
			t.Errorf("%s：报错 %v，叫醒 %v", name, err, awake)
		}
		if after, _ := os.ReadFile(task.Dir + "host.json"); string(after) != string(before) || s4Actions() != "" {
			t.Errorf("%s：动了登记或者格子：%s", name, s4Actions())
		}
	}
}

// 开窗回执坏了：格子可能已经开出来了。不能截断它、不能再开一个。
func TestOpenKeepsMalformedReceipt(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[]}'`)
	p := Pane{Gen: "r1", Phase: "opening"}
	h.Panes["run"] = p
	delete(h.Blocks, "run")
	h.Save()
	bad := []byte(`{"block_ids":["wh`)
	task.Put(p.Receipt(), bad, 0o600)
	for range 2 {
		var failed error
		err := task.Try(func() { failed = Load(false).Open("run", 0) })
		if err == nil && failed == nil {
			t.Error("回执坏了，还说开好了")
		}
	}
	if b, _ := os.ReadFile(p.Receipt()); string(b) != string(bad) || s4Actions() != "" {
		t.Errorf("回执成了 %q，又去 Rex 那边：%s", b, s4Actions())
	}
}

// Rex 不回话、或者一直往外写：几秒内要回来报错，不挂在那里。
func TestRexHangAndFloodAreBounded(t *testing.T) {
	defer func(ms int) { task.Config.MS.Rex = ms }(task.Config.MS.Rex)
	for _, how := range []string{"exec sleep 30", "exec yes 01234567890123456789012345678901234567890123456789"} {
		h := s4Rex(t, how)
		task.Config.MS.Rex = 3000 // 写满上限要一会儿
		if how == "exec sleep 30" {
			task.Config.MS.Rex = 300
		}
		start := time.Now()
		err := task.Try(func() { h.Visible() })
		if took := time.Since(start); err == nil || took > 4*time.Second {
			t.Errorf("%s：%s 才回来，报错 %.80v", how[:10], took, err)
		} else if !strings.Contains(err.Error(), "Rex") {
			t.Errorf("没说是 Rex：%v", err)
		} else if hang := how == "exec sleep 30"; hang != errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s：挂住了才是超时，说的是 %v", how[:10], err)
		}
	}
}

// 开窗开到一半，你按了暂停：是你打断的，要认得出来，不能说成开窗失败，也不能换个办法再开一次。
func TestCancelledOpenKeepsCause(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"}]}'`)
	sim := task.Home + "/simulator"
	b, _ := os.ReadFile(sim)
	task.Put(sim, []byte(strings.Replace(string(b), `>> actions;`, `>> actions; sleep 2;`, 1)), 0o700)
	delete(h.Blocks, "dev")
	h.Save()
	role := task.Role
	task.Role = "judge" // 只有裁判跑慢命令时旁听停止和暂停
	defer func() { task.Role = role }()
	task.Mk(task.Dir + "in")
	pressed := make(chan time.Time, 1)
	go func() { // 真的开到一半，才按暂停
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if s4Actions() != "" {
				pressed <- time.Now()
				task.Save(task.Dir+"in/p.json", task.Message{Op: "pause"})
				return
			}
		}
	}()
	var failed error
	err := errors.Join(task.Try(func() { failed = h.Open("dev", 1) }), failed)
	select {
	case start := <-pressed:
		if !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second {
			t.Errorf("%s 才回来，说的是 %v", time.Since(start), err)
		}
	default:
		t.Fatalf("没摆成要验的样子：没开到一半就回来了：%v", err)
	}
	if got := s4Actions(); strings.Count(got, "\n") != 1 {
		t.Errorf("打断以后又换了办法开：%q", got)
	}
	time.Sleep(2 * time.Second) // 开格的命令不杀，等它自己做完
}
