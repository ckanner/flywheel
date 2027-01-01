package channel

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/sre"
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

// The local handoff can happen between the listener's periodic checks.
// Keep the real activation and replace only the external hub calls.
type switchingHub struct {
	Hub
	permit                 sre.Permit
	afterClaim, afterRenew func()
}

func (h switchingHub) Check() error { return h.permit.Check() }
func (h switchingHub) Claim(ctx context.Context, id, worker, session string) (sre.Lease, error) {
	lease, err := h.Hub.Claim(ctx, id, worker, session)
	if err == nil && h.afterClaim != nil {
		h.afterClaim()
	}
	return lease, err
}

func (h switchingHub) Renew(ctx context.Context, l sre.Lease, worker, session string) (sre.Lease, error) {
	lease, err := h.Hub.Renew(ctx, l, worker, session)
	if err == nil && h.afterRenew != nil {
		h.afterRenew()
	}
	return lease, err
}

func TestPriorListenerLeavesHandoffForNewActivation(t *testing.T) {
	for _, when := range []string{"claim", "lease", "renew", "completed"} {
		t.Run(when, func(t *testing.T) {
			d, h, c := lab(t)
			owner := OnCall{Dir: t.TempDir()}
			check(t, sre.SetEnabled(d.Home, true))
			old, err := sre.Require(d.Home)
			check(t, err)
			rotate := func() {
				check(t, sre.SetEnabled(d.Home, false))
				check(t, sre.SetEnabled(d.Home, true))
				if old.Check() == nil {
					t.Fatal("old activation is still valid")
				}
			}
			first := switchingHub{Hub: h, permit: old}
			switch when {
			case "claim":
				first.afterClaim = rotate
			case "renew":
				first.afterRenew = rotate
			}
			d.Hub = ExclusiveAlerts{Hub: first, Owner: owner}
			check(t, d.Store.Receive(task.JSON(alarm(1, "firing"))))
			opens, renews := 0, 0
			if when != "claim" {
				step(t, d, false)
				opens = 1
				if when == "completed" {
					c.result("one", "unknown")
					step(t, d, false)
					if h.completes != 1 {
						t.Fatal("expected a completed card")
					}
				}
				check(t, d.Store.Receive(task.JSON(alarm(2, "resolved"))))
				if when == "renew" {
					h.now = h.now.Add(time.Minute)
					renews = 1
				} else {
					rotate()
				}
			}

			jobs, err := d.work()
			check(t, err)
			if len(jobs) != 1 {
				t.Fatal(jobs)
			}
			err = d.claimWork(t.Context(), jobs[0])
			pending, e := d.Store.Status()
			check(t, e)
			if err == nil || pending.Pending != 1 || pending.Tasks != opens || len(c.opens) != opens || len(c.follows) != 0 || h.claims != 1 {
				t.Fatalf("old listener handed off after switch: error=%v pending=%d started=%d launches=%d updates=%d claims=%d", err, pending.Pending, pending.Tasks, len(c.opens), len(c.follows), h.claims)
			}

			// The new listener inherits the durable lease and the exact queued event.
			s, e := Open(d.Home, "hub")
			check(t, e)
			fresh, e := sre.Require(d.Home)
			check(t, e)
			next := &Driver{Home: d.Home, Rules: d.Rules, Tasks: c, Store: s, Now: d.Now,
				Hub: ExclusiveAlerts{Owner: owner, Hub: switchingHub{Hub: h, permit: fresh}}}
			step(t, next, false)
			state, e := s.Status()
			check(t, e)
			if state.Pending != 0 || state.Tasks != 1 || state.Lost != 0 || h.claims != 1 || h.renews != renews || len(c.opens) != 1 || c.opens[0].Task != h.task ||
				len(c.follows) != opens || opens == 1 && !c.follows[0].Resolved {
				t.Fatal("new listener failed to resume exactly once", state, h, c)
			}
		})
	}
}
