package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第十六轮评审（AM01–AM14）里现状该怎么说的几条。

func stateSays(t *testing.T) (line string, needs bool, all string) {
	t.Helper()
	got := s3State(t)
	line, _ = got["line"].(string)
	needs, _ = got["needs_you"].(bool)
	return line, needs, string(task.JSON(got))
}

// AM03 上回停止没停成、平常那些回又出了故障：谁新说谁。停妥了，两样都不提（AM13）。
func TestStateSaysTheNewerTrouble(t *testing.T) {
	const stop, fault = "停止未能确认", "坏的事件"
	for name, c := range map[string]struct {
		stop, fault, recovered int64
		over                   bool
		want                   string
	}{
		"停不成在后":       {20, 10, 0, false, stop},
		"故障在后":        {10, 20, 0, false, fault},
		"故障在后，又恢复了":   {10, 20, 30, false, stop},
		"只有停不成":       {20, 0, 0, false, stop},
		"只有故障":        {0, 20, 0, false, fault},
		"停妥了，停不成在后":   {20, 10, 0, true, "已停止"},
		"停妥了，故障在后":    {10, 20, 0, true, "已停止"},
		"停妥了，两样都没有":   {0, 0, 0, true, "已停止"},
		"没停，两样都没有，照旧": {0, 0, 0, false, "在写 · 第 1 次"},
	} {
		t.Run(name, func(t *testing.T) {
			j := newJudge(t)
			j.Line, j.StopComplete = "在写 · 第 1 次", c.over
			task.Save(task.Dir+"state.json", j.State)
			var run proc.RunRecord
			if c.stop != 0 {
				run.StopFailed.Phase, run.StopFailed.Reason, run.StopFailed.At = "清理", "收不完", c.stop
				task.Save(task.Dir+"run.json", run)
			}
			if c.fault != 0 {
				task.Save(task.Dir+"failure.json", proc.Failure{Role: "judge", Phase: "重放", Reason: fault, Count: 3, Held: true, At: c.fault, Recovered: c.recovered})
			}
			line, needs, all := stateSays(t)
			if !strings.Contains(line, c.want) || needs != (c.want == stop || c.want == fault) {
				t.Errorf("该说 %q：%s", c.want, all)
			}
		})
	}
}

// AM01 有人按过停止，办它的进程全没了：现状照实说没办完、没有进程在办，给出再按停止的命令，要你来。还有进程在办，不这么说。
func TestStateSaysNobodyIsStopping(t *testing.T) {
	for _, alive := range []bool{false, true} {
		j := newJudge(t)
		j.Line = "正在停止"
		task.Save(task.Dir+"state.json", j.State)
		task.Mk(task.Dir + "in")
		task.Save(task.Dir+"in/s.json", task.Message{Op: "stop"})
		old := time.Now().Add(-20 * time.Second)
		task.Must(os.Chtimes(task.Dir+"in/s.json", old, old))
		if alive {
			task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Self(), Gen: "p1", JudgeGen: "j1", StopOnly: true})
		}
		line, needs, all := stateSays(t)
		idle := strings.Contains(line, "停止没办完") && strings.Contains(line, "没有进程在办") && strings.Contains(line, task.Ctl("stop", task.ID, task.Home))
		if idle == alive || needs == alive {
			t.Errorf("还有进程在办=%v，现状说的是：%s", alive, all)
		}
	}
}

// AM10 现状那份文件读不明：没停妥的，要你来，说清哪个文件、怎么办；流水说停妥了的，还是已停止，不叫人来。
func TestUnreadableStateSaysWhatToDo(t *testing.T) {
	for _, over := range []bool{false, true} {
		for _, broken := range []string{"{", "{}"} {
			j := s4Judge(t)
			task.Config.Segments = 1
			task.Save(task.Dir+"spec.json", task.Config)
			if over {
				s6Post(j, "s", task.Message{Op: "stop"})
			}
			task.Put(task.Dir+"state.json", []byte(broken), 0o600)
			line, needs, all := stateSays(t)
			if over {
				if line != "已停止" || needs || !strings.Contains(all, "state.json") {
					t.Errorf("流水说停妥了，现状文件是 %q：%s", broken, all)
				}
			} else if !needs || !strings.Contains(line, task.Dir+"state.json") || !strings.Contains(line, "删掉") {
				t.Errorf("没停妥，现状文件是 %q，没说清怎么办：%s", broken, all)
			}
		}
	}
}

// AM06 停妥了，检查用的旧副本还没删完：现状说是哪一份、怎么接着删；删掉了就不提。这一句不改“已停止”，也不算要你来。
func TestStateMentionsLeftoverCopies(t *testing.T) {
	j := newJudge(t)
	j.StopComplete = true
	task.Save(task.Dir+"state.json", j.State)
	dir := task.Dir + "rounds/1/check/tree"
	task.Must(os.MkdirAll(dir, 0o700))
	line, needs, all := stateSays(t)
	if line != "已停止" || needs || !strings.Contains(all, "rounds/1/check/tree") || !strings.Contains(all, "fw ctl stop "+task.ID) {
		t.Errorf("还剩一份旧副本：%s", all)
	}
	task.Must(os.RemoveAll(task.Dir + "rounds/1/check"))
	if _, _, all := stateSays(t); strings.Contains(all, "rounds/") || strings.Contains(all, "fw ctl stop") {
		t.Errorf("副本已经没了，现状还在说：%s", all)
	}
}
