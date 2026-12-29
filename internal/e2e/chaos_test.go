package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 每一种捣乱一个测试。名字前的编号对着 docs/steps/1a-1.md 里的表。
// 最后都走到交付、合并、停掉，再核对那六样（lab.verify 和 lab.settled）。

// oneReturn 是最平常的一件事：第一次评审挑出一条，改掉，过了。
func (l *lab) oneReturn() {
	l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"})
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
}

func did(letter string) func(entry) bool {
	return func(e entry) bool { return e.Ev == "did" && (letter == "" || e.Letter == letter) }
}
func reads(letter, status string) func(entry) bool {
	return func(e entry) bool {
		return e.Ev == "read" && (letter == "" || e.Letter == letter) && (status == "" || e.Status == status)
	}
}

// letterWith 是办掉的、带着某件事的那封信。
func (l *lab) letterWith(item string) string {
	for _, e := range l.log() {
		if e.Ev == "did" && slices.Contains(e.Items, item) {
			return e.Letter
		}
	}
	return ""
}

func (l *lab) inbox(letter string) string { return read(l.mail() + "inbox/" + letter + ".md") }

func Test00Plain(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.open()
		l.merge(expect{})
	})
}

// 杀在敲门前后的哪一下，由 kill_test.go 把每个落点都走一遍；这里三种各挑明一次。
func Test01KilledBeforeKnock(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.arm("judge", "knock", 1) // 第二封信，敲门之前（第一封跟着开场走）
		l.open()
		l.merge(expect{})
		l.wasKilled()
	})
}

// 裁判已经记下送出，客户端还没开始这一轮。等新裁判接手后才准许它读信。
func (l *lab) killWithKnockInFlight() (string, int) {
	l.Helper()
	l.oneReturn()
	l.book("knock", rule{"when": "-", "hold": "路上"})
	l.open()
	l.untilLog("敲门在路上", 1, holding("路上"))
	l.poll("裁判记下送出去了", func() bool { return l.s5Events("sent") > 0 })
	first := l.state().Gate.Letter
	if first == nil || first.State != "knocked" || len(first.Knocks) != 1 || first.Tries != 0 {
		l.fail("没有杀在第一次送出后、确认之前：%+v", first)
	}
	l.killJudge()
	return strconv.Itoa(first.ID), first.Knock
}

func Test02KilledAfterKnock(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		// 用实际的送达期限。换裁判不该耗完三次加速的重试。
		delete(l.spec["ms"].(map[string]int), "lost")
		id, knock := l.killWithKnockInFlight()
		l.release("路上")
		l.untilLog("原来的敲门开始这一轮", 1, began(knock))
		l.merge(expect{})
		l.adopted()
		if l.count(did(id)) != 1 || l.letterWith("fix 意见1") != id || l.s5Events("gate.knock") != 2 {
			l.fail("开工后该只敲一次，只办一次原来的第 %s 封信", id)
		}
	})
}

// 同一个落点，沿用短期限。这一回等三次都判成没送到，才放开迟到的敲门。
func Test02KilledAfterKnockThenNoDoor(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		id, knock := l.killWithKnockInFlight()
		l.expireKnock(id, knock, "路上")
	})
}

func (l *lab) expireKnock(id string, knock int, held string) {
	l.Helper()
	q := l.untilWait("stuck")
	g := l.state().Gate
	if g.Wait == nil || g.Wait.Arg != "nodoor" || g.Letter == nil || strconv.Itoa(g.Letter.ID) != id ||
		g.Letter.Lost != 3 || len(g.Letter.Knocks) != 3 || g.Letter.Tries != 0 {
		l.fail("未送达的三次不能当成办过：%+v %+v", g.Wait, g.Letter)
	}
	l.release(held)
	l.untilLog("被挡住的敲门迟到", 1, began(knock))
	l.untilLog("读到原信已经作废", 1, reads(id, "作废"))
	if w := l.state().Gate.Wait; w == nil || w.ID != q || l.s5Events("gate.knock") != 4 {
		l.fail("开工和三次未送达以后，该停在原来的问题上：%+v", w)
	}
	l.do("decide", strconv.Itoa(q), "keep", "再敲")
	l.merge(expect{stuck: []string{"nodoor"}})
	l.adopted()
	if next := l.letterWith("fix 意见1"); next == "" || next == id || l.count(did(id)) != 0 || l.count(reads(id, "有效")) != 0 || l.count(did(next)) != 1 {
		l.fail("应答后只能照新信办一次，原信 %s，新信 %s", id, next)
	}
}

// 判成没送到、又敲了一次。后一次先到，它办掉；前一次这时才到，读到的是“已办”。
// 两次的暗号都真的在会话里开始过一轮，这封信只办一次。
func Test02FirstKnockArrivesAfterSecond(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("knock", rule{"when": "-", "times": 1, "hold": "路上"})
		l.open()
		l.untilLog("第一次敲门在路上", 1, holding("路上"))
		first := l.state().Gate.Letter
		if l.door == "claude" { // 叫醒过一次，门就没了；说句话又有
			l.say(rule{"text": "在吗"})
		}
		second := l.until("又敲了一次", func(s status) bool { return s.Gate.Letter.ID == first.ID && s.Gate.Letter.Knock != first.Knock }).Gate.Letter
		l.untilLog("后一次先到，开始了一轮", 1, began(second.Knock))
		l.release("路上")
		l.untilLog("前一次也到了", 1, began(first.Knock))
		l.merge(expect{})
		if n := l.count(did(strconv.Itoa(first.ID))); n != 1 {
			l.fail("第 %d 封信办了 %d 次", first.ID, n)
		}
	})
}

// looksFw 是会给每一轮记号的那一版：裁判每看一轮，进去、出来各记一笔（FW_HOME/looks.log，“进 进程号”“出 进程号”），第几笔就是第几轮。
// 认的是主循环里叫一轮轮询的那一句。
func looksFw(t *testing.T) string {
	t.Helper()
	const look = "\t\t\t\tj.tick()\n"
	mark := func(how string) string {
		return `if f, e := os.OpenFile(task.Home+"/looks.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600); e == nil { fmt.Fprintln(f, "` + how + `", os.Getpid()); f.Close() }; `
	}
	return overlayFw(t, "looks", []edit{{"../../cmd/fw/judge.go", look, "\t\t\t\t" + mark("进") + "j.tick(); " + mark("出") + "\n"}})
}

// looks 是裁判到现在走进去过几轮、走出来过几轮。要用 looksFw 那一版。
func (l *lab) looks() (in, out int) {
	text := read(l.home + "/looks.log")
	return strings.Count(text, "进 "), strings.Count(text, "出 ")
}

