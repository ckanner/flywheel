package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 会话程序第二段的程序评审（BP01 到 BP06、BP16）。现场多半是评审摆的，断言改成了“该怎样”。

// bpOpen t1 正干着：开始的钩子到了，那一行也读过了。
func bpOpen(t *testing.T) *runner {
	t.Helper()
	j := v5Seated(t)
	v6Short(t)
	v5Looks(j, 1)
	v6Post(j, task.Message{Op: "start", Session: "s1", Turn: "t1", Prompt: hook.Note(j.Gate.Letter)}, j.Transcript, 5, true)
	v6Line(t, j.Transcript, `{"type":"start","turn":"t1","prompt":"x"}`)
	if v5Looks(j, 1); j.Turn != "t1" || j.Session != "busy" {
		t.Fatalf("没摆成要验的样子：t1 该正干着，%s", v5Show(j))
	}
	return j
}

// 读到的行和读到哪儿是一件事：在这一眼记下的随便哪两笔之间被杀，重起以后都要和没被杀过走到同一处。
// 位置先记下、行后记下的，断在中间那几行就再也读不到，会话一直在忙，不敲门、不收合并。
func TestLinesAndTheirPlaceSurviveACrashTogether(t *testing.T) {
	for what, c := range map[string]struct {
		lines []string
		turn  string // 该停在哪一轮上，空的就是闲下来
	}{
		"按 Esc 停下": {[]string{`{"type":"end","turn":"t1","how":"interrupted"}`}, ""},
		"停下，另开一轮":  {[]string{`{"type":"end","turn":"t1","how":"done"}`, `{"type":"start","turn":"t2","prompt":"忙时说的那一句"}`}, "t2"},
		"另一轮也停了": {[]string{`{"type":"end","turn":"t1","how":"done"}`, `{"type":"start","turn":"t2","prompt":"忙时说的那一句"}`,
			`{"type":"end","turn":"t2","how":"done"}`}, ""},
	} {
		t.Run(what, func(t *testing.T) {
			j := bpOpen(t)
			before := bytes.Count(task.Events(false), []byte("\n"))
			for _, l := range c.lines {
				v6Line(t, j.Transcript, l)
			}
			j.look("对话记录", func() { j.transcript(j.currentView()) })
			all := bytes.SplitAfter(task.Events(false), []byte("\n"))
			all = all[:len(all)-1]
			if len(all) <= before {
				t.Fatal("没摆成要验的样子：读到了行，流水里一笔没记")
			}
			settled := func(j *runner) bool { return j.Turn == c.turn && (c.turn != "" || j.Session == "idle") }
			for n := before; n <= len(all); n++ {
				task.Must(os.WriteFile(task.Dir+"events.jsonl", bytes.Join(all[:n], nil), 0o600))
				next := r5Next(j)
				next.record("restart", facts{})
				if !v6Until(next, func() bool { return settled(next) }) {
					var last event
					task.Must(json.Unmarshal(all[n-1], &last))
					t.Errorf("记下 %d 笔里的 %d 笔以后被杀（最后一笔 %s），重起三秒还没走到该到的地方：%s，读到 %d，文件 %d 字节",
						len(all)-before, n-before, last.Kind, v5Show(next), next.Chats[next.Transcript].Offset, r7Size(next.Transcript))
				}
			}
		})
	}
}

