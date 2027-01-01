package main

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 迟到的、对不上的钩子和记录，不能翻动正干着的那一轮，也不能替坏了的开始把闸打开。随机对拍排不出这几样，单独摆。

var v6Zero = map[*runner]int64{} // 每一个裁判头一条钩子的时刻，后面的从它数起

// v6Post 递一条钩子。born 是它比客户端晚生多少；alive 说它还等着。
func v6Post(j *runner, m task.Message, chat string, born int64, alive bool) {
	me := proc.Self()
	m.Launch, m.SeatGen, m.PID, m.Path = 1, s10Gen, me.PID, chat
	if m.HookPID, m.HookBorn = 99999999, me.Born+born; alive {
		m.HookPID, m.HookBorn = me.PID, me.Born
	}
	if v6Zero[j] == 0 {
		v6Zero[j] = stampNow()
	}
	saveIn(task.Dir+"in/"+task.Token()+".json", bornAt(m, v6Zero[j]+born))
	j.soon()
	j.input(task.Files("in"))
}

func v6Line(t *testing.T, chat, line string) {
	t.Helper()
	f, err := os.OpenFile(chat, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	task.Must(err)
	_, err = f.WriteString(line + "\n")
	task.Must(err)
	task.Must(f.Close())
}

// v6Short 把宽限调到几十毫秒，等得起。
func v6Short(t *testing.T) {
	was := task.Config.MS.Grace
	task.Config.MS.Grace = 80
	t.Cleanup(func() { task.Config.MS.Grace = was })
}

// v6Until 一眼一眼看下去，直到像要的那样，或者三秒。
func v6Until(j *runner, ok func() bool) bool {
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if v5Looks(j, 1); ok() {
			return true
		}
	}
	return ok()
}

// 切回用过的会话，第 8 轮正干着，历史里第 7 轮的开始才送到。那是过去的事：第 8 轮不能因此结掉，合并不能收。
func TestLateStartOfAPastTurnEndsNothing(t *testing.T) {
	for what, c := range map[string]struct {
		ended bool
		born  int64
	}{"写了结束，比切换早": {true, 1}, "写了结束，比切换晚": {true, 99}, "没写结束，比切换早": {false, 1}, "没写结束，比切换晚": {false, 99}} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			v6Short(t)
			chat := task.Dir + "chat2"
			v6Line(t, chat, `{"type":"start","turn":"t7","prompt":"早先的"}`)
			if c.ended {
				v6Line(t, chat, `{"type":"end","turn":"t7","how":"done"}`)
			}
			v6Post(j, task.Message{Op: "session", Session: "s2"}, chat, 9, false)
			v6Post(j, task.Message{Op: "start", Session: "s2", Turn: "t8", Prompt: "聊一句"}, chat, 0, true)
			if j.Session != "busy" || j.Turn != "t8" {
				t.Fatalf("没摆成：第 8 轮该在忙：%s", v5Show(j))
			}
			v6Post(j, task.Message{Op: "start", Session: "s2", Turn: "t7", Prompt: "早先的"}, chat, c.born, false)
			time.Sleep(task.GraceWait() + 100*time.Millisecond)
			v5Looks(j, 3)
			if j.Session != "busy" || j.Turn != "t8" || t3Merge(j) {
				t.Fatalf("第 8 轮还没停，合并收下了=%v：%s", j.Gate.Done, v5Show(j))
			}
			v6Post(j, task.Message{Op: "stop", Session: "s2", Turn: "t8"}, chat, 100, false)
			if v5Looks(j, 2); j.Session != "idle" || !t3Merge(j) {
				t.Errorf("第 8 轮停了，该闲下来、收下合并：%s", v5Show(j))
			}
		})
	}
}

