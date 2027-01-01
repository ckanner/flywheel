package main

import (
	"bytes"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第三次中途评审（2026-12-21）查出来的。

// P03（就是 1a）：旧一代 dev1 写下“开始”就崩，没人读到；裁判换了座位，dev2 登记时带着分界接手。
// 裁判回来读对话记录：分界之前的开始归 dev1，当场了结；不能挂在 man3 名下一直忙。（评审写的复现，原样收进来）
func TestHandoverSettlesOldTurn(t *testing.T) {
	j := handover(t, `{"type":"start","turn":"t1","prompt":"旧一代"}`+"\n")
	if j.Turn != "" || j.Session == "busy" {
		t.Fatalf("旧一代的开始挂到了新一代名下：%s/%s，会话 %s", j.TurnGen, j.Turn, j.Session)
	}
	t3Chat(j, `{"type":"start","turn":"t1","prompt":"新一代从头数，用了同一个号"}`)
	if j.transcript(j.view); j.Turn != "t1" || j.TurnGen != "dev2" {
		t.Fatalf("新一代自己开的那一轮没认出来：%s/%s，会话 %s", j.TurnGen, j.Turn, j.Session)
	}
}

// handover 旧一代客户端写下 left、裁判还没读，它就没了；新一代接回同一个会话，它起来的时候那些已经写着了。
func handover(t *testing.T, left string) *runner {
	t.Helper()
	j := newJudge(t)
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	j.record("restart", facts{})
	j.record("step", facts{Code: j.snapshot().Code})
	seen := int64(0)
	for _, gen := range []task.Generation{"dev1", "dev2"} {
		s11Seat(j, gen)
		me := proc.Self()
		saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "session", Source: "resume", Launch: 1, SeatGen: gen, Session: "s", Path: task.Dir + "chat",
			ChatSize: &seen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born})
		j.soon()
		if j.input(task.Files("in")); j.Thread != "s" || j.Transcript != task.Dir+"chat" {
			t.Fatalf("没摆成要验的样子：%s 的会话没认下：%s", gen, v5Show(j))
		}
		if gen == "dev1" {
			task.Put(j.Transcript, []byte(left), 0o600)
			seen = int64(len(left))
		}
	}
	return j
}

// P03：换代处旧一代留下半行，新一代接着写。两截拼起来恰好是一句完整的“开始”，也不能算成谁的一轮。
func TestHalfLineAcrossSeatChange(t *testing.T) {
	j := handover(t, `{"type":"start","turn":"t9",`)
	t3Chat(j, `"prompt":"两代拼出来的"}`)
	task.Try(func() { j.transcript(j.view) })
	if j.Turn == "t9" {
		t.Fatalf("旧一代的半行和新一代的后半截拼成了一轮：%s/%s", j.TurnGen, j.Turn)
	}
}

// P08：对话记录变短了（截断、换成了一份更短的）。说清楚以后，你按了继续要有路走，不能每一眼都同样报错、永远停着。
func TestShorterTranscriptHasWayOut(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	task.Put(j.Transcript, []byte(`{"type":"start","turn":"t1","prompt":"你帮我看看"}`+"\n"+`{"type":"end","turn":"t1","how":"done"}`+"\n"), 0o600)
	j.tick()
	task.Put(j.Transcript, []byte(`{"type":"start","turn":"t2","prompt":"短"}`+"\n"), 0o600) // 比读到的位置短
	// Re-reading the same change immediately is still one observation.
	j.tick()
	if j.Gate.Paused || j.issues["对话记录"].count != 1 {
		t.Fatal("第一次变短的记录没有先留下提醒")
	}
	for i := 1; i < readLimit; i++ {
		time.Sleep(time.Second + 10*time.Millisecond)
		j.tick()
	}
	if !j.Gate.Paused || !strings.Contains(j.Problem, j.Transcript) {
		t.Fatalf("没摆成要验的样子：变短了没说出来，%q", j.Problem)
	}
	saveIn(task.Dir+"in/r.json", task.Message{Op: "resume"})
	j.input(task.Files("in"))
	for range 2 * readLimit {
		j.tick()
	}
	if j.Gate.Paused || slices.Contains(j.Held, "read") {
		t.Fatalf("看过、按了继续，还是停在变短的对话记录上：%q", j.Problem)
	}
	s4Same(t, j)
}

// P08：对话记录很长（超过一次读的上限）。读过的部分不再算进上限，接着读得下去，不停。
func TestLongTranscriptKeepsGoing(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	line := `{"type":"say","text":"` + strings.Repeat("话", 340) + `"}` + "\n"
	big := bytes.Repeat([]byte(line), task.ChatLimit/len(line)+64) // 比上限多一截
	big = append(big, []byte(`{"type":"start","turn":"tail","prompt":"最后一句"}`+"\n")...)
	task.Put(j.Transcript, big, 0o600)
	for range 2 * readLimit {
		j.tick()
	}
	if slices.Contains(j.Held, "read") || j.Turn != "tail" {
		t.Fatalf("对话记录过了 %d 字节，就读不下去了：停着 %v，读到的一轮 %q，%q", task.ChatLimit, j.Held, j.Turn, j.Problem)
	}
}

// P01：座位进程活着、拿到了 .fw/dev.lock 以后才慢（重放、收旧组、等守护），过了 ms.seat：只提醒，不停在 read 上。（评审写的复现）
func TestSlowSeatHoldingLockDoesNotPause(t *testing.T) {
	j := newJudge(t)
	task.Config.MS.Seat = 300
	t.Cleanup(func() { task.Config.MS.Seat = 0 })
	task.Config.Dev = task.Client{Door: "codex", Command: []string{"/usr/bin/true"}}
	j.h = &host.Host{Mode: "none"}
	j.record("restart", facts{})
	j.record("launch", facts{ID: "dev", Gen: "g1"})
	task.Save(task.Generation("g1").Starting(), proc.Self()) // 起动的那个进程活着
	task.Mk(task.Config.Tree + "/.fw")
	held := proc.MustLock(task.Config.Tree+"/.fw/dev.lock", time.Time{})
	defer held.Close()
	for range 4 {
		j.clients(map[string]bool{})
		time.Sleep(100 * time.Millisecond)
	}
	if slices.Contains(j.Held, "read") {
		t.Fatalf("座位只是起得慢（还拿着锁），任务被停在 read：%q", j.Problem)
	}
}

// P07：“旧的那格没有回执”这句提醒，你按了继续或者找回，就算看过了，要清掉；不能永远挂在现状里。
func TestNoticeClearedOnResume(t *testing.T) {
	j := s4Judge(t)
	j.h.Notice = "旧的那格没有回执，飞轮不关，请自己看一眼"
	j.h.Save()
	j.record("ctl.pause", facts{ID: "p", Message: &task.Message{Op: "pause"}})
	saveIn(task.Dir+"in/r.json", task.Message{Op: "resume"})
	j.input(task.Files("in"))
	if n := host.Load().Notice; n != "" {
		t.Fatalf("按了继续，那句提醒还在：%q", n)
	}
}
