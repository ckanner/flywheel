package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 中途评审 M04：开始的钩子等着验信，git 很快地失败了一次（比如列出来的临时文件转眼没了）。
// 收件一秒看几十遍，不能几十毫秒里就把三次机会用完、停下来叫人；好了以后这句话照样要办。
func TestStartHookDoesNotBurnRetries(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	me := proc.Self()
	task.Save(hook.Path("dev", 1), me)
	real, err := exec.LookPath("git")
	task.Must(err)
	bin := t.TempDir()
	task.Put(bin+"/git", []byte("#!/bin/sh\ntest -e "+bin+"/broken && { echo 'fatal: Unable to process path x' >&2; exit 128; }\nexec "+real+" \"$@\"\n"), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	task.Put(bin+"/broken", nil, 0o600)
	task.Save(task.Dir+"in/h.json", task.Message{Op: "start", Launch: 1, PID: me.PID, HookPID: me.PID, HookBorn: me.Born, Turn: "t1", Prompt: hook.Note(j.Gate.Letter)})
	j.nextRetry = task.Now() + 60000
	for range 10 { // 主循环十五毫秒一圈
		j.input(task.Files("in"))
	}
	if j.Gate.Paused {
		t.Fatalf("一眨眼就用完三次停下来了：%q", j.Problem)
	}
	task.Remove(bin + "/broken")
	j.nextRetry = 0
	j.input(task.Files("in"))
	if j.Turn != "t1" || len(task.Files("in")) != 0 {
		t.Fatalf("git 好了，开始的那句话没补办：轮 %q，收件还剩 %d 份", j.Turn, len(task.Files("in")))
	}
}

// M05：对话记录里有一整行确实坏了。停下来说清楚是对的，可你看过、按了继续，就要有路走：
// 跳过这一行接着读，记下跳过了什么；不能再给三次又停在同一行上，永远过不去。
func TestResumeSkipsBrokenTranscriptLine(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	task.Save(hook.Path("dev", 1), proc.Self())
	j.Transcript = task.Dir + "chat"
	task.Put(j.Transcript, []byte(`{"type":"start","turn":"t1","prompt":"你帮我看看"}`+"\n{坏了}\n"+`{"type":"end","turn":"t1","how":"done"}`+"\n"), 0o600)
	for range readLimit {
		j.tick()
	}
	if !j.Gate.Paused || !strings.Contains(j.Problem, j.Transcript) {
		t.Fatalf("没摆成要验的样子：%q", j.Problem)
	}
	task.Save(task.Dir+"in/r.json", task.Message{Op: "resume"})
	j.input(task.Files("in"))
	for range 2 * readLimit {
		j.tick()
	}
	if j.Gate.Paused || j.End == 0 {
		t.Fatalf("看过、按了继续，还是停在坏的那一行上：%q，结束认了没有 %v", j.Problem, j.End != 0)
	}
	if !bytes.Contains(task.Events(false), []byte("坏了")) {
		t.Error("跳过了一行，流水里没留下跳过的是什么")
	}
	s4Same(t, j)
}

// M05 的另一半：开格回执坏了。自动的不许再开（格子可能已经在了），可你明说要重开，就要开得出来。
func TestReopenPastBrokenReceipt(t *testing.T) {
	j := rexFixture(t, "empty")
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	j.h.Blocks = map[string]string{"run": "wheel"}
	p := host.Pane{Gen: "d1", Phase: "opening", Launch: 1}
	j.h.Panes["dev"] = p
	j.h.Save()
	bad := []byte(`{"block_ids":["wh`)
	task.Put(p.Receipt(), bad, 0o600)
	j.record("ctl.reopen", facts{Message: &task.Message{Op: "reopen", Args: []string{"dev"}}})
	for range 3 {
		j.tick()
	}
	if j.h.Blocks["dev"] == "" || j.Problem != "" {
		t.Fatalf("你明说了重开，还卡在坏回执上：格子 %v，%q", j.h.Blocks, j.Problem)
	}
}

// M08：“这一眼查不清”是运行时的提醒，不是发生过的事：不记进流水。和检查结果的问题也不是一回事，互相不能抹掉。
func TestReadWarningsStayOutOfLog(t *testing.T) {
	j := s4Judge(t)
	path := task.Config.Tree + "/.fw/question.json"
	look := func(broken bool) {
		if broken {
			task.Put(path, []byte("{"), 0o600)
		} else {
			task.Remove(path)
		}
		j.tick()
	}
	look(false)
	look(true)
	if !strings.Contains(j.Warning, path) {
		t.Fatalf("没摆成要验的样子：%q", j.Warning)
	}
	look(false)
	if log := string(task.Events(false)); strings.Contains(log, `"kind":"warning"`) || strings.Contains(log, "question.json") {
		t.Error("一眼查不清、下一眼就好了，也记进了流水")
	}
	why := "result.json 读不出来"
	j.record("check.result", facts{Problem: why})
	look(true)
	look(false)
	if !strings.Contains(j.Warning+j.Problem, why) {
		t.Errorf("读取好了，把检查结果的问题也一起抹掉了：%q %q", j.Warning, j.Problem)
	}
}

// 裁判刚起来、窗格还没认领完（或者正等一把锁），你就按了合并、点头：这时说不准交付页在不在，不是“不在”。
// 请求只判一次，这会儿判了没收下，就再也收不下了。先放着，看清了再判；真的不在，才说不可用。
func TestPageRequestWaitsForPanes(t *testing.T) {
	for _, why := range []string{"窗格还没认领", "正在等一把锁"} {
		t.Run(why, func(t *testing.T) {
			j := s4Judge(t)
			code := j.snapshot().Code
			j.record("step", facts{Code: code})
			j.record("step", facts{Code: code, Receipt: j.Gate.Letter.ID})
			j.record("check.result", facts{Result: &result{Fails: []issue{}}})
			j.record("review.result", facts{Result: &result{Open: []issue{}}})
			j.record("step", facts{Code: code})
			if j.Gate.Wait == nil || j.Gate.Wait.Kind != "deliver" {
				t.Fatalf("没摆成要验的样子：%+v", j.Gate.Wait)
			}
			h := j.h
			lock := task.Config.Tree + "/.fw/dev.lock"
			if why == "窗格还没认领" {
				j.h = nil
			} else {
				j.result("清理座位 dev", &os.PathError{Op: "等待锁", Path: lock, Err: os.ErrDeadlineExceeded})
				if j.WaitingLock != lock {
					t.Fatalf("没摆成要验的样子：%q", j.WaitingLock)
				}
			}
			task.Save(task.Dir+"in/m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
			j.input(task.Files("in"))
			var reply string
			if task.Read(task.Dir+"out/m.json", &reply) {
				t.Fatalf("还没看清就判了：%q", reply)
			}
			j.h = h
			j.result("清理座位 dev", nil)
			j.nextRetry = 0
			j.input(task.Files("in"))
			if !task.Read(task.Dir+"out/m.json", &reply) || reply != "" || !j.Gate.Done {
				t.Fatalf("看清以后没收下：%q，已交付 %v", reply, j.Gate.Done)
			}
		})
	}
}

// 放着的合并不能挡住后面的：窗格还没认领，先按了合并、再按暂停，暂停当场就办。放着的看多少遍，流水里不留痕，也不算读取失败。
func TestDeferredPageDoesNotHideControl(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	j.h = nil
	task.Save(task.Dir+"in/a.json", task.Message{Op: "merge", Args: []string{"1"}})
	before := len(task.Events(false))
	for range 5 {
		j.input(task.Files("in"))
	}
	if n := len(task.Events(false)); n != before || j.failed != 0 || j.Gate.Paused {
		t.Fatalf("放着的合并留了痕：流水多了 %d 字节，读取失败 %d，停了 %v", n-before, j.failed, j.Gate.Paused)
	}
	task.Save(task.Dir+"in/b.json", task.Message{Op: "pause"})
	j.input(task.Files("in"))
	var reply string
	if !task.Read(task.Dir+"out/b.json", &reply) || reply != "" || !j.Gate.Paused {
		t.Fatalf("前面放着一个合并，暂停没当场办：%q，停了 %v", reply, j.Gate.Paused)
	}
}
