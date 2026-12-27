package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
)

// 原则四：重来有总数，计时不看墙上的钟，知道的原因带到人眼前（第五轮评审 G-F28、G-F29、C-F06、C-F17）。

// r5Glances 是“列目录、打开文件都记一笔”的两处改法，和 blindFw 里的一样：看得出一个进程又看了几眼，也能让某一眼读不了。
func r5Glances() (all []edit) {
	for _, head := range []string{"func ReadDir(path string) ([]os.DirEntry, error) {", "func OpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {"} {
		all = append(all, edit{"../task/dir.go", head, head + " if err := Reading(path); err != nil { return nil, err };"})
	}
	return
}

// r5Looked 等这种进程又列了 n 遍收件夹。要看“它没有再动手”，等的是它有过机会，不是墙上过了几秒。
// 裁判一遍不到二十毫秒，每五十毫秒往下看一眼：六十遍够它看上十几眼。场地要用带 r5Glances 的那几版程序。
func (l *lab) r5Looked(role string, n int) {
	l.Helper()
	was := len(l.glances(role, `/in$`))
	l.blind(watch(role, `/in$`))
	l.poll(fmt.Sprintf("%s 又看了 %d 遍收件夹", role, n), func() bool { return len(l.glances(role, `/in$`)) >= was+n })
	l.blind()
}

// r5Times 是话里说了是 n 次。“第 3 次”“3 次”“三次”都算；路径、编号里恰好有个 3 不算（临时目录的路径里几乎总有）。
func r5Times(said string, n int) bool {
	return regexp.MustCompile(fmt.Sprintf(`(^|[^0-9.])%d ?(次|回|遍)|%s(次|回|遍)`, n, []string{"零", "一", "[两二]", "三", "四", "五", "六"}[n])).MatchString(said)
}

// r5Go 照现状里写的命令原样敲，里面要有 want 这一条。
func (l *lab) r5Go(want string) {
	l.Helper()
	_, said := l.ctl("state")
	if typed := l.r5Follow(said); !slices.Contains(typed, want) {
		l.fail("停下来叫人，现状里该写着敲 %q，叫人敲的是 %q：%s", want, typed, said)
	}
}

// r5Parked 等父进程不再重起、停下来叫你：现状说得出连着崩了三次、最后一次是被杀的。judge 是刚杀掉的那一个，又起来一个就不对。
func (l *lab) r5Parked(judge int, what string) (s status) {
	l.Helper()
	for end := time.Now().Add(40 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		if _, j := l.runs(); j != 0 && j != judge {
			l.fail("%s，该停下来叫你，又重起了一个：%+v", what, l.s3Failure())
		}
		if now, ok := l.tryState(); ok {
			if s = now; s.NeedsYou && r5Times(s.Line, 3) && strings.Contains(s.Line, "kill") {
				return s
			}
		}
		if time.Now().After(end) {
			l.fail("%s，该停下来叫你、说清连着崩了 3 次、最后一次是怎么没的，现状却是 needs_you=%v，%q", what, s.NeedsYou, s.Line)
		}
	}
}

// r5Back 等父进程又起了一个裁判，中间不许停下来。
func (l *lab) r5Back(judge int, what string) {
	l.Helper()
	l.poll("又起了一个裁判", func() bool {
		if f := l.s3Failure(); f.Held {
			l.fail("%s，不该停：%s", what, read(l.taskDir()+"/failure.json"))
		}
		_, j := l.runs()
		return j != 0 && j != judge
	})
}

// r5Crash 等裁判站稳了强杀，返回杀的是谁。
func (l *lab) r5Crash() (judge int) {
	l.Helper()
	judge = l.r5Steady()
	l.kill(judge, born(judge))
	return judge
}

// r5Clock 换上墙上的钟能拨的那一版：往 r5-clock 里写多少毫秒，它看到的就差多少。真正过去的时间不变，和合盖、改系统时间一样。
func (l *lab) r5Clock() (jump func(by time.Duration)) {
	l.Helper()
	l.r4Use(overlayFw(l.T, "clock", append(r5Glances(), edit{"../task/task.go", "{ return time.Now().UnixMilli() }",
		"{\n\tvar by int64\n\tb, _ := os.ReadFile(os.Getenv(\"FW_HOME\") + \"/r5-clock\")\n\tfmt.Sscan(string(b), &by)\n\treturn time.Now().UnixMilli() + by\n}"})))
	var total time.Duration
	return func(by time.Duration) {
		l.Helper()
		total += by
		path := l.home + "/r5-clock"
		l.write(path+".new", strconv.FormatInt(total.Milliseconds(), 10))
		l.ok(os.Rename(path+".new", path))
	}
}

