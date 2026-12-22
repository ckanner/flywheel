package e2e

import (
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 第五轮第六段评审（W01–W07）：信箱是谁的、现在来的这一位能不能动它。

// r5Mail 是信箱里现在的信、回执、问题、申诉；r5Old 归档过的一份份。路径都从 .fw 算起。
func (l *lab) r5Mail(archived bool) map[string]string {
	l.Helper()
	all := map[string]string{}
	top := l.tree + "/.fw/"
	l.ok(filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path, top)
		first, _, _ := strings.Cut(name, "/")
		if d.Type().IsRegular() && (archived && strings.HasPrefix(first, "archive-") || !archived && slices.Contains([]string{"inbox", "done", "question.json", "dispute.json"}, first)) {
			all[name] = read(path)
		}
		return nil
	}))
	return all
}

// r5Handed 接手前后各看一眼：接手前信箱里的每一份都进了归档，一字不差；早先归档的一份没少、一份没变。
func (l *lab) r5Handed(what string, mail, before map[string]string) {
	l.Helper()
	after := l.r5Mail(true)
	for name, text := range before {
		if got, ok := after[name]; !ok || got != text {
			l.fail("%s，早先的归档 %s 被动了：在=%v，%q → %q", what, name, ok, text, got)
		}
	}
	for name, text := range mail {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(after)), func(p string) bool {
			_, old := before[p]
			return !old && strings.HasSuffix(p, "-"+name) && after[p] == text
		}) {
			l.fail("%s，原来的 %s（%q）没进归档：%v", what, name, text, slices.Sorted(maps.Keys(after)))
		}
	}
}

// W01 整个 FW_HOME 拷了一份放在别处：任务名、编号都一样，可是原件还在原处。对复制品按什么都不许碰原件的客户端和信箱。
func TestWholeCopyOfHomeIsNotTheTask(t *testing.T) {
	for what, running := range map[string]bool{"原件换过父进程，照常在跑": true, "原件的飞轮没在跑": false} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
				l.open()
				l.untilLog("在干", 1, holding("干着"))
				_, _, client := l.r5Old()
				first := l.home
				if out, err := exec.Command("cp", "-Rp", first, first+"-备份").CombinedOutput(); err != nil {
					l.fail("拷不出来：%v\n%s", err, out)
				}
				l.killBoth()
				if running {
					l.must("find")
				}
				raw := read(l.tree + "/.fw/mailbox.json")
				l.home = first + "-备份"
				for _, op := range []string{"stop", "find", "resume"} {
					code, out := l.ctl(op)
					if client.gone() || read(l.tree+"/.fw/mailbox.json") != raw {
						l.fail("对备份按 %s（退出 %d：%s），原件的客户端没了=%v，信箱登记 %s → %s", op, code, out, client.gone(), raw, read(l.tree+"/.fw/mailbox.json"))
					}
					if code == 0 || !strings.Contains(out, "复制品") || !strings.Contains(out, first+"/tasks/T1") {
						l.fail("对备份按 %s，退出 %d，没说清它是复制品、原件在 %s：%s", op, code, first+"/tasks/T1", out)
					}
				}
				if code, out := l.ctl("state"); code != 0 {
					l.fail("备份的现状该看得到：%d %s", code, out)
				}
				l.home = first
				if !running {
					l.must("find")
				}
				l.release("干着")
				l.merge(expect{})
			})
		})
	}
}

// W03 同一个 FW_HOME 换一种写法（经过链接，或者写真路径），不是搬家，正在干活的客户端不用关。
func TestSameHomeWrittenAnotherWay(t *testing.T) {
	for what, linkFirst := range map[string]bool{"先走链接再走真路径": true, "先走真路径再走链接": false} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
				then, now := l.home+"-链接", l.home
				l.ok(os.Symlink(now, then))
				if !linkFirst {
					then, now = now, then
				}
				l.home = then
				l.open()
				l.untilLog("在干", 1, holding("干着"))
				_, _, client := l.r5Old()
				l.killBoth()
				l.home = now
				l.must("find")
				l.must("resume")
				if s := l.state(); s.NeedsYou || client.gone() {
					l.fail("只是换了一种写法，停下来说 %q，客户端没了=%v", s.Line, client.gone())
				}
				l.release("干着")
				l.untilWait("deliver")
				if opened := l.count(ev("open")); opened != 1 {
					l.fail("客户端开了 %d 次，它一直好好的", opened)
				}
				l.settled()
			})
		})
	}
}

