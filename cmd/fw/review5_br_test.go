package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第五轮评审 BR：有开发的钩子还留着没办，后面的、收不回来的都等它。

// brSoon 看一眼，再试的时候还没到：办它时出过错的钩子这一眼跳过。
func brSoon(j *runner) {
	j.nextRetry = task.Now() + 60000
	j.input(task.Files("in"))
	j.tick()
}

func brBig(path string, mb int, lines ...string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	task.Must(err)
	say := `{"type":"say","text":"` + strings.Repeat("x", 1<<20) + `"}` + "\n"
	for range mb {
		_, err = f.WriteString(say)
		task.Must(err)
	}
	_, err = f.WriteString(strings.Join(append(lines, ""), "\n"))
	task.Must(err)
	task.Must(f.Close())
}

// 客户端退了，它留下的“额度用完”还在收件夹：先办它，再结轮、换客户端。
func TestAHookLeftByADeadClientIsHandledFirst(t *testing.T) {
	for _, why := range []string{"没读到位", "没读到位，末尾有它的结尾行", "出过错还没再试"} {
		t.Run(why, func(t *testing.T) {
			j := t3Page(t)
			c := exec.Command("cat")
			in, err := c.StdinPipe()
			task.Must(err)
			task.Must(c.Start())
			ended := false
			end := func() {
				if !ended {
					ended = true
					in.Close()
					c.Wait()
				}
			}
			t.Cleanup(end)
			r, me := proc.Lookup(c.Process.Pid), proc.Self()
			s10Seat(j, r)
			gen := j.Seats["dev"].Gen
			m := task.Message{Op: "start", Turn: "t9", Prompt: "聊", Session: "s", Launch: 1, SeatGen: s10Gen, PID: r.PID, HookPID: me.PID, HookBorn: me.Born, Path: j.Transcript}
			saveIn(task.Dir+"in/a.json", m)
			v5Looks(j, 1)
			if j.Turn != "t9" {
				t.Fatalf("没摆成：%s", v5Show(j))
			}
			m.Op, m.Error = "stop", "quota"
			switch why {
			case "没读到位":
				brBig(j.Transcript, 100)
			case "没读到位，末尾有它的结尾行":
				brBig(j.Transcript, 100, `{"type":"start","turn":"t9","prompt":"聊"}`, `{"type":"end","turn":"t9","how":"done"}`)
			default:
				old, err := os.ReadFile(j.Transcript)
				task.Must(err)
				task.Must(os.WriteFile(j.Transcript, nil, 0o600))
				saveIn(task.Dir+"in/b.json", m)
				j.soon()
				j.input(task.Files("in"))
				task.Must(os.WriteFile(j.Transcript, old, 0o600))
			}
			if why != "出过错还没再试" {
				saveIn(task.Dir+"in/b.json", m)
			}
			end()
			brSoon(j)
			for n := 0; n < 5 && !j.Gate.Quota; n++ {
				if j.Seats["dev"].Gen != gen {
					t.Fatalf("第 %d 眼：它说的“额度用完”还没办，先换了客户端：收件 %d，%s", n+1, len(task.Files("in")), v5Show(j))
				}
				v5Looks(j, 1)
			}
			if !j.Gate.Quota {
				t.Errorf("它说的“额度用完”丢了：收件 %d，%s", len(task.Files("in")), v5Show(j))
			}
		})
	}
}

