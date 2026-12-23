package e2e

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 信箱那一批的评审（AC01–AC10）。

// r5Command 认得出话里叫人敲的命令：前面可以去掉终端里带着的几样，也可以写明数据目录，带空格的要用引号括好。
var r5Command = regexp.MustCompile(`(?:env (?:-u [A-Z_]+ )+)?(?:FW_HOME=(?:'[^']*'|"[^"]*"|\S+) )?fw ctl [a-z]+ [A-Za-z0-9_-]+`)

// r5Follow 把话里叫人敲的命令，一条一条原样敲一遍，条条都要敲得成。返回敲了哪几条。
func (l *lab) r5Follow(said string) (typed []string) {
	l.Helper()
	bin := l.dir + "/typed"
	l.ok(os.MkdirAll(bin, 0o700))
	if err := os.Symlink(l.fw, bin+"/fw"); err != nil && !os.IsExist(err) {
		l.fail("%v", err)
	}
	for _, line := range r5Command.FindAllString(said, -1) {
		if slices.Contains(typed, line) {
			continue
		}
		typed = append(typed, line)
		c := exec.Command("/bin/sh", "-c", line)
		c.Dir = l.dir
		c.Env = append(slices.DeleteFunc(l.env(), func(kv string) bool { return strings.HasPrefix(kv, "PATH=") }), "PATH="+bin+":"+l.path())
		if out, err := c.CombinedOutput(); err != nil {
			l.fail("照话敲 %q，敲不成（%v）：%s\n那句话是：%s", line, err, out, said)
		}
	}
	return typed
}

func (l *lab) r5Follows(said string, want ...string) {
	l.Helper()
	if typed := l.r5Follow(said); !slices.Equal(typed, want) {
		l.fail("该叫人敲 %q，叫人敲的是 %q：%s", want, typed, said)
	}
}

// r5One 摆好一件正在干的：客户端一直干着，不收尾。后来的一轮马上交。
func (l *lab) r5One() (client r5Who) {
	l.Helper()
	l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
	l.open()
	l.untilLog("一在干", 1, holding("一干着"))
	_, _, client = l.r5Old()
	return client
}

// r5Next 换第二件来，信箱空着，直接走得到交付。
func (l *lab) r5Next() {
	l.Helper()
	l.task = "T2"
	l.open()
	l.untilWait("deliver")
	l.settled()
}

// r5LockMail 占住信箱锁，返回放开它的办法。
func (l *lab) r5LockMail() func() {
	l.Helper()
	lock, err := os.OpenFile(l.tree+"/.fw/mailbox.lock", os.O_CREATE|os.O_RDWR, 0o600)
	l.ok(err)
	l.poll("占住信箱锁", func() bool { return unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil })
	l.Cleanup(func() { lock.Close() })
	return func() { lock.Close() }
}

