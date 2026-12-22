package main

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/task"
)

// 钩子缺了该有的字段，就等于它没来，外加一句提醒。会话只有闲着、忙、刚停下三种，没有“说不清”。

var badHooks = map[string]task.Message{
	"开始缺轮号":         {Op: "start", InputError: "缺少 turn_id 或 prompt_id"},
	"开始缺原话":         {Op: "start", Turn: "t1", InputError: "缺少 prompt"},
	"开始缺会话号":        {Op: "start", Turn: "t1", InputError: "缺少 session_id"},
	"停下缺轮号":         {Op: "stop", InputError: "缺少 turn_id 或 prompt_id"},
	"停下缺会话号":        {Op: "stop", Turn: "t1", InputError: "缺少 session_id"},
	"停下缺轮号，说额度用完":   {Op: "stop", Error: "quota", InputError: "缺少 turn_id 或 prompt_id"},
	"开始缺原话，报着另一个会话": {Op: "start", Turn: "t1", Session: "s77", InputError: "缺少 prompt"},
}

// 来没来过这一条，别的都要一模一样：不认轮、不验信、不结轮、不认额度。没有收不回来的事要做，也就不停下叫人。
func TestBadHookIsAsIfItNeverCame(t *testing.T) {
	scenes := map[string]func(j *runner){
		"闲着":        func(*runner) {},
		"钩子报了开始":    func(j *runner) { t3Hook(j, task.Message{Op: "start", Turn: "t1", Prompt: "聊一句"}) },
		"只有记录报了开始":  func(j *runner) { t3Chat(j, `{"type":"start","turn":"t1","prompt":"聊一句"}`); v5Looks(j, 1) },
		"信敲过，还没人收到": nil,
	}
	for where, scene := range scenes {
		for what, bad := range badHooks {
			t.Run(where+"/"+what, func(t *testing.T) {
				after := func(came bool) (*runner, string) {
					var j *runner
					if m := bad; scene == nil {
						j = v5Seated(t)
						r5Look(j)
						m.Prompt = hook.Note(j.Gate.Letter)
						if came {
							t3Hook(j, m)
						}
					} else {
						j = t3Page(t)
						if scene(j); came {
							t3Hook(j, m)
						}
					}
					v5Looks(j, 5)
					b, err := json.Marshal([]any{outerState(j), j.Turn, j.Held, j.Problem})
					task.Must(err)
					return j, string(b)
				}
				_, want := after(false)
				j, got := after(true)
				if got != want {
					t.Errorf("和它没来不一样：\n没来 %s\n来了 %s", want, got)
				}
				// 提醒：点名是哪种钩子、缺了什么；停下的另写一句要是真停了怎么办
				says := []string{bad.Op, bad.InputError}
				if bad.Error != "" { // 它带着的也原样写出来：人来看的时候，真正的原因可能就在这里
					says = append(says, bad.Error)
				}
				if bad.Session != "" {
					says = append(says, bad.Session)
				}
				if bad.Op == "stop" {
					says = append(says, "再说一句")
				}
				warned := func(when string) {
					t.Helper()
					for _, s := range says {
						if !strings.Contains(j.Warning, s) {
							t.Errorf("%s，提醒里没有 %q：%q", when, s, j.Warning)
						}
					}
				}
				warned("看了五眼")
				if n := len(v5Events("hook.bad", bad.InputError)); n != 1 {
					t.Errorf("流水里该记一条 hook.bad，记了 %d 条", n)
				}
				j = r5Next(j)
				j.publish()
				warned("换了裁判")
				t3Hook(j, task.Message{Op: "start", Turn: "t9", Prompt: "再说一句"})
				j.publish()
				if scene != nil && where == "闲着" {
					warned("新的一轮还没停")
				}
				t3Hook(j, task.Message{Op: "stop", Turn: "t9"})
				j.publish()
				if j.Warning != "" || j.Session != "idle" {
					t.Errorf("一轮好好停下了，提醒还挂着：%q，会话 %s", j.Warning, j.Session)
				}
			})
		}
	}
}

