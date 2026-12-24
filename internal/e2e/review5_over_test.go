package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 第十四轮评审（AK01–AK12）：停妥了就是停妥了，谁也带不活它；停止那一回自己的事自己记，不动以前的故障；发出去的 rex 命令，叫它的人走了也做得完。

// stopFailed 是为停止起的那一回为什么没停成，记在 run.json 里，不占 failure.json。
func (l *lab) stopFailed() (f struct {
	Phase, Reason string
	At            int64
}) {
	var r struct{ StopFailed any }
	r.StopFailed = &f
	json.Unmarshal([]byte(read(l.taskDir()+"/run.json")), &r)
	return f
}

// stopRuns 是只管停机的那一份，连它起的裁判，都起来了。
func (l *lab) stopRuns() bool {
	var r struct{ StopOnly bool }
	json.Unmarshal([]byte(read(l.taskDir()+"/run.json")), &r)
	p, j := l.runs()
	return r.StopOnly && p != 0 && j != 0
}

// crash 把飞轮的进程全杀了：命令行、父进程、裁判。先全冻住再杀，和断电一样是一起没的：
// 一个一个杀，裁判先死，还活着的那条停止命令会抢到锁，把裁判没办完的接着办完。
func (l *lab) crash() {
	l.Helper()
	all := map[int]int64{}
	for range 2 { // 冻的时候可能又起了一个
		for _, p := range l.procs() {
			if strings.HasPrefix(p.Args, l.fw+" ctl ") || strings.HasPrefix(p.Args, l.fw+" run ") || strings.HasPrefix(p.Args, l.fw+" judge ") {
				if at := born(p.Pid); at != 0 && all[p.Pid] == 0 {
					all[p.Pid] = at
					unix.Kill(p.Pid, unix.SIGSTOP)
				}
			}
		}
	}
	for pid, at := range all { // 冻着的父进程不收尸，全发完再一起等
		if born(pid) == at {
			unix.Kill(pid, unix.SIGKILL)
		}
	}
	l.poll("都真的死了", func() bool {
		for pid, at := range all {
			if born(pid) == at {
				return false
			}
		}
		return true
	})
	l.poll("都死了", l.noRun)
}

// AK08 停成、停不成、停到一半被杀，failure.json 都一个字不动：以前在哪一步、连着几次、为什么，留给以后接着数。
// 停不成的原因另记在 run.json；修好找回以后，那一条跟着没有。
func TestStopLeavesTheFailureRecordAlone(t *testing.T) {
	for _, how := range []string{"停成", "停不成", "停到一半被杀"} {
		t.Run(how, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.r5One()
				l.killBoth()
				l.write(l.taskDir()+"/failure.json", fmt.Sprintf(`{"Role":"judge","Phase":"轮询","Reason":"旧原因","At":%d,"Recovered":0,"Count":2,"Held":false}`, time.Now().UnixMilli()))
				old, good := read(l.taskDir()+"/failure.json"), read(l.taskDir()+"/spec.json")
				same := func() {
					l.Helper()
					if now := read(l.taskDir() + "/failure.json"); now != old {
						l.fail("%s，failure.json 变了：\n原来 %s\n现在 %s", how, old, now)
					}
				}
				switch how {
				case "停不成":
					l.write(l.taskDir()+"/spec.json", good[:len(good)/2])
					if code, out := l.ctl("stop"); code != 4 || !strings.Contains(out, "读取规格") {
						l.fail("没摆成：退出 %d：%s", code, out)
					}
					same()
					if f := l.stopFailed(); f.Phase != "读取规格" || f.Reason == "" || f.At == 0 {
						l.fail("停不成的原因没记下来：%+v", f)
					}
					if said := l.r5Says(); !strings.Contains(said, "停止未能确认") {
						l.fail("现状没说停止没停成：%s", said)
					}
					l.write(l.taskDir()+"/spec.json", good)
					l.must("find")
					l.poll("站稳了，停止没停成的那一条也没了", func() bool { return l.stopFailed().At == 0 && !strings.Contains(l.r5Says(), "停止未能确认") })
				case "停到一半被杀":
					release := l.flock(l.tree + "/.fw/plan.lock")
					l.later("stop", l.task)
					l.poll("停机的那一份正在收座位", l.stopRuns)
					l.crash()
					release()
					same()
				}
				old = read(l.taskDir() + "/failure.json")
				if code, out := l.halt(); code != 0 {
					l.fail("按停止，退出 %d：%s", code, out)
				}
				same()
				l.r5Over()
				l.poll("都退了", l.noRun)
			})
		})
	}
}

