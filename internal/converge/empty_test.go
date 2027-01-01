package converge

import (
	"encoding/json"
	"testing"
)

// Every exported function takes empty or missing input without crashing and
// fails closed: with no facts nothing is admitted, closed, accepted or passed.
func TestExportedFunctionsTakeEmptyInput(t *testing.T) {
	blank := Finding{ID: "X", Severity: SeverityBlocker}
	withEv := blocker("X")
	tsFinding := testStrength("T", "x")
	if a := AdmitFinding(Finding{}, nil); a.Admitted || a.Downgrade != nil {
		t.Errorf("empty finding is advice: %+v", a)
	}
	for _, f := range []Finding{blank, withEv, tsFinding} {
		if a := AdmitFinding(f, nil); a.Admitted || a.Downgrade == nil {
			t.Errorf("%s with no facts: %+v", f.ID, a)
		}
	}
	if r, _ := CheckEvidence(withEv, nil); r != ReasonEvidenceMismatch {
		t.Errorf("CheckEvidence: %s", r)
	}
	if CheckBasis(Basis{}, nil) != ReasonNoBasis || CheckBasis(Basis{CriterionID: "P1/A2"}, nil) != ReasonNoBasis {
		t.Error("CheckBasis without a contract")
	}
	if MutationProblem(Mutation{}, nil) == "" || MutationProblem(*tsFinding.Mutation, nil) == "" {
		t.Error("MutationProblem without facts")
	}
	if QuoteHolds(nil, Evidence{}) {
		t.Error("QuoteHolds")
	}
	if r := CloseMutation(Mutation{}, nil); r.Status != CloseReturnToReviewer {
		t.Errorf("CloseMutation: %+v", r)
	}
	if AcceptDispute(Dispute{}, nil) || AcceptDispute(Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "x"}}, nil) || AcceptDispute(Dispute{Kind: DisputeCounterTest}, nil) || AcceptDispute(Dispute{Kind: DisputeNonGoal, NonGoalID: "N-1"}, nil) {
		t.Error("AcceptDispute without facts")
	}
	if VerifyCounterexample(nil, nil) != ReasonNoCounterexample || VerifyCounterexample(nil, baseCtx()) != ReasonNoCounterexample {
		t.Error("nil counterexample")
	}
	for _, k := range []string{"", CounterCoverageGap, CounterRepoFact, CounterSplitStructure, CounterWalkthrough} {
		if VerifyCounterexample(&Counterexample{Kind: k}, nil) != ReasonCounterexampleUnproved {
			t.Errorf("counterexample %q without facts", k)
		}
	}
	for _, st := range []string{"", StructurePathOverlap, StructureCycle, StructureUnassigned, StructureNoCriteria} {
		if StructureHolds(Split{}, st, nil, "") {
			t.Errorf("structure %q on an empty split", st)
		}
	}
	var nc *Contract
	if nc.HasCriterion("P1", KindCode, "P1/A1") || nc.Exists("R-1") || nc.IsContractPath("contract.json") || nc.IsNonGoal("N-1") {
		t.Error("nil contract knows nothing")
	}
	if cl, cv := nc.Covers("P1", "R-1"); cl || cv {
		t.Error("nil contract covers nothing")
	}
	// A nil *Contract inside the interface is not a nil interface.
	c := &AdmitContext{Contract: nc}
	if CheckBasis(Basis{CriterionID: "P1/A2"}, c) != ReasonNoBasis || Route(Target{Path: "contract.json"}, nc, KindCode) != KindCode {
		t.Error("typed nil contract")
	}
	if Route(Target{}, nil, "") != "" || IsTestStrength(Target{Path: "tests/a"}, nil) {
		t.Error("Route / IsTestStrength without facts")
	}
	if _, ok := CleanPath(""); ok {
		t.Error("CleanPath empty")
	}
	if ch, err := ChangesFromDiff(""); err != nil || len(ch.Changed) != 0 || len(ch.Lines) != 0 {
		t.Errorf("ChangesFromDiff empty: %+v %v", ch, err)
	}
	if OnChangedLines(nil, nil) || len(PatchFiles("")) != 0 || len(SplitHunks("")) != 0 {
		t.Error("diff helpers on empty input")
	}
	if FailureSignature("") == "" || CheckStalled(nil, nil) {
		t.Error("check helpers on empty input")
	}
	if _, tripped := FuseTripped(Fuses{}, Usage{}); tripped {
		t.Error("zero fuses are off")
	}
	if d := EvaluateProgress(ProgressInput{}); d.Action != ActionContinue {
		t.Errorf("EvaluateProgress: %+v", d)
	}
}

func TestLedgerTakesEmptyInput(t *testing.T) {
	// A nil ledger has nothing, passes nothing and processes nothing.
	var nl *Ledger
	if nl.Entry("X") != nil || nl.Open() != nil || nl.Feedback(KindCode) != nil || nl.Passed() {
		t.Error("nil ledger reads")
	}
	if r := nl.Review(ReviewInput{}); r.Error != ErrNoLedger || r.Returned || r.Rounds != nil {
		t.Errorf("nil ledger review: %+v", r)
	}
	if _, _, err := nl.Commit(nil, nil, nil, ""); err == nil {
		t.Error("nil ledger commit")
	}
	// The zero value works as an empty ledger.
	var zl Ledger
	if r := zl.Review(ReviewInput{}); r.Returned || r.Error != "" || len(r.Rounds) != 0 {
		t.Errorf("zero ledger, empty receipt: %+v", r)
	}
	if !zl.Passed() || len(zl.Feedback(KindCode)) != 0 {
		t.Error("zero ledger reads")
	}
	r := zl.Review(ReviewInput{Receipt: ReviewReceipt{Findings: []Finding{withQuote()}}, Context: AdmitContext{Repo: testRepo()}})
	if r.Returned || len(zl.Open()) != 1 || r.Decisions[""].Action != ActionContinue {
		t.Errorf("zero ledger, one finding: %+v", r)
	}
	if _, _, err := (&Ledger{}).Commit(nil, []NewOutcome{{Finding: blocker("H"), Lane: KindCode, Admission: Admission{Admitted: true}}}, nil, ""); err != nil {
		t.Errorf("zero ledger commit: %v", err)
	}
	// A ledger loaded from JSON with null entries and null lanes.
	var jl Ledger
	if err := json.Unmarshal([]byte(`{"entries":[null,{"id":"F-1","lane":"code","Finding":{"id":"F-1"},"status":"open"}],"lanes":{"code":null}}`), &jl); err != nil {
		t.Fatal(err)
	}
	if jl.Entry("F-1") == nil || len(jl.Open()) != 1 || len(jl.Feedback(KindCode)) != 1 {
		t.Error("null entries are skipped")
	}
	r = jl.Review(ReviewInput{Receipt: ReviewReceipt{Carried: []CarriedStatus{{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}}, Findings: []Finding{withQuote()}}, Context: AdmitContext{Repo: testRepo()}})
	if r.Returned || jl.Entry("F-1").Status != EntryClosed || r.Rounds[KindCode].N != 1 {
		t.Errorf("loaded ledger review: %+v", r)
	}
}

// withQuote: a first-round blocker with a verbatim quote and a defect class,
// admissible with nothing but a repo.
func withQuote() Finding {
	f := blocker("N-1")
	f.Basis = Basis{DefectClass: "crash", Mechanism: "nil map write"}
	return f
}