// 读到了行，要用的别的东西这一眼拿不到（git 错一次、问题写了一半）：这几行留到下一眼再读，不能当成读过了。
func TestLinesAreReadAgainWhenTheLookFails(t *testing.T) {
	t.Run("git 错一次", func(t *testing.T) {
		j := bpOpen(t)
		bin, real := t.TempDir(), must1(exec.LookPath("git"))
		task.Put(bin+"/git", []byte(fmt.Sprintf("#!/bin/sh\nif [ -e '%[1]s/fail' ]; then rm '%[1]s/fail'; echo 临时出错 >&2; exit 128; fi\nexec '%[2]s' \"$@\"\n", bin, real)), 0o700)
		t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
		v6Line(t, j.Transcript, `{"type":"end","turn":"t1","how":"done"}`)
		v6Line(t, j.Transcript, `{"type":"start","turn":"t2","prompt":"忙时说的那一句"}`)
		task.Put(bin+"/fail", nil, 0o600)
		v5Looks(j, 1)
		if _, err := os.Stat(bin + "/fail"); !os.IsNotExist(err) {
			t.Fatal("没摆成要验的样子：这一眼没叫 git")
		}
		if !v6Until(j, func() bool { return j.Turn == "t2" }) {
			t.Errorf("t2 正干着，看不见它：%s，读到 %d，文件 %d 字节", v5Show(j), j.Chats[j.Transcript].Offset, r7Size(j.Transcript))
		}
		v6Line(t, j.Transcript, `{"type":"end","turn":"t2","how":"done"}`)
		if !v6Until(j, func() bool { return j.Session == "idle" }) {
			t.Errorf("t2 写了结束，还不闲：%s", v5Show(j))
		}
	})
	t.Run("问题写了一半", func(t *testing.T) {
		j := bpOpen(t)
		path := mailDir() + "question.json"
		task.Put(path, []byte(`{"id":"q1","contr`), 0o600)
		v6Post(j, task.Message{Op: "stop", Session: "s1", Turn: "t1"}, j.Transcript, 50, false)
		v6Line(t, j.Transcript, `{"type":"end","turn":"t1","how":"done"}`)
		v6Line(t, j.Transcript, `{"type":"start","turn":"t2","prompt":"忙时说的那一句"}`)
		v5Looks(j, 1)
		task.Must(os.Remove(path))
		if !v6Until(j, func() bool { return j.Turn == "t2" && j.Session == "busy" }) {
			t.Errorf("t2 正干着，看不见它：%s，读到 %d，文件 %d 字节，警告 %q", v5Show(j), j.Chats[j.Transcript].Offset, r7Size(j.Transcript), j.Warning)
		}
	})
}

// 攒着办和当场办，走到的是同一处：钩子前头读过的行不能读第二遍，已经过去的一轮不能又记回最后一道关。
func TestABatchReadsEachLineOnce(t *testing.T) {
	const t1, t2, end2 = `{"type":"start","turn":"t1","prompt":"一"}`, `{"type":"start","turn":"t2","prompt":"二"}`, `{"type":"end","turn":"t2","how":"done"}`
	const pathByStop = "停下的钩子带来另一份记录"
	type step struct {
		line, other string // 先写进现在这份、另一份记录的一行
		m           task.Message
	}
	start := func(turn string) task.Message { return task.Message{Op: "start", Turn: turn, Prompt: "x"} }
	for what, steps := range map[string][]step{
		// 前一轮出错死了：没来停下，也没写结束。
		"同一份记录": {{m: task.Message{Op: "session"}}, {m: start("t1")}, {line: t1, m: start("t2")}, {line: t2, m: task.Message{Op: "stop", Turn: "t2"}}, {line: end2}},
		pathByStop: {{m: task.Message{Op: "session"}}, {m: start("t0")}, {line: `{"type":"start","turn":"t0","prompt":"零"}`, m: task.Message{Op: "stop", Turn: "t0"}},
			{other: t1 + "\n" + t2, m: task.Message{Op: "stop", Turn: "t2"}}, {other: end2}},
		"清空，换了会话": {{m: task.Message{Op: "session"}}, {other: t1, m: task.Message{Op: "session", Session: "s2", Source: "clear"}},
			{m: task.Message{Op: "start", Session: "s2", Turn: "t2", Prompt: "x"}}, {other: t2, m: task.Message{Op: "stop", Session: "s2", Turn: "t2"}}, {other: end2}},
	} {
		for _, batch := range []bool{false, true} {
			t.Run(what+map[bool]string{false: "/一条一条收", true: "/攒成一批收"}[batch], func(t *testing.T) {
				j := t3Page(t)
				v6Short(t)
				chat, other := j.Transcript, task.Dir+"chat2"
				look := func() { j.soon(); j.input(task.Files("in")); j.tick() }
				moved := false
				for i, s := range steps {
					if s.line != "" {
						v6Line(t, chat, s.line)
					}
					if s.other != "" {
						v6Line(t, other, s.other)
						moved = true
					}
					if m := s.m; m.Op != "" {
						me := proc.Self()
						m.Launch, m.SeatGen, m.PID, m.Path = 1, s10Gen, me.PID, chat
						if moved {
							m.Path = other
						}
						if m.Session == "" {
							m.Session = "s"
						}
						m.HookPID, m.HookBorn = 99999999, me.Born+int64(i)+1 // 都等满走了
						saveIn(task.Dir+"in/"+task.Num(i)+".json", bornAt(m, stampNow()))
					}
					if !batch {
						look()
					}
				}
				for range 3 {
					look()
				}
				if len(task.Files("in")) != 0 {
					t.Fatalf("没摆成要验的样子：收件里还剩 %v", task.Files("in"))
				}
				bpPlaces(t)
				if what == pathByStop {
					return // 关里先记停下、后读另一份里早写着的行，前一轮还开着，会问你一次：模型就是这个次序
				}
				if !v6Until(j, func() bool { return j.Session == "idle" }) || !t3Merge(j) {
					t.Errorf("两轮都过去了，该收合并：%s，关里开着 %v，要问的 %v", v5Show(j), lastAsks(&j.LastGate), j.HookAsked)
				}
			})
		}
	}
}