// 前一条钩子没办成，后来的钩子不插到它前面：这一眼办它时出错的算，等着再试、这一眼跳过它的也算。
func TestLaterHooksDoNotOvertakeOneNotYetHandled(t *testing.T) {
	t.Run("等着再试", func(t *testing.T) {
		j := v5Seated(t)
		v6Short(t)
		v6Post(j, task.Message{Op: "start", Session: "s1", Turn: "t1", Prompt: "一"}, j.Transcript, 5, true)
		v6Line(t, j.Transcript, `{"type":"start","turn":"t1","prompt":"一"}`)
		v5Looks(j, 1)
		old, err := os.ReadFile(j.Transcript)
		task.Must(err)
		task.Must(os.WriteFile(j.Transcript, nil, 0o600))
		v6Post(j, task.Message{Op: "stop", Session: "s1", Turn: "t1", Error: "quota"}, j.Transcript, 20, false)
		task.Must(os.WriteFile(j.Transcript, old, 0o600))
		me := proc.Self()
		m := task.Message{Op: "start", Session: "s1", Turn: "t2", Prompt: "二", Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born, Path: j.Transcript}
		saveIn(task.Dir+"in/"+task.Token()+".json", bornAt(m, v6Zero[j]+30))
		brSoon(j)
		if j.Turn == "t2" && !j.Gate.Quota {
			t.Errorf("t1 的停下还没办，t2 先开了：%s", v5Show(j))
		}
		v5Looks(j, 2)
		if !j.Gate.Quota || j.Turn != "t2" {
			t.Errorf("两条都该办到：额度用完=%v，%s", j.Gate.Quota, v5Show(j))
		}
	})
	t.Run("这一眼出错", func(t *testing.T) {
		j := v5Seated(t)
		v6Short(t)
		v6Post(j, task.Message{Op: "start", Session: "s1", Turn: "t0", Prompt: "先聊一句"}, j.Transcript, 5, true)
		v6Post(j, task.Message{Op: "stop", Session: "s1", Turn: "t0"}, j.Transcript, 6, false)
		me := proc.Self()
		other := task.Dir + "chat2"
		task.Put(other, []byte("坏的一行\n"), 0o600)
		at := stampNow()
		for i, path := range []string{other, j.Transcript} {
			m := task.Message{Op: "start", Session: "s1", Turn: fmt.Sprintf("t%d", i+1), Prompt: "聊", Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born, Path: path}
			saveIn(task.Dir+"in/"+task.Token()+".json", bornAt(m, at+int64(i)))
		}
		j.soon()
		j.input(task.Files("in"))
		if n := len(task.Files("in")); n != 2 || j.Turn == "t2" {
			t.Errorf("头一条没办成，后一条该留着：收件 %d，%s", n, v5Show(j))
		}
	})
}

// 钩子报了另一份记录（同一个会话换一份、换会话），也要先读到它看见的长度再办；
// 不然文件里早先的一轮后读到，会把正干着的一轮顶掉，来办信的那一轮还会让同一封信再敲一次。
func TestAHookWaitsForTheNewTranscriptToo(t *testing.T) {
	for _, how := range []string{"换记录", "换记录，来办信的", "换会话"} {
		t.Run(how, func(t *testing.T) {
			j := v5Seated(t)
			v6Short(t)
			v6Post(j, task.Message{Op: "start", Session: "s1", Turn: "t0", Prompt: "先聊一句"}, j.Transcript, 5, true)
			v6Post(j, task.Message{Op: "stop", Session: "s1", Turn: "t0"}, j.Transcript, 6, false)
			v5Looks(j, 1)
			other, knock := task.Dir+"chat2", j.Gate.Letter.Knock
			brBig(other, 100, `{"type":"start","turn":"old","prompt":"早先的"}`, `{"type":"end","turn":"old","how":"done"}`)
			sid, say := "s1", "正干着"
			switch how {
			case "换记录，来办信的":
				say = hook.Note(j.Gate.Letter)
			case "换会话":
				sid = "s2"
				v6Post(j, task.Message{Op: "session", Session: sid, Source: "clear"}, other, 40, true)
			}
			v6Post(j, task.Message{Op: "start", Session: sid, Turn: "t9", Prompt: say}, other, 50, true)
			saw := false
			for n := range 8 {
				time.Sleep(50 * time.Millisecond)
				v5Looks(j, 1)
				if saw = saw || j.Turn == "t9"; saw && j.Turn != "t9" {
					t.Fatalf("第 %d 眼：t9 正干着，被文件里早先的一轮顶掉了：%s", n+1, v5Show(j))
				}
			}
			if j.Turn != "t9" {
				t.Errorf("t9 正干着，看不见：读到 %d，共 %d，%s", j.Chats[other].Offset, r7Size(other), v5Show(j))
			}
			if how == "换记录，来办信的" && j.Gate.Letter.Knock != knock {
				t.Errorf("它正在办这封信，又敲了一次：敲门号 %d，原来 %d", j.Gate.Letter.Knock, knock)
			}
		})
	}
}

