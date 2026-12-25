package main

import (
	"slices"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

// 评审 G24：原来的暂停单测给的“hold”根本不是选项，走的是普通答题。这里摆一道真带“先停下”选项的题。
func TestHoldIsNotAnAnswer(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	q := &task.Request{ID: "q1", Contract: 1, Question: "旧的重复怎么处理？", Options: []struct{ Key, Kind, Text, Effect string }{
		{Key: "1", Kind: "choice", Text: "删掉"}, {Key: "2", Kind: "hold", Text: "先停下"}}}
	j.record("step", facts{Code: "c1", Question: q, QuestionFile: &task.FileID{Ino: 1}})
	if j.Gate.Wait == nil || j.Gate.Wait.Kind != "question" {
		t.Fatalf("题没摆出来：%+v", j.Gate.Wait)
	}
	first := j.Gate.Wait.ID
	answer := func(id int, key string) string {
		return j.record("ctl.answer", facts{ID: key + task.Num(id), Message: &task.Message{Op: "answer", Args: []string{task.Num(id), key}}})
	}
	if answer(first, "2") == "reject" {
		t.Fatal("“先停下”没收下")
	}
	if !j.Gate.Paused || !slices.Contains(j.Held, "user") || j.Gate.Contract != 1 {
		t.Fatalf("先停下该是暂停、约定不动：paused=%v held=%v 约定第 %d 版", j.Gate.Paused, j.Held, j.Gate.Contract)
	}
	if answer(first, "1") != "reject" {
		t.Fatal("停着的时候，旧题的回答收下了")
	}
	j.record("ctl.resume", facts{ID: "r", Message: &task.Message{Op: "resume"}})
	again := j.Gate.Wait
	if again == nil || again.Kind != "question" || again.ID == first {
		t.Fatalf("继续以后，题该换个号重新摆出来：%+v", again)
	}
	if answer(first, "1") != "reject" {
		t.Fatal("旧题号的回答收下了")
	}
	if answer(again.ID, "1") == "reject" || j.Gate.Contract != 2 || j.Texts["answer "+task.Num(again.ID)] != "删掉" {
		t.Fatalf("新题号的回答该收下、约定换版、记下原话：约定第 %d 版，原话 %q", j.Gate.Contract, j.Texts["answer "+task.Num(again.ID)])
	}
}
