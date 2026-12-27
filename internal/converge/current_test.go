package converge

import (
	"encoding/json"
	"testing"
)

func TestCurrentCandidateClosesOrReturns(t *testing.T) {
	for _, status := range []string{StatusResolved, StatusStillOpen} {
		ctx := baseCtx()
		l := newPacketLedger()
		submit := func(rc ReviewReceipt) ReviewResult { return l.Review(ReviewInput{Receipt: rc, Context: *ctx}) }
		r := submit(ReviewReceipt{Round: 1, Findings: []Finding{blocker("first")}})
		if r.Returned || len(l.Open()) != 1 {
			t.Fatalf("setup %+v", r)
		}
		c := CarriedStatus{ID: "first", Status: status, Unresolved: "not yet"}
		send := func() ReviewResult { return submit(ReviewReceipt{Round: 2, Carried: []CarriedStatus{c}}) }
		for _, quote := range []string{"", "line two from last candidate"} {
			if quote != "" {
				c.Evidence = []Evidence{fileEv("src/a.ts", 2, 2, quote)}
			}
			if bad := send(); !bad.Returned || len(l.Open()) != 1 || l.ReviewCount() != 1 {
				t.Fatalf("unverified %s: %+v", status, bad)
			}
		}
		c.Evidence = []Evidence{fileEv("src/a.ts", 2, 2, "line two")}
		if good := send(); good.Returned || len(good.Carried) != 1 || (good.Carried[0].Final == EntryClosed) != (status == StatusResolved) {
			t.Fatal(good)
		}
	}
}
func TestKeptRegressionIsTheAuthority(t *testing.T) {
	l := newPacketLedger()
	c := baseCtx()
	f := blocker("bug")
	f.Repro = &Repro{Kind: "test", Cmd: "fails", Files: []File{{Path: "tests/regression.ts", Content: "fails on old version"}}}
	first := l.Review(ReviewInput{Context: *c, Receipt: ReviewReceipt{Round: 1, Findings: []Finding{f}}})
	if first.Returned || l.Entry(f.ID) == nil || !l.Entry(f.ID).ReproKept {
		t.Fatal(first)
	}
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	l = &Ledger{}
	if err = json.Unmarshal(b, l); err != nil {
		t.Fatal(err)
	}
	again := func() ReviewResult {
		return l.Review(ReviewInput{Context: *c, Receipt: ReviewReceipt{Carried: []CarriedStatus{{ID: "bug", Status: StatusResolved}}}})
	}
	if got := again(); len(got.Unverifiable) != 1 || l.ReviewCount() != 1 {
		t.Fatal(got)
	}
	c.RunRepro = func(r Repro) ReproResult { t.Fatal("must not add the same file again"); return ReproResult{} }
	pass := false
	c.RunKept = func(id string, r Repro) Baseline {
		if id != "bug" || r.Cmd != "fails" || len(r.Files) != 1 || r.Files[0].Path != "tests/regression.ts" {
			t.Fatal(id, r)
		}
		return Baseline{Ran: true, Passed: pass}
	}
	if got := again(); got.Returned || len(l.Open()) != 1 || !got.Carried[0].EngineOverrode {
		t.Fatal(got)
	}
	pass = true
	if got := again(); got.Returned || len(l.Open()) != 0 {
		t.Fatal(got)
	}
}

func TestCollectedFileAndNamedCase(t *testing.T) {
	c := baseCtx()
	f := testStrength("test", "mut")
	f.Basis.CriterionID = "P1/A1"
	if a := AdmitFinding(f, c); reason(a) != ReasonNoBasis {
		t.Fatal(a)
	}
	f.Basis.CriterionID = "P1/A1.1"
	if a := AdmitFinding(f, c); !a.Admitted {
		t.Fatal(a)
	}
	c.Kind, c.LiveAcceptance = KindAcceptance, true
	f = Finding{Evidence: []Evidence{{Kind: EvidenceCollectedFile, Path: "A1/download.csv"}}}
	if why, _ := CheckEvidence(f, c); why == "" {
		t.Fatal("uncollected path")
	}
	c.CollectedFiles = map[string]bool{"A1/download.csv": true}
	if why, _ := CheckEvidence(f, c); why != "" {
		t.Fatal(why)
	}
	f.Evidence[0].Path = "../A1/download.csv"
	c.CollectedFiles[f.Evidence[0].Path] = true
	if why, _ := CheckEvidence(f, c); why == "" {
		t.Fatal("non-local file")
	}
}
