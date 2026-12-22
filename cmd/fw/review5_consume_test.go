package main

import (
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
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
		{"裁定申诉时多说的一句话没处放", dispute, "decide", []string{"@", "review", "顺便改个名字"}, false},
		{"裁定申诉（对照）", dispute, "decide", []string{"@", "review"}, true},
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
			// docs/files.md 给 decide 留了“一句话”：拒绝，或者收下并且真的留住，都行，不许收下又扔掉
			if c.op == "decide" && len(c.args) == 3 && why == "" && strings.Contains(string(task.JSON(j.State)), c.args[2]) {
				return
			}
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
