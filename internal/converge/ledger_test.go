package converge

import (
	"reflect"
	"strings"
	"testing"
)

func newPacketLedger() *Ledger {
	return NewLedger(Scope{Artifact: "P1", Milestone: "M1"}, Options{Main: KindCode, ExpectedRounds: 3, ChurnWindow: 3})
}

// caughtRunner: a mutation is caught when its patch contains any of the
// substrings in *caught; patches containing "noapply" do not apply.
func caughtRunner(caught *[]string) func(Mutation) MutationResult {
	return func(m Mutation) MutationResult {
		switch {
		case strings.Contains(m.Patch, "facility"):
			return MutationResult{Baseline: broken}
		case strings.Contains(m.Patch, "noapply"):
			return MutationResult{Baseline: held}
		}
		for _, s := range *caught {
			if strings.Contains(m.Patch, s) {
				return MutationResult{Baseline: held, Applied: true, Ran: true}
			}
		}
		return MutationResult{Baseline: held, Applied: true, Ran: true, Passed: true}
	}
}

func input(rc ReviewReceipt, caught *[]string, changes map[string]Changes) ReviewInput {
	c := *baseCtx()
	c.RunMutation = caughtRunner(caught)
	return ReviewInput{Receipt: rc, Context: c, Changes: changes, CandidateID: "cand"}
}

func missingCriterion(id string) Finding {
	return Finding{ID: id, Severity: SeverityBlocker, Target: Target{Kind: TargetContractCheck}, Basis: Basis{CriterionID: "R-2"},
		Evidence: []Evidence{fileEv("src/a.ts", 1, 1, "line one")}}
}

func stillOpen(id, why string) CarriedStatus {
	return CarriedStatus{ID: id, Status: StatusStillOpen, Unresolved: why, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}
}

// firstRound admits F-1 (code), T-1 (test-strength) and K-1 (architect lane),
// lists A-1 as written advice and downgrades D-1.
func firstRound(t *testing.T, caught *[]string) (*Ledger, ReviewResult) {
	t.Helper()
	l := newPacketLedger()
	noBasis := blocker("D-1")
	noBasis.Basis = Basis{}
	advice := blocker("A-1")
	advice.Severity, advice.Fix = SeverityAdvice, "consider renaming"
	res := l.Review(input(ReviewReceipt{Round: 1, Findings: []Finding{blocker("F-1"), testStrength("T-1", "t1"), advice, noBasis, missingCriterion("K-1")}}, caught, nil))
	if res.Returned {
		t.Fatalf("round 1 returned: %+v", res.Reasons)
	}
	return l, res
}