// fullLook 拿到裁判整轮看过一遍的凭据：手上那一轮先等它走完，再拿住座位锁（它每一轮最后收座位时都要这把锁），
// 等一轮在这以后才走进来的走到锁跟前，放开，等它走出来。光看见它开着锁文件不算：两次看见的可以是同一次等待。
// 走到锁跟前、走完以后，各看一眼 check。
func (l *lab) fullLook(check func()) {
	l.Helper()
	lock := l.tree + "/.fw/dev.lock"
	_, judge := l.runs()
	before, _ := l.looks()
	l.poll("裁判把手上这一轮走完", func() bool { _, out := l.looks(); return out >= before })
	release := l.flock(lock)
	at := 0
	l.poll("裁判新的一轮走到座位锁跟前", func() bool {
		in, out := l.looks()
		at = in
		return in > before && in > out && judge != 0 && waitsAt(judge, lock)
	})
	check()
	release()
	l.poll("这一轮走完", func() bool { _, out := l.looks(); return out >= at })
	check()
}

// 整轮看过的凭据，不能是两次看见同一次等待：裁判走到锁跟前就停住了没醒，锁放开了它也拿不到，
// 一轮没走完，这时不许算看过。现在就是绿的，防退步：改坏表里有“看见锁开着就算整轮看过”那一处。
func TestFullLookWaitsForTheLookToEnd(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(looksFw(t))
		l.r4Idle()
		_, judge := l.runs()
		was := born(judge)
		var woke atomic.Bool
		looked, atLock := 0, 0
		l.fullLook(func() {
			if looked++; looked > 1 {
				return
			}
			_, atLock = l.looks() // 它这会儿正等在锁上，锁还没放开
			if was == 0 || born(judge) != was {
				l.fail("没摆成：裁判换了一个")
			}
			unix.Kill(judge, unix.SIGSTOP)
			time.AfterFunc(2*time.Second, func() {
				woke.Store(true)
				if born(judge) == was {
					unix.Kill(judge, unix.SIGCONT)
				}
			})
		})
		_, out := l.looks()
		if !woke.Load() || out <= atLock {
			l.fail("裁判停在锁跟前没醒，一轮也没走完，就算整轮看过了：出来过 %d 轮，走到锁跟前时已经 %d 轮", out, atLock)
		}
		if looked != 2 {
			l.fail("该看两眼，看了 %d 眼", looked)
		}
		l.settled()
	})
}

// 前一次先到、后一次还在路上：它照前一次办，改到一半的时候裁判不能把手上的信作废；回执写好了、这一轮还没停，
// 也不能就当它办完了往下走。后一次到的时候，信已经办完了。
// 两个时候都把它挡住，让裁判看上好几眼，只从会话那一头看：信箱里那封信写的还是不是“有效”。
func Test02FirstKnockArrivesWhileSecondOnTheWay(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.r4Use(looksFw(t))
		l.oneReturn()
		l.spec["ms"].(map[string]int)["grace"] = 5000 // 钩子晚到，裁判等这么久才自己算它停了：够在中间看清楚
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙", "linger": "写到一半", "filed": "回执写好了"})
		l.book("knock", rule{"when": "-", "times": 1, "hold": "路上"}, rule{"when": "-", "times": 1, "hold": "第二次"})
		l.open()
		l.untilLog("第一次敲门在路上", 1, holding("路上"))
		first := l.state().Gate.Letter
		if l.door == "claude" {
			l.say(rule{"text": "在吗"})
		}
		second := l.until("又敲了一次", func(s status) bool { return s.Gate.Letter.ID == first.ID && s.Gate.Letter.Knock != first.Knock }).Gate.Letter
		l.untilLog("第二次也在路上", 1, holding("第二次"))
		checked := l.count(ev("job"))
		l.release("路上")
		for _, stop := range []string{"写到一半", "回执写好了"} {
			l.untilLog("停在"+stop, 1, holding(stop))
			inbox := fmt.Sprintf("%sinbox/%d.md", l.mail(), first.ID)
			// 要有凭据说明裁判在挡住的这会儿确实整轮看过：有一轮在挡住以后才走进来、走到了座位锁跟前、又走完了
			l.fullLook(func() {
				if text := read(inbox); !strings.Contains(text, "\n状态：有效\n") {
					l.fail("会话还忙着（%s），信就变成了：\n%s", stop, text)
				}
			})
			if l.count(ev("job")) != checked {
				l.fail("会话还忙着（%s），就开始检查了", stop)
			}
			l.release(stop)
		}
		l.release("第二次")
		l.untilLog("后一次也到了", 1, began(second.Knock))
		l.untilWait("deliver")
		l.merge(expect{})
		if n := l.count(did(strconv.Itoa(first.ID))); n != 1 {
			l.fail("第 %d 封信办了 %d 次", first.ID, n)
		}
	})
}

// began 是会话里真的开始了一轮，原文带着这一次敲门的暗号。
func began(knock int) func(entry) bool {
	code := fmt.Sprintf("-k%x]", knock)
	return func(e entry) bool { return e.Ev == "turn" && strings.Contains(e.Text, code) }
}

func Test03KilledAfterReceived(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "silent"}, rule{"when": "fix 意见1", "code": "乙"})
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "silent", "hold": "看着信"}, rule{"when": "fix 意见1", "code": "乙"})
		l.open()
		l.untilLog("收到了，还没办", 1, holding("看着信"))
		l.killJudge()
		l.release("看着信")
		l.merge(expect{})
		l.adopted()
	})
}

// adopted 裁判换过一个，会话还是原来那个：没重开，也没另开。
func (l *lab) adopted() {
	l.Helper()
	if n := l.count(ev("open")); n != 1 {
		l.fail("旧会话还活着，该认领，却开了 %d 次", n)
	}
}

// 收到了还没办，会话自己崩了：接着原对话重开，再送一次。
func Test03ClientCrashes(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "crash"}, rule{"when": "fix 意见1", "code": "乙"})
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
		l.open()
		l.merge(expect{})
		if l.count(func(e entry) bool { return e.Ev == "open" && e.Resumed }) == 0 {
			l.fail("会话崩了，没有接着原对话重开")
		}
	})
}

// 7 号信作废、8 号信写好以后，7 号的敲门才到。
func Test04OldKnockArrivesLate(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "丙"})
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}}, rule{"when": "乙|", "open": []string{"意见1"}})
		l.book("knock", rule{"when": "-", "times": 1, "hold": "晚到"})
		l.open()
		l.untilLog("第二次敲门在路上", 1, holding("晚到"))
		old := strconv.Itoa(l.state().Gate.Letter.ID)
		l.say(rule{"text": "顺手改一下", "code": "乙"}) // 代码变了，这封信过期
		s := l.until("换了一封新信", func(s status) bool { return s.Gate.Letter != nil && strconv.Itoa(s.Gate.Letter.ID) != old })
		if !strings.Contains(l.inbox(old), "状态：作废") {
			l.fail("旧信没有改成作废：%s", l.inbox(old))
		}
		l.release("晚到")
		l.untilLog("旧的敲门到了", 1, reads(old, "作废"))
		l.merge(expect{})
		if l.count(did(old)) != 0 || l.count(did(strconv.Itoa(s.Gate.Letter.ID))) != 1 {
			l.fail("该只办新信 %d，不办旧信 %s", s.Gate.Letter.ID, old)
		}
	})
}

