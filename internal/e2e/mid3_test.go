package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// 第三次中途评审（2026-12-21）查出来的。

// P02 暂停着的裁判正在跑一条很慢的 git（暂停只打断了那时候的那一条，之后每一眼还会再起）。
// 这时按继续：几秒内要有答复，不能等 git 跑完、等满十秒退出 5。
func TestResumeWhilePausedGitIsSlow(t *testing.T) {
	s3Doors(t, func(t *testing.T, l *lab) {
		hang := l.s8SlowGit()
		l.r4Idle()
		l.must("pause")
		l.s8Hung(hang) // 暂停以后又起的那一条挂住了
		code, out, took := l.r4Timed("resume")
		if code != 0 || took > 5*time.Second {
			l.fail("暂停着、git 挂着，按继续 %s 后退出 %d：%s", took, code, out)
		}
		if s := l.state(); s.Gate.Paused {
			l.fail("按了继续，还停着：%s", s.Line)
		}
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}

// P05 机器很忙，本来一起来就崩的客户端拖过了 3 秒才崩：“活过启动期”的长短要能调（ms.startup），
// 调长以后它照样算一起来就退，连着三次停下来找你，不能被当成健康、一直重开。
func TestSlowCrashCountsWithLongerStartup(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.oneReturn()
		dev := l.spec["dev"].(map[string]any)
		dev["command"] = append(dev["command"].([]string), "--die-late", "4s")
		l.spec["ms"].(map[string]int)["startup"] = 8000
		l.open()
		died := func() int { return l.count(func(e entry) bool { return e.Ev == "died" && e.Role == "dev" }) }
		l.poll("停下来找你", func() bool {
			if n := died(); n > 4 {
				l.fail("启动期调成 8 秒，4 秒才崩的客户端还是被算成健康，重开了 %d 次还没停", n)
			}
			s, ok := l.tryState()
			return ok && slices.Contains(s.Held, "startup")
		})
		if n := strings.Count(read(l.home+"/tasks/"+l.task+"/events.jsonl"), `"kind":"healthy"`); n > 0 {
			l.fail("4 秒就崩的客户端被记成活过了 8 秒的启动期 %d 次", n)
		}
		l.settled()
	})
}

// P11 聊几十轮以后，挂着等的钩子只能剩最后那一个（按测试替身记下的起、退核对是谁），不是“不多于两个”。
func TestOnlyLatestWaiterSurvives(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.door != "claude" {
			t.Skip("只有挂着等的那种才有，没跑")
		}
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		for i := range 10 {
			l.say(rule{"text": fmt.Sprintf("聊 %d", i)})
		}
		l.untilLog("十句都答了", 10, func(e entry) bool { return e.Ev == "turn" && strings.HasPrefix(e.Text, "聊 ") })
		alive := func() (pids []int) {
			gone := map[int]bool{}
			for _, e := range l.log() {
				if e.Ev == "waiter-exit" {
					gone[e.Of] = true
				}
			}
			for _, e := range l.log() {
				if e.Ev == "waiter" && !gone[e.Pid] && born(e.Pid) == e.Born {
					pids = append(pids, e.Pid)
				}
			}
			return pids
		}
		l.poll("挂着等的只剩一个", func() bool { return len(alive()) == 1 })
		last := 0
		for _, e := range l.log() {
			if e.Ev == "waiter" {
				last = e.Pid
			}
		}
		if got := alive(); len(got) != 1 || got[0] != last {
			l.fail("还挂着的是 %v，该只剩最后起的那一个 %d", got, last)
		}
		l.merge(expect{})
	})
}
