package e2e

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ckanner/flywheel/internal/task"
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
// 中间裁判也崩一回：数不能只在它脑子里。还夹着一个没活过启动期的：那是早退，另有自己的三次，不算在这里。返回最后杀掉的那一个。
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
		if n == 0 {
			was, early := c, l.s5Events("early.exit")
			l.poll(what+"：又开了一格", func() bool { c = l.client("dev"); return c.Pid != 0 && c.Pid != was.Pid })
			l.kill(c.Pid, c.Born)
			l.poll(what+"：飞轮知道它没了，又开了一格", func() bool { now := l.client("dev"); return now.Pid != 0 && now.Pid != c.Pid })
			if l.s5Events("early.exit") == early {
				l.unset("刚开出来就杀，没赶在它活过启动期以前")
			}
		}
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

// 自己重开满了，停着等你：按 find 退出 0，也带一句为什么停着，和别的停着一样。问题照旧等你。
func TestFindSaysWhyTheClientIsNotReopened(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.spec["reopen"] = 1
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		c := l.r5Client(entry{})
		l.kill(c.Pid, c.Born)
		c = l.r5Client(c)
		l.kill(c.Pid, c.Born)
		l.poll("重开满了，停下来等人", func() bool {
			s, ok := l.tryState()
			return ok && slices.Contains(s.Held, "startup")
		})
		code, out := l.ctl("find")
		if code != 0 || !strings.Contains(out, "没往前走") {
			l.fail("重开满了停着，按 find 该退出 0、说为什么停着；退出 %d，说的是 %q", code, out)
		}
		if s := l.state(); !slices.Contains(s.Held, "startup") {
			l.fail("按 find 不解开这一种，停着的是 %v：%s", s.Held, s.Line)
		}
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
		// 新格报到后才会记起稳。即使在等下一次评审时才停，也要查清是哪一次重开。
		check := func(reopened int) {
			l.Helper()
			if s, ok := l.tryState(); ok && len(s.Held) > 0 {
				if reopened > 0 && slices.Contains(s.Held, "startup") {
					l.fail("每次之间都办完了一封信，第 %d 次还是停了：%v %s", reopened, s.Held, s.Line)
				}
				l.fail("评审和重开期间不该停：%v %s", s.Held, s.Line)
			}
		}
		var c entry
		for n := 1; n < len(codes); n++ {
			l.poll("这封信办完了，正评审", func() bool {
				check(n - 1)
				return l.count(holding("审"+strconv.Itoa(n))) >= 1
			})
			c = l.r5Client(c)
			check(n - 1)
			l.kill(c.Pid, c.Born)
			l.poll("又开了一格", func() bool {
				check(n)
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

// 裁判崩一次，敲门丢一次、重敲一次。信还是那一封，一直没人办：重敲不是往前走，第三次照样停。
// 只有 codex：claude 那扇门是挂着等的，丢一次就没门可敲了，没有“重敲”。
func TestKnockingAgainIsNotProgress(t *testing.T) {
	t.Run("codex", func(t *testing.T) {
		l, id, knock := parkedOnThirdKnock(t)
		l.findAndReleaseThirdKnock()
		l.untilLog("第三次敲门开始这一轮", 1, began(knock))
		l.merge(expect{})
		l.adopted()
		if l.letterWith("fix 意见1") != id || l.count(did(id)) != 1 || l.s5Events("gate.knock") != 4 {
			l.fail("找回后该办原信 %s 一次，不该再敲", id)
		}
	})
	t.Run("codex-迟到", func(t *testing.T) {
		l, id, knock := parkedOnThirdKnock(t)
		l.r5Go("fw ctl find T1")
		l.expireKnock(id, knock, "敲第三次")
	})
}

func parkedOnThirdKnock(t *testing.T) (*lab, string, int) {
	t.Helper()
	l := newLab(t, "codex", "none")
	l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 3000, "hook": 5000}
	l.oneReturn()
	l.book("knock", rule{"when": "-", "times": 2, "do": "lose"}, rule{"when": "-", "times": 1, "hold": "敲第三次"})
	l.open()
	for n := 1; n <= 3; n++ {
		l.untilLog(fmt.Sprintf("敲了第 %d 次", n), n, ev("knocked"))
		l.poll("裁判记下送出去了", func() bool { return l.s5Events("sent") >= n }) // 没记下就崩，回来是把那一次原样再送，不算重敲
		judge := l.r5Crash()
		if k := l.count(ev("knocked")); k != n {
			l.unset("崩第 %d 次的时候已经敲过 %d 次了", n, k)
		}
		if n < 3 {
			l.r5Back(judge, fmt.Sprintf("才连着崩了 %d 次", n))
		} else {
			l.r5Parked(judge, "信没人办，只是重敲过两次，连着崩了三次")
		}
	}
	if n := l.s5Events("gate.knock"); n != 4 {
		l.unset("开工一次、退回一次，加上重敲两次，该敲 4 次，流水里是 %d 次", n)
	}

	g := l.state().Gate
	if g.Letter == nil || g.Letter.Lost != 2 || g.Letter.Tries != 0 || len(g.Letter.Knocks) != 3 || l.s5Events("user.retry") != 0 {
		l.fail("第三次敲门还在路上，不能算办过或已经找回：%+v", g.Letter)
	}
	return l, strconv.Itoa(g.Letter.ID), g.Letter.Knock
}

// 看到裁判登记了这次找回就放行。等命令把答复送回终端，机器慢时第三次也会过期。
func (l *lab) findAndReleaseThirdKnock() {
	l.Helper()
	stop := make(chan struct{})
	finished := make(chan struct{})
	var err error
	go func() {
		defer close(finished)
		for l.s5Events("user.retry") == 0 {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
		err = os.WriteFile(l.dev+"/go/敲第三次", nil, 0o600)
	}()
	defer func() {
		close(stop)
		<-finished
	}()
	l.r5Go("fw ctl find T1")
	select {
	case <-finished:
		l.ok(err)
	case <-time.After(3 * time.Second):
		l.fail("找回命令已返回，没看到裁判接到请求")
	}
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

// r5Shift 把流水里记的时刻全挪一挪，像是那么久以前（以后）记的。裁判不在的时候才能动它。
func (l *lab) r5Shift(by time.Duration) {
	l.Helper()
	path := l.taskDir() + "/events.jsonl"
	at := regexp.MustCompile(`(?m)^(\{"seq":\d+,"at":)(\d+)`)
	old, n := read(path), 0
	now := at.ReplaceAllStringFunc(old, func(s string) string {
		n++
		p := at.FindStringSubmatch(s)
		ms, err := strconv.ParseInt(p[2], 10, 64)
		l.ok(err)
		return p[1] + strconv.FormatInt(ms+by.Milliseconds(), 10)
	})
	if n == 0 || n != strings.Count(old, "\n") {
		l.unset("流水有 %d 行，认出时刻的只有 %d 行", strings.Count(old, "\n"), n)
	}
	l.write(path, now)
}

// 流水里的时刻只给人看。父子都没了，流水里记的是一小时以前，或者一小时以后（钟拨回去了）：回来重放，在等的每一样都重新等满一整段，
// 不当场算到期，也不多等一小时。这里不换程序里取钟的那一处，它从哪儿取都一样看得见。
func TestTimesInTheLogDecideNothing(t *testing.T) {
	t.Parallel()
	for i, c := range []struct {
		name  string
		book  func(l *lab)
		at    func(l *lab)
		least time.Duration
	}{
		{"敲门丢了", func(l *lab) { // 只有 codex 会重敲
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 4000, "hook": 5000}
			l.oneReturn()
			l.book("knock", rule{"when": "-", "times": 1, "do": "lose"})
		}, func(l *lab) {
			l.untilLog("敲过了，丢了", 1, ev("knocked"))
			// Waiting for a fixed number of polls can cross the loss
			// deadline. Crash after the first send is durable, before retry.
			l.poll("记下丢失的那次敲门", func() bool {
				var state struct {
					status
					Sent    int64
					Knock   int
					Opening bool
				}
				if json.Unmarshal([]byte(read(l.taskDir()+"/state.json")), &state) != nil {
					return false
				}
				x := state.Gate.Letter
				return x != nil && x.State == "knocked" && x.Lost == 0 && !state.Opening &&
					state.Sent != 0 && x.Knock == state.Knock
			})
		}, 4 * time.Second},
		{"停下的钩子没来", func(l *lab) {
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 4000, "lost": 60000, "hook": 5000}
			l.book("turn", rule{"when": "start 1", "code": "甲"})
			l.book("turn-hooks", rule{"when": "-", "times": 1, "hooks": l.r5MissingStop()})
		}, func(l *lab) {
			l.until("记录里写了结束，在等停下的钩子", func(s status) bool { return s.Session == "grace" && l.count(ev("turn-end")) == 1 })
		}, 4 * time.Second},
		{"刚按了 Esc", func(l *lab) {
			l.spec["ms"] = map[string]int{"poll": 50, "grace": 4000, "lost": 60000, "hook": 5000}
			l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "esc", "code": "半截"}, rule{"when": "fix 意见1", "code": "乙"})
			l.book("review", rule{"when": "甲|", "open": []string{"意见1"}}, rule{"when": "半截|", "open": []string{"意见1"}})
		}, func(l *lab) {
			l.until("Esc 以后在等你说话", func(s status) bool {
				return s.Session == "grace" && l.count(func(e entry) bool { return e.Ev == "turn-end" && e.Do == "esc" }) == 1
			})
		}, 4 * time.Second},
	} {
		for k, by := range []time.Duration{-time.Hour, time.Hour} {
			t.Run(fmt.Sprintf("%s，记的是%s", c.name, []string{"一小时前", "一小时后"}[k]), func(t *testing.T) {
				t.Parallel()
				door := []string{"claude", "codex"}[(i+k)%2]
				if i == 0 {
					door = "codex"
				}
				l := newLab(t, door, "none")
				l.r4Use(overlayFw(t, "glances", r5Glances()))
				c.book(l)
				l.open()
				c.at(l)
				l.killBoth()
				l.poll("父子都没了", l.noRun)
				if i == 0 {
					var frozen status
					l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/state.json")), &frozen))
					if x := frozen.Gate.Letter; x == nil || x.State != "knocked" || x.Lost != 0 || l.count(ev("knocked")) != 1 {
						l.fail("停机前应该还在等第一次重敲，实际是 %+v", x)
					}
				}
				l.r5Shift(by)
				l.must("find")
				back := born(l.r5Steady())
				if back == 0 {
					l.unset("回来的裁判又没了")
				}
				if c.name == "停下的钩子没来" {
					l.r5NoStop()
				}
				l.merge(expect{}) // 一小时后的那一半：多等一小时，这里就等不到
				l.r5Waited(back, c.least, "重放以后")
			})
		}
	}
}

// fullLab 是盘会满的一块场地。写不进去时进程可以带着这句话退出，留在它自己的输出里，不算程序自己崩过。
// 话怎么开头不管：说得出是哪个被摆成写不进去的文件、系统说的原因，就放过；说不出的，照样算崩。
func fullLab(t *testing.T, door string, rules ...blind) *lab {
	t.Helper()
	l := newLab(t, door, "none")
	l.r4Use(fullFw(t))
	l.blind(rules...)
	l.planned, l.plannedTimes = "panic: ", 20
	l.Cleanup(func() { l.r5OnlyUnwritable(rules[0].Role == "guard") }) // 排在场地收掉以前
	return l
}

// r5Full 是系统说的原因：盘满，或者（场地里有 r5-denied 时）没权限。
func (l *lab) r5Full() string {
	if _, err := os.Stat(l.home + "/r5-denied"); err == nil {
		return "permission denied"
	}
	return "no space left"
}

// r5OnlyUnwritable 看每一句 panic 是不是都为了那个写不进去的文件。守护写不了登记就退，座位跟着报它没起来，那一句可以不带文件名。
func (l *lab) r5OnlyUnwritable(guard bool) {
	l.Helper()
	var paths []string
	for _, b := range l.blinked() {
		if _, tail, ok := strings.Cut(b.path, l.home); ok && !slices.Contains(paths, tail) {
			paths = append(paths, tail)
		}
	}
	filepath.WalkDir(l.home, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		for _, line := range regexp.MustCompile(`(?m)^\s*panic: .*$`).FindAllString(read(path), -1) {
			named := slices.ContainsFunc(paths, func(p string) bool { return strings.Contains(line, p) }) && strings.Contains(line, l.r5Full())
			if !named && (!guard || strings.Contains(line, "runtime error")) {
				l.Errorf("程序自己崩过，不是为了写不进去：%s 里有 %s", path, line)
			}
		}
		return nil
	})
}