// 敲门在排队，你正让它改代码；这一轮一停，敲门的那一轮紧跟着就开始，裁判还没来得及看。
// 一轮开始的钩子挡着它，趁这一下信要先改成作废。
func Test04QueuedKnockRightAfterEdit(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) { l.queuedAfterEdit(1500) })
}

// 同上，但是对话记录先写了，钩子慢了半拍：裁判先从记录里看到这一轮，也不能因此放过旧信。
func Test04SlowStartHook(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn-hooks", rule{"when": "-", "hooks": []string{"slow-start"}})
		l.queuedAfterEdit(50)
	})
}

func (l *lab) queuedAfterEdit(poll int) {
	l.Helper()
	l.spec["ms"] = map[string]int{"poll": poll, "grace": 3000, "lost": 20000, "hook": 10000}
	l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "丙"})
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}}, rule{"when": "乙|", "open": []string{"意见1"}})
	l.book("knock", rule{"when": "-", "times": 1, "hold": "路上"})
	l.open()
	l.untilLog("敲门在路上", 1, holding("路上"))
	old := strconv.Itoa(l.state().Gate.Letter.ID)
	l.say(rule{"text": "改成乙", "code": "乙", "hold": "忙着"})
	l.untilLog("会话正忙", 1, holding("忙着"))
	l.release("路上")
	time.Sleep(100 * time.Millisecond)
	l.release("忙着")
	l.untilLog("旧的敲门轮到了", 1, reads(old, ""))
	if l.count(reads(old, "作废")) != 1 {
		l.fail("代码已经变了，读到的 %s 号信还是有效的", old)
	}
	l.merge(expect{})
}

func Test05UserKeepsTalking(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}, "hold": "评审"})
		l.open()
		l.untilLog("评审在跑", 1, holding("评审"))
		for i := range 5 {
			l.say(rule{"text": fmt.Sprintf("问一句 %d，顺便提到 [飞轮 T1-1-abcd]", i)})
		}
		l.untilLog("五句都答了，没等评审", 5, func(e entry) bool { return e.Ev == "turn" && strings.HasPrefix(e.Text, "问一句") })
		l.release("评审")
		for i := range 5 {
			l.say(rule{"text": fmt.Sprintf("再问一句 %d", i)})
			time.Sleep(30 * time.Millisecond)
		}
		l.merge(expect{})
	})
}

func Test06Hooks(t *testing.T) {
	t.Parallel()
	for name, hooks := range map[string][]string{"晚到": {"late-stop"}, "停下的来两次": {"dup-stop"}, "开始的来两次": {"dup-start"}, "停下的不来": {"drop-stop"},
		"晚到且重复开始": {"dup-start", "late-stop"}, "重复开始缺停止": {"dup-start", "drop-stop"},
		"开始的不来": {"drop-start"}, "都不来": {"drop-start", "drop-stop"}, "停下的先到": {"stop-first"}, "开始的慢半拍": {"slow-start"}} {
		t.Run(name, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				l.oneReturn()
				// 第一次只看不办：通知数错了，两次机会就会少给一次，跑来说它不交回执
				l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "silent"}, rule{"when": "fix 意见1", "code": "乙"})
				l.book("turn-hooks", rule{"when": "-", "hooks": hooks})
				l.open()
				if l.door == "claude" && slices.Contains(hooks, "drop-start") {
					// 挂着等的那种，开始的钩子不来，下一扇门也就没挂上：停下来请你说句话
					q := l.untilWait("stuck")
					l.say(rule{"text": "在"})
					l.untilLog("答了你", 1, func(e entry) bool { return e.Ev == "turn" && e.Text == "在" })
					l.do("decide", strconv.Itoa(q), "keep", "接着来")
					l.merge(expect{stuck: []string{"nodoor"}})
					return
				}
				if slices.Contains(hooks, "dup-start") && (slices.Contains(hooks, "drop-stop") || slices.Contains(hooks, "late-stop")) {
					// 一次完全配对的敲门能凭结尾行结束。第二次开始有歧义，少了停止就不能自动交付。
					// 摆交付页以前问你一次，看过、按了继续就接着走（docs/files.md“最后一道关”，模型 Last）
					l.until("停下来请你看一眼开发那一格", func(s status) bool { return slices.Equal(s.Held, []string{"hook"}) && s.wait() == "" })
					l.do("resume")
				}
				if slices.Contains(hooks, "late-stop") {
					l.untilWait("deliver")
					l.release("late-stop") // 全都办完了，停下的钩子这时才到
					time.Sleep(300 * time.Millisecond)
				}
				l.merge(expect{})
			})
		})
	}
}

// 上一轮停下的钩子，晚到了下一轮改到一半的时候：不能把这一轮当成停了。
func Test06LateStopDuringNextTurn(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙", "linger": "写到一半"})
		l.book("turn-hooks", rule{"when": "-", "times": 1, "hooks": []string{"late-stop"}}) // 只有第一轮的晚到
		l.open()
		l.untilLog("下一轮改到一半", 1, holding("写到一半"))
		l.release("late-stop")
		time.Sleep(400 * time.Millisecond)
		l.release("写到一半")
		l.merge(expect{})
		if n := l.count(did("")); n != 2 {
			l.fail("一共该办两封信，办了 %d 封", n)
		}
	})
}

// 正忙的时候改代码：结论查的是旧的那一份，不能放行。
func Test07CodeChangesWhileChecking(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "丙"})
		l.book("review", rule{"when": "甲|", "times": 1, "hold": "评审"}, rule{"when": "乙|", "open": []string{"意见1"}})
		l.open()
		l.untilLog("评审在跑", 1, holding("评审"))
		l.say(rule{"text": "改成乙", "code": "乙", "linger": "忙着"})
		l.untilLog("已经改成乙，还没停", 1, holding("忙着"))
		l.release("评审") // 评审接着看它那一份，还得是甲
		l.untilLog("甲过了", 1, func(e entry) bool { return e.Ev == "result" && e.Kind == "review" })
		time.Sleep(200 * time.Millisecond)
		l.release("忙着")
		l.merge(expect{})
		if l.letterWith("fix 意见1") == "" {
			l.fail("乙没有查过")
		}
	})
}

// 输入框里留半句话：敲门不打字，半句话还在，接着打完还是完整的一句。
func Test08HalfTypedLine(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有窗格就没有输入框，没跑")
		}
		l.oneReturn()
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}, "hold": "评审"})
		l.open()
		l.untilLog("评审在跑", 1, holding("评审"))
		b := l.pane("dev")
		l.rex("send", "-b", b.ID, "这半句话")
		l.release("评审")
		l.untilLog("意见送到、办了", 2, did(""))
		l.rex("send", "-b", b.ID, "没打完")
		l.rex("send-key", "-b", b.ID, "enter")
		l.untilLog("整句话还在", 1, func(e entry) bool { return e.Ev == "turn" && e.Text == "这半句话没打完" })
		l.merge(expect{})
	})
}

