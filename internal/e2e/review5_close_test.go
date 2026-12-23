package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// 你关掉一格，就是让它停在那儿等你。里面的程序当场就没了，还是能撤销几秒再没，都一样：裁判来不来得及看见、
// 来不来得及记一笔，都不能改变这个结果。之后谁也不替你开，照话里那一条敲，接着走到合并。
// 能撤销一分钟、又撤销了的，在 Test26ClosePanes。
func TestClosingMeansPauseWhateverTheUndo(t *testing.T) {
	t.Parallel()
	for _, which := range []string{"run", "dev", "plan"} {
		for _, secs := range []int{0, 2} {
			t.Run(fmt.Sprintf("%s，能撤销%d秒", which, secs), func(t *testing.T) {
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
					pid := l.pane(which).Pid
					l.closeFor(which, secs)
					l.poll("里面的程序没了", func() bool { return born(pid) == 0 })
					paused := func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, which) && s.Gate.Check == nil }
					l.until("停在那儿等你", paused)
					l.jobsGone()
					if which != "dev" { // 客户端照常能聊，它的钩子也不该把你关掉的拉起来
						l.say(rule{"text": "关着也能聊"})
						l.untilLog("照常答", 1, func(e entry) bool { return e.Ev == "turn" && e.Text == "关着也能聊" })
					}
					time.Sleep(2 * time.Second)
					if l.pane(which) != nil {
						l.fail("你关掉的 %s，又被开了出来", which)
					}
					if s := l.state(); !paused(s) {
						l.fail("过一会儿就不说在等你了：%+v", s)
					}
					if which == "run" {
						l.must("find")
					} else {
						l.do("reopen", which)
					}
					l.release("评审")
					l.until("接着走", func(s status) bool { return len(s.Held) == 0 })
					l.poll("那一格又开着", func() bool { return l.pane(which) != nil })
					l.merge(expect{})
				})
			})
		}
	}
}

// 格子刚被带回来 Rex 又重启，它就不再跑那条命令（量过，日志里写 already_tried）：格子在，里面什么也没跑。
// 裁判没了，等你按一次找回，就都接上：飞轮和开发各还是一格，接着原来的会话走到合并，没跑成的旧格子不留。
// 开发那一格要是刚换过、Rex 还没存盘就被强杀，那一格是真没了，和你关掉的分不清：照 Test27KilledTooEarly，停下来请你重开，照着按就接上。
func TestPanesRexWouldNotRunAgain(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("要重启的就是 Rex，没跑")
		}
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		l.saved()
		for n, up := 0, true; up; n++ { // 飞轮那一格一跑起来就又重启，直到 Rex 不肯再跑它
			if n == 8 {
				l.fail("没摆成要验的样子：连着重启 %d 次，飞轮那一格每次都又跑起来", n)
			}
			l.stopRex(true)
			l.startRex()
			l.poll("两格都摆回来了", func() bool { return len(l.blocks()) == 2 })
			up = false
			for end := time.Now().Add(5 * time.Second); !up && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				up = !l.noRun()
			}
		}
		if log := read(l.dir + "/server.log"); !strings.Contains(log, "already_tried") {
			l.fail("没摆成要验的样子：飞轮那一格没跑起来，可日志里没有 already_tried：%s", log[max(0, len(log)-2000):])
		}
		l.poll("里面什么也没跑", func() bool { return l.noRun() && l.clientPid() == 0 })
		if code, out := l.ctl("find"); code != 0 {
			l.fail("找不回来：%d %s", code, out)
		}
		up := func(s status) bool { return len(s.Held) == 0 && s.wait() == "deliver" && l.clientPid() != 0 }
		l.until("接着走，或者请你重开", func(s status) bool { return up(s) || slices.Contains(s.Held, "dev") })
		if slices.Contains(l.state().Held, "dev") {
			l.do("reopen", "dev")
		}
		l.until("接着走", up)
		l.onePane()
		l.merge(expect{})
	})
}
