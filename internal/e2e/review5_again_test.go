package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// AM02 平常的父进程碰上一条停止：停不成（规格坏了），答复又写不出去。试一回就不自己再试，这时按找回、按继续都再试一回、说停不成；
// 修好以后按找回或继续，把那条停止办完。failure.json 一直没有。试了几回，数的是起过几个裁判，不数它说了几句。
func TestUnansweredStopIsNotRetriedForever(t *testing.T) {
	for _, last := range []string{"find", "resume"} {
		t.Run("修好以后按 "+last, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.r4Use(blindFw(t))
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
				l.blind(watch("run", `/in$`), watch("judge", `/run\.json$`))
				c := exec.Command(l.fw, args...)
				c.Env, c.Dir = append(l.env(), env...), l.dir
				l.ok(c.Start())
				gone := make(chan struct{})
				go func() { c.Wait(); close(gone) }()
				l.Cleanup(func() { c.Process.Kill(); <-gone })
				tries := func() int { return len(byProcess(l.glances("judge", `/run\.json$`))) }
				same := func(what string, want int) {
					l.Helper()
					l.poll(what, func() bool { return tries() >= want })
					l.poll(what+"，那一个裁判退了", func() bool { _, j := l.runs(); return j == 0 || tries() > want })
					l.idles(25)
					if n := tries(); n != want || read(l.taskDir()+"/failure.json") != "" {
						l.fail("%s：该试 %d 回，试了 %d 回；failure.json 是 %q", what, want, n, read(l.taskDir()+"/failure.json"))
					}
					if line, needs := l.r5Line(); !needs || !strings.Contains(line, "停止未能确认") {
						l.fail("%s：现状该说停不成、要你来：%v %s", what, needs, line)
					}
				}
				same("停不成、答不出", 1)
				for n, op := range []string{"find", "resume"} {
					if code, out := l.ctl(op); code != 4 || !strings.Contains(out, "停止未能确认") {
						l.fail("没修好就按 %s，退出 %d：%s", op, code, out)
					}
					same("按 "+op+" 又试一回", n+2)
				}
				l.write(spec, good)
				l.ok(os.Chmod(l.taskDir()+"/out", 0o700))
				if code, out := l.ctl(last); code != 4 || !strings.Contains(out, "已停止") {
					l.fail("修好以后按 %s，退出 %d：%s", last, code, out)
				}
				l.poll("停妥了，都退了", func() bool { return l.stopDone() && l.noRun() })
				l.r5Over()
			})
		})
	}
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

// AM06 旧副本删到一半，裁判和父进程没了（断电、被杀）；或者太多，停止的总期限以内删不完。停还是停成了：答得出“已停止”，
// 说得出还剩哪一份；再按停止就接着删，删完了不再提，流水一条都不多。
func TestLeftoverCopyThatIsNotFinished(t *testing.T) {
	for _, killed := range []bool{false, true} {
		t.Run(map[bool]string{false: "期限以内删不完", true: "删到一半被杀"}[killed], func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.r4Use(blindFw(t))
				l.r5One()
				n, slow := 60, blind{"", `^/删/.*/check-old/tree`, ``, 0, -60, 300} // 每一份删 0.3 秒，一共 18 秒
				if killed {
					n, slow = 1, blind{"", `^/删/.*/check-old/tree`, ``, 0, -1, 0} // 就一份，停在动手以前
				}
				for i := range n {
					at := fmt.Sprintf("%s/rounds/%d/check-old/tree/里面", l.taskDir(), i+1)
					l.ok(os.MkdirAll(at, 0o700))
					l.write(at+"/f", "x")
				}
				left := func() (all []string) {
					all, _ = filepath.Glob(l.taskDir() + "/rounds/*/check-old/tree")
					for i := range all {
						all[i] = strings.TrimPrefix(all[i], l.taskDir()+"/")
					}
					return
				}
				names := func(what, said string) { // 话里点到的，至少有一份真的还在
					l.Helper()
					if !slices.ContainsFunc(left(), func(p string) bool { return strings.Contains(said, p) }) {
						l.fail("%s没说还剩哪一份，盘上还有 %d 份：%s", what, len(left()), said)
					}
				}
				if !killed {
					// Force one ordinary retention pass before stop. The oldest
					// output is eligible, the sixty pending copies are not.
					old := l.taskDir() + "/rounds/61"
					l.ok(os.MkdirAll(old+"/check-done/out", 0o700))
					at := time.Unix(100, 0)
					l.ok(os.Chtimes(old, at, at))
					l.poll("已按份数收过旧输出", func() bool {
						_, err := os.Lstat(old)
						return os.IsNotExist(err)
					})
					if got := len(left()); got != n {
						l.fail("收旧输出提前删了检查副本，剩 %d 份，要 %d 份", got, n)
					}
				}
				l.blind(slow)
				done := l.later("stop", l.task)
				l.poll("停妥已经落盘，正在删旧副本", func() bool { return l.stopDone() && len(l.glances("", `^/删/`)) > 0 })
				events := read(l.taskDir() + "/events.jsonl")
				if killed {
					l.crash()
					done()
				} else {
					code, out := done()
					if code != 0 {
						l.fail("旧副本来不及删完，停是停成了，按停止却退出 %d：%s", code, out)
					}
					names("停止的答复", out)
					l.poll("到了期限就退，不接着删", l.noRun)
				}
				said := l.r5Says()
				names("现状", said)
				if !strings.Contains(said, "fw ctl stop "+l.task) {
					l.fail("现状没说怎么接着删：%s", said)
				}
				l.r5Over()
				l.blind()
				if code, out := l.halt(); code != 0 || strings.Contains(out, "rounds/") {
					l.fail("再按一次停止，退出 %d：%s", code, out)
				}
				if all := left(); len(all) != 0 {
					l.fail("再按一次停止，副本还在：%v", all)
				}
				if now := read(l.taskDir() + "/events.jsonl"); now != events || strings.Contains(l.r5Says(), "rounds/") {
					l.fail("副本删掉了，流水多了 %q，现状说 %s", strings.TrimPrefix(now, events), l.r5Says())
				}
				l.r5Over()
			})
		})
	}
}

