package converge

import (
	"reflect"
	"testing"
)

func TestContractHasCriterionScopes(t *testing.T) {
	c := testContract()
	cases := []struct {
		scope, kind, id string
		want            bool
	}{
		{"P1", KindCode, "P1/A1", true},
		{"P1", KindCode, "P1/A2", true},
		{"P1", KindCode, "P1/A3", false}, // user-judged criteria are not a basis
		{"P1", KindCode, "P1/A4", false}, // retired
		{"P1", KindCode, "P2/A1", false}, // another packet's criterion
		{"P1", KindCode, "R-1", false},   // task-level requirement in a code review
		{"P1", KindContract, "R-1", true},
		{"P1", KindContract, "P2/A1", false},
		{"P9", KindCode, "P1/A1", false}, // unknown packet
		{"", KindPlan, "R-2", true},
		{"", KindPlan, "P1/A1", false},
		{"P1", KindCode, "", false},
	}
	for _, tc := range cases {
		if got := c.HasCriterion(tc.scope, tc.kind, tc.id); got != tc.want {
			t.Errorf("HasCriterion(%q,%q,%q)=%v want %v", tc.scope, tc.kind, tc.id, got, tc.want)
		}
	}
}

func TestContractExistsCoversNonGoal(t *testing.T) {
	c := testContract()
	for _, id := range []string{"R-1", "P1/A3", "P1/A4", "P2/A1"} {
		if !c.Exists(id) {
			t.Errorf("Exists(%s)=false", id)
		}
	}
	for _, id := range []string{"", "X-9"} {
		if c.Exists(id) {
			t.Errorf("Exists(%q)=true", id)
		}
	}
	// R-2 in P1 is covered only by the user criterion P1/A3 (not retired).
	if cl, cv := c.Covers("P1", "R-2"); !cl || !cv {
		t.Errorf("Covers(P1,R-2)=%v,%v", cl, cv)
	}
	c.Packets[0].Criteria = c.Packets[0].Criteria[:2] // drop A3 and A4
	if cl, cv := c.Covers("P1", "R-2"); !cl || cv {
		t.Errorf("Covers after drop=%v,%v want claimed, uncovered", cl, cv)
	}
	if cl, _ := c.Covers("P2", "R-1"); cl {
		t.Error("P2 does not claim R-1")
	}
	if cl, _ := c.Covers("P9", "R-1"); cl {
		t.Error("unknown packet claims nothing")
	}
	if !c.IsNonGoal("N-1") || c.IsNonGoal("") || c.IsNonGoal("N-2") {
		t.Error("IsNonGoal")
	}
}

func TestContractPathsAndCleanPath(t *testing.T) {
	c := testContract()
	for p, want := range map[string]bool{
		"contract.json": true, "./contract.json": true, "acceptance/run.mjs": true, "acceptance": true,
		"acceptancex/run.mjs": false, "src/a.ts": false, "/abs/contract.json": false, "../contract.json": false,
	} {
		if got := c.IsContractPath(p); got != want {
			t.Errorf("IsContractPath(%q)=%v want %v", p, got, want)
		}
	}
	c.ContractPaths = append(c.ContractPaths, "../bad")
	if c.IsContractPath("bad") {
		t.Error("an invalid pattern matches nothing")
	}
	for in, want := range map[string]string{"a/./b": "a/b", `a\b`: "a/b", " x ": "x"} {
		if got, ok := CleanPath(in); !ok || got != want {
			t.Errorf("CleanPath(%q)=%q,%v", in, got, ok)
		}
	}
	for _, in := range []string{"", ".", "..", "../x", "/x", "a/../../x"} {
		if _, ok := CleanPath(in); ok {
			t.Errorf("CleanPath(%q) accepted", in)
		}
	}
}

func TestRouteAndTestStrength(t *testing.T) {
	c := testContract()
	if got := Route(Target{Kind: TargetContractCheck, Section: "P1/A1"}, c, KindCode); got != KindContract {
		t.Errorf("contract-check → %s", got)
	}
	if got := Route(Target{Kind: TargetFile, Path: "acceptance/run.mjs"}, c, KindCode); got != KindContract {
		t.Errorf("protected script → %s", got)
	}
	if got := Route(Target{Kind: TargetFile, Path: "tests/a.test.ts"}, c, KindCode); got != KindCode {
		t.Errorf("developer test → %s", got)
	}
	if got := Route(Target{Kind: TargetFile, Path: "x"}, nil, KindPlan); got != KindPlan {
		t.Errorf("no contract → %s", got)
	}
	cases := []struct {
		t    Target
		want bool
	}{
		{Target{Kind: TargetFile, Path: "tests/a.test.ts"}, true},
		{Target{Kind: TargetFile, Path: "src/a.ts"}, false},
		{Target{Kind: TargetTestDefect, Path: "tests/a.test.ts"}, false},
		{Target{Kind: TargetContractCheck, Section: "P1/A1"}, true},
		{Target{Kind: TargetContractCheck}, false}, // a missing criterion is not test-strength
		{Target{Kind: TargetFile}, false},
	}
	for _, tc := range cases {
		if got := IsTestStrength(tc.t, isCheck); got != tc.want {
			t.Errorf("IsTestStrength(%+v)=%v", tc.t, got)
		}
	}
	if IsTestStrength(Target{Kind: TargetFile, Path: "tests/a.test.ts"}, nil) {
		t.Error("without a test-path rule nothing is a check path")
	}
	if !reflect.DeepEqual(DefectClasses["crash"], true) {
		t.Error("crash is a defect class")
	}
}