// 一直写不进去，停下来叫人：现状那一行说得出是哪个文件、为什么。盘腾出来以后按一下，照样走到交付。
// claude 那一半是盘满，codex 那一半是没权限：系统说的是哪一样都算。
// 检查已经跑完、只是记不下来的，停下来以前不许自己把它再跑一遍。
func TestUnwritableIsSaid(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, role, file, in, says string }{
		{"裁判记自己是谁", "judge", `/写/建.*/judge\.json$`, ``, "judge.json"},
		{"座位登记", "seat", `/写/建.*/seats/`, ``, "/seats/"},
		{"守护登记", "guard", `/写/建.*-guard\.json$`, ``, "-guard.json"},
		{"座位登记，话只在屏幕上", "seat", `/写/建.*/seats/`, ``, "/seats/"},
		{"守护登记，话只在屏幕上", "guard", `/写/建.*-guard\.json$`, ``, "-guard.json"},
		{"检查的登记，组长写", "job", `/写/建.*/jobs/`, ``, "/jobs/"},
		{"检查跑完了，worker 写", "job", `/写/建.*/jobs/`, `finishCommand`, "/jobs/"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			for _, door := range []string{"claude", "codex"} {
				t.Run(door, func(t *testing.T) {
					t.Parallel()
					l := fullLab(t, door, blind{c.role, c.file, c.in, 0, 0, 0})
					if door == "codex" {
						l.write(l.home+"/r5-denied", "")
					}
					if strings.Contains(c.name, "屏幕") {
						l.write(l.home+"/r5-screen", "")
					}
					wait := 40 * time.Second
					if c.in != "" { // 在 ms.job 里接着写：等的跟着它算
						l.spec["ms"].(map[string]int)["job"] = 5000
						wait += 2 * 5 * time.Second
					}
					l.writeSpec(l.dir + "/spec.json")
					l.ctl("open", l.dir+"/spec.json") // 起不起得来都行，下面看现状
					var s status
					for end := time.Now().Add(wait); ; time.Sleep(100 * time.Millisecond) {
						// 前几回正重来的时候，那一行可能先说别的；要的是停下来以后一直这么说
						if now, ok := l.tryState(); ok {
							same := now.NeedsYou && now.Line == s.Line
							if s = now; same && strings.Contains(s.Line, c.says) && strings.Contains(s.Line, l.r5Full()) {
								break
							}
						}
						if time.Now().After(end) {
							if len(l.blinked()) == 0 {
								l.unset("一次都没碰上写不进去")
							}
							l.fail("一直写不进去，现状是 needs_you=%v，%q：该停下来叫人，说得出哪个文件（%s）、为什么（%s）", s.NeedsYou, s.Line, c.says, l.r5Full())
						}
					}
					if strings.Contains(s.Line, "跑不通") || strings.Contains(s.Line, "没过") {
						l.fail("是写不进去，不是检查的毛病，说的是 %q", s.Line)
					}
					if n := l.count(func(e entry) bool { return e.Ev == "job" && e.Kind == "check" }); c.in != "" && n != 1 {
						l.fail("检查已经跑完，只是记不下来：没人按过什么，它自己跑了 %d 遍", n)
					}
					l.blind()
					if code, out := l.ctl("find"); code != 0 { // 按一下找回就够了，不用再按继续
						l.fail("盘腾出来了，按找回退出 %d：%s", code, out)
					}
					// 找回不等裁判接着走，给它一会儿；等不到就是按一下不够
					for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
						if s, ok := l.tryState(); ok && len(s.Held) == 0 {
							break
						} else if time.Now().After(end) {
							l.fail("盘腾出来了，也按过找回了，还停着：%v %q", s.Held, s.Line)
						}
					}
					l.merge(expect{})
				})
			}
		})
	}
}

