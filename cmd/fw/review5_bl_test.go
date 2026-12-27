package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 会话程序第一段的评审查出来的（BL01、BL02、BL05），和接线以后端到端查出来的一处。

// 停下的钩子先到、开始的钩子没来、开始那一行随后才写：它早停过了，过了宽限就是闲着，不能一直算忙。
func TestStopBeforeItsLineIsNotStillBusy(t *testing.T) {
	task.Config.MS.Grace = 50
	t.Cleanup(func() { task.Config.MS.Grace = 0 })
	j := s4Judge(t)
	task.Config.MS.Grace = 50
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	task.Put(j.Transcript, nil, 0o600)
	t3Hook(j, task.Message{Op: "session", Session: "s"})
	t3Hook(j, task.Message{Op: "stop", Turn: "t1"})
	t3Chat(j, `{"type":"start","turn":"t1","prompt":"早先聊的"}`)
	if j.transcript(j.view); j.Session == "idle" && j.Turn != "" {
		t.Fatalf("没摆成要验的样子：%s", v5Show(j))
	}
	for end := time.Now().Add(3 * time.Second); j.Turn != "" && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		j.tick()
	}
	if j.Turn != "" || j.Session != "idle" {
		t.Errorf("停下早就到了，过了宽限还说在忙：%s", v5Show(j))
	}
	s4Same(t, j)
}

// 上一眼看的是哪一份代码：重放出来的、再来一条不相干的停下以后的，都是最近看的那一份，不退回更早的。
func TestLastLookIsTheLatestAfterReplay(t *testing.T) {
	j := s4Judge(t)
	task.Put(task.Config.Tree+"/code", []byte("旧码"), 0o600)
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	task.Put(j.Transcript, nil, 0o600)
	t3Hook(j, task.Message{Op: "start", Turn: "t1", Prompt: "早先聊的"})
	t3Hook(j, task.Message{Op: "stop", Turn: "t1"}) // 结轮，看了一眼旧码
	was := j.view
	task.Put(task.Config.Tree+"/code", []byte("新码"), 0o600)
	v := j.snapshot()
	j.record("step", facts{Code: v.Code, Table: v.Table})
	if was == v || j.view != v {
		t.Fatalf("没摆成要验的样子：原来 %+v，现在 %+v，看的是 %+v", was, v, j.view)
	}
	if again := replay(false); again.view != v {
		t.Errorf("重放出来上一眼看的是 %+v，活着时是 %+v", again.view, v)
	}
	t3Hook(j, task.Message{Op: "stop", Turn: "别处的", Session: "没听说过的会话"})
	if j.view != v {
		t.Errorf("来了一条不相干的停下，上一眼退回了 %+v，该是 %+v", j.view, v)
	}
}

// 座位开出去几时开始等的不进流水，可是走一步会话不能把它清零：不然每一眼都从头等，三十秒的期限永远到不了。
func TestSessionStepKeepsTheSeatClock(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	at := time.Now().Add(-20 * time.Second)
	j.Seats["dev"].Since = at
	t3Hook(j, task.Message{Op: "session", Session: "s1"})
	t3Hook(j, task.Message{Op: "stop", Turn: "没见过的"})
	if now := j.Seats["dev"].Since; !now.Equal(at) {
		t.Errorf("走了两步会话，座位从 %v 开始等的，变成了 %v", at, now)
	}
}

// 升档、分段、你选了换新会话：起的是新会话，不接回旧的。同一个启动号关了再开，才接回原来那个。
func TestNewLaunchStartsItsOwnConversation(t *testing.T) {
	for _, fresh := range []bool{true, false} {
		t.Run(map[bool]string{true: "换了启动号", false: "同一个启动号再开（对照）"}[fresh], func(t *testing.T) {
			j := v5Stuck(t)
			n := j.Gate.Launch
			if o := (sessionObs{Gen: j.Seats["dev"].Gen, Launch: n, Now: nowMoment()}); j.Isolated { // 上一回升档的隔离，到新客户端坐下为止
				j.record("exited", facts{Session: &sessionStepData{Event: sessionEvent{Kind: "exited"}, Obs: o}})
			}
			me := proc.Self()
			me.SeatGen = j.Seats["dev"].Gen
			task.Save(task.Dir+"seats/dev-"+task.Num(n)+".json", proc.Client{Record: me, Launch: n})
			chat := task.Dir + "chat"
			task.Put(chat, nil, 0o600)
			saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "session", Source: "startup", Launch: n, SeatGen: me.SeatGen, Session: "旧会话", Path: chat,
				PID: me.PID, HookPID: me.PID, HookBorn: me.Born})
			j.soon()
			if j.input(task.Files("in")); j.Thread != "旧会话" {
				t.Fatalf("没摆成要验的样子：会话号是 %q，%s", j.Thread, v5Show(j))
			}
			side := map[bool]string{true: "fresh", false: "keep"}[fresh]
			t3Ask(t, j, "decide", task.Num(j.Gate.Wait.ID), side)
			if (j.Gate.Launch != n) != fresh {
				t.Fatalf("没摆成要验的样子：选了 %s，启动号从 %d 到 %d", side, n, j.Gate.Launch)
			}
			task.Remove(task.Dir + "seats/dev-" + task.Num(n) + ".json") // 旧客户端没了
			v5Seat(t, j)
			if (j.Thread == "") != fresh || fresh && strings.Contains(j.herePath(), "chat") {
				t.Errorf("新开的那一格要接回的会话是 %q，记录是 %q；换了启动号=%v", j.Thread, j.herePath(), fresh)
			}
			s4Same(t, j)
		})
	}
}

