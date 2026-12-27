package converge

import (
	"strings"
	"testing"
)

func reason(a Admission) string {
	if a.Downgrade == nil {
		return ""
	}
	return a.Downgrade.Reason
}

func TestAdmitFirstRoundGates(t *testing.T) {
	mod := func(f Finding, fn func(*Finding)) Finding { fn(&f); return f }
	cases := []struct {
		name   string
		f      Finding
		admit  bool
		reason string
	}{
		{"admitted", blocker("F-1"), true, ""},
		{"advice stays advice", mod(blocker("F"), func(f *Finding) { f.Severity = SeverityAdvice }), false, ""},
		{"no evidence", mod(blocker("F"), func(f *Finding) { f.Evidence = nil }), false, ReasonNoEvidence},
		{"empty quote", mod(blocker("F"), func(f *Finding) { f.Evidence[0].Quote = "  " }), false, ReasonEvidenceMismatch},
		{"quote differs", mod(blocker("F"), func(f *Finding) { f.Evidence[0].Quote = "line 2" }), false, ReasonEvidenceMismatch},
		{"quote spans lines", mod(blocker("F"), func(f *Finding) { f.Evidence[0] = fileEv("src/a.ts", 2, 3, "\nline two\r\nline three  ") }), true, ""},
		{"line out of range", mod(blocker("F"), func(f *Finding) { f.Evidence[0] = fileEv("src/a.ts", 4, 9, "line four") }), false, ReasonEvidenceMismatch},
		{"end before start", mod(blocker("F"), func(f *Finding) { f.Evidence[0] = fileEv("src/a.ts", 3, 2, "x") }), false, ReasonEvidenceMismatch},
		{"missing file", mod(blocker("F"), func(f *Finding) { f.Evidence[0].Path = "src/none.ts" }), false, ReasonEvidenceMismatch},
		{"path escapes", mod(blocker("F"), func(f *Finding) { f.Evidence[0].Path = "../a.ts" }), false, ReasonEvidenceMismatch},
		{"engine data evidence", mod(blocker("F"), func(f *Finding) { f.Evidence[0].Path = ".flywheel/state.json" }), false, ReasonEvidenceMismatch},
		{"engine data target", mod(blocker("F"), func(f *Finding) { f.Target.Path = ".flywheel/state.json" }), false, ReasonEvidenceMismatch},
		{"code review needs file lines", mod(blocker("F"), func(f *Finding) {
			f.Evidence = []Evidence{{Kind: EvidenceScreenshot, Path: "s.png"}}
		}), false, ReasonEvidenceMismatch},
		{"unknown evidence kind", mod(blocker("F"), func(f *Finding) { f.Evidence = append(f.Evidence, Evidence{Kind: "rumour"}) }), false, ReasonEvidenceMismatch},
		{"no basis", mod(blocker("F"), func(f *Finding) { f.Basis = Basis{} }), false, ReasonNoBasis},
		{"task-level id in code review", mod(blocker("F"), func(f *Finding) { f.Basis.CriterionID = "R-1" }), false, ReasonOutOfScope},
		{"other packet's criterion", mod(blocker("F"), func(f *Finding) { f.Basis.CriterionID = "P2/A1" }), false, ReasonOutOfScope},
		{"user-judged criterion", mod(blocker("F"), func(f *Finding) { f.Basis.CriterionID = "P1/A3" }), false, ReasonOutOfScope},
		{"unknown criterion", mod(blocker("F"), func(f *Finding) { f.Basis.CriterionID = "Z/A1" }), false, ReasonNoBasis},
		{"defect class with mechanism", mod(blocker("F"), func(f *Finding) { f.Basis = Basis{DefectClass: "crash", Mechanism: "nil map write"} }), true, ""},
		{"defect class without mechanism", mod(blocker("F"), func(f *Finding) { f.Basis = Basis{DefectClass: "crash", Mechanism: " "} }), false, ReasonNoBasis},
		{"unknown defect class", mod(blocker("F"), func(f *Finding) { f.Basis = Basis{DefectClass: "style", Mechanism: "x"} }), false, ReasonNoBasis},
	}
	for _, tc := range cases {
		a := AdmitFinding(tc.f, baseCtx())
		if a.Admitted != tc.admit || reason(a) != tc.reason {
			t.Errorf("%s: admitted=%v reason=%q", tc.name, a.Admitted, reason(a))
		}
		if tc.admit && a.Via != ViaFirstRound {
			t.Errorf("%s: via %q", tc.name, a.Via)
		}
	}
	a := AdmitFinding(mod(blocker("F"), func(f *Finding) { f.Target.Path = ".flywheel/x" }), baseCtx())
	if !strings.Contains(a.Downgrade.Note, "verification-facility") {
		t.Errorf("engine-data note = %q", a.Downgrade.Note)
	}
	c := baseCtx()
	c.IsEngineData = nil
	if a := AdmitFinding(blocker("F"), c); !a.Admitted {
		t.Error("no engine-data rule: plain finding still admitted")
	}
	c.Repo = nil
	if a := AdmitFinding(blocker("F"), c); reason(a) != ReasonEvidenceMismatch {
		t.Error("no repo: nothing to verify against")
	}
	c = baseCtx()
	c.Contract = nil
	if a := AdmitFinding(blocker("F"), c); reason(a) != ReasonNoBasis {
		t.Errorf("no contract: %q", reason(a))
	}
}