// 坏钩子接连来，后一条不能把前一条带着的话顶掉；一模一样的只写一次。
func TestHookRemindersDoNotReplaceEachOther(t *testing.T) {
	j := t3Page(t)
	t3Hook(j, badHooks["停下缺轮号，说额度用完"])
	for range 2 {
		t3Hook(j, badHooks["开始缺原话，报着另一个会话"])
	}
	j.publish()
	if !strings.Contains(j.Warning, "quota") || strings.Count(j.Warning, "s77") != 1 {
		t.Errorf("该看得到额度用完，和另一个会话号一次：%q", j.Warning)
	}
}

// 会话换了，钩子都是坏的：裁判只当信没送到，敲三回还没人收，规格来叫你，叫的时候提醒还在。
func TestCallingYouCarriesTheHookReminder(t *testing.T) {
	j := v5Seated(t)
	r5Look(j)
	task.Config.MS.Lost = 1
	t.Cleanup(func() { task.Config.MS.Lost = 0 })
	t3Hook(j, task.Message{Op: "start", Turn: "1", Prompt: hook.Note(j.Gate.Letter), InputError: "缺少 session_id"})
	for range 40 {
		if j.Gate.Wait != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
		v5Looks(j, 1)
	}
	if w := j.Gate.Wait; w == nil || w.Arg != "nodoor" {
		t.Fatalf("该来叫你，说信没人收：%s", v5Show(j))
	}
	j.publish()
	if !strings.Contains(j.Warning, "缺少 session_id") {
		t.Errorf("叫你的时候没带上钩子的事：%q", j.Warning)
	}
}

// 开始的钩子字段齐全，可是等满走了，记录里还没有这一轮：这一眼的合并先放着，重读过记录再办。
func TestMergeWaitsForAStartNobodyHeard(t *testing.T) {
	for what, wrote := range map[string]bool{"记录里真有这一轮": true, "一直没有": false} {
		t.Run(what, func(t *testing.T) {
			j := t3Page(t)
			gone := task.Message{Op: "start", Turn: "t1", Prompt: "聊一句", Session: "s", Launch: 1, SeatGen: s10Gen, PID: os.Getpid(), HookPID: 99999999, HookBorn: 1, Path: j.Transcript}
			task.Save(task.Dir+"in/a.json", gone)
			task.Save(task.Dir+"in/b.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
			j.nextRetry = 0
			j.input(task.Files("in"))
			if j.Gate.Done {
				t.Fatal("还没重读记录就合并了")
			}
			if wrote {
				t3Chat(j, `{"type":"start","turn":"t1","prompt":"聊一句"}`)
			}
			v5Looks(j, 3)
			if j.Gate.Done == wrote {
				t.Errorf("重读过记录以后，合并收下了=%v：%s", j.Gate.Done, v5Show(j))
			}
		})
	}
}

// 结轮的时候查不出盘上有没有还没办的问题：停下的消息留着，什么都不动；查得出了就结，只结一次。
func TestTurnWaitsUntilRequestsCanBeLookedUp(t *testing.T) {
	j := v5Seated(t)
	r5Look(j)
	t3Hook(j, task.Message{Op: "start", Session: "s1", Turn: "t1", Prompt: hook.Note(j.Gate.Letter)})
	v5Write(j, "question", "q1", "问一句")
	task.Must(os.Chmod(mailDir(), 0))
	mend := func() { task.Must(os.Chmod(mailDir(), 0o700)) }
	err := task.Try(func() { t3Hook(j, task.Message{Op: "stop", Session: "s1", Turn: "t1"}) })
	left, turn, tries := len(task.Files("in")), j.Turn, j.Gate.Letter.Tries
	mend()
	if left != 1 || turn != "t1" || tries != 0 {
		t.Fatalf("查不出就先放着：收件里剩 %d 条，轮 %q，没回执 %d 次，%v", left, turn, tries, err)
	}
	for end := time.Now().Add(4 * time.Second); len(task.Files("in")) != 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		v5Looks(j, 1) // 读不了的，隔一秒才再看
	}
	v5Looks(j, 3)
	if len(task.Files("in")) != 0 || j.Turn != "" || j.Gate.Letter.Tries != 0 || !v5Taken(j, "question", "问一句") {
		t.Errorf("查得出了，该结轮、摆题：收件里剩 %d 条，%s，信 %+v", len(task.Files("in")), v5Show(j), j.Gate.Letter)
	}
}