// 暂停时只改测试对应表，又提了新问题。改的那张表记进账：后来放行的那一份查的必须是最后真用的表。
func Test09PausedTableAndQuestion(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "question", "hold": "想着"}, rule{"when": "fix 意见1", "code": "乙"})
		l.book("review", rule{"when": `甲||`, "open": []string{"意见1"}})
		l.open()
		l.untilLog("手上有信", 1, holding("想着"))
		l.do("pause")
		l.editTable(`{"A1.1":"换了一个"}`)
		l.release("想着")
		l.untilLog("提了问题", 1, ev("asked"))
		time.Sleep(300 * time.Millisecond)
		if s := l.state(); s.wait() != "" || s.Gate.Check != nil {
			l.fail("暂停着，不该往下走：%+v", s.Gate)
		}
		l.do("resume")
		q := l.untilWait("question")
		l.do("answer", strconv.Itoa(q), "1")
		l.merge(expect{})
	})
}

// 交付页摆出来以后只改了测试对应表，约定没换：这一份没查过，页要撤下来重查。
func Test09OnlyTableChanged(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.open()
		page := l.untilWait("deliver")
		l.editTable(`{"A1.1":"新加的一条"}`)
		l.until("旧页撤了，摆出新页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID != page })
		l.merge(expect{}) // 放行时核对：查的是改过以后的那张表
	})
}

// 改约定以后，手机上的旧题才写回答复。
func Test10OldQuestionAfterContract(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "contract 2", "code": "乙"}, rule{"when": "start 1", "do": "question"})
		l.open()
		q := l.untilWait("question")
		l.do("contract", "2", "加一条")
		l.refused("answer", strconv.Itoa(q), "1")
		l.refused("contract", "2", "同一版又批了一次")
		l.merge(expect{})
	})
}

// 旧约定的信还在手上，约定换了版，它这才交出问题：不拿旧问题来问你。
func Test10QuestionFromOldContract(t *testing.T) {
	doors(t, oldQuestion)
}

func oldQuestion(t *testing.T, l *lab) {
	l.book("turn", rule{"when": "contract 2", "code": "乙"}, rule{"when": "start 1", "do": "question", "hold": "想着"})
	l.open()
	l.untilLog("手上有信", 1, holding("想着"))
	l.do("contract", "2", "加一条")
	l.release("想着")
	l.untilLog("提了问题", 1, ev("asked"))
	s := l.until("不问你，直接接着走", func(s status) bool { return s.wait() != "" })
	if s.wait() != "deliver" {
		l.fail("拿旧约定下的问题来问你了：%+v", s.Gate.Wait)
	}
	l.merge(expect{})
}

// 检查登记之前杀裁判：检查已经起来了，还没登记自己，裁判就没了。它随后登记、等放行，等不到，
// 自己退；新裁判另起一个。甲这一份真的跑起来的检查只有一次。
func Test11KilledBeforeJobRegisters(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.killedAroundRelease(func() { l.arm("job", "write", 1, "parent") })
	})
}

// 登记好了，裁判在放行之前没了：一样。
func Test11KilledBeforeRelease(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.killedAroundRelease(func() { l.arm("judge", "release", 1) })
	})
}

func (l *lab) killedAroundRelease(arm func()) {
	l.Helper()
	l.oneReturn()
	arm()
	l.open()
	l.merge(expect{})
	l.wasKilled()
	if n := l.count(func(e entry) bool { return e.Ev == "job" && e.Kind == "check" && e.Code == "甲" }); n != 1 {
		l.fail("没放行的那次也跑起来了：甲查了 %d 次", n)
	}
}

func Test12OnlyParentKilled(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("review", rule{"when": "甲|", "times": 1, "hold": "评审", "child": true, "open": []string{"意见1"}}, rule{"when": "甲|", "open": []string{"意见1"}})
		l.open()
		l.untilLog("评审在跑", 1, holding("评审"))
		parent, judge := l.runs()
		l.kill(parent, born(parent))
		l.poll("裁判发现父的没了，自己收干净退了", func() bool { return born(judge) == 0 })
		l.jobsGone()
		if born(l.clientPid()) == 0 {
			l.fail("会话也被带走了")
		}
		l.say(rule{"text": "还在吗"}) // 有动静了，谁先看到谁拉起来
		l.merge(expect{})
	})
}

// jobsGone 起过的检查、它们自己起的子进程，一个都不在了。
func (l *lab) jobsGone() {
	l.Helper()
	l.poll("检查都收干净了", func() bool {
		return l.count(func(e entry) bool {
			return (e.Ev == "job" || e.Ev == "child") && born(e.Pid) == e.Born
		}) == 0
	})
}

func Test13BothKilled(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("review", rule{"when": "甲|", "times": 1, "hold": "评审", "child": true, "open": []string{"意见1"}}, rule{"when": "甲|", "open": []string{"意见1"}})
		l.open()
		l.untilLog("评审在跑", 1, holding("评审"))
		lock := l.home + "/tasks/" + l.task + "/run.lock"
		had := map[int]string{} // 父子都在的时候，它们以外的都是谁
		parent, judge := l.runs()
		for _, p := range l.procs() {
			if p.Pid != parent && p.Pid != judge {
				had[p.Pid] = p.Args
			}
		}
		l.killBoth()
		leaked := heldBy(lock, had)
		if code, out := l.ctl("find"); code != 0 {
			if len(leaked) > 0 {
				l.fail("找不回来：%d %s；run.lock 漏给了子进程，父子都没了，拿着它的是 %q", code, out, leaked)
			}
			l.fail("找不回来：%d %s；没有哪个子进程拿着 run.lock", code, out)
		}
		l.merge(expect{})
	})
}

// heldBy 是这几个进程里谁开着这个文件。
func heldBy(path string, among map[int]string) (all []string) {
	out, _ := exec.Command("lsof", "-t", path).Output()
	for _, f := range strings.Fields(string(out)) {
		if pid, _ := strconv.Atoi(f); among[pid] != "" {
			all = append(all, fmt.Sprintf("%d %s", pid, among[pid]))
		}
	}
	return all
}

// 父子都杀，没人去找：会话里一有动静就拉起来。
func Test13RevivedByHook(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"}, rule{"when": "fix 意见1", "code": "乙"})
		l.open()
		l.untilLog("在干活", 1, holding("干着"))
		l.killBoth()
		l.release("干着")
		l.merge(expect{})
	})
}

