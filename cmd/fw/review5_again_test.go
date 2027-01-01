package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第十六轮评审（AM01–AM14）里现状该怎么说的几条。

func r5StateSays(t *testing.T) (line string, needs bool, all string) {
	t.Helper()
	got := s3State(t)
	line, _ = got["line"].(string)
	needs, _ = got["needs_you"].(bool)
	return line, needs, string(task.JSON(got))
}

// AM03、AR08 三样都可能在：上回停止没停成（StopFailed），平常那些回又出了故障（failure.json），父进程自己停住等人（run.json 的 Held）。
// 谁新说谁。停妥了，都不提（AM13）。
func TestStateSaysTheNewerTrouble(t *testing.T) {
	const stop, fault, held = "停止未能确认", "坏的事件", "读不了 failure.json"
	for name, c := range map[string]struct {
		stop, fault, recovered, held int64
		over                         bool
		want                         string
	}{
		"停不成在后":         {20, 10, 0, 0, false, stop},
		"故障在后":          {10, 20, 0, 0, false, fault},
		"故障在后，又恢复了":     {10, 20, 30, 0, false, stop},
		"只有停不成":         {20, 0, 0, 0, false, stop},
		"只有故障":          {0, 20, 0, 0, false, fault},
		"只有停住等人":        {0, 0, 0, 20, false, held},
		"停住等人在故障后":      {0, 10, 0, 20, false, held},
		"停住等人在停不成后":     {10, 0, 0, 20, false, held},
		"停不成在停住等人后":     {20, 0, 0, 10, false, stop},
		"停妥了，停不成在后":     {20, 10, 0, 0, true, "已停止"},
		"停妥了，故障在后":      {10, 20, 0, 0, true, "已停止"},
		"停妥了，停住等人没来得及清": {0, 0, 0, 20, true, "已停止"},
		"停妥了，两样都没有":     {0, 0, 0, 0, true, "已停止"},
		"没停，两样都没有，照旧":   {0, 0, 0, 0, false, "在写 · 第 1 次"},
	} {
		t.Run(name, func(t *testing.T) {
			j := newJudge(t)
			j.Line, j.StopComplete = "在写 · 第 1 次", c.over
			task.Save(task.Dir+"state.json", j.State)
			run := map[string]any{}
			task.Must(json.Unmarshal(task.JSON(proc.RunRecord{Record: proc.Self(), Gen: "p1", JudgeGen: "j1", Since: 1}), &run))
			if c.stop != 0 {
				run["StopFailed"] = map[string]any{"Phase": "清理", "Reason": "收不完", "At": c.stop}
			}
			if c.held != 0 {
				run["Held"] = map[string]any{"Reason": held, "At": c.held}
			}
			task.Save(task.Dir+"run.json", run)
			if c.fault != 0 {
				task.Save(task.Dir+"failure.json", proc.Failure{Role: "judge", Phase: "重放", Reason: fault, Count: 3, Held: true, At: c.fault, Recovered: c.recovered})
			}
			line, needs, all := r5StateSays(t)
			if !strings.Contains(line, c.want) || needs != (c.want == stop || c.want == fault || c.want == held) {
				t.Errorf("该说 %q：%s", c.want, all)
			}
		})
	}
}

// AR08 父进程停住等人记在自己的登记（run.json）里；读不了的正好是这份登记，记不进去也写不得。现状自己就读它：读不了就说是它、
// 要你来，不管裁判那份现状写着什么。停妥了的照旧只说已停止。
func TestStateSaysTheRunRecordIsUnreadable(t *testing.T) {
	for what, c := range map[string]struct {
		state, over bool
		mode        os.FileMode
	}{"现状在": {true, false, 0}, "现状没有": {false, false, 0}, "只有半份": {true, false, 0o600}, "停妥了": {true, true, 0}} {
		j := s4Judge(t)
		j.Line, j.StopComplete = "在写 · 第 1 次", c.over
		task.Must(os.Remove(task.Dir + "state.json"))
		if c.state {
			task.Save(task.Dir+"state.json", j.State)
		}
		path := task.Dir + "run.json"
		task.Must(os.WriteFile(path, []byte(`{"PID":`), 0o600))
		task.Must(os.Chmod(path, c.mode))
		line, needs, all := r5StateSays(t)
		task.Must(os.Chmod(path, 0o600))
		if c.over {
			if line != "已停止" || needs {
				t.Errorf("%s：该只说已停止：%s", what, all)
			}
		} else if !needs || !strings.Contains(line, "/run.json") {
			t.Errorf("%s：该说 run.json 读不了、要你来：%s", what, all)
		}
	}
}

