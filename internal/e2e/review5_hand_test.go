package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// 人手敲的 fw run、fw seat（第五轮 W07、Y01–Y03）。让一件事的飞轮起来只有 open、find、resume 三个入口。
// 飞轮自己起的 run、seat 把身份写在参数里；没带的就是人敲的：哪儿敲都不起，不写任何东西，只说该用哪条命令。
// 说出来的那条命令，站在原地照抄要真的走得通。

// plainEnv 是普通终端里的环境：除了数据目录，飞轮和 Rex 的一样都没有。
func (l *lab) plainEnv() []string {
	return []string{"PATH=" + l.path(), "HOME=" + l.dir + "/user", "TMPDIR=" + os.TempDir(), "USER=" + os.Getenv("USER"), "FW_HOME=" + l.home}
}

// watchRex 让 fw 经过这一份假 rex：记下每一次指的是哪个服务，指的是场地自己那个才真的去做。
// 环境里不设 REX_SERVER 的测试都要用它：程序要是退回 rex 自己的默认，绝不能碰到真有人在用的那个服务。
func (l *lab) watchRex() (calls func() []string) {
	l.Helper()
	l.rexBin = l.dir + "/rex"
	log := l.dir + "/rex.log"
	l.write(l.rexBin, fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$REX_SERVER\" >> '%s'\n[ \"$REX_SERVER\" = '%s' ] || [ \"$REX_SERVER\" = '%s' ] || { echo '没指明场地自己的服务' >&2; exit 9; }\nexec '%s' \"$@\"\n", log, l.socket(), l.socketFile(), rexApp))
	l.ok(os.Chmod(l.rexBin, 0o700))
	return func() []string { return strings.FieldsFunc(read(log), func(r rune) bool { return r == '\n' }) }
}

// handSays 是手敲 run、seat 该说的：不成，一句话，照着能做，不是崩了。
func (l *lab) handSays(where, said string, failed bool) {
	l.Helper()
	if !failed || !strings.Contains(said, "fw ctl find T1") || strings.Contains(said, "panic") {
		l.fail("%s，没成=%v，该只说一句改用 fw ctl find T1：%q", where, failed, said)
	}
}

func TestHandTypedRunAndSeatDoNotStart(t *testing.T) {
	typed := [][]string{{"run", "T1"}, {"seat", "T1", "dev", "1"}}
	// in 在某个地方敲一条，返回它说的话、成没成
	each := func(where string, in func(l *lab) func(args ...string) (string, bool)) {
		t.Run(where, func(t *testing.T) {
			r4Doors(t, host(), func(t *testing.T, l *lab) {
				l.watchRex()
				l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "一干着"})
				l.open()
				l.untilLog("一在干", 1, holding("一干着"))
				tree, dev := l.tree, l.dev
				parent, judge := l.runs()
				say := in(l)
				l.task = "T1"
				for _, args := range typed {
					said, ok := say(args...)
					l.handSays("裁判在跑，"+where+"敲 "+args[0], said, !ok)
				}
				if p, j := l.runs(); p != parent || j != judge {
					l.fail("手敲一下，换了父子：%d %d → %d %d", parent, judge, p, j)
				}
				l.poll("守护记完了已经起稳", func() bool { return strings.Contains(read(l.taskDir()+"/seats/dev-1.json"), `"Healthy":true`) }) // 它不跟着裁判走，别把它写的算成手敲的写的
				l.killBoth()
				before := r5Files(l, l.taskDir())
				for _, args := range typed {
					said, ok := say(args...)
					l.handSays("裁判没了，"+where+"敲 "+args[0], said, !ok)
				}
				if after := r5Files(l, l.taskDir()); after != before {
					l.fail("手敲的不该写任何东西：\n原来\n%s现在\n%s", before, after)
				}
				if p, j := l.runs(); p != 0 || j != 0 {
					l.fail("手敲的起来了：%d %d", p, j)
				}
				if said, ok := say("ctl", "find", "T1"); !ok {
					l.fail("照它说的，在原地敲 fw ctl find T1，走不通：%s", said)
				}
				l.poll("找回来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
				l.tree, l.dev = tree, dev
				l.release("一干着")
				l.untilWait("deliver")
				if n := l.count(ev("open")); n != 1 {
					l.fail("客户端开了 %d 次，它一直好好的", n)
				}
				if _, err := os.Stat(l.home + "/tasks/T9"); err == nil { // 借它的客户端敲命令的那一件，也要停
					l.task = "T9"
					l.must("stop")
					l.poll("T9 都退了", l.noRun)
					l.task = "T1"
				}
				l.settled()
			})
		})
	}
	each("普通终端里", func(l *lab) func(args ...string) (string, bool) {
		return func(args ...string) (string, bool) {
			c := exec.Command(l.fw, args...)
			c.Env, c.Dir = l.plainEnv(), l.dir
			if l.host == "none" {
				c.Env = append(c.Env, "FW_HOST=none")
			}
			out, err := c.CombinedOutput()
			return string(out), err == nil
		}
	})
	each("另一件的客户端里", func(l *lab) func(args ...string) (string, bool) {
		l.anotherTree()
		dev, n := l.dev, 0
		l.book("turn", rule{"when": "start 1", "linger": "九干着", "shell": []string{"/bin/sh", "-c", fmt.Sprintf(
			`i=1; while :; do if [ -f %[1]s/type.$i ]; then /bin/sh %[1]s/type.$i > %[1]s/said.$i 2>&1; echo $? > %[1]s/code.$i; i=$((i+1)); fi; sleep 0.05; done`, dev)}})
		l.task = "T9"
		l.open()
		l.untilLog("九的客户端里有人敲命令", 1, ev("shell"))
		e := l.find1(ev("shell"))
		l.Cleanup(func() { // 它跟着 T9 的客户端走；没走的话按号收
			if e.Pid > 1 && born(e.Pid) == e.Born {
				l.kill(e.Pid, e.Born)
			}
		})
		return func(args ...string) (string, bool) {
			n++
			at := func(name string) string { return fmt.Sprintf("%s/%s.%d", dev, name, n) }
			l.write(at("new"), "'"+l.fw+"' "+strings.Join(args, " "))
			l.ok(os.Rename(at("new"), at("type")))
			l.poll("在 T9 的客户端里敲完了", func() bool { return read(at("code")) != "" })
			return read(at("said")), strings.TrimSpace(read(at("code"))) == "0"
		}
	})
}