// g5Held 看它是不是因为坏了的开始停着，话里有没有把要紧的说全。
func g5Held(t *testing.T, j *runner, when string) {
	t.Helper()
	j.publish()
	if !slices.Equal(j.Held, []string{"hook"}) || !j.Gate.Paused {
		t.Fatalf("%s：该停下来问你，停着 %v：%s", when, j.Held, v5Show(j))
	}
	for _, s := range []string{"start", "缺少 prompt", "请看一眼开发那一格", "在忙就等它停", "空着就按继续"} {
		if all := j.Warning + j.Problem + j.Line; !strings.Contains(all, s) {
			t.Errorf("%s：话里没有 %q：%q", when, s, all)
		}
	}
	if !j.Needs {
		t.Errorf("%s：没标成要你管", when)
	}
}

func g5Free(t *testing.T, j *runner, when string) {
	t.Helper()
	j.publish()
	if len(j.Held) != 0 || j.Gate.Paused || j.HookProblem != "" || strings.Contains(j.Warning, "缺少 prompt") {
		t.Errorf("%s：该接着走，提醒也撤掉，停着 %v，提醒 %q", when, j.Held, j.Warning)
	}
}

var g5Bad = task.Message{Op: "start", Turn: "t1", InputError: "缺少 prompt"}

// 坏的是一轮开始，交付页摆着：你按合并、点头、返工，先停下来问你一次。它停了，自己接着走；你按继续，也接着走。
func TestBadStartAsksBeforeYouAct(t *testing.T) {
	for _, op := range []string{"merge", "ack", "rework"} {
		for how, ends := range map[string]bool{"按继续": true, "它停了": true, "记录里结束又等够了": true, "停下也坏了": false, "早就结了的那一轮又停一次": false, "换了裁判": false} {
			t.Run(op+"/"+how, func(t *testing.T) {
				j := t3Page(t)
				t3Hook(j, task.Message{Op: "start", Turn: "t0", Prompt: "早先聊的"})
				t3Hook(j, task.Message{Op: "stop", Turn: "t0"})
				if op == "ack" {
					j.Gate.Rework["7"] = nil
				}
				press := func() {
					args := map[string][]string{"merge": {}, "ack": {"7"}, "rework": {"再改改"}}[op]
					task.Save(task.Dir+"in/"+task.Token()+".json", task.Message{Op: op, Args: append([]string{task.Num(j.Gate.Wait.ID)}, args...)})
					j.nextRetry = 0
					j.input(task.Files("in"))
				}
				did := func() bool { return j.Gate.Done || j.Gate.Wait == nil || j.Gate.Rework["7"] != nil }
				t3Hook(j, g5Bad)
				v5Looks(j, 2)
				if len(j.Held) != 0 {
					t.Fatalf("还没有收不回来的事要做，就停下了：%v", j.Held)
				}
				press()
				if did() {
					t.Fatalf("没问你就办了：%s", v5Show(j))
				}
				g5Held(t, j, "按了 "+op)
				switch how {
				case "按继续":
					t3Ask(t, j, "resume")
				case "它停了":
					t3Hook(j, task.Message{Op: "stop", Turn: "t1"})
				case "记录里结束又等够了":
					v6Short(t)
					t3Chat(j, `{"type":"start","turn":"t1","prompt":"聊一句"}`)
					v5Looks(j, 2)
					g5Held(t, j, "记录里看到它在忙")
					t3Chat(j, `{"type":"end","turn":"t1","how":"done"}`)
					for end := time.Now().Add(3 * time.Second); len(j.Held) != 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
						v5Looks(j, 1)
					}
				case "停下也坏了":
					t3Hook(j, task.Message{Op: "stop", Turn: "t1", InputError: "缺少 session_id"})
				case "早就结了的那一轮又停一次":
					t3Hook(j, task.Message{Op: "stop", Turn: "t0"})
				case "换了裁判":
					j = r5Next(j)
				}
				v5Looks(j, 2)
				if !ends {
					g5Held(t, j, how)
					return
				}
				g5Free(t, j, how)
				if press(); !did() {
					t.Errorf("%s 以后再按 %s，该收下：%s", how, op, v5Show(j))
				}
			})
		}
	}
}