// r5Stays 看着在路上的那一次敲门：裁判又看了好多眼，还是那一封、那一次，没当成丢了。
func (l *lab) r5Stays(first *gate.Letter, what string) {
	l.Helper()
	l.r5Looked("judge", 100)
	if now := l.state().Gate.Letter; now.ID != first.ID || now.Knock != first.Knock || now.Lost != 0 {
		l.fail("%s，就当成没送到了：原来 %+v，现在 %+v", what, first, now)
	}
}

// 两个时钟场景都观察同一个宽限期。保留一条能自动交付的对照，
// Codex 再发一次开始，覆盖同轮第二条输入必须确认的分支。
func (l *lab) r5MissingStop() []string {
	if l.door == "codex" {
		return []string{"dup-start", "drop-stop"}
	}
	return []string{"drop-stop"}
}

// r5NoStop 停下的钩子没来：有第二次开始的 Codex 摆交付页以前问你一次，你看过、按继续（docs/files.md“最后一道关”，Test06Hooks 里也是这样）。
// Claude 不用问，多问了，后面就等不到交付页。
func (l *lab) r5NoStop() {
	l.Helper()
	if l.door == "codex" {
		l.until("停下来请你看一眼开发那一格", func(s status) bool { return slices.Equal(s.Held, []string{"hook"}) && s.wait() == "" })
		l.do("resume")
	}
}

// r5Waited 是从 since（真的时间，纳秒）到头一件 after 之后的事，至少隔了 least。只有下限：机器再慢也不会冤枉它。
func (l *lab) r5Waited(since int64, least time.Duration, what string) {
	l.Helper()
	for _, e := range l.log() {
		if e.T > since && (e.Ev == "knocked" || e.Ev == "job") {
			if gap := time.Duration(e.T - since); gap < least {
				l.fail("%s，真正才过了 %v 就接着办了（%s），没留够 %v", what, gap, e.Ev, least)
			}
			return
		}
	}
	l.unset("%s以后，没再敲过门、也没再起过检查", what)
}

