package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则三的第二次分段评审（T01 到 T13）。现场是评审给的，摆法照旧，断言改成了“该怎样”。

func t3Mail(j *runner) string {
	b, _ := os.ReadFile(mailDir() + "inbox/" + task.Num(j.Gate.Letter.ID) + ".md")
	return string(b)
}

// t3Ask 按一条命令，该收下的。
func t3Ask(t *testing.T, j *runner, op string, a ...string) {
	t.Helper()
	j.soon()
	if why := ask(t, j, op+task.Token()+".json", task.Message{Op: op, Args: a}); why != "" {
		t.Fatalf("没摆成要验的样子：%s 没收下：%s", op, why)
	}
}

func t3Edit(code string) { task.Put(task.Config.Tree+"/code", []byte(code), 0o600) }

func t3Receipt(j *runner) {
	id := j.Gate.Letter.ID
	task.Save(mailDir()+"done/"+task.Num(id)+".json", map[string]any{"letter": id, "how": "changed", "note": "改了"})
}

// t3Dispute 走到等你裁定 x。
func t3Dispute(t *testing.T) *runner {
	t.Helper()
	j := r5Verify(t)
	j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "核对不了"}})
	r5Look(j)
	if w := j.Gate.Wait; w == nil || w.Kind != "dispute" || w.Arg != "x" {
		t.Fatalf("没摆成要验的样子：该等你裁定 x，实际 %+v", w)
	}
	return j
}

// t3Page 是交付页摆着、有一份对话记录的样子。
func t3Page(t *testing.T) *runner {
	t.Helper()
	j := r5Page(t)
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	task.Put(j.Transcript, []byte(`{"type":"say"}`+"\n"), 0o600)
	j.transcript(j.view)
	return j
}

var t3Born int64

// t3Hook 递一条钩子。完整的开始、会话消息还等着；停下的、坏了的已经退了，一条比一条晚出生。
func t3Hook(j *runner, m task.Message) {
	me := proc.Self()
	m.Launch, m.SeatGen, m.PID, m.HookPID, m.HookBorn, m.Path = 1, s10Gen, me.PID, me.PID, me.Born, j.Transcript
	if t3Born++; m.Op == "stop" || m.InputError != "" {
		m.HookPID, m.HookBorn = 99999999, me.Born+t3Born
	}
	if m.Session == "" {
		m.Session = "s"
	}
	saveIn(task.Dir+"in/"+task.Token()+".json", m)
	j.soon()
	j.input(task.Files("in"))
}

func t3Chat(j *runner, line string) {
	f, err := os.OpenFile(j.Transcript, os.O_APPEND|os.O_WRONLY, 0o600)
	task.Must(err)
	_, err = f.WriteString(line + "\n")
	task.Must(err)
	task.Must(f.Close())
}

// t3Merge 按合并，返回收下了没有。
func t3Merge(j *runner) bool {
	if j.Gate.Wait == nil {
		return false
	}
	path := task.Dir + "in/" + task.Token() + ".json"
	saveIn(path, task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) { // 还不能答的先留着，看几眼再办
		j.soon()
		j.input(task.Files("in"))
		if done, _ := task.Replied(path); done || j.Gate.Done || time.Now().After(end) {
			return j.Gate.Done
		}
		j.tick()
	}
}