// 客户端一起来就退、自己一句话没说：不许拿以前哪一个留在同一份输出里的话，当成这一回的原因。
func TestEarlyExitDoesNotBlameAnOlderLine(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		const older = "写不进去：以前哪一回留下的"
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		c := l.r5Client(entry{})
		out := l.taskDir() + "/seat-dev.out"
		l.write(out, read(out)+older+"\n")
		l.kill(c.Pid, c.Born)
		for range 3 {
			was := c
			l.poll("又开了一格", func() bool { c = l.client("dev"); return c.Pid != 0 && c.Pid != was.Pid })
			l.kill(c.Pid, c.Born)
		}
		var s status
		l.poll("连着三个一起来就退，停下来等人", func() bool {
			now, ok := l.tryState()
			s = now
			return ok && slices.Contains(s.Held, "startup")
		})
		if strings.Contains(s.Line, "写不进去") || !s.NeedsYou {
			l.fail("这三个是被杀的，和写不写得进去没关系，现状说的是 needs_you=%v，%q", s.NeedsYou, s.Line)
		}
		l.must("resume")
		l.r5Client(c)
		l.merge(expect{})
	})
}

// 信箱的登记写不进去，和信一样隔一秒再试：两眼里好了，就当没发生过；三眼都不行才停下来等人。
func TestMailboxRegistrationIsTriedAgain(t *testing.T) {
	t.Parallel()
	for i, times := range []int{1, 2, 0, 0} {
		door := []string{"claude", "codex"}[i%2]
		t.Run(fmt.Sprintf("%d/%s", times, door), func(t *testing.T) {
			t.Parallel()
			l := fullLab(t, door, blind{"judge", `/写/建.*/mail/mailbox\.json$`, ``, 0, times, 0})
			if door == "codex" { // 这一半是没权限
				l.write(l.home+"/r5-denied", "")
			}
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
				return s.NeedsYou && strings.Contains(s.Line, "mailbox.json") && strings.Contains(s.Line, l.r5Full())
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

// 检查已经跑完，“跑完了”这一笔写不进去：在自己的期限里接着写，不白跑一遍，也不算检查没跑成。
// claude 那一半接着错四次（“三眼”是给读和信箱的，这里只有自己的期限）；codex 那一半一直错，隔了一秒多还在写，盘才腾出来：一口气试几次就算了的，过不了。
func TestFinishedCheckIsWrittenAgain(t *testing.T) {
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			times := map[string]int{"claude": 4}[door]
			l := fullLab(t, door, blind{"job", `/写/建.*/jobs/`, `finishCommand`, 0, times, 0})
			l.open()
			if times == 0 {
				l.poll("隔了一秒多还在写", func() bool {
					if n := l.count(func(e entry) bool { return e.Ev == "job" && e.Kind == "check" }); n > 1 {
						l.fail("没接着写，把跑完的检查又跑了一遍")
					}
					return looks(l.blinked()) >= 2
				})
				l.blind()
			}
			l.untilWait("deliver")
			if all := l.quiet(); len(all) > 0 {
				l.fail("后来写进去了，不该有这些波折：\n%s", strings.Join(all, "\n"))
			}
			if n := len(l.blinked()); times != 0 && n != times {
				l.unset("该写不进去 %d 次，实际 %d 次", times, n)
			}
			l.merge(expect{})
		})
	}
}

// 裁判连着崩、父进程停下不再重起，偏偏 failure.json 也写不进去：停是停了，现状不能照旧显示“检查中”，像还在干活一样。
// 要叫人来，说得出崩了几次、哪个文件写不进去；盘腾出来，按找回接着走。
// 这件事不能只在父进程脑子里：它也没了，现状照旧这么说；客户端说句话、钩子来叫，都不白得三次。
func TestHeldIsSaidWhenItCannotBeRecorded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, door string
		slow       bool
	}{
		{"claude", "claude", false},
		{"codex", "codex", false},
		{"late-reply", "claude", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			l := fullLab(t, tc.door, blind{"run", `/写/建.*/failure\.json$`, ``, 0, 0, 0}, watch("run", `/in$`))
			l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
			l.open()
			l.untilLog("正干着", 1, holding("干着"))
			l.r5Back(l.r5Crash(), "才崩了一次")
			l.r5Back(l.r5Crash(), "才崩了两次")
			says := func(when string, s status) {
				if !s.NeedsYou || !r5Times(s.Line, 3) || !strings.Contains(s.Line, "failure.json") || !strings.Contains(s.Line, "no space left") {
					l.fail("%s：该叫你来，说连着崩了 3 次、failure.json 写不进去、为什么，现状是 needs_you=%v，%q", when, s.NeedsYou, s.Line)
				}
			}
			says("停下来了", l.r5Parked(l.r5Crash(), "failure.json 写不进去，连着崩了三次"))
			if len(l.blinked()) == 0 {
				l.unset("failure.json 没碰上写不进去")
			}
			parent, _ := l.runs()
			l.kill(parent, born(parent))
			l.poll("父进程也没了", l.noRun)
			says("父进程也没了", l.state())
			l.r5NobodyWakesIt()
			says("钩子来叫过了", l.state())
			id := l.r5HeldFind(tc.slow)
			l.merge(expect{})
			var done task.State
			l.ok(task.ReadJSON(l.taskDir()+"/state.json", &done))
			if n := l.s5Events("user.retry"); n != 1 || done.LastRetry != id {
				l.fail("找回 %s 应只记一次，记了 %d 次，最后是 %s", id, n, done.LastRetry)
			}
		})
	}
}