// bpPlaces 逐笔重放：办完一条钩子，它来的时候记录已经有多长，就该已经读到那么长。
func bpPlaces(t *testing.T) {
	t.Helper()
	b := task.Events(false)
	for i, e := range splitEvents(b) {
		m := e.Data.Message
		if m == nil || m.ChatSize == nil || !strings.HasPrefix(e.Kind, "hook.") {
			continue
		}
		part := bytes.Join(bytes.SplitAfter(b, []byte("\n"))[:i+1], nil)
		task.Must(os.WriteFile(task.Dir+"events.jsonl", part, 0o600))
		s := replay(false)
		if path := task.ChatPath(m.Path); s.herePath() == path && s.Chats[path].Offset < *m.ChatSize {
			t.Errorf("第 %d 笔 %s（%s）办完，只记着读到 %d，它来的时候已经有 %d：前头读过的行还要再读一遍", e.Seq, e.Kind, m.Turn, s.Chats[path].Offset, *m.ChatSize)
		}
	}
	task.Must(os.WriteFile(task.Dir+"events.jsonl", b, 0o600))
}

// 停着、有读不明的、会话在忙，合并都当场答“暂不可用”；不能闷着不答，等按了继续自己合并。
func TestMergeIsAnsweredAtOnceWhileStopped(t *testing.T) {
	bad := func(t *testing.T, j *runner) { v6Line(t, j.Transcript, "坏的一行") }
	for what, stop := range map[string]func(t *testing.T, j *runner){
		"有一行读不懂，停着": func(t *testing.T, j *runner) {
			bad(t, j)
			r7Until(j, func() bool { return slices.Contains(j.Held, "read") })
		},
		"你按了暂停，又有一行读不懂": func(t *testing.T, j *runner) {
			t3Ask(t, j, "pause")
			bad(t, j)
			v5Looks(j, 1)
		},
		"正在忙，又有一行读不懂": func(t *testing.T, j *runner) {
			v6Post(j, task.Message{Op: "start", Session: "s", Turn: "t5", Prompt: "聊一句"}, j.Transcript, 5, true)
			bad(t, j)
			v5Looks(j, 1)
		},
	} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			if stop(t, j); j.issues["对话记录"].count == 0 || len(j.Held) == 0 && j.Session == "idle" {
				t.Fatalf("没摆成要验的样子：%s，警告 %q", v5Show(j), j.Warning)
			}
			saveIn(task.Dir+"in/m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
			j.soon()
			j.input(task.Files("in"))
			b, _ := os.ReadFile(task.Dir + "out/m.json")
			if !strings.Contains(string(b), "交付页暂不可用") {
				t.Errorf("该当场答暂不可用，答的是 %q，在等 %q", b, j.requestWait)
			}
			saveIn(task.Dir+"in/r.json", task.Message{Op: "resume"})
			if v5Looks(j, 5); j.Gate.Done {
				t.Error("按了继续，早先那个合并自己办成了")
			}
		})
	}
}

