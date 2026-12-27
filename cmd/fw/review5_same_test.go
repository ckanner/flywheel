package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则七：读到哪、读的是不是同一份，要认得出（第五轮评审 G-F08、G-F11）。

// r7Until 一眼一眼看，看到要等的为止。每两眼隔多久由程序定，这里只管最后等不等得到。
func r7Until(j *runner, done func() bool) bool {
	for end := time.Now().Add(20 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
		j.soon()
		j.tick()
	}
	return true
}

// 读过的对话记录换了内容、短了，或者没了：停下来，说得出是哪个文件、原来读到哪儿。怎么都走得出去：
// 没到停下来原来那份就回来了，自己接着走；停了再回来，按了继续也不重读；换成的就是新的，按了继续照换会话办：里面早写着的都是历史，
// 从那一刻的末尾接着读，没写结束的一轮不算在忙，早写着的坏行也不为它停。没了的不要了，以后再出现从头读。
// 原来那份里有一行坏的、你按过跳过：还是原来那份，不再为它停；换了的，跳过的决定作废，后来又写出一模一样的一行，照样要停。
func TestReplacedTranscriptHasWayOut(t *testing.T) {
	bad := "坏的一行\n"
	old := `{"type":"start","turn":"t1","prompt":"你帮我看看"}` + "\n" + `{"type":"end","turn":"t1","how":"done"}` + "\n" + bad
	next := `{"type":"say","text":"x"}` + "\n" + `{"type":"start","turn":"t2","prompt":"` + strings.Repeat("新", len(old)) + `"}` + "\n" + bad // 比读到的长
	read := func(j *runner) bool { return slices.Contains(j.Held, "read") }
	resume := func(j *runner) {
		saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "resume"})
		j.soon()
		j.input(task.Files("in"))
	}
	for _, what := range []string{"换了内容", "短了", "没了"} {
		for _, out := range []string{"原来那份马上回来了", "停了以后原来那份回来了，按继续", "按继续"} {
			t.Run(what+"，"+out, func(t *testing.T) {
				j := s4Judge(t)
				j.record("step", facts{Code: j.snapshot().Code})
				s10Seat(j, proc.Self())
				j.Transcript = task.Dir + "chat"
				task.Put(j.Transcript, []byte(old), 0o600)
				if !r7Until(j, func() bool { return read(j) }) {
					t.Fatal("没摆成要验的样子：坏的一行没停下来")
				}
				resume(j) // 看过了，跳过它
				if !r7Until(j, func() bool { return j.Chats[j.Transcript].Offset == int64(len(old)) }) || len(j.Held) != 0 {
					t.Fatalf("没摆成要验的样子：%v %+v", j.Held, j.Chats)
				}
				says := func() string { return j.Problem + "\n" + j.Warning }
				if r7Until(j, func() bool { return !strings.Contains(says(), j.Transcript) }); strings.Contains(says(), j.Transcript) {
					t.Fatalf("没摆成要验的样子：跳过了还在说它：%q", says())
				}
				switch what {
				case "没了":
					task.Must(os.Remove(j.Transcript))
				case "短了":
					task.Must(os.WriteFile(j.Transcript, []byte(`{"type":"start","turn":"t9","prompt":"早先的"}`+"\n"), 0o600)) // 里面有一轮没写结束
				default:
					task.Put(j.Transcript, []byte(next), 0o600)
				}
				if out == "原来那份马上回来了" {
					j.soon()
					j.tick() // 头一眼只提醒：写成了要你处理的事（Problem），主循环就再也不看下一眼，原来那份回来也没人知道
					if j.Problem != "" || len(j.Held) != 0 || j.Gate.Paused {
						t.Fatalf("才看了一眼就停下来了：%s", v5Show(j))
					}
				} else {
					looks, early := -1, ""
					if !r7Until(j, func() bool {
						stopped := read(j) && j.Gate.Paused
						if looks++; !stopped && j.Problem != "" {
							early = j.Problem
						}
						return stopped
					}) {
						t.Fatalf("没停下来：停着 %v，%q", j.Held, says())
					}
					if looks < readLimit || early != "" {
						t.Errorf("要连着看三眼才下结论，这里看了 %d 眼就停了，没停之前已经写成要你处理的事：%q", looks, early)
					}
				}
				s := says()
				if place := strings.ReplaceAll(s, j.Transcript, ""); place == s || !strings.Contains(place, task.Num(len(old))) && !strings.Contains(place, "3 行") || j.Chats[j.Transcript].Offset != int64(len(old)) {
					t.Fatalf("没说清楚是哪个文件、原来读到哪儿（%d，第 3 行）：%q %+v", len(old), s, j.Chats)
				}
				if out != "按继续" {
					task.Put(j.Transcript, []byte(old), 0o600)
				}
				before := len(task.Events(false))
				if out != "原来那份马上回来了" {
					resume(j)
				}
				if log := string(task.Events(false)[before:]); out == "按继续" && !strings.Contains(log, "chat") {
					t.Errorf("放弃了原来那份，流水里没记一笔：%s", log)
				}
				if !r7Until(j, func() bool { return !strings.Contains(says(), j.Transcript) }) || j.Gate.Paused || read(j) {
					t.Fatalf("还停着：%v %q", j.Held, says())
				}
				if out == "按继续" {
					had := r7Size(j.Transcript) // 按继续那一刻的末尾；没了的是 0
					for range 2 * readLimit {
						j.soon()
						j.tick()
					}
					// 第一轮早写了结束，手上还在等它的宽限（grace）也对；不许忙，也不许从里面认出别的一轮来
					if j.Session == "busy" || j.Turn != "" && j.Turn != "t1" || len(j.Held) != 0 || strings.Contains(says(), j.Transcript) || j.Chats[j.Transcript].Offset != had {
						t.Fatalf("早写着的都是历史，该从末尾 %d 接着读，不忙、不停：%s %q %v %q %+v", had, j.Session, j.Turn, j.Held, says(), j.Chats)
					}
					// 客户端接着写：开了一轮，再一行坏的。短了、没了的，坏的正好又是第三行，和当初跳过的那一行一字不差
					more := `{"type":"start","turn":"t3","prompt":"接着问"}`
					if what == "没了" {
						more = `{"type":"say","text":"x"}` + "\n" + more
					}
					v6Line(t, j.Transcript, more)
					if !r7Until(j, func() bool { return j.Turn == "t3" && j.Session == "busy" }) || len(j.Held) != 0 {
						t.Errorf("后来写的要读得到，该认出那一轮在忙：%s %q %v，%q", j.Session, j.Turn, j.Held, says())
					}
					v6Line(t, j.Transcript, strings.TrimSuffix(bad, "\n"))
					if !r7Until(j, func() bool { return read(j) }) {
						t.Error("先前跳过那一行的决定该作废，后来又写出坏行，却没停")
					}
				} else {
					for range 2 * readLimit {
						j.soon()
						j.tick()
					}
					if j.Session == "busy" || j.Chats[j.Transcript].Offset != int64(len(old)) || len(j.Held) != 0 || strings.Contains(says(), j.Transcript) {
						t.Errorf("还是原来那份，不该重读，也不该再为跳过的那一行停：%s %v %q %+v", j.Session, j.Held, says(), j.Chats)
					}
				}
				s4Same(t, j)
			})
		}
	}
}

