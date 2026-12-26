package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 裁判崩了两次，信办完了，停下的钩子没来，你接着插了一句。信办完是往前走：插的话还聊着时再崩，才算头一次，不该停。
func TestLetterDoneBeforeAChatIsProgress(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.spec["ms"] = map[string]int{"poll": 50, "grace": 30000, "lost": 60000, "hook": 5000}
		l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "干着"})
		l.book("turn-hooks", rule{"when": "-", "times": 1, "hooks": []string{"drop-stop"}})
		l.open()
		l.untilLog("正干着", 1, holding("干着"))
		l.r5Back(l.r5Crash(), "才崩了一次")
		l.r5Back(l.r5Crash(), "才崩了两次")
		l.r5Steady()
		l.release("干着")
		l.until("在等停下的钩子", func(s status) bool { return s.Session == "grace" })
		l.say(rule{"text": "顺便聊一句", "hold": "聊着"})
		l.untilLog("在聊", 1, holding("聊着"))
		l.poll("信办完了", func() bool { s := l.state(); return s.Gate.Letter != nil && s.Gate.Letter.State == "done" })
		l.r5Back(l.r5Crash(), "信已经办完了，从它以后才崩了一次")
		l.release("聊着")
		l.merge(expect{})
	})
}

// 暂停着，客户端自己没了。你按继续，接着开的那一格是你要的：reopen 写 2，在它以后飞轮还能自己重开两次。
func TestResumeAfterTheClientDiedOpensYours(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.spec["reopen"] = 2
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		c := l.r5Client(entry{})
		l.must("pause")
		l.kill(c.Pid, c.Born)
		l.must("resume")
		c = l.r5Client(c)
		for n := 1; n <= 2; n++ {
			l.kill(c.Pid, c.Born)
			l.poll("又开了一格", func() bool {
				if s, ok := l.tryState(); ok && len(s.Held) > 0 {
					l.fail("你要的那一格以后，才自己重开了 %d 次就停了：%v %s", n-1, s.Held, s.Line)
				}
				now := l.client("dev")
				return now.Pid != 0 && now.Pid != c.Pid
			})
			c = l.r5Client(c)
		}
		l.merge(expect{})
	})
}

// 对话记录坏了一行，任务停着等你，飞轮好好在场。这时按 find：它在、能办事，退出 0，带一句为什么停着；停还是停着。
func TestFindWhileStoppedSaysItIsThereAndWhyItStopped(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		files, err := filepath.Glob(l.dev + "/transcript-*.jsonl")
		if l.ok(err); len(files) != 1 {
			l.unset("开发那边该有一份对话记录，有 %v", files)
		}
		f, err := os.OpenFile(files[0], os.O_APPEND|os.O_WRONLY, 0o600)
		l.ok(err)
		_, err = f.WriteString("{坏了}\n")
		l.ok(err)
		l.ok(f.Close())
		l.until("停着等你", func(s status) bool { return slices.Contains(s.Held, "read") })
		if code, out := l.ctl("find"); code != 0 || !strings.Contains(out, "任务暂停") || !strings.Contains(out, "损坏") {
			l.fail("裁判在场，按 find 该退出 0、带一句为什么停着，实际退出 %d：%s", code, out)
		}
		if s := l.state(); !slices.Contains(s.Held, "read") {
			l.fail("按 find 不该替你把坏行放过去：%v %s", s.Held, s.Line)
		}
		l.must("resume")
		l.merge(expect{})
	})
}
