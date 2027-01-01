package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// 检查收不掉：暂停照样生效（退出 0），可要说清还剩谁；按继续，没收干净就不能解除你的暂停；收得动了再按才走。
func TestPauseAndResumeTellUnfinishedCleanup(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		unkillable := l.useStubborn()
		l.book("check", rule{"when": "", "times": 1, "hold": "查着"})
		l.open()
		l.untilLog("查着", 1, holding("查着"))
		check := l.find1(func(e entry) bool { return e.Ev == "job" })
		unkillable("refused", check)
		code, out, _ := l.r4Timed("pause")
		if code != 0 || !strings.Contains(out, fmt.Sprint(check.Pgid)) {
			l.fail("检查收不掉，按暂停：退出 %d，没说剩下谁：%q", code, out)
		}
		code, out, _ = l.r4Timed("resume")
		if s := l.state(); code != 4 || !strings.Contains(out, fmt.Sprint(check.Pgid)) || !slices.Contains(s.Held, "user") {
			l.fail("没收干净就按继续：退出 %d %q，停着的原因 %v", code, out, s.Held)
		}
		l.ok(os.Remove(l.home + "/unkillable"))
		l.must("resume")
		if s := l.state(); len(s.Held) != 0 {
			l.fail("收得动了、按了继续，还停着：%v", s.Held)
		}
		l.merge(expect{})
		l.settled()
	})
}

// 正在跑的检查收不动，旁边还留着一份以前的登记、收得动：停止把能收的收掉，只剩收不动的那一份，说清楚。
func TestStopSweepsOtherJobsAfterActiveFailure(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		unkillable := l.useStubborn()
		l.book("check", rule{"when": "", "hold": "查着"})
		l.open()
		l.untilLog("查着", 1, holding("查着"))
		check := l.find1(func(e entry) bool { return e.Ev == "job" })
		old := exec.Command("sleep", "120")
		old.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		l.ok(old.Start())
		go old.Wait()
		pid := old.Process.Pid
		l.Cleanup(func() { old.Process.Kill() })
		rec, _ := json.Marshal(map[string]any{"gen": "s6-old", "judgeGen": "以前的", "kind": "check", "key": "k", "out": l.home, "phase": "leader",
			"leader": map[string]any{"pid": pid, "born": born(pid), "block": ""}, "worker": map[string]any{"pid": 0, "born": 0, "block": ""}})
		path := l.home + "/tasks/" + l.task + "/jobs/s6-old.json"
		l.write(path, string(rec))
		unkillable("refused", check)
		code, out, _ := l.r4Timed("stop")
		if code != 4 || !strings.Contains(out, fmt.Sprint(check.Pgid)) {
			l.fail("收不动的那一组还在，停止退出 %d：%q", code, out)
		}
		if _, err := os.Stat(path); err == nil || born(pid) != 0 {
			l.fail("前一份收不动，后面收得动的也没收")
		}
		l.ok(os.Remove(l.home + "/unkillable"))
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.settled()
	})
}