// 按现状只找回一次。十秒仍在核对可以迟答，但不能换号、丢信或答错。
// 慢的那一场让裁判停在已经公布核对进度、还没核对完的时候。
func (l *lab) r5HeldFind(slow bool) string {
	l.Helper()
	const post = `/写/改名后.*/in/[^/]+\.json$`
	const progress = `/写/改名后.*/state\.json$`
	// 父进程不在时由唤醒进程代投。只数直接投给裁判的信，探针另有子目录。
	rules := []blind{watch("ctl", post), watch("wake", post)}
	if slow {
		rules = append(rules, blind{Role: "judge", File: progress, In: "readContent", Times: -1, Wait: 60000})
	}
	l.blind(rules...)
	code, said := l.ctl("state")
	lines := r5Command.FindAllString(said, -1)
	if code != 0 || strings.Count(said, "fw ctl ") != 1 || len(lines) != 1 || lines[0] != task.Ctl("find", l.task, l.home) {
		l.fail("还没按找回，现状应只提示这件事的找回命令，退出 %d：%s", code, said)
	}
	if n := l.s5Events("user.retry"); n != 0 {
		l.fail("还没按找回就记了 %d 次", n)
	}
	shell := l.r5Shell()
	cmd := shell(lines[0])
	start := time.Now()
	out, err := cmd.CombinedOutput()
	elapsed := time.Since(start)
	posts := append(l.glances("ctl", post), l.glances("wake", post)...)
	if len(posts) != 1 {
		l.fail("找回应只投一次，看到 %v，命令结果 %v %s", posts, err, out)
	}
	id := filepath.Base(posts[0].path)
	if err == nil {
		if slow {
			l.unset("安排了慢核对，找回却直接收到了答复")
		}
		return id
	}
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 5 || elapsed < 10*time.Second || string(out) != "正在核对工作目录内容\n" {
		l.fail("照话敲 %q，过了 %v，找回不成（%v）：%s", lines[0], elapsed, err, out)
	}
	l.r5FindReply(id, slow, progress)
	l.Logf("找回 %s 等了 %v，核对后收到成功答复，原件已撤", id, elapsed)
	return id
}

