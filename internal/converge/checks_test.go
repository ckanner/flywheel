package converge

import (
	"strings"
	"testing"
	"time"
)

func TestFailureSignatureNormalises(t *testing.T) {
	a := "\x1b[31mFAIL\x1b[0m /opt/build/w-1/tests/a.test.ts:12:5 expected 1\n  at 17:38:44 (714ms) 2026-12-05T22:31:09Z\r\n"
	b := "FAIL /tmp/m-9/tests/a.test.ts:40:1   expected 1\n  at 09:01:02 (2.5s) 2026-12-07\n\n"
	if FailureSignature(a) != FailureSignature(b) {
		t.Error("same failure, different noise")
	}
	if FailureSignature(a) == FailureSignature("FAIL tests/a.test.ts expected 2") {
		t.Error("different failure, same signature")
	}
}

func TestCheckStalled(t *testing.T) {
	prev := []CheckFailure{{CheckID: "unit", Signature: "s1", Candidate: "c1"}}
	cases := []struct {
		cur  []CheckFailure
		want bool
	}{
		{[]CheckFailure{{CheckID: "unit", Signature: "s1", Candidate: "c2"}}, true},
		{[]CheckFailure{{CheckID: "unit", Signature: "s1", Candidate: "c1"}}, false}, // content did not change
		{[]CheckFailure{{CheckID: "unit", Signature: "s2", Candidate: "c2"}}, false},
		{[]CheckFailure{{CheckID: "lint", Signature: "s1", Candidate: "c2"}}, false},
		{nil, false},
	}
	for i, tc := range cases {
		if got := CheckStalled(prev, tc.cur); got != tc.want {
			t.Errorf("case %d: %v", i, got)
		}
	}
}

func TestFuseTrippedOnlyResources(t *testing.T) {
	f := Fuses{PacketActive: 90 * time.Minute, SegmentCalls: 240, SegmentActive: 6 * time.Hour, TaskActive: 30 * time.Hour, PrechecksPerDay: 10}
	cases := []struct {
		u    Usage
		want string
	}{
		{Usage{PacketActive: 90 * time.Minute}, "packet-active"},
		{Usage{SegmentCalls: 240}, "segment-calls"},
		{Usage{SegmentActive: 6 * time.Hour}, "segment-active"},
		{Usage{TaskActive: 30 * time.Hour}, "task-active"},
		{Usage{PrechecksPerDay: 10}, "prechecks-per-day"},
		{Usage{PacketActive: time.Minute, SegmentCalls: 3}, ""},
	}
	for _, tc := range cases {
		name, tripped := FuseTripped(f, tc.u)
		if name != tc.want || tripped != (tc.want != "") {
			t.Errorf("%+v → %q %v", tc.u, name, tripped)
		}
	}
	if _, tripped := FuseTripped(Fuses{}, Usage{PacketActive: 1000 * time.Hour, SegmentCalls: 1 << 20}); tripped {
		t.Error("zero limits are off")
	}
}

func TestAcceptDispute(t *testing.T) {
	c := baseCtx()
	cases := []struct {
		d    Dispute
		want bool
	}{
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "passes", Files: []File{{Path: "tests/proof.test.ts", Content: "x"}}}}, true},
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "fails", Files: []File{{Path: "tests/proof.test.ts", Content: "x"}}}}, false},
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "hang", Files: []File{{Path: "tests/proof.test.ts", Content: "x"}}}}, false},
		// A counter-test also adds only test files, on the test-file path rule.
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "passes"}}, false},
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "passes", Files: []File{{Path: "src/proof.ts", Content: "x"}}}}, false},
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "passes", Files: []File{{Path: "src/a.ts"}}}}, false},
		{Dispute{Kind: DisputeCounterTest}, false},
		// A counter-test follows the repro rules: only an allowed check runs.
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "node proof.js", Files: []File{{Path: "tests/proof.test.ts", Content: "x"}}}}, false},
		{Dispute{Kind: DisputeNonGoal, NonGoalID: "N-1"}, true},
		{Dispute{Kind: DisputeNonGoal, NonGoalID: "R-1"}, false},
		{Dispute{Kind: "insist"}, false},
	}
	for i, tc := range cases {
		if got := AcceptDispute(tc.d, c); got != tc.want {
			t.Errorf("case %d: %v", i, got)
		}
	}
	c.RunRepro, c.Contract = nil, nil
	if AcceptDispute(Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "passes"}}, c) || AcceptDispute(Dispute{Kind: DisputeNonGoal, NonGoalID: "N-1"}, c) {
		t.Error("no runner or contract: nothing accepted")
	}
}

// A refused dispute says why; the ledger refuses anything but an open blocker
// of the developer lane before checking the dispute itself.
func TestCheckDisputeSaysWhy(t *testing.T) {
	c := baseCtx()
	proof := []File{{Path: "tests/proof.test.ts", Content: "x"}}
	for _, tc := range []struct {
		d    Dispute
		want string
	}{
		{Dispute{Kind: DisputeCounterTest}, "needs a test"},
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "node proof.js", Files: proof}}, "the counter-test command is not in the allowed check list"},
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "passes", Files: []File{{Path: "src/proof.ts"}}}}, "a counter-test may only add test files"},
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "hang", Files: proof}}, "did not run to completion"},
		{Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "fails", Files: proof}}, "failed on the candidate"},
		{Dispute{Kind: DisputeNonGoal, NonGoalID: "R-1"}, "no numbered non-goal R-1"},
		{Dispute{Kind: "insist"}, "unknown dispute kind insist"},
	} {
		if got, u := CheckDispute(tc.d, c); !strings.Contains(got, tc.want) || u != nil {
			t.Errorf("%+v: %q, want %q", tc.d, got, tc.want)
		}
	}
	if got, u := CheckDispute(Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "passes", Files: proof}}, c); got != "" || u != nil {
		t.Errorf("an admissible passing counter-test is accepted: %q %+v", got, u)
	}
	// The counter-test's check fails on the untouched copy: the dispute is
	// neither accepted nor refused, the check is named.
	if got, u := CheckDispute(Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "broken", Files: proof}}, c); got != "" || u == nil || u.Cmd != "broken" || !u.Ran || u.Output != broken.Output {
		t.Errorf("unverifiable counter-test: %q %+v", got, u)
	}
	if AcceptDispute(Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "broken", Files: proof}}, c) {
		t.Error("an unverifiable counter-test is not accepted")
	}
	c.RunRepro = nil
	if got, _ := CheckDispute(Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "passes", Files: proof}}, c); got != "no runner for the counter-test" {
		t.Errorf("no runner: %q", got)
	}

	l := NewLedger(Scope{Artifact: "M01-T01"}, Options{Main: KindCode})
	l.Entries = []*Entry{
		{ID: "F-1", Lane: KindCode, Status: EntryOpen},
		{ID: "F-2", Lane: KindCode, Status: EntryClosed},
		{ID: "C-1", Lane: KindContract, Status: EntryOpen},
	}
	c = baseCtx()
	for id, want := range map[string]string{"F-9": "no finding F-9", "F-2": "F-2 is closed", "C-1": "only the developer lane's blockers"} {
		if got, _ := l.CheckDispute(Dispute{FindingID: id, Kind: DisputeNonGoal, NonGoalID: "N-1"}, c); !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	if got, _ := l.CheckDispute(Dispute{FindingID: "F-1", Kind: DisputeNonGoal, NonGoalID: "N-1"}, c); got != "" {
		t.Errorf("an open developer-lane blocker with a known non-goal is accepted: %q", got)
	}
}
