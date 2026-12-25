package main

import (
	"os/exec"
	"testing"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第 11 段：一轮按“座位那一代 + 轮号”认。两代客户端可以用同一个轮号，旧一代迟到的结束结不了新一代的那一轮。

// s11Seat 让 gen 这一代坐上开发那一格，对话记录换成空的一份。
func s11Seat(j *runner, gen task.Generation) {
	j.record("launch", facts{ID: "dev", Gen: gen})
	r := proc.Self()
	r.SeatGen = gen
	task.Save(hook.Path("dev", 1), proc.Client{Record: r, Launch: 1})
}

// s11Post 是 gen 这一代的客户端发来的一条钩子，照真的那样投进收件夹。
func s11Post(j *runner, gen task.Generation, op string) {
	me := proc.Self()
	saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: op, Launch: 1, SeatGen: gen, Session: "s", Path: task.Dir + "chat",
		Turn: "t1", Prompt: "聊一句", PID: me.PID, HookPID: me.PID, HookBorn: me.Born})
	j.soon()
	j.input(task.Files("in"))
}

// 新一代正在办 t1，旧一代 t1 停下的钩子迟到：新一代照旧在忙；重放以后也一样。
func TestLateEndCannotSettleNextSeat(t *testing.T) {
	j := newJudge(t)
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	j.record("restart", facts{})
	old := task.Generation("dev0")
	s11Seat(j, s10Gen)
	s11Post(j, s10Gen, "start")
	if !j.sameTurn(s10Gen, "t1") || j.Session != "busy" {
		t.Fatalf("没摆成要验的样子：%s/%s %s", j.TurnGen, j.Turn, j.Session)
	}
	s11Post(j, old, "stop")
	for _, j := range []*runner{j, replay(false)} {
		if j.Session != "busy" || !j.sameTurn(s10Gen, "t1") {
			t.Errorf("旧一代 t1 迟到的结束，结掉了新一代的 t1：会话 %s，现在这一轮 %s/%s", j.Session, j.TurnGen, j.Turn)
		}
	}
}

// 两代先后用同一个轮号：各算各的，去重记录也分开。
func TestTurnIDReusedByNextSeat(t *testing.T) {
	j := newJudge(t)
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	j.record("restart", facts{})
	s11Seat(j, "dev0")
	s11Post(j, "dev0", "start")
	s11Post(j, "dev0", "stop")
	if j.Session != "idle" {
		t.Fatalf("没摆成要验的样子：旧一代的 t1 该停下了，会话 %s", j.Session)
	}
	s11Seat(j, s10Gen)
	s11Post(j, s10Gen, "start")
	if j.Session != "busy" || !j.sameTurn(s10Gen, "t1") {
		t.Errorf("新一代用了同一个轮号，就当成办过了：会话 %s，现在这一轮 %s/%s", j.Session, j.TurnGen, j.Turn)
	}
}