// T01：你裁定时带的话，开发交了回执才算送到。信没办完就作废，换的那封里要还有；办完了，下一封不再说。
func TestDecisionSentenceSurvivesVoidLetter(t *testing.T) {
	const say = "名字叫出口"
	pause := func(t *testing.T, j *runner) {
		t3Ask(t, j, "pause")
		r5Look(j)
		t3Ask(t, j, "resume")
	}
	edit := func(t *testing.T, j *runner) { t3Edit("Z") }
	read := func(t *testing.T, j *runner) { // 读了，这一轮停下时没写回执，你又改了代码
		s10Seat(j, proc.Self())
		j.Transcript = task.Dir + "chat"
		task.Put(j.Transcript, nil, 0o600)
		t3Hook(j, task.Message{Op: "start", Turn: "t", Prompt: hook.Note(j.Gate.Letter)})
		if j.Gate.Letter.State != "received" {
			t.Fatalf("没摆成要验的样子：信该被读到，实际 %+v", j.Gate.Letter)
		}
		t3Hook(j, task.Message{Op: "stop", Turn: "t"})
		t3Edit("Z")
		if j.Session != "idle" || j.Gate.Letter.State != "new" {
			t.Fatalf("没摆成要验的样子：这一轮该停下了、信没办完，实际会话 %s，信 %+v", j.Session, j.Gate.Letter)
		}
	}
	for _, side := range []string{"review", "dev"} {
		for what, void := range map[string]func(*testing.T, *runner){"没作废（对照）": nil, "没读就暂停再继续": pause, "没读就改了代码": edit, "读了没交回执就改了代码": read} {
			for _, successor := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/换裁判=%v", side, what, successor), func(t *testing.T) {
					j := t3Dispute(t)
					t3Ask(t, j, "decide", task.Num(j.Gate.Wait.ID), side, say)
					if side == "dev" { // 听开发的，要另有一封信才带得出去
						t3Ask(t, j, "contract", "2", "新约定")
					}
					r5Look(j)
					first := j.Gate.Letter.ID
					if !strings.Contains(t3Mail(j), say) {
						t.Fatalf("没摆成要验的样子：头一封该带着：\n%s", t3Mail(j))
					}
					if void != nil {
						void(t, j)
						if successor {
							j = r5Next(j)
						}
						r5Look(j)
						if j.Gate.Letter.ID == first {
							t.Fatalf("没摆成要验的样子：该换一封信，还是第 %d 封", first)
						}
					}
					if !strings.Contains(t3Mail(j), say) {
						t.Errorf("第 %d 封没办完就作废了，换的第 %d 封里没有你那句话：\n%s\n现状：%+v", first, j.Gate.Letter.ID, t3Mail(j), j.Rulings)
					}
					t3Receipt(j)
					r5Look(j)
					t3Ask(t, j, "contract", task.Num(j.Gate.Contract+1), "又一版约定")
					r5Look(j)
					if strings.Contains(t3Mail(j), say) {
						t.Errorf("开发交过回执了，下一封又说一遍：\n%s", t3Mail(j))
					}
				})
			}
		}
	}
}