// AM01 有人按过停止，办它的进程全没了：现状照实说没办完、没有进程在办，给出再按停止的命令，要你来。
// 还有进程在办，不这么说；信刚投进去，办它的还没来得及起来，也先不这么说。
func TestStateSaysNobodyIsStopping(t *testing.T) {
	for what, c := range map[string]struct{ alive, fresh bool }{"没人在办": {}, "有进程在办": {alive: true}, "刚投进去": {fresh: true}} {
		j := newJudge(t)
		j.Line = "正在停止"
		task.Save(task.Dir+"state.json", j.State)
		task.Mk(task.Dir + "in")
		task.Save(task.Dir+"in/s.json", task.Message{Op: "stop"})
		at := time.Now().Add(-20 * time.Second)
		if c.fresh { // 机器忙的时候打一次现状也可能过一秒，用还没到的时刻，不靠抢时间
			at = time.Now().Add(20 * time.Second)
		}
		task.Must(os.Chtimes(task.Dir+"in/s.json", at, at))
		if c.alive {
			task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Self(), Gen: "p1", JudgeGen: "j1", StopOnly: true})
		}
		line, needs, all := r5StateSays(t)
		idle := strings.Contains(line, "停止没办完") && strings.Contains(line, "没有进程在办") && strings.Contains(line, task.Ctl("stop", task.ID, task.Home))
		if quiet := c.alive || c.fresh; idle == quiet || needs == quiet || quiet && strings.Contains(all, "没有进程在办") {
			t.Errorf("%s，现状说的是：%s", what, all)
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
			line, needs, all := r5StateSays(t)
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

// AM10 父进程停住等人记在 run.json 的 Held 里，failure.json 没有事：按找回得把信投给它，它才知道再看一次；看明白了就等裁判起来，还不明白就照它答的说。
func TestFindReachesAParentThatIsHolding(t *testing.T) {
	for name, why := range map[string]string{"看明白了": "", "还是看不明白": "不知道停没停妥：state.json"} {
		t.Run(name, func(t *testing.T) {
			newJudge(t)
			t.Setenv("FW_HOST", "none")
			host.FromEnv().Save()
			run := map[string]any{}
			task.Must(json.Unmarshal(task.JSON(proc.RunRecord{Record: proc.Self(), Gen: "p0", JudgeGen: "j0", Since: 1}), &run))
			run["Held"] = map[string]any{"Reason": "不知道停没停妥：state.json", "At": 10}
			task.Save(task.Dir+"run.json", run)
			asked, done, gone := false, make(chan struct{}), make(chan struct{})
			go func() { // 停住的父进程：只听找回
				defer close(gone)
				for ; ; time.Sleep(5 * time.Millisecond) {
					select {
					case <-done:
						return
					default:
					}
					for _, p := range task.Files("in") {
						var m task.Message
						if task.Read(p, &m) && m.Op == "find" {
							if asked = true; why == "" {
								stop := fakeReady("")
								defer func() { <-done; stop() }()
							}
							task.Reply(p, why)
							return
						}
					}
				}
			}()
			said := func() (said string) { // 照它答的退出，也算说了
				defer func() {
					if e := recover(); e != nil {
						said = fmt.Sprint(e)
					}
				}()
				ctl("find", nil)
				return ""
			}()
			close(done)
			<-gone
			if !asked {
				t.Fatalf("父进程停着，没把找回投给它：%s", said)
			}
			if (said != "") != (why != "") || !strings.Contains(said, why) {
				t.Fatalf("它答的是 %q，找回说的是：%s", why, said)
			}
		})
	}
}

// AM06 停妥了，检查用的旧副本还没删完：现状一份一份说出来、怎么接着删；删掉了就不提。这一句不改“已停止”，也不算要你来。
// 哪一种检查铺的都算：检查、评审、核对、申诉。
func TestStateMentionsLeftoverCopies(t *testing.T) {
	j := s4Judge(t)
	j.Stopped, j.StopComplete = true, true // 停妥的都是按过停止的
	task.Save(task.Dir+"state.json", j.State)
	copies := []string{"rounds/1/check-aa/tree", "rounds/1/review-bb/tree", "rounds/12/verify-cc/tree", "rounds/3/appeal-dd/tree"}
	for _, dir := range copies {
		task.Must(os.MkdirAll(task.Dir+dir, 0o700))
	}
	task.Must(os.MkdirAll(task.Dir+"rounds/2/check-ee/out", 0o700)) // 只剩输出的，副本已经删了
	for len(copies) > 0 {
		line, needs, all := r5StateSays(t)
		if line != "已停止" || needs || !strings.Contains(all, "fw ctl stop "+task.ID) || strings.Contains(all, "rounds/2/") {
			t.Errorf("还剩 %q：%s", copies, all)
		}
		for _, dir := range copies {
			if !strings.Contains(all, dir) {
				t.Errorf("还剩 %s，没说：%s", dir, all)
			}
		}
		task.Must(os.RemoveAll(task.Dir + copies[0]))
		copies = copies[1:]
	}
	if _, _, all := r5StateSays(t); strings.Contains(all, "rounds/") || strings.Contains(all, "fw ctl stop") {
		t.Errorf("副本已经没了，现状还在说：%s", all)
	}
}