// AC02、AC03、AC06、AC08 话里叫人敲的每一条命令，在说这句话的那个局面下都要敲得成。
func TestEveryCommandWeSuggestWorks(t *testing.T) {
	t.Parallel()
	scenes := map[string]func(l *lab){
		"占着的那件还在": func(l *lab) {
			l.r5One()
			l.r5Open("T2")
			l.r5Follows(l.r5Refused(l.r5Box()), "fw ctl stop T1", "fw ctl release T2")
			l.must("resume")
			l.untilWait("deliver")
			l.settled()
		},
		"占着的那件在另一个数据目录，还同名": func(l *lab) {
			client := l.r5One()
			first := l.home
			l.home = l.dir + "/另一个 h"
			l.ok(os.Mkdir(l.home, 0o700))
			l.r5Open("T1")
			said := l.r5Refused(l.r5Box())
			typed := l.r5Follow(said)
			if len(typed) == 0 || !strings.Contains(typed[0], "FW_HOME=") || !strings.Contains(typed[0], first) {
				l.fail("占着的在 %s，没写明是那一个数据目录：%q：%s", first, typed, said)
			}
			if !client.gone() {
				l.fail("照着敲完了，占着的那件的客户端还在")
			}
			if strings.Contains(l.r5Says(), `"Stopped":true`) {
				l.fail("照着敲，把自己这一件停了")
			}
			l.must("resume")
			l.untilWait("deliver")
			l.settled()
		},
		"占着的那件没了，客户端还开着": func(l *lab) {
			client := l.r5One()
			l.r5Lost(l.r5Remove)
			l.r5Open("T2")
			_, out := l.ctl("release")
			l.kill(client.Pid, client.Born)
			l.r5Follows(out, "fw ctl release T2")
			l.must("resume")
			l.untilWait("deliver")
			l.settled()
		},
		"搬了家，没找回就按继续": func(l *lab) {
			first := l.home
			client := l.r5One()
			l.r5Lost(func() error { return os.Rename(first, first+"-搬了") })
			l.home = first + "-搬了"
			_, out := l.ctl("resume")
			l.kill(client.Pid, client.Born)
			l.r5Follows(out, "fw ctl find T1")
			l.must("resume")
			l.untilWait("deliver")
			l.settled()
		},
		"搬了家，没找回就停": func(l *lab) {
			first := l.home
			client := l.r5One()
			l.r5Lost(func() error { return os.Rename(first, first+"-搬了") })
			l.home = first + "-搬了"
			code, out := l.ctl("stop")
			if code != 0 || !client.gone() {
				l.fail("停一件搬了家的，退出 %d，客户端没了=%v：%s", code, client.gone(), out)
			}
			_, found := l.ctl("find")
			_, resumed := l.ctl("resume")
			l.r5Follows(out, "fw ctl release T1")
			l.r5Follow(found + "\n" + resumed + "\n" + l.r5Says())
			l.r5Next()
		},
		"登记坏了，这时停": func(l *lab) {
			l.r5One()
			l.write(l.mail()+"mailbox.json", `"17979`)
			_, out := l.ctl("stop")
			l.r5Follows(out, "fw ctl release T1")
			l.r5Next()
		},
		"信箱锁被占着，这时停": func(l *lab) {
			l.r5One()
			open := l.r5LockMail()
			_, out := l.ctl("stop")
			l.poll("都退了", l.noRun)
			if !strings.Contains(l.r5Says(), "没放开") {
				l.fail("没放开，现状却没说：%s", l.r5Says())
			}
			open()
			l.r5Follows(out, "fw ctl release T1")
			if all := l.r5Says(); strings.Contains(all, "没放开") || strings.Contains(all, "release") {
				l.fail("放开了，现状还说没放开：%s", all)
			}
			l.r5Next()
		},
		"编号文件没了，信箱锁又被占着，这时停": func(l *lab) {
			l.r5One()
			l.killBoth()
			l.ok(os.Remove(l.taskDir() + "/mailbox.json"))
			open := l.r5LockMail()
			_, out := l.ctl("stop")
			l.poll("都退了", l.noRun)
			open()
			if typed := l.r5Follow(out); len(typed) == 0 {
				l.fail("信箱没放开，没说怎么放：%s", out)
			}
			l.r5Next()
		},
		"host.json 没了，信箱锁又被占着，这时停": func(l *lab) {
			l.r5One()
			l.killBoth()
			l.ok(os.Remove(l.taskDir() + "/host.json"))
			open := l.r5LockMail()
			_, out := l.ctl("stop")
			l.poll("都退了", l.noRun)
			open()
			if typed := l.r5Follow(out); len(typed) == 0 {
				l.fail("信箱没放开，没说怎么放：%s", out)
			}
			l.r5Next()
		},
		"自己还在干，按放开": func(l *lab) {
			client := l.r5One()
			code, out := l.ctl("release")
			if code == 0 || client.gone() {
				l.fail("自己还在干，放开退出 %d，客户端没了=%v：%s", code, client.gone(), out)
			}
			l.r5Follows(out, "fw ctl stop T1")
			l.r5Next()
		},
	}
	n := 0
	for name, scene := range scenes {
		door := []string{"claude", "codex"}[n%2]
		n++
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scene(newLab(t, door, "none"))
		})
	}
}

// AC01 合并完了，不做信箱的事，不等于不收消息：你在那一格里再说话，钩子照样马上放行，收下的删掉；再点什么，照样马上答。
// 信箱这时候还是自己的、已经归了别人、读不出，都一样。
func TestMergedTaskStillTakesMessages(t *testing.T) {
	for what, spoil := range map[string]func(l *lab){
		"信箱还是自己的": func(l *lab) {},
		"信箱归了别人": func(l *lab) {
			l.write(l.mail()+"mailbox.json", `"1797966512729609000-82830179f255fe7c /没有的/tasks/T9"`)
		},
		"信箱登记不让读": func(l *lab) { l.ok(os.Chmod(l.mail()+"mailbox.json", 0)) },
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "乙"})
				l.open()
				l.must("merge", strconv.Itoa(l.untilWait("deliver")))
				l.until("合并了", func(s status) bool { return s.Gate.Done })
				_, _, client := l.r5Old()
				spoil(l)
				turns := l.count(func(e entry) bool { return e.Ev == "turn" })
				l.say(rule{"text": "合并以后随便聊一句"})
				l.untilLog("合并以后那一轮", turns+1, func(e entry) bool { return e.Ev == "turn" })
				left := func() []string {
					files, _ := filepath.Glob(l.taskDir() + "/in/*.json")
					return files
				}
				l.poll("收件夹收干净", func() bool { return len(left()) == 0 })
				if n := l.count(func(e entry) bool { return e.Ev == "hook-slow" || e.Ev == "hook-failed" }); n != 0 {
					l.fail("合并以后说话，有 %d 个钩子等满了或者没送到", n)
				}
				for _, args := range [][]string{{"decide", "1", "fresh"}, {"merge", "1"}} {
					if code, out, took := l.r4Timed(args...); code != 4 || took > 3*time.Second {
						l.fail("合并以后按 %v，退出 %d，花了 %v，该是马上答“未收下”：%s", args, code, took, out)
					}
				}
				if files := left(); len(files) != 0 {
					l.fail("答过的请求还留在收件夹里：%v", files)
				}
				if s := l.state(); slices.Contains(s.Held, "mailbox") {
					l.fail("已经合并的，又停在信箱上：%s", s.Line)
				}
				l.must("stop")
				if !client.gone() {
					l.fail("停了，客户端还在")
				}
			})
		})
	}
}