// AK04 停机的那一份正在办停止，Rex 带回来的那一份排着等运行锁。它拿到锁的时候已经停妥了：什么都不起，“停妥”不许再变回去。
func TestQueuedRunDoesNotReviveAStoppedTask(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		args, env := l.sameRun()
		l.killBoth()
		release := l.flock(l.tree + "/.fw/plan.lock")
		done := l.later("stop", l.task)
		l.poll("停机的那一份正在收座位", l.stopRuns)
		c := exec.Command(l.fw, args...)
		c.Env, c.Dir = append(l.env(), env...), l.dir
		out, err := os.Create(l.dir + "/排队的.out")
		l.ok(err)
		c.Stdout, c.Stderr = out, out
		l.ok(c.Start())
		out.Close()
		gone := make(chan struct{})
		go func() { c.Wait(); close(gone) }()
		l.Cleanup(func() { c.Process.Kill(); <-gone })
		l.poll("带回来的那一份排着等运行锁", func() bool { return waitsAt(c.Process.Pid, l.taskDir()+"/run.lock") })
		release()
		if code, out := done(); code != 0 || !l.stopDone() {
			l.fail("按停止，退出 %d，停妥了=%v：%s", code, l.stopDone(), out)
		}
		select {
		case <-gone:
		case <-time.After(20 * time.Second):
			l.fail("停妥了，排队的那一份二十秒还没走")
		}
		all := read(l.taskDir() + "/events.jsonl")
		after := all[strings.Index(all, `"kind":"stopped"`):]
		if strings.Contains(after, `"kind":"restart"`) || strings.Count(all, `"kind":"stopped"`) != 1 || !l.stopDone() {
			l.fail("停妥以后又被带活了一回，停妥了=%v：\n%s\n排队的那一份说：%s", l.stopDone(), after, read(l.dir+"/排队的.out"))
		}
		if said := read(l.dir + "/排队的.out"); !strings.Contains(said, "任务已停止") {
			l.fail("停妥了，排队的那一份一声没说就走了：%q", said)
		}
		l.r5Over()
		l.poll("都退了", l.noRun)
	})
}

// AK03 头一回没停成，答复也没送出去；同一条停止又试了一回，停成了：答的是成了，不是上一回那句。
func TestStopAnswersWhatIsTrueNow(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		l.killBoth()
		release := l.flock(l.tree + "/.fw/plan.lock")
		l.ok(os.MkdirAll(l.taskDir()+"/out", 0o700))
		l.ok(os.Chmod(l.taskDir()+"/out", 0o500))
		l.Cleanup(func() { os.Chmod(l.taskDir()+"/out", 0o700) })
		done := l.later("stop", l.task)
		l.poll("头一回没停成，答复也写不出去", func() bool { return strings.Contains(read(l.taskDir()+"/run.out"), "permission denied") })
		release()
		l.ok(os.Chmod(l.taskDir()+"/out", 0o700))
		if code, out := done(); code != 0 || !l.stopDone() {
			l.fail("第二回停成了=%v，却退出 %d：%s", l.stopDone(), code, out)
		}
		l.poll("都退了", l.noRun)
	})
}

// slowRex 换上一个 rex：参数对得上 pattern 的，等 go 出现，往标准错误写一句，再真的去做。
func (l *lab) slowRex(pattern string) (waiting func() bool, release func()) {
	l.Helper()
	at := l.dir + "/慢的"
	l.write(l.rexBin+".new", `#!/bin/sh
case "$*" in `+pattern+`)
	if mkdir '`+at+`' 2>/dev/null; then while ! [ -e '`+at+`/go' ]; do sleep 0.05; done; echo 服务有点慢 >&2; fi ;;
esac
exec '`+rexApp+`' "$@"
`)
	l.ok(os.Chmod(l.rexBin+".new", 0o700))
	l.ok(os.Rename(l.rexBin+".new", l.rexBin))
	l.Cleanup(func() { // 中途没过也放停着的走，不然它一直等着
		if _, err := os.Stat(at); err == nil {
			l.write(at+"/go", "")
		}
	})
	return func() bool { _, err := os.Stat(at); return err == nil }, func() { l.write(at+"/go", "") }
}

