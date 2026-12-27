package converge

import "testing"

func testPlan() memPlan {
	return memPlan{
		sections: map[string]string{"2.1": "The loader reads config from disk once.", "3": "Packets", "M1-T1": "packet"},
		coverage: map[string][2][]string{
			"R-1": {{"loader"}, {"unit test"}},
			"R-2": {{"saver"}, nil},
		},
		split: Split{
			Requirements: []string{"R-1", "R-2", "R-3"},
			Packets: []Packet{
				{ID: "A", Requirements: []string{"R-1"}, WritePaths: []string{"src/"}, Criteria: []PacketCriterion{{ID: "A/A1"}}},
				{ID: "B", Requirements: []string{"R-2"}, WritePaths: []string{"src/b.ts"}, Criteria: []PacketCriterion{{ID: "B/A1"}}},
				{ID: "C", Requirements: []string{"R-2"}, WritePaths: []string{"docs/c.md"}, DependsOn: []string{"D"}},
				{ID: "D", WritePaths: []string{"docs/c.md"}, DependsOn: []string{"C"}},
				{ID: "E", WritePaths: []string{"src/b.ts"}, DependsOn: []string{"B", "Z"}},
			},
		},
	}
}

func planCtx() *AdmitContext {
	c := baseCtx()
	c.RoundN, c.Kind, c.Scope, c.Plan = 2, KindPlan, "", testPlan()
	c.Contract.(*Contract).TaskIDs = append(c.Contract.(*Contract).TaskIDs, "R-3")
	c.Changes = Changes{Changed: []string{"3"}}
	return c
}

func planFinding(x *Counterexample) Finding {
	return Finding{ID: "D", Severity: SeverityBlocker, Target: Target{Kind: TargetArtifactSection, Section: "2.1"}, Basis: Basis{CriterionID: "R-1"},
		Evidence: []Evidence{{Kind: EvidenceArtifactSection, Section: "2.1"}}, Counter: x}
}

