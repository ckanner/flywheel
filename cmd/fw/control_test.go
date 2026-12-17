package main

import (
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
	"testing"
)

func TestHoldAndQuota(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	j := runner{State: task.Replay(false)}
	w := gate.Seen{Question: &gate.Question{Contract: 1}}
	j.Gate.Step(w)
	m := task.Message{Op: "answer", Args: []string{"1", "hold"}}
	if !j.control(m, w) {
		t.Fatal("未收下暂停")
	}
	j.Gate.QuotaOut()
	j.control(task.Message{Op: "resume"}, w)
	if j.Gate.Paused || !j.Gate.Quota || j.control(m, w) {
		t.Fatal("误解开额度或收下旧回答")
	}
}
func TestBadResult(t *testing.T) {
	if (result{}).valid("check") || !(result{Fails: []issue{}}).valid("check") || (result{Open: []issue{{ID: "x"}}}).valid("review") {
		t.Fatal("结果校验有误")
	}
}
