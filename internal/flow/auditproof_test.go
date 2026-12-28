package flow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/exercise"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func TestAppliedAuditReopensBoundChecksAndReview(t *testing.T) {
	o, j := fixture(t)
	put(t, o.Tree, "clamp.py", good+"\n")
	loadCandidate(t, &j, 1, "check")
	do(t, j)
	j.ask = func(context.Context, seat.Request, []byte) (seat.Reply, error) { return respond(cleanAnswer()), nil }
	loadCandidate(t, &j, 1, "review")
	do(t, j)
	st := task.State{Gate: &gate.State{Segment: 1, Contract: 1}, Delivery: &task.Delivery{Transfer: task.Transfer{Code: j.Key[2], Tree: j.Key[2]}, Page: 5}, Reports: j.Reports}
	p := &atlas.Part{Instance: j.Instance, Page: 5}
	var d deliveryEvidence
	check(t, d.reopen(j.Dir, p, j.Spec, o, st))
	a := d.Checked.Checks["A1"]
	if d.Checked.Tree != j.Key[2] || d.Integrated != nil || a.Before == nil || a.Before.OK || a.Replay == nil || a.Replay.Outcomes["test_neg"] != evidence.Failed || !a.After.OK || a.Tests["A1.1"].Outcome != evidence.Pass || a.Exempt {
		t.Fatalf("lost original, replay or actual result: %+v", a)
	}
	p.Page = 4
	if d.reopen(j.Dir, p, j.Spec, o, st) == nil {
		t.Fatal("stale delivery page")
	}
	p.Page = 5
	st.Delivery.Tree = o.Base
	if d.reopen(j.Dir, p, j.Spec, o, st) == nil {
		t.Fatal("no integration proof for another tree")
	}
	st.Delivery.Tree = j.Key[2]
	st.Gate.Contract++
	if d.reopen(j.Dir, p, j.Spec, o, st) == nil {
		t.Fatal("borrowed prior contract")
	}
	st.Gate.Contract--
	for _, stage := range []string{"check", "review"} {
		c := j.Reports[j.Slot(stage)]
		path := filepath.Join(j.Dir, c.Dir, "receipt.json")
		b, e := os.ReadFile(path)
		check(t, e)
		check(t, os.WriteFile(path, append(b, ' '), 0600))
		if d.reopen(j.Dir, p, j.Spec, o, st) == nil {
			t.Fatal("changed receipt", stage)
		}
		check(t, os.WriteFile(path, b, 0600))
	}
}

func TestAuditFactsKeepActualActionsButOmitPrivateLedger(t *testing.T) {
	o, _ := fixture(t)
	c := &evidence.Checks{Items: map[string]evidence.Measurement{"A1": {OK: true, Detail: "private-test-log"}}, Cases: map[string]evidence.Test{"A1.1": {Outcome: evidence.Pass, Detail: "private-test-trace"}}}
	r := Record{Calls: []Call{{Session: "private-identity"}}, Trial: &exercise.Report{Mode: "cli",
		Observations: []exercise.Observation{{ID: "A2.1", Action: "app 135", Seen: "退出码 0\nETA=2h15\n", Artifact: "private-path"}, {ID: "A2.2", Seen: "token=private-value"}},
		Marks:        []exercise.Mark{{ID: "A2.2", Conclusion: "待核实"}, {ID: "A2.1", Conclusion: "通过"}}}}
	x, e := examined(o, o.Base, c, r)
	check(t, e)
	if len(x.Operations) != 2 || x.Operations[0].Seen != "退出码 0\nETA=2h15\n" || x.Operations[0].Verdict != "通过" || x.Operations[0].Action != "app 135" || x.Checks["A1"].Replay != nil || strings.Contains(string(task.JSON(x)), "private-") {
		t.Fatal("incorrect or excessive disclosure")
	}
	if len(auditText(strings.Repeat("x", 4097))) >= 4096 {
		t.Fatal("unbounded reviewer input")
	}
	delete(c.Cases, "A1.1")
	if _, e = examined(o, o.Base, c, r); e == nil {
		t.Fatal("missing test")
	}
	delete(c.Items, "A1")
	if _, e = examined(o, o.Base, c, r); e == nil {
		t.Fatal("missing check")
	}
}

func TestAuditAdoptionDerivesGapsFromFrozenCoverage(t *testing.T) {
	_, o, v, j := mapTrial(t)
	a := mapAudit{Revision: v.Revision, Instance: j.Instance, Deliveries: map[string]deliveryEvidence{}, Calls: []Call{{Role: "audit"}}}
	for _, b := range o.Map.Blocks {
		p := v.Part(b.ID)
		p.Candidate, p.State, p.Basis = digest(b), "done", v.Basis(b)
		p.Tree = strings.Repeat("a", 40)
		a.Parts = append(a.Parts, p.Candidate)
		a.Deliveries[p.ID] = deliveryEvidence{Candidate: p.Candidate, Repo: b.Repo, Merged: p.Tree}
		for _, id := range []string{b.Requirements[0], strings.Replace(b.Requirements[0], "R", "A", 1)} {
			row := Fulfillment{ID: id, State: "done", Evidence: quote{b.ID + "/app.py", 1, 1, "run()"}, Reason: "verified"}
			if id == "A2" {
				row.State, row.Reason = "partial", "missing integration"
			}
			a.Coverage = append(a.Coverage, row)
		}
	}
	id := digest(a)
	put(t, j.Dir, "parts/"+id+".audit", string(task.JSON(a)))
	missing, e := AdoptAudit(j.Dir, j.Instance, o, v, id)
	if e != nil || len(missing) != 1 || missing[0] != "R2" {
		t.Fatal(missing, e)
	}
	v.Parts[1].Basis = "stale"
	if _, e = AdoptAudit(j.Dir, j.Instance, o, v, id); e == nil {
		t.Fatal("stale dependency accepted")
	}
	v.Parts[1].Basis = v.Basis(o.Map.Blocks[1])
	v.Parts[0].Candidate = digest("replacement")
	if _, e = AdoptAudit(j.Dir, j.Instance, o, v, id); e == nil {
		t.Fatal("stale candidate accepted")
	}
	v.Parts[0].Candidate = a.Parts[0]
	a.Coverage[3].State = "done"
	put(t, j.Dir, "parts/"+id+".audit", string(task.JSON(a)))
	if _, e = AdoptAudit(j.Dir, j.Instance, o, v, id); e == nil {
		t.Fatal("tampered answer accepted")
	}
}
