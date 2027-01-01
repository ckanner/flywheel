package main

import (
	"bytes"
	"encoding/json"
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

// 第 4 段：读不出、查不清不等于没有；说得清原因，也不能碰一下就停。

// s4Judge 是一个不开 Rex、有工作树、信箱已领好的裁判。
func s4Judge(t *testing.T) *runner {
	t.Helper()
	j := newJudge(t)
	t.Setenv("FW_HOST", "none")
	self := task.Self // 查完一轮会去开座位，起的是测试程序自己：除了放行只读命令，什么也不做（internal/leftover 的 asFw）
	t.Cleanup(func() { task.Self = self })
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	j.h = host.FromEnv()
	j.h.Register()
	j.bindMailbox()
	j.record("restart", facts{})
	return j
}

func s4Same(t *testing.T, j *runner) {
	t.Helper()
	if got, want := task.JSON(replay(false).State), task.JSON(j.State); !bytes.Equal(got, want) {
		t.Fatalf("重放出来的现状不一样：\n%s\n原来：\n%s", got, want)
	}
}

// 排在前面的请求坏了，后面的停止照样要办、要答；坏的留着，不能一轮一轮往流水里记。
func TestBadInputDoesNotHideStop(t *testing.T) {
	j := s4Judge(t)
	bad := task.Dir + "in/a.json"
	task.Put(bad, []byte("{"), 0o600)
	j.input(task.Files("in"))
	j.nextRetry = task.Now() + 60000 // 收件一秒看几十遍，读不明的要隔一个轮询再试，不能眨眼就用完三次
	for range 5 {
		j.input(task.Files("in"))
	}
	if j.Gate.Paused {
		t.Errorf("没到再试的时候，就把机会用完停了：%q", j.Problem)
	}
	if !strings.Contains(j.Problem+j.Warning, bad) {
		t.Errorf("坏请求没报出来：%q %q", j.Problem, j.Warning)
	}
	if n := bytes.Count(task.Events(false), []byte("in/a.json")); n > 2 {
		t.Errorf("同一个坏请求看了五遍，流水里记了 %d 笔", n)
	}
	saveIn(task.Dir+"in/b.json", task.Message{Op: "stop"})
	j.input(task.Files("in"))
	var why string
	if !task.Read(task.Dir+"out/b.json", &why) || why != "" || !j.Stopped {
		t.Errorf("前面有个坏请求，停止没办成：答复 %q，停了 %v", why, j.Stopped)
	}
	if _, err := os.Stat(bad); err != nil {
		t.Error("坏请求该留着：", err)
	}
}

// 回执、问题、申诉读不明：不能当没有接着走，也不能当有；头两眼只记下，第三眼还不行才停下来叫人，说清是哪个文件。
func TestUnreadableObservationDoesNotAdvance(t *testing.T) {
	for _, name := range []string{"done/1.json", "question.json", "dispute.json"} {
		t.Run(name, func(t *testing.T) {
			j := s4Judge(t)
			j.record("step", facts{Code: j.snapshot().Code})
			id := task.Num(j.Gate.Letter.ID)
			path := mailDir() + strings.Replace(name, "1", id, 1)
			task.Mk(mailDir() + "done")
			task.Put(path, []byte("{"), 0o600)
			gate := string(task.JSON(j.Gate))
			for n := 1; n < readLimit; n++ {
				j.tick()
				if j.Gate.Paused || !strings.Contains(j.Warning, path) {
					t.Fatalf("第 %d 眼读不明：停了 %v，提醒 %q", n, j.Gate.Paused, j.Warning)
				}
				if now := string(task.JSON(j.Gate)); now != gate {
					t.Fatalf("读不明，裁决却往前走了：\n%s\n%s", gate, now)
				}
				s4Same(t, j)
			}
			j.tick()
			if !j.Gate.Paused || !strings.Contains(j.Problem, path) {
				t.Fatalf("一直读不明，没停下来说清楚：停了 %v，%q", j.Gate.Paused, j.Problem)
			}
			s4Same(t, j)
		})
	}
}

// 头一眼查不清、下一眼好了：提醒要自己消掉，不用人管。
func TestWarningClearsByItself(t *testing.T) {
	j := s4Judge(t)
	path := mailDir() + "question.json"
	task.Put(path, []byte("{"), 0o600)
	j.tick()
	if j.Warning == "" {
		t.Fatal("没摆成要验的样子：没有提醒")
	}
	task.Remove(path)
	j.tick()
	if j.Warning != "" || j.Gate.Paused {
		t.Fatalf("好了以后提醒 %q 还在，停了 %v", j.Warning, j.Gate.Paused)
	}
	s4Same(t, j)
}

// 对话记录是客户端边干边往后写的，裁判正好看到最后一行只写了一半，是常有的事：前面写完的照常认，
// 半行等它写完再看，不算出错。看几眼都是半行也不能停。写完了（有换行）还读不懂的，才是坏了。
func TestHalfWrittenTranscriptLineIsNotAFault(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self()) // 客户端活着
	j.Transcript = task.Dir + "chat"
	whole := `{"type":"start","turn":"t1","prompt":"你帮我看看"}` + "\n"
	task.Put(j.Transcript, []byte(whole+`{"type":"end","tu`), 0o600)
	for range 2 * readLimit {
		j.tick()
	}
	if j.Turn != "t1" {
		t.Errorf("写完的那一行没认：现在的轮是 %q", j.Turn)
	}
	if j.Gate.Paused || j.Warning != "" || j.Problem != "" {
		t.Errorf("最后一行才写了一半，就当成出错：停了 %v，提醒 %q，%q", j.Gate.Paused, j.Warning, j.Problem)
	}
	task.Put(j.Transcript, []byte(whole+`{"type":"end","tu`+"\n"), 0o600)
	for range readLimit {
		j.tick()
	}
	if !strings.Contains(j.Problem, j.Transcript) {
		t.Errorf("一整行读不懂，没报出来：%q", j.Problem)
	}
}

