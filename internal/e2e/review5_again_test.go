package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 第十六轮评审（AM01–AM14）：停到一半没人办了，谁看见谁接着办；试过的不自己没完没了地再试；剩下没收完的照实说、有人接着收。

func (l *lab) r5Line() (line string, needs bool) {
	l.Helper()
	var s struct {
		Line  string
		Needs bool `json:"needs_you"`
	}
	_, all := l.ctl("state")
	if err := json.Unmarshal([]byte(all), &s); err != nil {
		l.fail("现状读不懂：%v：%s", err, all)
	}
	return s.Line, s.Needs
}

// AM01 停到一半，按停止的人、父进程、裁判全没了（关机、断电）。“正在停止”只有真有进程在办才许说：
// 现状照实说没人在办、要你来；随后按哪一条都接着停完，照那时的事实答，不用再按一次停止。
func TestWhoeverSeesAnAbandonedStopFinishesIt(t *testing.T) {
	for _, op := range []string{"find", "resume", "pause"} {
		t.Run(op, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.r5One()
				l.killBoth()
				release := l.flock(l.tree + "/.fw/plan.lock")
				l.later("stop", l.task)
				l.poll("停机的那一份正在收座位", l.stopRuns)
				l.crash()
				release()
				l.poll("现状说没有进程在办", func() bool {
					line, needs := l.r5Line()
					return needs && strings.Contains(line, "停止没办完") && strings.Contains(line, "没有进程在办") && strings.Contains(line, "fw ctl stop "+l.task)
				})
				if p, j := l.runs(); p != 0 || j != 0 {
					l.fail("只看一眼现状，起了进程")
				}
				code, out := l.ctl(op)
				p, j := l.runs()
				if code != 4 || !strings.Contains(out, "已停止") && (!strings.Contains(out, "正在停止") || p == 0 && j == 0 && !l.stopDone()) {
					l.fail("按 %s，退出 %d，飞轮 %d、裁判 %d，停妥了=%v：%s", op, code, p, j, l.stopDone(), out)
				}
				l.poll("接着停完了", l.stopDone)
				l.poll("都退了", l.noRun)
				l.r5Over()
				if code, out := l.halt(); code != 0 || out != "" {
					l.fail("停完了再按停止，退出 %d：%s", code, out)
				}
			})
		})
	}
}

// AM02 平常的父进程碰上一条停止：停不成（规格坏了），答复又写不出去。试一回就不自己再试，这时按找回再试一回、说停不成；
// 修好以后按找回，把那条停止办完。failure.json 一直没有。
func TestUnansweredStopIsNotRetriedForever(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		args, env := l.sameRun()
		l.killBoth()
		spec, good := l.taskDir()+"/spec.json", ""
		good = read(spec)
		l.ok(os.MkdirAll(l.taskDir()+"/out", 0o700))
		l.Cleanup(func() { os.Chmod(l.taskDir()+"/out", 0o700) })
		l.ok(os.Chmod(l.taskDir()+"/out", 0o500))
		l.write(spec, "{")
		l.write(l.taskDir()+"/in/1-00.json", `{"Op":"stop"}`)
		c := exec.Command(l.fw, args...)
		c.Env, c.Dir = append(l.env(), env...), l.dir
		out, err := os.Create(l.dir + "/父进程.out")
		l.ok(err)
		c.Stdout, c.Stderr = out, out
		l.ok(c.Start())
		out.Close()
		gone := make(chan struct{})
		go func() { c.Wait(); close(gone) }()
		l.Cleanup(func() { c.Process.Kill(); <-gone })
		tries := func() int { return strings.Count(read(l.dir+"/父进程.out"), "停止未能确认") }
		same := func(what string, want int) {
			l.Helper()
			l.poll(what, func() bool { return tries() >= want })
			time.Sleep(3 * time.Second)
			if n := tries(); n != want || read(l.taskDir()+"/failure.json") != "" {
				l.fail("%s：该试 %d 回，试了 %d 回；failure.json 是 %q", what, want, n, read(l.taskDir()+"/failure.json"))
			}
			if line, needs := l.r5Line(); !needs || !strings.Contains(line, "停止未能确认") {
				l.fail("%s：现状该说停不成、要你来：%v %s", what, needs, line)
			}
		}
		same("停不成、答不出", 1)
		if code, out := l.ctl("find"); code != 4 || !strings.Contains(out, "停止未能确认") {
			l.fail("没修好就按找回，退出 %d：%s", code, out)
		}
		same("按找回又试一回", 2)
		l.write(spec, good)
		l.ok(os.Chmod(l.taskDir()+"/out", 0o700))
		if code, out := l.ctl("find"); code != 4 || !strings.Contains(out, "已停止") {
			l.fail("修好以后按找回，退出 %d：%s", code, out)
		}
		l.poll("停妥了，都退了", func() bool { return l.stopDone() && l.noRun() })
		l.r5Over()
	})
}

