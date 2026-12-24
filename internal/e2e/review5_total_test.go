package e2e

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 原则四续：重来有总数（客户端那一侧、往前走的凭据）、裁判不在的时候钟跳了、写不进去的原因和重试。

// r5Client 等一个新开的开发客户端，号要和 old 不一样，飞轮也已经记它起稳了。看记录，不看它活了几秒：机器忙时两边数的不是同一段。
func (l *lab) r5Client(old entry) entry { l.Helper(); return l.r5Seat("dev", old) }

func (l *lab) r5Seat(role string, old entry) (c entry) {
	l.Helper()
	l.poll(role+" 的客户端开着，也活过了启动期", func() bool {
		c = l.client(role)
		s, ok := l.tryState()
		return ok && s.Seats[role].Phase == "healthy" && c.Pid != 0 && c.Pid != old.Pid && l.client(role).Pid == c.Pid
	})
	return c
}

// r5Reopens 一次次等客户端起稳了再杀掉。自己重开满 total 次以前不许停；再没了就停在 startup 上，说清几次、为什么、敲什么，不再开格。
// 中间裁判也崩一回：数不能只在它脑子里。返回最后杀掉的那一个。
func (l *lab) r5Reopens(c entry, total int, what string) entry {
	l.Helper()
	for n := 0; n <= total; n++ { // 开着的这一个，加上自己重开的那些
		if s := l.state(); len(s.Held) > 0 {
			l.fail("%s：才重开了 %d 次就停了：%v %s", what, n, s.Held, s.Line)
		}
		c = l.r5Client(c)
		if n == total/2 {
			l.r5Back(l.r5Crash(), what+"：裁判才崩了一回")
			l.r5Steady()
		}
		l.kill(c.Pid, c.Born)
	}
	var s status
	l.poll(what+"：事情没往前走，停在 startup 上", func() bool {
		if now := l.client("dev"); now.Pid != 0 && now.Pid != c.Pid {
			l.fail("%s：事情没往前走，自己重开 %d 次还不停：停着 %v，%q", what, total, s.Held, s.Line)
		}
		now, ok := l.tryState()
		s = now
		return ok && slices.Contains(s.Held, "startup")
	})
	if !s.NeedsYou || !r5Times(s.Line, total) || !strings.Contains(s.Line, "没往前走") {
		l.fail("%s：停下来了，现状里没说清重开了 %d 次、为什么停：%q", what, total, s.Line)
	}
	opens := l.count(ev("open"))
	l.r5Looked("judge", 60)
	if n := l.count(ev("open")); n != opens {
		l.fail("%s：停着等你，又自己开了 %d 格", what, n-opens)
	}
	return c
}

// 停在交付页等人的时候，客户端每次都好好活过了启动期再没了。事情没往前走，自己重开也有个总数：
// 不写、写 0 都是五次，再没了就停下来叫人。你照现状里说的按继续，再给五次；按继续以前一格都不再开。
func TestClientReopensHaveATotal(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(overlayFw(t, "glances", r5Glances()))
		if l.door == "codex" {
			l.spec["reopen"] = 0
		}
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		c := l.r5Reopens(entry{}, 5, "头一回")
		l.r5Go("fw ctl resume T1")
		c = l.r5Reopens(c, 5, "按了继续以后")
		l.r5Go("fw ctl resume T1")
		l.r5Client(c)
		l.merge(expect{})
	})
}

// 几次由 spec.json 里的 reopen 定；负数在 open 那里就拒掉，说是哪一项，什么都不留下。
func TestReopenIsYours(t *testing.T) {
	t.Parallel()
	l := newLab(t, "codex", "none")
	l.r4Use(overlayFw(t, "glances", r5Glances()))
	l.spec["reopen"] = -1
	l.writeSpec(l.dir + "/spec.json")
	if code, out := l.ctl("open", l.dir+"/spec.json"); code != 1 || !strings.Contains(out, "reopen") {
		l.fail("reopen 是负数，open 该退出 1、点名 reopen，实际退出 %d：%s", code, out)
	}
	if _, err := os.Stat(l.taskDir()); !os.IsNotExist(err) {
		l.fail("拒掉了，任务目录却留下了：%v", err)
	}
	l.spec["reopen"] = 2
	l.oneReturn()
	l.open()
	l.untilWait("deliver")
	c := l.r5Reopens(entry{}, 2, "reopen 写 2")
	l.r5Go("fw ctl resume T1")
	l.r5Client(c)
	l.merge(expect{})
}