func (l *lab) r5FindReply(id string, slow bool, progress string) {
	l.Helper()
	in, reply := l.taskDir()+"/in/"+id, l.taskDir()+"/out/"+id
	var m task.Message
	if err := task.ReadJSON(in, &m); err == nil {
		if m.Op != "find" || len(m.Args) != 0 || m.NoteOnly || m.Launch != 0 {
			l.fail("找回的原件不对：%+v", m)
		}
	} else if slow || !os.IsNotExist(err) || strings.TrimSpace(read(reply)) != `""` {
		l.fail("找回 %s 等满十秒，无法确认原件：%v", id, err)
	}
	if slow {
		if _, err := os.Lstat(reply); !os.IsNotExist(err) || len(l.glances("judge", progress)) != 1 {
			l.unset("该在核对中，尚未答复 %s：%v", id, err)
		}
	}
	l.blind()
	l.poll("原来的找回 "+id+" 收到成功答复并撤掉原件", func() bool {
		b, err := os.ReadFile(reply)
		if os.IsNotExist(err) {
			return false
		}
		l.ok(err)
		if strings.TrimSpace(string(b)) != `""` {
			l.fail("找回 %s 的答复应为成功，得到 %s", id, b)
		}
		_, err = os.Lstat(in)
		if os.IsNotExist(err) {
			return true
		}
		l.ok(err)
		return false
	})
}

// r5NobodyWakesIt 放开手上那一轮，让客户端再说一句，把钩子都用上，看没有人把裁判带起来。父进程要是回来了，得让它看上三十眼：场地要 watch 着它。
func (l *lab) r5NobodyWakesIt() {
	l.Helper()
	mark := l.taskDir() + "/judge.json"
	was, looked, ends := read(mark), len(l.glances("run", `/in$`)), l.count(ev("turn-end"))
	l.release("干着")
	l.say(rule{"text": "在吗"})
	l.untilLog("手上那一轮、又说的那一句都完了", ends+2, ev("turn-end"))
	l.poll("钩子和它们叫的都办完了", func() bool {
		if now := read(mark); now != was {
			l.fail("停着等你，钩子一叫又起了裁判：%s", now)
		}
		if slices.ContainsFunc(l.procs(), func(p proc) bool {
			return strings.HasPrefix(p.Args, l.fw+" --wake") || strings.HasPrefix(p.Args, l.fw+" hook") && !strings.Contains(p.Args, "wait")
		}) {
			return false
		}
		p, _ := l.runs()
		return p == 0 || len(l.glances("run", `/in$`)) >= looked+30
	})
}

