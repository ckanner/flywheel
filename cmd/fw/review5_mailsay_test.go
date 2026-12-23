package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

// 第十五轮评审（AL01–AL13）：确认它不在干活才许叫人动它；流水里只有事实，话在显示的时候才配。

// AL09 信箱的话只接在“继续未能领到信箱”那一行后面：没收完进程的、写错参数的，不是信箱的事，不接到它们后面。
func TestMailboxReasonFollowsItsOwnLine(t *testing.T) {
	task.ID, task.Home = "T1", "/h"
	const box, mail, group = "信箱登记给 T9", "继续未能领到信箱", "继续未能收完进程：组 7 清理超时"
	for _, c := range []struct {
		refusal string
		args    []string
		check   func(lines []string) bool
	}{
		{mail, nil, func(l []string) bool { return strings.Contains(l[0], box) }},
		{mail + "\n" + group, nil, func(l []string) bool {
			return strings.HasPrefix(l[0], mail) && strings.Contains(l[0], box) && l[len(l)-1] == group
		}},
		{group, nil, func(l []string) bool { return len(l) == 1 && l[0] == group }},
		{"", []string{"多余"}, func(l []string) bool { return !strings.Contains(strings.Join(l, ""), box) }},
	} {
		j := &runner{State: task.New()}
		var old event // 以前的程序记的整句，原样显示
		task.Must(json.Unmarshal([]byte(`{"seq":1,"at":1,"kind":"mailbox","data":{"ID":"`+box+`。"}}`), &old))
		j.apply(&old)
		d := facts{ID: "a", Refusal: c.refusal, Message: &task.Message{Op: "resume", Args: c.args}}
		j.applyControl(&d, gate.Seen{})
		if said := j.Decisions["a"]; !c.check(strings.Split(said, "\n")) {
			t.Errorf("拒绝是 %q、参数 %q，答的是 %q", c.refusal, c.args, said)
		}
	}
}