func Test14SecondRun(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}, "hold": "评审"})
		l.open()
		l.untilLog("评审在跑", 1, holding("评审"))
		parent, judge := l.runs()
		args, env := l.sameRun()
		for range 3 {
			c := exec.Command(l.fw, args...)
			c.Env = append(l.env(), env...)
			done := make(chan error, 1)
			l.ok(c.Start())
			go func() { done <- c.Wait() }()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				c.Process.Kill()
				l.fail("第二份没有自己退")
			}
		}
		if p, j := l.runs(); p != parent || j != judge {
			l.fail("第一份被换掉了：%d %d 变成 %d %d", parent, judge, p, j)
		}
		// 只杀父的，裁判还拿着锁的这一小会儿，又来一份：前后脚，也只能有一个
		l.kill(parent, born(parent))
		if l.host == "rex" {
			l.againInPane("再来一份", args, env)
		} else {
			c := exec.Command(l.fw, args...)
			c.Env = append(l.env(), env...)
			c.Start()
			go c.Wait()
		}
		l.release("评审")
		l.poll("旧的裁判退了", func() bool { return born(judge) == 0 })
		l.ctl("find") // 第二份要是看到锁就走了，得有动静才有人拉起来
		l.merge(expect{})
	})
}

func Test15PaneClosedThenFound(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有窗格可关，没跑")
		}
		l.oneReturn()
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}, "hold": "评审"})
		l.open()
		l.untilLog("评审在跑", 1, holding("评审"))
		l.closePane("run")
		l.until("等于暂停", func(s status) bool { return slices.Contains(s.Held, "run") && s.Gate.Check == nil })
		l.jobsGone()
		l.say(rule{"text": "关着也能聊"})
		l.untilLog("照常答", 1, func(e entry) bool { return e.Ev == "turn" && e.Text == "关着也能聊" })
		time.Sleep(300 * time.Millisecond)
		if l.pane("run") != nil {
			l.fail("你关掉的，钩子不该拉起来")
		}
		if code, out := l.ctl("find"); code != 0 {
			l.fail("找不回来：%d %s", code, out)
		}
		l.release("评审")
		l.until("接着走", func(s status) bool { return len(s.Held) == 0 })
		if l.pane("run") == nil {
			l.fail("没有重新开出那一格")
		}
		l.merge(expect{})
	})
}

// 两格都关了、整个会话都关了，按“找回”也要能回来；开发那一格照它说的重开。
func Test15EverythingClosed(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"两格", "整个会话"} {
		t.Run(what, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				if l.host != "rex" {
					t.Skip("没有窗格可关，没跑")
				}
				l.oneReturn()
				l.book("review", rule{"when": "甲|", "open": []string{"意见1"}, "hold": "评审"})
				l.open()
				l.untilLog("评审在跑", 1, holding("评审"))
				run, dev := l.pane("run"), l.pane("dev")
				if what == "整个会话" {
					l.rex("kill", run.Session)
				} else { // 会话里留一格别的，免得关完两格会话也没了
					l.rex("window", "new", "别的", "-s", run.Session, "--focus=false", "--json", "--", "/bin/sleep", "300")
					l.rex("block", "close", dev.ID)
					l.rex("block", "close", run.ID)
				}
				l.poll("都收干净了", func() bool { return l.noRun() && l.clientPid() == 0 })
				l.jobsGone()
				if code, out := l.ctl("find"); code != 0 {
					l.fail("找不回来：%d %s", code, out)
				}
				l.release("评审")
				l.until("走到交付，或者请你重开", func(s status) bool {
					return len(s.Held) == 0 && s.wait() == "deliver" || slices.Contains(s.Held, "dev")
				})
				if slices.Contains(l.state().Held, "dev") {
					l.do("reopen", "dev")
				}
				l.merge(expect{})
			})
		})
	}
}

// 关格子之前自己按过暂停的，找回来还是暂停着。
func Test15PausedStaysPaused(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有窗格可关，没跑")
		}
		l.oneReturn()
		l.open()
		l.do("pause")
		l.closePane("run")
		l.until("两样都记着", func(s status) bool { return slices.Contains(s.Held, "run") && slices.Contains(s.Held, "user") })
		l.ctl("find")
		s := l.until("那一格回来了", func(s status) bool { return !slices.Contains(s.Held, "run") })
		if !slices.Contains(s.Held, "user") {
			l.fail("你按的暂停被解开了：%v", s.Held)
		}
		l.do("resume")
		l.merge(expect{})
	})
}

// 你插话，它只答了你，没办信：同一封信再送一次。插话真的在两次读信之间处理了。
func Test16SameLetterAgainAfterChat(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "silent", "hold": "看着信"}, rule{"when": "fix 意见1", "code": "乙"})
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
		l.open()
		l.untilLog("收到了", 1, holding("看着信"))
		l.say(rule{"text": "先答我"})
		l.release("看着信")
		l.merge(expect{})
		n := l.letterWith("fix 意见1")
		var order []string
		for _, e := range l.log() {
			switch {
			case e.Ev == "read" && e.Letter == n && e.Status == "有效":
				order = append(order, "读信")
			case e.Ev == "turn" && e.Text == "先答我":
				order = append(order, "插话")
			case e.Ev == "turn-end" && e.Do == "chat":
				order = append(order, "答完")
			}
		}
		if strings.Join(order, " ") != "读信 插话 答完 读信" {
			l.fail("该是同一封信读两次，中间答了你一句；实际是：%v", order)
		}
	})
}

// 返工：只解释，不改代码。不算没进展，页重新摆出来，等你点头。
func Test17ReworkExplained(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"}, rule{"when": "rework", "do": "explain"})
		l.open()
		page := l.untilWait("deliver")
		l.do("rework", strconv.Itoa(page), "按钮再大一点")
		next := l.until("换了一页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID != page }).Gate.Wait.ID
		l.refused("merge", strconv.Itoa(next)) // 没点头
		l.ackAll(next)
		l.merge(expect{})
	})
}

// ackAll 把页上的返工逐条点掉。
func (l *lab) ackAll(page int) {
	l.Helper()
	for id := range l.state().Gate.Rework {
		l.do("ack", strconv.Itoa(page), id)
	}
}

func Test18TalkDuringRework(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"}, rule{"when": "rework", "times": 1, "do": "silent", "hold": "返工中"}, rule{"when": "rework", "code": "丙"})
		l.open()
		page := l.untilWait("deliver")
		l.do("rework", strconv.Itoa(page), "按钮再大一点")
		l.untilLog("在返工", 1, holding("返工中"))
		l.say(rule{"text": "左边那个也看看"})
		l.release("返工中")
		next := l.until("换了一页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID != page }).Gate.Wait.ID
		l.ackAll(next)
		l.merge(expect{})
	})
}

// 旧信把它敲醒时，新信已经写好：约定换了版，它醒来先看到的是作废。
func Test19WokenByOldLetter(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"})
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
		l.book("knock", rule{"when": "-", "times": 1, "hold": "晚到"})
		l.open()
		l.untilLog("敲门在路上", 1, holding("晚到"))
		old := l.state().Gate.Letter.ID
		l.do("contract", "2", "多了一条")
		s := l.until("新信写好了", func(s status) bool { return s.Gate.Letter != nil && s.Gate.Letter.ID > old })
		l.release("晚到")
		l.untilLog("读到的是作废", 1, reads(strconv.Itoa(old), "作废"))
		l.merge(expect{})
		if n := l.letterWith("contract 2"); n != strconv.Itoa(s.Gate.Letter.ID) || n != l.letterWith("fix 意见1") {
			l.fail("新信 %d 该把没办完的都带上", s.Gate.Letter.ID)
		}
	})
}

