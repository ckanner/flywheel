package main

import (
	"encoding/json"
	"os"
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

// 来没来过这一条，别的都要一模一样：不认轮、不验信、不结轮、不认额度、不停下叫人。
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