func TestLedgerLanesAndRounds(t *testing.T) {
	var caught []string
	l, r1 := firstRound(t, &caught)
	if !reflect.DeepEqual(r1.Rounds[KindCode].NewAdmitted, []string{"F-1", "T-1"}) || !reflect.DeepEqual(r1.Rounds[KindContract].NewAdmitted, []string{"K-1"}) {
		t.Fatalf("lanes: %+v", r1.Rounds)
	}
	if r1.Decisions[KindCode].Action != ActionContinue || r1.Decisions[KindContract].Action != ActionContinue {
		t.Errorf("round 1 decisions: %+v", r1.Decisions)
	}
	if len(r1.Advice) != 2 || r1.Advice[0].Source != "written" || r1.Advice[0].Text != "consider renaming" || r1.Advice[1].Source != "downgraded" {
		t.Errorf("advice: %+v", r1.Advice)
	}
	if d := r1.Rounds[KindCode].Downgraded; len(d) != 1 || d[0].ID != "D-1" || d[0].Reason != ReasonNoBasis {
		t.Errorf("downgraded: %+v", d)
	}
	if e := l.Entry("T-1"); !e.TestStrength || e.Mutation == nil || e.OpenedRound != 1 {
		t.Errorf("T-1 entry: %+v", e)
	}

	// Round 2: F-1 resolved; T-1 reported resolved but its mutation still
	// passes, so the engine keeps it open; K-1 still open in the architect lane.
	r2 := l.Review(input(ReviewReceipt{Round: 2, Carried: []CarriedStatus{
		{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}},
		{ID: "T-1", Status: StatusResolved},
		stillOpen("K-1", "the disk criterion still exits 0 on a full disk"),
	}}, &caught, nil))
	if r2.Returned {
		t.Fatalf("round 2 returned: %+v", r2.Reasons)
	}
	code, arch := r2.Rounds[KindCode], r2.Rounds[KindContract]
	if code.N != 2 || !reflect.DeepEqual(code.Closed, []string{"F-1"}) || !reflect.DeepEqual(code.StillOpen, []string{"T-1"}) {
		t.Errorf("code round 2: %+v", code)
	}
	if r2.Decisions[KindCode].Action != ActionContinue {
		t.Errorf("code decision: %+v", r2.Decisions[KindCode])
	}
	if arch.N != 2 || r2.Decisions[KindContract].Pattern != PatternNoClose || r2.Decisions[KindContract].Action != ActionEscalate {
		t.Errorf("architect lane: %+v %+v", arch, r2.Decisions[KindContract])
	}
	if !l.Lanes[KindContract].Escalated || l.Lanes[KindCode].Escalated {
		t.Error("escalation is per lane")
	}
	if co := r2.Carried[1]; co.ID != "T-1" || !co.EngineOverrode || co.Final != StatusStillOpen || co.Close.Status != CloseStillOpen {
		t.Errorf("T-1 outcome: %+v", co)
	}
	fb := l.Feedback(KindCode)
	if len(fb) != 1 || fb[0].ID != "T-1" || fb[0].New || fb[0].Mutation == nil || !reflect.DeepEqual(fb[0].Uncaught, []int{0}) {
		t.Errorf("code feedback: %+v", fb)
	}
	fa := l.Feedback(KindContract)
	if len(fa) != 1 || fa[0].Unresolved != "the disk criterion still exits 0 on a full disk" || len(fa[0].Evidence) != 1 {
		t.Errorf("architect feedback: %+v", fa)
	}

	// Round 3: everything closes; the lanes and the scope pass.
	caught = append(caught, "t1")
	r3 := l.Review(input(ReviewReceipt{Round: 3, Carried: []CarriedStatus{
		stillOpen("T-1", "the clamp is still untested"),
		{ID: "K-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}},
	}}, &caught, nil))
	if r3.Decisions[KindCode].Action != ActionPass || r3.Decisions[KindContract].Action != ActionPass || !l.Passed() {
		t.Errorf("round 3: %+v passed=%v", r3.Decisions, l.Passed())
	}
	// Expected rounds flag only the main lane.
	if r3.Decisions[KindCode].OverExpected || r3.Decisions[KindContract].OverExpected {
		t.Error("3 rounds is within expectation")
	}
	if fb := l.Feedback(KindCode); len(fb) != 0 {
		t.Errorf("nothing left: %+v", fb)
	}
}

// Key case (plan.md 5.1, trial C/C2 M02-T03 r2 round 2 F-8): the reviewer says
// still open, the engine's whole-patch run is caught: the engine wins, the
// finding closes and the reviewer's explanation becomes advice.
func TestKeyCaseEngineOverrulesStillOpen(t *testing.T) {
	var caught []string
	l, _ := firstRound(t, &caught)
	caught = append(caught, "t1")
	r := l.Review(input(ReviewReceipt{Round: 2, Carried: []CarriedStatus{
		{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}},
		stillOpen("T-1", "the negative control throws before the tick it should exercise"),
		stillOpen("K-1", "still missing"),
	}}, &caught, nil))
	if r.Returned {
		t.Fatalf("returned: %+v", r.Reasons)
	}
	co := r.Carried[1]
	if co.Final != EntryClosed || !co.EngineOverrode || co.Reported != StatusStillOpen {
		t.Errorf("T-1: %+v", co)
	}
	if len(r.Advice) != 1 || r.Advice[0].Source != "overruled-still-open" || !strings.Contains(r.Advice[0].Text, "negative control") {
		t.Errorf("advice: %+v", r.Advice)
	}
	if l.Entry("T-1").Status != EntryClosed {
		t.Error("closed in the ledger")
	}
}

// Key case (plan.md 5.1): closing needs the whole patch and every hunk caught.
// Here the developer's new test catches hunk 1 only; the reviewer reports
// resolved, the engine keeps it open and names hunk 2.
func TestKeyCaseWholeThenEveryHunk(t *testing.T) {
	var caught []string
	l := newPacketLedger()
	f := testStrength("T-2", "x")
	f.Mutation.Patch = twoHunks("first", "second")
	if r := l.Review(input(ReviewReceipt{Round: 1, Findings: []Finding{f}}, &caught, nil)); r.Returned || len(l.Open()) != 1 {
		t.Fatalf("round 1: %+v", r)
	}
	caught = append(caught, "first")
	r := l.Review(input(ReviewReceipt{Round: 2, Carried: []CarriedStatus{{ID: "T-2", Status: StatusResolved}}}, &caught, nil))
	co := r.Carried[0]
	if co.Final != StatusStillOpen || co.Close.Status != CloseStillOpen || !reflect.DeepEqual(co.Close.Uncaught, []int{2}) || len(co.Close.Hunks) != 2 {
		t.Errorf("T-2: %+v %+v", co, co.Close)
	}
	if r.Decisions[KindCode].Pattern != PatternNoClose {
		t.Errorf("decision: %+v", r.Decisions[KindCode])
	}
	if fb := l.Feedback(KindCode); len(fb) != 1 || !reflect.DeepEqual(fb[0].Uncaught, []int{2}) {
		t.Errorf("feedback names hunk 2: %+v", fb)
	}
	caught = append(caught, "second")
	r = l.Review(input(ReviewReceipt{Round: 3, Carried: []CarriedStatus{stillOpen("T-2", "hunk 2")}}, &caught, nil))
	if r.Carried[0].Final != EntryClosed || r.Decisions[KindCode].Action != ActionPass {
		t.Errorf("round 3: %+v", r)
	}
}