// 你在 Rex 里自己的一格终端里敲：不起，也不动你的终端。飞轮只认自己开的那一格：你的关了和它无关，它自己那格关了才算你关了飞轮。
func TestOwnTerminalIsLeftAlone(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有窗格，没跑")
		}
		l.oneReturn()
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}, "hold": "评审"})
		l.open()
		l.untilLog("评审在跑", 1, holding("评审"))
		old := l.pane("run")
		l.killBoth()
		said := l.dir + "/said"
		// 你的终端：敲完 fw run 回到自己的 shell 接着用
		out := l.rex("window", "new", "我的终端", "-s", old.Session, "--shell=none", "--focus=false", "--json", "--",
			"/bin/sh", "-c", fmt.Sprintf("FW_HOME=%s REX_SERVER=%s FW_HOST=rex %s run %s > %s.tmp 2>&1; echo \"=$?\" >> %[5]s.tmp; mv %[5]s.tmp %[5]s; exec sleep 600", l.home, l.socket(), l.fw, l.task, said))
		mine := "block:" + strings.Split(strings.Split(string(out), `"block:`)[1], `"`)[0]
		l.poll("敲完了", func() bool {
			if !l.noRun() {
				l.fail("手敲的起来了")
			}
			return read(said) != ""
		})
		l.handSays("在自己的终端里敲", read(said), !strings.Contains(read(said), "=0"))
		l.must("find")
		time.Sleep(time.Second)
		if !slices.ContainsFunc(l.blocks(), func(b block) bool { return b.ID == mine }) {
			l.fail("你自己的终端被关掉了")
		}
		l.rex("block", "close", mine)
		time.Sleep(500 * time.Millisecond)
		if s := l.state(); len(s.Held) != 0 {
			l.fail("关的是你自己的终端，飞轮却停下来了：%v", s.Held)
		}
		l.closePane("run")
		l.until("关了飞轮自己那一格", func(s status) bool { return slices.Contains(s.Held, "run") })
		l.must("find")
		l.until("接着走", func(s status) bool { return len(s.Held) == 0 })
		l.release("评审")
		l.merge(expect{})
	})
}

