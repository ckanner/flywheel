package converge

import (
	"errors"
	"strings"
)

// memRepo is an in-memory candidate.
type memRepo map[string]string

func (m memRepo) ReadFile(p string) ([]byte, error) {
	s, ok := m[p]
	if !ok {
		return nil, errors.New("missing")
	}
	return []byte(s), nil
}

// memPlan is an in-memory plan artifact.
type memPlan struct {
	sections map[string]string
	coverage map[string][2][]string
	split    Split
}

func (p memPlan) HasSection(id string) bool { _, ok := p.sections[id]; return ok }
func (p memPlan) SectionText(id string) (string, bool) {
	s, ok := p.sections[id]
	return s, ok
}
func (p memPlan) Coverage(req string) ([]string, []string, bool) {
	c, ok := p.coverage[req]
	return c[0], c[1], ok
}
func (p memPlan) Split() Split { return p.split }

// testContract: packet P1 with criteria P1/A1 (check), P1/A2 (review),
// P1/A3 (user), retired P1/A4; packet P2 with P2/A1. Task IDs R-1, R-2.
func testContract() *Contract {
	return &Contract{
		TaskIDs: []string{"R-1", "R-2"},
		Packets: []Packet{
			{ID: "P1", Requirements: []string{"R-1", "R-2"}, Criteria: []PacketCriterion{
				{ID: "P1/A1.1", Judge: JudgeCheck, Covers: []string{"R-1"}, Cmd: "npm test", Pass: "exit-0"},
				{ID: "P1/A1", Judge: JudgeCheck, Covers: []string{"R-1"}, Cmd: "npm test", Pass: "exit-0"},
				{ID: "P1/A2", Judge: JudgeReview, Covers: []string{"R-1"}},
				{ID: "P1/A3", Judge: JudgeUser, Covers: []string{"R-2"}},
				{ID: "P1/A4", Judge: JudgeReview, Covers: []string{"R-2"}},
			}, RetiredCriteria: []string{"P1/A4"}},
			{ID: "P2", Requirements: []string{"R-2"}, Criteria: []PacketCriterion{{ID: "P2/A1", Judge: JudgeCheck, Covers: []string{"R-2"}}}},
		},
		ContractPaths: []string{"contract.json", "acceptance/"},
		NonGoals:      []string{"N-1"},
	}
}

const srcA = "line one\nline two\nline three\nline four\n"

func testRepo() memRepo {
	return memRepo{"src/a.ts": srcA, "tests/a.test.ts": "test one\ntest two\n", "acceptance/run.mjs": "check\n"}
}

func isCheck(p string) bool {
	return strings.HasPrefix(p, "tests/") || strings.HasPrefix(p, "acceptance/")
}

// held is a baseline that ran to completion and passed on the untouched copy.
var held = Baseline{Ran: true, Passed: true}

// broken is a baseline that ran and failed on the untouched copy.
var broken = Baseline{Ran: true, Output: "Cannot find module 'vitest'"}

// mutRunner: patches containing "caught" are caught, "noapply" do not apply,
// "timeout" do not run, "facility" meet a check that fails on the untouched
// copy; anything else passes.
func mutRunner(calls *[]string) func(Mutation) MutationResult {
	return func(m Mutation) MutationResult {
		if calls != nil {
			*calls = append(*calls, m.Patch)
		}
		switch {
		case strings.Contains(m.Patch, "facility"):
			return MutationResult{Baseline: broken}
		case strings.Contains(m.Patch, "noapply"):
			return MutationResult{Baseline: held}
		case strings.Contains(m.Patch, "timeout"):
			return MutationResult{Baseline: held, Applied: true}
		case strings.Contains(m.Patch, "caught"):
			return MutationResult{Baseline: held, Applied: true, Ran: true}
		}
		return MutationResult{Baseline: held, Applied: true, Ran: true, Passed: true}
	}
}

func baseCtx() *AdmitContext {
	return &AdmitContext{
		RoundN: 1, Kind: KindCode, Scope: "P1", Contract: testContract(), Repo: testRepo(),
		IsCheckPath:  isCheck,
		IsEngineData: func(p string) bool { return strings.HasPrefix(p, ".flywheel/") },
		IsAllowedCheck: func(cmd string) bool {
			return cmd == "npm test" || cmd == "fails" || cmd == "passes" || cmd == "hang" || cmd == "broken"
		},
		IsTestPath:  func(p string) bool { return strings.HasPrefix(p, "tests/") },
		RunMutation: mutRunner(nil),
		RunRepro: func(r Repro) ReproResult {
			if r.Cmd == "broken" {
				return ReproResult{Baseline: broken}
			}
			return ReproResult{Baseline: held, Ran: r.Cmd != "hang", Failed: r.Cmd == "fails"}
		},
	}
}

func fileEv(path string, start, end int, quote string) Evidence {
	return Evidence{Kind: EvidenceFileLines, Path: path, StartLine: start, EndLine: end, Quote: quote}
}

// blocker on src/a.ts line 2 citing P1/A2.
func blocker(id string) Finding {
	return Finding{ID: id, Severity: SeverityBlocker, Target: Target{Kind: TargetFile, Path: "src/a.ts"},
		Basis: Basis{CriterionID: "P1/A2"}, Evidence: []Evidence{fileEv("src/a.ts", 2, 2, "line two")}}
}

func patch(file, body string) string {
	return "diff --git a/" + file + " b/" + file + "\n--- a/" + file + "\n+++ b/" + file + "\n@@ -1,1 +1,1 @@\n-" + body + "\n+" + body + "x\n"
}

// testStrength finding on tests/a.test.ts with a mutation whose patch text
// controls the runner's answer.
func testStrength(id, patchBody string) Finding {
	return Finding{ID: id, Severity: SeverityBlocker, Target: Target{Kind: TargetFile, Path: "tests/a.test.ts"},
		Basis:    Basis{CriterionID: "P1/A1.1"},
		Evidence: []Evidence{fileEv("tests/a.test.ts", 1, 1, "test one")},
		Mutation: &Mutation{Patch: patch("src/a.ts", patchBody), Cmd: "npm test"}}
}