func r7Size(path string) int64 {
	i, err := os.Stat(path)
	if os.IsNotExist(err) {
		return 0
	}
	task.Must(err)
	return i.Size()
}

// r7Swap 把正读着的记录整份换掉，看到停下来为止。
func r7Swap(t *testing.T, j *runner, text string) {
	t.Helper()
	was := j.Chats[j.Transcript]
	task.Put(j.Transcript, []byte(text), 0o600)
	if !r7Until(j, func() bool { return slices.Contains(j.Held, "read") }) || t3Merge(j) {
		t.Fatalf("读过的一段换了内容，该停下来、不收合并：合并收下了=%v，%s", j.Gate.Done, v5Show(j))
	}
	if j.Chats[j.Transcript].Offset != was.Offset { // 停是停了，停的是别的：没认出换过，接着往下读，读到了半行
		t.Fatalf("换了内容还接着往下读：原来读到 %d，现在 %d：%s", was.Offset, j.Chats[j.Transcript].Offset, v5Show(j))
	}
	if place := strings.ReplaceAll(j.Problem, j.Transcript, ""); !strings.Contains(place, task.Num(int(was.Offset))) && !strings.Contains(place, task.Num(was.Line)+" 行") {
		t.Fatalf("该说原来读到哪儿（%d，第 %d 行），停的是别的：%s", was.Offset, was.Line, v5Show(j))
	}
}

// 按继续以后还对不上：换成的那份里写着的都是历史。手上开着的那一轮照旧算在忙，不管它的开始有没有钩子报过：
// 只从记录里看见的、钩子还等着的、等满走了还没着落的都算。它后来写的结束读得到。手上没有的，不从里面认出一轮来。
// 开着的那一轮停没停已经看不出来（按 Esc 停下的，结束只写在换掉的那份里）：现状里提醒你去那一格再说一句，这一轮结掉就去掉。
func TestAbandonedTranscriptKeepsTheTurnInHand(t *testing.T) {
	start := func(turn string) string { return `{"type":"start","turn":"` + turn + `","prompt":"聊一句"}` + "\n" }
	hear := func(op, turn string, born int64, alive bool) func(*testing.T, *runner) {
		return func(_ *testing.T, j *runner) {
			m := task.Message{Op: op, Session: "s", Turn: turn, Prompt: "聊一句"}
			// 迟到的原始钩子出生在这一行之前。写完行以后才出生的是又来了一句，另测。
			if op == "start" && !alive && j.TurnAt != nil {
				n := j.TurnAt.Offset
				m.ChatSize = &n
			}
			v6Post(j, m, j.Transcript, born, alive)
		}
	}
	line := func(s string) func(*testing.T, *runner) {
		return func(t *testing.T, j *runner) { v6Line(t, j.Transcript, strings.TrimSpace(s)) }
	}
	both := func(fs ...func(*testing.T, *runner)) func(*testing.T, *runner) {
		return func(t *testing.T, j *runner) {
			for _, f := range fs {
				f(t, j)
				v5Looks(j, 1)
			}
		}
	}
	ended := line(`{"type":"end","turn":"t8","how":"done"}`)
	for _, c := range []struct {
		what  string
		begin func(*testing.T, *runner)
		busy  bool
		back  bool                      // 停着的时候，原来那份又回来了
		end   func(*testing.T, *runner) // 这一轮后来怎么结的
	}{
		{"没有正干着的", both(), false, false, nil},
		{"只从记录里看见", line(start("t8")), true, false, ended},
		{"开始的钩子等满走了，那一行还没写", hear("start", "t8", 1, false), true, false, ended},
		{"先从记录里看见，开始的钩子等满走了才到", both(line(start("t8")), hear("start", "t8", 1, false)), true, false, ended},
		{"开始的钩子还等着，记录里写了结束", hear("start", "t8", 0, true), true, false, ended},
		{"开始的钩子还等着，停下的钩子来了", hear("start", "t8", 0, true), true, false, hear("stop", "t8", 9, false)},
		{"开始的钩子还等着，又说了一句才停", hear("start", "t8", 0, true), true, false, both(hear("start", "t9", 9, true), hear("stop", "t9", 10, false))},
		{"开始的钩子还等着，原来那份回来了（对照）", hear("start", "t8", 0, true), true, true, ended},
	} {
		t.Run(c.what, func(t *testing.T) {
			j := t3Page(t)
			v6Short(t)
			// 已知会话由真正的会话钩子登记，后面的 stop 才能证明此前的轮已结束。
			t3Hook(j, task.Message{Op: "session", Session: "s"})
			c.begin(t, j)
			v5Looks(j, 1)
			if c.what == "只从记录里看见" && j.Turn != "t8" {
				t.Fatalf("没摆成：该看见第 8 轮：%s", v5Show(j))
			}
			old, err := os.ReadFile(j.Transcript)
			task.Must(err)
			// adopt 只给手上已开的那一轮挂 lost。没着落的开始在采用新记录后从尾部认，
			// 交付页照样要给它挂在忙的提醒，不能假称已经看过旧轮的开始。
			inHand := j.Turn != "" && j.End == 0
			r7Swap(t, j, start("t21")+start("t8")) // 里面有别的一轮没写结束，第 8 轮在末尾
			if c.back {
				task.Put(j.Transcript, old, 0o600)
			}
			g5Resume(t, j)
			time.Sleep(task.GraceWait())
			if v5Looks(j, 3); len(j.Held) != 0 || j.Gate.Paused {
				t.Fatalf("按了继续还停着：%v %s", j.Held, v5Show(j))
			}
			s := r7Said(j)
			if strings.Contains(s, "这一轮停没停已经看不出来") != (inHand && !c.back) ||
				strings.Contains(s, "再说一句") != c.busy {
				t.Errorf("正在忙=%v，原来的那轮还在手上又丢了记录=%v：%q", c.busy, inHand && !c.back, s)
			}
			if c.busy {
				if j.Session != "busy" || j.Turn != "t8" || t3Merge(j) {
					t.Fatalf("第 8 轮正干着，合并收下了=%v：%s", j.Gate.Done, v5Show(j))
				}
				c.end(t, j)
			}
			if !v6Until(j, func() bool { return j.Session == "idle" }) {
				t.Fatalf("没有正干着的，该闲着：%s", v5Show(j))
			}
			if s := r7Said(j); strings.Contains(s, "再说一句") {
				t.Errorf("没有正干着的一轮，提醒该去掉：%q", s)
			}
			if !v6Until(j, func() bool { return j.Gate.Done || t3Merge(j) }) {
				t.Errorf("没有正干着的，该收合并：%s", v5Show(j))
			}
		})
	}
}