// 场面甲：检查没过、没进展，要换启动号收掉客户端，可是来过一条坏了的开始。先问你，客户端不动。
func TestBadStartAsksBeforeUpgrade(t *testing.T) {
	j := v5Seated(t)
	r5Look(j)
	t3Hook(j, task.Message{Op: "start", Session: "s1", Turn: "t0", Prompt: hook.Note(j.Gate.Letter)})
	t3Edit("B")
	t3Receipt(j)
	t3Hook(j, task.Message{Op: "stop", Session: "s1", Turn: "t0"})
	r5Look(j)
	if j.Stage != "check" {
		t.Fatalf("没摆成：该在查，实际 %q：%s", j.Stage, v5Show(j))
	}
	bad := g5Bad
	bad.Session = "s2"
	t3Hook(j, bad)
	j.record("check.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Fails: []issue{}}})
	j.record("review.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Open: []issue{{ID: "x", Text: "待改"}}}})
	r5Look(j)
	if j.Gate.Launch != 1 || j.Gate.Upgraded {
		t.Fatalf("没问你就换了启动号：第 %d 次启动", j.Gate.Launch)
	}
	g5Held(t, j, "要升档")
	t3Ask(t, j, "resume")
	r5Look(j)
	if j.Gate.Launch != 2 {
		t.Errorf("你看过、按了继续，该照升：第 %d 次启动，%s", j.Gate.Launch, v5Show(j))
	}
}

// 场面乙：交付页摆着，看不见的一轮把代码改到一半，页撤了，这一份也查过了。没问你，不能摆成新的一页。
func TestBadStartAsksBeforeANewPage(t *testing.T) {
	j := t3Page(t)
	t3Hook(j, g5Bad)
	t3Edit("改到一半")
	r5Look(j)
	if j.Stage != "check" || j.Gate.Wait != nil {
		t.Fatalf("没摆成：旧页该撤、新的一份该在查，实际 %q：%s", j.Stage, v5Show(j))
	}
	j.record("check.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Fails: []issue{}}})
	j.record("review.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Open: []issue{}}})
	r5Look(j)
	if j.Gate.Wait != nil {
		t.Fatalf("半截代码成了新的一页：%s", v5Show(j))
	}
	g5Held(t, j, "要出新页")
	t3Edit("改完了")
	t3Hook(j, task.Message{Op: "stop", Turn: "t1"})
	r5Look(j)
	g5Free(t, j, "它停了")
	if j.Stage != "check" || j.Gate.Wait != nil {
		t.Errorf("它停了，该查它最后留下的那一份，实际 %q：%s", j.Stage, v5Show(j))
	}
}

// 闸只拦收不回来的：坏了的开始挂着，敲门、问题、你的答案都照走。
func TestBadStartDoesNotStopTheRest(t *testing.T) {
	j := v5Seated(t)
	bad := g5Bad
	bad.Session = "s2"
	t3Hook(j, bad)
	r5Look(j)
	if l := j.Gate.Letter; l == nil || l.State != "knocked" {
		t.Errorf("该照样敲门：%s", v5Show(j))
	}
	v5Write(j, "question", "q1", "问一句")
	v5Looks(j, 1)
	if w := j.Gate.Wait; w == nil || w.Kind != "question" || len(j.Held) != 0 {
		t.Fatalf("问题该照样摆出来：%s", v5Show(j))
	}
	t3Ask(t, j, "answer", task.Num(j.Gate.Wait.ID), "好")
	if j.Gate.Wait != nil || j.Gate.Contract != 2 || len(j.Held) != 0 {
		t.Errorf("你的答案该照收：%s", v5Show(j))
	}
}