// AK02 改格子的 rex 命令发出去了，叫它的那一条等不及先走。它再往标准错误写一句，照样把格子开成、关成，回执写全；写的那一句留在这一格的目录里。
func TestRexCommandOutlivesItsCaller(t *testing.T) {
	left := func(l *lab) bool {
		out, _ := exec.Command("grep", "-rl", "服务有点慢", l.taskDir()+"/panes").Output()
		return len(out) > 0
	}
	t.Run("开格", func(t *testing.T) {
		r4Doors(t, host(), func(t *testing.T, l *lab) {
			if l.host != "rex" {
				t.Skip("没有 Rex，没跑")
			}
			l.watchRex()
			l.spec["ms"].(map[string]int)["rex"] = 1000
			l.r5One()
			block := l.pane("run").ID
			l.killBoth()
			l.rex("block", "close", "-s", l.blocks()[0].Session, block)
			waiting, release := l.slowRex(`*"=false split"*`)
			if code, out := l.ctl("find"); code == 0 || !waiting() {
				l.fail("没摆成：找回该等不及先走，退出 %d：%s", code, out)
			}
			release()
			l.poll("那一格还是开成了，飞轮在里面起来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 && l.pane("run") != nil })
			if read(l.taskDir()+"/panes/"+l.r5Pane("run")+"/receipt.json") == "" || !left(l) {
				l.fail("回执是空的，或者它写的那一句没留下")
			}
			if code, out := l.halt(); code != 0 || out != "" || len(l.blocks()) != 0 {
				l.fail("按停止，退出 %d，剩 %+v：%s", code, l.blocks(), out)
			}
			l.poll("都退了", l.noRun)
		})
	})
	t.Run("关格", func(t *testing.T) {
		r4Doors(t, host(), func(t *testing.T, l *lab) {
			if l.host != "rex" {
				t.Skip("没有 Rex，没跑")
			}
			l.watchRex()
			l.r5One()
			dev := l.pane("dev").ID
			waiting, release := l.slowRex(`*"block close"*`)
			if code, out := l.ctl("stop"); code != 0 || !waiting() || !strings.Contains(out, dev) {
				l.fail("没摆成：关格该等不及先回话，退出 %d：%s", code, out)
			}
			release()
			l.poll("那一格还是关掉了", func() bool { return !slices.ContainsFunc(l.blocks(), func(b block) bool { return b.ID == dev }) })
			if !left(l) {
				l.fail("它写的那一句没留下")
			}
			if code, out := l.halt(); code != 0 || out != "" || len(l.blocks()) != 0 {
				l.fail("再按一次，退出 %d，剩 %+v：%s", code, l.blocks(), out)
			}
			l.r5Over()
			l.poll("都退了", l.noRun)
		})
	})
}

// 第 41 条路：裁判不在，有人按了停止，差不多同时又来了继续、找回。答的是那一刻的事实：还在停，就说正在停止；停妥了，才说已停止；
// 停不成，照停不成说。哪一种都马上答，不白等到期限，也不留原件。没停妥以前，绝不说已停止。
func TestOthersAreToldWhereTheStopStands(t *testing.T) {
	for _, op := range []string{"resume", "find"} {
		t.Run(op, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.r5One()
				l.killBoth()
				ask := func(when string, want ...string) {
					l.Helper()
					code, out, took := l.r4Timed(op)
					if code == 0 || code == 5 || took > 5*time.Second {
						l.fail("%s按 %s，%v 后退出 %d：%s", when, op, took, code, out)
					}
					if !l.stopDone() && strings.Contains(out, "已停止") || !slices.ContainsFunc(want, func(s string) bool { return strings.Contains(out, s) }) {
						l.fail("%s按 %s，该说 %q，停妥了=%v，说的是：%s", when, op, want, l.stopDone(), out)
					}
					if left, _ := os.ReadDir(l.taskDir() + "/in"); slices.ContainsFunc(left, func(f os.DirEntry) bool { return strings.Contains(read(l.taskDir()+"/in/"+f.Name()), `"`+op+`"`) }) {
						l.fail("%s按 %s，答过了，原件还留着", when, op)
					}
				}
				// 座位锁一直占着：这一回收不完，几秒后停不成
				release := l.flock(l.tree + "/.fw/plan.lock")
				done := l.later("stop", l.task)
				l.poll("停机的那一份正在收座位", l.stopRuns)
				ask("还在停的时候", "正在停止", "停止未能确认")
				code, out := done()
				if code == 0 || l.stopDone() || !strings.Contains(out, "停止未能确认") {
					l.fail("没摆成：该停不成，退出 %d：%s", code, out)
				}
				// 停不成的那一刻，正有一条在等：它是在停机的那一份起来以前就投进去的
				done = l.later("stop", l.task)
				ask("和停不成的那一回同时", "正在停止", "停止未能确认")
				if code, out := done(); code == 0 {
					l.fail("没摆成：该停不成：%s", out)
				}
				l.poll("都退了", l.noRun)
				done = l.later("stop", l.task)
				l.poll("停机的那一份正在收座位", l.stopRuns)
				release()
				if code, out := done(); code != 0 || !l.stopDone() {
					l.fail("放开以后按停止，退出 %d：%s", code, out)
				}
				ask("停妥以后", "已停止")
				l.poll("都退了", l.noRun)
				l.r5Over()
			})
		})
	}
}