// 摘要从头盖到读到的位置，没当消息读的那一段也算进去：换会话跳过去的、按继续跳过去的，后来变了都认得出。
// 会话消息说它起来时见过这么长，盘上却没有，也是变了。
func TestSkippedPartOfTranscriptIsCheckedToo(t *testing.T) {
	long := `{"type":"say","text":"早先聊的"}` + "\n" + `{"type":"say","text":"又聊的"}` + "\n"
	hop := func(j *runner, chat string, seen int64) {
		me := proc.Self()
		m := task.Message{Op: "session", Session: "s2", Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born, Path: chat}
		saveIn(task.Dir+"in/"+task.Token()+".json", fields(m, map[string]any{"source": "resume", "ChatSize": seen, "Born": stampNow(), "Boot": stampBoot()}))
		j.soon()
		j.input(task.Files("in"))
	}
	for what, skip := range map[string]func(t *testing.T, j *runner){
		"换会话跳过去的": func(t *testing.T, j *runner) {
			chat := task.Dir + "chat2"
			task.Put(chat, []byte(long), 0o600)
			hop(j, chat, int64(len(long)))
		},
		"按继续跳过去的": func(t *testing.T, j *runner) {
			r7Swap(t, j, long)
			g5Resume(t, j)
		},
	} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			skip(t, j)
			v5Looks(j, 3)
			if j.Chats[j.Transcript].Offset != int64(len(long)) || len(j.Held) != 0 {
				t.Fatalf("该跳到末尾 %d、不停：%v %+v", len(long), j.Held, j.Chats)
			}
			task.Put(j.Transcript, []byte(long), 0o600) // 另换一份，一字不差（对照）
			if v5Looks(j, 2*readLimit); len(j.Held) != 0 {
				t.Fatalf("一字不差，不该停：%v %s", j.Held, v5Show(j))
			}
			r7Swap(t, j, strings.Replace(long, "早先聊的", "改过的话", 1)) // 一样长，变的是跳过去的那一段
		})
	}
	t.Run("消息说见过的比盘上长", func(t *testing.T) {
		j := t3Page(t)
		chat := task.Dir + "chat2"
		task.Put(chat, []byte(long), 0o600)
		hop(j, chat, int64(len(long))+100)
		if !r7Until(j, func() bool { return slices.Contains(j.Held, "read") }) || t3Merge(j) {
			t.Errorf("该停下来、不收合并：合并收下了=%v，%s", j.Gate.Done, v5Show(j))
		}
	})
}

// r7Client 起一个坐得住的客户端，单开一个进程组。合并、停止以后裁判会收客户端，不能让测试自己坐在那儿。
func r7Client(t *testing.T) proc.Record {
	client := exec.Command("/bin/sleep", "600")
	client.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	task.Must(client.Start())
	gone := make(chan struct{})
	go func() { client.Wait(); close(gone) }()
	t.Cleanup(func() { client.Process.Kill(); <-gone })
	return proc.Lookup(client.Process.Pid)
}

// 停下来以前按的继续晚到了，不算你看过：那时候还没停，要你看什么都没说。照旧停着，一行也不读；停下以后再按一次才走。
func TestResumeFromBeforeTheStopDoesNotCount(t *testing.T) {
	for what, text := range map[string]string{"换了内容": strings.Repeat(`{"type":"say","text":"另一份"}`+"\n", 3), "短了": `{"type":"a"}` + "\n"} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			at := j.Chats[j.Transcript].Offset
			task.Put(j.Transcript, []byte(text), 0o600)
			v5Looks(j, 1)
			early := stampNow() // 看过一眼，还没停
			if !r7Until(j, func() bool { return slices.Contains(j.Held, "read") }) || !strings.Contains(strings.ReplaceAll(j.Problem, j.Transcript, ""), task.Num(int(at))) {
				t.Fatalf("没停下来，或者没说原来读到 %d：%s", at, v5Show(j))
			}
			saveIn(task.Dir+"in/early.json", bornAt(task.Message{Op: "resume"}, early))
			v5Looks(j, 2)
			if !slices.Contains(j.Held, "read") || !j.Gate.Paused || j.Chats[j.Transcript].Offset != at || t3Merge(j) {
				t.Fatalf("停下来以前按的，晚到了也当成看过了：读到 %d（原来 %d），合并收下了=%v，%s", j.Chats[j.Transcript].Offset, at, j.Gate.Done, v5Show(j))
			}
			g5Resume(t, j)
			if v5Looks(j, 3); len(j.Held) != 0 || j.Gate.Paused || j.Chats[j.Transcript].Offset != int64(len(text)) {
				t.Errorf("停下以后又按了一次，该从末尾 %d 接着走：%s %+v", len(text), v5Show(j), j.Chats)
			}
		})
	}
}