// 开发、规划各数各的：两格都自己重开满了两次，合起来四次，谁也不该停。开发再没一次，才停，说的是它自己的两次。
func TestEachSeatHasItsOwnReopens(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	l.spec["reopen"] = 2
	l.spec["plan"] = map[string]any{"door": l.door, "command": []string{built.fake, "client", "--lab", l.dir + "/plan", "--door", l.door}}
	l.oneReturn()
	l.open()
	l.untilWait("deliver")
	for _, role := range []string{"dev", "plan"} {
		c := l.r5Seat(role, entry{})
		for n := 1; n <= 2; n++ {
			l.kill(c.Pid, c.Born)
			l.poll(role+" 又开了一格", func() bool {
				if s, ok := l.tryState(); ok && len(s.Held) > 0 {
					l.fail("%s 才没了 %d 次就停了，和另一格合着数了：%v %s", role, n, s.Held, s.Line)
				}
				now := l.client(role)
				return now.Pid != 0 && now.Pid != c.Pid
			})
			c = l.r5Seat(role, c)
		}
	}
	c := l.client("dev")
	l.kill(c.Pid, c.Born)
	l.until("开发自己满了两次，停在 startup 上", func(s status) bool {
		return s.NeedsYou && slices.Contains(s.Held, "startup") && r5Times(s.Line, 2) && strings.Contains(s.Line, "没往前走")
	})
	l.r5Go("fw ctl resume T1")
	l.r5Client(c)
	l.merge(expect{})
}

// 每办完一封信客户端就没一次：次数超过五，可事情一直在往前走，不停。
func TestClientReopensWithProgressKeepGoing(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		codes := []string{"甲", "乙", "丙", "丁", "戊", "己", "庚"}
		var turns, reviews []rule
		for n, code := range codes {
			when := "start 1"
			if n > 0 {
				when = "fix 意见" + strconv.Itoa(n)
				reviews = append(reviews, rule{"when": codes[n-1] + "|", "open": []string{"意见" + strconv.Itoa(n)}, "hold": "审" + strconv.Itoa(n)})
			}
			turns = append(turns, rule{"when": when, "code": code})
		}
		l.book("turn", turns...)
		l.book("review", reviews...)
		l.open()
		var c entry
		for n := 1; n < len(codes); n++ {
			l.untilLog("这封信办完了，正评审", 1, holding("审"+strconv.Itoa(n)))
			c = l.r5Client(c)
			l.kill(c.Pid, c.Born)
			l.poll("又开了一格", func() bool {
				if s, ok := l.tryState(); ok && len(s.Held) > 0 {
					l.fail("每次之间都办完了一封信，第 %d 次还是停了：%v %s", n, s.Held, s.Line)
				}
				now := l.client("dev")
				return now.Pid != 0 && now.Pid != c.Pid
			})
			l.release("审" + strconv.Itoa(n))
		}
		l.merge(expect{})
	})
}

// 裁判崩了三次，每次回来都把同一份代码的同一项检查又跑了一遍、又过了一次，客户端也换过人。这些都不是往前走，第三次照样停。
func TestRestartsAreNotProgress(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"})
		l.book("review", rule{"when": "", "hold": "审着"})
		l.open()
		l.untilLog("检查过了，正评审", 1, holding("审着"))
		c := l.r5Client(entry{})
		for n := 1; n <= 2; n++ {
			l.kill(c.Pid, c.Born) // 裁判会重开一格，记 launch、healthy
			c = l.r5Client(c)
			l.r5Back(l.r5Crash(), fmt.Sprintf("才连着崩了 %d 次", n))
			l.untilLog("又查过一遍，又在评审", n+1, holding("审着"))
			if again := l.count(func(e entry) bool { return e.Ev == "result" && e.Kind == "check" && e.Code == "甲" }); again != n+1 {
				l.unset("甲该查过 %d 遍，实际 %d 遍", n+1, again)
			}
		}
		l.r5Parked(l.r5Crash(), "一步没往前走，连着崩了三次")
		l.r5Go("fw ctl find T1")
		l.release("审着")
		l.merge(expect{})
	})
}

// dieFw 是刚把 r5-die 里写着的那种事记进流水、还没来得及做别的，就没了的那一版裁判。只死一次。
func dieFw(t *testing.T) string {
	t.Helper()
	const file, line = "../task/task.go", "	syncWrite(path, f, append(data, '\\n'))\n"
	return overlayFw(t, "die", []edit{{file, line, line + `	if want, e := os.ReadFile(Home + "/r5-die"); e == nil && Role == "judge" && bytes.Contains(data, want) && os.Remove(Home+"/r5-die") == nil {
		p, _ := os.FindProcess(os.Getpid())
		p.Kill()
		for { time.Sleep(time.Hour) }
	}
`}})
}

