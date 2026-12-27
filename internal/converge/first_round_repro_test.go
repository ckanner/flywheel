package converge

import (
	"testing"

	"reflect"
	"strings"
)

// f1Repro is the repro the reviewer attached to F-1 in the fourth live trial
// (flywheel-trial-4.noindex, docs/round-duration-repair/state.json, read
// only): a new vitest file run by the allowed check `npm test`. It failed on
// the candidate under review and passed after the repair.
var f1Repro = Repro{Kind: "test", Cmd: "npm test", Files: []File{{Path: "tests/roundDuration.validation.test.ts",
	Content: "import { expect, it } from \"vitest\";\nimport { roundDuration } from \"../src/index.js\";\n\nit(\"rejects invalid numbers with RangeError\", () => {\n  for (const v of [-1, -0.5, 1.5, Number.NaN, Number.POSITIVE_INFINITY, Number.NEGATIVE_INFINITY, Number.MAX_SAFE_INTEGER + 1]) {\n    expect(() => roundDuration(v)).toThrow(RangeError);\n    expect(() => roundDuration(v)).toThrow(/^roundDuration: /);\n  }\n});\n"}}}

// Your rule of 2026-12-14 (R30): a first-round finding stands as before; the
// repro it carries is run too. One that fails on the candidate is kept (as a
// later round's admitting repro is); one that cannot run, does not apply or
// does not fail is dropped with the reason, and the receipt is still judged.
func TestFirstRoundReproIsRunAndKeptOnlyWhenItFails(t *testing.T) {
	var ran []string
	c := baseCtx()
	run := c.RunRepro
	c.RunRepro = func(r Repro) ReproResult {
		ran = append(ran, r.Cmd)
		if r.Cmd == "npm test" {
			return ReproResult{Baseline: held, Ran: true, Failed: true} // F-1: the candidate lacked the checks
		}
		return run(r)
	}
	f := blocker("F-1")
	f.Repro = &f1Repro
	a := AdmitFinding(f, c)
	if !(a.Admitted) {
		t.Error("a.Admitted", a.Admitted)
	}
	if got, want := a.Via, ViaFirstRound; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
	if !(a.ReproKept) {
		t.Error("a.ReproKept", a.ReproKept)
	}
	if len(a.ReproDropped) != 0 {
		t.Error("a.ReproDropped", a.ReproDropped)
	}
	if a.Unverifiable != nil {
		t.Error("a.Unverifiable", a.Unverifiable)
	}
	if got, want := ran, []string{"npm test"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}

	for name, tc := range map[string]struct {
		repro Repro
		ctx   func(*AdmitContext)
		want  string
	}{
		"did not fail":       {Repro{Cmd: "passes", Files: []File{{Path: "tests/new.test.ts"}}}, nil, "did not fail on the candidate"},
		"did not finish":     {Repro{Cmd: "hang", Files: []File{{Path: "tests/new.test.ts"}}}, nil, "did not run to completion"},
		"facility broken":    {Repro{Cmd: "broken", Files: []File{{Path: "tests/new.test.ts"}}}, nil, "the checking facility"},
		"does not apply":     {Repro{Cmd: "fails", Files: []File{{Path: "tests/a.test.ts"}}}, nil, "this one exists"},
		"command not listed": {Repro{Cmd: "rm -rf /", Files: []File{{Path: "tests/new.test.ts"}}}, nil, "not in the allowed check list"},
		"no runner":          {Repro{Cmd: "fails", Files: []File{{Path: "tests/new.test.ts"}}}, func(c *AdmitContext) { c.RunRepro = nil }, "no repro runner"},
	} {
		t.Run(name, func(t *testing.T) {
			c := baseCtx()
			if tc.ctx != nil {
				tc.ctx(c)
			}
			f := blocker("F-1")
			f.Repro = &tc.repro
			a := AdmitFinding(f, c)
			if !(a.Admitted) {
				t.Error("a.Admitted, \"the finding stands\"", a.Admitted)
			}
			if got, want := a.Via, ViaFirstRound; !reflect.DeepEqual(got, want) {
				t.Errorf("got %#v, want %#v", got, want)
			}
			if a.ReproKept {
				t.Error("a.ReproKept", a.ReproKept)
			}
			if !strings.Contains(a.ReproDropped, tc.want) {
				t.Errorf("%q does not contain %q", a.ReproDropped, tc.want)
			}
			if a.Unverifiable != nil {
				t.Error("a.Unverifiable, \"a dropped repro never makes the receipt unverifiable\"", a.Unverifiable)
			}
			if a.Downgrade != nil {
				t.Error("a.Downgrade", a.Downgrade)
			}
		})
	}

	// A first-round finding without a repro, and a plan or acceptance
	// review's, run nothing.
	ran = nil
	a = AdmitFinding(blocker("F-2"), c)
	if !(a.Admitted) {
		t.Error("a.Admitted", a.Admitted)
	}
	if a.ReproKept {
		t.Error("a.ReproKept", a.ReproKept)
	}
	if len(a.ReproDropped) != 0 {
		t.Error("a.ReproDropped", a.ReproDropped)
	}
	c.Kind = KindAcceptance
	f.Repro = &f1Repro
	a = AdmitFinding(f, c)
	if a.ReproKept {
		t.Error("a.ReproKept", a.ReproKept)
	}
	if len(a.ReproDropped) != 0 {
		t.Error("a.ReproDropped", a.ReproDropped)
	}
	if len(ran) != 0 {
		t.Error("ran", ran)
	}
}

// The ledger records a dropped first-round repro in the round, with why; a
// kept one adds nothing there.
func TestLedgerRecordsDroppedFirstRoundRepros(t *testing.T) {
	l := NewLedger(Scope{Artifact: "P1"}, Options{Main: KindCode})
	kept, dropped := blocker("F-1"), blocker("F-2")
	kept.Repro = &Repro{Cmd: "fails", Files: []File{{Path: "tests/kept.test.ts"}}}
	dropped.Repro = &Repro{Cmd: "passes", Files: []File{{Path: "tests/dropped.test.ts"}}}
	dropped.Evidence = []Evidence{fileEv("src/a.ts", 3, 3, "line three")}
	dropped.Target.Path = "src/a.ts"
	res := l.Review(ReviewInput{Receipt: ReviewReceipt{Findings: []Finding{kept, dropped}}, Context: *baseCtx()})
	if res.Returned {
		t.Fatalf("unexpected return: %v", res.Reasons)
	}
	if len(res.New) != 2 {
		t.Fatal("res.New, 2", res.New)
	}
	if !(res.New[0].Admission.ReproKept) {
		t.Error("res.New[0].Admission.ReproKept", res.New[0].Admission.ReproKept)
	}
	if got, want := res.Rounds[KindCode].NewAdmitted, []string{"F-1", "F-2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
	if got, want := res.Rounds[KindCode].ReprosDropped, []Downgrade{{ID: "F-2", Reason: "repro-not-kept", Note: "the repro did not fail on the candidate"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}
