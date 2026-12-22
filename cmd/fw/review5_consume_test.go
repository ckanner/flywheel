package main

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则三：外层不替规格做选择，不吞输入。规格（internal/gate/testdata/next_step.py）的先后是：
// 撤页、问题、申诉、送信、查。这一眼不能办的输入可以先放着，不能当成办过了；先后也不能让别的插到前面去。

// r5Page 走到交付页：代码 A 查过、评审过。
func r5Page(t *testing.T) *runner {
	t.Helper()
	j := s4Judge(t)
	task.Put(task.Config.Tree+"/code", []byte("A"), 0o600)
	v := j.snapshot()
	at := facts{Code: v.Code, Table: v.Table}
	j.record("step", at)
	done := at
	done.Receipt = j.Gate.Letter.ID
	j.record("step", done)
	j.record("check.result", facts{Result: &result{Fails: []issue{}}})
	j.record("review.result", facts{Result: &result{Open: []issue{}}})
	j.record("step", at)
	if w := j.Gate.Wait; w == nil || w.Kind != "deliver" || j.Session != "idle" {
		t.Fatalf("没摆成要验的样子：该是交付页，实际 %+v，会话 %s", w, j.Session)
	}
	return j
}

// 交付页摆着，客户端改了代码、同时问了一个问题：旧页撤掉以后先问你，不能先拿新代码去查。
func TestQuestionComesFirstWhenPageExpires(t *testing.T) {
	j := r5Page(t)
	rounds := j.Rounds
	task.Put(task.Config.Tree+"/code", []byte("B"), 0o600)
	task.Save(task.Config.Tree+"/.fw/question.json", task.Request{ID: "q", Contract: 1, Question: "B 对不对？"})
	v := j.snapshot()
	d := j.observe(v)
	if d.Question == nil {
		t.Fatal("没摆成要验的样子：问题该读到")
	}
	j.advance(d, v)
	if w := j.Gate.Wait; w == nil || w.Kind != "question" || j.Rounds != rounds {
		t.Errorf("旧页撤了该先问你，实际等的是 %+v，查的次数从 %d 变成 %d、阶段 %q", w, rounds, j.Rounds, j.Stage)
	}
}

// 读完以后、办申诉的时候问题才写出来：申诉不成立退掉以后重新看，看到的问题要先问你，不能先送信。
func TestQuestionSeenAgainAfterRejectedDispute(t *testing.T) {
	j := s4Judge(t)
	v := j.snapshot()
	at := facts{Code: v.Code, Table: v.Table}
	j.record("step", at)
	done := at
	done.Receipt = j.Gate.Letter.ID
	j.record("step", done)
	j.record("check.result", facts{Result: &result{Fails: []issue{}}})
	j.record("review.result", facts{Result: &result{Open: []issue{{ID: "x", Text: "待改"}}}})
	if got := j.record("step", at); got != "return" {
		t.Fatalf("没摆成要验的样子：评审有意见该退回，实际 %q", got)
	}
	letters := j.Gate.Letter.ID
	d := at
	d.Dispute = &task.Request{ID: "d", Contract: 1, Issue: "没有这一条", Evidence: "见测试"} // 这一眼先读到的
	task.Save(task.Config.Tree+"/.fw/question.json", task.Request{ID: "q", Contract: 1, Question: "先问一句"})
	j.advance(d, v)
	if w := j.Gate.Wait; w == nil || w.Kind != "question" || j.Gate.Letter.ID != letters {
		t.Errorf("申诉退掉以后重新看到了问题，该先问你；实际等的是 %+v，信从第 %d 封到了第 %d 封", w, letters, j.Gate.Letter.ID)
	}
}