// 往前走的那一步刚记进流水，裁判就死了：重来以后要认得事情往前走过，不能漏算；也只能认一次。
// 崩两次；检查过了、刚记下就崩第三次，不停。再崩一次也还不停；接着的那一次才停：从往前走的那一步以后数起，正好三次。
func TestProgressSurvivesTheCrashRightAfterIt(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(dieFw(t))
		l.book("turn", rule{"when": "start 1", "code": "甲"})
		l.book("check", rule{"when": "", "hold": "查着"})
		l.book("review", rule{"when": "", "hold": "审着"})
		l.open()
		l.untilLog("正查着", 1, holding("查着"))
		l.r5Back(l.r5Crash(), "才崩了一次")
		l.r5Back(l.r5Crash(), "才崩了两次")
		judge := l.r5Steady()
		l.write(l.home+"/r5-die", `"kind":"check.result"`)
		l.release("查着")
		l.poll("记下检查过了就死", func() bool { return born(judge) == 0 })
		l.r5Back(judge, "往前走以后才崩了一次")
		l.untilLog("正评审", 1, holding("审着"))
		l.r5Back(l.r5Crash(), "往前走以后才崩了两次")
		l.r5Parked(l.r5Crash(), "往前走以后又原地崩了三次")
		if n := l.state().Failure.Total; n != 5 {
			l.fail("从头到尾崩了 5 次，现状里的 Total 是 %d", n)
		}
		l.r5Go("fw ctl find T1")
		l.release("审着")
		l.merge(expect{})
	})
}

// 裁判不在的那一会儿钟跳了一小时：敲门在路上的，回来重新等满一整段，不当场判没送到；Esc 以后的宽限也重新等满。
func TestClockJumpWhileJudgeAway(t *testing.T) {
	away := func(l *lab, jump func(time.Duration)) (back int64) { // 回来的那一个是什么时候起的
		judge := l.r5Crash()
		jump(time.Hour)
		l.r5Back(judge, "才崩了一次")
		back = born(l.r5Steady())
		if back == 0 {
			l.unset("回来的裁判又没了")
		}
		return back
	}
	t.Run("敲门在路上", func(t *testing.T) {
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			jump := l.r5Clock()
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 60000, "hook": 60000}
			l.oneReturn()
			l.book("turn-hooks", rule{"when": "-", "times": 1}, rule{"when": "-", "times": 1, "before": "路上"})
			l.open()
			l.untilLog("敲门在路上", 1, holding("路上"))
			first := l.state().Gate.Letter
			away(l, jump)
			l.r5Stays(first, "裁判回来，还没等满一段")
			l.release("路上")
			l.merge(expect{})
		})
	})
	t.Run("刚按了 Esc", func(t *testing.T) {
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			jump := l.r5Clock()
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 4000, "lost": 60000, "hook": 5000}
			l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "esc", "code": "半截"}, rule{"when": "fix 意见1", "code": "乙"})
			l.book("review", rule{"when": "甲|", "open": []string{"意见1"}}, rule{"when": "半截|", "open": []string{"意见1"}})
			l.open()
			l.until("Esc 以后在等你说话", func(s status) bool {
				return s.Session == "grace" && l.count(func(e entry) bool { return e.Ev == "turn-end" && e.Do == "esc" }) == 1
			})
			back := away(l, jump)
			l.merge(expect{})
			l.r5Waited(back, 4*time.Second, "裁判回来")
		})
	})
}

// fullLab 是盘会满的一块场地。写不进去时进程可以带着这句话退出，留在它自己的输出里，不算程序自己崩过。
func fullLab(t *testing.T, door string, rule blind) *lab {
	t.Helper()
	l := newLab(t, door, "none")
	l.r4Use(fullFw(t))
	l.blind(rule)
	l.planned, l.plannedTimes, l.knockOn = "panic: write ", 10, "panic: 等待 dev 守护进程 "
	return l
}