// 敲门在路上、开格带的那封信在路上、刚按了 Esc、停下的钩子没来、要看下一眼，都在等一段时间。
// 合盖睡一小时、把钟往回拨一小时，等的都还是那一段。
func TestWallClockJumpIsNotElapsedTime(t *testing.T) {
	t.Run("敲门在路上，睡了一小时", func(t *testing.T) {
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			jump := l.r5Clock()
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 60000, "hook": 60000}
			l.oneReturn()
			l.book("turn-hooks", rule{"when": "-", "times": 1}, rule{"when": "-", "times": 1, "before": "路上"}) // 敲到了，这一轮还没开始
			l.open()
			l.untilLog("敲门在路上", 1, holding("路上"))
			l.r5Looked("judge", 30) // codex 的敲门是另起的一个进程，客户端收到时它可能还没收完：等裁判记下“送出去了”，不然钟是在记下以前跳的
			first := l.state().Gate.Letter
			jump(time.Hour)
			l.r5Stays(first, "只是钟跳了")
			l.release("路上")
			l.merge(expect{})
		})
	})
	t.Run("客户端起得慢，睡了一小时", func(t *testing.T) { // 开格以后等它的第一个钩子，用的是另一段期限（ms.hook）；等到了才改数 ms.lost
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			jump := l.r5Clock()
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 700, "hook": 60000}
			slow, dev := l.dir+"/r5-slow", l.spec["dev"].(map[string]any)
			dev["command"] = append([]string{"/bin/sh", "-c", `: > "$0"; while test -e "$0"; do sleep 0.05; done; exec "$@"`, slow}, dev["command"].([]string)...)
			l.open()
			l.poll("客户端还没起完", func() bool { _, e := os.Stat(slow); return e == nil })
			first := l.state().Gate.Letter
			jump(time.Hour)
			l.r5Stays(first, "客户端还没起完，只是钟跳了")
			l.ok(os.Remove(slow))
			l.merge(expect{})
		})
	})
	t.Run("停下的钩子没来，睡了一小时", func(t *testing.T) {
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			jump := l.r5Clock()
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 4000, "lost": 60000, "hook": 5000}
			l.book("turn", rule{"when": "start 1", "code": "甲"})
			l.book("turn-hooks", rule{"when": "-", "times": 1, "hooks": l.r5MissingStop()})
			l.open()
			l.until("记录里写了结束，在等停下的钩子", func(s status) bool { return s.Session == "grace" && l.count(ev("turn-end")) == 1 })
			jump(time.Hour)
			l.r5NoStop()
			l.merge(expect{})
			l.r5Waited(l.find1(ev("did")).T, 4*time.Second, "这一轮结束、停下的钩子没来")
		})
	})
	t.Run("刚按了 Esc，睡了一小时", func(t *testing.T) {
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			jump := l.r5Clock()
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 8000, "lost": 60000, "hook": 5000}
			l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "esc", "code": "半截"}, rule{"when": "fix 意见1", "code": "乙"})
			l.book("review", rule{"when": "甲|", "open": []string{"意见1"}}, rule{"when": "半截|", "open": []string{"意见1"}})
			l.open()
			l.until("Esc 以后在等你说话", func(s status) bool {
				return s.Session == "grace" && l.count(func(e entry) bool { return e.Ev == "turn-end" && e.Do == "esc" }) == 1
			})
			ends := l.count(ev("turn-end"))
			l.say(rule{"text": "等一下，我想想"}) // 接着聊的这一轮好好停下了，剩下的只有 Esc 那一段
			l.until("聊完了，还在等你说话", func(s status) bool { return s.Session == "grace" && l.count(ev("turn-end")) > ends })
			jump(time.Hour)
			l.merge(expect{})
			// 从按 Esc 以前、写下半截代码那一刻算：一定不晚于飞轮开始等，所以八秒整，不留余地
			l.r5Waited(l.find1(func(e entry) bool { return e.Ev == "edit" && e.Code == "半截" }).T, 8*time.Second, "按了 Esc")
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
	t.Run("敲门真丢了，钟往回拨了一小时", func(t *testing.T) { // 过了 ms.lost 就重敲，不多等那一小时。只有 codex 会重敲
		t.Run("codex", func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "codex", "none")
			jump := l.r5Clock()
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 4000, "hook": 5000}
			l.oneReturn()
			l.book("knock", rule{"when": "-", "times": 1, "do": "lose"})
			l.open()
			l.untilLog("敲过了，丢了", 1, ev("knocked"))
			l.r5Looked("judge", 30)
			jump(-time.Hour)
			if n := l.count(ev("knocked")); n != 1 {
				l.unset("钟还没拨，已经重敲过了")
			}
			l.merge(expect{})
		})
	})
}

// 裁判有一眼读不了你按的命令，说好隔一秒再看。这一秒里钟往回拨了一小时：还是隔一秒，不能等上一小时。
func TestClockJumpWhileRetrying(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		jump := l.r5Clock()
		l.book("check", rule{"when": "", "hold": "查着"})
		l.open()
		l.untilLog("正查着", 1, holding("查着"))
		l.r5Steady()
		l.blind(blind{"judge", `/in/[^/]+\.json$`, ``, 0, 0, 0})
		type answer struct {
			code int
			out  string
		}
		done := make(chan answer, 1)
		go func() { code, out := l.ctl("pause"); done <- answer{code, out} }()
		l.poll("裁判说有一眼读不了这条暂停", func() bool {
			_, said := l.ctl("state")
			return strings.Contains(said, "/in/") && strings.Contains(said, "input/output error")
		})
		jump(-time.Hour)
		l.blind()
		if a := <-done; a.code != 0 {
			l.fail("只是一眼读不了、钟又往回拨了，暂停退出 %d：%s", a.code, a.out)
		}
		l.must("resume")
		l.release("查着")
		l.merge(expect{})
	})
}

