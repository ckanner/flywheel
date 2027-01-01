package main

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// deafClient 是上一代留下的客户端：叫它退它不理，杀得掉。登记成不是现在这一代的。
func deafClient(t *testing.T, j *runner) proc.Record {
	t.Helper()
	ready := t.TempDir() + "/ready"
	c := exec.Command("sh", "-c", `trap "" TERM; : > "$1"; exec sleep 60`, "sh", ready)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	task.Must(c.Start())
	gone := make(chan struct{})
	go func() { c.Wait(); close(gone) }()
	t.Cleanup(func() { c.Process.Kill(); <-gone })
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case <-gone:
			t.Fatal("没摆成：客户端自己先退了")
		case <-time.After(5 * time.Millisecond):
		}
	}
	r := proc.Lookup(c.Process.Pid)
	r.SeatGen = "devOld"
	old := j.Gate.Launch + 5
	task.Save(hook.Path("dev", old), proc.Client{Record: r, Launch: old})
	return r
}

// 上一代的客户端不理会退出信号：等过宽限就杀，杀掉了、核空了就是收成，不停下来等人。
// 平常那一眼给两秒，按继续、裁判重起再收给三秒，都不超过叫它退的宽限（第五轮评审 BM01）。
func TestDeafClientIsCollectedInTime(t *testing.T) {
	stuck := func(j *runner) { // 上一回没收动，停着
		j.report("seat", errors.New("上一回没收动"))
		if !j.Cleanup || !j.Gate.Paused || !slices.Contains(j.Held, "seat") {
			t.Fatalf("没摆成要验的样子：%s", v5Show(j))
		}
	}
	for name, c := range map[string]struct {
		before, act func(j *runner)
	}{
		"平常那一眼，两秒": {func(*runner) {}, func(j *runner) { j.clients(j.h.Visible()) }},
		"按继续，三秒": {stuck, func(j *runner) {
			saveIn(task.Dir+"in/"+task.Token()+".json", task.Message{Op: "resume"})
			j.input(task.Files("in"))
		}},
		"裁判重起，三秒": {stuck, func(j *runner) { j.retryCleanup() }},
	} {
		t.Run(name, func(t *testing.T) {
			j := s4Judge(t)
			j.record("step", facts{Code: j.snapshot().Code})
			s10Seat(j, proc.Self())
			r := deafClient(t, j)
			c.before(j)
			start := time.Now()
			c.act(j)
			took := time.Since(start)
			if r.Alive() {
				t.Fatalf("没收掉它（%v）：%s", took, v5Show(j))
			}
			if name == "裁判重起，三秒" && !j.Cleanup && j.Problem == "" { // 收成了；原来停着的照旧等你按继续
				t3Ask(t, j, "resume")
			}
			if j.Cleanup || slices.Contains(j.Held, "seat") || j.Gate.Paused {
				t.Errorf("已经杀掉、组也空了（%v），却说没收成：清理没完=%v，停着=%v，%s", took, j.Cleanup, j.Gate.Paused, v5Show(j))
			}
			if took > 3500*time.Millisecond {
				t.Errorf("一组最多收三秒，花了 %v", took)
			}
		})
	}
}