// 连记在别处都不行：父进程自己的登记也全写不进去。它不退，停在那里，自己的输出上说原因；现状去问它，照它答的说。
// 它也没了，就什么都没留下：现状那一行不动，另加一句提醒，说父进程不在了、没有留下原因、接下来敲什么，算要你来。盘还满着，钩子来叫也起不了裁判。
// 答话的那条路留着没堵：连答话都递不出来，就真没有办法知道了。
func TestHeldIsSaidWhenNothingCanBeRecorded(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(fullFw(t))
		l.planned, l.plannedTimes = "panic: ", 20
		l.Cleanup(func() { l.r5OnlyUnwritable(false) })
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
		l.open()
		l.untilLog("正干着", 1, holding("干着"))
		l.r5Steady()
		l.blind(blind{"run", `/写/.*/T1/[^/]+\.json$`, ``, 0, 0, 0}, watch("run", `/in$`))
		parent, judge := l.runs()
		l.kill(judge, born(judge))
		var s status
		for end := time.Now().Add(40 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if born(parent) == 0 {
				l.fail("哪儿都写不进去，父进程该停在那里等你，却退了：%s", tail(read(l.taskDir()+"/run.out")))
			}
			if now, ok := l.tryState(); ok {
				if s = now; s.NeedsYou && r5Times(s.Line, 3) && strings.Contains(s.Line, "no space left") {
					break
				}
			}
			if time.Now().After(end) {
				l.fail("什么都记不下来，父进程还在、知道自己停了：现状该照它说的叫你来（3 次、no space left），却是 needs_you=%v，%q", s.NeedsYou, s.Line)
			}
		}
		if out := read(l.taskDir() + "/run.out"); !regexp.MustCompile(`(failure|run)\.json.*no space left`).MatchString(out) {
			l.fail("父进程自己的输出里没说哪个文件写不进去、为什么：%q", tail(out))
		}
		l.kill(parent, born(parent))
		l.poll("父进程也没了", l.noRun)
		gone := func(when string) {
			var last, said struct {
				Line     string `json:"line"`
				Needs    bool   `json:"needs_you"`
				Snapshot bool   `json:"snapshot"`
				Warning  string
			}
			l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/state.json")), &last))
			if last.Needs {
				l.unset("最后那份现状已经在等人了：%q", last.Line)
			}
			_, out := l.ctl("state")
			l.ok(json.Unmarshal([]byte(out), &said))
			if !said.Needs || !said.Snapshot || !strings.Contains(said.Warning, "父进程不在了，没有留下原因") || !strings.Contains(said.Warning, "fw ctl find T1") {
				l.fail("%s：该提醒父进程不在了、没有留下原因、按找回，叫你来，现状是 needs_you=%v，snapshot=%v，提醒是 %q", when, said.Needs, said.Snapshot, said.Warning)
			}
			if said.Line != last.Line {
				l.fail("%s：现状那一行该照旧是 %q，变成了 %q", when, last.Line, said.Line)
			}
		}
		gone("父进程没了，什么都没留下")
		l.r5NobodyWakesIt()
		if s := l.state(); !s.NeedsYou {
			l.fail("盘还满着，钩子来叫过了，现状却不叫你：%q", s.Line)
		}
		l.blind()
		l.must("find")
		l.untilWait("deliver")
		l.must("stop") // 盘满的时候钩子叫不醒人，会报错退出，那是有意摆的：收尾不走“一条钩子都没失败”那套核对
	})
}

// 接着上一条：什么都没记下，父进程也没了；盘腾出来，钩子叫醒会照平常接着走，从盘上看不出它停过。当初崩的毛病还在，
// 新起的就再崩满三次、再停一回，这回盘上记得下来：现状叫你来，failure.json 里有次数和原因。不能接着崩个没完，也不能又什么都没留下。
func TestWokenJudgeStillCrashingStopsAndSaysWhy(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(fullFw(t))
		l.planned, l.plannedTimes = "panic: ", 20
		l.Cleanup(func() { l.r5OnlyUnwritable(false) })
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
		l.open()
		l.untilLog("正干着", 1, holding("干着"))
		l.r5Steady()
		l.blind(blind{"run", `/写/.*/T1/[^/]+\.json$`, ``, 0, 0, 0})
		l.write(l.home+"/r5-broken", "")
		parent, judge := l.runs()
		l.kill(judge, born(judge))
		l.poll("三次都没记下来", func() bool {
			n := 0
			for _, b := range l.blinked() {
				if strings.HasSuffix(b.path, "/failure.json") {
					n++
				}
			}
			return n >= 3
		})
		l.kill(parent, born(parent)) // 今天的父进程这时候也还在：停着等你按找回
		l.poll("父进程也没了", l.noRun)
		if _, err := os.Stat(l.taskDir() + "/failure.json"); err == nil {
			l.unset("盘满的时候就记下了 failure.json")
		}
		l.blind()
		l.release("干着") // 这一轮完了，钩子来叫
		var s status
		var f s3Failure
		judges := map[int]bool{}
		for end := time.Now().Add(40 * time.Second); ; time.Sleep(25 * time.Millisecond) {
			if _, j := l.runs(); j != 0 {
				judges[j] = true
			}
			if len(judges) > 3 {
				l.fail("毛病还在，盘好了以后又崩了三次，该停下来，却起了第 %d 个裁判：%+v", len(judges), l.s3Failure())
			}
			if now, ok := l.tryState(); ok {
				if s, f = now, l.s3Failure(); s.NeedsYou && f.Held && f.Count == 3 && strings.Contains(f.Reason, r5Broken) {
					break
				}
			}
			if time.Now().After(end) {
				if parent, _ := l.runs(); parent == 0 && len(judges) == 0 && f.Count == 0 {
					l.unset("盘好了，钩子没有把父进程叫起来")
				}
				l.fail("毛病还在，盘好了以后又连着崩：该停下来叫你，failure.json 里有 3 次、有原因，却是 needs_you=%v，%q，%+v", s.NeedsYou, s.Line, f)
			}
		}
		if !r5Times(s.Line, 3) || !strings.Contains(s.Line, r5Broken) {
			l.fail("停下来叫你，现状那一行没说崩了 3 次、为什么：%q", s.Line)
		}
		l.ok(os.Remove(l.home + "/r5-broken"))
		l.r5Go("fw ctl find T1")
		// 钩子等到点的时候，裁判刚好崩满三次停下：它照实报一次失败。只放过说这件事的那一次，别的失败照样算
		l.merge(expect{hookDies: true, hookSays: []string{"（第 3 次）：" + r5Broken, "已暂停重启"}})
	})
}