// r5Steady 等现在这个裁判接过收件、站稳了，返回它是谁。
func (l *lab) r5Steady() (judge int) {
	l.Helper()
	l.poll("裁判接过了收件", func() bool {
		var now struct {
			Pid       int
			Recovered int64
		}
		json.Unmarshal([]byte(read(l.taskDir()+"/judge.json")), &now)
		_, judge = l.runs()
		return judge != 0 && now.Pid == judge && now.Recovered != 0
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
				l.r5Steady()
				time.Sleep(steady) // 睡的是“站稳得够久”这个场面本身，久一点也一样
				if judge := l.r5Crash(); n < 3 {
					l.r5Back(judge, fmt.Sprintf("才连着崩了 %d 次", n))
				} else {
					l.r5Parked(judge, "一步没往前走，连着崩了三次")
				}
			}
		}
		crash(11 * time.Second)
		l.r5Go("fw ctl find T1")
		crash(0) // 找回给的是三次，不是不限，也不是一次
		if n := l.state().Failure.Total; n != 6 {
			l.fail("从头到尾崩了 6 次，中间按过一次找回，现状里的 Total 是 %d", n)
		}
		l.r5Go("fw ctl find T1")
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
			l.r5Back(l.r5Crash(), "每次崩之间都办完了一封信")
			l.release("干" + strconv.Itoa(n))
		}
		l.merge(expect{})
	})
}

// 连着崩的三次停在不同的地方：被强杀的、自己在轮询时报错的。换了一步不算往前走，照样第三次停。
func TestCrashesAtDifferentStepsStop(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.planned = "panic: 故意崩一次 "
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
		l.open()
		l.untilLog("正干着", 1, holding("干着"))
		first := l.r5Crash()
		l.r5Back(first, "才崩了一次")
		judge := l.r5Steady()
		l.write(l.home+"/kill.json", `{"role": "judge", "do": "panic", "n": 1}`) // 下一个落点，在哪一步都行
		l.say(rule{"text": "催一下"})                                               // 它手上没事也要写点什么
		l.ctl("pause")                                                           // 答复这一下一定要写盘
		l.poll("它自己崩了", func() bool { return born(judge) == 0 })
		l.ok(os.Remove(l.home + "/kill.json"))
		if f := l.s3Failure(); f.Reason != "" && !strings.Contains(f.Reason, "故意崩一次") && f.Recovered == 0 {
			l.unset("第二次不是它自己报错退的：%+v", f)
		}
		l.r5Back(judge, "才崩了两次")
		l.r5Parked(l.r5Crash(), "一步没往前走，连着崩了三次")
		l.r5Go("fw ctl find T1")
		l.ctl("resume") // 上面按过暂停
		l.release("干着")
		l.merge(expect{})
	})
}