// T02：你判 x 听开发、说“x 不用改”；x 关了，评审又用同一个编号提了另一件事。
// 那句话还是要送到，可是要说清讲的是原来那一条，不能让人以为新的 x 不用改。
func TestDevDecisionNamesTheOldIssue(t *testing.T) {
	const say, old, fresh = "x 不用改", "待改", "密码写进了日志"
	j := t3Dispute(t)
	t3Ask(t, j, "decide", task.Num(j.Gate.Wait.ID), "dev", say)
	r5Look(j)
	if j.Stage != "check" {
		t.Fatalf("没摆成要验的样子：x 关了，该直接重查，实际 %q，信 %+v", j.Stage, j.Gate.Letter)
	}
	j.record("check.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Fails: []issue{}}})
	j.record("review.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Open: []issue{{ID: "x", Text: fresh}}}})
	r5Look(j)
	mail := t3Mail(j)
	if !strings.Contains(mail, fresh) {
		t.Fatalf("没摆成要验的样子：新的 x 该在信里：\n%s", mail)
	}
	if !strings.Contains(mail, say) {
		t.Errorf("你的那句话没送：\n%s", mail)
	} else if !strings.Contains(mail, old) {
		t.Errorf("信里又要改 x、又说“x 不用改”，没说清后一句讲的是原来那一条（%s）：\n%s", old, mail)
	}
}

// T03：退掉一条申诉以后重新看问题和申诉，这时开发刚写好代码和回执。回执不能和先前扫的旧代码拼在一起：
// 那样会按旧代码判成没进展、把会话换掉。
func TestReceiptIsNotPairedWithOlderCode(t *testing.T) {
	for what, late := range map[string]bool{"回执下一眼才看到（对照）": false, "退掉申诉的时候回执到了": true} {
		t.Run(what, func(t *testing.T) {
			j, _ := r5Open(t)
			r5Look(j)
			v := j.snapshot()
			d := j.observe(v)
			d.Dispute = &task.Request{ID: "d", Contract: 1, Issue: "没有这条", Evidence: "e"}
			finish := func() { t3Edit("B"); t3Receipt(j) }
			if late {
				finish()
			}
			j.advance(d, v)
			if !late {
				finish()
			}
			r5Look(j)
			if j.Gate.Launch != 1 || j.Gate.Upgraded || j.Stage != "check" {
				t.Errorf("开发改好了、交了回执，该去查：第 %d 次启动，升档=%v，阶段 %q", j.Gate.Launch, j.Gate.Upgraded, j.Stage)
			}
		})
	}
}

// T05：规划那一格的钩子缺一项，和验信、放行无关：说出来，不停整件事；下一条完整的来了，话自己消掉。
func TestIncompletePlanHookDoesNotHoldTheTask(t *testing.T) {
	j := s4Judge(t)
	me := proc.Self()
	j.record("launch", facts{ID: "plan", Gen: "plan1"})
	me.SeatGen = "plan1"
	task.Save(hook.Path("plan", 1), proc.Client{Record: me, Launch: 1})
	m := task.Message{Op: "plan", Launch: 1, SeatGen: "plan1", PID: me.PID, HookPID: me.PID, HookBorn: me.Born, InputError: "缺少 prompt", Session: "p"}
	saveIn(task.Dir+"in/a.json", m)
	look := func() {
		for range 5 {
			j.soon()
			j.input(task.Files("in"))
		}
		j.publish()
	}
	look()
	if j.Gate.Paused || !strings.Contains(j.Warning, "plan") || !strings.Contains(j.Warning, "prompt") {
		t.Errorf("规划的钩子缺一项：停了整件事=%v（不该），提醒里说的是 %q（该说清是规划的、缺什么）", j.Gate.Paused, j.Warning+j.Problem)
	}
	m.InputError = ""
	saveIn(task.Dir+"in/b.json", m)
	look()
	if j.PlanThread != "p" || j.Gate.Paused || strings.Contains(j.Warning, "prompt") || len(task.Files("in")) != 0 {
		t.Errorf("后来一条完整的：会话号 %q，停着=%v，还说着 %q，收件夹剩 %v", j.PlanThread, j.Gate.Paused, j.Warning, task.Files("in"))
	}
}

// T06：卡住等你时，旧会话留了一个问题或申诉，你选了换会话：旧的那条作废，先送信；新会话写的是它自己的，编号撞上了也不要紧。
func TestFreshSessionDropsOldRequests(t *testing.T) {
	for _, kind := range []string{"question", "dispute"} {
		for _, successor := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/换裁判=%v", kind, successor), func(t *testing.T) {
				j, _ := r5Open(t)
				sit := func() { j.record("launch", facts{ID: "dev", Gen: task.Generation("dev" + task.Num(j.Gate.Launch))}) }
				sit()
				for range 4 { // 交回执、代码一字不改：头一回换会话，再一回来问你
					launch := j.Gate.Launch
					if r5Look(j); j.Gate.Launch != launch {
						sit()
					}
					if j.Gate.Wait != nil {
						break
					}
					t3Receipt(j)
				}
				if w := j.Gate.Wait; w == nil || w.Kind != "stuck" || j.Gate.Launch != 2 {
					t.Fatalf("没摆成要验的样子：该没进展、来问你，实际 %+v，第 %d 次启动", w, j.Gate.Launch)
				}
				write := func(text string) {
					r := task.Request{ID: "q1", Contract: j.Gate.Contract, Question: text}
					if kind == "dispute" {
						r = task.Request{ID: "q1", Contract: j.Gate.Contract, Issue: "x", Evidence: text}
					}
					task.Save(mailDir()+kind+".json", r)
				}
				write("旧会话聊天时留下的")
				r5Look(j)
				t3Ask(t, j, "decide", task.Num(j.Gate.Wait.ID), "fresh")
				if successor {
					j = r5Next(j)
				}
				r5Look(j)
				if l := j.Gate.Letter; j.Gate.Wait != nil || j.Stage != "" || l == nil || l.State != "knocked" || l.Launch != 3 {
					t.Errorf("换了会话，该直接送信，实际还在办旧会话的：等 %+v，阶段 %q，信 %+v", j.Gate.Wait, j.Stage, l)
				}
				v5Seat(t, j) // 收旧组、记分界都走正式的路
				if err := task.Try(func() { r5Look(j) }); err != nil || j.Gate.Wait != nil || j.Stage != "" {
					t.Errorf("新会话坐下了，旧文件还在原处，不该又办起来：%v，等 %+v，阶段 %q", err, j.Gate.Wait, j.Stage)
				}
				write("新会话自己的")
				err := task.Try(func() { r5Look(j) })
				if ok := kind == "question" && j.Gate.Wait != nil && j.Question.Question == "新会话自己的" || kind == "dispute" && j.Stage == "verify" && j.Dispute.Evidence == "新会话自己的"; err != nil || !ok {
					t.Errorf("新会话用自己的编号，没照办：%v，等 %+v，阶段 %q", err, j.Gate.Wait, j.Stage)
				}
			})
		}
	}
}