// 换会话那一刻正干着的一轮，开始已经写在记录里、钩子等满走了：还是要认它在忙。
func TestTheTurnRunningAtTheSwitchIsSeen(t *testing.T) {
	j := t3Page(t)
	chat := task.Dir + "chat2"
	v6Line(t, chat, `{"type":"start","turn":"t6","prompt":"早先的"}`)
	v6Line(t, chat, `{"type":"end","turn":"t6","how":"done"}`)
	v6Line(t, chat, `{"type":"start","turn":"t7","prompt":"聊一句"}`)
	v6Post(j, task.Message{Op: "session", Session: "s2"}, chat, 9, false)
	v6Post(j, task.Message{Op: "start", Session: "s2", Turn: "t7", Prompt: "聊一句"}, chat, 10, false)
	if v5Looks(j, 2); j.Session != "busy" || j.Turn != "t7" || t3Merge(j) {
		t.Errorf("第 7 轮正干着，合并收下了=%v：%s", j.Gate.Done, v5Show(j))
	}
}

// 坏的开始一来就记着，不管它说的是哪一轮、是不是过去的事；到你按合并才问。
func TestEveryBadStartAsksOnce(t *testing.T) {
	for what, c := range map[string]struct {
		bad  task.Message
		born int64
	}{
		"缺原话，说的是早就结了的那一轮": {task.Message{Op: "start", Session: "s", Turn: "t5", InputError: "缺少 prompt"}, 99},
		"缺轮号，生得比那一轮停下还早":  {task.Message{Op: "start", Session: "s", Prompt: "聊", InputError: "缺少 turn_id 或 prompt_id"}, 1},
		"缺会话号": {task.Message{Op: "start", Turn: "t6", Prompt: "聊", InputError: "缺少 session_id"}, 99},
	} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			v6Post(j, task.Message{Op: "start", Session: "s", Turn: "t5", Prompt: "聊一句"}, j.Transcript, 0, true)
			v6Post(j, task.Message{Op: "stop", Session: "s", Turn: "t5"}, j.Transcript, 50, false)
			v6Post(j, c.bad, j.Transcript, c.born, false)
			if v5Looks(j, 2); len(j.Held) != 0 || j.Session != "idle" {
				t.Fatalf("还没有收不回来的事要做：停着 %v，%s", j.Held, v5Show(j))
			}
			if t3Merge(j) || !slices.Equal(j.Held, []string{"hook"}) {
				t.Fatalf("没问你就收下合并=%v，停着 %v", j.Gate.Done, j.Held)
			}
			g5Resume(t, j)
			if v5Looks(j, 1); !t3Merge(j) {
				t.Errorf("问过一次就够了：停着 %v，%s", j.Held, v5Show(j))
			}
		})
	}
}

// 别的会话报的停下，会话都不跟着切。没见过的会话：提醒一句，额度照记。见过的旧会话：切走以后才生的一样办，切走以前的丢，连提醒都没有。
func TestLateStopOfAnotherSession(t *testing.T) {
	for what, c := range map[string]struct {
		from string
		born int64
		kept bool
	}{"见过的旧会话，切走以前": {"s1", 7, false}, "见过的旧会话，切走以后": {"s1", 10, true}, "没见过的会话": {"s77", 10, true}} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			v6Post(j, task.Message{Op: "session", Session: "s1"}, j.Transcript, 5, false)
			v6Post(j, task.Message{Op: "session", Session: "s2"}, task.Dir+"chat2", 9, false)
			v6Post(j, task.Message{Op: "stop", Session: c.from, Turn: "t3", Error: "quota"}, task.Dir+"chat3", c.born, false)
			j.publish()
			if j.Gate.Quota != c.kept || (j.Warning != "") != c.kept || j.Thread != "s2" {
				t.Errorf("额度记了=%v，提醒 %q，会话 %q", j.Gate.Quota, j.Warning, j.Thread)
			}
		})
	}
}