func TestAdmitPlanCounterexamples(t *testing.T) {
	claim := &Evidence{Kind: EvidenceArtifactSection, Section: "2.1", Quote: "reads config from disk once"}
	fact := &Evidence{Kind: EvidenceFileLines, Path: "src/a.ts", StartLine: 1, Quote: "line one"}
	cases := []struct {
		name   string
		x      *Counterexample
		reason string
	}{
		{"none", nil, ReasonNoCounterexample},
		{"verification gap", &Counterexample{Kind: CounterCoverageGap, RequirementID: "R-2", Missing: "verification"}, ""},
		{"no gap", &Counterexample{Kind: CounterCoverageGap, RequirementID: "R-1", Missing: "verification"}, ReasonCounterexampleUnproved},
		{"module present", &Counterexample{Kind: CounterCoverageGap, RequirementID: "R-2", Missing: "module"}, ReasonCounterexampleUnproved},
		{"row missing", &Counterexample{Kind: CounterCoverageGap, RequirementID: "R-3", Missing: "module"}, ReasonCounterexampleUnproved},
		{"not a contract id", &Counterexample{Kind: CounterCoverageGap, RequirementID: "Q-1", Missing: "module"}, ReasonCounterexampleUnproved},
		{"bad missing", &Counterexample{Kind: CounterCoverageGap, RequirementID: "R-2", Missing: "vibes"}, ReasonCounterexampleUnproved},
		{"repo fact", &Counterexample{Kind: CounterRepoFact, Claim: claim, Fact: fact}, ""},
		{"repo fact with command", &Counterexample{Kind: CounterRepoFact, Claim: claim, Fact: &Evidence{Kind: EvidenceCommandOutput, Command: "ls", OutputHash: "h"}}, ""},
		{"invented claim", &Counterexample{Kind: CounterRepoFact, Claim: &Evidence{Section: "2.1", Quote: "never said"}, Fact: fact}, ReasonCounterexampleUnproved},
		{"claim without section", &Counterexample{Kind: CounterRepoFact, Claim: &Evidence{Quote: "x"}, Fact: fact}, ReasonCounterexampleUnproved},
		{"claim in unknown section", &Counterexample{Kind: CounterRepoFact, Claim: &Evidence{Section: "7", Quote: "x"}, Fact: fact}, ReasonCounterexampleUnproved},
		{"invented fact", &Counterexample{Kind: CounterRepoFact, Claim: claim, Fact: &Evidence{Kind: EvidenceFileLines, Path: "src/a.ts", StartLine: 1, Quote: "nope"}}, ReasonCounterexampleUnproved},
		{"screenshot fact", &Counterexample{Kind: CounterRepoFact, Claim: claim, Fact: &Evidence{Kind: EvidenceScreenshot, Path: "s.png"}}, ReasonCounterexampleUnproved},
		{"half a repo fact", &Counterexample{Kind: CounterRepoFact, Claim: claim}, ReasonCounterexampleUnproved},
		{"path overlap", &Counterexample{Kind: CounterSplitStructure, Structure: StructurePathOverlap, Packets: []string{"A", "B"}}, ""},
		{"ordered overlap", &Counterexample{Kind: CounterSplitStructure, Structure: StructurePathOverlap, Packets: []string{"B", "E"}}, ReasonCounterexampleUnproved},
		{"cycle", &Counterexample{Kind: CounterSplitStructure, Structure: StructureCycle, Packets: []string{"C", "D"}}, ""},
		{"no cycle", &Counterexample{Kind: CounterSplitStructure, Structure: StructureCycle, Packets: []string{"B", "E"}}, ReasonCounterexampleUnproved},
		{"unassigned", &Counterexample{Kind: CounterSplitStructure, Structure: StructureUnassigned, RequirementID: "R-3"}, ""},
		{"assigned", &Counterexample{Kind: CounterSplitStructure, Structure: StructureUnassigned, RequirementID: "R-1"}, ReasonCounterexampleUnproved},
		{"no criteria", &Counterexample{Kind: CounterSplitStructure, Structure: StructureNoCriteria, Packets: []string{"C"}}, ""},
		{"has criteria", &Counterexample{Kind: CounterSplitStructure, Structure: StructureNoCriteria, Packets: []string{"A"}}, ReasonCounterexampleUnproved},
		{"walkthrough", &Counterexample{Kind: CounterWalkthrough, Given: "g", Steps: []string{"2.1", "3"}, Then: "t", Violates: "R-1"}, ""},
		{"walkthrough bad step", &Counterexample{Kind: CounterWalkthrough, Given: "g", Steps: []string{"9"}, Then: "t", Violates: "R-1"}, ReasonCounterexampleUnproved},
		{"walkthrough bad violation", &Counterexample{Kind: CounterWalkthrough, Given: "g", Steps: []string{"3"}, Then: "t", Violates: "X"}, ReasonCounterexampleUnproved},
		{"walkthrough without steps", &Counterexample{Kind: CounterWalkthrough, Given: "g", Then: "t", Violates: "R-1"}, ReasonCounterexampleUnproved},
		{"walkthrough without given", &Counterexample{Kind: CounterWalkthrough, Steps: []string{"3"}, Then: "t", Violates: "R-1"}, ReasonCounterexampleUnproved},
		{"walkthrough with premise refs", &Counterexample{Kind: CounterWalkthrough, Given: "g", GivenSections: []string{"2.1"}, GivenCriteria: []string{"R-2", "P1/A4"}, Steps: []string{"3"}, Then: "t", Violates: "R-1"}, ""},
		{"walkthrough premise section unknown", &Counterexample{Kind: CounterWalkthrough, Given: "g", GivenSections: []string{"9.9"}, Steps: []string{"3"}, Then: "t", Violates: "R-1"}, ReasonCounterexampleUnproved},
		{"walkthrough premise criterion unknown", &Counterexample{Kind: CounterWalkthrough, Given: "g", GivenCriteria: []string{"Q-9"}, Steps: []string{"3"}, Then: "t", Violates: "R-1"}, ReasonCounterexampleUnproved},
		{"unknown kind", &Counterexample{Kind: "opinion"}, ReasonCounterexampleUnproved},
	}
	for _, tc := range cases {
		c := planCtx()
		c.RunReadOnly = func(string) ReadOnlyRun { return ReadOnlyRun{Listed: true, Ran: true, Hash: "h"} }
		a := AdmitFinding(planFinding(tc.x), c)
		if reason(a) != tc.reason || a.Admitted != (tc.reason == "") {
			t.Errorf("%s: %+v", tc.name, a)
		}
		if a.Admitted && a.Via != ViaCounterexample {
			t.Errorf("%s: via %s", tc.name, a.Via)
		}
	}
	// One walkthrough per round; a second is downgraded on quota.
	c := planCtx()
	w := &Counterexample{Kind: CounterWalkthrough, Given: "g", Steps: []string{"3"}, Then: "t", Violates: "R-1"}
	if a := AdmitFinding(planFinding(w), c); !a.Admitted || !c.WalkthroughUsed {
		t.Fatalf("first walkthrough: %+v", a)
	}
	if a := AdmitFinding(planFinding(w), c); reason(a) != ReasonWalkthroughQuota {
		t.Errorf("second walkthrough: %+v", a)
	}
	// A changed section needs no counterexample.
	f := planFinding(nil)
	f.Target.Section = "3"
	if a := AdmitFinding(f, planCtx()); !a.Admitted || !a.OnChanged {
		t.Errorf("changed section: %+v", a)
	}
	// Without a plan index or contract nothing verifies.
	c = planCtx()
	c.Plan = nil
	for _, x := range []*Counterexample{
		{Kind: CounterCoverageGap, RequirementID: "R-2", Missing: "verification"},
		{Kind: CounterSplitStructure, Structure: StructureCycle, Packets: []string{"C", "D"}},
		{Kind: CounterWalkthrough, Given: "g", Steps: []string{"3"}, Then: "t", Violates: "R-1"},
		{Kind: CounterRepoFact, Claim: claim, Fact: fact},
	} {
		if r := VerifyCounterexample(x, c); r != ReasonCounterexampleUnproved {
			t.Errorf("no plan: %s → %q", x.Kind, r)
		}
	}
}