// 每一种往前走都单独算数：连着崩了两次，这一样往前走了，再崩一次不停。收下检查的结果那一样见 TestProgressSurvivesTheCrashRightAfterIt。
// 进到下一段、摆出交付页，都是紧跟着收下评审来的，分不开：让裁判刚记下评审就死，那是第一次；接着的两次在它们之后，只有它们自己也算，才不到三次。
func TestEachKindOfProgressCounts(t *testing.T) {
	t.Parallel()
	dispute := func(l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "dispute", "issue": "意见1"}, rule{"when": "意见1", "code": "乙"})
		l.book("review", rule{"when": "甲|", "times": 1, "open": []string{"意见1"}}, rule{"when": "", "open": nil})
	}
	hold := func(name string) func(l *lab) {
		return func(l *lab) { l.untilLog("停在 "+name, 1, holding(name)) }
	}
	free := func(name string) func(l *lab) { return func(l *lab) { l.release(name) } }
	for i, c := range []struct {
		name          string
		book          func(l *lab)
		at, move, to  func(l *lab)
		die           bool // 刚记下评审就死
		more, dropped []string
		sessions      int
	}{
		{"一封信办完了", func(l *lab) {
			l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
			l.book("check", rule{"when": "", "hold": "查着"})
		}, hold("干着"), free("干着"), hold("查着"), false, []string{"查着"}, nil, 1},
		{"收下评审", func(l *lab) {
			l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙", "hold": "改着"})
			l.book("review", rule{"when": "甲|", "hold": "审着", "open": []string{"意见1"}})
		}, hold("审着"), free("审着"), hold("改着"), false, []string{"改着"}, nil, 1},
		{"收下核对", func(l *lab) {
			dispute(l)
			l.book("verify", rule{"when": "", "hold": "核着", "proof": "成立"})
			l.book("appeal", rule{"when": "", "hold": "问着", "kept": false})
		}, hold("核着"), free("核着"), hold("问着"), false, []string{"问着"}, []string{"意见1"}, 1},
		{"裁定了申诉", func(l *lab) {
			dispute(l)
			l.book("appeal", rule{"when": "", "hold": "问着", "kept": false})
			l.book("check", rule{"when": "", "times": 1}, rule{"when": "", "hold": "再查"}) // 撤回以后同一份代码再查一遍：重查不算
		}, hold("问着"), free("问着"), hold("再查"), false, []string{"再查"}, []string{"意见1"}, 1},
		{"进到下一段", func(l *lab) {
			l.spec["segments"] = 2
			l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "start 2", "code": "乙", "hold": "干二"})
			l.book("review", rule{"when": "甲|", "hold": "审着"})
		}, hold("审着"), free("审着"), hold("干二"), true, []string{"干二"}, nil, 2},
		{"交付页头一回摆出来", func(l *lab) {
			l.book("turn", rule{"when": "start 1", "code": "甲"})
			l.book("review", rule{"when": "", "hold": "审着"})
		}, hold("审着"), free("审着"), func(l *lab) { l.untilWait("deliver") }, true, nil, nil, 1},
		{"收下你的一个决定", func(l *lab) {
			l.book("turn", rule{"when": "start 1", "times": 1, "do": "question"}, rule{"when": "answer", "code": "甲", "hold": "干着"})
		}, func(l *lab) { l.untilWait("question") }, func(l *lab) { l.do("answer", strconv.Itoa(l.untilWait("question")), "1") }, hold("干着"), false, []string{"干着"}, nil, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, []string{"claude", "codex"}[i%2], "none")
			l.r4Use(dieFw(t))
			c.book(l)
			l.open()
			c.at(l)
			if c.die {
				judge := l.r5Steady()
				l.write(l.home+"/r5-die", `"kind":"review.result"`)
				c.move(l)
				l.poll("记下评审就死", func() bool { return born(judge) == 0 })
				l.r5Back(judge, "才崩了一次")
				c.to(l)
				l.r5Back(l.r5Crash(), c.name+"以后才崩了一次")
			} else {
				l.r5Back(l.r5Crash(), "才崩了一次")
				l.r5Back(l.r5Crash(), "才崩了两次")
				l.r5Steady()
				c.move(l)
				c.to(l)
			}
			l.r5Back(l.r5Crash(), "没算“"+c.name+"”往前走：从它以后数，还不到三次")
			for _, name := range c.more {
				l.release(name)
			}
			l.merge(expect{dropped: c.dropped, sessions: c.sessions})
		})
	}
}

// 崩了两次，还没到停的时候：你自己按 find、resume，从头数，再给三次；会话里的钩子把飞轮叫醒，不是你按的，接着数。
func TestOnlyYouStartTheCountOver(t *testing.T) {
	for _, how := range []string{"find", "resume", "钩子叫醒"} {
		t.Run(how, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "甲"})
				l.book("check", rule{"when": "", "hold": "查着"})
				l.open()
				l.untilLog("正查着", 1, holding("查着"))
				l.r5Back(l.r5Crash(), "才崩了一次")
				l.r5Back(l.r5Crash(), "才崩了两次")
				l.r5Steady()
				if how == "钩子叫醒" {
					l.killBoth()
					l.poll("父子都没了", l.noRun)
					l.say(rule{"text": "在吗"})
					l.poll("钩子把它叫起来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
				} else {
					l.must(how)
					l.r5Back(l.r5Crash(), "你按过 "+how+"，才崩了一次")
					l.r5Back(l.r5Crash(), "你按过 "+how+"，才崩了两次")
				}
				l.r5Parked(l.r5Crash(), "你按过以后连着崩了三次，或者根本没按过、钩子叫醒前后一共三次")
				l.r5Go("fw ctl find T1")
				l.release("查着")
				l.merge(expect{})
			})
		})
	}
}

