package e2e

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 原则四：重来有总数，计时不看墙上的钟，知道的原因带到人眼前（第五轮评审 G-F28、G-F29、C-F06、C-F17）。

// r5Clock 换上墙上的钟能拨的那一版：往 r5-clock 里写多少毫秒，它看到的就差多少。真正过去的时间不变，和合盖、改系统时间一样。
func (l *lab) r5Clock() (jump func(by time.Duration)) {
	l.Helper()
	l.w4Use(w4Fw(l.T, "clock", "internal/task/task.go", "{ return time.Now().UnixMilli() }",
		"{\n\tvar by int64\n\tb, _ := os.ReadFile(os.Getenv(\"FW_HOME\") + \"/r5-clock\")\n\tfmt.Sscan(string(b), &by)\n\treturn time.Now().UnixMilli() + by\n}"))
	var total time.Duration
	return func(by time.Duration) {
		l.Helper()
		total += by
		path := l.home + "/r5-clock"
		l.write(path+".new", strconv.FormatInt(total.Milliseconds(), 10))
		l.ok(os.Rename(path+".new", path))
	}
}

// 敲门在路上、刚按了 Esc、要看下一眼，都在等一段时间。合盖睡一小时、把钟往回拨一小时，等的都还是那一段。
func TestWallClockJumpIsNotElapsedTime(t *testing.T) {
	t.Run("敲门在路上，睡了一小时", func(t *testing.T) {
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			jump := l.r5Clock()
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 60000, "hook": 60000}
			l.oneReturn()
			l.book("turn-hooks", rule{"when": "-", "times": 1}, rule{"when": "-", "times": 1, "before": "路上"}) // 敲到了，这一轮还没开始
			l.open()
			l.untilLog("敲门在路上", 1, holding("路上"))
			first := l.state().Gate.Letter
			jump(time.Hour)
			time.Sleep(1500 * time.Millisecond) // 够看二十几眼
			if now := l.state().Gate.Letter; now.ID != first.ID || now.Knock != first.Knock || now.Lost != 0 {
				l.fail("才过去一秒半，就当成没送到了：原来 %+v，现在 %+v", first, now)
			}
			l.release("路上")
			l.merge(expect{})
		})
	})
	t.Run("刚按了 Esc，睡了一小时", func(t *testing.T) {
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			jump := l.r5Clock()
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 4000, "lost": 60000, "hook": 5000}
			l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "esc", "code": "半截"}, rule{"when": "fix 意见1", "code": "乙"})
			l.book("review", rule{"when": "甲|", "open": []string{"意见1"}}, rule{"when": "半截|", "open": []string{"意见1"}})
			l.open()
			l.until("Esc 以后在等你说话", func(s status) bool {
				return s.Session == "grace" && l.count(func(e entry) bool { return e.Ev == "turn-end" && e.Do == "esc" }) == 1
			})
			jump(time.Hour)
			l.merge(expect{})
			var esc int64
			for _, e := range l.log() {
				switch {
				case e.Ev == "turn-end" && e.Do == "esc":
					esc = e.T
				case esc != 0 && (e.Ev == "knocked" || e.Ev == "job") && time.Duration(e.T-esc) < 3500*time.Millisecond:
					l.fail("Esc 以后真正才过了 %v 就接着办了（%s），没留够 4 秒", time.Duration(e.T-esc), e.Ev)
				}
			}
			if esc == 0 {
				l.fail("没摆成：没按过 Esc")
			}
		})
	})
	t.Run("钟往回拨了一小时", func(t *testing.T) {
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			jump := l.r5Clock()
			l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"}, rule{"when": "fix 意见1", "code": "乙"})
			l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
			l.open()
			l.untilLog("正干着", 1, holding("干着"))
			jump(-time.Hour)
			l.release("干着")
			l.merge(expect{})
		})
	})
}

// r5Steady 等现在这个裁判接过收件、记成已恢复，返回它是谁。
func (l *lab) r5Steady() (judge int) {
	l.Helper()
	l.poll("裁判接过了收件", func() bool {
		_, judge = l.runs()
		f := l.s3Failure()
		return judge != 0 && (f.At == 0 || f.Recovered != 0)
	})
	return judge
}

// 开发一直在干，事情一步没往前走，裁判隔一阵崩一次：每次都站稳了十几秒再崩，也只重来到第三次，停下来叫你。
// 你按找回，再给三次；事情往前走了，才算真的好了。
func TestCrashesWithoutProgressStop(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
		l.open()
		l.untilLog("正干着", 1, holding("干着"))
		crash := func(steady time.Duration) {
			for n := 1; n <= 3; n++ {
				judge := l.r5Steady()
				time.Sleep(steady)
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
		}
		crash(11 * time.Second) // 只等得过，等得久了也还是那句话：站稳过不算往前走
		s := l.state()
		if !s.NeedsYou || !strings.Contains(s.Line, "3") {
			l.fail("停下来了，现状里没说清要你管、崩了几次：%q", s.Line)
		}
		if code, out, _ := l.r4Timed("find"); code != 0 {
			l.fail("按找回，退出 %d：%s", code, out)
		}
		l.r5Steady()
		crash(0) // 找回给的是三次，不是不限，也不是一次
		if code, out, _ := l.r4Timed("find"); code != 0 {
			l.fail("再按找回，退出 %d：%s", code, out)
		}
		l.release("干着")
		l.merge(expect{})
	})
}