// W04 上一件的目录还在，里面清空了：和没有了是一回事。接过来，或者说清是哪个目录、怎么办，照着做就走得下去。
func TestMailboxOfEmptiedTask(t *testing.T) {
	for what, keep := range map[string]string{"一样不剩": "", "只剩现状": "state.json"} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "times": 1, "hold": "第一件干着"}, rule{"when": "start 1", "code": "乙"})
				l.open()
				l.untilLog("第一件在干", 1, holding("第一件干着"))
				parent, judge, client := l.r5Old()
				dir := l.taskDir()
				l.poll("清空", func() bool {
					all, _ := os.ReadDir(dir)
					left := 0
					for _, e := range all {
						if e.Name() != keep && os.RemoveAll(dir+"/"+e.Name()) != nil {
							left++
						}
					}
					return left == 0
				})
				l.poll("旧的父子自己走了", func() bool { return parent.gone() && judge.gone() })
				l.kill(client.Pid, client.Born)
				l.task = "T2"
				l.open()
				s := l.until("接过来，或者停下来说", func(s status) bool { return s.NeedsYou || s.wait() == "deliver" })
				if s.wait() != "deliver" {
					if _, all := l.ctl("state"); !strings.Contains(all, dir) || !strings.Contains(all, "挪走") {
						l.fail("没说是哪个目录没清干净、怎么办：%s", s.Line)
					}
					l.ok(os.Rename(dir, l.dir+"/挪走的"))
					l.must("resume")
				}
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}

// W02、W06 同一棵工作树轮流用，同一件第二次认领信箱：每次接手，信箱里原来的每一份都进归档，早先的归档一份不动。
func TestEveryHandoverKeepsItsOwnArchive(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "code": "零", "hold": "零干着"}, rule{"when": "start 1", "times": 1, "code": "甲", "hold": "一干着"},
			rule{"when": "start 1", "times": 1, "code": "乙", "hold": "二干着"}, rule{"when": "start 1", "code": "丙"})
		var mail, old map[string]string
		leave := func(who string) { // 这一件走的时候，回执、问题、申诉都还留在信箱里
			l.ok(os.MkdirAll(l.tree+"/.fw/done", 0o700))
			l.write(l.tree+"/.fw/done/9.json", who+"留下的回执")
			l.write(l.tree+"/.fw/question.json", who+"留下的问题")
			l.write(l.tree+"/.fw/dispute.json", who+"留下的申诉")
			mail, old = l.r5Mail(false), l.r5Mail(true)
			if len(mail) < 4 {
				l.fail("没摆成：信箱里该有信、回执、问题、申诉：%v", mail)
			}
		}
		l.task = "T0"
		l.open()
		l.untilLog("零在干", 1, holding("零干着"))
		l.must("stop")
		leave("零")

		l.task = "T1"
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		l.r5Handed("一头一回认领", mail, old)
		parent, judge, client := l.r5Old()
		first := l.home
		l.ok(os.Rename(first, first+"-搬了"))
		l.poll("一的父子自己走了", func() bool { return parent.gone() && judge.gone() })
		l.kill(client.Pid, client.Born)
		leave("一")

		l.home, l.task = first+"-另一个", "T2"
		l.ok(os.Mkdir(l.home, 0o700))
		l.open()
		l.untilLog("二在干", 1, holding("二干着"))
		l.r5Handed("二接手", mail, old)
		l.must("stop")
		leave("二")

		l.home, l.task = first+"-搬了", "T1"
		l.must("find")
		l.untilWait("deliver")
		l.r5Handed("一第二回认领", mail, old)
		l.settled()
	})
}