// bpJudge 起裁判真的主循环，返回等现状变成那样的办法。停下来以后它不再走 tick，自己一眼一眼推的测试看不出这个。
func bpJudge(t *testing.T, j *runner) (s *published, until func(what string, done func() bool)) {
	t.Helper()
	s10Seat(j, r7Client(t))
	ended := make(chan error, 1)
	go func() {
		status := &proc.Judge{Record: proc.Self(), Gen: "j1"}
		stop := status.Listen()
		err := task.Try(func() { judge(os.Getppid(), status) })
		stop() // 旁听的那条也停好了，才算退：下一格要改它读的那几个变量
		ended <- err
	}()
	t.Cleanup(func() {
		saveIn(task.Dir+"in/retire.json", task.Message{Op: "retire", Sender: proc.Self(), JudgeGen: "j1"})
		select {
		case <-ended:
		case <-time.After(time.Minute):
			t.Error("请它退场，裁判一分钟还没退")
		}
	})
	s = &published{State: &task.State{}}
	return s, func(what string, done func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			*s = published{State: &task.State{}}
			if task.ReadJSON(task.Dir+"state.json", s) == nil && s.Gate != nil && done() {
				return
			}
			select {
			case err := <-ended:
				ended <- err
				t.Fatalf("等“%s”，裁判先退了：%v", what, err)
			default:
			}
			if time.Now().After(end) {
				t.Fatalf("二十秒等不到“%s”：停着 %v，%q，警告 %q，等 %+v，坏文件 %v", what, s.Held, s.Problem, s.Warning, s.Gate.Wait, s.BadFiles)
			}
		}
	}
}

// bpTaken 现状里看得出这一份正在办：题摆给你了，或者申诉收下了。
func bpTaken(s *published, kind, text string) bool {
	if kind == "question" {
		return s.Gate.Wait != nil && s.Gate.Wait.Kind == "question" && s.Question.Question == text
	}
	return s.Dispute.Evidence == text
}

// 交付页摆着又在忙：现状里也带“看不出这一轮结束没有”那一句，不只画在飞轮那一格；闲下来就去掉。那一格里也只说一遍。
func TestStateSaysWhyThePageCannotBeUsed(t *testing.T) {
	const say = "看不出这一轮结束没有，在开发那一格再说一句，或者在那一格里换个新会话"
	j := t3Page(t)
	v6Short(t)
	screen := ""
	j.display = func(page string) { screen = page }
	state := func() string {
		b, err := os.ReadFile(task.Dir + "state.json")
		task.Must(err)
		return string(b)
	}
	v6Post(j, task.Message{Op: "start", Session: "s", Turn: "t5", Prompt: "聊一句"}, j.Transcript, 5, true)
	if v5Looks(j, 2); j.Session == "idle" || j.Gate.Wait == nil || j.Gate.Wait.Kind != "deliver" {
		t.Fatalf("没摆成要验的样子：%s", v5Show(j))
	}
	if !strings.Contains(state(), say) {
		t.Errorf("现状里没有这一句，看不出合并为什么不收：%q，警告 %q", j.Line, j.Warning)
	}
	if n := strings.Count(screen, "看不出这一轮结束没有"); n != 1 {
		t.Errorf("飞轮那一格该说一遍，说了 %d 遍：\n%s", n, screen)
	}
	v6Post(j, task.Message{Op: "stop", Session: "s", Turn: "t5"}, j.Transcript, 50, false)
	if !v6Until(j, func() bool { return j.Session == "idle" }) {
		t.Fatalf("没摆成要验的样子：停了还不闲，%s", v5Show(j))
	}
	if strings.Contains(state(), say) || strings.Contains(screen, say) {
		t.Errorf("闲下来了还在说：%q\n%s", j.Warning, screen)
	}
}

