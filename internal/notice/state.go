package notice

import (
	"github.com/ckanner/flywheel/internal/task"
	"time"
)

func reason(s *task.State) (string, string) {
	if s == nil || s.Stopped || s.Shelved != 0 || s.Finished() || !s.Needs {
		return "", ""
	}
	if b := s.Service; b != nil {
		topic := map[string]string{task.Auth: "auth", task.Quota: "quota", task.Budget: "budget", task.Stalled: "stuck"}[b.Kind]
		if topic == "" {
			topic = "service"
		}
		return topic, hash([]any{b.Door, b.Stage, b.Kind, b.Count})
	}
	if s.Problem != "" || len(s.Held) > 0 || s.Mailbox != "" {
		return "check", hash(s.Held)
	}
	if s.Study != nil {
		return "check", hash(s.Study)
	}
	if s.Planning() {
		p := s.Plan
		if p.Phase == task.PlanManaging && p.Board != nil {
			for _, x := range p.Board.Parts {
				if x.State == "observe" && x.Notified {
					return "plan", p.Board.Revision + "/" + x.ID + "/observe"
				}
			}
			return "plan", p.Board.Key()
		}
		if p.Phase == task.PlanWaiting {
			if p.Change != "" {
				return "amend", p.Report
			}
			return "plan", p.Report
		}
		return "check", p.Version
	}
	if w := s.Gate.Wait; w != nil {
		v := map[string]string{"deliver": "deliver", "stuck": "stuck", "dispute": "dispute", "question": "choice"}[w.Kind]
		if v == "" {
			v = "choice"
		}
		return v, task.Num(w.ID)
	}
	return "", ""
}
func Update(s *task.State, seq int, at int64) {
	topic, version := reason(s)
	if topic == "" {
		s.Notice = nil
		return
	}
	if n := s.Notice; n != nil && n.Topic == topic && n.Version == version {
		return
	}
	s.Notice = &task.Notice{Topic: topic, Version: version, Since: seq, Time: at}
}
func Retry(n task.Notice, now int64) bool {
	return n.Status == "sending" && n.Tries == 1 && now >= n.Time && now-n.Time < (5*time.Minute).Milliseconds()
}
func Label(n *task.Notice) string {
	if n == nil {
		return ""
	}
	switch n.Status {
	case "":
		return ""
	case "sent":
		return "已发飞书提醒"
	case "sending":
		return "正在发飞书提醒"
	case "confirmation":
		return "飞书需要本人确认，未发提醒"
	case "changed":
		return "飞书设置已变，未发提醒"
	default:
		return "飞书提醒未确认，请在 Rex 查看"
	}
}