func Test20HoldThenResume(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "do": "question"}, rule{"when": "start 1", "code": "甲"})
		l.open()
		q := l.untilWait("question")
		l.do("answer", strconv.Itoa(q), "2") // 先停下
		l.until("停着", func(s status) bool { return slices.Contains(s.Held, "user") })
		l.refused("answer", strconv.Itoa(q), "1")
		l.do("resume")
		again := l.untilWait("question")
		if again == q {
			l.fail("重新摆出来的题没有换号")
		}
		l.refused("answer", strconv.Itoa(q), "1") // 旧题号
		l.do("answer", strconv.Itoa(again), "1")
		l.merge(expect{})
	})
}

// 代码从甲改成乙、查过、又退回甲：甲要重新查。
func Test21BackToOldCode(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "甲"})
		l.book("review", rule{"when": "乙|", "open": []string{"意见1"}})
		l.open()
		l.untilWait("deliver") // 甲过了
		l.say(rule{"text": "改成乙", "code": "乙"})
		l.untilLog("乙没过，又改回甲", 1, func(e entry) bool { return e.Ev == "did" && slices.Contains(e.Items, "fix 意见1") })
		l.merge(expect{})
		if n := l.count(func(e entry) bool { return e.Ev == "result" && e.Kind == "review" && e.Code == "甲" }); n != 2 {
			l.fail("甲该查两次，查了 %d 次", n)
		}
	})
}

// 停掉的检查后来才出结果：结果已经写好、完成的标记也有了，照样不收。
func Test22StoppedCheckReportsLate(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"})
		l.book("check", rule{"when": "甲|", "times": 1, "fails": []string{"检查迟到"}, "linger": "写完了"})
		l.open()
		l.untilLog("结果写好了，人还没走", 1, holding("写完了"))
		out := ""
		for _, e := range l.log() {
			if e.Ev == "job" && e.Kind == "check" {
				out = e.Out
			}
		}
		l.do("pause")
		l.jobsGone()
		l.write(out+"/ok", "") // 以前靠它认“正常走完”，现在认登记：补上也不能当真
		l.do("resume")
		l.merge(expect{dropped: []string{"检查迟到"}})
		if l.letterWith("fix 检查迟到") != "" {
			l.fail("收下了停掉的那次的结果")
		}
	})
}

func (l *lab) outOf(e entry) string {
	for _, raw := range strings.Split(read(l.dev+"/log.jsonl"), "\n") {
		if strings.Contains(raw, fmt.Sprintf(`"t":%d`, e.T)) {
			_, rest, _ := strings.Cut(raw, `"out":"`)
			dir, _, _ := strings.Cut(rest, `"`)
			return dir
		}
	}
	return ""
}

// 上一道题的答复、旧交付页上的合并，后来才到。
func Test23LateDecisions(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "word", "code": "丁"}, rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"}, rule{"when": "意见1", "code": "丙"})
		l.book("review", rule{"when": "丁|"}, rule{"when": "", "open": []string{"意见1"}})
		// 甲、乙、丙都挂着同一条：第一次没进展升档，第二次来问你
		l.open()
		first := l.untilWait("stuck")
		l.do("decide", strconv.Itoa(first), "keep", "换个办法")
		l.refused("decide", strconv.Itoa(first), "keep", "又点了一次")
		page := l.untilWait("deliver")
		l.refused("decide", strconv.Itoa(first), "fresh")
		l.say(rule{"text": "再改一下", "code": "戊"})
		l.book("review", rule{"when": "戊|"})
		next := l.until("旧页撤了，摆出新页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID != page }).Gate.Wait.ID
		l.refused("merge", strconv.Itoa(page))
		l.refused("rework", strconv.Itoa(page), "旧页上的返工")
		if s := l.state(); s.Gate.Done || s.Gate.Wait.ID != next {
			l.fail("旧页上的动作生效了")
		}
		l.merge(expect{sessions: 2, stuck: []string{"noprogress"}})
	})
}

func Test24MergeBeforeAck(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"}, rule{"when": "rework", "code": "丙"})
		l.open()
		page := l.untilWait("deliver")
		l.do("rework", strconv.Itoa(page), "一")
		second := l.until("第二页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID != page }).Gate.Wait.ID
		l.refused("merge", strconv.Itoa(second))
		l.ackAll(second)
		l.say(rule{"text": "又动了代码", "code": "丁"}) // 点过的头只对那一份有效
		third := l.until("第三页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID > second }).Gate.Wait.ID
		l.refused("merge", strconv.Itoa(third))
		l.ackAll(third)
		l.merge(expect{})
	})
}

// 暂停时额度用完，再按继续：还得等额度。
func Test25QuotaWhilePaused(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "do": "quota", "hold": "干着"}, rule{"when": "start 1", "code": "甲"})
		l.open()
		l.untilLog("在干活", 1, holding("干着"))
		l.do("pause")
		l.release("干着")
		l.until("暂停着，又记下额度用完", func(s status) bool { return s.Gate.Quota && slices.Contains(s.Held, "user") })
		l.do("resume")
		time.Sleep(400 * time.Millisecond)
		if s := l.state(); !s.Gate.Quota || l.count(reads("", "")) != 1 {
			l.fail("额度没恢复就接着送了：%+v", s.Gate)
		}
		l.do("quota", "back")
		l.merge(expect{})
	})
}

// 三种窗格各关一次，再撤销一次。
func Test26ClosePanes(t *testing.T) {
	t.Parallel()
	for _, which := range []string{"run", "dev", "plan"} {
		t.Run(which, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				if l.host != "rex" {
					t.Skip("没有窗格可关，没跑")
				}
				l.oneReturn()
				l.book("review", rule{"when": "甲|", "open": []string{"意见1"}, "hold": "评审"})
				l.spec["plan"] = map[string]any{"door": l.door, "command": []string{built.fake, "client", "--lab", l.dir + "/plan", "--door", l.door}}
				l.open()
				l.untilLog("评审在跑", 1, holding("评审"))
				l.poll("规划那一格也开着", func() bool { return l.pane("plan") != nil })
				before := l.pane(which)
				undo := l.closePane(which)
				s := l.until("停下来等你", func(s status) bool { return slices.Contains(s.Held, which) })
				if !s.NeedsYou || s.Gate.Check != nil {
					l.fail("关了 %s，该停下来等你：%+v", which, s)
				}
				l.jobsGone()
				undo()
				l.until("撤销了，接着来", func(s status) bool { return len(s.Held) == 0 })
				if b := l.pane(which); b == nil || b.Pid != before.Pid {
					l.fail("撤销以后该还是原来那个程序：%+v，原来 %+v", b, before)
				}
				l.release("评审")
				l.merge(expect{})
			})
		})
	}
}