// T07：同一个客户端里开了新会话（座位没换），轮号从头来，不是见过的那些；题号、申诉号撞上了也照办。
func TestNewSessionInSameSeatStartsOver(t *testing.T) {
	t.Run("轮号", func(t *testing.T) {
		for _, successor := range []bool{false, true} {
			j := t3Page(t)
			t3Hook(j, task.Message{Op: "session", Session: "s1"})
			t3Hook(j, task.Message{Op: "start", Session: "s1", Turn: "1"})
			t3Hook(j, task.Message{Op: "stop", Session: "s1", Turn: "1"})
			t3Hook(j, task.Message{Op: "start", Session: "s1", Turn: "1"})
			if j.Session != "idle" {
				t.Errorf("同一个会话的同一轮又报一次开始，该当成见过的，会话却是 %s", j.Session)
			}
			t3Hook(j, task.Message{Op: "session", Session: "s2"})
			if successor {
				j = r5Next(j)
			}
			t3Hook(j, task.Message{Op: "start", Session: "s2", Turn: "1"})
			if merged := t3Merge(j); j.Session != "busy" || merged {
				t.Errorf("换裁判=%v：新会话的第 1 轮正忙着：会话 %s，合并收下了=%v", successor, j.Session, merged)
			}
		}
	})
	for _, kind := range []string{"question", "dispute"} {
		t.Run(kind, func(t *testing.T) {
			j, _ := r5Open(t)
			s10Seat(j, proc.Self())
			j.Transcript = task.Dir + "chat"
			task.Put(j.Transcript, nil, 0o600)
			t3Hook(j, task.Message{Op: "session", Session: "s1"})
			write := func(text string) {
				r := task.Request{ID: "q1", Contract: j.Gate.Contract, Question: text}
				if kind == "dispute" {
					r = task.Request{ID: "q1", Contract: j.Gate.Contract, Issue: "x", Evidence: text}
				}
				task.Save(mailDir()+kind+".json", r)
			}
			write("一")
			r5Look(j)
			if kind == "question" {
				t3Ask(t, j, "answer", task.Num(j.Gate.Wait.ID), "好")
			} else {
				j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "不成立"}})
				r5Look(j)
			}
			t3Hook(j, task.Message{Op: "session", Session: "s2"})
			if err := task.Try(func() { r5Look(j) }); err != nil || j.Gate.Wait != nil || j.Stage != "" {
				t.Errorf("上一个会话办过的文件一字没动，不该又办一次：%v，等 %+v，阶段 %q", err, j.Gate.Wait, j.Stage)
			}
			write("二")
			err := task.Try(func() { r5Look(j) })
			if ok := kind == "question" && j.Gate.Wait != nil && j.Question.Question == "二" || kind == "dispute" && j.Stage == "verify" && j.Dispute.Evidence == "二"; err != nil || !ok {
				t.Errorf("新会话自己的 q1，没照办：%v，等 %+v，阶段 %q", err, j.Gate.Wait, j.Stage)
			}
		})
	}
}

// T08：申诉正等评审答复，你改了代码。规格里这个等候只有评审答复、换约定才撤：照新的代码再问一次，等候不动；
// 这时来的问题排在后面；照旧代码问的那一次，答复迟到了也不算。
func TestAppealKeepsWaitingAcrossEdits(t *testing.T) {
	for what, edit := range map[string]bool{"代码没动（对照）": false, "改了代码": true} {
		t.Run(what, func(t *testing.T) {
			j := r5Verify(t)
			j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "成立"}})
			r5Look(j)
			w := j.Gate.Wait
			if w == nil || w.Kind != "appeal" {
				t.Fatalf("没摆成要验的样子：该等评审答复，实际 %+v", w)
			}
			id, before := w.ID, strings.Join(j.jobKey(), "/")
			task.Save(mailDir()+"question.json", task.Request{ID: "q", Contract: 1, Question: "先问一句"})
			if edit {
				t3Edit("B")
			}
			for range 3 {
				v := j.snapshot()
				if j.Stage != "" && !j.active(v) {
					j.record("cancel", facts{Code: v.Code, Table: v.Table})
				}
				j.advance(j.observe(v), v)
			}
			if w := j.Gate.Wait; w == nil || w.Kind != "appeal" || w.ID != id || j.Stage != "appeal" || !j.active(j.snapshot()) {
				t.Fatalf("受理了的申诉还没等到评审答复：等的是 %+v（该还是第 %d 号），阶段 %q", w, id, j.Stage)
			}
			if after := strings.Join(j.jobKey(), "/"); (after != before) != edit {
				t.Errorf("问评审的那次后台命令认的是哪一份：原来 %s，现在 %s；代码动了=%v", before, after, edit)
			}
			kept := true
			v := j.snapshot()
			j.record("appeal.result", facts{Code: v.Code, Table: v.Table, Result: &result{Kept: &kept}})
			r5Look(j)
			if w := j.Gate.Wait; w == nil || w.Kind != "dispute" || w.Arg != "x" {
				t.Errorf("评审答了“坚持”，该请你裁定 x，实际 %+v", w)
			}
		})
	}
}