// 同一件事走一遍裁判真的主循环：它只在没有要你处理的事（Problem 是空的）时才看下一眼。头一眼就写 Problem 的，
// 原来那份回来了也看不见，永远停在那儿；上一条自己一眼一眼地推，看不出这个。
func TestJudgeLoopGoesOnWhenTranscriptReturns(t *testing.T) {
	for _, what := range []string{"换了内容", "短了", "没了"} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			page, chat := j.Gate.Wait.ID, j.Transcript
			s10Seat(j, r7Client(t))
			task.Config.MS.Poll = 3000 // 两眼之间留够时间换回去：机器忙，也赶在第三眼之前
			ended := make(chan error, 1)
			go func() {
				status := &proc.Judge{Record: proc.Self(), Gen: "j1"}
				stop := status.Listen()
				err := task.Try(func() { judge(os.Getppid(), status) })
				stop() // 和 bpJudge 一样：旁听的那条也停好了，才算退
				ended <- err
			}()
			var s published
			until := func(what string, done func() bool) {
				t.Helper()
				for end := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
					s = published{State: &task.State{}}
					if task.ReadJSON(task.Dir+"state.json", &s) == nil && s.Gate != nil && done() {
						return
					}
					select {
					case err := <-ended:
						t.Fatalf("等“%s”，裁判先退了：%v", what, err)
					default:
					}
					if time.Now().After(end) {
						t.Fatalf("等不到“%s”：%q %q %v %+v", what, s.Problem, s.Warning, s.Held, s.Chats)
					}
				}
			}
			t.Cleanup(func() {
				saveIn(task.Dir+"in/retire.json", task.Message{Op: "retire", Sender: proc.Self(), JudgeGen: "j1"})
				select {
				case <-ended:
				case <-time.After(time.Minute):
					t.Error("请它退场，裁判一分钟还没退")
				}
			})
			t3Chat(j, `{"type":"say","text":"又说了一句"}`) // 新起来的裁判读过一眼了，才算它“读过”
			old, err := os.ReadFile(chat)
			task.Must(err)
			until("读到末尾", func() bool { return s.Chats[chat].Offset == int64(len(old)) })
			switch what {
			case "换了内容":
				task.Put(chat, []byte(strings.Replace(string(old), "say", "bye", 1)), 0o600)
			case "短了":
				task.Must(os.WriteFile(chat, []byte(`{"type":"say"}`+"\n"), 0o600))
			case "没了":
				task.Must(os.Remove(chat))
			}
			until("说出是哪个文件", func() bool { return strings.Contains(s.Problem+s.Warning, chat) })
			if s.Problem != "" || len(s.Held) != 0 {
				t.Errorf("头一回说起来就已经停了：%q %v", s.Problem, s.Held)
			}
			task.Put(chat, old, 0o600)
			until("原来那份回来了，自己接着走", func() bool { return !strings.Contains(s.Problem+s.Warning, chat) })
			if len(s.Held) != 0 || s.Chats[chat].Offset != int64(len(old)) {
				t.Errorf("还是原来那份，不该停，也不该重读：%v %+v", s.Held, s.Chats)
			}
			saveIn(task.Dir+"in/m.json", task.Message{Op: "merge", Args: []string{task.Num(page)}})
			until("合并收下了", func() bool { return s.Gate.Done })
		})
	}
}

// 正在忙的时候，记录短了，后来写的结束跟着没了：不停下来说，就会一直当它在忙，没人知道（评审说的“一直忙”那一种）。
// 今天就过，防退步：在忙的时候不核，这条就红。
func TestTruncatedWhileBusyIsNoticed(t *testing.T) {
	j := t3Page(t)
	t3Chat(j, `{"type":"start","turn":"t1","prompt":"你帮我看看"}`)
	t3Chat(j, `{"type":"say","text":"干着呢"}`)
	if !r7Until(j, func() bool { return j.Turn == "t1" }) || j.Session != "busy" {
		t.Fatalf("没摆成要验的样子：%s", v5Show(j))
	}
	read := j.Chats[j.Transcript].Offset
	task.Must(os.WriteFile(j.Transcript, []byte(`{"type":"end","turn":"t1","how":"done"}`+"\n"), 0o600)) // 只剩这一行，比读到的短
	r7Until(j, func() bool { return slices.Contains(j.Held, "read") })
	if !slices.Contains(j.Held, "read") || !strings.Contains(j.Problem, j.Transcript) {
		t.Errorf("记录短了（原来读到 %d），没停下来说，就一直当它在忙：%s", read, v5Show(j))
	}
}

// 同一个会话干着干着换到另一份记录，又换回读过的那一份，那一份的内容已经变了：认得出，停下来说，不照旧位置接着读。
// 换回来内容没变的，接着读，不打扰（对照）。
func TestReturningToChangedTranscriptIsNoticed(t *testing.T) {
	for _, changed := range []bool{true, false} {
		t.Run(fmt.Sprintf("内容变了=%v", changed), func(t *testing.T) {
			j := t3Page(t)
			first, second := j.Transcript, task.Dir+"chat-2"
			turn := func(path, id string) { // 这一轮从开始到结束，都写在 path 里
				j.Transcript = path
				if _, err := os.Stat(path); err != nil {
					task.Put(path, nil, 0o600)
				}
				t3Hook(j, task.Message{Op: "start", Turn: id, Prompt: "你好"})
				t3Chat(j, `{"type":"start","turn":"`+id+`","prompt":"你好"}`)
				t3Chat(j, `{"type":"end","turn":"`+id+`","how":"done"}`)
				t3Hook(j, task.Message{Op: "stop", Turn: id})
				v5Looks(j, 1)
			}
			turn(first, "t1")
			turn(second, "t2")
			at := j.Chats[first].Offset
			if j.Transcript != second || at == 0 || len(j.Held) != 0 || j.Problem != "" {
				t.Fatalf("没摆成要验的样子：%s %+v", v5Show(j), j.Chats)
			}
			old, err := os.ReadFile(first)
			task.Must(err)
			if changed {
				task.Put(first, []byte(strings.Replace(string(old), "say", "bye", 1)), 0o600)
			}
			j.Transcript = first
			t3Hook(j, task.Message{Op: "start", Turn: "t3", Prompt: "你好"})
			t3Chat(j, `{"type":"start","turn":"t3","prompt":"你好"}`)
			stopped := func() bool { return slices.Contains(j.Held, "read") }
			if changed {
				if r7Until(j, stopped); !stopped() || !strings.Contains(j.Problem, first) {
					t.Errorf("换回来的那一份内容变了，没停下来说：%s %+v", v5Show(j), j.Chats)
				}
				return
			}
			v5Looks(j, 2*readLimit)
			if len(j.Held) != 0 || strings.Contains(j.Problem+j.Warning, first) || j.Chats[first].Offset <= at {
				t.Errorf("换回来的还是读过的那一份，该接着读：%s %+v", v5Show(j), j.Chats)
			}
		})
	}
}

