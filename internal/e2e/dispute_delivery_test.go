package e2e

import (
	"strconv"
	"strings"
	"testing"
)

// The first notification times out. The developer disputes the finding
// on that first notification, then reads the second during verification.
func TestLateKnockDuringDispute(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "dispute", "issue": "意见1"}, rule{"when": "意见1", "code": "乙"})
		l.book("review", rule{"when": "甲|", "times": 1, "open": []string{"意见1"}}, rule{"when": "", "open": nil})
		l.book("verify", rule{"when": "意见1", "hold": "核对中", "proof": "成立"})
		l.book("appeal", rule{"kept": false})
		l.book("knock", rule{"when": "-", "times": 1, "hold": "先发"}, rule{"when": "-", "times": 1, "hold": "后发"})
		l.open()
		l.untilLog("第一次还在路上", 1, holding("先发"))
		first := l.state().Gate.Letter
		id := strconv.Itoa(first.ID)
		if !strings.Contains(l.inbox(id), "- fix 意见1：") {
			l.fail("没有要申诉的意见：%s", l.inbox(id))
		}
		if l.door == "claude" {
			l.say(rule{"text": "在吗"})
		}
		l.untilLog("同一封信又敲了一次", 1, holding("后发"))
		second := l.state().Gate.Letter
		if first.ID != second.ID || first.Knock == second.Knock {
			l.fail("两次没有敲同一封信：%+v %+v", first, second)
		}
		l.release("先发")
		l.untilLog("先发的到了", 1, began(first.Knock))
		l.untilLog("核对申诉，暂不交回结果", 1, holding("核对中"))
		l.release("后发")
		l.untilLog("后发的也到了", 1, began(second.Knock))
		l.untilLog("两次都读到了同一封信", 2, reads(id, "有效"))
		if body := l.inbox(id); strings.Contains(body, "要办的：") || strings.Contains(body, "done/") || !strings.Contains(body, "不要修改文件，不要写回执") {
			l.fail("核对申诉时还让它执行旧信：%s", body)
		}
		l.untilLog("迟到的一轮没有动手", 1, func(e entry) bool { return e.Ev == "turn-end" && e.Letter == id && e.Do == "nothing" })
		l.release("核对中")
		l.merge(expect{dropped: []string{"意见1"}})
		if l.count(did(id)) != 0 || l.count(ev("disputed")) != 1 || read(l.tree+"/code.txt") != "甲" {
			l.fail("申诉已经成立，又做了同一件事")
		}
	})
}

// Two unreceipted turns are the limit even if the second one started from
// an old notification after its replacement had already been sent.
func TestThirdNotificationAfterTwoSilentTurns(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "word", "code": "甲"}, rule{"when": "start 1", "do": "silent"})
		l.book("knock", rule{"when": "-", "times": 1, "hold": "第二次"}, rule{"when": "-", "times": 1, "hold": "第三次"})
		l.open()
		l.untilLog("等第二次机会", 1, holding("第二次"))
		second := l.state().Gate.Letter
		id := strconv.Itoa(second.ID)
		if l.door == "claude" {
			l.say(rule{"text": "在吗"})
		}
		l.untilLog("超时后另一次提醒也在路上", 1, holding("第三次"))
		next := l.state().Gate.Letter
		if second.ID != next.ID || second.Knock == next.Knock {
			l.fail("没有排队重送同一封信")
		}
		l.release("第二次")
		l.untilLog("迟到的先到", 1, began(second.Knock))
		q := l.untilWait("stuck")
		l.release("第三次")
		l.untilLog("后发的到了", 1, began(next.Knock))
		l.untilLog("第三次来的是旧信", 1, reads(id, "作废"))
		if n := l.count(reads(id, "有效")); n != 2 {
			l.fail("同一封信实际有 %d 次机会", n)
		}
		l.do("decide", strconv.Itoa(q), "keep", "写回执")
		l.merge(expect{stuck: []string{"noreceipt"}})
	})
}