// 裁判没了，按停止：停止不需要格子，不为它开格，也不管 Rex 连不连得上。Rex 回来把原来的格子带回来，停掉的事不会活过来。
func TestStopNeedsNoPane(t *testing.T) {
	for what, down := range map[string]bool{"Rex 好好的": false, "Rex 没了": true} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, host(), func(t *testing.T, l *lab) {
				if down && l.host != "rex" {
					t.Skip("没有 Rex，没跑")
				}
				l.book("turn", rule{"when": "start 1", "hold": "一干着"})
				l.open()
				l.untilLog("一在干", 1, holding("一干着"))
				client := l.clientPid()
				was := born(client)
				ids := func() (all []string) {
					if l.host == "rex" {
						for _, b := range l.blocks() {
							all = append(all, b.ID)
						}
					}
					return
				}
				old := ids()
				if down {
					l.stopRex(true)
					l.poll("都没了", l.noRun)
				} else {
					l.killBoth()
				}
				code, out, took := l.r4Timed("stop")
				if code != 0 || took > 5*time.Second {
					l.fail("裁判没了按停止，%v 后退出 %d：%s", took.Round(100*time.Millisecond), code, out)
				}
				if born(client) == was {
					l.fail("说停好了，客户端 %d 还在", client)
				}
				if down && (!strings.Contains(out, "已停") || !strings.Contains(out, "Rex")) {
					l.fail("Rex 连不上，没说清停了、哪几格要等 Rex 回来再办：%q", out)
				}
				if down {
					l.startRex()
				} else if l.host == "rex" { // 连得上，就把自己开的那几格关掉
					l.poll("飞轮和客户端两格都关了", func() bool { return l.pane("run") == nil && l.pane("dev") == nil })
				}
				for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
					for _, id := range ids() {
						if !slices.Contains(old, id) {
							l.fail("为了停止开了新格 %s", id)
						}
					}
					if _, j := l.runs(); down && j != 0 && time.Until(end) < 2*time.Second || l.count(ev("open")) != 1 {
						l.fail("停掉的事又活过来了：裁判 %d，客户端开了 %d 次", j, l.count(ev("open")))
					}
				}
				l.poll("都退了", l.noRun)
				if code, out := l.ctl("find"); code == 0 || !strings.Contains(out, "已停止") {
					l.fail("停掉以后找回，退出 %d：%s", code, out)
				}
				l.settled()
			})
		})
	}
}

// Rex 不答话，前一个人按的暂停正卡在叫醒上，拿着叫醒和开格的锁；这时按停止，不排在它后面，照样停好。
// 格子要等 Rex 答话才关得掉，所以答复会等满问 Rex 的期限，说清剩下哪几格；Rex 好了再按一次，关干净。
func TestStopDoesNotQueueBehindAStuckWake(t *testing.T) {
	r4Doors(t, host(), func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		l.rexBin = l.dir + "/rex"
		deaf := l.dir + "/deaf"
		l.write(l.rexBin, "#!/bin/sh\nif [ -e '"+deaf+"' ]; then echo $$ >> '"+deaf+"'; exec sleep 60; fi\nexec '"+rexApp+"' \"$@\"\n")
		l.ok(os.Chmod(l.rexBin, 0o700))
		l.spec["ms"].(map[string]int)["rex"] = 20000 // 那一趟叫醒卡这么久才自己放手：看的是先后，不是几秒，忙的时候也分得清
		l.open()
		l.untilWait("deliver")
		l.killBoth()
		l.write(deaf, "")
		l.later("pause", l.task)
		stuck, sb := 0, int64(0)
		l.poll("叫醒卡在 Rex 上", func() bool {
			fmt.Sscan(read(deaf), &stuck)
			sb = born(stuck)
			return stuck > 0 && sb != 0
		})
		client := l.clientPid()
		was := born(client)
		stopped := l.later("stop", l.task)
		// 客户端收掉的时候，卡住的那一次还卡着，才说明停止没排在它后面。先看它、再看客户端：它先走了，这里一定看得见
		l.poll("停止收掉客户端", func() bool {
			waiting := born(stuck) == sb
			if gone := born(client) != was; gone || waiting {
				return gone
			}
			l.fail("停止排在前一趟叫醒后面：它卡住的那一次 Rex 都放手了，客户端还在")
			return false
		})
		if code, out := stopped(); code != 0 || !strings.Contains(out, "任务已停止") {
			l.fail("前一趟叫醒卡着，停不掉，退出 %d：%s", code, out)
		}
		l.ok(os.Remove(deaf))
		if code, out := l.ctl("stop"); code != 0 {
			l.fail("Rex 好了再停一次，退出 %d：%s", code, out)
		}
		l.settled()
	})
}