// 客户端写得到的每个文件，换成了命名管道、目录、设备：读它不许卡住，也不许当成空的、没有的，要说得出是哪个路径。
// 走裁判平常那条路：收件、看一眼、按继续；说在哪一句提醒里不管。
func TestPipeInPlaceOfAFileIsNotWaitedFor(t *testing.T) {
	mail := func(name string) func() string { return func() string { return task.Mail(name) } }
	work := func(name string) func() string { return func() string { return task.Work(name) } }
	chat := func() string { return task.Home + "/chat" } // 真的对话记录不在任务目录里
	for what, c := range map[string]struct {
		path func() string
		read func(j *runner) string // 不走裁判那条路的，单说
	}{
		"对话记录": {chat, nil},
		"对话记录有多长": {chat, func(j *runner) string { // 钩子、起座位的记长度，读不了不许当成 0
			n := int64(-1)
			err := task.Try(func() { n = task.ChatSize(j.Transcript) })
			return fmt.Sprint(n, err)
		}},
		"问题":         {mail("question.json"), nil},
		"申诉":         {mail("dispute.json"), nil},
		"回执":         {mail("done/1.json"), nil},
		"用例表":        {work("cases.json"), nil},
		"信":          {mail("inbox/1.md"), nil},
		"信箱登记":       {mail("mailbox.json"), nil},
		"开发登记":       {mail("dev.json"), nil},
		"商量登记":       {mail("plan.json"), nil},
		"座位登记":       {func() string { return proc.SeatPath("dev", 1) }, nil},
		".gitignore": {work(".gitignore"), nil},
	} {
		for _, thing := range []string{"管道", "目录", "设备"} {
			t.Run(what+"，"+thing, func(t *testing.T) {
				j := s4Judge(t)
				s10Seat(j, proc.Self())
				j.Transcript = chat()
				task.Put(j.Transcript, []byte(`{"type":"say"}`+"\n"), 0o600)
				j.tick()
				if j.Gate.Letter == nil || j.Gate.Letter.ID != 1 || j.Problem != "" || len(j.Held) != 0 {
					t.Fatalf("没摆成要验的样子：%s", v5Show(j))
				}
				path := c.path()
				task.Must(os.MkdirAll(path[:strings.LastIndex(path, "/")], 0o700))
				os.Remove(path)
				switch thing {
				case "管道":
					task.Must(unix.Mkfifo(path, 0o600))
				case "目录":
					task.Must(os.Mkdir(path, 0o700))
				case "设备":
					task.Must(os.Symlink("/dev/null", path))
				}
				look := func() string {
					if c.read != nil {
						return c.read(j)
					}
					j.soon()
					err := task.Try(func() { j.bindMailbox(); j.input(task.Files("in")); j.tick() })
					return fmt.Sprint(err, "\n", j.Problem, "\n", j.Warning, "\n", j.Mailbox)
				}
				if c.read == nil {
					saveIn(task.Dir+"in/r.json", task.Message{Op: "resume"})
				}
				done := make(chan bool, 1)
				var said string
				go func() {
					for range 4 {
						if said = look(); strings.Contains(said, path) {
							break
						}
						time.Sleep(300 * time.Millisecond)
					}
					done <- true
				}()
				stuck := false
				for start := time.Now(); ; {
					select {
					case <-done:
						if !stuck && !strings.Contains(said, path) {
							t.Errorf("没说是哪个路径：%s", said)
						}
						return
					case <-time.After(20 * time.Millisecond):
					}
					// 机器再忙也不冤枉：打得开写的一头，才是真有人等在读的一头。打开过一次，它也就放开了。
					if thing == "管道" && (stuck || time.Since(start) > 3*time.Second) {
						if f, err := os.OpenFile(path, os.O_WRONLY|unix.O_NONBLOCK, 0); err == nil {
							f.Close()
							if !stuck {
								t.Error("读管道，卡住了")
							}
							stuck = true
						}
					}
					if time.Since(start) > 2*time.Minute {
						t.Fatal("两分钟还没看完这几眼")
					}
				}
			})
		}
	}
}

// 列名字、铺副本的命令做完的那一刻，你按了 op（暂停、停止）。more 是之后又起了几条 git。
func pauseAfterGit(t *testing.T, when, op string) (more func() int) {
	bin := t.TempDir()
	real, err := exec.LookPath("git")
	task.Must(err)
	saveIn(task.Dir+"p.json", task.Message{Op: op})
	task.Must(os.MkdirAll(task.Dir+"in", 0o700))
	task.Put(bin+"/git", []byte(fmt.Sprintf(`#!/bin/sh
test -e '%[1]sin/p.json' && echo x >> '%[2]s/more'
case " $* " in *' %[4]s '*) '%[3]s' "$@"; got=$?; mv '%[1]sp.json' '%[1]sin/p.json'; exit $got;; esac
exec '%[3]s' "$@"
`, task.Dir, bin, real, when)), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return func() int { b, _ := os.ReadFile(bin + "/more"); return strings.Count(string(b), "x") }
}

// 仓库很大，光是一个个看文件就要好多秒（量过 32 万个，机器忙时 15 秒）。看到一半你按了暂停、停止：放下这一眼去答你，不看完。
// 排在最后的那一个看不了：说得出它，就是看完了。
func TestHugeRepositoryStopsForYou(t *testing.T) {
	for _, op := range []string{"pause", "stop"} {
		t.Run(op, func(t *testing.T) {
			j := s4Judge(t)
			var index strings.Builder
			for i := range 300000 { // 都是登记过、现在不在了的
				fmt.Fprintf(&index, "100644 %040x\tgone/%d\n", 1, i)
			}
			fmt.Fprintf(&index, "100644 %040x\tzzz/last\n", 1)
			add := exec.Command("git", "-C", task.Config.Tree, "update-index", "--index-info")
			add.Stdin = strings.NewReader(index.String())
			task.Must(add.Run())
			task.Must(os.Mkdir(task.Config.Tree+"/zzz", 0))
			t.Cleanup(func() { os.Chmod(task.Config.Tree+"/zzz", 0o700) })
			more := pauseAfterGit(t, "ls-files", op)
			var code string
			err := task.Try(func() { code = j.snapshot().Code })
			if len(task.Files("in")) != 1 {
				t.Fatalf("没摆成要验的样子：没轮到按下去（%v，%s）", err, j.warnings())
			}
			if says := fmt.Sprint(err, j.warnings()); code != "" || more() != 0 || strings.Contains(says, "zzz") {
				t.Errorf("按了，还是把三十万个都看完了：版本 %q，又起了 %d 条 git，%s", code, more(), says)
			}
		})
	}
}

// r7Links 摆一棵全是链接的树，大到光走一遍、把链接都读出来就要 long 以上。机器快慢不一样，个数不写死。
func r7Links(t *testing.T, long time.Duration) (tree string, n int) {
	t.Helper()
	tree = t.TempDir()
	for d, more := 0, 20; ; more *= 2 {
		var making sync.WaitGroup
		for range more { // 每个目录一千个，分开摆得快些
			dir := fmt.Sprintf("%s/d%d", tree, d)
			d++
			making.Go(func() {
				task.Must(os.Mkdir(dir, 0o700))
				for i := range 1000 {
					task.Must(os.Symlink("x", fmt.Sprintf("%s/l%d", dir, i)))
				}
			})
		}
		making.Wait()
		n = d * 1000
		took := time.Hour
		for range 3 { // 取最快的一遍：头一遍慢，忙的时候也慢
			start := time.Now()
			task.Must(filepath.WalkDir(tree, func(p string, f os.DirEntry, err error) error {
				if err == nil && f.Type()&os.ModeSymlink != 0 {
					_, err = os.Readlink(p)
				}
				return err
			}))
			took = min(took, time.Since(start))
		}
		if took >= long {
			return tree, n
		}
		if n > 1_000_000 {
			t.Fatalf("没摆成：%d 个链接，走一遍才 %v", n, took)
		}
	}
}

// 给检查铺的副本很大，走一遍查链接的时候你按了暂停、停止，同样要放下。排在最后的那个链接指到外面：说得出它，就是走完了。
// 程序隔一小段（现在是 100 毫秒）看一次，所以走一遍至少要有好几段那么长。
func TestHugeCopyStopsForYou(t *testing.T) {
	tree, n := r7Links(t, 400*time.Millisecond)
	task.Must(os.Symlink("/outside", tree+"/zzz"))
	for _, op := range []string{"pause", "stop"} {
		t.Run(op, func(t *testing.T) {
			j := s4Judge(t)
			look := j.snapshot()
			pauseAfterGit(t, "checkout-index", op)
			var err error
			if e := task.Try(func() { err = look.Freeze(tree) }); e != nil {
				err = e
			}
			if len(task.Files("in")) != 1 {
				t.Fatalf("没摆成要验的样子：没轮到按下去（%v）", err)
			}
			if err == nil || strings.Contains(err.Error(), "zzz") {
				t.Errorf("按了，还把 %d 个链接都查完了：%v", n, err)
			}
		})
	}
}

// r7Read 这个文件有多少字节在内存里。drop 先把它们都请出去：再数到的，就是这中间真从盘上读过的（系统会往前多读几 MiB）。
func r7Read(t *testing.T, path string, drop bool) (n int64) {
	t.Helper()
	f, err := os.Open(path)
	task.Must(err)
	defer f.Close()
	i, err := f.Stat()
	task.Must(err)
	b, err := unix.Mmap(int(f.Fd()), 0, int(i.Size()), unix.PROT_READ, unix.MAP_SHARED)
	task.Must(err)
	defer unix.Munmap(b)
	if drop {
		task.Must(unix.Msync(b, unix.MS_SYNC|unix.MS_INVALIDATE))
	}
	page := os.Getpagesize()
	in := make([]byte, (len(b)+page-1)/page)
	if _, _, e := syscall.Syscall(unix.SYS_MINCORE, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&in[0]))); e != 0 {
		t.Fatalf("数不了 %s 有多少在内存里：%v", path, e)
	}
	for _, x := range in {
		if x&1 != 0 {
			n += int64(page)
		}
	}
	return n
}

