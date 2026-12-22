package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则三的第二次分段评审（T01 到 T13）。现场是评审给的，摆法照旧，断言改成了“该怎样”。

func t3Mail(j *runner) string {
	b, _ := os.ReadFile(task.Config.Tree + "/.fw/inbox/" + task.Num(j.Gate.Letter.ID) + ".md")
	return string(b)
}

// t3Ask 按一条命令，该收下的。
func t3Ask(t *testing.T, j *runner, op string, a ...string) {
	t.Helper()
	j.nextRetry = 0
	if why := ask(t, j, op+task.Token()+".json", task.Message{Op: op, Args: a}); why != "" {
		t.Fatalf("没摆成要验的样子：%s 没收下：%s", op, why)
	}
}

func t3Edit(code string) { task.Put(task.Config.Tree+"/code", []byte(code), 0o600) }

func t3Receipt(j *runner) {
	id := j.Gate.Letter.ID
	task.Save(task.Config.Tree+"/.fw/done/"+task.Num(id)+".json", map[string]any{"letter": id, "how": "changed", "note": "改了"})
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

func t3Hook(j *runner, m task.Message) {
	me := proc.Self()
	m.Launch, m.SeatGen, m.PID, m.HookPID, m.HookBorn, m.Path = 1, s10Gen, me.PID, me.PID, me.Born, j.Transcript
	if m.Session == "" {
		m.Session = "s"
	}
	task.Save(task.Dir+"in/"+task.Token()+".json", m)
	j.nextRetry = 0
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
	task.Save(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
	j.nextRetry = 0
	j.input(task.Files("in"))
	return j.Gate.Done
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
		j.record("launch", facts{ID: "dev", Gen: s10Gen})
		v := j.snapshot()
		m := &task.Message{Op: "start", Launch: 1, SeatGen: j.Seats["dev"].Gen, Turn: "t", PID: os.Getpid(), Prompt: hook.Note(j.Gate.Letter)}
		d := facts{Code: v.Code, Table: v.Table, Message: m}
		j.record("hook.start", d)
		if j.Gate.Letter.State != "received" {
			t.Fatalf("没摆成要验的样子：信该被读到，实际 %+v", j.Gate.Letter)
		}
		stop := *m
		stop.Op = "stop"
		d.Message = &stop
		j.record("hook.stop", d)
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

// T04：上一轮按 Esc 停了，“结束”还没读到，第二句的开始钩子缺轮号就来了。旧一轮的结束不能把新一轮的不确定清掉。
func TestOldEndDoesNotClearNewUnclear(t *testing.T) {
	for what, read := range map[string]bool{"先读到旧的结束（对照）": true, "旧的结束和新的开始一起到": false} {
		for _, successor := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/换裁判=%v", what, successor), func(t *testing.T) {
				j := t3Page(t)
				t3Hook(j, task.Message{Op: "start", Turn: "t1"})
				t3Chat(j, `{"type":"start","turn":"t1","prompt":""}`)
				j.transcript(j.view)
				t3Chat(j, `{"type":"end","turn":"t1","how":"interrupted"}`)
				if read {
					j.transcript(j.view)
				}
				t3Hook(j, task.Message{Op: "start"})
				if successor {
					j = r5Next(j)
				}
				j.End -= task.GraceWait().Milliseconds() + 1 // 宽限过了
				j.GraceUntil = 1
				j.tick()
				if merged := t3Merge(j); merged || j.HookProblem == "" {
					t.Fatalf("第二轮还没弄清：合并收下了=%v（不该收），会话 %s，钩子的事 %q", merged, j.Session, j.HookProblem)
				}
				t3Hook(j, task.Message{Op: "start", Turn: "t3"})
				t3Hook(j, task.Message{Op: "stop", Turn: "t3"})
				for range 4 {
					j.tick()
				}
				if j.Gate.Paused || !t3Merge(j) {
					t.Errorf("后来一轮好好的，该能合并：停着=%v，%q", j.Gate.Paused, j.Warning+j.Problem)
				}
			})
		}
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
	task.Save(task.Dir+"in/a.json", m)
	look := func() {
		for range 5 {
			j.nextRetry = 0
			j.input(task.Files("in"))
		}
		j.publish()
	}
	look()
	if j.Gate.Paused || !strings.Contains(j.Warning, "plan") || !strings.Contains(j.Warning, "prompt") {
		t.Errorf("规划的钩子缺一项：停了整件事=%v（不该），提醒里说的是 %q（该说清是规划的、缺什么）", j.Gate.Paused, j.Warning+j.Problem)
	}
	m.InputError = ""
	task.Save(task.Dir+"in/b.json", m)
	look()
	if j.PlanThread != "p" || j.Gate.Paused || strings.Contains(j.Warning, "prompt") || len(task.Files("in")) != 0 {
		t.Errorf("后来一条完整的：会话号 %q，停着=%v，还说着 %q，收件夹剩 %v", j.PlanThread, j.Gate.Paused, j.Warning, task.Files("in"))
	}
}

// T06：卡住等你时，旧会话留了一个问题或申诉，你选了换会话：旧的那条作废，先送信；新会话的编号从头来，是它自己的。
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
					task.Save(task.Config.Tree+"/.fw/"+kind+".json", r)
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
				sit()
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

// T07：同一个客户端里开了新会话（座位没换），轮号、题号、申诉号都从头来：不是见过的那些。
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
				task.Save(task.Config.Tree+"/.fw/"+kind+".json", r)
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
			task.Save(task.Config.Tree+"/.fw/question.json", task.Request{ID: "q", Contract: 1, Question: "先问一句"})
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

// T09：开始的钩子带着轮号、只缺别的；同一轮好好停下了，就是清楚了，不用再去开发那格说一轮话。
func TestSameTurnStopClearsUnclearStart(t *testing.T) {
	j := t3Page(t)
	t3Hook(j, task.Message{Op: "start", Turn: "t1", InputError: "缺少 session_id"})
	if j.HookProblem == "" || t3Merge(j) {
		t.Fatalf("没摆成要验的样子：该说不清、不让合并：%q，合并了=%v", j.HookProblem, j.Gate.Done)
	}
	t3Hook(j, task.Message{Op: "stop", Turn: "t0"})
	if j.HookProblem == "" {
		t.Error("停下的是别的一轮，不该当成清楚了")
	}
	t3Hook(j, task.Message{Op: "stop", Turn: "t1"})
	for range 4 {
		j.tick()
	}
	if j.HookProblem != "" || j.Gate.Paused || !t3Merge(j) {
		t.Errorf("同一轮好好停下了：钩子的事 %q，停着=%v，合并收下了=%v", j.HookProblem, j.Gate.Paused, j.Gate.Done)
	}
}

// T10：钩子这一路，评审逐处改坏、原来的测试没抓到的那几样。
func TestUnclearHookGuards(t *testing.T) {
	t.Run("说不清的开始带着敲门的话，信不能当成收到", func(t *testing.T) {
		j, _ := r5Open(t)
		s10Seat(j, proc.Self())
		j.Transcript = task.Dir + "chat"
		task.Put(j.Transcript, nil, 0o600)
		r5Look(j)
		t3Hook(j, task.Message{Op: "start", Prompt: hook.Note(j.Gate.Letter)})
		t3Hook(j, task.Message{Op: "start", Turn: "t1", Prompt: hook.Note(j.Gate.Letter)})
		if l := j.Gate.Letter; l.State != "knocked" || j.HookProblem == "" {
			t.Errorf("还说不清，信却成了 %s（%q）", l.State, j.HookProblem)
		}
	})
	t.Run("客户端没了，换裁判以后不再挡着", func(t *testing.T) {
		j := t3Page(t)
		t3Hook(j, task.Message{Op: "start"})
		t3Ask(t, j, "pause") // 停着就不会再开一格，没有新的一代来替它清
		if j.HookProblem == "" {
			t.Fatal("没摆成要验的样子：该说不清")
		}
		task.Remove(hook.Path("dev", 1))
		j.nextRetry = 0
		j.tick()
		if j.HookProblem != "" {
			t.Errorf("那一代客户端已经没了，还挡着：%q", j.HookProblem)
		}
		if j = r5Next(j); j.HookProblem != "" {
			t.Errorf("那一代客户端已经没了，接班的还挡着：%q", j.HookProblem)
		}
	})
	t.Run("记录里看得到在忙，过多少眼都不停", func(t *testing.T) {
		j := t3Page(t)
		t3Chat(j, `{"type":"start","turn":"t2","prompt":""}`)
		t3Hook(j, task.Message{Op: "start"})
		for range 5 {
			j.nextRetry = 0
			j.tick()
		}
		if j.Session != "busy" || j.Gate.Paused {
			t.Errorf("只是一轮长：会话 %s，停了=%v（%q）", j.Session, j.Gate.Paused, j.Problem)
		}
	})
	t.Run("说不清时写明是 unknown；停下以后，一轮好的自己解开，你按的暂停还在", func(t *testing.T) {
		for _, user := range []bool{false, true} {
			j := t3Page(t)
			t3Hook(j, task.Message{Op: "start"})
			if j.Session != "unknown" {
				t.Errorf("两头都看不出忙不忙，现状写的是 %s", j.Session)
			}
			if t3Merge(j) || !strings.Contains(j.requestWait, "turn_id") {
				t.Errorf("这时按合并：收下了=%v（不该收），回的话是 %q（该说清在等什么）", j.Gate.Done, j.requestWait)
			}
			for range 5 {
				j.nextRetry = 0
				j.tick()
			}
			if !j.Gate.Paused || !strings.Contains(j.Problem, "turn_id") || j.Line != reasons["read"] {
				t.Fatalf("三眼还说不清，该停下来说清楚：停了=%v，%q，%q", j.Gate.Paused, j.Line, j.Problem)
			}
			if user {
				t3Ask(t, j, "pause")
			}
			t3Hook(j, task.Message{Op: "start", Turn: "t3"})
			t3Hook(j, task.Message{Op: "stop", Turn: "t3"})
			if j.Problem != "" || j.Gate.Paused != user {
				t.Errorf("后来一轮好好的：你按过暂停=%v，现在停着=%v，还说着 %q", user, j.Gate.Paused, j.Problem)
			}
		}
	})
}