// 守护记“已经起稳”一直写不进去，它还在接着写，客户端就没了：好好活过了启动期，不算一起来就退。第二回裁判从它启动到守护收干净都不在场，回来后仍要找到凭据。
// 连着三回都这样，也不能停成“客户端启动后连续退出”。活没活过启动期，看守护自己数满了、去写那一笔，不看墙上过了几秒。
func TestSteadyClientIsNotEarlyWhenItsRecordFailed(t *testing.T) {
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			const backup = `/写/建.*-startup\.json$`
			l := fullLab(t, door, blind{"guard", `/写/建.*/seats/`, ``, 0, 0, 0}, blind{"guard", backup, "", 0, 1, 0})
			l.oneReturn()
			l.open()
			l.untilWait("deliver")
			c := l.client("dev")
			for n := 1; n <= 3; n++ {
				func() {
					if n == 2 {
						var j r5Who
						l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/judge.json")), &j))
						l.s5Freeze(j.Pid, j.Born)
						defer func() {
							if !j.gone() {
								l.ok(unix.Kill(j.Pid, unix.SIGCONT))
							}
						}()
						if l.s5Events("healthy") != 1 {
							l.unset("没有在第二次起稳以前停住裁判")
						}
					}
					l.poll("这一个的守护去写起稳那一笔", func() bool { return len(byProcess(l.blinked())) >= n })
					if n == 1 {
						l.poll("备用凭据第一次也写不进，守护会再写", func() bool {
							w := l.glances("guard", backup)
							return len(w) >= 2 && w[0].bad && !w[1].bad && w[0].pid == w[1].pid
						})
					}
					time.Sleep(time.Second) // 留时间给守护重试
					l.kill(c.Pid, c.Born)
					if n == 2 {
						l.poll("守护已收完，登记已删", func() bool {
							_, err := os.Lstat(l.taskDir() + "/dev-guard.json")
							return os.IsNotExist(err)
						})
					}
				}()
				was := c
				l.poll("又开了一格", func() bool {
					if k := l.s5Events("early.exit"); k != 0 {
						l.fail("第 %d 个客户端活过了启动期才没的，被算成一起来就退", n)
					}
					if s, ok := l.tryState(); ok && len(s.Held) > 0 {
						l.fail("活过了启动期的客户端才没了 %d 个，就停了：%v %s", n, s.Held, s.Line)
					}
					c = l.client("dev")
					return c.Pid != 0 && c.Pid != was.Pid
				})
				if l.s5Events("healthy") < n {
					l.fail("上一代的起稳没有记下来")
				}
			}
			l.blind()
			l.r5Client(entry{})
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

// 任务开好了，裁判却半天办不了事，open 等满 ms.ready 就退：也要给出那一条 find，照着敲就接得上。
func TestOpenThatTimedOutSaysFind(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(r4OverlayFw(t, "s3-hang", "../../cmd/fw/judge.go", `	status.Enter("认领信箱")`,
			`	status.Enter("认领信箱"); for { if _, e := os.Stat(task.Home + "/s3-hang"); e != nil { break }; time.Sleep(20 * time.Millisecond) }`))
		l.spec["ms"].(map[string]int)["ready"] = 1500
		l.write(l.home+"/s3-hang", "")
		l.writeSpec(l.dir + "/spec.json")
		code, out := l.ctl("open", l.dir+"/spec.json")
		l.ok(os.Remove(l.home + "/s3-hang"))
		if code == 0 {
			l.unset("裁判卡着，open 却说好了：%s", out)
		}
		l.r5Follows(out, "fw ctl find T1")
		l.merge(expect{})
	})
}

