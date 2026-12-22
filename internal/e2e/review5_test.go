package e2e

import (
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 原则四：等锁有期限，超时一次不等于要人来管。裁判起来认领信箱的时候，信箱锁正被别人拿着（另一件事正在换手），
// 过几秒就放：放开以后自己接着走，不用你按继续；等的时候现状说得出在等哪把锁（第五轮评审 C-F07）。
func TestSlowMailboxLockRecovers(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.oneReturn()
		l.ok(os.MkdirAll(l.tree+"/.fw", 0o700))
		f, err := os.OpenFile(l.tree+"/.fw/mailbox.lock", os.O_CREATE|os.O_RDWR, 0o600)
		l.ok(err)
		l.ok(unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB))
		l.open()
		state := func() string { return read(l.home + "/tasks/" + l.task + "/state.json") }
		l.poll("现状说在等信箱的锁", func() bool { return strings.Contains(state(), "mailbox.lock") })
		time.Sleep(1500 * time.Millisecond) // 比原来写死的一秒长：要的就是“拿得比那一次等的久”
		f.Close()
		l.untilWait("deliver") // 没有人按过继续
		l.settled()
	})
}