// 一直写不进去，停下来叫人：现状那一行说得出是哪个文件、为什么。盘腾出来以后按一下，照样走到交付。
func TestUnwritableIsSaid(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, role, file, in, says string }{
		{"裁判记自己是谁", "judge", `/写/建.*/judge\.json$`, ``, "judge.json"},
		{"座位登记", "seat", `/写/建.*/seats/`, ``, "/seats/"},
		{"守护登记", "guard", `/写/建.*-guard\.json$`, ``, "-guard.json"},
		{"检查的登记，组长写", "job", `/写/建.*/jobs/`, ``, "/jobs/"},
		{"检查跑完了，worker 写", "job", `/写/建.*/jobs/`, `finishCommand`, "/jobs/"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			for _, door := range []string{"claude", "codex"} {
				t.Run(door, func(t *testing.T) {
					t.Parallel()
					l := fullLab(t, door, blind{c.role, c.file, c.in, 0, 0, 0})
					l.writeSpec(l.dir + "/spec.json")
					l.ctl("open", l.dir+"/spec.json") // 起不起得来都行，下面看现状
					var s status
					for end := time.Now().Add(40 * time.Second); ; time.Sleep(100 * time.Millisecond) {
						// 前几回正重来的时候，那一行可能先说别的；要的是停下来以后一直这么说
						if now, ok := l.tryState(); ok {
							same := now.NeedsYou && now.Line == s.Line
							if s = now; same && strings.Contains(s.Line, c.says) && strings.Contains(s.Line, "no space left") {
								break
							}
						}
						if time.Now().After(end) {
							if len(l.blinked()) == 0 {
								l.unset("一次都没碰上写不进去")
							}
							l.fail("一直写不进去，现状是 needs_you=%v，%q：该停下来叫人，说得出哪个文件（%s）、为什么（no space left）", s.NeedsYou, s.Line, c.says)
						}
					}
					if strings.Contains(s.Line, "跑不通") || strings.Contains(s.Line, "没过") {
						l.fail("是写不进去，不是检查的毛病，说的是 %q", s.Line)
					}
					l.blind()
					l.must("find")
					if s := l.state(); len(s.Held) > 0 {
						l.must("resume")
					}
					l.merge(expect{})
				})
			}
		})
	}
}

// 信箱的登记写不进去，和信一样隔一秒再试：两眼里好了，就当没发生过；三眼都不行才停下来等人。
func TestMailboxRegistrationIsTriedAgain(t *testing.T) {
	t.Parallel()
	for _, times := range []int{1, 2, 0} {
		t.Run(fmt.Sprint(times), func(t *testing.T) {
			t.Parallel()
			l := fullLab(t, "claude", blind{"judge", `/写/建.*/mail/mailbox\.json$`, ``, 0, times, 0})
			l.open()
			if times > 0 {
				l.untilWait("deliver")
				if n := len(l.blinked()); n != times {
					l.fail("没摆成：该写不进去 %d 次，实际 %d 次", times, n)
				}
				if all := l.quiet(); len(all) > 0 {
					l.fail("登记第 %d 次就写进去了，不该有这些波折：\n%s", times+1, strings.Join(all, "\n"))
				}
				l.merge(expect{})
				return
			}
			l.until("停下来等人，说清哪个文件、为什么", func(s status) bool {
				return s.NeedsYou && strings.Contains(s.Line, "mailbox.json") && strings.Contains(s.Line, "no space left")
			})
			if n := looks(l.blinked()); n != 3 {
				l.fail("该隔着至少一秒试三次再停，实际试了 %d 次", n)
			}
			l.blind()
			l.must("resume")
			l.merge(expect{})
		})
	}
}

// 检查已经跑完，“跑完了”这一笔一次、接着四次写不进去（“三眼”是给读和信箱的，这里只有自己的期限）：在自己的期限里再写，不白跑一遍，也不算检查没跑成。
func TestFinishedCheckIsWrittenAgain(t *testing.T) {
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			times := map[string]int{"claude": 1, "codex": 4}[door]
			l := fullLab(t, door, blind{"job", `/写/建.*/jobs/`, `finishCommand`, 0, times, 0})
			l.open()
			l.untilWait("deliver")
			if all := l.quiet(); len(all) > 0 {
				l.fail("第 %d 次就写进去了，不该有这些波折：\n%s", times+1, strings.Join(all, "\n"))
			}
			if n := len(l.blinked()); n != times {
				l.unset("该写不进去 %d 次，实际 %d 次", times, n)
			}
			l.merge(expect{})
		})
	}
}