// r7Look 看一眼，读这个文件不许超过说好的 64 MiB（系统自己往前多读的，放宽到一倍半）。
func r7Look(t *testing.T, path string, look func()) (n int64) {
	t.Helper()
	if left := r7Read(t, path, true); left > 16<<20 {
		t.Fatalf("没摆成：清不掉内存里的，还剩 %d MiB", left>>20)
	}
	look()
	if n = r7Read(t, path, false); n > 96<<20 {
		t.Errorf("一眼读了 %d MiB，说好最多 64 MiB", n>>20)
	}
	return n
}

// r7Long 往记录后面接 lines 行，一行 1 MiB，读到末尾为止。
func r7Long(t *testing.T, j *runner, lines int) (size int64) {
	t.Helper()
	const line = 1 << 20
	say := `{"type":"say","text":"` + strings.Repeat("a", line-25) + `"}` + "\n"
	f, err := os.OpenFile(j.Transcript, os.O_APPEND|os.O_WRONLY, 0)
	task.Must(err)
	for range lines {
		_, err := f.WriteString(say)
		task.Must(err)
	}
	task.Must(f.Close())
	i, err := os.Stat(j.Transcript)
	task.Must(err)
	for range 50 {
		task.Try(func() { j.transcript(j.view) }) // 一眼读不完，它自己断开，下一眼接着
		if j.Chats[j.Transcript].Offset == i.Size() {
			return i.Size()
		}
	}
	t.Fatalf("没摆成：读到 %d，一共 %d：%s", j.Chats[j.Transcript].Offset, i.Size(), v5Show(j))
	return 0
}

// r7Copy 换成另一份文件，像解开压过的记录那样。at 不是 0 就把那个地方改一个字节。
func r7Copy(path string, at int64) {
	next := path + "-next"
	task.Must(exec.Command("cp", path, next).Run())
	if at != 0 {
		f, err := os.OpenFile(next, os.O_WRONLY, 0)
		task.Must(err)
		_, err = f.WriteAt([]byte("b"), at)
		task.Must(errors.Join(err, f.Close()))
	}
	task.Must(os.Rename(next, path))
}

// r7Said 这时候现状里给你看的话。
func r7Said(j *runner) string {
	j.publish()
	var s published
	task.Must(task.ReadJSON(task.Dir+"state.json", &s))
	return strings.Join([]string{s.Line, s.Problem, s.Warning}, "\n")
}

// r7Falls 一眼一眼看下来的几句话里，有没有哪一个数越来越小（路径里的数不变，第几眼越来越大）。
func r7Falls(said []string) bool {
	var rows [][]string
	for _, s := range said {
		rows = append(rows, regexp.MustCompile(`\d+(?:\.\d+)?`).FindAllString(s, -1))
	}
	for at := range rows[0] {
		falls := true
		for i := 1; i < len(rows) && falls; i++ {
			if at >= len(rows[i]) {
				falls = false
				break
			}
			was, _ := strconv.ParseFloat(rows[i-1][at], 64)
			now, _ := strconv.ParseFloat(rows[i][at], 64)
			falls = now < was
		}
		if falls {
			return true
		}
	}
	return false
}