// W02 同一件两回都是从已经没有了的任务手里接：第一回归档的原登记、信、回执、问题、申诉，第二回一份都不能盖掉。
func TestSecondTakeoverKeepsTheFirstArchive(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		names := []string{"零", "一", "二", "三"}
		var book []rule
		for _, n := range names {
			book = append(book, rule{"when": "start 1", "times": 1, "code": n, "hold": n + "干着"})
		}
		l.book("turn", append(book, rule{"when": "start 1", "code": "末"})...)
		var mail, old map[string]string
		start := func(n int) {
			l.task = fmt.Sprintf("T%d", n)
			l.open()
			l.untilLog(names[n]+"在干", 1, holding(names[n]+"干着"))
		}
		leave := func(n int) {
			l.ok(os.MkdirAll(l.tree+"/.fw/done", 0o700))
			l.write(l.tree+"/.fw/done/9.json", names[n]+"留下的回执")
			l.write(l.tree+"/.fw/question.json", names[n]+"留下的问题")
			l.write(l.tree+"/.fw/dispute.json", names[n]+"留下的申诉")
			mail, old = l.r5Mail(false), l.r5Mail(true)
		}
		gone := func(n int, away func() error) { // 没停就没有了：目录不在原处，父子自己走，客户端也关了
			parent, judge, client := l.r5Old()
			l.poll("目录不在了", func() bool { return away() == nil })
			l.poll("父子自己走了", func() bool { return parent.gone() && judge.gone() })
			l.kill(client.Pid, client.Born)
			leave(n)
		}
		first := l.home
		remove := func() error { return os.RemoveAll(l.taskDir()) }

		start(0)
		gone(0, remove)
		start(1)
		l.r5Handed("一从零手里接", mail, old)
		gone(1, func() error { return os.Rename(first, first+"-搬了") })
		l.home = first + "-另一个"
		l.ok(os.Mkdir(l.home, 0o700))
		start(2)
		l.r5Handed("二从一手里接", mail, old)
		l.must("stop")
		leave(2)
		start(3)
		l.r5Handed("三接着用空出来的", mail, old)
		gone(3, remove)

		l.home, l.task = first+"-搬了", "T1"
		l.must("find")
		l.until("一再接一回，走到底", func(s status) bool { return s.wait() == "deliver" || s.NeedsYou })
		if s := l.state(); s.wait() != "deliver" {
			l.fail("从三手里接不过来：%s", s.Line)
		}
		l.r5Handed("一从三手里接", mail, old)
		l.settled()
	})
}

// 被接走过的原主回来，没有特例：接走的那一件已经连目录都没了、客户端也不在，就和接任何一件没有了的信箱一样，接过来、说出来。
func TestOwnerTakesBackFromRemovedTask(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "code": "甲", "hold": "一干着"}, rule{"when": "start 1", "times": 1, "code": "乙", "hold": "二干着"}, rule{"when": "start 1", "code": "丙"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		_, _, client := l.r5Old()
		l.killBoth()
		l.kill(client.Pid, client.Born)
		first := l.home
		l.ok(os.Rename(first, first+"-没挂上"))
		l.home, l.task = first+"-另一个", "T2"
		l.ok(os.Mkdir(l.home, 0o700))
		l.open()
		l.untilLog("二在干", 1, holding("二干着"))
		parent, judge, client := l.r5Old()
		_, id, place := l.r5Owner()
		l.poll("二的任务目录删掉", func() bool { return os.RemoveAll(l.taskDir()) == nil })
		l.poll("二的父子自己走了", func() bool { return parent.gone() && judge.gone() })
		l.kill(client.Pid, client.Born)
		mail, old := l.r5Mail(false), l.r5Mail(true)

		l.ok(os.Rename(first+"-没挂上", first))
		l.home, l.task = first, "T1"
		l.must("find")
		l.until("接过来接着干", func(s status) bool { return s.wait() == "deliver" || s.NeedsYou })
		_, all := l.ctl("state")
		if l.state().wait() != "deliver" {
			l.fail("接走信箱的那一件已经没有了，原主却停着：%s", l.state().Line)
		}
		if !strings.Contains(all, id) || !strings.Contains(all, place) {
			l.fail("接回来了，没说是从哪一件手里（%s，%s）：%s", id, place, all)
		}
		l.r5Handed("原主接回来", mail, old)
		l.settled()
	})
}

