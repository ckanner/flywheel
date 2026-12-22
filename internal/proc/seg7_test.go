package proc

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// 起一份 fw run，等它自己退：退出码、说了什么、花了多久。ms 是配置里的 ms.run，0 是不写。
func s7Run(t *testing.T, block string, ms int, env ...string) (int, string, time.Duration) {
	t.Helper()
	spec := task.Spec{}
	spec.MS.Run = ms
	task.Save(task.Dir+"spec.json", spec)
	c := exec.Command(task.Self, "run", "T1")
	c.Env = append(os.Environ(), append(env, "REX_BLOCK="+block)...)
	var out strings.Builder
	c.Stdout, c.Stderr = &out, &out
	at := time.Now()
	err := c.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return c.ProcessState.ExitCode(), out.String(), time.Since(at)
}

func s7Home(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_PROC_TEST", "yes")
	t.Setenv("FW_HOST", "none")
	task.Init("run", "T1")
	task.Mk(task.Dir)
}

// 找回开格的同时，你在另一格里也手动起了一份：两份抢同一把锁，输的那一份没轮到。
// 这是正常的事，不是出错：说清楚已经有一份在跑、在哪，自己退，不许在你眼前崩一屏，也不动赢家的登记。
func TestSecondRunLeavesQuietly(t *testing.T) {
	s7Home(t)
	winner := MustLock(task.Dir+"run.lock", time.Time{})
	defer winner.Close()
	me := Self()
	me.Block = "winner"
	task.Save(task.Dir+"run.json", RunRecord{Record: me, Gen: "p1", JudgeGen: "j1"})
	task.Save(task.Dir+"host.json", map[string]any{"Panes": map[string]any{"run": map[string]any{"Gen": "r2", "Phase": "ready", "Launch": 0}}})
	for what, c := range map[string]struct {
		block    string
		min, max time.Duration
	}{"在窗格里，等满期限": {"second", 2500 * time.Millisecond, 4600 * time.Millisecond}, "在你自己的终端里，当场就退": {"", 0, 2 * time.Second}} {
		s7Run(t, "", 2500)                                           // 跑热
		code, out, took := s7Run(t, c.block, 2500, "FW_PANE_GEN=r2") // 期限给长：带竞态检测时光起进程就要一秒，“当场”和“等满”要分得开
		if took < c.min || took > c.max {
			t.Errorf("%s：花了 %v，不是照 ms.run 来的", what, took)
		}
		if code != 0 || strings.Contains(out, "panic") || !strings.Contains(out, "winner") || !strings.Contains(out, strconv.Itoa(me.PID)) {
			t.Errorf("%s：该说一句谁在跑再退，实际退出 %d：\n%s", what, code, out)
		}
		if now := Registration(); now.Record != me || now.Gen != "p1" {
			t.Errorf("%s：没抢到，却改了赢家的登记：%+v", what, now)
		}
		if _, err := os.Stat(task.Generation("r2").Starting()); err == nil {
			t.Errorf("%s：没抢到，却留下了启动身份", what)
		}
	}
}

// 登记里的那个进程早没了：不能指着它说“它在跑”。
func TestSecondRunDoesNotNameTheDead(t *testing.T) {
	s7Home(t)
	defer MustLock(task.Dir+"run.lock", time.Time{}).Close()
	task.Save(task.Dir+"run.json", RunRecord{Record: Record{PID: os.Getpid(), Born: 1, Block: "gone"}, Gen: "p1", JudgeGen: "j1"})
	if code, out, _ := s7Run(t, "", 0); code != 0 || strings.Contains(out, "gone") || strings.TrimSpace(out) == "" {
		t.Errorf("退出 %d，说的是：%s", code, out)
	}
}

// 锁文件坏了是真的出错，不能当成“已经有一份在跑”悄悄走掉。
func TestSecondRunReportsBrokenLock(t *testing.T) {
	s7Home(t)
	task.Mk(task.Dir + "run.lock")
	if code, out, _ := s7Run(t, "second", 300); code == 0 || !strings.Contains(out, "run.lock") {
		t.Errorf("锁打不开，退出 %d，说的是：%s", code, out)
	}
}
