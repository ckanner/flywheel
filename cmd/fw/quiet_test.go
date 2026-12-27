package main

import (
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestWaitingForQuietDoesNotRebuildAnUndeliverableTree(t *testing.T) {
	j := r5Page(t)
	t.Cleanup(j.cancel)
	rounds := r5Reads(t, j)
	j.Gate.Wait = nil
	task.Config.MS.Quiet = 60000
	j.LastGate.Stir = task.Awake()
	for range 3 {
		j.tick()
	}
	if j.Gate.Wait != nil || rounds() != 0 || j.Problem != "" || j.Warning != "" {
		t.Fatalf("等待期间摆了页或重查内容：%+v %d %q %q", j.Gate.Wait, rounds(), j.Problem, j.Warning)
	}
	j.LastGate.Stir -= 61000
	j.tick()
	if j.Gate.Wait == nil || j.Gate.Wait.Kind != "deliver" || rounds() != 1 {
		t.Fatalf("到时该重新读一遍：%+v %d", j.Gate.Wait, rounds())
	}
}

func TestNewQuestionDoesNotWaitForDelivery(t *testing.T) {
	j := r5Page(t)
	t.Cleanup(j.cancel)
	j.Gate.Wait = nil
	task.Config.MS.Quiet = 60000
	j.LastGate.Stir = task.Awake()
	task.Save(mailDir()+"question.json", task.Request{ID: "q", Contract: 1, Question: "还要一份吗？"})
	j.tick()
	if w := j.Gate.Wait; w == nil || w.Kind != "question" {
		t.Fatalf("等待期间没有收下问题：%+v", w)
	}
}