func TestAdmitEvidenceKindsByReview(t *testing.T) {
	plan := memPlan{sections: map[string]string{"3.2": "text"}}
	c := baseCtx()
	c.Kind, c.Scope, c.Plan = KindPlan, "", plan
	f := Finding{ID: "D-1", Severity: SeverityBlocker, Target: Target{Kind: TargetArtifactSection, Section: "3.2"}, Basis: Basis{CriterionID: "R-1"},
		Evidence: []Evidence{{Kind: EvidenceArtifactSection, Section: "3.2"}}}
	if a := AdmitFinding(f, c); !a.Admitted {
		t.Errorf("plan finding: %+v", a)
	}
	f.Evidence[0].Section = "9.9"
	if a := AdmitFinding(f, c); reason(a) != ReasonEvidenceMismatch {
		t.Errorf("unknown section: %+v", a)
	}
	f.Evidence = []Evidence{fileEv("src/a.ts", 1, 1, "line one")}
	if a := AdmitFinding(f, c); reason(a) != ReasonNoEvidence || !strings.Contains(a.Downgrade.Note, EvidenceArtifactSection) {
		t.Errorf("plan review without a section: %+v", a)
	}
	c.Plan = nil
	f.Evidence = []Evidence{{Kind: EvidenceArtifactSection, Section: "3.2"}}
	if a := AdmitFinding(f, c); reason(a) != ReasonEvidenceMismatch {
		t.Error("no plan index")
	}

	ac := baseCtx()
	ac.Kind, ac.Scope, ac.Screenshots, ac.LiveAcceptance = KindAcceptance, "", map[string]bool{"shots/1.png": true}, true
	g := Finding{ID: "J-1", Severity: SeverityBlocker, Target: Target{Kind: TargetJourneyStep, Section: "step-2"}, Basis: Basis{CriterionID: "R-2"},
		Evidence: []Evidence{{Kind: EvidenceScreenshot, Path: "shots/1.png", Step: "2"}}}
	if a := AdmitFinding(g, ac); !a.Admitted {
		t.Errorf("acceptance finding: %+v", a)
	}
	g.Evidence[0].Path = "shots/forged.png"
	if a := AdmitFinding(g, ac); reason(a) != ReasonEvidenceMismatch {
		t.Error("screenshot outside the received batch")
	}

	cc := baseCtx()
	cc.RunReadOnly = func(cmd string) ReadOnlyRun {
		if cmd == "git log -1" {
			return ReadOnlyRun{Listed: true, Ran: true, Hash: "h1"}
		}
		return ReadOnlyRun{}
	}
	h := blocker("F")
	h.Evidence = append(h.Evidence, Evidence{Kind: EvidenceCommandOutput, Command: "git log -1", OutputHash: "h1"})
	if a := AdmitFinding(h, cc); !a.Admitted {
		t.Errorf("command output: %+v", a)
	}
	for _, bad := range []Evidence{
		{Kind: EvidenceCommandOutput, Command: "git log -1", OutputHash: "h2"},
		{Kind: EvidenceCommandOutput, Command: "rm -rf /", OutputHash: ""},
		{Kind: EvidenceCommandOutput, Command: "", OutputHash: "h1"},
	} {
		h.Evidence[1] = bad
		if a := AdmitFinding(h, cc); reason(a) != ReasonEvidenceMismatch {
			t.Errorf("bad command evidence %+v admitted", bad)
		}
	}
	cc.RunReadOnly = nil
	h.Evidence[1] = Evidence{Kind: EvidenceCommandOutput, Command: "git log -1", OutputHash: "h1"}
	if a := AdmitFinding(h, cc); reason(a) != ReasonEvidenceMismatch {
		t.Error("no read-only runner")
	}

	// R9: a listed command the facility could not run is no mismatch: the
	// finding is neither admitted nor downgraded, and the receipt waits for
	// the facility. Each command runs once per context.
	runs := 0
	broken := baseCtx()
	broken.RunReadOnly = func(cmd string) ReadOnlyRun {
		runs++
		return ReadOnlyRun{Listed: true, Output: "could not start: no shell"}
	}
	a := AdmitFinding(h, broken)
	if a.Admitted || a.Downgrade != nil || a.Unverifiable == nil || a.Unverifiable.Cmd != "git log -1" || a.Unverifiable.Output != "could not start: no shell" || a.Unverifiable.Ran {
		t.Errorf("read-only facility fault: %+v", a)
	}
	AdmitFinding(h, broken)
	if runs != 1 {
		t.Errorf("the command ran %d times in one context", runs)
	}
	fact := planFinding(&Counterexample{Kind: CounterRepoFact, Claim: &Evidence{Kind: EvidenceArtifactSection, Section: "3", Quote: "x"},
		Fact: &Evidence{Kind: EvidenceCommandOutput, Command: "git status", OutputHash: "h"}})
	if a := AdmitFinding(fact, broken); a.Unverifiable == nil || a.Unverifiable.Cmd != "git status" {
		t.Errorf("a counterexample's fact the facility could not run: %+v", a)
	}
}

