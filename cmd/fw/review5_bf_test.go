package main

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 核对“停止收尾”那一批查出来的（BF01–BF03）。

// r5Real 摆一件真的 fw 认得的任务，答的函数敲一条命令。rex 是模拟的 rex 那几句 case，空的就是不开 Rex。
func r5Real(t *testing.T, state, rex string) (*runner, func(args ...string) *exec.Cmd) {
	t.Helper()
	fw, err := r5Fw()
	task.Must(err)
	t.Setenv("FW_TASK_ROOT", "")
	t.Setenv("FW_TASK", "")
	t.Setenv("FW_HOST", "none")
	j := newJudge(t)
	if rex != "" {
		t.Setenv("FW_HOST", "rex")
		t.Setenv("FW_REX", task.Home+"/simulator")
		t.Setenv("REX_SERVER", "private-test")
		t.Setenv("REX_BLOCK", "")
		task.Put(os.Getenv("FW_REX"), []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
cd "$FW_HOME" || exit 1
echo "$2 $3" >> actions
case "$2 $3" in
  "ls --json") echo '{"sessions":[{"session_id":"s"}]}' ;;
`+rex+`
  *) echo 开不出 >&2; exit 1 ;;
esac
`), 0o700)
	}
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	task.Config.Dev = task.Client{Door: "codex", Command: []string{"/usr/bin/true"}}
	task.Config.Segments = 1
	task.Save(task.Dir+"spec.json", task.Config)
	j.h = host.FromEnv()
	j.h.Register()
	task.BindInstance("open", "")
	j.h.Save()
	if state != "" {
		task.Put(task.Dir+"state.json", []byte(state), 0o600)
	}
	return j, func(args ...string) *exec.Cmd {
		c := exec.Command(fw, args...)
		c.Env = append(os.Environ(), "FW_TASK_ROOT=")
		return c
	}
}

func r5Until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("等不到：%s", what)
		}
	}
}

// BF01 run.json 只剩半份，裁判还在收信：你按的照样投得进去，它答了什么就是什么。没有正在停的，不许因为这份文件读不出就不投。
func TestBrokenRunRecordDoesNotStopTheLetter(t *testing.T) {
	for _, args := range [][]string{{"resume"}, {"pause"}, {"merge", "1"}, {"ack", "1"}, {"rework", "1"}, {"quota", "back"}, {"reopen", "dev"}} {
		t.Run(args[0], func(t *testing.T) {
			_, fw := r5Real(t, r5StateFile(r5Working), "")
			defer fakeReady("")()
			run, err := os.ReadFile(task.Dir + "run.json")
			task.Must(err)
			task.Put(task.Dir+"run.json", run[:len(run)/2], 0o600)
			got, done, gone := "", make(chan struct{}), make(chan struct{})
			go func() { // 裁判照常收信
				defer close(gone)
				for ; ; time.Sleep(5 * time.Millisecond) {
					select {
					case <-done:
						return
					default:
					}
					for _, p := range task.Files("in") {
						var m task.Message
						if task.Read(p, &m) && got == "" {
							got = m.Op
							task.Reply(p, "")
						}
					}
				}
			}()
			out, err := fw(append([]string{"ctl", args[0], "T1"}, args[1:]...)...).CombinedOutput()
			close(done)
			<-gone
			if got != args[0] || err != nil {
				t.Errorf("裁判收到的是 %q，命令退出 %v：%s", got, err, out)
			}
		})
	}
}

// BF02 停住等人的父进程没了，换了一份好好干着，你又关掉飞轮那一格、马上去找回：里面的程序还没退，Rex 也还能撤销。
// 不许把它当成还停着的，对着关掉的那一格答“好了”；要先让藏着的这一份收尾退掉，再开新的一格。
func TestFindAfterHeldParentWasReplaced(t *testing.T) {
	j, fw := r5Real(t, "", `  "block ls") cat visible ;;`)
	j.record("ctl.pause", facts{ID: "先停着，不开客户端", Message: &task.Message{Op: "pause"}})
	task.Put(task.Home+"/visible", []byte(`{"blocks":[{"block_id":"wheel"}]}`), 0o600)
	j.h.Session, j.h.Blocks["run"] = "s", "wheel"
	j.h.Panes = map[string]host.Pane{"run": {Gen: "r1", Phase: "ready", Block: "wheel"}}
	j.h.Save()
	task.Put(j.h.Panes["run"].Receipt(), []byte(`{"block_ids":["wheel"]}`), 0o600)
	old := proc.RunRecord{Record: proc.Record{PID: 999999, Born: 1}, Gen: "p0", JudgeGen: "j0", Since: 1}
	old.Held.Reason, old.Held.At = "不知道停没停妥："+task.Dir+"state.json", 7
	task.Save(task.Dir+"run.json", old)
	c := fw("run", "T1", "r1")
	c.Env = append(c.Env, "REX_BLOCK=wheel")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	log, err := os.Create(task.Home + "/run.log")
	task.Must(err)
	defer log.Close()
	c.Stdout, c.Stderr = log, log
	task.Must(c.Start())
	exited := make(chan struct{})
	go func() { c.Wait(); close(exited) }()
	defer func() {
		c.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			c.Process.Kill()
			<-exited
		}
	}()
	defer func() {
		if t.Failed() {
			b, _ := os.ReadFile(task.Home + "/run.log")
			t.Logf("飞轮那一格：%s", b)
		}
	}()
	r5Until(t, "裁判在收信", func() bool {
		var r proc.RunRecord
		return task.Read(task.Dir+"run.json", &r) && r.PID == c.Process.Pid && r.Ask().Ready
	})
	task.Put(task.Home+"/visible", []byte(`{"blocks":[]}`), 0o600)
	out, err := fw("ctl", "find", "T1").CombinedOutput()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatalf("飞轮那一格已经关了，找回没让里面那一份退掉，退出 %v：%s", err, out)
	}
}

// BF03 头一条停止看过了开发那一格，还没答话（正关着飞轮那一格，或者在等着删旧副本），这时按的后一条不算“看过了”，照样要说；都答完以后再按，才不提。
func TestStopPressedBeforeTheFirstAnswersStillHears(t *testing.T) {
	const note = "dev 格号未确认"
	for name, copies := range map[string]bool{"正关着飞轮那一格": false, "在等着删旧副本": true} {
		t.Run(name, func(t *testing.T) {
			j, fw := r5Real(t, r5StateFile(r5Stopped), `  "block ls") if test -e gone; then echo '{"blocks":[]}'; else echo '{"blocks":[{"block_id":"wheel"}]}'; fi ;;
  "block close") touch closing; while ! test -e go; do sleep 0.02; done; touch gone ;;`)
			j.h.Session, j.h.Panes = "s", map[string]host.Pane{"dev": {Gen: "d1", Phase: "unknown"}, "run": {Gen: "r1", Phase: "ready", Block: "wheel"}}
			j.h.Save()
			task.Put(j.h.Panes["run"].Receipt(), []byte(`{"block_ids":["wheel"]}`), 0o600)
			task.Save(j.h.Panes["run"].Starting(), proc.Record{PID: 999999, Born: 1})
			press := func() chan string {
				said, c := make(chan string, 1), fw("ctl", "stop", "T1")
				go func() { out, _ := c.CombinedOutput(); said <- string(out) }()
				return said
			}
			var lock *os.File
			if copies {
				lock = proc.MustLock(task.Dir+"run.lock", soon()) // 有它在，删旧副本那一步等着
				task.Put(task.Home+"/go", nil, 0o600)
			}
			first := press()
			r5Until(t, "头一条走到关飞轮那一格", func() bool { _, err := os.Stat(task.Home + "/closing"); return err == nil })
			if copies {
				r5Until(t, "头一条关完了格、存了盘", func() bool { return host.Load().Panes["run"].Block == "" })
			}
			second := press()
			time.Sleep(700 * time.Millisecond) // 让它起来：按下的时刻是它起来的时刻
			select {
			case said := <-first:
				t.Fatalf("没摆成：头一条已经答了：%s", said)
			default:
			}
			if copies {
				lock.Close()
			} else {
				task.Put(task.Home+"/go", nil, 0o600)
			}
			a, b := <-first, <-second
			if !strings.Contains(a, note) || !strings.Contains(b, note) {
				t.Errorf("两条都是在有人答话以前按的，都该说 %s：\n头一条 %s\n后一条 %s", note, a, b)
			}
			if out, _ := fw("ctl", "stop", "T1").CombinedOutput(); strings.Contains(string(out), note) {
				t.Errorf("都答完以后再按，算看过了：%s", out)
			}
		})
	}
}

// BH03 话没送出去的，不能算说过：它写不出去（写了报错，或者一写就被管道收走），后面再按的照样要说。
func TestWordsThatNeverGotOutDoNotCount(t *testing.T) {
	const note = "dev 格号未确认"
	for name, out := range map[string]func() *os.File{
		"写了报错": func() *os.File { f, err := os.Open(os.DevNull); task.Must(err); return f }, // 只读打开的，写不进去
		"没人在听": func() *os.File { r, w, err := os.Pipe(); task.Must(err); r.Close(); return w },
	} {
		t.Run(name, func(t *testing.T) {
			j, fw := r5Real(t, r5StateFile(r5Stopped), `  "block ls") echo '{"blocks":[]}' ;;`)
			j.h.Session, j.h.Panes = "s", map[string]host.Pane{"dev": {Gen: "d1", Phase: "unknown"}}
			j.h.Save()
			c := fw("ctl", "stop", "T1")
			f := out()
			c.Stderr = f
			err := c.Run()
			f.Close()
			if _, ran := err.(*exec.ExitError); err != nil && !ran {
				t.Fatalf("没摆成：%v", err)
			}
			second, _ := fw("ctl", "stop", "T1").CombinedOutput()
			if !strings.Contains(string(second), note) {
				t.Errorf("头一条的话没送出去，再按还该说 %s：%s", note, second)
			}
			if third, _ := fw("ctl", "stop", "T1").CombinedOutput(); strings.Contains(string(third), note) {
				t.Errorf("说出来过了，再按就不提：%s", third)
			}
		})
	}
}
