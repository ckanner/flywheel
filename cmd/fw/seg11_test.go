package main

import (
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第 11 段：一轮按“座位那一代 + 轮号”认。两代客户端可以用同一个轮号，旧一代迟到的结束结不了新一代的那一轮。

// 新一代正在办 t1，旧一代 t1 的结束、补结、停下的钩子迟到：新一代照旧在忙；重放以后也一样。
func TestLateEndCannotSettleNextSeat(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	old := task.Generation("dev0")
	j.record("hook.start", facts{Message: &task.Message{Op: "start", Launch: 1, SeatGen: s10Gen, Turn: "t1", PID: 1}})
	if !j.sameTurn(s10Gen, "t1") || j.Session != "busy" {
		t.Fatalf("没摆成要验的样子：%s/%s %s", j.TurnGen, j.Turn, j.Session)
	}
	for _, kind := range []string{"end", "interrupted", "timeout"} {
		j.record(kind, facts{ID: "t1", Gen: old})
	}
	j.record("hook.stop", facts{Message: &task.Message{Op: "stop", Launch: 1, SeatGen: old, Turn: "t1"}})
	for _, j := range []*runner{j, replay(false)} {
		if j.Session != "busy" || !j.sameTurn(s10Gen, "t1") {
			t.Errorf("旧一代 t1 迟到的结束，结掉了新一代的 t1：会话 %s，现在这一轮 %s/%s", j.Session, j.TurnGen, j.Turn)
		}
	}
}

// 两代先后用同一个轮号：各算各的，去重记录也分开。
func TestTurnIDReusedByNextSeat(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	j.record("hook.start", facts{Message: &task.Message{Op: "start", Launch: 1, SeatGen: "dev0", Turn: "t1", PID: 1}})
	j.record("end", facts{ID: "t1", Gen: "dev0"})
	j.record("hook.stop", facts{Message: &task.Message{Op: "stop", Launch: 1, SeatGen: "dev0", Turn: "t1"}})
	j.record("hook.start", facts{Message: &task.Message{Op: "start", Launch: 1, SeatGen: s10Gen, Turn: "t1", PID: proc.Self().PID}})
	if j.Session != "busy" || !j.sameTurn(s10Gen, "t1") {
		t.Errorf("新一代用了同一个轮号，就当成办过了：会话 %s，现在这一轮 %s/%s", j.Session, j.TurnGen, j.Turn)
	}
}