// 编号用过了，内容却换了：递的人以为又问了一次。不能一声不响地当没有，要说出是哪个文件、哪个编号。
// 原样留着的旧文件不是新问题，不用说。
func TestReusedRequestIDIsReported(t *testing.T) {
	for what, second := range map[string]string{"换了内容": "这回问别的", "原样没动（对照）": "留哪一份？"} {
		t.Run(what, func(t *testing.T) {
			j := s4Judge(t)
			j.record("step", facts{Code: j.snapshot().Code})
			path := task.Config.Tree + "/.fw/question.json"
			put := func(text string) { task.Save(path, task.Request{ID: "q1", Contract: 1, Question: text}) }
			put("留哪一份？")
			j.tick()
			if w := j.Gate.Wait; w == nil || w.Kind != "question" {
				t.Fatalf("没摆成要验的样子：%+v", w)
			}
			if why := ask(t, j, "a.json", task.Message{Op: "answer", Args: []string{task.Num(j.Gate.Wait.ID), "留新的"}}); why != "" {
				t.Fatalf("没摆成要验的样子：答不上：%s", why)
			}
			put(second)
			for range 4 {
				j.tick()
			}
			said := j.Warning + j.Problem
			if reused := second != "留哪一份？"; strings.Contains(said, "q1") != reused {
				t.Errorf("提到编号=%v，该是 %v；现状里说的是 %q", !reused, reused, said)
			}
		})
	}
}

// 按钮、命令带的东西，收下了就要用上；用不上、是空的、对不上的，要拒绝并说出来，不能一声不响地扔掉。
func TestControlDoesNotSwallowWhatYouSaid(t *testing.T) {
	page := func(t *testing.T) *runner { return r5Page(t) }
	question := func(t *testing.T) *runner {
		j := s4Judge(t)
		j.record("step", facts{Code: j.snapshot().Code})
		task.Put(task.Config.Tree+"/.fw/question.json", []byte(`{"id":"q1","contract":1,"question":"留哪一份？","options":[{"key":"1","kind":"choice","text":"旧的"}]}`), 0o600)
		j.tick()
		if w := j.Gate.Wait; w == nil || w.Kind != "question" {
			t.Fatalf("没摆成要验的样子：%+v", w)
		}
		return j
	}
	dispute := func(t *testing.T) *runner {
		j := s4Judge(t)
		j.record("step", facts{Code: j.snapshot().Code})
		j.Gate.Open = []string{"p"}
		j.Gate.Wait = &gate.Wait{Kind: "dispute", ID: 9, Arg: "p"}
		return j
	}
	open := func(t *testing.T) *runner {
		j := s4Judge(t)
		j.record("step", facts{Code: j.snapshot().Code})
		j.Gate.Open = []string{"p", "r"}
		return j
	}
	for _, c := range []struct {
		what string
		at   func(t *testing.T) *runner
		op   string
		args []string // "@" 换成现在这一页的编号
		ok   bool
	}{
		{"返工没写要改什么", page, "rework", []string{"@", " "}, false},
		{"返工写了（对照）", page, "rework", []string{"@", "再大一点"}, true},
		{"答了一句空话", question, "answer", []string{"@", " "}, false},
		{"答了选项（对照）", question, "answer", []string{"@", "1"}, true},
		{"裁定申诉", dispute, "decide", []string{"@", "review"}, true},
		{"新约定没写改了什么", open, "contract", []string{"2", " "}, false},
		{"撤掉一条没有的意见", open, "contract", []string{"2", "新约定", "--drop", "p,没有这条"}, false},
		{"撤掉的里面有空的", open, "contract", []string{"2", "新约定", "--drop", "p,,r"}, false},
		{"撤掉开着的（对照）", open, "contract", []string{"2", "新约定", "--drop", "p,r"}, true},
		{"暂停后面多了东西", open, "pause", []string{"五分钟"}, false},
		{"暂停（对照）", open, "pause", nil, true},
	} {
		t.Run(c.what, func(t *testing.T) {
			j := c.at(t)
			args := append([]string(nil), c.args...)
			for i, a := range args {
				if a == "@" {
					args[i] = task.Num(j.Gate.Wait.ID)
				}
			}
			why := ask(t, j, "r.json", task.Message{Op: c.op, Args: args})
			if (why == "") != c.ok {
				t.Errorf("%s %q：收下了=%v（答复 %q），该是 %v", c.op, args, why == "", why, c.ok)
			}
		})
	}
}