func TestContractLaneCounterexample(t *testing.T) {
	ct := testContract()
	ct.Packets[0].Criteria = ct.Packets[0].Criteria[:2] // R-2 now uncovered in P1
	c := baseCtx()
	c.RoundN, c.Kind, c.Contract = 2, KindContract, ct
	f := Finding{ID: "K", Severity: SeverityBlocker, Target: Target{Kind: TargetContractCheck}, Basis: Basis{CriterionID: "R-2"},
		Evidence: []Evidence{fileEv("src/a.ts", 1, 1, "line one")}}
	if a := AdmitFinding(f, c); reason(a) != ReasonNoCounterexample {
		t.Errorf("missing criterion without counterexample: %+v", a)
	}
	f.Counter = &Counterexample{Kind: CounterRepoFact}
	if a := AdmitFinding(f, c); reason(a) != ReasonCounterexampleUnproved {
		t.Errorf("wrong kind: %+v", a)
	}
	f.Counter = &Counterexample{Kind: CounterCoverageGap, RequirementID: "R-2", Missing: "verification"}
	if a := AdmitFinding(f, c); !a.Admitted || a.Via != ViaCounterexample {
		t.Errorf("uncovered requirement: %+v", a)
	}
	f.Counter.RequirementID = "R-1"
	if a := AdmitFinding(f, c); reason(a) != ReasonCounterexampleUnproved {
		t.Errorf("covered requirement: %+v", a)
	}
	if coverageGapHolds(&Counterexample{RequirementID: "R-2", Missing: "module"}, c) {
		t.Error("architect lane only checks verification")
	}
	c.Contract = nil
	if coverageGapHolds(&Counterexample{RequirementID: "R-2", Missing: "verification"}, c) {
		t.Error("no contract")
	}
	// A contract-check on an existing, unchanged criterion without a mutation
	// is test-strength and needs a mutation, not a repro.
	c = baseCtx()
	c.RoundN, c.Kind = 2, KindContract
	g := Finding{ID: "K2", Severity: SeverityBlocker, Target: Target{Kind: TargetContractCheck, Section: "P1/A2"}, Basis: Basis{CriterionID: "P1/A2"},
		Evidence: []Evidence{fileEv("src/a.ts", 1, 1, "line one")}}
	if a := AdmitFinding(g, c); reason(a) != ReasonNoBasis {
		t.Errorf("contract-check with an acceptance instead of a test case: %+v", a)
	}
	g.Basis.CriterionID, g.Target.Section = "P1/A1.1", "P1/A1.1"
	if a := AdmitFinding(g, c); reason(a) != ReasonNoMutation {
		t.Errorf("contract-check without mutation: %+v", a)
	}
	g.Basis.CriterionID = "P1/A2"
	// A protected-script finding that is not a check path needs a repro.
	c.IsCheckPath = func(string) bool { return false }
	g.Target = Target{Kind: TargetFile, Path: "contract.json"}
	if a := AdmitFinding(g, c); reason(a) != ReasonNoRepro {
		t.Errorf("contract file off changes: %+v", a)
	}
	c.Changes = Changes{Changed: []string{"contract.json"}}
	if a := AdmitFinding(g, c); !a.Admitted || !a.OnChanged {
		t.Errorf("contract file on changes: %+v", a)
	}
}

func TestStructureHoldsEdges(t *testing.T) {
	s := testPlan().split
	cases := []struct {
		structure string
		packets   []string
		req       string
		want      bool
	}{
		{StructurePathOverlap, []string{"A"}, "", false},
		{StructurePathOverlap, []string{"A", "A"}, "", false},
		{StructurePathOverlap, []string{"A", "Q"}, "", false},
		{StructurePathOverlap, []string{"B", "A"}, "", true}, // directory holds file, either order
		{StructurePathOverlap, []string{"C", "D"}, "", false},
		{StructureCycle, nil, "", false},
		{StructureCycle, []string{"C"}, "", true}, // C → D → C
		{StructureUnassigned, nil, "", false},
		{StructureUnassigned, nil, "R-9", false},
		{StructureNoCriteria, []string{"C", "D"}, "", false},
		{"other", []string{"A"}, "", false},
	}
	for _, tc := range cases {
		if got := StructureHolds(s, tc.structure, tc.packets, tc.req); got != tc.want {
			t.Errorf("%s %v %s = %v", tc.structure, tc.packets, tc.req, got)
		}
	}
	if pathsOverlap([]string{"a/"}, []string{"b/x"}) {
		t.Error("disjoint dirs overlap")
	}
}
