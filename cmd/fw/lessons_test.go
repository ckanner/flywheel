package main

import (
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

func TestCorrectionsUseOnlyAdoptedReceiptsAndRequests(t *testing.T) {
	var u task.Usage
	e := event{Seq: 1, Kind: "check.result", Data: facts{Result: &result{Fails: []issue{{"A1", "a real failed check"}}}}}
	rememberCorrection(&u, e)
	e.Data.Certificate = &task.Certificate{Stage: "review"}
	rememberCorrection(&u, e)
	if len(u.Corrections) != 0 {
		t.Fatal("unadopted result")
	}
	e.Data.Certificate.Stage = "check"
	rememberCorrection(&u, e)
	e = event{Seq: 2, Kind: "ctl.rework", Data: facts{Message: &task.Message{Op: "rework", Args: []string{"4", "Validate empty input"}}, Refusal: "old page"}}
	rememberCorrection(&u, e)
	if len(u.Corrections) != 1 {
		t.Fatal(u.Corrections)
	}
	e.Data.Refusal = ""
	e.Seq = 3
	rememberCorrection(&u, e)
	rememberCorrection(&u, e)
	e = event{Seq: 4, Kind: "review.result", Data: facts{Certificate: &task.Certificate{Stage: "review"}, Result: &result{Open: []issue{{"F1", "later disproved"}}}}}
	rememberCorrection(&u, e)
	if len(u.Corrections) != 3 {
		t.Fatal(u.Corrections)
	}
	s := task.State{Gate: gate.New(1), Usage: &u, Rulings: []task.Ruling{{Side: "dev", Issue: "F1"}}, Delivery: &task.Delivery{Status: task.Applied, Transfer: task.Transfer{End: strings.Repeat("e", 40)}}}
	inst := task.Token()
	o := flow.Order{Root: t.TempDir(), Task: "T1"}
	if _, e := lessonSource(o, &s, inst); e == nil {
		t.Fatal("advice before delivery")
	}
	s.Gate.Done = true
	a, err := lessonSource(o, &s, inst)
	if err != nil || len(a.Facts) != 2 || a.Facts[1].Number != 3 || strings.Contains(a.Prompt(), "disproved") {
		t.Fatal(a, err)
	}
	if len(u.Corrections) != 3 {
		t.Fatal("changed event history")
	}
}