// Rex 没了的时候停掉一件，Rex 回来把那几格又摆出来：飞轮那一格说一句任务已停就退，开发那一格不起客户端，什么登记都不动。
// 停的时候说了是哪几格、怎么办，照着办就干净了。
func TestStoppedTaskStaysStoppedWhenRexReturns(t *testing.T) {
	for name, hard := range map[string]bool{"正常退出": false, "强杀": true} {
		t.Run(name, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				if l.host != "rex" {
					t.Skip("没有 Rex，没跑")
				}
				l.book("turn", rule{"when": "start 1", "hold": "一干着"})
				l.open()
				l.untilLog("一在干", 1, holding("一干着"))
				l.saved() // 没存好盘，强杀就带不回来了
				run, dev := l.pane("run"), l.pane("dev")
				if run == nil || dev == nil {
					l.fail("没摆成：两格没开全")
				}
				l.stopRex(hard)
				l.poll("都没了", l.noRun)
				code, out := l.ctl("stop")
				if code != 0 || !strings.Contains(out, run.ID) || !strings.Contains(out, dev.ID) {
					l.fail("Rex 不在，按停止，退出 %d，该说清剩下 %s、%s 两格：%s", code, run.ID, dev.ID, out)
				}
				before := r5Files(l, l.taskDir())
				l.startRex()
				l.poll("Rex 把两格都摆回来了", func() bool { return len(l.blocks()) == 2 })
				screen := ""
				l.poll("飞轮那一格说任务已停", func() bool {
					b, err := l.tryRex("capture", "-s", run.Session, "-b", run.ID)
					screen = string(b)
					return err == nil && strings.Contains(screen, "已停止")
				})
				l.poll("都退了", l.noRun)
				if n := l.count(ev("open")); n != 1 {
					l.fail("停掉的事又开了客户端：一共 %d 次。飞轮那一格写着：%s", n, screen)
				}
				if after := r5Files(l, l.taskDir()); after != before {
					l.fail("停掉的事，格子回来以后又动了任务目录：\n原来\n%s现在\n%s", before, after)
				}
				for _, b := range []*block{run, dev} {
					l.rex("block", "close", "-s", b.Session, b.ID)
				}
				// 空了的会话 Rex 自己一直留着，平时关掉最后一格也是这样，不算没关干净
				l.poll("照它说的关掉，就都没了", func() bool { return len(l.blocks()) == 0 })
				l.settled()
			})
		})
	}
}

// 一件事只属于开它时写明的那个 Rex 服务。别的命令没写明，就用它自己记下的那个；记下的没有、读不出，拒绝，绝不退到 rex 自己的默认，终端里写着的也不用。
func TestTaskUsesTheServerItWasOpenedOn(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		calls := l.watchRex()
		l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "一干着"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		say := func(op string, extra ...string) (string, bool) {
			c := exec.Command(l.fw, "ctl", op, l.task)
			c.Env, c.Dir = append(l.plainEnv(), extra...), l.dir
			out, err := c.CombinedOutput()
			return string(out), err == nil
		}
		works := func(op string) {
			l.Helper()
			if said, ok := say(op); !ok {
				l.fail("普通终端里按 %s，走不通：%s", op, said)
			}
		}
		for _, op := range []string{"state", "pause", "resume", "find"} {
			works(op)
		}
		l.killBoth()
		file := l.taskDir() + "/host.json"
		good := read(file)
		refused := func(what string) {
			l.Helper()
			before := len(calls())
			for _, extra := range [][]string{nil, {"REX_SERVER=" + l.socket()}} {
				if said, ok := say("find", extra...); ok || !strings.Contains(said, "host.json") || strings.Contains(said, "panic") {
					l.fail("%s，终端里写着 %q，按找回，成了=%v，没说清是哪一处：%s", what, extra, ok, said)
				}
			}
			if n := len(calls()); n != before {
				l.fail("%s，还是叫了 rex %d 次：%q", what, n-before, calls()[before:])
			}
			if !l.noRun() {
				l.fail("%s，飞轮却起来了", what)
			}
			if said, ok := say("state"); !ok {
				l.fail("%s，看现状用不到 Rex，却看不了：%s", what, said)
			}
		}
		server := `"Server":"` + l.socketFile() + `"` // 登记里存的是解开以后的路径
		if !strings.Contains(good, server) {
			l.fail("没摆成：%s 里找不到 %s", good, server)
		}
		l.write(file, strings.Replace(good, server, `"Server":""`, 1))
		refused("记下的服务是空的")
		l.write(file, good[:len(good)/2])
		refused("host.json 写了一半")
		l.ok(os.Remove(file))
		refused("host.json 没有了")
		l.write(file, good)
		works("find")
		l.poll("找回来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
		works("stop")
		l.poll("都退了", l.noRun)
		all := calls()
		if len(all) == 0 {
			l.fail("没摆成：一次 rex 都没叫过")
		}
		for _, s := range all {
			if s != l.socketFile() {
				l.fail("有一次 rex 指的是 %q，该是这件事自己的 %s", s, l.socketFile())
			}
		}
		l.settled()
	})
}