// W02 归档办不成：停在信箱上说清是哪一样、为什么，裁判不崩，停得掉；毛病去掉以后按继续就走。
func TestArchiveThatFailsIsSaid(t *testing.T) {
	for what, stop := range map[string]bool{"直接停掉": true, "去掉毛病接着走": false} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "times": 1, "hold": "零干着"}, rule{"when": "start 1", "code": "乙"})
				l.task = "T0"
				l.open()
				l.untilLog("零在干", 1, holding("零干着"))
				l.must("stop")
				inbox := l.tree + "/.fw/inbox"
				l.Cleanup(func() { unix.Chflags(inbox, 0) })
				l.ok(unix.Chflags(inbox, unix.UF_IMMUTABLE)) // 有这个记号的目录，改名会被系统拒绝
				mail, old := l.r5Mail(false), l.r5Mail(true)

				l.task = "T1"
				l.open()
				say := func() {
					l.Helper()
					l.until("停下来说信箱的事", func(s status) bool { return s.NeedsYou })
					if _, all := l.ctl("state"); !strings.Contains(all, inbox) {
						l.fail("归档不了 %s，没说是它：%s", inbox, l.state().Line)
					}
				}
				say()
				_, judge := l.runs()
				wasBorn := born(judge)
				l.ctl("resume")
				say()
				if judge == 0 || born(judge) != wasBorn {
					l.fail("归档办不成，裁判崩了")
				}
				if now := l.r5Mail(false); !maps.Equal(now, mail) {
					l.fail("没认领成，却动了别人的信：%v → %v", mail, now)
				}
				if stop {
					l.settled()
					return
				}
				l.ok(unix.Chflags(inbox, 0))
				l.must("resume")
				l.untilWait("deliver")
				l.r5Handed("毛病去掉以后接手", mail, old)
				l.settled()
			})
		})
	}
}

// W07 在一件事的客户端里手动起另一件的飞轮：点了名的是哪一件，就是哪一件，环境里带着谁的编号都不算。
func TestRunByHandFromInsideAnotherTask(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
		l.open()
		l.untilLog("在干", 1, holding("干着"))
		l.killBoth()
		c := exec.Command(l.fw, "run", l.task)
		c.Env = append(l.env(), "FW_TASK=T9", "FW_TASK_ROOT=1-aaaaaaaaaaaaaaaa", "FW_SEAT=dev", "FW_LAUNCH=1")
		c.Dir = l.dir
		c.SysProcAttr = &unix.SysProcAttr{Setsid: true}
		var out bytes.Buffer
		c.Stdout, c.Stderr = &out, &out
		l.ok(c.Start())
		gone := make(chan struct{})
		go func() { c.Wait(); close(gone) }()
		select {
		case <-gone:
			l.fail("在别的任务的客户端里手动起 %s，起不来：%s", l.task, out.String())
		case <-time.After(2 * time.Second):
		}
		l.release("干着")
		l.merge(expect{})
	})
}

// 数据目录所在的盘办不了“不覆盖的改名”：说一句看得懂的话，不开，也不退回会覆盖的改法。
func TestOpenOnDiskWithoutExclusiveRename(t *testing.T) {
	const call = "unix.RenamexNp("
	var file string
	for _, dir := range []string{"cmd/fw", "internal/task"} {
		all, _ := filepath.Glob("../../" + dir + "/*.go")
		for _, path := range all {
			if !strings.HasSuffix(path, "_test.go") && strings.Contains(read(path), call) {
				if file != "" {
					t.Fatalf("%s 有两处：%s、%s，这条测试要跟着改", call, file, path)
				}
				file = dir + "/" + filepath.Base(path)
			}
		}
	}
	if file == "" {
		t.Fatalf("找不到 %s：开任务换成了会覆盖的改名？", call)
	}
	fw := w4Fw(t, "盘不支持不覆盖的改名", file, call, "func(string, string, uint32) error { return unix.ENOTSUP }(")
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		normal := l.fw
		l.fw = fw
		l.writeSpec(l.dir + "/spec.json")
		code, out := l.ctl("open", l.dir+"/spec.json")
		if code == 0 || !strings.Contains(out, l.home) || !strings.Contains(out, "盘") || !strings.Contains(out, "不支持") {
			l.fail("盘不支持，退出 %d，没说清是哪个目录所在的盘、怎么办：%s", code, out)
		}
		if _, err := os.Lstat(l.taskDir()); !os.IsNotExist(err) {
			l.fail("没开成，%s 却在了（%v）", l.taskDir(), err)
		}
		if left := l.procs(); len(left) > 0 {
			l.fail("没开成，却留下进程：%v", left)
		}
		l.fw = normal
		l.book("turn", rule{"when": "start 1", "code": "乙"})
		l.open()
		l.untilWait("deliver")
		l.settled()
	})
}
