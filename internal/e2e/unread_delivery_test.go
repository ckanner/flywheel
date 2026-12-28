package e2e

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// No hook or other change should be needed to refresh an idle page.
func TestDeliveryTracksUnreadFiles(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.open()
		page := l.untilWait("deliver")
		check := func(want ...string) {
			t.Helper()
			l.until("同一页上的未读文件 "+strings.Join(want, "、"), func(s status) bool {
				return s.wait() == "deliver" && s.Gate.Wait.ID == page && !s.Gate.Paused && slices.Equal(s.Unread, want)
			})
		}
		q, d := "question.json", "dispute.json"
		l.write(l.mail()+q, "{")
		check(q)
		l.write(l.mail()+d, "{")
		check(q, d)
		l.killJudge()
		check(q, d)
		l.ok(os.Remove(l.mail() + q))
		check(d)
		if l.s5Events("unread") != 0 {
			l.fail("尚未合并就记了跳过未读文件")
		}
		l.merge(expect{})
		var skipped []string
		for line := range strings.Lines(read(l.taskDir() + "/events.jsonl")) {
			var e struct {
				Kind string
				Data struct{ Unread string }
			}
			l.ok(json.Unmarshal([]byte(line), &e))
			if e.Kind == "unread" {
				skipped = append(skipped, e.Data.Unread)
			}
		}
		if !slices.Equal(skipped, []string{d}) {
			l.fail("合并时只剩未读申诉，应当恰好记一次，实际 %v", skipped)
		}
	})
}
