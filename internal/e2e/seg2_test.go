package e2e

import (
	"slices"
	"testing"
	"time"
)

// 第 2 段：客户端没了，测试拿着那一格的组锁不放（像守护卡在清组上）。裁判每一眼等组锁都有期限：
// 按暂停、继续几秒内要有答复；锁没放以前，不开新客户端。
func TestPauseAnsweredWhileGroupLockHeld(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Idle()
		l.must("pause") // 先停住，客户端没了也不重开，好让测试先拿到组锁
		c := l.client("dev")
		l.kill(c.Pid, c.Born)
		l.poll("守着它的那个也收完了", func() bool { return len(remains(c)) == 0 })
		release := l.flock(l.home + "/tasks/" + l.task + "/dev.group.lock")
		opens := l.count(ev("open"))
		code, out, took := l.r4Timed("resume")
		if code != 0 || took > 5*time.Second {
			release()
			l.fail("测试拿着组锁，按继续 %v 才回来，退出 %d（%s）", took.Round(100*time.Millisecond), code, out)
		}
		time.Sleep(2500 * time.Millisecond) // 让裁判至少走一眼、等一回组锁
		code, out, took = l.r4Timed("pause")
		if code != 0 || took > 5*time.Second {
			release()
			l.fail("测试拿着组锁，裁判卡在等组锁上：按暂停 %v 才回来，退出 %d（%s）", took.Round(100*time.Millisecond), code, out)
		}
		if n := l.count(ev("open")); n != opens {
			release()
			l.fail("组锁还被拿着，就开了新客户端（多开了 %d 个）", n-opens)
		}
		release()
		l.must("resume")
		l.poll("锁放了，重开了客户端", func() bool { return l.count(ev("open")) > opens })
		l.settled()
	})
}

// 第 2 段：裁判起来要认领 host.lock。测试拿着它不放，新裁判认领要在期限里放手、照样收控制请求：
// 按暂停几秒内要有答复，父子不因认领超时反复重启；锁放了以后照常往下走。
func TestPauseAnsweredWhileClaimBlocked(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Idle()
		parent, judge := l.runs()
		release := l.flock(l.home + "/tasks/" + l.task + "/host.lock")
		l.kill(judge, born(judge)) // 父的隔一秒重起一个裁判，它一起来就去认领、碰上锁
		l.poll("父的重起了裁判", func() bool { p, j := l.runs(); return p == parent && j != 0 && j != judge })
		_, next := l.runs()
		code, out, took := l.r4Timed("pause")
		if code != 0 || took > 5*time.Second {
			release()
			l.fail("测试拿着 host.lock，裁判卡在认领上：按暂停 %v 才回来，退出 %d（%s）", took.Round(100*time.Millisecond), code, out)
		}
		if p, j := l.runs(); p != parent || j != next {
			release()
			l.fail("认领超时，父子换了人（父 %d→%d，裁判 %d→%d）：在反复重启", parent, p, next, j)
		}
		release()
		l.until("停住了", func(s status) bool { return slices.Contains(s.Held, "user") })
		l.must("resume")
		l.settled()
	})
}