// 几个人差不多同时按暂停，先按的后到：已经因为你按的暂停停着，就是收下了。“早就按过继续了”只说给比继续早按的那一下。
func TestLatePauseIsRefusedOnlyByAResume(t *testing.T) {
	j := s4Judge(t)
	at := stampNow()
	for i, c := range []struct {
		op   string
		born int64
		want string
	}{
		{"pause", at + 20, ""},
		{"pause", at + 10, ""},
		{"resume", at + 40, ""},
		{"pause", at + 30, "早就按过继续了"},
	} {
		if got := ask(t, j, fmt.Sprintf("%d.json", i), task.Message{Op: c.op, Born: c.born, Boot: stampBoot()}); got != c.want {
			t.Errorf("%s（按在 %d）答的是 %q，该是 %q", c.op, c.born-at, got, c.want)
		}
	}
	if slices.Contains(j.Held, "user") {
		t.Error("比继续早按的暂停，把它又停住了")
	}
	s4Same(t, j)
}

// 坏的钩子也先读它起来以前写下的：缺了号的停下来的时候，前一轮早写完了，后一轮正开着。
// 先收钩子、再读那几行，提醒会跟着前一轮的收场一起消掉，这一轮停没停就没人告诉你了。
func TestBadHookReadsWhatCameBeforeIt(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	task.Put(j.Transcript, nil, 0o600)
	t3Hook(j, task.Message{Op: "session", Session: "s"})
	t3Chat(j, `{"type":"start","turn":"t1","prompt":"早先聊的"}`)
	t3Chat(j, `{"type":"end","turn":"t1"}`)
	t3Chat(j, `{"type":"start","turn":"t2","prompt":"又聊了一句"}`)
	t3Hook(j, task.Message{Op: "stop", Session: "s"})
	if j.Turn != "t2" {
		t.Fatalf("没摆成要验的样子：%s", v5Show(j))
	}
	if !strings.Contains(j.HookProblem, "stop 钩子") || !strings.Contains(j.HookProblem, "再说一句话") {
		t.Errorf("缺了号的停下，该提醒你这一轮可能已经停了：%s", v5Show(j))
	}
	s4Same(t, j)
}

// 往回找一轮，上限正好落在行首：那一整行翻到了，碰到的是别的轮就停，不算看不清、不多问你一次。落在一行中间的，半行才不算。
func TestLookingBackKeepsAWholeLine(t *testing.T) {
	last := `{"type":"start","turn":"t2","prompt":"又聊了一句"}` + "\n"
	long := func(n int) string { // 一轮中间很长的一行，连换行一共 n 个字节
		head, tail := `{"type":"more","text":"`, `"}`+"\n"
		return head + strings.Repeat("x", n-len(head)-len(tail)) + tail
	}
	for what, c := range map[string]struct {
		more int // 那一行多长
		asks bool
	}{"正好一整行": {int(task.ChatBack()) - len(last), false}, "差一个字节": {int(task.ChatBack()) - len(last) + 1, true}} {
		t.Run(what, func(t *testing.T) {
			j := s4Judge(t)
			j.record("step", facts{Code: j.snapshot().Code})
			s10Seat(j, proc.Self())
			j.Transcript = task.Dir + "chat"
			task.Put(j.Transcript, nil, 0o600)
			t3Hook(j, task.Message{Op: "session", Session: "s"})
			chat := task.Dir + "chat2"
			task.Put(chat, []byte(`{"type":"start","turn":"t1","prompt":"早先聊的"}`+"\n"+last+long(c.more)), 0o600)
			size := r7Size(chat)
			v6Post(j, task.Message{Op: "session", Session: "s2", Source: "resume", ChatSize: &size}, chat, 1, true)
			v6Post(j, task.Message{Op: "start", Session: "s2", Turn: "t3", Prompt: "第三句", ChatSize: &size}, chat, 2, false)
			// Prefix verification may consume part of the first batch. The
			// pending lookback must finish with one full batch and never release early.
			if j.TailPending {
				if j.Warning == "" {
					t.Fatal("核对未完没有提示")
				}
				j.tick()
			}
			if j.TailPending {
				t.Fatal("给足一轮仍未完成回查")
			}
			if j.Thread != "s2" {
				t.Fatalf("没摆成要验的样子：%s", v5Show(j))
			}
			if got := strings.Contains(j.HookProblem, "start 钩子"); got != c.asks {
				t.Errorf("看不清=%v，该是 %v：%s", got, c.asks, v5Show(j))
			}
			if c.asks && !strings.Contains(j.HookProblem, "看不清") {
				t.Errorf("问你一次，没说为什么问：%q", j.HookProblem)
			}
		})
	}
}