// 读过的那一段很长，核它是不是还是同一份要分几眼，一眼最多读 64 MiB：核完以前不放行，也不停下来，你按暂停、停止照样答；
// 核完了一样就收下，不一样就停。核的时候现状里说得出在等什么、还差多少，核完这句话就没了。
func TestLongTranscriptIsCheckedInPieces(t *testing.T) {
	for _, what := range []string{"一字不差", "靠后的地方变了", "核到一半按暂停", "核到一半按停止"} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			s10Seat(j, r7Client(t))
			size := r7Long(t, j, 200)   // 200 MiB，要四眼
			t3Chat(j, `{"type":"say"}`) // 平常只是变长的，用不着重核：一眼就读到末尾
			size += int64(len(`{"type":"say"}` + "\n"))
			if j.Session != "idle" {
				t.Fatalf("没摆成：%s", v5Show(j))
			}
			if task.Try(func() { j.transcript(j.view) }); j.Chats[j.Transcript].Offset != size {
				t.Errorf("只是往后多了一行，一眼没读到末尾：读到 %d，一共 %d", j.Chats[j.Transcript].Offset, size)
			}
			changed := what == "靠后的地方变了"
			at := int64(0)
			if changed {
				at = size - 1<<19
			}
			r7Copy(j.Transcript, at)
			saveIn(task.Dir+"in/m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
			look := func() int64 {
				j.soon()
				return r7Look(t, j.Transcript, func() { j.input(task.Files("in")) })
			}
			var said []string
			looks, read := 1, look()
			said = append(said, r7Said(j))
			if j.Gate.Done || len(j.Held) != 0 || j.Problem != "" {
				t.Fatalf("一眼读不完 200 MiB，这就有了结论：%s", v5Show(j))
			}
			if op := map[string]string{"核到一半按暂停": "pause", "核到一半按停止": "stop"}[what]; op != "" {
				saveIn(task.Dir+"in/p.json", task.Message{Op: op})
				if look(); j.Gate.Done || !j.Gate.Paused || op == "stop" && !j.Stopped {
					t.Errorf("还没核完，按了就该答，不必等它核完，也不能就此放行：合并收下了=%v，%s", j.Gate.Done, v5Show(j))
				}
				return
			}
			for end := time.Now().Add(2 * time.Minute); time.Now().Before(end) && !j.Gate.Done && len(j.Held) == 0; time.Sleep(20 * time.Millisecond) {
				read += look()
				looks++
				said = append(said, r7Said(j))
				if !j.Gate.Done { // 变了的连着几眼都是才停，每一回都要核完
					read += r7Look(t, j.Transcript, j.tick)
					looks++
					said = append(said, r7Said(j))
				}
			}
			if j.Gate.Done == changed || (len(j.Held) != 0) != changed {
				t.Errorf("核完了，合并收下了=%v：%s", j.Gate.Done, v5Show(j))
			}
			if looks < 4 || read < size { // 没读完就下结论的，也不算核过
				t.Errorf("一共 %d MiB，只看了 %d 眼、读了 %d MiB 就有了结论", size>>20, looks, read>>20)
				return
			}
			first := slices.Compact(said[:3]) // 200 MiB 头三眼一定核不完。一句话可以挂两眼：不是每一步都读到了它
			for i, s := range first {
				if !strings.Contains(s, "核对对话记录") {
					t.Errorf("第 %d 眼，合并在等，现状没说正在核对对话记录：%q", i+1, s)
				}
			}
			if len(first) < 2 || !r7Falls(first) {
				t.Errorf("一眼一眼看下来，还差多少没变小：%q", first)
			}
			if last := said[len(said)-1]; strings.Contains(last, "正在核对对话记录") {
				t.Errorf("核完了，还说正在核对：%q", last)
			}
		})
	}
}

// 换会话的时候，同一眼里又要核读过的那一段，又要往回翻找正干着的那一轮：两样合起来一眼也不超过 64 MiB。
// 今天不核也不翻，自然不超（防退步）。
func TestCheckingAndLookingBackShareOneLimit(t *testing.T) {
	j := t3Page(t)
	t3Hook(j, task.Message{Op: "session", Session: "a"})
	first, long := j.Transcript, task.Dir+"chat-long"
	task.Put(long, nil, 0o600)
	j.Transcript = long
	t3Hook(j, task.Message{Op: "session", Session: "b"})
	t3Chat(j, `{"type":"start","turn":"t9","prompt":"还没写完的一轮"}`)
	if r7Long(t, j, 200); j.Turn != "t9" {
		t.Fatalf("没摆成要验的样子：%s", v5Show(j))
	}
	j.Transcript = first
	t3Hook(j, task.Message{Op: "start", Session: "a", Turn: "t1", Prompt: "你好"})
	if j.Thread != "a" {
		t.Fatalf("没摆成要验的样子：没换过去：%s", v5Show(j))
	}
	r7Copy(long, 0)
	me := proc.Self()
	saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "start", Session: "b", Turn: "t10", Prompt: "接着说", Path: long, Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born})
	for range 4 {
		j.soon()
		r7Look(t, long, func() { j.input(task.Files("in")) })
		r7Look(t, long, j.tick)
	}
}

