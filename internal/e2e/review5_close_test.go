package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// 你关掉一格，就是让它停在那儿等你。里面的程序当场就没了，还是能撤销几秒再没，都一样：裁判来不来得及看见、
// 来不来得及记一笔，都不能改变这个结果。之后谁也不替你开，你敲那一条，接着走到合并。
// 能撤销一分钟、又撤销了的，在 Test26ClosePanes。
// 今天只有“run，能撤销0秒”不对，另外五格今天就过，是防退步：Held 里不记是哪一格（或者当成格子没了自己重开），五格都红。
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
					if which != "run" {
						l.r4Use(blindFw(t)) // 下面要数裁判又看了几眼
					}
					l.open()
					l.untilLog("评审在跑", 1, holding("评审"))
					l.poll("规划那一格也开着", func() bool { return l.pane("plan") != nil })
					pid := l.pane(which).Pid
					l.closeFor(which, secs)
					l.poll("里面的程序没了", func() bool { return born(pid) == 0 })
					paused := func(s status) bool { // 裁判可能跟着那一格没了：它没记成的那次检查不算，停没停下面看进程
						return s.NeedsYou && slices.Contains(s.Held, which) && (which == "run" || s.Gate.Check == nil)
					}
					l.until("停在那儿等你", paused)
					l.jobsGone()
					if which != "dev" { // 客户端照常能聊，它的钩子也不该把你关掉的拉起来
						l.say(rule{"text": "关着也能聊"})
						l.untilLog("照常答", 1, func(e entry) bool { return e.Ev == "turn" && e.Text == "关着也能聊" })
					}
					if which == "run" { // 裁判跟着那一格没了，没有下一眼；替它起来的只能是钩子，上面已经来过一回
						time.Sleep(2 * time.Second)
					} else { // 裁判又看过好几眼，才算它看见了、还是没开
						l.r5Looked("judge", 100)
					}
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

// 停着等你的时候，`fw ctl state` 里就有要敲的那一条，带着数据目录，照抄就成：关的要是飞轮那一格，别处已经没有话可看了。
func TestClosedPaneSaysWhatToType(t *testing.T) {
	t.Parallel()
	for which, want := range map[string]string{"run": "find T1", "dev": "reopen T1 dev", "plan": "reopen T1 plan"} {
		t.Run(which, func(t *testing.T) {
			t.Parallel()
			if host() != "rex" {
				t.Skip("没有窗格可关，没跑")
			}
			l := newLab(t, "claude", "rex")
			l.oneReturn()
			l.spec["plan"] = map[string]any{"door": l.door, "command": []string{built.fake, "client", "--lab", l.dir + "/plan", "--door", l.door}}
			l.open()
			l.untilWait("deliver")
			l.poll("规划那一格也开着", func() bool { return l.pane("plan") != nil })
			l.closeFor(which, 2)
			l.until("停在那儿等你", func(s status) bool { return slices.Contains(s.Held, which) })
			l.r5Follows(l.r5Says(), "fw ctl "+strings.Replace(want, "T1", l.task, 1))
			l.until("接着走", func(s status) bool { return len(s.Held) == 0 })
			l.poll("那一格又开着", func() bool { return l.pane(which) != nil })
		})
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
		tried := 0                      // 上一回重启以前的日志不算
		block := l.pane("run").ID       // 带回来还是这一格；没再跑的，里面只剩一个空的 zsh，照命令找不着它
		for n, up := 0, true; up; n++ { // 飞轮那一格一跑起来就又重启，直到 Rex 不肯再跑它
			if n == 8 {
				l.fail("没摆成要验的样子：连着重启 %d 次，飞轮那一格每次都又跑起来", n)
			}
			l.stopRex(true)
			tried = len(read(l.dir + "/server.log"))
			l.startRex()
			l.poll("两格都摆回来了", func() bool { return len(l.blocks()) == 2 })
			for end := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
				if up = !l.noRun(); up || r5NotAgain(l, tried, block) {
					break
				}
				if time.Now().After(end) { // 还没存过盘的，Rex 摆回一个空的 shell，日志里一个字不写：等满一分钟都没跑，也是要验的样子
					log := read(l.dir + "/server.log")
					said := slices.DeleteFunc(strings.Split(log[tried:], "\n"), func(s string) bool { return !strings.Contains(s, "terminal:") })
					l.Logf("飞轮那一格（%s）一分钟都没再跑起来，日志里关于格子只说了：%s", block, strings.Join(said, "\n"))
					break
				}
			}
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

// r5NotAgain 日志从 from 往后，写着 Rex 不肯再跑这一格；没写是哪一格的，两格都不肯跑才算。
func r5NotAgain(l *lab, from int, block string) bool {
	log := read(l.dir + "/server.log")
	if strings.Count(log[min(from, len(log)):], "not resuming saved program") >= 2 {
		return true
	}
	for line := range strings.Lines(log[min(from, len(log)):]) {
		if strings.Contains(line, "not resuming saved program") && strings.Contains(line, strings.TrimPrefix(block, "block:")) {
			return true
		}
	}
	return false
}

// 飞轮父子被强杀，那一格还摆着：是它崩了，不是你关的。现状不许说成你关了格子在等你重开，说一句话、按一次找回就接着走（今天就过，
// 防退步：只要裁判不在就写成“你关了飞轮那一格”，这条就红）。
func TestCrashedRunIsNotYourClosing(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有窗格，没跑")
		}
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		l.killBoth()
		if l.pane("run") == nil {
			l.Logf("父子没了，Rex 把那一格也收了：这块场地里分不出来，只看后面走不走得下去")
		} else if s := l.state(); slices.Contains(s.Held, "run") {
			l.Errorf("飞轮自己崩了，那一格还在，却说成你关的：%v %s", s.Held, s.Line)
		}
		l.must("find")
		l.until("接着走", func(s status) bool { return len(s.Held) == 0 && s.wait() == "deliver" })
		l.onePane()
		l.merge(expect{})
	})
}
