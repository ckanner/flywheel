package converge

import "strings"

// Split is the split of a plan into packets, as the engine parsed it.
type Split struct {
	Requirements []string `json:"requirements"`
	Packets      []Packet `json:"packets"`
}

// PlanIndex is the plan artifact as the engine parsed it (tech-design 4.4).
type PlanIndex interface {
	// HasSection reports a section number or packet ID of the artifact.
	HasSection(id string) bool
	// SectionText returns a section's text, for verbatim claim checks.
	SectionText(id string) (string, bool)
	// Coverage returns the modules and verification methods the
	// requirement-to-module table lists for req; known is false when the
	// table has no row for it.
	Coverage(req string) (modules, verifications []string, known bool)
	// Split returns the packets of the split under review.
	Split() Split
}

// Split-structure problems (plan.md 5.3).
const (
	StructurePathOverlap   = "path-overlap"
	StructureCycle         = "cycle"
	StructureUnassigned    = "unassigned-requirement"
	StructureNoCriteria    = "no-criteria"
	coverageMissingModule  = "module"
	coverageMissingVerific = "verification"
)

// VerifyCounterexample checks a counterexample by kind (tech-design 4.4). It
// returns "" when the counterexample holds, otherwise the downgrade reason.
// An admitted walkthrough uses the round's single walkthrough slot.
// A nil counterexample is no counterexample; a nil context has no facts.
func VerifyCounterexample(x *Counterexample, c *AdmitContext) string {
	if x == nil {
		return ReasonNoCounterexample
	}
	c = facts(c)
	ok := false
	switch x.Kind {
	case CounterCoverageGap:
		ok = coverageGapHolds(x, c)
	case CounterRepoFact:
		ok = x.Claim != nil && x.Fact != nil && claimHolds(*x.Claim, c) && factHolds(*x.Fact, c)
	case CounterSplitStructure:
		ok = c.Plan != nil && StructureHolds(c.Plan.Split(), x.Structure, x.Packets, x.RequirementID)
	case CounterWalkthrough:
		if !walkthroughRefsHold(x, c) {
			return ReasonCounterexampleUnproved
		}
		if c.WalkthroughUsed {
			return ReasonWalkthroughQuota
		}
		c.WalkthroughUsed = true
		return ""
	}
	if !ok {
		return ReasonCounterexampleUnproved
	}
	return ""
}

func coverageGapHolds(x *Counterexample, c *AdmitContext) bool {
	if x.RequirementID == "" || (x.Missing != coverageMissingModule && x.Missing != coverageMissingVerific) {
		return false
	}
	if c.Kind == KindContract {
		// The architect lane: the packet claims the requirement and no live
		// criterion of the packet covers it.
		if c.Contract == nil || x.Missing != coverageMissingVerific {
			return false
		}
		claimed, covered := c.Contract.Covers(c.Scope, x.RequirementID)
		return claimed && !covered
	}
	if c.Plan == nil || c.Contract == nil || !c.Contract.HasCriterion("", KindPlan, x.RequirementID) {
		return false
	}
	modules, verifications, known := c.Plan.Coverage(x.RequirementID)
	if !known {
		return false
	}
	if x.Missing == coverageMissingModule {
		return len(modules) == 0
	}
	return len(verifications) == 0
}

// claimHolds: the plan has the section and the quote is verbatim inside it.
func claimHolds(e Evidence, c *AdmitContext) bool {
	if c.Plan == nil || e.Section == "" {
		return false
	}
	text, ok := c.Plan.SectionText(e.Section)
	q := strings.TrimSpace(e.Quote)
	return ok && q != "" && strings.Contains(text, q)
}

// factHolds: repository lines verbatim, or a read-only command's output hash.
func factHolds(e Evidence, c *AdmitContext) bool {
	switch e.Kind {
	case EvidenceFileLines, EvidenceCommandOutput:
		return evidenceHolds(e, c)
	}
	return false
}

// walkthroughRefsHold: a walkthrough states its premise, steps and outcome;
// every step and every premise reference the reviewer listed is a plan
// section, every listed premise criterion and the violated one exist in the
// contract (plan.md 5.3; the optional premise fields were decided by the user
// on 2026-12-07: written references are checked, unwritten ones not required).
func walkthroughRefsHold(x *Counterexample, c *AdmitContext) bool {
	if strings.TrimSpace(x.Given) == "" || strings.TrimSpace(x.Then) == "" || len(x.Steps) == 0 || c.Plan == nil || c.Contract == nil {
		return false
	}
	for _, s := range append(append([]string(nil), x.Steps...), x.GivenSections...) {
		if !c.Plan.HasSection(s) {
			return false
		}
	}
	for _, id := range x.GivenCriteria {
		if !c.Contract.Exists(id) {
			return false
		}
	}
	return c.Contract.Exists(x.Violates)
}

// StructureHolds computes a split-structure problem from the split itself:
// path-overlap (two packets with no ordering write a common path), cycle
// (the listed packets depend on each other in a cycle), unassigned-requirement
// (no packet claims req) and no-criteria (a packet without criteria).
func StructureHolds(s Split, structure string, packets []string, req string) bool {
	byID := map[string]*Packet{}
	for i := range s.Packets {
		byID[s.Packets[i].ID] = &s.Packets[i]
	}
	for _, id := range packets {
		if byID[id] == nil {
			return false
		}
	}
	switch structure {
	case StructurePathOverlap:
		if len(packets) != 2 || packets[0] == packets[1] {
			return false
		}
		a, b := byID[packets[0]], byID[packets[1]]
		return !reaches(byID, a.ID, b.ID) && !reaches(byID, b.ID, a.ID) && pathsOverlap(a.WritePaths, b.WritePaths)
	case StructureCycle:
		if len(packets) == 0 {
			return false
		}
		for _, x := range packets {
			for _, y := range packets {
				if !reaches(byID, x, y) {
					return false
				}
			}
		}
		return true
	case StructureUnassigned:
		if req == "" || !contains(s.Requirements, req) {
			return false
		}
		for _, p := range s.Packets {
			if contains(p.Requirements, req) {
				return false
			}
		}
		return true
	case StructureNoCriteria:
		return len(packets) == 1 && len(byID[packets[0]].Criteria) == 0
	}
	return false
}

// reaches reports a non-empty dependency path from a to b.
func reaches(byID map[string]*Packet, a, b string) bool {
	seen := map[string]bool{}
	stack := append([]string(nil), byID[a].DependsOn...)
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if x == b {
			return true
		}
		if seen[x] || byID[x] == nil {
			continue
		}
		seen[x] = true
		stack = append(stack, byID[x].DependsOn...)
	}
	return false
}

// pathsOverlap: equal paths, or one is a directory ("/"-terminated) holding the other.
func pathsOverlap(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y || (strings.HasSuffix(x, "/") && strings.HasPrefix(y, x)) || (strings.HasSuffix(y, "/") && strings.HasPrefix(x, y)) {
				return true
			}
		}
	}
	return false
}