// 同一个键写了两遍，后一遍盖掉前一遍：问的是哪一句都说不准，不能当成写好了收下。
func TestDuplicateKeysInRequestAreRefused(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	path := task.Config.Tree + "/.fw/question.json"
	task.Put(path, []byte(`{"id":"q1","contract":1,"question":"删旧的？","question":"删新的？"}`), 0o600)
	j.tick()
	if j.UsedQuestions["q1"] || j.Gate.Wait != nil {
		t.Errorf("同一个键写了两遍，还是收下了：编号用掉 %v，摆出的题 %+v，正文 %q", j.UsedQuestions["q1"], j.Gate.Wait, j.Question.Question)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// r5Open 走到评审留着一条意见 x、信已经送过一轮的样子，返回这一眼的事实。
func r5Open(t *testing.T) (*runner, facts) {
	t.Helper()
	j := s4Judge(t)
	task.Put(task.Config.Tree+"/code", []byte("A"), 0o600)
	v := j.snapshot()
	at := facts{Code: v.Code, Table: v.Table}
	j.record("step", at)
	done := at
	done.Receipt = j.Gate.Letter.ID
	j.record("step", done)
	j.record("check.result", facts{Result: &result{Fails: []issue{}}})
	j.record("review.result", facts{Result: &result{Open: []issue{{ID: "x", Text: "待改"}}}})
	if got := j.record("step", at); got != "return" || j.Session != "idle" {
		t.Fatalf("没摆成要验的样子：评审有意见该退回，实际 %q，会话 %s", got, j.Session)
	}
	return j, at
}

func r5Look(j *runner) {
	v := j.snapshot()
	j.advance(j.observe(v), v)
}

// r5Next 接班的裁判：只有流水里有的，它才知道。
func r5Next(old *runner) *runner {
	j := replay(true)
	j.h = old.h
	return j
}

// r5Verify 递上对 x 的申诉，走到正在核对。
func r5Verify(t *testing.T) *runner {
	t.Helper()
	j, _ := r5Open(t)
	task.Save(task.Config.Tree+"/.fw/dispute.json", task.Request{ID: "d", Contract: 1, Issue: "x", Evidence: "见测试"})
	r5Look(j)
	if j.Stage != "verify" || j.Gate.Wait != nil {
		t.Fatalf("没摆成要验的样子：该在核对，实际阶段 %q，等的是 %+v", j.Stage, j.Gate.Wait)
	}
	return j
}

// 正在核对申诉，来了一个问题：规格先看问题、再看申诉，核对只是外层自己加的准备，不能挡在问题前面。
// 问题马上摆出来，核对照跑，题没答之前不拿结论推着往下走。
// 答了题约定就换一版（next_step.py 的 new_version：答题也好，改约定也好，都走这里），旧约定下的申诉由规格退掉，
// 外层不许替它改版本号：意见 x 跟着回答一起再送给开发，它不服可以照新的一版再申诉。
func TestQuestionIsAskedDuringVerification(t *testing.T) {
	answer := func(t *testing.T, j *runner) {
		if why := ask(t, j, "a.json", task.Message{Op: "answer", Args: []string{task.Num(j.Gate.Wait.ID), "好"}}); why != "" {
			t.Fatalf("答不上：%s", why)
		}
	}
	contract := func(t *testing.T, j *runner) {
		if why := ask(t, j, "c.json", task.Message{Op: "contract", Args: []string{"2", "新约定"}}); why != "" {
			t.Fatalf("没摆成要验的样子：换不了约定：%s", why)
		}
	}
	edit := func(t *testing.T, j *runner) { task.Put(task.Config.Tree+"/code", []byte("B"), 0o600) }
	for what, c := range map[string]struct {
		asked bool
		then  func(t *testing.T, j *runner)
		stage string // 之后该到哪一步；空的是申诉被规格退掉、信再送出去
	}{
		"答了题，旧约定下的申诉退掉":  {true, answer, ""},
		"改了约定，旧申诉退掉（对照）": {false, contract, ""},
		"没有问题，接着申诉（对照）":  {false, nil, "appeal"},
		"代码变了，重新核对（对照）":  {false, edit, "verify"},
	} {
		t.Run(what, func(t *testing.T) {
			j := r5Verify(t)
			if c.asked {
				task.Save(task.Config.Tree+"/.fw/question.json", task.Request{ID: "q", Contract: 1, Question: "先问一句"})
				r5Look(j)
				if w := j.Gate.Wait; w == nil || w.Kind != "question" || j.Question.Question != "先问一句" {
					t.Fatalf("核对中来了问题，该马上问你；实际等的是 %+v，阶段 %q", w, j.Stage)
				}
				if j.Stage != "verify" {
					t.Fatalf("问题摆出来，核对不用因此取消；阶段成了 %q", j.Stage)
				}
			}
			j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "成立"}})
			if c.asked {
				r5Look(j)
				if j.Gate.Wait == nil || j.Gate.Wait.Kind != "question" {
					t.Fatalf("题还没答，核对结论不能推着往下走；实际等的是 %+v", j.Gate.Wait)
				}
			}
			if c.then != nil {
				c.then(t, j)
			}
			r5Look(j)
			if j.Stage != c.stage {
				t.Fatalf("该到 %q，实际阶段 %q，等的是 %+v", c.stage, j.Stage, j.Gate.Wait)
			}
			if c.stage != "" {
				return
			}
			b, err := os.ReadFile(task.Config.Tree + "/.fw/inbox/" + task.Num(j.Gate.Letter.ID) + ".md")
			if err != nil || !strings.Contains(string(b), "fix x：待改") {
				t.Fatalf("旧申诉退掉以后，意见 x 该再送给开发，信里是：\n%s（%v）", b, err)
			}
			v := j.snapshot() // 办完这封信，照新的一版再申诉，照样有人核对
			done := facts{Code: v.Code, Table: v.Table, Receipt: j.Gate.Letter.ID, Dispute: &task.Request{ID: "d2", Contract: 2, Issue: "x", Evidence: "还是不服"}}
			j.advance(done, v)
			if j.Stage != "verify" || j.Dispute.ID != "d2" {
				t.Errorf("照新的一版再申诉，该去核对；实际阶段 %q，申诉 %+v", j.Stage, j.Dispute)
			}
		})
	}
}