// 停妥以后，现状那份文件读不了：不知道停没停妥，就什么都不许带起来，也不许说没停妥。说清是哪个文件；读得了了，还是已停止。
// 登记里没有“任务已停止”：停妥的那一刻父进程正好被杀，就是这样。
func TestUnknownStopDoesNotReviveTheTask(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		args, env := l.sameRun()
		if code, out := l.halt(); code != 0 || !l.stopDone() {
			l.fail("按停止，退出 %d：%s", code, out)
		}
		l.poll("都退了", l.noRun)
		var run map[string]any
		l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/run.json")), &run))
		delete(run, "Exit")
		b, err := json.Marshal(run)
		l.ok(err)
		l.write(l.taskDir()+"/run.json", string(b))
		state := l.taskDir() + "/state.json"
		l.Cleanup(func() { os.Chmod(state, 0o600) })
		before := read(l.taskDir() + "/events.jsonl")
		try := func(want string) {
			l.Helper()
			for _, a := range [][]string{args, {"ctl", "find", l.task}, {"ctl", "resume", l.task}} {
				c := exec.Command(l.fw, a...)
				c.Env, c.Dir = append(l.env(), env...), l.dir
				out, _ := c.CombinedOutput()
				if !strings.Contains(string(out), want) || want != "已停止" && (c.ProcessState.ExitCode() == 0 || strings.Contains(strings.ReplaceAll(string(out), "停没停妥", ""), "没停妥")) {
					l.fail("%v 退出 %d，该说到 %s：%s", a, c.ProcessState.ExitCode(), want, out)
				}
				if p, j := l.runs(); p != 0 || j != 0 {
					l.fail("%v 把停妥的事带活了", a)
				}
				if after := read(l.taskDir() + "/events.jsonl"); after != before {
					l.fail("%v 往停妥的事里又记了流水：%s", a, strings.TrimPrefix(after, before))
				}
			}
		}
		l.ok(os.Chmod(state, 0))
		try("state.json")
		l.ok(os.Chmod(state, 0o600))
		good := read(state)
		l.write(state, "{}") // 能解析，可什么也没说
		try("state.json")
		l.write(state, good)
		try("已停止")
		// 话里叫人删掉它、照流水重算：删了再按找回，算出来还是已停止，流水一个字不多
		l.ok(os.Remove(state))
		if code, out := l.ctl("find"); code != 4 || !strings.Contains(out, "已停止") {
			l.fail("删掉现状再按找回，退出 %d：%s", code, out)
		}
		l.poll("都退了", l.noRun)
		if after := read(l.taskDir() + "/events.jsonl"); after != before {
			l.fail("删掉现状再按找回，往停妥的事里又记了流水：%s", strings.TrimPrefix(after, before))
		}
		l.r5Over()
	})
}