// r5Broken 摆成：裁判死了，现状那份文件是坏的，父进程停住等人。
func (l *lab) r5Broken() (parent int, state string) {
	l.Helper()
	l.r4Use(blindFw(l.T))
	l.r5One()
	l.blind(watch("run", `/in$`))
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
	held := func() bool {
		line, needs := l.r5Line()
		return needs && strings.Contains(line, "state.json") && strings.Contains(line, "删掉")
	}
	l.poll("停住等人，说得出是哪个文件、怎么办", func() bool { // 记下裁判死了以前、重启前的等待里，也可能碰巧有这一句
		if !held() {
			return false
		}
		l.idles(15)
		return held()
	})
	if p, j := l.runs(); p != parent || j != 0 {
		l.fail("现状读不明：该是父进程 %d 停住等人，现在飞轮 %d、裁判 %d", parent, p, j)
	}
	return parent, state
}

// 停止是最后的手段：现状坏着、父进程停住等人的时候按停止，不用先去修那份文件，照样停得妥。现状由流水重算，停妥以后就是好的。
func TestStopWorksWhileStateIsBroken(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5Broken()
		if code, out := l.halt(); code != 0 {
			l.fail("现状坏着的时候按停止，退出 %d：%s", code, out)
		}
		l.r5Over()
	})
}

// AM10 裁判死的时候现状那份文件是坏的：父进程不走，停住等人；按什么都说清哪个文件、怎么办。照话删掉、按找回，接着干活。
func TestBrokenStateWaitsForYou(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		parent, state := l.r5Broken()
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
// 比的是命令起来的时刻：后一个起来以后先拦在进门的地方，等前一个答完了才放它往下走，照样得说。
func TestTwoStopsAtOnceBothAskYouToLook(t *testing.T) {
	if host() != "rex" {
		t.Skip("没有 Rex，没跑")
	}
	t.Parallel()
	l := newLab(t, "claude", "rex")
	l.r4Use(blindFw(t))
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
	says := func(which string, done func() (int, string)) {
		l.Helper()
		if code, out := done(); code != 0 || !strings.Contains(out, "dev 格号未确认") {
			l.fail("同时按的%s停止，退出 %d，没请人看一眼：%s", which, code, out)
		}
	}
	l.blind(watch("ctl", `/host\.lock$`))
	first := l.later("stop", l.task)
	l.poll("前一个走到了等登记锁", func() bool { return len(l.glances("ctl", `/host\.lock$`)) > 0 })
	l.blind(blind{"ctl", `/state\.json$`, `ReadStop`, 0, -1, 0})
	second := l.later("stop", l.task)
	l.poll("后一个起来了，拦在进门的地方", func() bool { return len(l.glances("ctl", `/state\.json$`)) > 0 })
	f.Close()
	says("前一个", first)
	l.blind()
	says("后一个", second)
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
		said := ""
		l.poll("多出来的格子，要么关掉了，要么现状说得出还剩它", func() bool {
			said = l.r5Panes()
			return !slices.ContainsFunc(l.blocks(), func(b block) bool { return !strings.Contains(said, b.ID) })
		})
		if len(l.blocks()) == 0 && said != "" {
			l.fail("一格没剩，现状却说：%s", said)
		}
		if after := read(l.taskDir() + "/events.jsonl"); after != before {
			l.fail("停妥的事里又记了流水：%s", strings.TrimPrefix(after, before))
		}
		l.r5Over()
	})
}

// A stop must bound its work even when only one large tree is left.
// Slow down directory batches without delaying individual filesystem calls.
func TestStopCanResumeWithinOneCopy(t *testing.T) {
	t.Parallel()
	l := newLab(t, "codex", "none")
	l.r4Use(blindFw(t))
	l.r5One()
	const name = "rounds/1/check-large/tree"
	const count = 64 * 24
	path := l.taskDir() + "/" + name
	l.ok(os.MkdirAll(path, 0o700))
	for i := range count {
		l.write(fmt.Sprintf("%s/f%d", path, i), "")
	}
	l.blind(blind{"", `^/删批/.*/check-large/tree$`, "", 0, -40, 600})
	code, out := l.halt()
	if code != 0 || !l.stopDone() || !strings.Contains(out, name) {
		l.fail("停止应报告没删完的一份，退出 %d：%s", code, out)
	}
	l.poll("清理进程退出", l.noRun)
	left := len(l.r5Glob(name + "/*"))
	if left <= 0 || left >= count || !strings.Contains(l.r5Says(), name) {
		l.fail("一份里余下 %d/%d，现状：%s", left, count, l.r5Says())
	}
	events := read(l.taskDir() + "/events.jsonl")
	l.blind()
	if code, out = l.halt(); code != 0 || strings.Contains(out, name) || !l.stopDone() {
		l.fail("继续清理退出 %d：%s", code, out)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) || strings.Contains(l.r5Says(), name) || events != read(l.taskDir()+"/events.jsonl") {
		l.fail("没有只清掉余下的副本：%v %s", err, l.r5Says())
	}
	l.r5Over()
}