// 裁判离开时攒了一批：切到 s2，又回 s，说了第 8 句。办第一条的时候，不许把第 8 轮先从记录里读出来、跟着切走结掉。
func TestABatchIsHandledInItsOwnTime(t *testing.T) {
	for what, bad := range map[string]string{"第 8 轮的开始好好的": "", "第 8 轮的开始是坏的": "缺少 prompt"} {
		for _, early := range []bool{false, true} {
			t.Run(what+map[bool]string{false: "", true: "，回来的会话消息见得到第 8 轮"}[early], func(t *testing.T) {
				j := t3Page(t)
				me := proc.Self()
				n, seen, zero := int64(0), int64(0), stampNow()
				put := func(m task.Message, chat, src string) {
					n++
					m.Launch, m.SeatGen, m.PID, m.Path, m.HookPID, m.HookBorn = 1, s10Gen, me.PID, chat, 99999999, me.Born+n
					raw := fields(m, map[string]any{})
					raw["source"], raw["ChatSize"], raw["Born"] = src, seen, zero+n
					saveIn(task.Dir+"in/"+task.Num(int(9-n))+".json", raw) // 文件名的次序倒过来：先后只看出生
				}
				size := func() int64 { i, err := os.Stat(j.Transcript); task.Must(err); return i.Size() }
				t3Chat(j, `{"type":"note"}`)
				put(task.Message{Op: "session", Session: "s2"}, task.Dir+"chat2", "clear")
				if early {
					t3Chat(j, `{"type":"start","turn":"t8","prompt":"聊一句"}`)
				}
				seen = size()
				put(task.Message{Op: "session", Session: "s"}, j.Transcript, "resume")
				if !early {
					t3Chat(j, `{"type":"start","turn":"t8","prompt":"聊一句"}`)
				}
				seen = size()
				put(task.Message{Op: "start", Session: "s", Turn: "t8", Prompt: "聊一句", InputError: bad}, j.Transcript, "")
				j.soon()
				j.input(task.Files("in"))
				v5Looks(j, 2)
				if bad != "" && early { // 开始坏了，回来那条又说见过第 8 轮：分不出是离开以前还是回来以后的，闸拦着、问人
					if t3Merge(j) || !slices.Contains(j.Held, "hook") {
						t.Errorf("第 8 轮的开始坏了，没问你就办，合并收下了=%v：%s", j.Gate.Done, v5Show(j))
					}
					return
				}
				if j.Session != "busy" || j.Turn != "t8" || t3Merge(j) {
					t.Errorf("第 8 轮正干着，合并收下了=%v：%s", j.Gate.Done, v5Show(j))
				}
			})
		}
	}
}

// 查不出文件身份，钩子留着；你改约定、按继续，排在它后面，不插队。暂停马上办。
func TestYourChangesWaitBehindAHookLeftOver(t *testing.T) {
	j := v5Seated(t)
	r5Look(j)
	v6Post(j, task.Message{Op: "start", Session: "s1", Turn: "t1", Prompt: hook.Note(j.Gate.Letter)}, j.Transcript, 0, true)
	task.Must(os.Chmod(mailDir(), 0))
	t.Cleanup(func() { os.Chmod(mailDir(), 0o700) })
	give := func(name string, m task.Message) {
		saveIn(task.Dir+"in/"+name+".json", m)
		j.soon()
		j.input(task.Files("in"))
	}
	me := proc.Self()
	give("1", task.Message{Op: "stop", Session: "s1", Turn: "t1", Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: 99999999, HookBorn: me.Born + 9, Path: j.Transcript})
	give("2", task.Message{Op: "contract", Args: []string{"2", "新约定"}})
	give("3", task.Message{Op: "pause"})
	give("4", task.Message{Op: "resume"})
	if j.Gate.Contract != 1 || j.Turn != "t1" || !j.Gate.Paused {
		t.Fatalf("停下还留着，约定、继续该排在后面，暂停该办了：约定第 %d 版，暂停=%v，%s", j.Gate.Contract, j.Gate.Paused, v5Show(j))
	}
	task.Must(os.Chmod(mailDir(), 0o700))
	if !v6Until(j, func() bool { return len(task.Files("in")) == 0 }) || j.Turn != "" || j.Gate.Contract != 2 || j.Gate.Paused {
		t.Errorf("查得出了，该先结轮、再换约定、再继续：剩 %v，约定第 %d 版，暂停=%v，%s", task.Files("in"), j.Gate.Contract, j.Gate.Paused, v5Show(j))
	}
}

