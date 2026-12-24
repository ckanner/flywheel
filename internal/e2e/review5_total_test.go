package e2e

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 原则四续：重来有总数（客户端那一侧、往前走的凭据）、裁判不在的时候钟跳了、写不进去的原因和重试。

// r5Client 等一个活过了启动期的开发客户端，号要和 old 不一样。
func (l *lab) r5Client(old entry) (c entry) {
	l.Helper()
	l.poll("客户端开着，也活过了启动期", func() bool {
		c = l.client("dev")
		return c.Pid != 0 && c.Pid != old.Pid && time.Since(time.Unix(0, c.Born)) > 3500*time.Millisecond
	})
	return c
}

// 停在交付页等人的时候，客户端每次都好好活过了启动期再没了。事情没往前走，自己重开也有个总数：
// 默认五次，再没了就停下来叫人，说清几次、看哪个文件。你按继续，再给五次；按继续以前一格都不再开。
func TestClientReopensHaveATotal(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		var c entry
		round := func(what string) {
			for n := 0; n <= 5; n++ { // 开着的这一个，加上自己重开的五个
				if s := l.state(); len(s.Held) > 0 {
					l.fail("%s：才重开了 %d 次就停了：%v %s", what, n, s.Held, s.Line)
				}
				c = l.r5Client(c)
				l.kill(c.Pid, c.Born)
			}
			var s status
			for end := time.Now().Add(8 * time.Second); ; time.Sleep(50 * time.Millisecond) {
				if s = l.state(); slices.Contains(s.Held, "startup") {
					break
				}
				if now := l.client("dev"); now.Pid != 0 && now.Pid != c.Pid || time.Now().After(end) {
					l.fail("%s：事情没往前走，自己重开五次还不停：停着 %v，%q", what, s.Held, s.Line)
				}
			}
			if !s.NeedsYou || !strings.Contains(s.Line, "5") || !strings.Contains(s.Line, "没往前走") {
				l.fail("%s：停下来了，现状里没说清重开了几次、为什么停：%q", what, s.Line)
			}
			opens := l.count(ev("open"))
			time.Sleep(2500 * time.Millisecond)
			if n := l.count(ev("open")); n != opens {
				l.fail("%s：停着等你，又自己开了 %d 格", what, n-opens)
			}
		}
		round("头一回")
		l.must("resume")
		round("按了继续以后")
		l.must("resume")
		l.r5Client(c)
		l.merge(expect{})
	})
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

// 裁判崩了三次，中间客户端换过人、检查重跑过、门也重敲过。这些都不是往前走，第三次照样停。
func TestRestartsAreNotProgress(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"})
		l.book("check", rule{"when": "", "hold": "查着"})
		l.open()
		l.untilLog("正查着", 1, holding("查着"))
		var c entry
		for n := 1; n <= 3; n++ {
			c = l.r5Client(c)
			l.kill(c.Pid, c.Born) // 裁判会重开一格，记 launch、healthy
			l.r5Client(c)
			judge := l.r5Steady()
			l.kill(judge, born(judge))
			if n < 3 {
				l.poll("重起了一个", func() bool { _, j := l.runs(); return j != 0 && j != judge })
				continue
			}
			for end := time.Now().Add(5 * time.Second); !l.s3Failure().Held; time.Sleep(20 * time.Millisecond) {
				if _, j := l.runs(); j != 0 && j != judge || time.Now().After(end) {
					l.fail("一步没往前走，崩了 %d 次还在自己重来：%+v", n, l.s3Failure())
				}
			}
		}
		if code, out, _ := l.r4Timed("find"); code != 0 {
			l.fail("按找回，退出 %d：%s", code, out)
		}
		l.release("查着")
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
		select {}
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
		crash := func() (judge int) {
			judge = l.r5Steady()
			l.kill(judge, born(judge))
			return judge
		}
		back := func(what string, old int) {
			l.poll(what, func() bool {
				if f := l.s3Failure(); f.Held {
					l.fail("%s：停了：%+v", what, f)
				}
				_, j := l.runs()
				return j != 0 && j != old
			})
		}
		back("崩第一次", crash())
		back("崩第二次", crash())
		judge := l.r5Steady()
		l.write(l.home+"/r5-die", `"kind":"check.result"`)
		l.release("查着")
		l.poll("记下检查过了就死", func() bool { return born(judge) == 0 })
		back("往前走以后的头一次", judge)
		l.untilLog("正评审", 1, holding("审着"))
		back("往前走以后的第二次", crash())
		judge = crash()
		for end := time.Now().Add(5 * time.Second); !l.s3Failure().Held; time.Sleep(20 * time.Millisecond) {
			if _, j := l.runs(); j != 0 && j != judge || time.Now().After(end) {
				l.fail("往前走以后又原地崩了三次，还在自己重来：%+v", l.s3Failure())
			}
		}
		var all struct{ Total int }
		if json.Unmarshal([]byte(read(l.taskDir()+"/failure.json")), &all); all.Total != 5 {
			l.fail("从头到尾崩了 5 次，failure.json 里的 Total 是 %d：%s", all.Total, read(l.taskDir()+"/failure.json"))
		}
		if s := l.state(); !strings.Contains(s.Line, "5") {
			l.fail("停下来了，现状里没说一共崩过 5 次：%q", s.Line)
		}
		l.must("find")
		l.release("审着")
		l.merge(expect{})
	})
}