// 事情一直在往前走，每办完一封信崩一次：崩的次数再多，也不是原地打转，不停下来叫你。
func TestCrashesWithProgressKeepGoing(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		codes := []string{"甲", "乙", "丙", "丁", "戊"}
		turns := []rule{{"when": "start 1", "code": codes[0], "hold": "干0"}}
		var reviews []rule
		for n := 1; n < len(codes); n++ {
			turns = append(turns, rule{"when": "fix 意见" + strconv.Itoa(n), "code": codes[n], "hold": "干" + strconv.Itoa(n)})
			reviews = append(reviews, rule{"when": codes[n-1] + "|", "open": []string{"意见" + strconv.Itoa(n)}})
		}
		l.book("turn", turns...)
		l.book("review", reviews...)
		l.open()
		for n := range codes {
			l.untilLog("第几封信在办："+codes[n], 1, holding("干"+strconv.Itoa(n)))
			judge := l.r5Steady()
			l.kill(judge, born(judge))
			l.poll("重起了一个，没停下来叫人", func() bool {
				if f := l.s3Failure(); f.Held {
					l.fail("每次崩之间都办完了一封信，还是停了：%+v", f)
				}
				_, j := l.runs()
				return j != 0 && j != judge
			})
			l.release("干" + strconv.Itoa(n))
		}
		l.merge(expect{})
	})
}

// 停止没收干净（有一组收不动），再按找回还是收不动：说得出是哪一组，不能只说“父进程已正常退出”。
func TestFindAfterFailedStopSaysWhatIsLeft(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		unkillable := l.useStubborn()
		l.book("check", rule{"when": "", "hold": "查着"})
		l.open()
		l.untilLog("正查着", 1, holding("查着"))
		var g entry
		for _, e := range l.log() {
			if e.Ev == "job" {
				g = e
			}
		}
		unkillable("refused", g)
		code, out, _ := l.r4Timed("stop")
		if code == 0 || !strings.Contains(out, strconv.Itoa(g.Pgid)) {
			l.fail("没摆成：停止该说第 %d 组收不动，实际退出 %d：%s", g.Pgid, code, out)
		}
		l.poll("父子都退了", l.noRun)
		code, out, _ = l.r4Timed("find")
		if code == 0 || !strings.Contains(out, strconv.Itoa(g.Pgid)) {
			l.fail("找回还是收不动第 %d 组，退出 %d，说的是 %q", g.Pgid, code, out)
		}
		l.ok(os.Remove(l.home + "/unkillable"))
		l.poll("都退了", l.noRun)
		l.must("stop")
		l.poll("这一组收干净了", func() bool { return len(remains(g)) == 0 })
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// 父进程没了，旧裁判卡在一步上还没退，这时按找回：等满了期限，要说它最后答的是在做哪一步。
func TestFindSaysWhatTheOldJudgeIsDoing(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(r4OverlayFw(t, "s3-hang", "../../cmd/fw/judge.go", `	status.Enter("认领信箱")`,
			`	status.Enter("认领信箱"); for { if _, e := os.Stat(task.Home + "/s3-hang"); e != nil { break }; time.Sleep(20 * time.Millisecond) }`))
		l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 700, "hook": 5000, "run": 1500}
		l.r4Idle()
		l.write(l.home+"/s3-hang", "")
		parent, old := l.runs()
		l.s3KillJudge()
		var judge int
		l.poll("重起的裁判卡在认领信箱", func() bool {
			_, judge = l.runs()
			return judge != 0 && judge != old && strings.Contains(read(l.home+"/tasks/"+l.task+"/judge.json"), "认领信箱")
		})
		l.kill(parent, born(parent))
		code, out, _ := l.r4Timed("find")
		if born(judge) == 0 {
			l.fail("没摆成：旧裁判已经没了")
		}
		if code == 0 || !strings.Contains(out, "认领信箱") {
			l.fail("旧裁判卡着，找回退出 %d，说的是 %q：该说它最后答的是在做哪一步", code, out)
		}
		l.ok(os.Remove(l.home + "/s3-hang"))
		l.poll("旧裁判自己走了", func() bool { return born(judge) == 0 })
		l.must("find")
		l.until("裁判回来了", func(s status) bool { return !slices.Contains(s.Held, "run") })
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}