// AM06 停妥了，检查用的旧副本有一份删不掉：停止照样成，说清是哪一份；修好权限再按一次就删掉，“停妥”一直不动。
func TestLeftoverCopyAfterStopIsSaidAndCleared(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		copied := l.taskDir() + "/rounds/1/check/tree"
		l.ok(os.MkdirAll(copied+"/锁着", 0o700))
		l.write(copied+"/锁着/f", "x")
		l.Cleanup(func() { os.Chmod(copied+"/锁着", 0o700) })
		l.ok(os.Chmod(copied+"/锁着", 0o500))
		for range 2 {
			if code, out := l.halt(); code != 0 || !l.stopDone() || !strings.Contains(out, "rounds/1/check/tree") {
				l.fail("副本删不掉，按停止退出 %d，停妥了=%v：%s", code, l.stopDone(), out)
			}
			if said := l.r5Says(); !strings.Contains(said, "rounds/1/check/tree") {
				l.fail("现状没说还剩哪一份：%s", said)
			}
			l.r5Over()
			l.poll("都退了", l.noRun)
		}
		l.ok(os.Chmod(copied+"/锁着", 0o700))
		if code, out := l.halt(); code != 0 || out != "" {
			l.fail("修好权限再按停止，退出 %d：%s", code, out)
		}
		if _, err := os.Stat(copied); !os.IsNotExist(err) {
			l.fail("修好权限再按停止，副本还在：%v", err)
		}
		if said := l.r5Says(); strings.Contains(said, "rounds/") {
			l.fail("副本删掉了，现状还在说：%s", said)
		}
		l.r5Over()
	})
}

// AM10 裁判死的时候现状那份文件是坏的：父进程不走，停住等人；按什么都说清哪个文件、怎么办。照话删掉、按找回，接着干活。
func TestBrokenStateWaitsForYou(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		parent, judge := l.runs()
		state, before := l.taskDir()+"/state.json", born(parent)
		l.ok(exec.Command("kill", "-STOP", fmt.Sprint(parent)).Run())
		l.Cleanup(func() {
			if born(parent) == before {
				exec.Command("kill", "-CONT", fmt.Sprint(parent)).Run()
			}
		})
		l.kill(judge, born(judge))
		l.write(state, "")
		l.ok(exec.Command("kill", "-CONT", fmt.Sprint(parent)).Run())
		time.Sleep(2 * time.Second)
		if p, j := l.runs(); p != parent || j != 0 {
			l.fail("现状读不明：该是父进程 %d 停住等人，现在飞轮 %d、裁判 %d", parent, p, j)
		}
		tells := func(what, said string) {
			l.Helper()
			if !strings.Contains(said, "state.json") || !strings.Contains(said, "删掉") {
				l.fail("%s，没说清哪个文件、怎么办：%s", what, said)
			}
		}
		for _, op := range []string{"find", "pause", "resume"} {
			code, out := l.ctl(op)
			if code == 0 {
				l.fail("现状读不明，按 %s 却成了：%s", op, out)
			}
			tells("按 "+op, out)
		}
		line, needs := l.r5Line()
		if tells("现状", line); !needs {
			l.fail("现状读不明，没叫人来：%s", line)
		}
		l.ok(os.Remove(state))
		l.must("find")
		if p, j := l.runs(); p != parent || j == 0 {
			l.fail("照话删掉、按找回：该还是父进程 %d，现在飞轮 %d、裁判 %d", parent, p, j)
		}
		l.must("stop")
		l.r5Over()
	})
}

// AM11 停妥的原件改了目录名：先说已停止，不只叫人改回原名。
func TestStoppedThenRenamedSaysStopped(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		gen := l.r5Pane("run")
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.ok(os.Rename(l.taskDir(), l.home+"/tasks/T9"))
		l.task = "T9"
		events := read(l.taskDir() + "/events.jsonl")
		for _, a := range [][]string{{"ctl", "find", "T9"}, {"ctl", "resume", "T9"}, {"ctl", "stop", "T9"}, {"run", "T9", gen}, {"seat", "T9", "dev", "1", gen}} {
			code, out := l.at([]string{"FW_HOME=" + l.home}, a...)
			if want := map[bool]int{true: 4}[a[1] == "find" || a[1] == "resume"]; code != want || !strings.Contains(out, "已停止") {
				l.fail("fw %v 退出 %d，该说已停止：%s", a, code, out)
			}
		}
		if now := read(l.taskDir() + "/events.jsonl"); now != events || !l.noRun() {
			l.fail("停妥的事又动了：%s", strings.TrimPrefix(now, events))
		}
	})
}