// 裁判不在的那一会儿钟跳了一小时：敲门在路上的，回来重新等满一整段，不当场判没送到；Esc 以后的宽限也重新等满。
func TestClockJumpWhileJudgeAway(t *testing.T) {
	away := func(l *lab, jump func(time.Duration)) {
		judge := l.r5Steady()
		l.kill(judge, born(judge))
		jump(time.Hour)
		l.poll("重起了一个", func() bool { _, j := l.runs(); return j != 0 && j != judge })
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
			l.r5Steady()
			time.Sleep(1500 * time.Millisecond)
			if now := l.state().Gate.Letter; now.ID != first.ID || now.Knock != first.Knock || now.Lost != 0 {
				l.fail("裁判回来，才过去两三秒就当成没送到了：原来 %+v，现在 %+v", first, now)
			}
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
			away(l, jump)
			back := time.Now().UnixNano()
			l.merge(expect{})
			for _, e := range l.log() {
				if e.T > back && (e.Ev == "knocked" || e.Ev == "job") {
					if gap := time.Duration(e.T - back); gap < 3500*time.Millisecond {
						l.fail("裁判回来才 %v 就接着办了（%s），没重新留够 4 秒", gap, e.Ev)
					}
					break
				}
			}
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
						if now, ok := l.tryState(); ok {
							if s = now; s.NeedsYou {
								break
							}
						}
						if time.Now().After(end) {
							l.fail("一直写不进去，四十秒还没停下来叫人：%q", s.Line)
						}
					}
					if len(l.blinked()) == 0 {
						l.fail("没摆成：一次都没碰上写不进去")
					}
					if !strings.Contains(s.Line, c.says) || !strings.Contains(s.Line, "no space left") {
						l.fail("停下来叫人，说的是 %q：该说得出哪个文件（%s）、为什么（no space left）", s.Line, c.says)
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
			s := l.until("停下来等人", func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, "mailbox") })
			if n := looks(l.blinked()); n != 3 {
				l.fail("该隔着至少一秒试三次再停，实际试了 %d 次", n)
			}
			if !strings.Contains(s.Line, "mailbox.json") || !strings.Contains(s.Line, "no space left") {
				l.fail("停下来了，没说清哪个文件、为什么：%q", s.Line)
			}
			l.blind()
			l.must("resume")
			l.merge(expect{})
		})
	}
}

// 检查已经跑完，“跑完了”这一笔一次写不进去：在自己的期限里再写，不白跑一遍，也不算检查没跑成。
func TestFinishedCheckIsWrittenAgain(t *testing.T) {
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			l := fullLab(t, door, blind{"job", `/写/建.*/jobs/`, `finishCommand`, 0, 1, 0})
			l.open()
			l.untilWait("deliver")
			if n := len(l.blinked()); n != 1 {
				l.fail("没摆成：该写不进去 1 次，实际 %d 次", n)
			}
			if all := l.quiet(); len(all) > 0 {
				l.fail("再写一次就写进去了，不该有这些波折：\n%s", strings.Join(all, "\n"))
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
			judge := 0
			for n := 1; n <= 3; n++ {
				l.poll(fmt.Sprintf("第 %d 个裁判接过了收件", n), func() bool {
					_, j := l.runs()
					now := judgeOf(l)
					if j == 0 || j == judge || now.Recovered == 0 {
						return false
					}
					judge = j
					return true
				})
				l.kill(judge, born(judge))
			}
			time.Sleep(4 * time.Second)
			if _, j := l.runs(); j != 0 {
				l.fail("没摆成：崩了三次，裁判又起来了")
			}
			if len(l.blinked()) == 0 {
				l.fail("没摆成：failure.json 没碰上写不进去")
			}
			if s := l.state(); !s.NeedsYou || !strings.Contains(s.Line, "3") || !strings.Contains(s.Line, "failure.json") {
				l.fail("停下不再重起了，现状却是 needs_you=%v，%q", s.NeedsYou, s.Line)
			}
			l.blind()
			l.must("find")
			l.release("干着")
			l.merge(expect{})
		})
	}
}

func judgeOf(l *lab) (j struct{ Recovered int64 }) {
	json.Unmarshal([]byte(read(l.taskDir()+"/judge.json")), &j)
	return
}

// 守护记“已经起稳”一次写不进去：客户端好好活过了启动期，以后没了不算一起来就退。
func TestSteadyClientIsNotEarlyWhenItsRecordFailed(t *testing.T) {
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			l := fullLab(t, door, blind{"guard", `/写/建.*/seats/`, ``, 0, 1, 0})
			l.oneReturn()
			l.open()
			l.untilWait("deliver")
			c := l.client("dev")
			l.poll("没摆成：起稳那一笔一直没去写", func() bool { return len(l.blinked()) == 1 })
			l.poll("好好活过了启动期", func() bool { return time.Since(time.Unix(0, c.Born)) > 6*time.Second })
			l.kill(c.Pid, c.Born)
			l.r5Client(c)
			if n := l.s5Events("early.exit"); n != 0 {
				l.fail("活了六秒的客户端被算成一起来就退 %d 次", n)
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
		l.blind(blind{"ctl", `/写/建.*/tasks/T1/host\.json$`, ``, 0, 0, 0})
		l.writeSpec(l.dir + "/spec.json")
		code, out := l.ctl("open", l.dir+"/spec.json")
		if code == 0 || !strings.Contains(out, "host.json") {
			l.fail("没摆成：该开到一半写不进去，退出 %d：%s", code, out)
		}
		l.blind()
		l.r5Follows(out, "fw ctl find T1")
		l.merge(expect{})
	})
}