// 记录一时变短、没了（客户端正在重写），偏偏这时来了一条钩子：照样看三眼。头一眼只提醒；原来那份回来了，那条钩子照办、自己接着走。
// 三眼都这样才停，说出是哪个文件、原来读到哪儿。
func TestHookDuringARewriteLooksThreeTimes(t *testing.T) {
	for _, gone := range []bool{false, true} {
		for _, back := range []bool{true, false} {
			t.Run(map[bool]string{false: "短了", true: "没了"}[gone]+map[bool]string{true: "，马上回来了", false: "，一直这样"}[back], func(t *testing.T) {
				j := v5Seated(t)
				v6Line(t, j.Transcript, `{"type":"say","text":"一行"}`)
				v5Looks(j, 1)
				at := j.Chats[j.Transcript].Offset
				was, err := os.ReadFile(j.Transcript)
				task.Must(err)
				if at != int64(len(was)) {
					t.Fatalf("没摆成要验的样子：读到 %d，文件 %d", at, len(was))
				}
				if gone {
					task.Must(os.Remove(j.Transcript))
				} else {
					task.Must(os.WriteFile(j.Transcript, nil, 0o600))
				}
				v6Post(j, task.Message{Op: "start", Session: "s1", Turn: "t1", Prompt: hook.Note(j.Gate.Letter)}, j.Transcript, 5, true)
				if len(j.Held) != 0 || j.Gate.Paused || j.Stuck || j.Problem != "" {
					t.Errorf("头一眼就停了：%s，警告 %q", v5Show(j), j.Warning)
				}
				if !back {
					if !r7Until(j, func() bool { j.input(task.Files("in")); return slices.Contains(j.Held, "read") }) {
						t.Fatalf("一直这样，该停下来：%s", v5Show(j))
					}
					if say := strings.ReplaceAll(j.Problem, j.Transcript, "它"); !strings.Contains(say, "它") || !strings.Contains(say, task.Num(int(at))) {
						t.Errorf("该说出是哪个文件、原来读到 %d：%q", at, j.Problem)
					}
					return
				}
				task.Must(os.WriteFile(j.Transcript, was, 0o600))
				if !v6Until(j, func() bool { return j.Turn == "t1" && j.Session == "busy" && len(task.Files("in")) == 0 }) || len(j.Held) != 0 || j.Gate.Paused || j.Problem != "" {
					t.Errorf("原来那份回来了，该接着走、认下 t1：%s，收件里剩 %d 条", v5Show(j), len(task.Files("in")))
				}
				if all := j.Warning + j.HookProblem; strings.Contains(all, "换过内容") || strings.Contains(all, j.Transcript) {
					t.Errorf("还是原来那份，不该再提：%q", all)
				}
			})
		}
	}
}

// 两样都没收完，按的继续夹在中间：后停的那一样你按的时候还没有，它还停着，为什么停着也要还在。
func TestAKeyBetweenTwoStopsKeepsTheReason(t *testing.T) {
	for _, order := range [][2]string{{"jobs", "seat"}, {"seat", "jobs"}} {
		t.Run(order[1]+" 后停", func(t *testing.T) {
			j := s4Judge(t)
			j.report(order[0], os.ErrPermission)
			time.Sleep(time.Millisecond)
			at := stampNow()
			time.Sleep(time.Millisecond)
			j.report(order[1], os.ErrExist)
			why := j.Problem
			if !slices.Contains(j.Held, order[0]) || !slices.Contains(j.Held, order[1]) || why == "" {
				t.Fatalf("没摆成要验的样子：%s", v5Show(j))
			}
			task.Save(task.Dir+"in/k.json", bornAt(task.Message{Op: "resume"}, at))
			j.soon()
			j.input(task.Files("in"))
			if !slices.Contains(j.Held, order[1]) || !j.Gate.Paused || j.Problem != why || !j.Cleanup {
				t.Errorf("%s 该还停着，原因也还在：%s，还没收完=%v，原来 %q", order[1], v5Show(j), j.Cleanup, why)
			}
			task.Save(task.Dir+"in/k2.json", bornAt(task.Message{Op: "resume"}, stampNow()))
			j.soon()
			j.input(task.Files("in"))
			if len(j.Held) != 0 || j.Problem != "" || j.Cleanup {
				t.Errorf("都看过了又按一次，该放开：%s", v5Show(j))
			}
		})
	}
}