// muteFw 是办完 find、resume、正要答复就没了的那一版裁判：r5-mute 在，每回都死，死一回往 r5-died 里记一行。
// 平常的 find 没人等它的答复，死在记下了、还没撤掉原件的时候，是同一个空档。
func muteFw(t *testing.T) string {
	t.Helper()
	const reply, remove = "	Save(ReplyPath(request), result)\n", "	Point(\"remove\")\n"
	die := func(request string) string {
		return `	if _, e := os.Stat(Home + "/r5-mute"); e == nil && Role == "judge" && filepath.Base(filepath.Dir(` + request + `)) == "in" {
		if b, _ := os.ReadFile(` + request + `); bytes.Contains(b, []byte("\"find\"")) || bytes.Contains(b, []byte("\"resume\"")) {
			f, _ := os.OpenFile(Home+"/r5-died", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			fmt.Fprintln(f, os.Getpid())
			f.Close()
			p, _ := os.FindProcess(os.Getpid())
			p.Kill()
			for { time.Sleep(time.Hour) }
		}
	}
`
	}
	return overlayFw(t, "mute", append(r5Glances(), edit{"../task/task.go", reply, die("request") + reply}, edit{"../task/task.go", remove, die("path") + remove}))
}

// 裁判每回办你按的这一条，还没答复就死，重起又把同一条认一遍。同一条只重新数一次：连着三次照样停，停下以后也不拿它再放开一回。
// 停着的时候再按一条新的，是另一次，再给三次。
func TestOneRequestStartsTheCountOverOnce(t *testing.T) {
	for how, door := range map[string]string{"find": "claude", "resume": "codex"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, door, "none")
			l.r4Use(muteFw(t))
			l.book("turn", rule{"when": "start 1", "code": "甲"})
			l.book("check", rule{"when": "", "hold": "查着"})
			l.open()
			l.untilLog("正查着", 1, holding("查着"))
			l.r5Steady()
			l.write(l.home+"/r5-mute", "")
			died := func() int { return strings.Count(read(l.home+"/r5-died"), "\n") }
			for n, what := range []string{"没停的时候按了一条 " + how, "停下以后又按了一条新的 " + how} {
				left := make(chan int, 1)
				go func() { code, _ := l.ctl(how); left <- code; close(left) }()
				want := 3 * (n + 1)
				var pressed time.Time // 平常的 find 只投不等，退出 0 以后裁判才去办
				l.poll(what+"，连着死三次停下来叫你", func() bool {
					select {
					case code, first := <-left:
						if first && code == 0 {
							pressed = time.Now()
						}
					default:
					}
					if !pressed.IsZero() && time.Since(pressed) > 10*time.Second && died() == 3*n {
						l.unset("%s，退出 0 过了十秒，裁判还没从收件夹里办过它，死不到答复以前", what)
					}
					if now := died(); now > want {
						l.fail("%s，裁判还没答复就死，重来了不止三次（一共死了 %d 次）：同一条又清了一遍", what, now)
					}
					s, ok := l.tryState()
					return ok && died() == want && s.NeedsYou && r5Times(s.Line, 3)
				})
				for range left {
				}
				l.r5Looked("run", 30)
				if now := died(); now != want {
					l.fail("%s，停下以后没人再按，又重起了（一共死了 %d 次）", what, now)
				}
			}
			l.ok(os.Remove(l.home + "/r5-mute"))
			l.r5Go("fw ctl find T1")
			l.release("查着")
			l.merge(expect{})
		})
	}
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
		if code == 0 || !regexp.MustCompile(fmt.Sprintf(`\b%d\b`, g.Pgid)).MatchString(out) || !strings.Contains(out, "operation not permitted") {
			l.fail("找回还是收不动第 %d 组，该说得出是哪一组、为什么（operation not permitted），退出 %d，说的是 %q", g.Pgid, code, out)
		}
		l.ok(os.Remove(l.home + "/unkillable"))
		l.poll("都退了", l.noRun)
		l.must("stop")
		l.poll("这一组收干净了", func() bool { return len(remains(g)) == 0 })
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// 停止办到一半裁判崩了，答复又写不出去：父进程留着等人。现状要一直说为什么没停成，不许问过父进程以后换成别的旧话。
func TestFailedStopStaysSaidWhileTheParentWaits(t *testing.T) {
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
		out := l.taskDir() + "/out"
		l.ok(os.Chmod(out, 0o500))
		l.Cleanup(func() { os.Chmod(out, 0o700) })
		left := make(chan int, 1)
		go func() { code, _ := l.ctl("stop"); left <- code }()
		l.poll("停止收下了，正在收", func() bool { return l.s5Events("ctl.stop") > 0 })
		var alone time.Time // 父进程自己待着多久了
		l.poll("裁判一收就崩，父进程不再起，留着等", func() bool {
			p, j := l.runs()
			if j != 0 {
				l.kill(j, born(j))
			}
			if p == 0 || j != 0 || l.stopFailed().At == 0 {
				alone = time.Time{}
			} else if alone.IsZero() {
				alone = time.Now()
			}
			return !alone.IsZero() && time.Since(alone) > time.Second
		})
		if code := <-left; code == 0 {
			l.fail("裁判一收就崩，第 %d 组还在，停止却说好了", g.Pgid)
		}
		for range 5 {
			_, said := l.ctl("state")
			var s status
			l.ok(json.Unmarshal([]byte(said), &s))
			// 以前那次崩和停止没成可能是同一个原因（都是被杀），所以还要说得出是停止没成
			if !s.NeedsYou || !strings.Contains(s.Line, "停止") || !strings.Contains(s.Line, l.stopFailed().Reason) {
				l.fail("停止没成，因为 %q；现状说的是 needs_you=%v，%q", l.stopFailed().Reason, s.NeedsYou, s.Line)
			}
			time.Sleep(200 * time.Millisecond)
		}
		if p, _ := l.runs(); p == 0 {
			l.unset("父进程没留着")
		}
		l.ok(os.Chmod(out, 0o700))
		l.ok(os.Remove(l.home + "/unkillable"))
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
		// 等满的是找回自己的期限。卡住的孤儿到了 ms.orphan 会被收掉、接过来，那是 TestStuckOrphanIsReplaced 管的，这里放得远远的
		l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 700, "hook": 5000, "run": 1500, "wake": 8000, "orphan": 600000}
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

