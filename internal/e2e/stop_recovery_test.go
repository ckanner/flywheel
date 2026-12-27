package e2e

import (
	"os"
	"strings"
	"testing"
)

func TestStopOnlyCrashNamesRetry(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(fullFw(t))
		l.planned, l.plannedTimes = "panic: ", 20
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
		l.open()
		l.untilLog("正干着", 1, holding("干着"))
		l.r5Steady()
		l.write(l.home+"/r5-broken", "")
		parent, judge := l.runs()
		l.kill(parent, born(parent))
		l.poll("裁判也退了", func() bool { return born(judge) == 0 })
		l.poll("都没了", l.noRun)
		code, out := l.ctl("stop")
		l.poll("办停止的都退了", l.noRun)
		reason := l.stopFailed().Reason
		line, needs := l.r5Line()
		if code != 4 || reason == "" || !needs || !strings.Contains(line, reason) || !strings.Contains(line, "没有进程在办") || !strings.Contains(line, "ctl stop T1") {
			t.Errorf("停止退出 %d %q，现状要指出失败原因、无人处理和停止命令，得到 %q", code, out, line)
		}
		l.release("干着")
		l.ok(os.Remove(l.home + "/r5-broken"))
		l.must("stop")
		l.poll("都退了", l.noRun)
	})
}