// 钩子的话到的那一眼，正好有个文件读不明：头一回只记下，话留着，下一眼好了照样办；不能一碰就停下来叫人。
func TestOneBadReadDuringHookDoesNotPause(t *testing.T) {
	j := s4Judge(t)
	me := proc.Self()
	me = s10Seat(j, me)
	path := mailDir() + "question.json"
	task.Put(path, []byte("{"), 0o600)
	saveIn(task.Dir+"in/h.json", task.Message{Op: "session", Session: "abc", Path: task.Dir + "chat", Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born})
	j.input(task.Files("in"))
	if j.Gate.Paused {
		t.Errorf("头一回读不明就停了：%q", j.Problem)
	}
	if j.tick(); j.Gate.Paused || j.Warning == "" { // 钩子照收，读不明的那一份这一眼就说
		t.Errorf("读不明，头一回该只提醒一句：停着=%v，提醒 %q", j.Gate.Paused, j.Warning)
	}
	task.Remove(path)
	j.soon()
	j.input(task.Files("in"))
	j.tick()
	if _, err := os.Stat(task.Dir + "in/h.json"); !os.IsNotExist(err) || j.Thread != "abc" || j.Warning != "" || !bytes.Contains(task.Events(false), []byte(`"kind":"hook.session"`)) {
		t.Errorf("文件好了，钩子的话没补办，或者提醒没撤：会话号 %q，提醒 %q，收件 %v", j.Thread, j.Warning, task.Files("in"))
	}
}

// 信箱里那封信读不出（成了目录）：不能盖掉它，停在信箱上说清楚；修好以后按继续接着走。
func TestFlushKeepsUnreadableLetter(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	path := mailDir() + "inbox/" + task.Num(j.Gate.Letter.ID) + ".md"
	task.Must(os.Remove(path))
	task.Must(os.Mkdir(path, 0o700))
	j.publish()
	if !strings.Contains(j.Mailbox, path) {
		t.Fatalf("信读不出，没停在信箱上：%q", j.Mailbox)
	}
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		t.Fatal("读不出的那一份被动过了")
	}
	task.Must(os.Remove(path))
	saveIn(task.Dir+"in/r.json", task.Message{Op: "resume"})
	j.input(task.Files("in"))
	if b, _ := os.ReadFile(path); j.Mailbox != "" || !strings.Contains(string(b), "状态：") {
		t.Fatalf("修好以后按继续，信箱 %q，信 %q", j.Mailbox, b)
	}
}