// 先后是：复制品 → 停妥 → 其余。停妥的一件拷了一份，查得出是复制品，就先说它是谁的复制品，不只说已停止。
// 是不是复制品查不清，就说已停止，带上查不清的是哪个文件。两种都什么也不动。
func TestStoppedCopySaysItIsACopyFirst(t *testing.T) {
	type scene struct {
		id     string // 拷来的那份叫什么
		spoil  func(l *lab, first, copied string) string
		copied bool
	}
	none := func(*lab, string, string) string { return "" }
	for what, c := range map[string]scene{
		"改了名放在旁边":  {"T1bak", none, true},
		"整个数据目录拷走": {"T1", none, true},
		"拷来的编号文件没了": {"T1", func(l *lab, _, copied string) string {
			l.ok(os.Remove(copied + "/mailbox.json"))
			return ""
		}, true},
		"拷来的 host.json 坏了": {"T1", func(l *lab, _, copied string) string {
			l.write(copied+"/host.json", "{")
			return copied + "/host.json"
		}, false},
		"拷来的 host.json 不让读": {"T1", func(l *lab, _, copied string) string {
			l.Cleanup(func() { os.Chmod(copied+"/host.json", 0o600) })
			l.ok(os.Chmod(copied+"/host.json", 0))
			return copied + "/host.json"
		}, false},
		"原来那件的目录不让读": {"T1", func(l *lab, first, _ string) string {
			l.Cleanup(func() { os.Chmod(first, 0o700) })
			l.ok(os.Chmod(first, 0))
			return first
		}, false},
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.r5One()
				l.must("stop")
				l.poll("都退了", l.noRun)
				first, home, gen := l.taskDir(), l.home, l.r5Pane("run")
				if c.id == "T1" {
					home += "-备份"
				}
				copied := home + "/tasks/" + c.id
				l.ok(os.MkdirAll(home+"/tasks", 0o700))
				if out, err := exec.Command("cp", "-Rp", first, copied).CombinedOutput(); err != nil {
					l.fail("拷不出来：%v %s", err, out)
				}
				l.home, l.task = home, c.id
				names := c.spoil(l, first, copied)
				look := func() string {
					var all string
					entries, err := os.ReadDir(copied)
					l.ok(err)
					for _, f := range entries {
						info, err := f.Info()
						l.ok(err)
						all += fmt.Sprintf("%s %v %d %d\n", f.Name(), info.Mode(), info.Size(), info.ModTime().UnixNano())
					}
					return all
				}
				before, box := look(), l.r5Box()
				for _, op := range []string{"stop", "release", "find", "resume", "state", "run", "seat"} {
					cmd := []string{"ctl", op, c.id}
					switch op {
					case "run":
						cmd = []string{op, c.id, gen}
					case "seat":
						cmd = []string{op, c.id, "dev", "1", gen}
					}
					code, out := l.at([]string{"FW_HOME=" + home}, cmd...)
					switch {
					case c.copied && (!strings.Contains(out, "复制品") || !strings.Contains(out, first) || (code == 0) != (op == "state")):
						l.fail("按 %s，退出 %d，该先说它是 %s 的复制品：%s", op, code, first, out)
					case !c.copied && (!strings.Contains(out, "已停止") || cmd[0] == "ctl" && !strings.Contains(out, names) || strings.Contains(out, "这是复制品")):
						l.fail("按 %s，退出 %d，该说已停止，带上查不清的是 %s：%s", op, code, names, out)
					case !c.copied && (op == "find" || op == "resume") && code != 4:
						l.fail("已经停妥，按 %s 该退出 4，得到 %d：%s", op, code, out)
					case strings.Contains(out, "fw ctl find") || strings.Contains(out, "fw ctl resume"):
						l.fail("按 %s，叫人去找回、继续一件停妥的事：%s", op, out)
					}
					if now := look(); now != before {
						l.fail("按 %s，动了拷来的那份：\n原来\n%s现在\n%s", op, before, now)
					}
					l.r5Same("按 "+op, box)
				}
			})
		})
	}
}