// 裁定申诉时带的那句话（docs/files.md 答应可以带）：一直留到送到，一字不差。
// 听评审的，跟着那条意见进下一封信；听开发的，这条撤了，话留在流水和现状里，下一封给开发的信带上，只送一次。
func TestDecisionSentenceIsDelivered(t *testing.T) {
	const say = "名字别叫 x，叫“出口”；别的照旧"
	settle := func(t *testing.T, side string) *runner {
		j := r5Verify(t)
		j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "核对不了"}})
		r5Look(j)
		if w := j.Gate.Wait; w == nil || w.Kind != "dispute" || w.Arg != "x" {
			t.Fatalf("没摆成要验的样子：该等你裁定 x，实际 %+v", w)
		}
		if why := ask(t, j, "d.json", task.Message{Op: "decide", Args: []string{task.Num(j.Gate.Wait.ID), side, say}}); why != "" {
			t.Fatalf("docs/files.md 写了可以带一句话，却没收下：%s", why)
		}
		return j
	}
	letter := func(t *testing.T, j *runner) string {
		b, err := os.ReadFile(task.Config.Tree + "/.fw/inbox/" + task.Num(j.Gate.Letter.ID) + ".md")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	t.Run("听评审", func(t *testing.T) {
		j := settle(t, "review")
		r5Look(j)
		if mail := letter(t, j); !strings.Contains(mail, say) || !strings.Contains(mail, "ruled x") {
			t.Errorf("你说的那句话没跟着 x 进信：\n%s", mail)
		}
	})
	t.Run("听开发", func(t *testing.T) {
		j := settle(t, "dev")
		r5Look(j)
		if !strings.Contains(string(task.JSON(replay(false).State)), say) {
			t.Error("你说的那句话重放以后找不到了：没记进流水")
		}
		j.publish()
		if b, _ := os.ReadFile(task.Dir + "state.json"); !strings.Contains(string(b), say) {
			t.Error("你说的那句话在现状里看不见")
		}
		for i, want := range []int{1, 0} { // 下一封带上，再下一封不再说
			v := task.Num(j.Gate.Contract + 1)
			if why := ask(t, j, "c"+v+".json", task.Message{Op: "contract", Args: []string{v, "新约定 " + v}}); why != "" {
				t.Fatalf("没摆成要验的样子：换不了约定：%s", why)
			}
			r5Look(j)
			mail := letter(t, j)
			if n := strings.Count(mail, say); n != want || want == 1 && !strings.Contains(mail, "x") {
				t.Errorf("裁定以后第 %d 封信里，那句话该有 %d 次，实际 %d 次：\n%s", i+1, want, n, mail)
			}
			task.Save(task.Config.Tree+"/.fw/done/"+task.Num(j.Gate.Letter.ID)+".json", map[string]any{"letter": j.Gate.Letter.ID, "how": "changed", "note": "改了"})
			r5Look(j)
		}
	})
}