// AC04 认领写到临时文件、还没改名就被强杀：换上来的裁判自己接着认领，不当成“有别人的信”。
func TestKilledWhileClaimingTheMailbox(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(r4OverlayFw(t, "claim-kill", "../task/task.go", "	Point(\"rename\")\n	if current != nil && !current() {",
			`	if strings.HasSuffix(path, "/mail/mailbox.json") && os.Remove(Home+"/kill-claim") == nil {
		syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
	Point("rename")
	if current != nil && !current() {`, `"syscall"`, `"strings"`))
		l.book("turn", rule{"when": "start 1", "code": "乙"})
		l.write(l.home+"/kill-claim", "")
		l.r5Open("T1")
		l.untilWait("deliver")
		if _, err := os.Stat(l.home + "/kill-claim"); !os.IsNotExist(err) {
			l.fail("没摆成：认领那一步没有杀到")
		}
		if _, _, place := l.r5Owner(); place != l.taskDir() {
			l.fail("登记写的是 %s，该是 %s", place, l.taskDir())
		}
		l.settled()
	})
}

// AC04 登记写不进去：每一回说的都是真正的原因，不被自己留下的临时文件盖掉；毛病去掉，按继续就走。
func TestFailedClaimKeepsSayingWhy(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "乙"})
		dir := l.tree + "/.fw"
		l.ok(os.MkdirAll(dir, 0o700))
		l.write(dir+"/.gitignore", "*\n")
		acl := func(args ...string) {
			if out, err := exec.Command("/bin/chmod", append(args, dir)...).CombinedOutput(); err != nil {
				l.fail("改不了权限：%v %s", err, out)
			}
		}
		acl("+a", "everyone deny delete,delete_child,file_inherit,directory_inherit") // 写得了临时文件，改不了名
		l.Cleanup(func() { exec.Command("/bin/chmod", "-RN", dir).Run() })
		l.r5Open("T1")
		l.until("停在信箱上", func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, "mailbox") })
		for n := range 3 {
			code, out := l.ctl("resume")
			if code != 4 || !strings.Contains(out, "permission denied") || strings.Contains(out, "有通信文件") {
				l.fail("第 %d 次按继续，退出 %d，没说真正的原因：%s", n+1, code, out)
			}
		}
		acl("-RN")
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	})
}

// AC05 整个数据目录拷了一份。工作树里的登记坏了、没了、读不出、换成别人的，拷来的那份自己记的家还指着原件：照样认得出是复制品。
// 原件那里看不清，也说不准自己是不是复制品：一样不动手。
func TestCopyIsKnownWithoutTheRegistration(t *testing.T) {
	type scene struct {
		spoil func(l *lab, first string)
		says  string
	}
	copied := "复制品"
	for what, c := range map[string]scene{
		"登记只有半份": {func(l *lab, _ string) { l.write(l.mail()+"mailbox.json", `"17979`) }, copied},
		"登记不让读":  {func(l *lab, _ string) { l.ok(os.Chmod(l.mail()+"mailbox.json", 0)) }, copied},
		"登记成了别人的": {func(l *lab, _ string) {
			l.write(l.mail()+"mailbox.json", `"1797966512729609000-82830179f255fe7c /没有的/tasks/T9"`)
		}, copied},
		"工作树里 git clean 过": {func(l *lab, _ string) { l.r5Clean() }, copied},
		"git clean 过，原件那里也不让看": {func(l *lab, first string) {
			l.r5Clean()
			l.ok(os.Chmod(first+"/tasks", 0))
			l.Cleanup(func() { os.Chmod(first+"/tasks", 0o700) })
		}, "permission denied"},
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				client := l.r5One()
				first := l.home
				l.killBoth()
				if out, err := exec.Command("cp", "-Rp", first, first+"-备份").CombinedOutput(); err != nil {
					l.fail("拷不出来：%v\n%s", err, out)
				}
				c.spoil(l, first)
				kept := l.r5Tree()
				l.home = first + "-备份"
				for _, op := range []string{"stop", "find", "resume", "release"} {
					code, out := l.ctl(op)
					if client.gone() {
						l.fail("对备份按 %s（退出 %d：%s），收了原件的客户端", op, code, out)
					}
					if code == 0 || !strings.Contains(out, c.says) || !strings.Contains(out, first) {
						l.fail("对备份按 %s，退出 %d，没说清（该有 %q 和 %s）：%s", op, code, c.says, first, out)
					}
					if now := l.r5Tree(); !slices.Equal(now, kept) {
						l.fail("对备份按 %s，动了工作树：原来 %q，现在 %q", op, kept, now)
					}
				}
				l.poll("备份没有东西在跑", l.noRun)
				os.Chmod(first+"/tasks", 0o700)
				os.Chmod(l.mail()+"mailbox.json", 0o600)
				l.home = first
				if code, out := l.ctl("stop"); code != 0 || !client.gone() {
					l.fail("停原件，退出 %d，客户端没了=%v：%s", code, client.gone(), out)
				}
				l.poll("都退干净，起裁判的那个也退", func() bool { return l.noRun() && len(l.procs()) == 0 })
			})
		})
	}
}

