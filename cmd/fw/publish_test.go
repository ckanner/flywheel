package main

import (
	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
	"github.com/ckanner/flywheel/internal/terminal"
	"slices"
	"strings"
	"testing"
)

func TestDashboardPublicActions(t *testing.T) {
	s := task.New()
	s.Gate.Wait = &gate.Wait{Kind: "deliver", ID: 4, Key: &gate.Key{Code: "abc"}}
	s.Session = "idle"
	o := flow.Order{Origin: "https://github.com/Example/repo", Target: "main"}
	makePage := func() livePage {
		return describePage(published{State: s}, task.Spec{Order: "ok"}, o, agreement.Page{Title: "test"}, "T1", "instance")
	}
	action := func(p livePage, key string, want ...string) {
		t.Helper()
		v, err := p.command(terminal.Intent{Key: key, Version: p.Version})
		if len(want) == 0 && err == nil || !slices.Equal(v, want) {
			t.Fatal(key, v, want, err)
		}
	}
	p := makePage()
	if !strings.Contains(p.Confirm["u"], o.Origin) {
		t.Fatal(p.Confirm)
	}
	action(p, "u", "push", "4")
	action(p, "g")
	action(p, "h", "shelve", "4")
	s.Shelved = 4
	if paletteRow("T1", "instance", "waiting", task.Spec{Order: "ok"}, s, false) != nil {
		t.Fatal("shelved shown")
	}
	s.Public = &task.Publication{Transfer: task.Transfer{Tree: "abc"}, Ref: publicRef(o, "abc"), Pushed: true}
	q := makePage()
	action(q, "h", "unshelve", "4")
	action(q, "g", "pr", "4")
	action(q, "u")
	if q.Version == p.Version || !strings.Contains(q.Confirm["g"], "Example/repo") {
		t.Fatal(q)
	}
	s.Public.Pending = true
	q = makePage()
	action(q, "m")
	action(q, "u")
	action(q, "g")
	s.Public.Pending = false
	s.Public.URL = o.Origin + "/pull/2"
	action(makePage(), "g")
}