// 查不出文件身份的那一眼，客户端退了：它留下的停下还没收，不能先换代。查得出了，先收、再结、再换。
func TestAClientLeavingWaitsForItsLastHook(t *testing.T) {
	j := v5Seated(t)
	r5Look(j)
	v6Post(j, task.Message{Op: "start", Session: "s1", Turn: "t1", Prompt: hook.Note(j.Gate.Letter)}, j.Transcript, 0, true)
	gen, me := j.Seats["dev"].Gen, proc.Self()
	gone := proc.ClientAt("dev", 1)
	gone.PID, gone.Born = 99999999, 1
	task.Save(hook.Path("dev", 1), gone)
	task.Must(os.Chmod(mailDir(), 0))
	t.Cleanup(func() { os.Chmod(mailDir(), 0o700) })
	saveIn(task.Dir+"in/1.json", task.Message{Op: "stop", Session: "s1", Turn: "t1", Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: 99999999, HookBorn: me.Born + 9, Path: j.Transcript, Error: "quota"})
	for range 2 { // 三眼都查不出是另一回事
		if err := task.Try(func() { v5Looks(j, 1) }); err != nil {
			t.Logf("这一眼没走完：%v", err)
		}
	}
	if j.Seats["dev"].Gen != gen || j.Turn != "t1" || j.Gate.Quota || len(task.Files("in")) != 1 {
		t.Fatalf("查不出的时候该等着：代 %s，额度用完=%v，剩 %v，%s", j.Seats["dev"].Gen, j.Gate.Quota, task.Files("in"), v5Show(j))
	}
	task.Must(os.Chmod(mailDir(), 0o700))
	if !v6Until(j, func() bool { return len(task.Files("in")) == 0 }) || !j.Gate.Quota || j.Turn != "" {
		t.Errorf("查得出了，该先收下它留的停下（额度用完），再结轮：额度用完=%v，剩 %v，%s", j.Gate.Quota, task.Files("in"), v5Show(j))
	}
}

// 裁判这时判不了的键放着，不挡后面的：后来的钩子照收、照办，攒成一批办也一样。
func TestAKeyHeldBackDoesNotHoldTheHooks(t *testing.T) {
	for _, batch := range []bool{false, true} {
		j := v5Seated(t)
		r5Look(j)
		j.WaitingLock = "host.lock" // 有人正在开格子：重开这时判不了
		saveIn(task.Dir+"in/1.json", task.Message{Op: "reopen", Args: []string{"plan"}})
		if !batch {
			j.input(task.Files("in"))
		}
		v6Post(j, task.Message{Op: "start", Session: "s1", Turn: "t1", Prompt: hook.Note(j.Gate.Letter)}, j.Transcript, 0, true)
		if left := task.Files("in"); len(left) != 1 || !strings.HasSuffix(left[0], "/1.json") {
			t.Fatalf("一批办=%v：该只剩那条重开，剩 %v", batch, left)
		}
		if j.Turn != "t1" || j.Session != "busy" {
			t.Errorf("一批办=%v：后来的开始该照办：%s", batch, v5Show(j))
		}
	}
}

