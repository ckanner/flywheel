package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 交回前五遍整套里撞上的一次：组里有收不动的人，它手里还攥着检查的输出管道，收尾就得等输出的读期限，
// 再写一份输出。机器一忙，收尾晚了几十毫秒，停下来说的就只剩“等收尾超时”，哪一组、剩谁、为什么都没了。
// 这里把写输出那一步拖慢一秒，当作机器正忙、盘正慢：已经知道的原因照样要说出来，登记照样留着；
// 收得动了，按继续就接着走。
func TestCleanupReasonSurvivesSlowTail(t *testing.T) {
	slow := map[string][2]string{"internal/proc/output.go": {
		"\t\ttask.Put(path, <-done, 0600)",
		"\t\tb := <-done\n\t\ttime.Sleep(time.Second)\n\t\ttask.Put(path, b, 0600)",
	}}
	for _, how := range []string{"refused", "ignored"} {
		t.Run(how, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				stuck := l.useStubbornFw(stubbornFwWith(l.T, "slowtail", slow))
				jobs := func() int {
					files, _ := filepath.Glob(l.home + "/tasks/" + l.task + "/jobs/*.json")
					return len(files)
				}
				l.book("turn", rule{"when": "start 1", "code": "甲"})
				l.book("check", rule{"when": "", "times": 1, "hold": "查着"})
				l.open()
				l.untilLog("正查着", 1, holding("查着"))
				check := l.find1(func(e entry) bool { return e.Ev == "job" })

				before := l.cleanups()
				stuck(how, check)
				l.must("pause")
				for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
					if s, ok := l.tryState(); ok && s.NeedsYou && l.cleanups() > before && l.saysWhy(check.Pgid, check.Pid, how) {
						break
					}
					if time.Now().After(end) {
						l.fail("收尾慢了一秒，二十秒了还没说第 %d 组收不动、剩下 %d、为什么（%s）", check.Pgid, check.Pid, how)
					}
				}
				if jobs() != 1 {
					l.fail("没收干净，登记却有 %d 份", jobs())
				}
				l.ok(os.Remove(l.home + "/unkillable"))
				l.release("查着")
				l.must("resume")
				l.untilWait("deliver")
				if jobs() != 0 {
					l.fail("收干净了，登记还剩 %d 份", jobs())
				}
				l.settled()
			})
		})
	}
}
