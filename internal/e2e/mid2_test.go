package e2e

import (
	"strings"
	"testing"
	"time"
)

// 第二次中途评审（2026-12-21）查出来的。

// N01 任务停了以后按找回：要明说已经停了，不能一圈圈地把裁判拉起来又让它退掉；开着 Rex 时也不能来回关格开格。
func TestFindAfterStopSaysStopped(t *testing.T) {
	for _, where := range bothHosts() {
		t.Run(where, func(t *testing.T) {
			r4Doors(t, where, func(t *testing.T, l *lab) {
				l.r4Idle()
				l.must("stop")
				l.poll("都退了", l.noRun)
				events := l.home + "/tasks/" + l.task + "/events.jsonl"
				restarts := func() int { return strings.Count(read(events), `"kind":"restart"`) }
				before, panes := restarts(), 0
				if l.host == "rex" {
					panes = len(l.blocks())
				}
				code, out, took := l.r4Timed("find")
				time.Sleep(time.Second) // 找回退出以后也不许再起
				if n := restarts() - before; n > 1 {
					l.fail("停了以后按一次找回，裁判被拉起来 %d 次", n)
				}
				if code == 0 || !strings.Contains(out, "已停止") {
					l.fail("停了以后按找回，%s 后退出 %d，没说已经停了：%s", took, code, out)
				}
				if l.host == "rex" {
					if now := len(l.blocks()); now > panes+1 {
						l.fail("停了以后按一次找回，格子从 %d 个变成 %d 个", panes, now)
					}
				}
				l.poll("都退了", l.noRun)
				l.settled()
			})
		})
	}
}