// 提醒各撤各的：坏的停下，有一轮结掉就撤；坏的开始，哪一轮结掉都不撤，问过你、你按了继续才撤。
func TestRemindersAreLiftedForTheirOwnReason(t *testing.T) {
	j := t3Page(t)
	v6Short(t)
	seen := func(when string, want ...string) {
		t.Helper()
		j.publish()
		for _, s := range []string{"start 钩子", "stop 钩子"} {
			if got := slices.Contains(want, s[:len(s)-len(" 钩子")]); got != strings.Contains(j.Warning, s) {
				t.Errorf("%s：该挂着 %v，实际 %q", when, want, j.Warning)
			}
		}
	}
	v6Post(j, task.Message{Op: "start", Session: "s", Turn: "t5", Prompt: "聊一句"}, j.Transcript, 0, true)
	v6Post(j, task.Message{Op: "stop", Session: "s", InputError: "缺少 turn_id 或 prompt_id"}, j.Transcript, 3, false)
	t3Chat(j, `{"type":"start","turn":"t5","prompt":"聊一句"}`)
	t3Chat(j, `{"type":"end","turn":"t5","how":"done"}`)
	// 先读到结束，等两种提醒都看过再让 tick 结轮。一次完整的 tick
	// 可能就走完了宽限，那时停下提醒本来就该撤了。
	j.transcript(j.currentView())
	if j.Session != "grace" || j.Turn != "t5" {
		t.Fatalf("第 5 轮应已读到结束、还没结轮：%s", v5Show(j))
	}
	seen("第 5 轮读到结束", "stop")
	bad := g5Bad
	bad.Session, bad.Turn = "s", "t6"
	v6Post(j, bad, j.Transcript, 9, false)
	seen("两条都坏了", "start", "stop")
	if !v6Until(j, func() bool { return j.Session == "idle" }) || j.Turn != "" {
		t.Fatalf("第 5 轮没有按时结掉：%s", v5Show(j))
	}
	seen("第 5 轮等够了结掉", "start")
	v6Post(j, task.Message{Op: "stop", Session: "s", Turn: "t6"}, j.Transcript, 12, false)
	seen("第 6 轮停了", "start")
	if t3Merge(j) {
		t.Fatal("没问你就合并了")
	}
	g5Held(t, j, "按合并")
	g5Resume(t, j)
	g5Free(t, j, "按继续")
	seen("你看过、按了继续")
}

// 你在客户端里撤回一轮，会话号没变，记录换了一份文件（真的 Codex 就是这样）；裁判正好不在，那一轮的开始等满走了。
// 回来时那一轮已经做完，下一轮正干着，它的钩子还没到：新的那份从头读，看得见在忙，合并不能收。
func TestRewindIntoANewTranscriptDoesNotMerge(t *testing.T) {
	for what, moved := range map[string]bool{"换了一份记录": true, "还是原来那份（对照）": false} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			v6Short(t)
			chat := j.Transcript
			if moved {
				chat = task.Dir + "chat-after-rewind"
			}
			v6Post(j, task.Message{Op: "session", Session: "s"}, j.Transcript, 0, true)
			seen := int64(0) // 第 5 轮的开始起来的时候，那份记录有多长
			if i, err := os.Stat(chat); err == nil {
				seen = i.Size()
			}
			for _, line := range []string{`{"type":"start","turn":"t5","prompt":"换个说法"}`, `{"type":"end","turn":"t5","how":"done"}`, `{"type":"start","turn":"t6","prompt":"接着改"}`} {
				v6Line(t, chat, line)
			}
			v6Post(j, task.Message{Op: "start", Session: "s", Turn: "t5", Prompt: "换个说法", ChatSize: &seen}, chat, 1, false)
			v5Looks(j, 2)
			if t3Merge(j) || j.Session != "busy" || j.Turn != "t6" {
				t.Fatalf("第 6 轮正干着，合并收下了=%v：%s", j.Gate.Done, v5Show(j))
			}
			v6Line(t, chat, `{"type":"end","turn":"t6","how":"done"}`)
			if !v6Until(j, func() bool { return j.Session == "idle" }) || !t3Merge(j) {
				t.Errorf("第 6 轮停了，该收下合并：%s", v5Show(j))
			}
		})
	}
}
