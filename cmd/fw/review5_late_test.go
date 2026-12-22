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

// 迟到的、对不上的钩子和记录，不能翻动正干着的那一轮，也不能替坏了的开始作证。随机对拍排不出这几样，单独摆。

// v6Post 递一条钩子。born 是它比客户端晚生多少；alive 说它还等着。
func v6Post(j *runner, m task.Message, chat string, born int64, alive bool) {
	me := proc.Self()
	m.Launch, m.SeatGen, m.PID, m.Path = 1, s10Gen, me.PID, chat
	if m.HookPID, m.HookBorn = 99999999, me.Born+born; alive {
		m.HookPID, m.HookBorn = me.PID, me.Born
	}
	task.Save(task.Dir+"in/"+task.Token()+".json", m)
	j.nextRetry = 0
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

// 第 5 轮记录里已经结束、正等它停下，第 6 轮坏了的开始到了。第 5 轮等够了，说明不了第 6 轮停了。
func TestAnotherTurnEndingDoesNotVouchForTheBadStart(t *testing.T) {
	for what, bad := range map[string]task.Message{
		"缺原话":  {Op: "start", Session: "s", Turn: "t6", InputError: "缺少 prompt"},
		"缺轮号":  {Op: "start", Session: "s", Prompt: "聊", InputError: "缺少 turn_id 或 prompt_id"},
		"缺会话号": {Op: "start", Turn: "t6", Prompt: "聊", InputError: "缺少 session_id"},
	} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			v6Short(t)
			v6Post(j, task.Message{Op: "start", Session: "s", Turn: "t5", Prompt: "聊一句"}, j.Transcript, 0, true)
			t3Chat(j, `{"type":"start","turn":"t5","prompt":"聊一句"}`)
			t3Chat(j, `{"type":"end","turn":"t5","how":"done"}`)
			v5Looks(j, 1)
			v6Post(j, bad, j.Transcript, 9, false)
			if !v6Until(j, func() bool { return j.Session == "idle" }) {
				t.Fatalf("没摆成：第 5 轮等够了该闲下来：%s", v5Show(j))
			}
			if t3Merge(j) || !slices.Equal(j.Held, []string{"hook"}) {
				t.Fatalf("第 6 轮说不定正干着，没问你就收下合并=%v，停着 %v", j.Gate.Done, j.Held)
			}
			t3Chat(j, `{"type":"start","turn":"t6","prompt":"聊"}`)
			if v5Looks(j, 1); j.Session != "busy" || !slices.Equal(j.Held, []string{"hook"}) {
				t.Errorf("记录里看见第 6 轮在忙，闸还该落着：停着 %v，%s", j.Held, v5Show(j))
			}
			t3Chat(j, `{"type":"end","turn":"t6","how":"done"}`)
			if !v6Until(j, func() bool { return len(j.Held) == 0 }) || !t3Merge(j) {
				t.Errorf("第 6 轮等够了，闸该自己开、合并收得下：停着 %v，%s", j.Held, v5Show(j))
			}
		})
	}
}

// 什么算“它停了”：晚生的停下、清空报的会话消息算；早生的停下晚收到不算；坏开始比最近一条停下还早，说的是过去的事，不留闸。
func TestWhatVouchesForTheBadStart(t *testing.T) {
	for what, c := range map[string]struct {
		before, after *task.Message
		bBorn, aBorn  int64
		asks          bool
	}{
		"后来的停下，别的一轮":  {nil, &task.Message{Op: "stop", Turn: "t9"}, 0, 60, false},
		"早生的停下，晚收到":   {nil, &task.Message{Op: "stop", Turn: "t4"}, 0, 40, true},
		"后来的会话消息":     {nil, &task.Message{Op: "session"}, 0, 60, false},
		"后来的停下也坏了":    {nil, &task.Message{Op: "stop", Turn: "t9", InputError: "缺少 session_id"}, 0, 60, true},
		"坏开始比最近的停下还早": {&task.Message{Op: "stop", Turn: "t9"}, nil, 60, 0, false},
		"坏开始和最近的停下同刻": {&task.Message{Op: "stop", Turn: "t9"}, nil, 50, 0, true},
	} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			send := func(m *task.Message, born int64) {
				if m != nil {
					m := *m
					m.Session = "s"
					v6Post(j, m, j.Transcript, born, false)
				}
			}
			send(c.before, c.bBorn)
			send(&g5Bad, 50)
			send(c.after, c.aBorn)
			v5Looks(j, 1)
			if did := t3Merge(j); did == c.asks || slices.Equal(j.Held, []string{"hook"}) != c.asks {
				t.Errorf("该先问你=%v；合并收下了=%v，停着 %v：%s", c.asks, did, j.Held, v5Show(j))
			}
		})
	}
}

// 见过的旧会话迟到的停下，额度也不认，连提醒都没有；从没见过的会话报的，额度照认、提醒一句。
func TestLateStopOfAnotherSession(t *testing.T) {
	for what, known := range map[string]bool{"见过的旧会话": true, "没见过的会话": false} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			v6Post(j, task.Message{Op: "session", Session: "s1"}, j.Transcript, 5, false)
			v6Post(j, task.Message{Op: "session", Session: "s2"}, task.Dir+"chat2", 9, false)
			from := map[bool]string{true: "s1", false: "s77"}[known]
			v6Post(j, task.Message{Op: "stop", Session: from, Turn: "t3", Error: "quota"}, task.Dir+"chat3", 10, false)
			j.publish()
			if j.Gate.Quota == known || (j.Warning == "") != known {
				t.Errorf("额度记了=%v，提醒 %q", j.Gate.Quota, j.Warning)
			}
		})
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
		task.Save(task.Dir+"in/"+name+".json", m)
		j.nextRetry = 0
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

// 提醒各撤各的：坏的停下，有一轮结掉就撤；坏的开始，别的轮结掉不撤，按继续、等到它停了才撤。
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
	v5Looks(j, 1)
	bad := g5Bad
	bad.Session, bad.Turn = "s", "t6"
	v6Post(j, bad, j.Transcript, 9, false)
	seen("两条都坏了", "start", "stop")
	v6Until(j, func() bool { return j.Session == "idle" })
	seen("第 5 轮等够了结掉", "start")
	v6Post(j, task.Message{Op: "stop", Session: "s", Turn: "t6"}, j.Transcript, 12, false)
	seen("第 6 轮停了")
}