func TestAdmitTestStrength(t *testing.T) {
	var calls []string
	c := baseCtx()
	c.RunMutation = mutRunner(&calls)
	mod := func(f Finding, fn func(*Finding)) Finding { fn(&f); return f }
	cases := []struct {
		name   string
		f      Finding
		admit  bool
		reason string
	}{
		{"mutation survives", testStrength("T", "keep"), true, ""},
		{"mutation caught", testStrength("T", "caught"), false, ReasonMutationCaught},
		{"patch does not apply", testStrength("T", "noapply"), false, ReasonMutationInvalid},
		{"check timed out", testStrength("T", "timeout"), false, ReasonMutationInvalid},
		{"no mutation", mod(testStrength("T", "x"), func(f *Finding) { f.Mutation = nil }), false, ReasonNoMutation},
		{"defect class is not enough", mod(testStrength("T", "x"), func(f *Finding) { f.Basis = Basis{DefectClass: "data", Mechanism: "m"} }), false, ReasonNoBasis},
		{"other packet's criterion", mod(testStrength("T", "x"), func(f *Finding) { f.Basis.CriterionID = "P2/A1" }), false, ReasonOutOfScope},
		{"patch touches a test", mod(testStrength("T", "x"), func(f *Finding) { f.Mutation.Patch = patch("tests/a.test.ts", "x") }), false, ReasonMutationInvalid},
		{"patch touches the contract", mod(testStrength("T", "x"), func(f *Finding) { f.Mutation.Patch = patch("contract.json", "x") }), false, ReasonMutationInvalid},
		{"patch leaves the repo", mod(testStrength("T", "x"), func(f *Finding) { f.Mutation.Patch = patch("../x.ts", "x") }), false, ReasonMutationInvalid},
		{"patch names no files", mod(testStrength("T", "x"), func(f *Finding) { f.Mutation.Patch = "just words" }), false, ReasonMutationInvalid},
		{"command not allowed", mod(testStrength("T", "x"), func(f *Finding) { f.Mutation.Cmd = "curl evil" }), false, ReasonMutationInvalid},
		{"test-defect is not test-strength", mod(testStrength("T", "x"), func(f *Finding) { f.Target.Kind = TargetTestDefect; f.Mutation = nil }), true, ""},
	}
	for _, tc := range cases {
		a := AdmitFinding(tc.f, c)
		if a.Admitted != tc.admit || reason(a) != tc.reason {
			t.Errorf("%s: admitted=%v reason=%q", tc.name, a.Admitted, reason(a))
		}
	}
	// Invalid patches never reach the runner.
	for _, p := range calls {
		if strings.Contains(p, "tests/a.test.ts") || strings.Contains(p, "contract.json") || strings.Contains(p, "../") {
			t.Errorf("runner saw %q", p)
		}
	}
	a := AdmitFinding(testStrength("T", "keep"), c)
	if !a.TestStrength || a.Via != ViaMutation {
		t.Errorf("admission = %+v", a)
	}
	td := AdmitFinding(mod(testStrength("T", "x"), func(f *Finding) { f.Target.Kind = TargetTestDefect }), c)
	if !td.TestDefect || td.TestStrength {
		t.Errorf("test-defect flags = %+v", td)
	}
	c.RunMutation = nil
	if a := AdmitFinding(testStrength("T", "keep"), c); reason(a) != ReasonMutationInvalid {
		t.Error("no mutation runner")
	}
	c = baseCtx()
	c.IsAllowedCheck = nil
	if a := AdmitFinding(testStrength("T", "keep"), c); reason(a) != ReasonMutationInvalid {
		t.Error("no allowed-check list")
	}
	c = baseCtx()
	c.Contract = nil
	f := testStrength("T", "keep")
	f.Basis = Basis{DefectClass: "crash", Mechanism: "m"}
	if a := AdmitFinding(f, c); reason(a) != ReasonNoBasis {
		t.Error("no contract: test-strength needs a criterion")
	}
	// A contract-check naming an existing criterion is test-strength in the architect lane.
	cc := baseCtx()
	cc.Kind = KindContract
	g := testStrength("T", "keep")
	g.Target = Target{Kind: TargetContractCheck, Section: "P1/A1"}
	g.Evidence = []Evidence{fileEv("acceptance/run.mjs", 1, 1, "check")}
	if a := AdmitFinding(g, cc); !a.Admitted || !a.TestStrength {
		t.Errorf("contract-check test-strength: %+v", a)
	}
	// The architect lane accepts requirement IDs as a basis, but a
	// test-strength finding must still hang on a packet criterion.
	g.Basis.CriterionID = "R-1"
	if a := AdmitFinding(g, cc); reason(a) != ReasonOutOfScope {
		t.Errorf("test-strength on a requirement: %+v", a)
	}
}

