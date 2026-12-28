package channel

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestDisabledAlertsLeaveSharedQueueIntact(t *testing.T) {
	d, h, c := lab(t)
	check(t, d.Store.Receive(task.JSON(alarm(1, "firing"))))
	step(t, d, false)
	check(t, d.Store.Receive(task.JSON(alarm(2, "resolved"))))
	check(t, d.Store.Receive(task.JSON(event("epoch", "gh", 3))))
	d.Rules = d.Rules.WithoutAlerts()
	jobs, e := d.work()
	check(t, e)
	if len(jobs) != 1 || jobs[0].Topic == "alert/ep1" {
		t.Fatal(jobs)
	}
	s, e := d.Store.Status()
	check(t, e)
	if s.Pending != 2 || h.claims != 1 || h.renews != 0 || len(c.follows) != 0 {
		t.Fatal(s, h)
	}
	// Completed and active routes without queued frames must not publish either.
	r := Route{Launch: Launch{Task: "A", Repo: d.Home, Source: "alert"}, Topic: "alert/another", Started: true}
	check(t, d.Store.record(Entry{}, &r, ""))
	jobs, e = d.work()
	check(t, e)
	if len(jobs) != 1 {
		t.Fatal(jobs)
	}
}

func TestStandaloneIssuesAfterAlertsOff(t *testing.T) {
	h := t.TempDir()
	v := Rules{Alerts: &AlertRule{Repo: h, Exclusive: true, Return: true}, Issues: []IssueRule{{Repo: h, Slug: "o/r", Login: "reader"}}, IssueStreamWhenOff: "https://hub.example.org/v1/github/events"}
	save := func() { check(t, os.WriteFile(filepath.Join(h, "channels.json"), task.JSON(v), 0600)) }
	save()
	on, e := Load(h)
	check(t, e)
	off := on.WithoutAlerts()
	if on.IssueStream != "" || on.Alerts == nil || off.Alerts != nil || off.IssueStream != v.IssueStreamWhenOff || len(off.Issues) != 1 {
		t.Fatal("incorrect effective feeds")
	}
	v.IssueStreamWhenOff = "https://hub.example.org/v1/ws"
	save()
	if _, e := Load(h); e == nil {
		t.Fatal("wrong fallback route")
	}
	v.IssueStreamWhenOff = off.IssueStream
	v.Alerts = nil
	save()
	if _, e := Load(h); e == nil {
		t.Fatal("fallback without combined feeds")
	}
}
