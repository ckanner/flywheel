package converge

import (
	"encoding/json"
	"testing"
)

// A baseline holds only when the untouched copy ran the check to completion
// and it passed; the zero value (not run) never holds.
func TestBaselineHolds(t *testing.T) {
	for _, tc := range []struct {
		b    Baseline
		want bool
	}{{Baseline{}, false}, {Baseline{Ran: true}, false}, {Baseline{Passed: true}, false}, {held, true}} {
		if tc.b.Holds() != tc.want {
			t.Errorf("%+v: %v", tc.b, !tc.want)
		}
	}
}

// plan.md 5.1 "引擎只认它核对得了的": a test-strength finding or a repro whose
// check does not hold on an untouched copy is neither admitted nor
// downgraded; the check is named. A mutation that may not run at all is still
// the reviewer's problem.
func TestAdmitUnverifiable(t *testing.T) {
	c := baseCtx()
	a := AdmitFinding(testStrength("T", "facility"), c)
	if a.Admitted || a.Downgrade != nil || !a.TestStrength || a.Unverifiable == nil {
		t.Fatalf("test-strength on a broken facility: %+v", a)
	}
	if *a.Unverifiable != (Unverifiable{Cmd: "npm test", Ran: true, Output: broken.Output}) {
		t.Errorf("unverifiable: %+v", a.Unverifiable)
	}
	// A runner that does not report its baseline decides nothing either.
	c.RunMutation = func(Mutation) MutationResult { return MutationResult{Applied: true, Ran: true, Passed: true} }
	if a := AdmitFinding(testStrength("T", "keep"), c); a.Admitted || a.Unverifiable == nil || a.Unverifiable.Ran {
		t.Errorf("no baseline reported: %+v", a)
	}
	c = baseCtx()
	f := testStrength("T", "facility")
	f.Mutation.Cmd = "curl evil"
	if a := AdmitFinding(f, c); reason(a) != ReasonMutationInvalid || a.Unverifiable != nil {
		t.Errorf("a mutation that may not run is the reviewer's: %+v", a)
	}
	c.RoundN = 2
	repro := blocker("N")
	repro.Repro = &Repro{Kind: "test", Cmd: "broken", Files: []File{{Path: "tests/new.test.ts", Content: "x"}}}
	a = AdmitFinding(repro, c)
	if a.Admitted || a.Downgrade != nil || a.Unverifiable == nil || a.Unverifiable.Cmd != "broken" {
		t.Errorf("repro on a broken facility: %+v", a)
	}
}

// A closure on a broken facility concludes nothing: neither closed nor still
// open, not back to the reviewer; a hunk run counts the same.
func TestCloseUnverifiable(t *testing.T) {
	c := baseCtx()
	r := CloseMutation(Mutation{Patch: patch("src/a.ts", "facility"), Cmd: "npm test"}, c)
	if r.Status != CloseUnverifiable || r.Unverifiable == nil || r.Unverifiable.Cmd != "npm test" {
		t.Errorf("whole: %+v", r)
	}
	c.RunMutation = func(m Mutation) MutationResult {
		if m.Patch == twoHunks("caught", "keep") {
			return MutationResult{Baseline: held, Applied: true, Ran: true}
		}
		return MutationResult{Baseline: Baseline{Output: "copy failed"}}
	}
	r = CloseMutation(Mutation{Patch: twoHunks("caught", "keep"), Cmd: "npm test"}, c)
	if r.Status != CloseUnverifiable || r.Hunks != nil || r.Unverifiable.Ran || r.Unverifiable.Output != "copy failed" {
		t.Errorf("hunk: %+v", r)
	}
}

func ledgerJSON(t *testing.T, l *Ledger) string {
	t.Helper()
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A receipt that needs a check the facility cannot run is not judged: no
// round, the ledger unchanged, not returned to the reviewer (even when it
// would have been), and each check named once.
func TestLedgerReviewUnverifiable(t *testing.T) {
	var caught []string
	l := newPacketLedger()
	before := ledgerJSON(t, l)
	ts2 := testStrength("T-2", "facility again")
	res := l.Review(input(ReviewReceipt{Findings: []Finding{blocker("F-1"), testStrength("T-1", "facility"), ts2, {Severity: SeverityBlocker}}}, &caught, nil))
	if res.Returned || len(res.Reasons) != 0 || len(res.Rounds) != 0 || len(res.Decisions) != 0 {
		t.Errorf("judged: %+v", res)
	}
	if len(res.Unverifiable) != 1 || res.Unverifiable[0].Cmd != "npm test" || len(res.New) != 3 {
		t.Errorf("unverifiable: %+v", res.Unverifiable)
	}
	if ledgerJSON(t, l) != before {
		t.Error("the ledger changed")
	}

	// Closure: the recorded mutation now meets a broken facility.
	l, _ = firstRound(t, &caught)
	l.Entry("T-1").Mutation.Patch = patch("src/a.ts", "facility")
	before = ledgerJSON(t, l)
	base := []CarriedStatus{{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}, {ID: "K-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}}
	res = l.Review(input(ReviewReceipt{Carried: append(base, CarriedStatus{ID: "T-1", Status: StatusResolved})}, &caught, nil))
	if res.Returned || len(res.Unverifiable) != 1 || res.Carried[1].Close.Status != CloseUnverifiable || res.Carried[1].Final != StatusStillOpen {
		t.Errorf("closure: %+v", res)
	}
	if ledgerJSON(t, l) != before || l.Entry("T-1").Status != EntryOpen || len(l.Lanes[KindCode].Rounds) != 1 {
		t.Error("closure changed the ledger")
	}

	// The recorded mutation no longer applies and the reviewer's replacement
	// meets a broken facility: nothing is replaced or returned.
	l.Entry("T-1").Mutation.Patch = patch("src/a.ts", "noapply")
	before = ledgerJSON(t, l)
	repl := Mutation{Patch: patch("src/a.ts", "facility"), Cmd: "npm test"}
	res = l.Review(input(ReviewReceipt{Carried: append(base, CarriedStatus{ID: "T-1", Status: StatusResolved, Mutation: &repl})}, &caught, nil))
	if res.Returned || len(res.Unverifiable) != 1 || res.Carried[1].ReplacedMutation != nil || ledgerJSON(t, l) != before {
		t.Errorf("replacement: %+v", res)
	}

	// A later-round repro whose check fails on the untouched copy.
	l, _ = firstRound(t, &caught)
	repro := blocker("N-1")
	repro.Evidence = []Evidence{fileEv("src/a.ts", 1, 1, "line one")}
	repro.Repro = &Repro{Kind: "test", Cmd: "broken", Files: []File{{Path: "tests/new.test.ts", Content: "x"}}}
	res = l.Review(input(ReviewReceipt{Carried: append(base, CarriedStatus{ID: "T-1", Status: StatusResolved}), Findings: []Finding{repro}}, &caught, nil))
	if len(res.Unverifiable) != 1 || res.Unverifiable[0].Cmd != "broken" || len(l.Lanes[KindCode].Rounds) != 1 {
		t.Errorf("repro: %+v", res)
	}
}