func laterCtx() *AdmitContext {
	c := baseCtx()
	c.RoundN = 2
	c.Changes = Changes{Changed: []string{"src/a.ts"}, Lines: map[string][]LineRange{"src/a.ts": {{3, 3}}}}
	return c
}

func TestAdmitLaterRoundsCode(t *testing.T) {
	c := laterCtx()
	// Cites line 2 of a changed file, but line 2 did not change: a file-level
	// rule would admit it; the line rule asks for a repro.
	if a := AdmitFinding(blocker("N"), c); reason(a) != ReasonNoRepro {
		t.Errorf("untouched line: %+v", a)
	}
	onLine := blocker("N")
	onLine.Evidence = []Evidence{fileEv("src/a.ts", 3, 3, "line three")}
	if a := AdmitFinding(onLine, c); !a.Admitted || a.Via != ViaChanged || !a.OnChanged {
		t.Errorf("changed line: %+v", a)
	}
	withRepro := func(cmd string, files ...File) Finding {
		f := blocker("N")
		f.Repro = &Repro{Kind: "test", Cmd: cmd, Files: files}
		return f
	}
	cases := []struct {
		name   string
		f      Finding
		admit  bool
		reason string
	}{
		{"repro fails", withRepro("fails", File{Path: "tests/new.test.ts", Content: "x"}), true, ""},
		{"repro passes", withRepro("passes", File{Path: "tests/new.test.ts", Content: "x"}), false, ReasonReproDidNotFail},
		{"repro hangs", withRepro("hang", File{Path: "tests/new.test.ts", Content: "x"}), false, ReasonReproInvalid},
		{"repro without command", withRepro(" "), false, ReasonReproInvalid},
		// plan.md 5.2 rule 3: at least one new file, on the test-file path rule.
		{"repro adds no file", withRepro("fails"), false, ReasonReproInvalid},
		{"repro adds a non-test file", withRepro("fails", File{Path: "src/new.ts", Content: "x"}), false, ReasonReproInvalid},
		{"repro overwrites a file", withRepro("fails", File{Path: "tests/a.test.ts", Content: "x"}), false, ReasonReproInvalid},
		{"repro leaves the repo", withRepro("fails", File{Path: "/etc/x", Content: "x"}), false, ReasonReproInvalid},
		// A2: only allowed checks run; files only added, off contract and engine data.
		{"repro command not allowed", withRepro("node -e 'process.exit(1)'", File{Path: "tests/new.test.ts", Content: "x"}), false, ReasonReproInvalid},
		{"repro writes the contract", withRepro("fails", File{Path: "acceptance/verify.sh", Content: "x"}), false, ReasonReproInvalid},
		{"repro writes engine data", withRepro("fails", File{Path: ".flywheel/state.json", Content: "x"}), false, ReasonReproInvalid},
	}
	for _, tc := range cases {
		a := AdmitFinding(tc.f, c)
		if a.Admitted != tc.admit || reason(a) != tc.reason {
			t.Errorf("%s: admitted=%v reason=%q", tc.name, a.Admitted, reason(a))
		}
		if tc.admit && (a.Via != ViaRepro || a.OnChanged) {
			t.Errorf("%s: %+v", tc.name, a)
		}
	}
	// Without a configured test-file path rule no repro can stand, and the
	// downgrade says why.
	noRule := *c
	noRule.IsTestPath = nil
	if a := AdmitFinding(withRepro("fails", File{Path: "tests/new.test.ts", Content: "x"}), &noRule); reason(a) != ReasonReproInvalid || !strings.Contains(a.Downgrade.Note, "no test-file paths are configured") {
		t.Errorf("no test-file rule: %+v", a)
	}
	c.ChangedCriteria = []string{"P1/A2"}
	if a := AdmitFinding(blocker("N"), c); !a.Admitted || a.Via != ViaChangedCriterion || a.OnChanged {
		t.Errorf("changed criterion: %+v", a)
	}
	// Even on a changed line, a finding on a just-rewritten criterion is not churn.
	if a := AdmitFinding(onLine, c); a.Via != ViaChangedCriterion || a.OnChanged {
		t.Errorf("changed criterion on changed line: %+v", a)
	}
	// Test-strength skips the later-round rules but records where it lands.
	ts := testStrength("T", "keep")
	ts.Evidence = []Evidence{fileEv("tests/a.test.ts", 2, 2, "test two")}
	c.Changes.Lines["tests/a.test.ts"] = []LineRange{{2, 2}}
	if a := AdmitFinding(ts, c); !a.Admitted || a.Via != ViaMutation || !a.OnChanged {
		t.Errorf("test-strength on changed line: %+v", a)
	}
	c.RunRepro, c.ChangedCriteria = nil, nil
	if a := AdmitFinding(withRepro("fails", File{Path: "tests/new.test.ts", Content: "x"}), c); reason(a) != ReasonReproInvalid || a.Downgrade.Note != "no repro runner" {
		t.Error("no repro runner")
	}
	c = laterCtx()
	c.IsAllowedCheck = nil
	if a := AdmitFinding(withRepro("fails"), c); reason(a) != ReasonReproInvalid || !strings.Contains(a.Downgrade.Note, "allowed check list") {
		t.Errorf("no allowed list: %+v", a)
	}
	c = laterCtx()
	c.Repo = nil
	if AcceptDispute(Dispute{Kind: DisputeCounterTest, Test: &Repro{Cmd: "passes"}}, c) {
		t.Error("no candidate to check repro files: nothing runs")
	}
	f := withRepro("fails", File{Path: "x", Content: "y"})
	f.Basis = Basis{DefectClass: "crash", Mechanism: "m"}
	f.Evidence = nil
	if a := AdmitFinding(f, c); reason(a) != ReasonNoEvidence {
		t.Error("gates come first")
	}
}