// 关掉开发那一格，不撤销，让飞轮重新开：接着原对话。
func Test26ReopenDev(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有窗格可关，没跑")
		}
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		l.closePane("dev")
		l.until("停下来等你", func(s status) bool { return slices.Contains(s.Held, "dev") })
		l.do("reopen", "dev")
		l.until("接着来", func(s status) bool { return len(s.Held) == 0 })
		l.poll("那一格又开着", func() bool { return l.pane("dev") != nil })
		l.merge(expect{})
	})
}

func Test27RestartRex(t *testing.T) {
	t.Parallel()
	for name, hard := range map[string]bool{"正常重启": false, "强杀": true} {
		for _, when := range []string{"在写", "在查", "等你", "敲了没到"} {
			t.Run(name+"_"+when, func(t *testing.T) {
				doors(t, func(t *testing.T, l *lab) {
					if l.host != "rex" {
						t.Skip("要重启的就是 Rex，没跑")
					}
					l.oneReturn()
					switch when {
					case "在写":
						l.book("turn", rule{"when": "start 1", "times": 1, "do": "silent", "hold": "这里"}, rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"})
					case "在查":
						l.book("review", rule{"when": "甲|", "times": 1, "hold": "这里"}, rule{"when": "甲|", "open": []string{"意见1"}})
					case "敲了没到":
						l.spec["ms"] = map[string]int{"poll": 50, "grace": 500, "lost": 8000, "hook": 5000} // 重启前别先判成没送到
						l.book("knock", rule{"when": "-", "times": 1, "hold": "这里"})
					}
					l.open()
					if when == "等你" {
						l.untilWait("deliver")
					} else {
						l.untilLog(when, 1, holding("这里"))
					}
					if hard { // 实测：格子开了不到一秒左右，Rex 还没存好盘，这时强杀，程序可能带不回来。那种见下一个测试
						time.Sleep(2500 * time.Millisecond)
					}
					l.stopRex(hard)
					time.Sleep(200 * time.Millisecond)
					l.startRex()
					l.poll("Rex 把它带回来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
					l.merge(expect{})
				})
			})
		}
	}
}

// 格子刚开就强杀 Rex：它可能来不及存盘，只剩空 shell，甚至整格都没了。
// 飞轮那一格没带回来，按“找回”接上；开发那一格没了，和你关掉的分不清，会停下来请你重开，照着按就接上。
func Test27KilledTooEarly(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("要重启的就是 Rex，没跑")
		}
		l.oneReturn()
		l.open()
		l.untilLog("会话开了", 1, ev("open"))
		l.stopRex(true)
		time.Sleep(200 * time.Millisecond)
		l.startRex()
		time.Sleep(2 * time.Second)
		if _, j := l.runs(); j == 0 {
			if code, out := l.ctl("find"); code != 0 {
				l.fail("找不回来：%d %s", code, out)
			}
		}
		l.until("走到交付，或者请你重开", func(s status) bool {
			return s.wait() == "deliver" || slices.Contains(s.Held, "dev")
		})
		if slices.Contains(l.state().Held, "dev") {
			l.do("reopen", "dev")
		}
		l.merge(expect{sessions: -1}) // 会话还没来得及报上编号就没了，只能新开，一个两个都对
	})
}

// ---- 表里没有、但规则里有的，在真流程里各走一遍 ----

func Test30Appeal(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		verify, appeal rule
		decide         string
		dropped        []string
	}{
		"撤回":     {rule{"proof": "成立"}, rule{"kept": false}, "", []string{"意见1"}},
		"坚持_听评审": {rule{"proof": "成立"}, rule{"kept": true}, "review", nil},
		"坚持_听开发": {rule{"proof": "成立"}, rule{"kept": true}, "dev", []string{"意见1"}},
		"核对不了":   {rule{"proof": "核对不了"}, nil, "dev", []string{"意见1"}},
		"不成立":    {rule{"proof": "不成立"}, nil, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "dispute", "issue": "意见1"}, rule{"when": "意见1", "code": "乙"})
				l.book("review", rule{"when": "甲|", "times": 1, "open": []string{"意见1"}}, rule{"when": "", "open": nil})
				l.book("verify", c.verify)
				if c.appeal != nil {
					l.book("appeal", c.appeal)
				}
				l.open()
				if c.decide != "" {
					q := l.untilWait("dispute")
					l.do("decide", strconv.Itoa(q), c.decide)
				}
				l.merge(expect{dropped: c.dropped})
				if c.decide == "review" && l.letterWith("ruled 意见1") == "" {
					l.fail("你定过听评审的，信里没标")
				}
			})
		})
	}
}

func Test31Segments(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.spec["segments"] = 2
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "start 2", "code": "乙"}, rule{"when": "fix 意见1", "code": "丙"})
		l.book("review", rule{"when": "乙||段3", "open": []string{"意见1"}})
		l.open()
		l.merge(expect{sessions: 2})
	})
}

// 检查一条都没改好，升一档还是一样，来问你；你让它换新会话。卡住的时机也要对：第三次还是同一个错才问你。
func Test32NoProgress(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "word", "code": "好了"}, rule{"when": "start 1", "code": "甲"})
		l.book("check", rule{"when": "好了|"}, rule{"when": "", "fails": []string{"检查a"}})
		l.open()
		q := l.untilWait("stuck")
		checks := l.count(func(e entry) bool { return e.Ev == "result" && e.Kind == "check" })
		opened := l.count(func(e entry) bool { return e.Ev == "open" && !e.Resumed })
		if checks != 3 || opened != 2 {
			l.fail("该在第 3 次检查、升过一档以后来问你；实际查了 %d 次、开了 %d 个会话", checks, opened)
		}
		l.do("decide", strconv.Itoa(q), "fresh", "从头想")
		l.merge(expect{sessions: 3, stuck: []string{"noprogress"}})
	})
}

func Test33NoReceipt(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "word", "code": "甲"}, rule{"when": "start 1", "do": "silent"})
		l.open()
		q := l.untilWait("stuck")
		if n := l.count(reads("", "有效")); n != 2 {
			l.fail("该给两次机会，给了 %d 次", n)
		}
		l.do("decide", strconv.Itoa(q), "keep", "写回执")
		l.merge(expect{stuck: []string{"noreceipt"}})
	})
}

// 敲门一直送不到：排队的那种连着三次没到才来问你；挂着等的那种，叫醒一次没接住门就没了。
func Test34NoDoor(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		lose := map[string]int{"claude": 1, "codex": 3}[l.door]
		l.book("knock", rule{"when": "-", "times": lose, "do": "lose"})
		l.open()
		q := l.untilWait("stuck")
		if n := l.count(func(e entry) bool { return e.Ev == "knocked" && e.Do == "lose" }); n != lose {
			l.fail("到问你的时候，真送丢了 %d 次，该是 %d 次", n, lose)
		}
		if n := l.count(reads("", "有效")); n != 1 { // 只有开工那封读到了
			l.fail("没门可敲之前，读到了 %d 封有效的信", n)
		}
		l.say(rule{"text": "在"}) // 随便说一句，门就又有了
		l.do("decide", strconv.Itoa(q), "keep", "再敲")
		l.merge(expect{stuck: []string{"nodoor"}})
	})
}