// AM08 两个停止同时在办：后一个是在前一个把话说完以前按的，不算看过，也得说。两个都答完再按，才不再提。
// 不再提的只是话，登记里这一代还是“发过开格的命令、没确认”。
func TestTwoStopsAtOnceBothAskYouToLook(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "rex")
	l.r5One()
	if code, out := l.halt(); code != 0 || !l.stopDone() {
		l.fail("按停止，退出 %d：%s", code, out)
	}
	l.poll("都退了", l.noRun)
	path := l.taskDir() + "/host.json"
	dev := func() map[string]any {
		var h map[string]any
		l.ok(json.Unmarshal([]byte(read(path)), &h))
		p := h["Panes"].(map[string]any)["dev"].(map[string]any)
		if p["Phase"] != "unknown" { // 开格的命令发过，回执没留下来
			p["Phase"], p["Block"] = "unknown", ""
			delete(h["Blocks"].(map[string]any), "dev")
			b, err := json.Marshal(h)
			l.ok(err)
			l.write(path, string(b))
		}
		return p
	}
	before := dev()
	f, err := os.OpenFile(l.taskDir()+"/host.lock", os.O_RDWR|os.O_CREATE, 0o600)
	l.ok(err)
	defer f.Close()
	l.poll("拿到登记锁", func() bool { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil })
	first, second := l.later("stop", l.task), l.later("stop", l.task)
	l.poll("两个停止都在办", func() bool {
		n := 0
		for _, p := range l.procs() {
			if p.Parent == os.Getpid() && strings.HasPrefix(p.Args, l.fw+" ctl stop ") {
				n++
			}
		}
		return n == 2
	})
	time.Sleep(time.Second) // 两个都走到等锁那一步
	f.Close()
	for i, done := range []func() (int, string){first, second} {
		if code, out := done(); code != 0 || !strings.Contains(out, "dev 格号未确认") {
			l.fail("同时按的第 %d 个停止，退出 %d，没请人看一眼：%s", i+1, code, out)
		}
	}
	if said := l.r5Panes(); !strings.Contains(said, "dev 格号未确认") {
		l.fail("还没有人看过，现状就不提了：%q", said)
	}
	if code, out := l.halt(); code != 0 || strings.Contains(out, "格号未确认") {
		l.fail("看过以后再按停止，退出 %d，还在说：%s", code, out)
	}
	if said := l.r5Panes(); said != "" {
		l.fail("看过以后再按过停止，现状还说：%s", said)
	}
	if after := dev(); after["Gen"] != before["Gen"] || after["Phase"] != "unknown" || after["Block"] != nil && after["Block"] != "" {
		l.fail("不再提了，登记也跟着改了：原来 %v，现在 %v", before, after)
	}
}

// AM10 停妥的那一刻父进程正好被杀，登记里没有“已停止”；现状又照话删了。开着 Rex 按找回，会先开出飞轮那一格来重算。
// 算出来是已停止，那一格要么关掉了，要么现状说得出还剩它：不能多出一格没人知道。
func TestRecountAfterStopLeavesNoPaneUnsaid(t *testing.T) {
	r4Doors2(t, func(t *testing.T, l *lab) {
		l.r5One()
		if code, out := l.halt(); code != 0 || !l.stopDone() {
			l.fail("按停止，退出 %d：%s", code, out)
		}
		l.poll("都退了，格子都关了", func() bool { return l.noRun() && len(l.blocks()) == 0 })
		var run map[string]any
		l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/run.json")), &run))
		delete(run, "Exit")
		b, err := json.Marshal(run)
		l.ok(err)
		l.write(l.taskDir()+"/run.json", string(b))
		before := read(l.taskDir() + "/events.jsonl")
		l.ok(os.Remove(l.taskDir() + "/state.json"))
		code, out := l.ctl("find")
		if code != 4 || !strings.Contains(out, "已停止") {
			l.fail("删掉现状再按找回，退出 %d：%s", code, out)
		}
		l.poll("重算完，都退了", func() bool { return l.stopDone() && l.noRun() })
		time.Sleep(2 * time.Second) // 该关的有工夫关
		said := l.r5Panes()
		for _, left := range l.blocks() {
			if !strings.Contains(said, left.ID) {
				l.fail("重算完多出一格 %s（%s），现状一个字没说：%q", left.ID, left.Args, said)
			}
		}
		if len(l.blocks()) == 0 && said != "" {
			l.fail("一格没剩，现状却说：%s", said)
		}
		if after := read(l.taskDir() + "/events.jsonl"); after != before {
			l.fail("停妥的事里又记了流水：%s", strings.TrimPrefix(after, before))
		}
		l.r5Over()
	})
}