// 这一代客户端的钩子消息缺了轮号：不能当成没来过。对话记录里看得出在忙，就是在忙；
// 两头都看不出来，就是不确定，不能放行，现状里说清是哪一种钩子缺了什么。下一轮好好开始、好好停下，就清楚了。
func TestIncompleteHookIsNotTakenAsIdle(t *testing.T) {
	merge := func(t *testing.T, j *runner, name string) bool {
		if j.Gate.Wait != nil {
			task.Save(task.Dir+"in/"+name, task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
			j.input(task.Files("in"))
		}
		return j.Gate.Done
	}
	page := func(t *testing.T) *runner {
		j := r5Page(t)
		s10Seat(j, proc.Self())
		j.Transcript = task.Dir + "chat"
		task.Put(j.Transcript, []byte(`{"type":"say","text":"早先聊的"}`+"\n"), 0o600)
		j.transcript(j.view)
		return j
	}
	hookSays := func(j *runner, op, turn string) {
		me := proc.Self()
		task.Save(task.Dir+"in/"+op+turn+".json", task.Message{Op: op, Launch: 1, SeatGen: s10Gen, PID: me.PID, HookPID: me.PID, HookBorn: me.Born, Turn: turn, Session: "s", Path: j.Transcript})
		j.input(task.Files("in"))
	}
	appendChat := func(j *runner, text string) {
		f, err := os.OpenFile(j.Transcript, os.O_APPEND|os.O_WRONLY, 0o600)
		task.Must(err)
		_, err = f.WriteString(text)
		task.Must(err)
		task.Must(f.Close())
	}
	t.Run("记录里有这一轮", func(t *testing.T) {
		j := page(t)
		appendChat(j, `{"type":"start","turn":"t2","prompt":""}`+"\n")
		hookSays(j, "start", "")
		if j.Session != "busy" || merge(t, j, "m.json") {
			t.Errorf("对话记录里正忙着，会话却是 %s，合并收下了=%v", j.Session, j.Gate.Done)
		}
	})
	t.Run("记录里也没有", func(t *testing.T) {
		j := page(t)
		hookSays(j, "start", "")
		done := merge(t, j, "m.json")
		said := j.Warning + j.Problem
		if done || !strings.Contains(said, "start") || !strings.Contains(said, "turn_id") {
			t.Errorf("开始的钩子缺轮号，说不清忙不忙：合并收下了=%v（不该收），现状里说的是 %q（该说清哪一种钩子缺了什么）", done, said)
		}
		if done {
			return
		}
		hookSays(j, "start", "t3")
		hookSays(j, "stop", "t3")
		for range 4 {
			j.tick()
		}
		if !merge(t, j, "m2.json") {
			t.Errorf("后来一轮好好开始、好好停下了，还是不能合并：会话 %s，%q", j.Session, j.Warning+j.Problem)
		}
	})
	// 那份缺轮号的钩子收下就删了：裁判这时候换人，接班的只能从流水里知道还有这件事没弄清。
	t.Run("记录里也没有，裁判换了人", func(t *testing.T) {
		old := page(t)
		hookSays(old, "start", "")
		j := r5Next(old)
		if done := merge(t, j, "m.json"); done || !strings.Contains(string(task.JSON(j.State)), "turn_id") {
			t.Errorf("接班的裁判不知道有个开始的钩子没弄清：合并收下了=%v（不该收），现状：%s", done, task.JSON(j.State))
			return
		}
		hookSays(j, "start", "t3")
		hookSays(j, "stop", "t3")
		for range 4 {
			j.tick()
		}
		if !merge(t, j, "m2.json") {
			t.Errorf("后来一轮好好开始、好好停下了，接班的还是不让合并：会话 %s，%q", j.Session, j.Warning+j.Problem)
		}
	})
	t.Run("停下的缺轮号", func(t *testing.T) {
		j := page(t)
		hookSays(j, "start", "t3")
		hookSays(j, "stop", "")
		said := j.Warning + j.Problem
		if j.Session == "idle" || merge(t, j, "m.json") || !strings.Contains(said, "stop") || !strings.Contains(said, "turn_id") {
			t.Errorf("停下的钩子缺轮号，不知道停的是哪一轮：会话 %s，合并收下了=%v，现状里说的是 %q（该说清哪一种钩子缺了什么）", j.Session, j.Gate.Done, said)
		}
	})
	t.Run("一轮好好的（对照）", func(t *testing.T) {
		j := page(t)
		hookSays(j, "start", "t3")
		if busy := j.Session; busy != "busy" {
			t.Errorf("开始了，会话却是 %s", busy)
		}
		hookSays(j, "stop", "t3")
		if !merge(t, j, "m.json") {
			t.Errorf("好好停下了，该能合并：会话 %s，%q", j.Session, j.Warning+j.Problem)
		}
	})
}

// 编号由客户端自己起，换了一个会话，新的那个不知道旧的用过什么：真的 Codex 在两个会话里起过一样的编号。
// 新会话拿同一个编号问了别的，是新问题，要问你；旧会话留下的那份文件原样还在，不是新问题，不能再问一遍（原则三，规则一）。
func TestRequestIDBelongsToItsSession(t *testing.T) {
	for what, c := range map[string]struct {
		text    string
		current bool // 照现在这一版约定写的；不然还是第 1 版
		asked   bool
	}{"新会话问了别的": {"新会话问的", true, true}, "旧文件原样留着（对照）": {"旧会话问的", false, false}} {
		for _, kind := range []string{"question", "dispute"} {
			t.Run(kind+"/"+what, func(t *testing.T) {
				j, _ := r5Open(t)
				s10Seat(j, proc.Self())
				put := func(text string, contract int) {
					r := task.Request{ID: "same", Contract: contract, Question: text}
					if kind == "dispute" {
						r = task.Request{ID: "same", Contract: contract, Issue: "x", Evidence: text}
					}
					task.Save(task.Config.Tree+"/.fw/"+kind+".json", r)
				}
				put("旧会话问的", 1)
				r5Look(j)
				if kind == "question" {
					if w := j.Gate.Wait; w == nil || w.Kind != "question" {
						t.Fatalf("没摆成要验的样子：旧会话的问题该问你，实际 %+v", w)
					}
					if why := ask(t, j, "a.json", task.Message{Op: "answer", Args: []string{task.Num(j.Gate.Wait.ID), "好"}}); why != "" {
						t.Fatalf("没摆成要验的样子：答不上：%s", why)
					}
				} else {
					if j.Stage != "verify" {
						t.Fatalf("没摆成要验的样子：旧会话的申诉该去核对，实际 %q", j.Stage)
					}
					j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "不成立"}})
					r5Look(j)
				}
				if j.Gate.Wait != nil || j.Stage != "" {
					t.Fatalf("没摆成要验的样子：旧的那一条该办完了，实际等的是 %+v，阶段 %q", j.Gate.Wait, j.Stage)
				}
				j.record("launch", facts{ID: "dev", Gen: "dev2"}) // 换了一个会话
				contract := 1
				if c.current { // 答过题，约定已经换了一版
					contract = j.Gate.Contract
				}
				put(c.text, contract)
				r5Look(j)
				asked := j.Gate.Wait != nil && j.Gate.Wait.Kind == "question" && j.Question.Question == c.text
				if kind == "dispute" {
					asked = j.Stage == "verify" && j.Dispute.Evidence == c.text
				}
				if live, again := j.UsedQuestions, replay(false).UsedQuestions; !reflect.DeepEqual(live, again) || !reflect.DeepEqual(j.UsedDisputes, replay(false).UsedDisputes) {
					t.Errorf("办过了哪些，重放以后不一样：当场 %v %v，重放 %v", live, j.UsedDisputes, again)
				}
				if asked != c.asked {
					t.Errorf("新会话那一份编号也叫 same：当成新的办了=%v，该是 %v（等的是 %+v，阶段 %q，提醒 %q）", asked, c.asked, j.Gate.Wait, j.Stage, j.Warning)
				}
			})
		}
	}
}

