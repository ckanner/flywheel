package e2e

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// 等锁从裁判报出等待时算。控制命令的答复可能晚到，不能让它延长占锁的时间。
func (l *lab) openWhileMailboxLocked() (release, opened func()) {
	l.Helper()
	l.oneReturn()
	l.ok(os.MkdirAll(l.tree+"/.fw", 0o700))
	release = l.r5LockMail()
	spec := l.dir + "/spec.json"
	l.writeSpec(spec)
	reply := l.later("open", l.task, spec)
	l.poll("现状说在等信箱的锁", func() bool {
		return strings.Contains(read(l.taskDir()+"/state.json"), l.tree+"/.fw/mailbox.lock")
	})
	return release, func() {
		l.Helper()
		if code, out := reply(); code != 0 {
			l.fail("开不了，退出 %d：%s", code, out)
		}
	}
}

// 原则四 C-F07：一次等锁超时不需要人来处理。等的时候现状点名哪把锁，放开后能自己交付。
func TestSlowMailboxLockRecovers(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		release, opened := l.openWhileMailboxLocked()
		time.Sleep(1500 * time.Millisecond) // 仍比单次等锁的一秒长
		release()
		opened()
		if l.s5Events("mailbox") != 0 {
			l.fail("短暂占锁不该停在信箱上")
		}
		l.untilWait("deliver") // 没有人按过继续
		l.settled()
	})
}

// 同一把锁一直拿不到，第三次超时后才让人接手。此后仅放锁不足以恢复。
func TestMailboxLockNeedsResumeAfterThirdTimeout(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		release, opened := l.openWhileMailboxLocked()
		held := func(s status) bool {
			return s.NeedsYou && s.Gate.Paused && slices.Contains(s.Held, "mailbox")
		}
		s := l.until("等锁超时后停在信箱上", held)
		opened()
		if l.s5Events("mailbox") != 1 || !strings.Contains(s.Line, "连续 3 次未能确认信箱") ||
			!strings.Contains(s.Line, l.tree+"/.fw/mailbox.lock") || !strings.Contains(s.Line, "fw ctl resume") {
			l.fail("持续占锁应在第三次超时后点名锁和继续命令：%s", s.Line)
		}
		release()
		time.Sleep(1500 * time.Millisecond)
		if !held(l.state()) || l.s5Events("mailbox") != 1 || l.count(ev("turn")) != 0 {
			l.fail("放锁后还没有按继续，不该擅自开工")
		}
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	})
}