func TestAdmitLaterRoundsAcceptance(t *testing.T) {
	c := baseCtx()
	c.RoundN, c.Kind, c.Scope = 2, KindAcceptance, ""
	c.Screenshots, c.LiveAcceptance = map[string]bool{"s.png": true}, true
	c.Changes = Changes{Changed: []string{"step-3"}}
	f := Finding{ID: "J", Severity: SeverityBlocker, Target: Target{Kind: TargetJourneyStep, Section: "step-3"}, Basis: Basis{CriterionID: "R-1"},
		Evidence: []Evidence{{Kind: EvidenceScreenshot, Path: "s.png"}}}
	if a := AdmitFinding(f, c); !a.Admitted || !a.OnChanged {
		t.Errorf("acceptance on changed step: %+v", a)
	}
	f.Target = Target{Kind: TargetJourneyStep, Path: "step-1"}
	if a := AdmitFinding(f, c); reason(a) != ReasonNoRepro {
		t.Errorf("acceptance off changed step: %+v", a)
	}
	f.Target = Target{Kind: TargetJourneyStep}
	if a := AdmitFinding(f, c); reason(a) != ReasonNoRepro {
		t.Errorf("acceptance without target: %+v", a)
	}
}

// Acceptance without live acceptance (step1b-wiring D2): a screenshot is not
// required and not enough; file lines with their text or a read-only
// command's output stand instead. With live acceptance a screenshot is
// required and code evidence alone is not enough.
func TestAdmitAcceptanceEvidenceByLiveAcceptance(t *testing.T) {
	c := baseCtx()
	c.Kind, c.Scope = KindAcceptance, ""
	c.Screenshots = map[string]bool{"s.png": true}
	c.RunReadOnly = func(cmd string) ReadOnlyRun {
		return ReadOnlyRun{Listed: cmd == "git log -1", Ran: cmd == "git log -1", Hash: "h1"}
	}
	shot := Evidence{Kind: EvidenceScreenshot, Path: "s.png"}
	lines := fileEv("src/a.ts", 2, 2, "line two")
	output := Evidence{Kind: EvidenceCommandOutput, Command: "git log -1", OutputHash: "h1"}
	f := func(ev ...Evidence) Finding {
		return Finding{ID: "J", Severity: SeverityBlocker, Target: Target{Kind: TargetFile, Path: "src/a.ts"}, Basis: Basis{CriterionID: "R-1"}, Evidence: ev}
	}
	for _, tc := range []struct {
		name   string
		live   bool
		ev     []Evidence
		want   string
		passes bool
	}{
		{"no live: file lines", false, []Evidence{lines}, "", true},
		{"no live: command output", false, []Evidence{output}, "", true},
		{"no live: screenshot alone", false, []Evidence{shot}, ReasonNoEvidence, false},
		{"no live: screenshot with file lines", false, []Evidence{shot, lines}, "", true},
		{"no live: output hash differs", false, []Evidence{{Kind: EvidenceCommandOutput, Command: "git log -1", OutputHash: "h2"}}, ReasonEvidenceMismatch, false},
		{"no live: command not listed", false, []Evidence{{Kind: EvidenceCommandOutput, Command: "rm -rf /", OutputHash: "h1"}}, ReasonEvidenceMismatch, false},
		{"live: screenshot", true, []Evidence{shot}, "", true},
		{"live: file lines alone", true, []Evidence{lines}, ReasonNoEvidence, false},
		{"live: command output alone", true, []Evidence{output}, ReasonNoEvidence, false},
	} {
		c.LiveAcceptance = tc.live
		a := AdmitFinding(f(tc.ev...), c)
		if a.Admitted != tc.passes || reason(a) != tc.want {
			t.Errorf("%s: %+v", tc.name, a)
		}
	}
	c.LiveAcceptance = false
	if r, note := CheckEvidence(f(shot), c); r != ReasonNoEvidence || note != "this review kind needs file-lines or command-output evidence" {
		t.Errorf("note: %q %q", r, note)
	}
}
