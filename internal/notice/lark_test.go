package notice

import (
	"github.com/ckanner/flywheel/internal/task"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStrictContentAndReceipt(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	c := Config{Recipient: "ou_12345678", Profile: "test", As: "bot", Program: filepath.Join(h, "lark")}
	n := task.Notice{Time: 1000, Topic: "plan", Since: 3, Status: "sending", Target: c.Digest(), Tries: 1}
	argv, e := c.Arguments("instance", "customer@example.invalid", n)
	if e != nil || strings.Contains(strings.Join(argv, " "), "customer") || slices.Contains(argv, "--yes") || !slices.Contains(argv, "bot") || !slices.Contains(argv, Key("instance", n)) || len(Key("instance", n)) > 50 {
		t.Fatal(e, argv)
	}
	txt, _ := Text("T12", "plan")
	if txt != "飞轮 T12 · 等你批准约定。请打开 Rex。" {
		t.Fatal(txt)
	}
	if _, e = Text("T12", "free-text"); e == nil {
		t.Fatal("client text sent")
	}
	for _, v := range []struct{ body, want string }{
		{`echo '{"ok":true,"identity":"bot","data":{"message_id":"om_1"}}'`, "sent"},
		{`echo '{"ok":true,"identity":"user","data":{"message_id":"om_1"}}'`, "unconfirmed"},
		{`echo '{"ok":true,"identity":"bot","dry_run":true,"data":{"message_id":"om_1"}}'`, "unconfirmed"},
		{`echo '{"code":0}'`, "unconfirmed"},
		{"exit 10", "confirmation"}, {"exit 2", "failed"},
	} {
		if e = os.WriteFile(c.Program, []byte("#!/bin/sh\n"+v.body+"\n"), 0700); e != nil {
			t.Fatal(e)
		}
		if got := c.Send(t.Context(), "i", "T12", n); got != v.want {
			t.Fatal(v, got)
		}
	}
	c.Recipient = "ou_87654321"
	if _, e = c.Arguments("i", "T12", n); e == nil {
		t.Fatal("recipient changed")
	}
	if !Retry(n, 2000) || Retry(n, 999) || Retry(n, 1000+(5*time.Minute).Milliseconds()) {
		t.Fatal("retry window")
	}
	n.Tries++
	if Retry(n, 2001) {
		t.Fatal("unbounded retry")
	}
}
func TestStableRequest(t *testing.T) {
	s := task.New()
	s.Plan = &task.PlanState{Phase: task.PlanWaiting, Report: "v2"}
	s.Needs = true
	Update(s, 1, 100)
	v := *s.Notice
	s.Line = "not exported"
	Update(s, 2, 1000)
	if v != *s.Notice || v.Topic != "plan" {
		t.Fatal(s.Notice)
	}
	s.Plan.Report = "v3"
	Update(s, 3, 2000)
	if s.Notice.Since != 3 || Key("i", *s.Notice) == Key("i", v) {
		t.Fatal(s.Notice)
	}
	s.Needs = false
	Update(s, 4, 3000)
	if s.Notice != nil {
		t.Fatal(s.Notice)
	}
}