// Key case (plan.md 5.2 rule 2): still-open without an explanation, or without
// this round's evidence, goes back to the reviewer and is not a round.
func TestKeyCaseStillOpenNeedsExplanation(t *testing.T) {
	var caught []string
	l, _ := firstRound(t, &caught)
	before := len(l.Lanes[KindCode].Rounds)
	r := l.Review(input(ReviewReceipt{Round: 2, Carried: []CarriedStatus{
		{ID: "F-1", Status: StatusStillOpen, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}},
		{ID: "T-1", Status: StatusResolved},
		{ID: "K-1", Status: StatusStillOpen, Unresolved: "why", Evidence: []Evidence{{Kind: EvidenceFileLines, Path: "src/a.ts", StartLine: 1}}},
	}}, &caught, nil))
	if !r.Returned || codes(r.Reasons) != "still-open-without-unresolved:F-1 still-open-without-evidence:K-1" {
		t.Errorf("reasons: %v", codes(r.Reasons))
	}
	if len(l.Lanes[KindCode].Rounds) != before || l.Entry("F-1").Status != EntryOpen {
		t.Error("a returned receipt changes nothing")
	}
}

// Key case (plan.md 5.2 rule 3): a new blocker from round 2 on is admitted
// directly only when its cited lines changed this round; another line of a
// changed file needs a repro.
func TestKeyCaseChangedLinesNotFiles(t *testing.T) {
	var caught []string
	l, _ := firstRound(t, &caught)
	ch, err := ChangesFromDiff("--- a/src/a.ts\n+++ b/src/a.ts\n@@ -3 +3 @@\n-line 3\n+line three\n")
	if err != nil {
		t.Fatal(err)
	}
	onLine := blocker("N-1")
	onLine.Basis.CriterionID = "P1/A1"
	onLine.Evidence = []Evidence{fileEv("src/a.ts", 3, 3, "line three")}
	offLine := blocker("N-2")
	offLine.Basis = Basis{DefectClass: "data", Mechanism: "drops the last row"}
	r := l.Review(input(ReviewReceipt{Round: 2, Carried: []CarriedStatus{
		{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}, {ID: "T-1", Status: StatusResolved}, {ID: "K-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}},
	}, Findings: []Finding{onLine, offLine}}, &caught, map[string]Changes{KindCode: ch}))
	if r.Returned {
		t.Fatalf("returned: %+v", r.Reasons)
	}
	if !r.New[0].Admission.Admitted || !r.New[0].Admission.OnChanged {
		t.Errorf("N-1: %+v", r.New[0].Admission)
	}
	if r.New[1].Admission.Admitted || reason(r.New[1].Admission) != ReasonNoRepro {
		t.Errorf("N-2: %+v", r.New[1].Admission)
	}
	code := r.Rounds[KindCode]
	if !reflect.DeepEqual(code.NewOnChanged, []string{"N-1"}) || !reflect.DeepEqual(code.ChangedLines, map[string][]LineRange{"src/a.ts": {{3, 3}}}) {
		t.Errorf("round: %+v", code)
	}
}

func codes(rs []ReturnReason) string {
	var s []string
	for _, r := range rs {
		s = append(s, r.Code+":"+r.ID)
	}
	return strings.Join(s, " ")
}

func TestLedgerReturns(t *testing.T) {
	ok := func(id string) CarriedStatus {
		return CarriedStatus{ID: id, Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}
	}
	rename := blocker("F-9")
	distinct := blocker("F-9")
	distinct.DistinctFrom = "F-1"
	cases := []struct {
		name    string
		carried []CarriedStatus
		news    []Finding
		want    string
	}{
		{"missing", []CarriedStatus{ok("F-1"), ok("T-1")}, nil, "carried-missing:K-1"},
		{"duplicate", []CarriedStatus{ok("F-1"), ok("F-1"), ok("T-1"), ok("K-1")}, nil, "carried-duplicate:F-1"},
		{"invalid status", []CarriedStatus{{ID: "F-1", Status: "fixed"}, ok("T-1"), ok("K-1")}, nil, "carried-invalid-status:F-1"},
		{"withdrawal without reason", []CarriedStatus{{ID: "F-1", Status: StatusWithdrawn}, ok("T-1"), ok("K-1")}, nil, "withdrawn-without-reason:F-1"},
		{"suspected rename", []CarriedStatus{ok("F-1"), ok("T-1"), ok("K-1")}, []Finding{rename}, "suspected-rename:F-9"},
		{"id reused while open", []CarriedStatus{ok("F-1"), ok("T-1"), ok("K-1")}, []Finding{blocker("F-1")}, "id-reused-while-open:F-1"},
		{"finding without id", []CarriedStatus{ok("F-1"), ok("T-1"), ok("K-1")}, []Finding{blocker("")}, "finding-without-id:"},
		{"distinct-from accepted", []CarriedStatus{ok("F-1"), ok("T-1"), ok("K-1")}, []Finding{distinct}, ""},
	}
	line2 := map[string]Changes{KindCode: {Lines: map[string][]LineRange{"src/a.ts": {{2, 2}}}}}
	for _, tc := range cases {
		var caught []string
		l, _ := firstRound(t, &caught)
		caught = append(caught, "t1")
		r := l.Review(input(ReviewReceipt{Round: 2, Carried: tc.carried, Findings: tc.news}, &caught, line2))
		if codes(r.Reasons) != tc.want || r.Returned != (tc.want != "") {
			t.Errorf("%s: %q", tc.name, codes(r.Reasons))
		}
		if tc.want != "" && (len(l.Lanes[KindCode].Rounds) != 1 || len(l.Open()) != 3) {
			t.Errorf("%s: a returned receipt must not change the ledger", tc.name)
		}
	}
}

func TestLedgerStaleMutation(t *testing.T) {
	var caught []string
	l, _ := firstRound(t, &caught)
	l.Entry("T-1").Mutation.Patch = patch("src/a.ts", "noapply")
	base := []CarriedStatus{{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}, {ID: "K-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}}
	r := l.Review(input(ReviewReceipt{Round: 2, Carried: append(base, CarriedStatus{ID: "T-1", Status: StatusResolved})}, &caught, nil))
	if codes(r.Reasons) != "mutation-not-applicable:T-1" || r.Carried[1].Close.Status != CloseReturnToReviewer {
		t.Errorf("stale: %q %+v", codes(r.Reasons), r.Carried[1])
	}
	stale := Mutation{Patch: patch("src/a.ts", "still noapply"), Cmd: "npm test"}
	r = l.Review(input(ReviewReceipt{Round: 2, Carried: append(base, CarriedStatus{ID: "T-1", Status: StatusResolved, Mutation: &stale})}, &caught, nil))
	if codes(r.Reasons) != "mutation-not-applicable:T-1" || r.Carried[1].ReplacedMutation != nil {
		t.Errorf("stale replacement: %q", codes(r.Reasons))
	}
	bad := Mutation{Patch: patch("tests/a.test.ts", "x"), Cmd: "npm test"}
	r = l.Review(input(ReviewReceipt{Round: 2, Carried: append(base, CarriedStatus{ID: "T-1", Status: StatusResolved, Mutation: &bad})}, &caught, nil))
	if len(r.Reasons) != 1 || !strings.Contains(r.Reasons[0].Detail, "check path") {
		t.Errorf("invalid replacement: %+v", r.Reasons)
	}
	fresh := Mutation{Patch: patch("src/a.ts", "fresh"), Cmd: "npm test"}
	caught = append(caught, "fresh")
	r = l.Review(input(ReviewReceipt{Round: 2, Carried: append(base, CarriedStatus{ID: "T-1", Status: StatusResolved, Mutation: &fresh})}, &caught, nil))
	if r.Returned || r.Carried[1].Final != EntryClosed || r.Carried[1].ReplacedMutation == nil {
		t.Fatalf("replacement: %+v", r)
	}
	if l.Entry("T-1").Mutation.Patch != fresh.Patch {
		t.Error("the replacement is recorded")
	}
	// Withdrawing a test-strength finding with a reason needs no mutation run.
	l, _ = firstRound(t, &caught)
	r = l.Review(input(ReviewReceipt{Round: 2, Carried: append(base, CarriedStatus{ID: "T-1", Status: StatusWithdrawn, Reason: "the criterion does not ask for it"})}, &caught, nil))
	if r.Returned || r.Carried[1].Close != nil || l.Entry("T-1").WithdrawReason == "" {
		t.Errorf("withdrawal: %+v", r.Carried[1])
	}
}

func TestLedgerWithdrawRecurrenceAndReuse(t *testing.T) {
	var caught []string
	l, _ := firstRound(t, &caught)
	// Withdrawn F-1 is not progress: T-1 and K-1 still open, none closed.
	r := l.Review(input(ReviewReceipt{Round: 2, Carried: []CarriedStatus{
		{ID: "F-1", Status: StatusWithdrawn, Reason: "misread the criterion"},
		stillOpen("T-1", "x"), stillOpen("K-1", "y"),
	}}, &[]string{}, nil))
	if r.Decisions[KindCode].Pattern != PatternNoClose || !reflect.DeepEqual(r.Rounds[KindCode].Withdrawn, []string{"F-1"}) {
		t.Errorf("withdrawn: %+v %+v", r.Rounds[KindCode], r.Decisions[KindCode])
	}
	caught = append(caught, "t1")
	// Round 3: T-1 closes; F-1 is raised again under the same ID: a
	// withdrawn ID re-raised is a new finding, not a recurrence.
	r = l.Review(input(ReviewReceipt{Round: 3, Carried: []CarriedStatus{
		{ID: "T-1", Status: StatusResolved}, {ID: "K-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}},
	}, Findings: []Finding{blocker("F-1")}}, &caught, map[string]Changes{KindCode: {Lines: map[string][]LineRange{"src/a.ts": {{2, 2}}}}}))
	if !reflect.DeepEqual(r.Rounds[KindCode].NewAdmitted, []string{"F-1"}) || len(r.Rounds[KindCode].Recurred) != 0 {
		t.Errorf("re-raised withdrawn: %+v", r.Rounds[KindCode])
	}
	// Round 4: F-1 closes. Round 5: it comes back: recurrence.
	l.Review(input(ReviewReceipt{Round: 4, Carried: []CarriedStatus{{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}}}, &caught, nil))
	r = l.Review(input(ReviewReceipt{Round: 5, Findings: []Finding{blocker("F-1")}}, &caught, map[string]Changes{KindCode: {Lines: map[string][]LineRange{"src/a.ts": {{2, 2}}}}}))
	code := r.Rounds[KindCode]
	if !reflect.DeepEqual(code.Recurred, []string{"F-1"}) || r.Decisions[KindCode].Pattern != PatternRecurrence {
		t.Errorf("recurrence: %+v %+v", code, r.Decisions[KindCode])
	}
	if !r.Decisions[KindCode].OverExpected {
		t.Error("round 5 of the main lane is over the expected 3")
	}
}

func TestLedgerStillOpenProofByLane(t *testing.T) {
	l := NewLedger(Scope{Artifact: "plan", Milestone: "M1"}, Options{Main: KindPlan})
	c := *planCtx()
	c.RoundN = 1
	f := planFinding(nil)
	in := ReviewInput{Receipt: ReviewReceipt{Round: 1, Findings: []Finding{f}}, Context: c}
	if r := l.Review(in); r.Returned || len(l.Open()) != 1 {
		t.Fatalf("plan round 1: %+v", r)
	}
	in.Receipt = ReviewReceipt{Round: 2, Carried: []CarriedStatus{{ID: "D", Status: StatusStillOpen, Unresolved: "still", Evidence: []Evidence{{Kind: EvidenceArtifactSection, Section: "2.1"}}}}}
	if r := l.Review(in); r.Returned || r.Decisions[KindPlan].Pattern != PatternNoClose {
		t.Errorf("plan still-open with a section is enough: %+v", r)
	}
	if carriedProof(nil, &AdmitContext{Kind: KindPlan}) || carriedProof([]Evidence{{Kind: EvidenceArtifactSection}}, &AdmitContext{Kind: KindCode}) {
		t.Error("stillOpenProof")
	}
}

func TestLedgerCommit(t *testing.T) {
	l := newPacketLedger()
	news := []NewOutcome{{Finding: blocker("H-1"), Lane: KindCode, Admission: Admission{Admitted: true, OnChanged: true}},
		{Finding: blocker("H-2"), Lane: KindCode, Admission: Admission{Downgrade: &Downgrade{ID: "H-2", Reason: ReasonNoBasis}}}}
	rounds, decisions, err := l.Commit(nil, news, nil, "c1")
	if err != nil || !reflect.DeepEqual(rounds[KindCode].NewAdmitted, []string{"H-1"}) || decisions[KindCode].Action != ActionContinue || len(rounds[KindCode].Downgraded) != 1 {
		t.Fatalf("commit: %v %+v %+v", err, rounds, decisions)
	}
	bad := []struct {
		name    string
		carried []CarriedOutcome
		news    []NewOutcome
	}{
		{"not open", []CarriedOutcome{{ID: "H-1", Final: EntryClosed}, {ID: "Z", Final: EntryClosed}}, nil},
		{"twice", []CarriedOutcome{{ID: "H-1", Final: EntryClosed}, {ID: "H-1", Final: EntryClosed}}, nil},
		{"bad final", []CarriedOutcome{{ID: "H-1", Final: "maybe"}}, nil},
		{"missing", nil, nil},
		{"no lane", []CarriedOutcome{{ID: "H-1", Final: EntryClosed}}, []NewOutcome{{Finding: blocker("H-3")}}},
		{"test-strength without mutation", []CarriedOutcome{{ID: "H-1", Final: EntryClosed}}, []NewOutcome{{Finding: blocker("H-3"), Lane: KindCode, Admission: Admission{Admitted: true, TestStrength: true}}}},
	}
	for _, tc := range bad {
		if _, _, err := l.Commit(tc.carried, tc.news, nil, "c2"); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
	rounds, decisions, err = l.Commit([]CarriedOutcome{{ID: "H-1", Final: StatusStillOpen}}, nil, nil, "c2")
	if err != nil || decisions[KindCode].Pattern != PatternNoClose || rounds[KindCode].CandidateID != "c2" {
		t.Errorf("commit round 2: %v %+v", err, decisions)
	}
	if l.Entry("missing") != nil {
		t.Error("Entry of unknown id")
	}
	if renameKey(Finding{Target: Target{Section: "3"}, Basis: Basis{CriterionID: "R-1"}}) == "" || renameKey(Finding{Basis: Basis{CriterionID: "R-1"}}) != "" {
		t.Error("renameKey")
	}
	if adviceText(Finding{Target: Target{Path: "a", Section: "b"}}) != "ab" {
		t.Error("adviceText without a fix")
	}
}

// Decided by the user on 2026-12-07: a test-strength blocker reported still
// open needs neither an explanation nor this round's quote. The engine's rerun
// decides, and the developer gets the patch and the uncaught hunks. Its status
// must still be reported.
func TestTestStrengthStillOpenNeedsNoExplanation(t *testing.T) {
	bare := CarriedStatus{ID: "T-1", Status: StatusStillOpen}
	// Not caught: the engine keeps it open; feedback carries the mutation.
	var caught []string
	l, _ := firstRound(t, &caught)
	r := l.Review(input(ReviewReceipt{Round: 2, Carried: []CarriedStatus{{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}, bare, stillOpen("K-1", "still missing")}}, &caught, nil))
	if r.Returned || r.Carried[1].Final != StatusStillOpen || r.Carried[1].EngineOverrode {
		t.Fatalf("uncaught: %q %+v", codes(r.Reasons), r.Carried)
	}
	fb := l.Feedback(KindCode)
	if len(fb) != 1 || fb[0].ID != "T-1" || fb[0].Mutation == nil || !reflect.DeepEqual(fb[0].Uncaught, []int{0}) || fb[0].Unresolved != "" {
		t.Errorf("feedback: %+v", fb)
	}
	// Caught: the engine closes it over the report; nothing written, no advice.
	caught = nil
	l, _ = firstRound(t, &caught)
	caught = append(caught, "t1")
	r = l.Review(input(ReviewReceipt{Round: 2, Carried: []CarriedStatus{{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}, bare, stillOpen("K-1", "still missing")}}, &caught, nil))
	if r.Returned || r.Carried[1].Final != EntryClosed || !r.Carried[1].EngineOverrode || len(r.Advice) != 0 {
		t.Errorf("caught: %q %+v %+v", codes(r.Reasons), r.Carried, r.Advice)
	}
	// Leaving it out of the receipt still returns it.
	caught = nil
	l, _ = firstRound(t, &caught)
	r = l.Review(input(ReviewReceipt{Round: 2, Carried: []CarriedStatus{{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}, stillOpen("K-1", "still missing")}}, &caught, nil))
	if codes(r.Reasons) != "carried-missing:T-1" {
		t.Errorf("missing: %q", codes(r.Reasons))
	}
	// A non-test-strength blocker still needs both (the rule is unchanged).
	r = l.Review(input(ReviewReceipt{Round: 2, Carried: []CarriedStatus{{ID: "F-1", Status: StatusStillOpen}, bare, stillOpen("K-1", "still missing")}}, &caught, nil))
	if codes(r.Reasons) != "still-open-without-unresolved:F-1" {
		t.Errorf("ordinary blocker: %q", codes(r.Reasons))
	}
}

// Decided by the user on 2026-12-07: distinct-from may be written in the
// first receipt that raises the finding, and every use is recorded.
func TestDistinctFromFirstReceiptAndRecorded(t *testing.T) {
	var caught []string
	l, _ := firstRound(t, &caught)
	caught = append(caught, "t1")
	line2 := map[string]Changes{KindCode: {Lines: map[string][]LineRange{"src/a.ts": {{2, 2}}}}}
	base := []CarriedStatus{{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}, {ID: "T-1", Status: StatusResolved}, {ID: "K-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}}
	same := blocker("F-9")
	same.DistinctFrom = "F-1"
	stray := blocker("F-8")
	stray.Target.Path, stray.Basis.CriterionID, stray.DistinctFrom = "src/b.ts", "P1/A1", "F-1"
	noBasis := blocker("F-7")
	noBasis.Basis, noBasis.DistinctFrom = Basis{}, "F-1"
	// A returned receipt records nothing.
	r := l.Review(input(ReviewReceipt{Round: 2, Carried: base[:2], Findings: []Finding{same}}, &caught, line2))
	if !r.Returned || len(r.Distinct) != 0 || len(l.Distinct) != 0 {
		t.Fatalf("returned: %+v %+v", r.Distinct, l.Distinct)
	}
	r = l.Review(input(ReviewReceipt{Round: 2, Carried: base, Findings: []Finding{same, stray, noBasis}}, &caught, line2))
	if r.Returned {
		t.Fatalf("distinct-from in the first receipt is accepted: %q", codes(r.Reasons))
	}
	want := []DistinctUse{
		{Lane: KindCode, Round: 2, ID: "F-9", From: "F-1", Waived: []string{"F-1"}, Matched: true, Admitted: true},
		{Lane: KindCode, Round: 2, ID: "F-8", From: "F-1", Admitted: true},
		{Lane: KindCode, Round: 2, ID: "F-7", From: "F-1"}, // no criterion: nothing to waive, downgraded
	}
	if !reflect.DeepEqual(r.Distinct, want) || !reflect.DeepEqual(l.Distinct, want) {
		t.Errorf("recorded:\n got %+v\nwant %+v", r.Distinct, want)
	}
	// A lane with no round yet records round 1; Commit records too.
	l2 := newPacketLedger()
	if _, _, err := l2.Commit(nil, []NewOutcome{{Finding: same, Lane: KindContract, Admission: Admission{Admitted: true}}}, nil, "c"); err != nil || len(l2.Distinct) != 1 || l2.Distinct[0].Round != 1 || l2.Distinct[0].Matched {
		t.Errorf("commit: %v %+v", err, l2.Distinct)
	}
}

// A test-strength entry without a recorded mutation (a ledger built or loaded
// by hand) goes back to the reviewer for one instead of crashing.
func TestTestStrengthEntryWithoutMutation(t *testing.T) {
	var caught []string
	l, _ := firstRound(t, &caught)
	l.Entry("T-1").Mutation = nil
	base := []CarriedStatus{{ID: "F-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}, {ID: "K-1", Status: StatusResolved, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}}
	r := l.Review(input(ReviewReceipt{Round: 2, Carried: append(base, CarriedStatus{ID: "T-1", Status: StatusResolved})}, &caught, nil))
	if codes(r.Reasons) != "mutation-not-applicable:T-1" || !strings.Contains(r.Reasons[0].Detail, "no mutation is recorded") {
		t.Errorf("no mutation: %q %+v", codes(r.Reasons), r.Reasons)
	}
	caught = append(caught, "t2")
	m := Mutation{Patch: patch("src/a.ts", "t2"), Cmd: "npm test"}
	r = l.Review(input(ReviewReceipt{Round: 2, Carried: append(base, CarriedStatus{ID: "T-1", Status: StatusResolved, Mutation: &m})}, &caught, nil))
	if r.Returned || r.Carried[1].ReplacedMutation == nil || r.Carried[1].Final != EntryClosed {
		t.Errorf("replacement: %q %+v", codes(r.Reasons), r.Carried)
	}
}

// A receipt that carries nothing and has nothing admitted is still a round:
// the main lane's, and it passes (step1c fix 2). Advice-only receipts too,
// with their downgrades on that round. A ledger without a main lane (the
// zero value) still records nothing.
func TestCleanReceiptIsAMainLaneRound(t *testing.T) {
	var caught []string
	l := newPacketLedger()
	res := l.Review(input(ReviewReceipt{Round: 1}, &caught, nil))
	if res.Returned || len(res.Rounds) != 1 || res.Rounds[KindCode].N != 1 || res.Decisions[KindCode].Action != ActionPass {
		t.Fatalf("clean first review: %+v", res)
	}
	if ls := l.Lanes[KindCode]; ls == nil || len(ls.Rounds) != 1 || l.Lanes[KindContract] != nil || !l.Passed() {
		t.Fatalf("lanes: %+v", l.Lanes)
	}

	al := newPacketLedger()
	noBasis := blocker("D-1")
	noBasis.Basis = Basis{}
	advice := blocker("A-1")
	advice.Severity = SeverityAdvice
	res = al.Review(input(ReviewReceipt{Round: 1, Findings: []Finding{noBasis, advice}}, &caught, nil))
	r := res.Rounds[KindCode]
	if r.N != 1 || len(r.Downgraded) != 1 || r.Downgraded[0].ID != "D-1" || res.Decisions[KindCode].Action != ActionPass || len(res.Advice) != 2 {
		t.Fatalf("advice only: %+v", res)
	}

	zl := &Ledger{}
	if res := zl.Review(ReviewInput{}); len(res.Rounds) != 0 || len(zl.Lanes) != 0 {
		t.Fatalf("no main lane: %+v", res)
	}
}

// R11 (your rule of 2026-12-11): past the scope's first review a new finding
// needs what any later-round finding needs, even on a lane's first round. A
// contract finding raised in the second review, its lane's first round, used
// to be admitted as a first-round finding; now it is downgraded unless it
// lands on a changed criterion (or brings a repro or counterexample).
// Progress is still judged per lane.
func TestAdmissionCountsTheScopeReviews(t *testing.T) {
	l := NewLedger(Scope{Artifact: "P1"}, Options{Main: KindCode})
	in := func(r ReviewReceipt, changed ...string) ReviewInput {
		ctx := *baseCtx()
		ctx.ChangedCriteria = changed
		return ReviewInput{Receipt: r, Context: ctx, CandidateID: "c",
			Changes: map[string]Changes{KindContract: {Changed: changed}}}
	}
	res := l.Review(in(ReviewReceipt{Findings: []Finding{blocker("F-1")}}))
	if res.Returned || res.New[0].Admission.Via != ViaFirstRound || l.Reviews != 1 {
		t.Fatalf("first review: %+v, reviews %d", res, l.Reviews)
	}
	contractCheck := Finding{ID: "C-1", Severity: SeverityBlocker, Target: Target{Kind: TargetContractCheck, Path: "acceptance/run.mjs"},
		Basis: Basis{CriterionID: "P1/A1"}, Evidence: []Evidence{fileEv("acceptance/run.mjs", 1, 1, "check")}}
	still := CarriedStatus{ID: "F-1", Status: StatusStillOpen, Unresolved: "u", Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}
	res = l.Review(in(ReviewReceipt{Carried: []CarriedStatus{still}, Findings: []Finding{contractCheck}}))
	if res.Returned || len(res.New) != 1 || res.New[0].Lane != KindContract {
		t.Fatalf("second review: %+v", res)
	}
	if a := res.New[0].Admission; a.Admitted || a.Downgrade == nil {
		t.Errorf("the scope's second review: no first-round pass for the contract lane: %+v", a)
	}
	if l.Lanes[KindContract] != nil || l.Reviews != 2 {
		t.Errorf("no round for a lane nothing was admitted to; reviews %d", l.Reviews)
	}

	// The same finding on a criterion the architect just rewrote stands, in
	// its lane's first round: progress per lane.
	c2 := contractCheck
	c2.ID = "C-2"
	res = l.Review(in(ReviewReceipt{Carried: []CarriedStatus{still}, Findings: []Finding{c2}}, "P1/A1"))
	if res.Returned || res.New[0].Admission.Via != ViaChangedCriterion {
		t.Fatalf("changed criterion: %+v", res)
	}
	if len(l.Lanes[KindContract].Rounds) != 1 || l.Reviews != 3 {
		t.Errorf("contract rounds %d, reviews %d", len(l.Lanes[KindContract].Rounds), l.Reviews)
	}

	// A ledger saved before Reviews was kept counts at least its longest lane.
	old := &Ledger{Lanes: map[string]*LaneState{KindCode: {Rounds: []Round{{N: 1}, {N: 2}}}, KindContract: nil}}
	if old.ReviewCount() != 2 {
		t.Errorf("ReviewCount %d", old.ReviewCount())
	}
	var none *Ledger
	if none.ReviewCount() != 0 {
		t.Error("a nil ledger has no reviews")
	}
}
