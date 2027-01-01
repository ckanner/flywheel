package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第十五轮评审（AL01–AL13）：确认它不在干活才许叫人动它；流水里只有事实，话在显示的时候才配。

// AL09 信箱的话只接在“继续未能领到信箱”那一行后面：没收完进程的、写错参数的，不是信箱的事，不接到它们后面。
func TestMailboxReasonFollowsItsOwnLine(t *testing.T) {
	const box, mail, group = "信箱登记给 T9", "继续未能领到信箱", "继续未能收完进程：组 7 清理超时"
	for n, c := range []struct {
		refusal string
		args    []string
		check   func(lines []string) bool
	}{
		{mail, nil, func(l []string) bool { return strings.Contains(l[0], box) }},
		{mail + "\n" + group, nil, func(l []string) bool {
			return strings.HasPrefix(l[0], mail) && strings.Contains(l[0], box) && l[len(l)-1] == group
		}},
		{group, nil, func(l []string) bool { return len(l) == 1 && l[0] == group }},
		{"未收下，resume 不接受额外参数", []string{"多余"}, func(l []string) bool { return !strings.Contains(strings.Join(l, ""), box) }},
	} {
		j := s4Judge(t)
		j.apply(&event{Seq: 1, At: 1, Kind: "mailbox", Data: mailLost("resume").facts()})
		name := task.Num(n) + ".json"
		j.Decisions[name] = c.refusal // 已经判过、答复还没送到
		if said := ask(t, j, name, task.Message{Op: "resume", Args: c.args}); !c.check(strings.Split(said, "\n")) {
			t.Errorf("拒绝是 %q、参数 %q，答的是 %q", c.refusal, c.args, said)
		}
	}
}

// mailLost 是占着信箱的 T9 已经没了：停住，等人确认以后放开。
func mailLost(op string) mailTrouble {
	return mailTrouble{proc.MailEvidence{MailScene: proc.MailScene{Op: op, Client: "没了", Box: "别号", Place: "异处", There: "没了", Me: "在干"}, ID: mailOther, Path: "/别处/tasks/T9"}, "失"}
}

// AN07 流水里只有事实：信箱停住、停完了没放开这两种事，不管看到的是什么，记下来的都没有命令、没有“请”。
// 显示时才配话，流水里那份证据够配出同一句。
func TestMailboxEventsHoldOnlyFacts(t *testing.T) {
	task.ID, task.Home = "T1", "/h"
	n := 0
	for _, row := range mailTable() {
		for _, op := range mailOps {
			for _, client := range mailClients {
				for _, failed := range []bool{false, true} {
					s := row.s
					s.Op, s.Client = op, client
					m := proc.MailEvidence{MailScene: mailWire(s), ID: mailOther, Path: "/别处/tasks/T9", Issue: "看到的毛病", ClientIssue: " /树/.fw/mail/dev.json：只有半份。", Broken: []string{"/树/.fw/mail/dev.json"}, Failed: failed}
					v := askMail(t, s)
					if failed {
						v = "疑"
					}
					d := mailTrouble{m, v}.facts()
					if d.Mail == nil {
						continue
					}
					n++
					kind := "mailbox"
					if op == "stop" {
						kind = "stopped"
					}
					line := task.JSON(event{Seq: 1, At: 1, Kind: kind, Data: d})
					if text := string(line); strings.Contains(text, "fw ctl") || strings.Contains(text, "请") {
						t.Fatalf("%s，按 %s：流水里记了叫人做什么：%s", row.name, op, text)
					}
					j, e := &runner{State: task.New()}, event{}
					task.Must(json.Unmarshal(line, &e))
					j.apply(&e)
					said := j.Mailbox
					if kind == "stopped" {
						said = j.ReleaseWarning
					}
					if got, want := mailDisplay(j.State, said), mailReason(m, v); got != want {
						t.Fatalf("%s，按 %s：从流水配出来的话变了\n%s\n%s", row.name, op, got, want)
					}
				}
			}
		}
	}
	if n < 100 {
		t.Errorf("只试到 %d 种", n)
	}
}