// codex 排队敲门的命令一直不回来，三次以后停下来说“信没送到”。它没有别的地方说话：为什么没送到、它自己的输出在哪，要在现状里。
func TestQueueFailureSaysWhy(t *testing.T) {
	t.Parallel()
	l := newLab(t, "codex", "none")
	l.spec["ms"].(map[string]int)["hook"] = 1500
	l.s5QueueHung()
	l.until("三次都没敲成，停下来找你", func(s status) bool { return s.wait() == "stuck" && s.NeedsYou })
	_, out := l.ctl("state")
	var said struct {
		Line                         string `json:"line"`
		Problem, Warning, JobWarning string
	}
	l.ok(json.Unmarshal([]byte(out), &said))
	all := said.Line + "\n" + said.Problem + "\n" + said.Warning + "\n" + said.JobWarning
	if !strings.Contains(all, "排队") || !regexp.MustCompile(`超时|超过|期限|等满`).MatchString(all) {
		l.fail("排队敲门的命令每次都等到超时，停下来只说：%q", all)
	}
	where := regexp.MustCompile(regexp.QuoteMeta(l.taskDir()) + `/queue/[^\s，。；、：）"]+`).FindString(all)
	if _, err := os.Stat(where); where == "" || err != nil {
		l.fail("没说排队的命令自己的输出在哪，或者说的那一份已经没了（%q）：%q", where, all)
	}
	l.ok(os.Remove(l.dev + "/queue-hang"))
	l.do("decide", strconv.Itoa(l.state().Gate.Wait.ID), "keep")
	l.merge(expect{stuck: []string{"nodoor"}})
}

// 盘满，裁判连崩三次，failure.json 写不进去，父进程停下，然后也没了。盘好了按找回，接着干到交付：那次崩已经了结，
// 现状说的是眼前的事，请你确认交付；不能一直挂着一句“失败”，还不叫你来。
func TestFoundAfterAnUnrecordedCrashStillCallsYou(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(fullFw(t))
		l.planned, l.plannedTimes = "panic: ", 20
		l.blind(blind{"run", `/写/建.*/failure\.json$`, ``, 0, 0, 0}, watch("run", `/in$`))
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
		l.open()
		l.untilLog("正干着", 1, holding("干着"))
		l.r5Back(l.r5Crash(), "才崩了一次")
		l.r5Back(l.r5Crash(), "才崩了两次")
		l.r5Parked(l.r5Crash(), "崩了三次")
		if _, err := os.Stat(l.taskDir() + "/failure.json"); err == nil {
			l.unset("盘满的时候就记下了 failure.json")
		}
		parent, _ := l.runs()
		l.kill(parent, born(parent))
		l.poll("父进程也没了", l.noRun)
		l.blind()
		l.must("find")
		l.release("干着")
		l.untilWait("deliver")
		if line, needs := l.r5Line(); !needs || line != l.state().Line || strings.Contains(line, "失败") {
			l.fail("接上了，交付页摆着等你；现状却是 needs_you=%v，%q，裁判写的是 %q，failure.json 是 %s", needs, line, l.state().Line, read(l.taskDir()+"/failure.json"))
		}
		l.must("stop")
	})
}

// open 还在等就绪，别处按了停止：open 说正在停、已停止就够。这时候 find、resume、reopen 都做不成，不叫人去敲。
// 等父进程报到、等裁判就绪，是前后两处等，各摆一次。
func TestOpenThatWasStoppedDoesNotSendYouToFind(t *testing.T) {
	for _, where := range []string{"等父进程报到", "等裁判就绪"} {
		t.Run(where, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.ok(os.MkdirAll(l.home, 0o700))
				hold := l.home + "/r5-broken"
				if where == "等父进程报到" {
					hold = l.home + "/r5-late"
					const head = "func RequireParent() {\n"
					l.r4Use(r4OverlayFw(t, "late-look", "../proc/probe.go", head, head+
						"	for task.Role == \"ctl\" { if _, e := os.Stat(task.Home + \"/r5-late\"); e != nil { break }; time.Sleep(20 * time.Millisecond) }\n"))
				} else {
					l.r4Use(fullFw(t))
					l.planned, l.plannedTimes = "panic: ", 20
				}
				l.write(hold, "")
				l.writeSpec(l.dir + "/spec.json")
				type answer struct {
					code int
					out  string
				}
				done := make(chan answer, 1)
				go func() { code, out := l.ctl("open", l.dir+"/spec.json"); done <- answer{code, out} }()
				if where == "等父进程报到" {
					l.r5Steady()
				} else {
					l.poll("崩了一次", func() bool { return l.s3Failure().Count == 1 })
					l.ok(os.Remove(hold))
				}
				stopped := make(chan answer, 1)
				go func() { code, out := l.ctl("stop"); stopped <- answer{code, out} }()
				l.poll("停妥了", func() bool {
					var s struct{ StopComplete bool }
					json.Unmarshal([]byte(read(l.taskDir()+"/state.json")), &s)
					return s.StopComplete
				})
				os.Remove(hold) // 停妥就放 open 走：它等着的时候拿着 host.lock，停止要等它放手才关得了格子
				if s := <-stopped; s.code != 0 {
					l.fail("没停成，退出 %d：%s", s.code, s.out)
				}
				a := <-done
				if a.code == 0 || !strings.Contains(a.out, "已停止") && !strings.Contains(a.out, "正在停止") {
					l.fail("没摆成：open 等着的时候别处按了停止，它该不成、说正在停或者已停止，实际退出 %d：%s", a.code, a.out)
				}
				if strings.Contains(a.out, "fw ctl ") {
					code, out := l.ctl("find")
					l.fail("别处按了停止，open 还叫人敲命令：%s\n照敲 find，退出 %d：%s", a.out, code, out)
				}
				l.poll("都退了", l.noRun)
			})
		})
	}
}