// 裁判连着崩了三次停在那儿，按停止又没停成。父进程还停着，它记得两件事：以前那次崩、刚才没停成。
// 现状说新的那一个；停止答复完了、那条停止不在收件夹里了，也一样。
func TestParkedParentSaysTheStopThatFailed(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(fullFw(t))
		l.planned, l.plannedTimes = "panic: ", 20
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
		l.open()
		l.untilLog("正干着", 1, holding("干着"))
		l.r5Steady()
		l.write(l.home+"/r5-broken", "")
		_, judge := l.runs()
		l.kill(judge, born(judge))
		l.poll("崩满三次停下", func() bool { f := l.s3Failure(); return f.Held && f.Count == 3 })
		code, out := l.ctl("stop")
		if parent, _ := l.runs(); code != 4 || parent == 0 || l.stopFailed().Reason == "" {
			l.fail("没摆成：毛病还在，停止该退出 4、记下为什么没停成，父进程留着；退出 %d，父进程 %d，%+v：%s", code, parent, l.stopFailed(), out)
		}
		for range 5 {
			if line, needs := l.r5Line(); !needs || !strings.Contains(line, "停止未能确认") || !strings.Contains(line, l.stopFailed().Reason) {
				l.fail("刚才停止没停成，因为 %q；现状说的是 needs_you=%v，%q", l.stopFailed().Reason, needs, line)
			}
			time.Sleep(200 * time.Millisecond)
		}
		l.ok(os.Remove(l.home + "/r5-broken"))
		l.must("stop")
		l.poll("都退了", l.noRun)
	})
}

// 平常的没停成：检查那一组收不掉，停止答了，父子都好好退了。原因在 run.json 里，现状照它说：哪一组、为什么，再按一次停止。
func TestStateSaysWhichGroupKeptTheStopFromFinishing(t *testing.T) {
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
		if code, out := l.ctl("stop"); code != 4 || !strings.Contains(out, strconv.Itoa(g.Pgid)) {
			l.fail("没摆成：停止该退出 4、说第 %d 组收不动，实际退出 %d：%s", g.Pgid, code, out)
		}
		l.poll("父子都退了", l.noRun)
		line, needs := l.r5Line()
		if !needs || !strings.Contains(line, l.stopFailed().Reason) || !strings.Contains(line, strconv.Itoa(g.Pgid)) {
			l.fail("第 %d 组收不掉，停止没停成，记的是 %q；现状没说出来：needs_you=%v，%q", g.Pgid, l.stopFailed().Reason, needs, line)
		}
		l.ok(os.Remove(l.home + "/unkillable")) // 收得掉了，照现状写的敲，就停成
		l.r5Go("fw ctl stop T1")
		l.poll("这一组收干净了", func() bool { return len(remains(g)) == 0 })
		l.poll("都退了", l.noRun)
		l.settled()
	})
}