// 裁定时带的话跟着那一次裁定，不跟着编号：话还没送出去，你把那条意见撤了；后来评审又用同一个编号提了另一条，
// 那句话不能跟着新的这一条送出去，说成是你裁定过的（原则三，编号按来源认）。
func TestDecisionSentenceDoesNotFollowAReusedID(t *testing.T) {
	const say = "照评审说的改"
	for what, successor := range map[string]bool{"同一个裁判": false, "撤掉以后裁判换了人": true} {
		t.Run(what, func(t *testing.T) {
			j := r5Verify(t)
			j.record("verify.result", facts{Code: j.view.Code, Table: j.view.Table, Result: &result{Proof: "核对不了"}})
			r5Look(j)
			if w := j.Gate.Wait; w == nil || w.Kind != "dispute" {
				t.Fatalf("没摆成要验的样子：该等你裁定，实际 %+v", w)
			}
			for _, m := range []task.Message{
				{Op: "decide", Args: []string{task.Num(j.Gate.Wait.ID), "review", say}},
				{Op: "contract", Args: []string{"2", "那条不要了", "--drop", "x"}},
			} {
				if why := ask(t, j, m.Op+".json", m); why != "" {
					t.Fatalf("没摆成要验的样子：%s 没收下：%s", m.Op, why)
				}
			}
			if successor {
				j = r5Next(j)
				if !strings.Contains(string(task.JSON(j.State)), say) {
					t.Error("裁判换了人，你那句话从现状里没了")
				}
			}
			v := j.snapshot()
			at := facts{Code: v.Code, Table: v.Table}
			j.advance(at, v)
			at.Receipt = j.Gate.Letter.ID
			j.advance(at, v) // 办完换约定那封信，去查
			if j.Stage != "check" {
				t.Fatalf("没摆成要验的样子：该去查了，实际 %q，等的是 %+v", j.Stage, j.Gate.Wait)
			}
			j.record("check.result", facts{Code: v.Code, Table: v.Table, Result: &result{Fails: []issue{}}})
			j.record("review.result", facts{Code: v.Code, Table: v.Table, Result: &result{Open: []issue{{ID: "x", Text: "另一件事"}}}})
			at.Receipt = 0
			j.advance(at, v)
			b, err := os.ReadFile(task.Config.Tree + "/.fw/inbox/" + task.Num(j.Gate.Letter.ID) + ".md")
			if err != nil || !strings.Contains(string(b), "另一件事") {
				t.Fatalf("没摆成要验的样子：新的 x 该送给开发，信里是：\n%s（%v）", b, err)
			}
			if strings.Contains(string(b), say) {
				t.Errorf("你那句话说的是撤掉的那一条，却跟着新的 x 送出去了：\n%s", b)
			}
		})
	}
}

// 对话记录是客户端自己的格式：同一行里别的键写了两遍，不是我们的事，轮次照样认。
func TestTranscriptAllowsDuplicateClientKeys(t *testing.T) {
	j := s4Judge(t)
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self())
	j.Transcript = task.Dir + "chat"
	task.Put(j.Transcript, []byte(`{"type":"start","turn":"t1","prompt":"","meta":1,"meta":2}`+"\n"), 0o600)
	j.transcript(j.view)
	if j.Session != "busy" || j.Turn != "t1" {
		t.Errorf("客户端自己的键写了两遍，这一轮就认不出来了：会话 %s，轮 %q", j.Session, j.Turn)
	}
}