// 更新私有索引更新到一半被打断（有人按了停止）：半截索引不能接着用。以后看到的版本，要和从头建一份看到的一样。
func TestInterruptedGitDropsIndex(t *testing.T) {
	j := s4Judge(t)
	real, err := exec.LookPath("git")
	task.Must(err)
	file := task.Config.Tree + "/code"
	task.Put(file, []byte("one"), 0o600)
	if j.snapshot().Code == "" {
		t.Fatal("没摆成要验的样子")
	}
	bin := t.TempDir()
	hang := bin + "/hang"
	// 挂住的时候先把索引弄坏一半，像是写到一半被杀
	task.Put(bin+"/git", []byte("#!/bin/sh\ncase \" $* \" in *\" update-index \"*) if test -e "+hang+"; then printf broken > \"$GIT_INDEX_FILE\"; : > "+hang+".seen; exec sleep 30; fi ;; esac\nexec "+real+" \"$@\"\n"), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	task.Put(hang, nil, 0o600)
	task.Put(file, []byte("two!"), 0o600)
	stop := task.Dir + "in/s.json"
	pressed := make(chan time.Time, 1)
	go func() { // 真的写到一半、挂住了，才按停止
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(hang + ".seen"); err == nil {
				pressed <- time.Now()
				task.Save(stop, task.Message{Op: "stop"})
				return
			}
		}
	}()
	if t1 := j.snapshot(); t1.Code != "" {
		t.Fatalf("git 没做完，却给了版本 %s", t1.Code)
	}
	select {
	case start := <-pressed:
		if took := time.Since(start); took > 2*time.Second {
			t.Fatalf("有人按停止，挂住的 git %s 才放手", took)
		}
	default:
		t.Fatal("没摆成要验的样子：没挂在更新索引上就回来了")
	}
	if j.Gate.Paused || j.Warning != "" {
		t.Fatalf("是人打断的，不该算出错：%v %q", j.Gate.Paused, j.Warning)
	}
	task.Remove(hang)
	task.Remove(stop)
	task.Put(file, []byte("three"), 0o600)
	var fresh task.Cache
	if got, want := j.snapshot(), fresh.Tree(); got != want || got.Code == "" {
		t.Fatalf("打断以后接着用了半截索引：%+v，从头建的是 %+v", got, want)
	}
}

// 两份读不明的收件，修好一份：只撤掉它自己的提醒，另一份的还在。两份都连着读坏才停，继续以后重新数。
func TestReadFailuresCountedPerSource(t *testing.T) {
	j := s4Judge(t)
	a, b := task.Dir+"in/a.json", task.Dir+"in/b.json"
	task.Put(a, []byte("{"), 0o600)
	task.Put(b, []byte("{"), 0o600)
	look := func() { j.soon(); j.input(task.Files("in")) }
	look()
	if !strings.Contains(j.Warning, a) || !strings.Contains(j.Warning, b) || j.Gate.Paused {
		t.Fatalf("头一回：停了 %v，提醒 %q", j.Gate.Paused, j.Warning)
	}
	task.Save(a, task.Message{Op: "pause"})
	look()
	if strings.Contains(j.Warning, a) || !strings.Contains(j.Warning, b) || j.Problem != "" {
		t.Fatalf("修好一份以后：提醒 %q，%q", j.Warning, j.Problem)
	}
	s4Same(t, j)
	look()
	if !strings.Contains(j.Problem, b) {
		t.Fatalf("另一份连着三次读不明，没停下来说：%q", j.Problem)
	}
	saveIn(task.Dir+"in/r.json", task.Message{Op: "resume"})
	look()
	if j.Problem != "" || j.Gate.Paused {
		t.Fatalf("按了继续，头一回又读不明就停了：%q", j.Problem)
	}
	for range readLimit { // 按继续的那一回，坏的排在前面，是在重新数之前读的
		if j.Problem != "" {
			t.Fatalf("继续以后没重新给够三次：%q", j.Problem)
		}
		look()
	}
	if n := bytes.Count(task.Events(false), []byte(`"kind":"unreadable"`)); j.Problem == "" || n != 2 {
		t.Fatalf("继续以后再连着三次：%q，一共停了 %d 回", j.Problem, n)
	}
}