// 钩子留着的时候，你按的键照样答：它们只记一笔，敲信、换会话、摆交付页都在后面等。
// 记录变短停着时，钩子要留到你按继续；键跟着排队，你说的“额度恢复了”就一直没人听。
func TestKeysAreAnsweredWhileAHookIsHeld(t *testing.T) {
	for _, why := range []string{"没读到位", "记录变短停着"} {
		for _, op := range []string{"quota", "contract", "pause", "resume"} {
			t.Run(why+"/"+op, func(t *testing.T) {
				j := t3Page(t)
				var hook string
				if why == "没读到位" {
					bnMB(j, 100)
					hook = bnHook(j)
				} else {
					task.Must(os.WriteFile(j.Transcript, nil, 0o600))
					hook = bnHook(j)
					brAwaitShorter(j)
					if _, e := os.Stat(hook); j.Problem == "" {
						t.Fatalf("没摆成：该停着；钩子还在=%v", e == nil)
					}
				}
				key := task.Dir + "in/b.json"
				m := task.Message{Op: op}
				switch op {
				case "quota":
					m.Args = []string{"out"}
				case "contract":
					contract := task.Dir + "contract.md"
					task.Put(contract, []byte("改了的约定"), 0o600)
					m.Args = []string{contract}
				}
				saveIn(key, m)
				j.soon()
				j.input(task.Files("in"))
				if done, _ := task.Replied(key); !done || op == "quota" && !j.Gate.Quota {
					t.Errorf("%s 该当眼办成：答了=%v，额度用完=%v，%s", op, done, j.Gate.Quota, v5Show(j))
				}
			})
		}
	}
}

// 停着的时候新会话开了一轮，两条钩子留着；你按继续、紧跟着按合并，两下同一眼到：继续照办，合并等钩子办完。
func TestMergeRightAfterResumeWaitsForTheHooks(t *testing.T) {
	j := t3Page(t)
	task.Must(os.WriteFile(j.Transcript, nil, 0o600))
	brAwaitShorter(j)
	if j.Problem == "" {
		t.Fatal("没摆成：记录变短了三眼，该停着")
	}
	other := task.Dir + "chat2"
	task.Put(other, nil, 0o600)
	v6Post(j, task.Message{Op: "session", Session: "s2", Source: "clear"}, other, 5, true)
	v6Post(j, task.Message{Op: "start", Session: "s2", Turn: "t9", Prompt: "正干着"}, other, 6, true)
	v5Looks(j, 2)
	saveIn(task.Dir+"in/zz1.json", task.Message{Op: "resume"})
	saveIn(task.Dir+"in/zz2.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
	for range 4 {
		v5Looks(j, 1)
		if j.Gate.Done {
			t.Fatalf("t9 正干着，合并收下了：收件 %d，%s", len(task.Files("in")), v5Show(j))
		}
	}
	if done, _ := task.Replied(task.Dir + "in/zz1.json"); !done || j.Turn != "t9" {
		t.Errorf("继续该办成，t9 该看得见：继续答了=%v，%s", done, v5Show(j))
	}
}

// 停着的时候按合并、点头、返工，当场答不行，不等留着的钩子：什么都没放出去，没有要等的。
// 记录积得多时两样还会互相等：钩子读到一半，看见有合并等着答就让开，读过的全丢；合并又在等钩子办完。
func TestAStoppedTaskRefusesAtOnceEvenIfAHookIsHeld(t *testing.T) {
	for _, why := range []string{"暂停着，没读到位", "停在坏行上"} {
		for _, op := range []string{"merge", "ack", "rework"} {
			t.Run(why+"/"+op, func(t *testing.T) {
				j := t3Page(t)
				if op == "ack" { // 有一条返工等着点头，点头才可能被收下
					j.Gate.Rework["7"] = nil
				}
				hook := task.Dir + "in/a.json"
				if why == "停在坏行上" {
					brBig(j.Transcript, 0, "坏的一行")
					me := proc.Self()
					saveIn(hook, task.Message{Op: "stop", Turn: "t8", Session: "s", Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: 99999999, HookBorn: me.Born + 5, Path: j.Transcript})
					v5Looks(j, 4)
					if _, e := os.Stat(hook); e != nil || j.Problem == "" {
						t.Fatalf("没摆成：该停着、钩子留着：钩子没了=%v，%s", e != nil, v5Show(j))
					}
				} else {
					saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "pause"})
					v5Looks(j, 1)
					bnMB(j, 100)
					bnHook(j)
				}
				key := task.Dir + "in/b.json"
				m := task.Message{Op: op, Args: []string{task.Num(j.Gate.Wait.ID)}}
				switch op {
				case "ack":
					m.Args = append(m.Args, "7")
				case "rework":
					m.Args = append(m.Args, "再改改")
				}
				saveIn(key, m)
				v5Looks(j, 1)
				if done, _ := task.Replied(key); !done {
					t.Errorf("该当眼答不行，还在等：%q，%s", j.requestWait, v5Show(j))
				}
				if why != "停在坏行上" {
					if v6Until(j, func() bool { _, e := os.Stat(hook); return e != nil }); j.Turn != "t9" {
						t.Errorf("钩子该随后办掉，读到 %d，一共 %d：%s", j.Chats[j.Transcript].Offset, r7Size(j.Transcript), v5Show(j))
					}
				}
				saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "resume"})
				for range 10 {
					v5Looks(j, 1)
					time.Sleep(20 * time.Millisecond)
				}
				if j.Gate.Done || j.Gate.Rework["7"] != nil || op == "rework" && len(j.Gate.Rework) != 0 {
					t.Errorf("停着时按的 %s，按继续以后自己办了：%s", op, v5Show(j))
				}
			})
		}
	}
}