// 裁判连着崩、父进程停下不再重起，偏偏 failure.json 也写不进去：停是停了，现状不能照旧显示“检查中”，像还在干活一样。
// 要叫人来，说得出崩了几次、哪个文件写不进去；盘腾出来，按找回接着走。
func TestHeldIsSaidWhenItCannotBeRecorded(t *testing.T) {
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			l := fullLab(t, door, blind{"run", `/写/建.*/failure\.json$`, ``, 0, 0, 0})
			l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
			l.open()
			l.untilLog("正干着", 1, holding("干着"))
			l.r5Back(l.r5Crash(), "才崩了一次")
			l.r5Back(l.r5Crash(), "才崩了两次")
			if s := l.r5Parked(l.r5Crash(), "failure.json 写不进去，连着崩了三次"); !strings.Contains(s.Line, "failure.json") || !strings.Contains(s.Line, "no space left") {
				l.fail("停下来叫你，没说 failure.json 写不进去、为什么：%q", s.Line)
			}
			if len(l.blinked()) == 0 {
				l.unset("failure.json 没碰上写不进去")
			}
			l.blind()
			l.must("find")
			l.release("干着")
			l.merge(expect{})
		})
	}
}

// 守护记“已经起稳”写不进去，它还在接着写，客户端就没了：好好活过了启动期，不算一起来就退。没有那一笔，活了多久也算得出来。
func TestSteadyClientIsNotEarlyWhenItsRecordFailed(t *testing.T) {
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			l := fullLab(t, door, blind{"guard", `/写/建.*/seats/`, ``, 0, 0, 0})
			l.oneReturn()
			l.open()
			l.untilWait("deliver")
			c := l.client("dev")
			l.poll("守护去写起稳那一笔", func() bool { return len(l.blinked()) > 0 })
			l.kill(c.Pid, c.Born)
			l.poll("又开了一格", func() bool { now := l.client("dev"); return now.Pid != 0 && now.Pid != c.Pid })
			l.blind()
			l.r5Client(c)
			if n := l.s5Events("early.exit"); n != 0 {
				l.fail("活过了启动期的客户端被算成一起来就退 %d 次", n)
			}
			l.merge(expect{})
		})
	}
}

// 等信的登记写不进去：门敲不到，停下来只说得出“信没送到”。真原因钩子自己当场说了：哪个文件、为什么。
// 只有 claude 有挂着等的钩子；真客户端把它的报错显示在哪儿，接真客户端的时候再量。
func TestHookSaysWhichFileItCannotWrite(t *testing.T) {
	t.Parallel()
	l := fullLab(t, "claude", blind{"hook", `/写/建.*/wait/`, ``, 0, 0, 0})
	l.oneReturn()
	l.open()
	failed := func(e entry) bool { return e.Ev == "waiter-exit" && e.Stderr != "" }
	l.poll("等信的钩子报错", func() bool { return l.count(failed) > 0 })
	for _, e := range l.log() {
		if failed(e) && (!strings.Contains(e.Stderr, "/wait/") || !strings.Contains(e.Stderr, "no space left")) {
			l.fail("等信的钩子写不进去，它自己的输出里没说是哪个文件、为什么：%q", e.Stderr)
		}
	}
	l.must("stop") // 钩子是有意让它失败的，收尾不走“一条钩子都没失败”那套核对
}

// 任务目录已经摆好以后才失败，再按 open 只会说“任务目录已存在”。话里要给出接下来敲的那一条，照着敲就接得上，走到交付。
func TestOpenThatFailedLateSaysFind(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(fullFw(t))
		l.writeSpec(l.dir + "/spec.json")
		l.blind(blind{"ctl", `/写/建.*/\.opening-[^/]*/spec\.json`, ``, 0, 0, 0}) // 准备目录里就失败的，没有那一件，不能叫人去找；再开一次就行
		code, out := l.ctl("open", l.dir+"/spec.json")
		if code != 1 || strings.Contains(out, "ctl find") {
			l.fail("准备目录里就写不进去，open 该退出 1、不提 find，实际退出 %d：%s", code, out)
		}
		if len(l.blinked()) == 0 {
			l.unset("准备目录里没碰上写不进去")
		}
		l.blind(blind{"ctl", `/写/建.*/tasks/T1/host\.json$`, ``, 0, 0, 0})
		code, out = l.ctl("open", l.dir+"/spec.json")
		if code == 0 || !strings.Contains(out, "host.json") {
			l.fail("没摆成：该开到一半写不进去，退出 %d：%s", code, out)
		}
		l.blind()
		l.r5Follows(out, "fw ctl find T1")
		l.merge(expect{})
	})
}