// r5Clean 在工作树里跑 git clean -fdx：飞轮放的东西没进版本库，一样不剩。裁判正往里写，撞上了就再清一遍。
func (l *lab) r5Clean() {
	l.Helper()
	l.poll("git clean 清干净", func() bool {
		c := exec.Command("git", "clean", "-fdxq")
		c.Dir = l.tree
		err := c.Run()
		_, gone := os.Lstat(l.tree + "/.fw")
		return err == nil && os.IsNotExist(gone)
	})
}

// r5Tree 是工作树里 .fw 下面有哪些东西。锁文件是空的，等锁的时候会建，不算。
func (l *lab) r5Tree() (all []string) {
	l.Helper()
	filepath.WalkDir(l.tree+"/.fw", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasSuffix(path, ".lock") {
			all = append(all, path)
		}
		return nil
	})
	return all
}

// AC05 的另一面：原件自己，干到一半工作树里跑了 git clean -fdx。复核看不清，停下来说；客户端不收；按继续重新认领，走得到底。
func TestGitCleanInTheWorkTree(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		client := l.r5One()
		_, id, place := l.r5Owner()
		l.r5Clean()
		l.until("停在信箱上", func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, "mailbox") })
		if all := l.r5Says(); !strings.Contains(all, l.tree+"/.fw/mail") {
			l.fail("没说清是哪一处不见了：%s", all)
		}
		if client.gone() {
			l.fail("信箱没了，把自己的客户端也收了")
		}
		l.must("resume")
		if _, now, where := l.r5Owner(); now != id || where != place {
			l.fail("按了继续，登记写的是 %s %s，该是 %s %s", now, where, id, place)
		}
		l.release("一干着")
		l.poll("走得下去", func() bool { s := l.state(); return s.wait() == "deliver" || s.NeedsYou })
		if s := l.state(); s.wait() != "deliver" {
			l.fail("重新认领以后没走到交付：%s", s.Line)
		}
		l.settled()
	})
}

// 原件自己被 git clean 过以后直接停：它就是原件，照样停得掉、收干净。
func TestStopAfterGitClean(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		client := l.r5One()
		l.r5Clean()
		if code, out := l.ctl("stop"); code != 0 || !client.gone() {
			l.fail("工作树清过以后停，退出 %d，客户端没了=%v：%s", code, client.gone(), out)
		}
		l.poll("都退了", l.noRun)
		l.r5Next()
	})
}

// AC10 两次“不覆盖的改名”之前都有落点。放开杀在改名前：信箱原样，再放一次就成；开任务杀在改名前：没有这件事，再开一次就成。
func TestKilledBeforeExclusiveRename(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.arm("ctl", "exclusive", 1)
		l.r5Open("T1")
		l.wasKilled()
		if _, err := os.Lstat(l.taskDir()); !os.IsNotExist(err) {
			l.fail("开任务断在改名前，任务目录却在（%v）", err)
		}
		l.ok(os.Remove(l.home + "/killed"))
		l.ok(os.Remove(l.home + "/kill.json"))
		client := l.r5One()
		l.r5Lost(l.r5Remove)
		l.kill(client.Pid, client.Born)
		l.r5Open("T2")
		box := l.r5Box()
		l.arm("ctl", "exclusive", 1)
		l.ctl("release")
		l.wasKilled()
		if got := r5Released(l); len(got) != 0 {
			l.fail("放开断在改名前，却已经有 %v", got)
		}
		l.r5Same("放开断在改名前", box)
		l.ok(os.Remove(l.home + "/kill.json"))
		l.r5Free()
		l.untilWait("deliver")
		l.settled()
	})
}