// 当场答“暂不可用”的合并、返工，也记下是几时按的：比它早按的晚到了，不办。
func TestARefusalOnTheSpotRemembersWhenYouPressed(t *testing.T) {
	for _, why := range []string{"停着", "在忙"} {
		t.Run(why, func(t *testing.T) {
			j := t3Page(t)
			v6Short(t)
			page := task.Num(j.Gate.Wait.ID)
			if why == "停着" {
				saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "pause"})
				v5Looks(j, 1)
			} else {
				v6Post(j, task.Message{Op: "start", Session: "s", Turn: "t9", Prompt: "聊"}, j.Transcript, 1, true)
			}
			at := stampNow()
			late := task.Dir + "in/late.json"
			saveIn(late, bornAt(task.Message{Op: "rework", Args: []string{page, "再改改"}}, at+20))
			v5Looks(j, 1)
			if done, _ := task.Replied(late); !done || len(j.Gate.Rework) != 0 {
				t.Fatalf("%s，该当场答不可用：答了=%v，%s", why, done, v5Show(j))
			}
			if why == "停着" {
				saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "resume"})
			} else {
				v6Line(t, j.Transcript, `{"type":"start","turn":"t9","prompt":"聊"}`)
				v6Line(t, j.Transcript, `{"type":"end","turn":"t9","how":"done"}`)
				m := task.Message{Op: "stop", Session: "s", Turn: "t9", Launch: 1, SeatGen: s10Gen, PID: proc.Self().PID, HookPID: 99999999, HookBorn: proc.Self().Born + 9, Path: j.Transcript}
				saveIn(task.Dir+"in/"+task.Token()+".json", m)
			}
			for range 10 {
				time.Sleep(20 * time.Millisecond)
				v5Looks(j, 1)
			}
			early := task.Dir + "in/early.json"
			saveIn(early, bornAt(task.Message{Op: "merge", Args: []string{page}}, at+10))
			for n := 0; n < 20 && !j.Gate.Done; n++ {
				time.Sleep(20 * time.Millisecond)
				v5Looks(j, 1)
				if done, _ := task.Replied(early); done {
					break
				}
			}
			if done, _ := task.Replied(early); j.Gate.Done || !done {
				t.Errorf("比那次返工早按的合并晚到，不该办：合并了=%v，答了=%v，%s", j.Gate.Done, done, v5Show(j))
			}
		})
	}
}

func brAwaitShorter(j *runner) {
	for i := 0; i < readLimit; i++ {
		if i > 0 {
			time.Sleep(time.Second + 10*time.Millisecond)
		}
		v5Looks(j, 1)
	}
}