// git、rex 超时只算这一眼查不清：连着两次、好了一次、再连着三次，到最后第三次才停，
// 说清是哪条命令、几次、多久。超时期间不拿旧版本凑数，不把格子当成关了。
func TestTimeoutStreakResets(t *testing.T) {
	for _, which := range []string{"git", "rex"} {
		t.Run(which, func(t *testing.T) {
			var j *runner
			hang := t.TempDir() + "/hang"
			look := func() {}
			if which == "git" {
				j = s4Judge(t)
				real, err := exec.LookPath("git")
				task.Must(err)
				bin := t.TempDir()
				task.Put(bin+"/git", []byte("#!/bin/sh\ntest -e "+hang+" && exec sleep 30\nexec "+real+" \"$@\"\n"), 0o700)
				t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
				look = func() {
					if code := j.snapshot().Code; (code != "") != (task.Try(func() { _, err := os.Stat(hang); task.Check(err) }) != nil) {
						t.Errorf("git 挂着没有，和给没给版本对不上：%q", code)
					}
				}
			} else {
				j = rexFixture(t, "split")
				task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
				j.h.Blocks = map[string]string{"dev": "editor"}
				j.Gate.Done = true // 只查窗格，不开客户端
				sim := os.Getenv("FW_REX")
				b, _ := os.ReadFile(sim)
				task.Put(sim, append([]byte("#!/bin/sh\ntest -e "+hang+" && exec sleep 30\n"), b...), 0o700)
				look = j.tick
			}
			git, rex := task.Config.MS.Git, task.Config.MS.Rex
			t.Cleanup(func() { task.Config.MS.Git, task.Config.MS.Rex = git, rex })
			task.Config.MS.Git, task.Config.MS.Rex = 250, 250
			if which == "git" {
				task.Config.MS.Git = 400 // 真的 git 也要在这以内跑完
			}
			for i, stuck := range []bool{true, true, false, true, true, true} {
				if stuck {
					task.Put(hang, nil, 0o600)
				} else {
					task.Config.MS.Git, task.Config.MS.Rex = 5000, 5000
					task.Remove(hang)
				}
				look()
				task.Config.MS.Git, task.Config.MS.Rex = 400, 250
				if last := i == 5; j.Problem != "" != last || !stuck && j.Warning != "" || stuck && j.Warning == "" && !last {
					t.Fatalf("第 %d 眼（挂着 %v）：%q，提醒 %q", i+1, stuck, j.Problem, j.Warning)
				}
				if len(j.Held) != 0 && i < 5 {
					t.Fatalf("第 %d 眼查不清，当成关了：%v", i+1, j.Held)
				}
			}
			for _, want := range []string{which, "3 次", "ms"} {
				if !strings.Contains(strings.ToLower(j.Problem), want) {
					t.Errorf("停下来没说清 %q：%s", want, j.Problem)
				}
			}
			if _, err := os.Stat(task.Home + "/actions"); !os.IsNotExist(err) {
				t.Error("查不清的时候开关了格子")
			}
		})
	}
}

// 同一封信排队敲门连着没成：每一次都要留下原因，哪怕现状没有别的变化、原因和上次一样（第五轮中途评审 Q06）。
func TestEveryQueueFailureIsRecorded(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	why := []string{"排队命令退出 1", "排队命令退出 1", "排不上：对方在忙"}
	for _, w := range why {
		j.record("missing", facts{Problem: w})
	}
	var got []string
	for line := range strings.Lines(string(task.Events(false))) {
		var e event
		if json.Unmarshal([]byte(line), &e) == nil && e.Kind == "missing" {
			got = append(got, e.Data.Problem)
		}
	}
	if !slices.Equal(got, why) {
		t.Errorf("三次没成，流水里该有三条原因 %q，实际 %q", why, got)
	}
	s4Same(t, j)
}
