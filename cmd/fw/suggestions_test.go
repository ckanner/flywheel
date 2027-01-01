package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/converge"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
	"github.com/ckanner/flywheel/internal/terminal"
)

func TestDeliverySuggestionsRequireCurrentSelection(t *testing.T) {
	s := &task.State{Gate: &gate.State{Wait: &gate.Wait{ID: 12, Kind: "deliver"}}}
	o := flow.Order{Before: evidence.Before{Questions: []evidence.Failure{{ID: "A1", Text: "existing"}, {ID: "A2", Text: "fixed"}}}, Decisions: map[string]string{"A1": evidence.Leave, "A2": evidence.Fix}}
	n, e := readNotes("v1", o, s, "instance", t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	rec := flow.Record{Book: &evidence.Book{Advice: []converge.Advice{
		{ID: "F1", Source: "written", Text: "add samples"},
		{ID: "F2", Source: "downgraded", Text: "ignored by default"},
		{ID: "F3", Source: "overruled-still-open", Text: "separate concerns\n--merge"},
	}, Ledger: &converge.Ledger{Entries: []*converge.Entry{{ID: "F4", Status: converge.EntryWithdrawn, WithdrawReason: "counterexample"}}}}}
	n.add(rec)
	n.add(rec)
	v := livePage{bindings: map[string][]string{}}
	v.Inputs = map[string]string{}
	v.Confirm = map[string]string{}
	v.Version = "v1"
	n.show(&v, s)
	if len(n.left) != 2 || !strings.Contains(n.left[0], "existing") || !strings.Contains(n.left[1], "counterexample") || len(n.items) != 3 || v.Confirm["f"] == "" {
		t.Fatal(n, v.Confirm)
	}
	i := terminal.Intent{Version: v.Version, Key: "f", Text: "3， 1"}
	args, err := v.command(i)
	if err != nil || len(args) != 3 || args[0] != "rework" || args[1] != "12" || !strings.Contains(args[2], "add samples") || strings.Contains(args[2], "ignored by default") || !strings.Contains(args[2], "concerns\\n--merge") {
		t.Fatal(args, err)
	}
	for _, text := range []string{"", "1,", "0", "4", "2,2", "+2", "F1", "1;2", "-2", "3 1"} {
		i.Text = text
		if _, e := v.command(i); e == nil {
			t.Fatal(text)
		}
	}
	i.Key = "t"
	i.Text = "2"
	if a, e := v.command(i); e != nil || len(a) != 2 || a[0] != "remember" || !strings.Contains(a[1], "ignored by default") {
		t.Fatal(a, e)
	}
	v.Version = "v2"
	if _, e := v.command(i); e == nil {
		t.Fatal("stale suggestion")
	}
	i.Version = "v2"
	if _, e := v.command(i); e == nil {
		t.Fatal("stale receipt")
	}
	s.Gate.Done = true
	s.Gate.Wait = nil
	v.bindings = map[string][]string{}
	n.show(&v, s)
	if len(v.bindings["f"]) != 0 || len(v.bindings["t"]) == 0 {
		t.Fatal(v.bindings)
	}
	c := task.Certificate{Order: o.Digest(), Instance: "instance", Dir: filepath.Join("rounds", "1", "review", "out")}
	s.Reports = map[string]task.Certificate{"1/1/review": c}
	if _, e = readNotes("v2", o, s, "instance", t.TempDir()); e == nil {
		t.Fatal("missing receipt")
	}
}