// 内容还没核完，开始的钩子照收，不留在收件夹里挡着后面的。它等满走了、说不准那一轮开没开：先挂着，没核完的几眼不算等过，合并留着。
// 核完了往回翻着找它：找到了就是在忙；翻够了还看不清，停下来问你；没有，从核完那一眼起再等满一秒，才交最后一道关问人。
func TestStartHeardWhileCheckingIsLookedForAfterwards(t *testing.T) {
	end := `{"type":"end","turn":"t9","how":"done"}`
	for what, last := range map[string][]string{
		"找到了": {end, `{"type":"start","turn":"t10","prompt":"接着说"}`}, "没有": {end}, "看不清": nil,
	} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			v6Short(t)
			client := s10Seat(j, r7Client(t))
			post := func(m task.Message, chat, source string, alive bool) {
				t.Helper()
				me := proc.Self()
				m.Launch, m.SeatGen, m.PID, m.Path, m.HookPID, m.HookBorn = 1, s10Gen, client.PID, chat, me.PID, me.Born
				if !alive {
					m.HookPID = 99999999
				}
				saveIn(task.Dir+"in/"+task.Token()+".json", fields(m, map[string]any{"source": source, "ChatSize": r7Size(chat)}))
				j.soon()
				r7Look(t, chat, func() { j.input(task.Files("in")) })
				if left := task.Files("in"); len(left) != 0 {
					t.Errorf("%s 的钩子该当场收下，还留在收件夹里：%v", m.Op, left)
				}
			}
			first, long := j.Transcript, task.Dir+"chat-long"
			post(task.Message{Op: "session", Session: "a"}, first, "startup", true)
			task.Put(long, []byte(`{"type":"start","turn":"t9","prompt":"早先的一轮"}`+"\n"), 0o600)
			post(task.Message{Op: "session", Session: "b"}, long, "startup", true)
			if j.Transcript != long {
				t.Fatalf("没摆成：没换过去：%s", v5Show(j))
			}
			r7Long(t, j, 200)
			post(task.Message{Op: "session", Session: "a"}, first, "resume", true)
			if !v6Until(j, func() bool { return j.Session == "idle" }) || j.Transcript != first || j.Gate.Wait == nil {
				t.Fatalf("没摆成：该换回去、闲着、交付页还在：%s", v5Show(j))
			}
			r7Copy(long, 0) // 另一份文件，一字不差：要四眼才核得完
			for _, line := range last {
				v6Line(t, long, line)
			}
			post(task.Message{Op: "session", Session: "b"}, long, "resume", true)
			post(task.Message{Op: "start", Session: "b", Turn: "t10", Prompt: "接着说"}, long, "", false)
			saveIn(task.Dir+"in/m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
			var checked, now time.Time // 核完的是哪一眼
			for limit := time.Now().Add(time.Minute); time.Now().Before(limit); time.Sleep(50 * time.Millisecond) {
				now = time.Now()
				j.soon()
				if r7Look(t, long, func() { j.input(task.Files("in")) }); !j.Gate.Done {
					r7Look(t, long, j.tick)
				}
				if checked.IsZero() {
					if !j.Gate.Done && strings.Contains(r7Said(j), "核对对话记录") {
						time.Sleep(1200 * time.Millisecond) // 没核完的，等得再久也不算
						continue
					}
					checked = now
				}
				if j.Gate.Done || what != "找到了" && j.Gate.Paused || what == "找到了" && time.Since(checked) > 1500*time.Millisecond {
					break
				}
			}
			switch what {
			case "找到了":
				if j.Gate.Done || j.Session != "busy" || j.Turn != "t10" {
					t.Errorf("第 10 轮的开始写在末尾，正干着，合并收下了=%v：%s", j.Gate.Done, v5Show(j))
				}
			case "没有":
				// 第十一版最后一道关还要结束的正面凭据。等满只解开外层的等，不能替人点头。
				if waited := time.Since(checked); j.Gate.Done || waited < time.Second || len(j.Unheard) != 0 || !slices.Contains(j.Held, "hook") || len(g5Asked(j)) == 0 {
					t.Fatalf("核完以后该再等满一秒，记录里还没有就问一次：收下了=%v，等了 %v，%s", j.Gate.Done, waited.Round(time.Millisecond), v5Show(j))
				}
				g5Resume(t, j)
				if !t3Merge(j) {
					t.Errorf("确认看过以后合并没收：%s", v5Show(j))
				}
			case "看不清":
				if j.Gate.Done || !j.Gate.Paused {
					t.Errorf("翻够了还看不清，该停下来问你：合并收下了=%v，%s", j.Gate.Done, v5Show(j))
				}
			}
		})
	}
}

// r7OldLog 把流水改成老程序写的样子：读到哪儿只有原来那几项，别的都没有。裁判从它重新起来。
func r7OldLog(j *runner) *runner {
	var old []byte
	for line := range bytes.Lines(task.Events(false)) {
		e := fields(json.RawMessage(line), map[string]any{})
		if c, ok := e["data"].(map[string]any)["Cursor"].(map[string]any); ok {
			maps.DeleteFunc(c, func(name string, _ any) bool {
				return !slices.Contains([]string{"Path", "Gen", "ResetGen", "Offset", "Line", "Partial", "NoLF"}, name)
			})
		}
		old = append(append(old, task.JSON(e)...), '\n')
	}
	task.Put(task.Dir+"events.jsonl", old, 0o600)
	return r5Next(j)
}

// 旧流水里的位置没带摘要：照现在的内容补上，不停，照样能合并；补上以后再换了内容，就认得出（前一半今天就过，防退步）。
func TestOldPositionWithoutDigestIsAccepted(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("后来换了=%v", changed), func(t *testing.T) {
			j := t3Page(t)
			c := j.Chats[j.Transcript]
			j = r7OldLog(j)
			if now := j.Chats[c.Path]; now.Offset != c.Offset || j.Gate.Wait == nil {
				t.Fatalf("没摆成：从旧流水接着来，该还是读到 %d、交付页摆着：%+v %s", c.Offset, now, v5Show(j))
			}
			v5Looks(j, 4)
			if len(j.Held) != 0 || strings.Contains(j.Problem+j.Warning, j.Transcript) || j.Chats[j.Transcript].Offset != c.Offset {
				t.Fatalf("只是没有摘要，却停下来了：%s", v5Show(j))
			}
			if changed {
				task.Put(j.Transcript, []byte(`{"type":"bye"}`+"\n"), 0o600) // 一样长：短了、长了不用摘要也看得出
				if c.Offset != int64(len(`{"type":"bye"}`+"\n")) {
					t.Fatalf("没摆成：换上的不是一样长：%d", c.Offset)
				}
			}
			for end := time.Now().Add(10 * time.Second); !t3Merge(j) && !changed && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				v5Looks(j, 1)
			}
			if j.Gate.Done == changed {
				t.Errorf("合并收下了=%v：%s", j.Gate.Done, v5Show(j))
			}
		})
	}
}

// 钩子自己报的长度已经包含开始行。换过内容也不能以一条普通结尾行代替新一句的结束凭据。
func TestAnotherStartStillNeedsAnEndAfterRewrite(t *testing.T) {
	j := t3Page(t)
	v6Short(t)
	t3Hook(j, task.Message{Op: "session", Session: "s"})
	v6Line(t, j.Transcript, `{"type":"start","turn":"t8","prompt":"聊一句"}`)
	v5Looks(j, 1)
	v6Post(j, task.Message{Op: "start", Session: "s", Turn: "t8", Prompt: "再问"}, j.Transcript, 1, false)
	r7Swap(t, j, `{"type":"say","text":"换过的记录"}`+"\n")
	g5Resume(t, j)
	v6Line(t, j.Transcript, `{"type":"end","turn":"t8","how":"done"}`)
	if !v6Until(j, func() bool { return j.Session == "idle" }) || t3Merge(j) || !slices.Contains(j.Held, "hook") {
		t.Fatalf("同一轮又来一句，不能只凭记录结尾放行：%s", v5Show(j))
	}
	v6Post(j, task.Message{Op: "stop", Session: "s", Turn: "t8"}, j.Transcript, 10, false)
	if !v6Until(j, func() bool { return j.Gate.Done || t3Merge(j) }) {
		t.Errorf("明确收到停下，仍在等：%s", v5Show(j))
	}
}