// 按了 Esc：那一分钟留给你说话，到了再接着敲。这期间你说的话照常答，信和检查都等它过去。
func Test35Esc(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "esc", "code": "半截"}, rule{"when": "fix 意见1", "code": "乙"})
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}}, rule{"when": "半截|", "open": []string{"意见1"}})
		l.open()
		l.untilLog("按了 Esc", 1, func(e entry) bool { return e.Ev == "turn-end" && e.Do == "esc" })
		l.say(rule{"text": "刚按了 Esc"})
		l.merge(expect{})
		var esc, talk int64
		for _, e := range l.log() {
			switch {
			case e.Ev == "turn-end" && e.Do == "esc":
				esc = e.T
			case e.Ev == "turn" && e.Text == "刚按了 Esc":
				talk = e.T
			case esc != 0 && (e.Ev == "knocked" || e.Ev == "job") && time.Duration(e.T-esc) < 450*time.Millisecond:
				l.fail("Esc 以后 %v 就%s了，没等那一分钟", time.Duration(e.T-esc), map[string]string{"knocked": "敲门", "job": "开查"}[e.Ev])
			}
		}
		if talk == 0 || talk < esc {
			l.fail("Esc 以后你说的话没人答")
		}
	})
}

// 检查写不出合格的结果：不算过，也不算没过，再跑一次还不行就找你。
func Test36BrokenCheck(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"})
		l.book("check", rule{"when": "甲|", "times": 1, "garbage": "half"}, rule{"when": "甲|", "times": 1, "garbage": "empty"})
		l.open()
		s := l.until("停下来找你", func(s status) bool { return slices.Contains(s.Held, "jobs") })
		if !s.NeedsYou {
			l.fail("没说要你管：%+v", s)
		}
		l.do("resume")
		l.merge(expect{})
	})
}

// 现状删了能重算，一个字不差；半行事件当没发生过。
func Test37StateRebuilt(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.open()
		page := l.untilWait("deliver")
		l.do("rework", strconv.Itoa(page), "再大一点")
		l.until("第二页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID != page })
		l.killBoth()
		dir := l.home + "/tasks/" + l.task
		before := read(dir + "/state.json")
		f, err := os.OpenFile(dir+"/events.jsonl", os.O_APPEND|os.O_WRONLY, 0o600)
		l.ok(err)
		f.WriteString(`{"seq": 99999, "kind": "merge", "da`)
		f.Close()
		l.ok(os.Remove(dir + "/state.json"))
		// 父子都死了：现状是重算出来的最后快照，要标明 snapshot；没出过故障，就不该有 failure。
		// 其余照旧一项一项比，重放出的业务现状一样不差。
		_, after := l.ctl("state")
		var got, want map[string]any
		l.ok(json.Unmarshal([]byte(after), &got))
		l.ok(json.Unmarshal([]byte(before), &want))
		if got["snapshot"] != true {
			l.fail("裁判父子都没了，现状却没标成最后快照：\n%s", after)
		}
		if f, ok := got["failure"]; ok {
			l.fail("没出过故障，现状里却有 failure：%v", f)
		}
		delete(got, "snapshot")
		if !reflect.DeepEqual(got, want) {
			l.fail("重算出来的不一样：\n%s\n原来：\n%s", after, before)
		}
		for i, line := range strings.Split(strings.TrimSpace(read(dir+"/events.jsonl")), "\n") {
			var e struct {
				Seq  int
				Kind string
				Data map[string]json.RawMessage
			}
			if json.Unmarshal([]byte(line), &e) != nil {
				continue // 最后那半行
			}
			if e.Seq != i+1 || e.Kind == "" || e.Data["gate"] != nil {
				l.fail("第 %d 行不是一件事：%s", i+1, line)
			}
		}
		l.ctl("find")
		l.ackAll(l.untilWait("deliver"))
		l.merge(expect{})
	})
}

// 连着按两次停、停掉以后再按别的：都有回话，不会干等。
func Test39StopTwice(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.open()
		l.untilWait("deliver")
		for i := range 3 {
			start := time.Now()
			if code, out := l.ctl("stop"); code != 0 || time.Since(start) > 5*time.Second {
				l.fail("第 %d 次停：%d %s，等了 %v", i+1, code, out, time.Since(start))
			}
		}
		l.refused("merge", "1")
		l.settled()
	})
}

// 你每说一句话，钩子都要先问一声裁判。不能让你等到它下一次看。
func Test40TalkIsNotDelayed(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.spec["ms"] = map[string]int{"poll": 2000, "grace": 3000, "lost": 5000, "hook": 10000}
		l.book("review", rule{"when": "甲|", "open": []string{"意见1"}, "hold": "评审"})
		l.open()
		l.untilLog("评审在跑", 1, holding("评审"))
		for i := range 5 {
			l.say(rule{"text": fmt.Sprintf("问一句 %d", i)})
			time.Sleep(170 * time.Millisecond)
		}
		l.untilLog("都答了", 5, func(e entry) bool { return e.Ev == "turn" && strings.HasPrefix(e.Text, "问一句") })
		var took []int
		for _, e := range l.log() {
			if e.Ev == "turn" && strings.HasPrefix(e.Text, "问一句") {
				took = append(took, e.Ms)
			}
		}
		slices.Sort(took)
		if took[2] > 700 { // 机器忙的时候个别会慢，看中间那个
			l.fail("隔两秒才看一次，说句话也跟着等：%v 毫秒", took)
		}
		l.release("评审")
		l.merge(expect{})
	})
}

// 没指明连哪个 Rex，一律不跑。
func Test38RefusesUnnamedServer(t *testing.T) {
	t.Parallel()
	l := newLab(t, "claude", "none")
	b := `{"name":"x","tree":"` + l.tree + `","dev":{"door":"claude","command":["true"]}}`
	l.write(l.dir+"/spec.json", b)
	// 开任务必须写明用哪个服务。别的命令用这件事自己记下的那个，见 TestTaskUsesTheServerItWasOpenedOn
	calls := l.watchRex() // 万一退回了 rex 自己的默认，也碰不到真有人在用的那个
	c := exec.Command(l.fw, "ctl", "open", "T1", l.dir+"/spec.json")
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + l.dir + "/user", "FW_HOME=" + l.home, "FW_REX=" + l.rexBin}
	out, err := c.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "REX_SERVER") {
		l.fail("没设 REX_SERVER 就开任务，该报错，说清缺什么：%v %s", err, out)
	}
	if n := len(calls()); n != 0 {
		l.fail("没设 REX_SERVER，还是叫了 rex %d 次", n)
	}
	if left := l.procs(); len(left) > 0 {
		l.fail("报错以后还留着：%v", left)
	}
}
