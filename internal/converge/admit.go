package converge

import (
	"regexp"
	"strings"
)

var namedTestCase = regexp.MustCompile(`^(?:[^/]+/)?A[1-9][0-9]*\.[1-9][0-9]*$`).MatchString

// Repo reads files of the candidate under review.
type Repo interface {
	ReadFile(p string) ([]byte, error)
}

// Baseline is the same check run on an untouched copy of the same candidate:
// no patch applied, no file added. What the changed copy shows means
// something only when the baseline ran to completion and passed; otherwise
// the checking facility is broken (a copy without what the check needs, a
// missing dependency, a moved path) and nothing can be concluded (plan.md 5.1
// "引擎只认它核对得了的"). A runner reports it with every result; the zero
// value, a baseline that was not run, never holds.
type Baseline struct {
	Ran    bool   // the check ran to completion on the untouched copy
	Passed bool   // and passed
	Output string // what it printed when it did not hold (the engine redacts it)
}

// Holds reports whether the untouched copy ran the check to completion and
// passed.
func (b Baseline) Holds() bool { return b.Ran && b.Passed }

// Unverifiable is a check the engine could not verify anything with: on an
// untouched copy of the candidate it did not run to completion or did not
// pass. A receipt that needs it is not judged (Admission.Unverifiable,
// CloseResult.Unverifiable, ReviewResult.Unverifiable).
type Unverifiable struct {
	Cmd    string `json:"cmd"`
	Ran    bool   `json:"ran"` // false: it did not run to completion on the untouched copy
	Output string `json:"output,omitempty"`
}

// unverifiable names cmd when b does not hold; nil when it does.
func unverifiable(cmd string, b Baseline) *Unverifiable {
	if b.Holds() {
		return nil
	}
	return &Unverifiable{Cmd: strings.TrimSpace(cmd), Ran: b.Ran, Output: b.Output}
}

// ReproResult is the outcome of running a repro in a clean copy.
type ReproResult struct {
	Baseline Baseline // the check on the copy without the repro's files
	Ran      bool     // the command ran to completion: no timeout, command exists
	Failed   bool     // it ran and failed
}

// MutationResult is the outcome of applying a mutation in a throwaway copy of
// the candidate and running its check.
type MutationResult struct {
	Baseline Baseline `json:"-"` // the check on the copy without the patch
	Applied  bool     // the patch applied
	Ran      bool     // the check ran to completion: no timeout
	Passed   bool     // the check still passed: the mutation was not caught
}

// AdmitContext carries the facts admission may consult (tech-design 4.3).
// Every effect (file read, command, patch) is injected.
type AdmitContext struct {
	RoundN int // round of the lane this finding goes to, from 1
	// ScopeReview is the scope's judged receipts, this one included. Admission
	// past the first review counts it, not the lane's rounds (your rule of
	// 2026-12-11, R11): a finding first raised on a lane in the scope's third
	// review needs a repro or a counterexample like any other. 0 (a caller
	// that does not know) leaves RoundN to decide.
	ScopeReview     int
	Kind            string // lane: code | plan | acceptance | contract
	Scope           string // packet ID; empty for plan review and milestone acceptance
	Changes         Changes
	ChangedCriteria []string // criteria the architect added or rewrote last time
	Contract        ContractIndex
	Repo            Repo
	Plan            PlanIndex
	RunRepro        func(Repro) ReproResult
	RunMutation     func(Mutation) MutationResult
	RunReadOnly     func(cmd string) ReadOnlyRun
	IsCheckPath     func(p string) bool // test files and protected acceptance scripts
	// IsTestPath is the project's test-file path rule; a repro and a
	// counter-test may only add files on it. Nil means no rule is configured,
	// and then no repro can be recognised as a test (plan.md 5.2 rule 3).
	IsTestPath     func(p string) bool
	IsEngineData   func(p string) bool // the engine's own state, ledger, receipts, logs
	IsAllowedCheck func(cmd string) bool
	Screenshots    map[string]bool
	CollectedFiles map[string]bool
	// RunKept runs an already admitted regression on the current unpatched
	// candidate. It may not add or replace any files to get a passing result.
	RunKept func(id string, r Repro) Baseline
	// LiveAcceptance: the acceptance scope ran live acceptance, so its
	// evidence must include a screenshot or collected file; without it (a milestone with no
	// user interface) file lines with their text or a read-only command's
	// output stand instead (plan.md 5.1, step1b-wiring D2). The engine fills it.
	LiveAcceptance  bool
	WalkthroughUsed bool
	// readOnly keeps the read-only runs of this context, once per command.
	readOnly map[string]ReadOnlyRun
}

// ReadOnlyRun is a read-only command the engine ran for command-output
// evidence (plan.md 5.1). Listed: the command is on the configured list (a
// command that is not is never run). Ran: it ran to completion; a listed
// command the facility could not run (no copy, no process, a timeout) says
// nothing about the claim, and the receipt is not judged (Unverifiable),
// rather than its evidence called a mismatch. Hash is of its output; Output
// is what the facility reported when it did not run.
type ReadOnlyRun struct {
	Listed bool
	Ran    bool
	Hash   string
	Output string
}

// runReadOnly runs a read-only command once per context.
func (c *AdmitContext) runReadOnly(cmd string) ReadOnlyRun {
	if c.RunReadOnly == nil {
		return ReadOnlyRun{}
	}
	if r, ok := c.readOnly[cmd]; ok {
		return r
	}
	r := c.RunReadOnly(cmd)
	if c.readOnly == nil {
		c.readOnly = map[string]ReadOnlyRun{}
	}
	c.readOnly[cmd] = r
	return r
}

// readOnlyFault is the first command-output evidence of a finding (or of its
// counterexample's fact) whose listed command the facility could not run.
func readOnlyFault(f Finding, c *AdmitContext) *Unverifiable {
	ev := f.Evidence
	if f.Counter != nil && f.Counter.Fact != nil {
		ev = append(append([]Evidence(nil), ev...), *f.Counter.Fact)
	}
	for _, e := range ev {
		if e.Kind != EvidenceCommandOutput || e.Command == "" {
			continue
		}
		if r := c.runReadOnly(e.Command); r.Listed && !r.Ran {
			return &Unverifiable{Cmd: e.Command, Output: r.Output}
		}
	}
	return nil
}

// facts returns c, or an empty context when the caller passed none: no facts
// means nothing can be verified, so every check that needs one fails closed.
func facts(c *AdmitContext) *AdmitContext {
	if c == nil {
		return &AdmitContext{}
	}
	return c
}

// Admission is the verdict on one finding.
type Admission struct {
	Admitted     bool       `json:"admitted"`
	Downgrade    *Downgrade `json:"downgrade,omitempty"`
	Via          string     `json:"via,omitempty"` // how it was admitted, see Via*
	TestStrength bool       `json:"test-strength,omitempty"`
	TestDefect   bool       `json:"test-defect,omitempty"`
	// OnChanged: the finding lands on what this round changed (lines for code,
	// sections or criteria otherwise). Findings admitted because the architect
	// just rewrote their criterion never count (plan.md 5.2 rule 3).
	OnChanged bool `json:"on-changed,omitempty"`
	// Unverifiable: the check the finding needs (its mutation's or its
	// repro's) does not run to completion and pass on an untouched copy of the
	// candidate. The finding is neither admitted nor downgraded: the receipt
	// is not judged until the facility is repaired.
	Unverifiable *Unverifiable `json:"unverifiable,omitempty"`
	// ReproKept: a first-round finding's repro failed on the candidate, so it
	// is kept as a protected regression test like a later round's admitting
	// repro (your rule of 2026-12-14, R30). ReproDropped says why one was not:
	// the finding stands either way.
	ReproKept    bool   `json:"repro-kept,omitempty"`
	ReproDropped string `json:"repro-dropped,omitempty"`
}

// Ways a finding can be admitted.
const (
	ViaFirstRound       = "first-round"
	ViaMutation         = "mutation"
	ViaChanged          = "changed"
	ViaChangedCriterion = "changed-criterion"
	ViaRepro            = "repro"
	ViaCounterexample   = "counterexample"
)

// AdmitFinding decides whether a finding written as a blocker is admitted,
// in the order of tech-design 4.3 (a failed step skips the rest). Suspected
// renames and receipt completeness are checked by the ledger, which returns
// the receipt instead of downgrading.
func AdmitFinding(f Finding, c *AdmitContext) Admission {
	c = facts(c)
	a := Admission{TestDefect: f.Target.Kind == TargetTestDefect}
	down := func(reason, note string) Admission {
		a.Downgrade = &Downgrade{ID: f.ID, Reason: reason, Note: note}
		return a
	}
	// 1. Advice stays advice.
	if f.Severity != SeverityBlocker {
		return a
	}
	// A read-only command the facility could not run decides nothing: the
	// receipt is not judged until it runs (plan.md 5.1 "引擎只认它核对得了的").
	if u := readOnlyFault(f, c); u != nil {
		a.Unverifiable = u
		return a
	}
	// 2. Gate one: checkable evidence.
	if reason, note := CheckEvidence(f, c); reason != "" {
		return down(reason, note)
	}
	// 3. Gate two: a basis.
	if reason := CheckBasis(f.Basis, c); reason != "" {
		return down(reason, "")
	}
	onChanged := landsOnChanges(f, c)
	// 4. Test-strength: every round, first included.
	if IsTestStrength(f.Target, c.IsCheckPath) {
		a.TestStrength = true
		if f.Basis.CriterionID == "" || c.Contract == nil || !c.Contract.HasCriterion(c.Scope, KindCode, f.Basis.CriterionID) {
			if c.Contract != nil && c.Contract.Exists(f.Basis.CriterionID) {
				return down(ReasonOutOfScope, "a test-strength finding must cite a criterion of this packet")
			}
			return down(ReasonNoBasis, "a test-strength finding must cite a criterion of this packet")
		}
		if !namedTestCase(f.Basis.CriterionID) {
			return down(ReasonNoBasis, "test strength requires a numbered test case, for example A1.2")
		}
		if f.Mutation == nil {
			return down(ReasonNoMutation, "")
		}
		res, note := runMutation(*f.Mutation, c)
		if u := unverifiable(f.Mutation.Cmd, res.Baseline); note == "" && u != nil {
			a.Unverifiable = u
			return a
		}
		switch {
		case note != "" || !res.Applied || !res.Ran:
			return down(ReasonMutationInvalid, note)
		case !res.Passed:
			return down(ReasonMutationCaught, "")
		}
		a.Admitted, a.Via, a.OnChanged = true, ViaMutation, onChanged && !criterionChanged(f, c)
		return a
	}
	// 5. The scope's first review: admitted. A packet review's repro is run
	// too (your rule of 2026-12-14, R30): one that fails on the candidate is
	// kept, one that does not is dropped with the reason (firstRoundRepro).
	if max(c.RoundN, c.ScopeReview) <= 1 {
		a.Admitted, a.Via = true, ViaFirstRound
		if f.Repro != nil && (c.Kind == KindCode || c.Kind == KindContract) {
			a.ReproDropped = firstRoundRepro(*f.Repro, c)
			a.ReproKept = a.ReproDropped == ""
		}
		return a
	}
	// 6. Later rounds.
	switch {
	case criterionChanged(f, c):
		a.Admitted, a.Via = true, ViaChangedCriterion
		return a
	case onChanged:
		a.Admitted, a.Via, a.OnChanged = true, ViaChanged, true
		return a
	}
	needsCounter := c.Kind == KindPlan || (c.Kind == KindContract && f.Target.Kind == TargetContractCheck && f.Target.Section == "")
	if needsCounter {
		if f.Counter == nil {
			return down(ReasonNoCounterexample, "")
		}
		if c.Kind == KindContract && (f.Counter.Kind != CounterCoverageGap || f.Counter.Missing != "verification") {
			return down(ReasonCounterexampleUnproved, "a missing packet criterion needs a coverage-gap counterexample with missing=verification")
		}
		if reason := VerifyCounterexample(f.Counter, c); reason != "" {
			return down(reason, "")
		}
		a.Admitted, a.Via = true, ViaCounterexample
		return a
	}
	if f.Repro == nil {
		return down(ReasonNoRepro, "")
	}
	if note := checkRepro(*f.Repro, c); note != "" {
		return down(ReasonReproInvalid, note)
	}
	if c.RunRepro == nil {
		return down(ReasonReproInvalid, "no repro runner")
	}
	res := c.RunRepro(*f.Repro)
	if u := unverifiable(f.Repro.Cmd, res.Baseline); u != nil {
		a.Unverifiable = u
		return a
	}
	switch {
	case !res.Ran:
		return down(ReasonReproInvalid, "the repro did not run to completion")
	case !res.Failed:
		return down(ReasonReproDidNotFail, "")
	}
	a.Admitted, a.Via = true, ViaRepro
	return a
}

// firstRoundRepro runs a first-round finding's repro under the same rules as
// a later round's, and says why it is not kept ("" when it is: it ran and
// failed on the candidate, and the untouched copy passed its check). Nothing
// it finds changes the finding: a broken facility, a repro that does not
// apply or does not fail is only not kept, and the receipt is judged as
// usual (R30: "跑不成或者没失败的丢掉，记一笔原因").
func firstRoundRepro(r Repro, c *AdmitContext) string {
	if note := checkRepro(r, c); note != "" {
		return note
	}
	if c.RunRepro == nil {
		return "no repro runner"
	}
	res := c.RunRepro(r)
	switch {
	case !res.Baseline.Holds():
		return "the check did not run to completion and pass on an untouched copy of the candidate (the checking facility)"
	case !res.Ran:
		return "the repro did not run to completion"
	case !res.Failed:
		return "the repro did not fail on the candidate"
	}
	return ""
}

func criterionChanged(f Finding, c *AdmitContext) bool {
	return f.Basis.CriterionID != "" && contains(c.ChangedCriteria, f.Basis.CriterionID)
}

// landsOnChanges: code-like lanes compare cited lines with changed lines;
// plan and architect lanes compare the target with the changed IDs.
func landsOnChanges(f Finding, c *AdmitContext) bool {
	switch c.Kind {
	case KindPlan, KindContract, KindAcceptance:
		key := f.Target.Section
		if key == "" {
			key = f.Target.Path
		}
		return key != "" && contains(c.Changes.Changed, key)
	}
	return OnChangedLines(f.Evidence, c.Changes.Lines)
}

// requiredEvidence lists the evidence kinds of which each review kind must
// give at least one (plan.md 5.1 gate one): code review file lines with their
// text, plan review a section or packet number; acceptance a screenshot when
// the scope ran live acceptance, otherwise file lines with their text or a
// read-only command's output (step1b-wiring D2: a milestone without a user
// interface has no screenshot to give).
func requiredEvidence(c *AdmitContext) []string {
	switch c.Kind {
	case KindPlan:
		return []string{EvidenceArtifactSection}
	case KindAcceptance:
		if c.LiveAcceptance {
			return []string{EvidenceScreenshot, EvidenceCollectedFile}
		}
		return []string{EvidenceFileLines, EvidenceCommandOutput}
	}
	return []string{EvidenceFileLines}
}

// noteEngineData is attached when a finding points at the engine's own data.
const noteEngineData = "evidence or target is the engine's own process data (state, ledger, receipts, logs): report it as a verification-facility fault, not as a finding"

// CheckEvidence is gate one. It returns a downgrade reason ("" = passes) and
// a note for the reviewer.
func CheckEvidence(f Finding, c *AdmitContext) (reason, note string) {
	c = facts(c)
	if len(f.Evidence) == 0 {
		return ReasonNoEvidence, ""
	}
	if c.IsEngineData != nil {
		if f.Target.Path != "" && c.IsEngineData(f.Target.Path) {
			return ReasonEvidenceMismatch, noteEngineData
		}
		for _, e := range f.Evidence {
			if e.Path != "" && c.IsEngineData(e.Path) {
				return ReasonEvidenceMismatch, noteEngineData
			}
		}
	}
	want := requiredEvidence(c)
	has := false
	for _, e := range f.Evidence {
		if contains(want, e.Kind) {
			has = true
		}
		if !evidenceHolds(e, c) {
			return ReasonEvidenceMismatch, ""
		}
	}
	if !has {
		return ReasonNoEvidence, "this review kind needs " + strings.Join(want, " or ") + " evidence"
	}
	return "", ""
}

func evidenceHolds(e Evidence, c *AdmitContext) bool {
	switch e.Kind {
	case EvidenceFileLines:
		return QuoteHolds(c.Repo, e)
	case EvidenceArtifactSection:
		return e.Section != "" && c.Plan != nil && c.Plan.HasSection(e.Section)
	case EvidenceCommandOutput:
		if e.Command == "" {
			return false
		}
		r := c.runReadOnly(e.Command)
		return r.Listed && r.Ran && r.Hash != "" && r.Hash == e.OutputHash
	case EvidenceScreenshot:
		return e.Path != "" && c.Screenshots[e.Path]
	case EvidenceCollectedFile:
		p, ok := CleanPath(e.Path)
		return ok && p == e.Path && c.CollectedFiles[p]
	}
	return false
}

// QuoteHolds verifies file-lines evidence: the file exists, the lines are in
// range, the quote is not empty and equals those lines verbatim (surrounding
// whitespace of the whole quote ignored, line endings normalised).
func QuoteHolds(r Repo, e Evidence) bool {
	p, ok := CleanPath(e.Path)
	if !ok || r == nil || e.StartLine < 1 || (e.EndLine != 0 && e.EndLine < e.StartLine) {
		return false
	}
	q := strings.TrimSpace(strings.ReplaceAll(e.Quote, "\r\n", "\n"))
	if q == "" {
		return false
	}
	b, err := r.ReadFile(p)
	if err != nil {
		return false
	}
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	end := endLine(e)
	if end > len(lines) {
		return false
	}
	return strings.TrimSpace(strings.Join(lines[e.StartLine-1:end], "\n")) == q
}

// CheckBasis is gate two. It returns a downgrade reason ("" = passes).
func CheckBasis(b Basis, c *AdmitContext) string {
	c = facts(c)
	if b.CriterionID != "" && c.Contract != nil && c.Contract.HasCriterion(c.Scope, c.Kind, b.CriterionID) {
		return ""
	}
	if DefectClasses[b.DefectClass] && strings.TrimSpace(b.Mechanism) != "" {
		return ""
	}
	if b.CriterionID != "" && c.Contract != nil && c.Contract.Exists(b.CriterionID) {
		return ReasonOutOfScope
	}
	return ReasonNoBasis
}

// MutationProblem reports why a mutation may not be run at all: it must name
// files, touch only implementation files (no tests, protected acceptance
// scripts or contract) and use an allowed check command.
func MutationProblem(m Mutation, c *AdmitContext) string {
	c = facts(c)
	files := PatchFiles(m.Patch)
	if len(files) == 0 {
		return "the mutation patch names no files"
	}
	for _, f := range files {
		p, ok := CleanPath(f)
		switch {
		case !ok:
			return "the mutation patch leaves the repository: " + f
		case c.IsCheckPath != nil && c.IsCheckPath(p):
			return "the mutation patch touches a check path: " + p
		case c.Contract != nil && c.Contract.IsContractPath(p):
			return "the mutation patch touches the contract: " + p
		}
	}
	if strings.TrimSpace(m.Cmd) == "" || c.IsAllowedCheck == nil || !c.IsAllowedCheck(m.Cmd) {
		return "the check command is not in the allowed list"
	}
	return ""
}

func runMutation(m Mutation, c *AdmitContext) (MutationResult, string) {
	if note := MutationProblem(m, c); note != "" {
		return MutationResult{}, note
	}
	if c.RunMutation == nil {
		return MutationResult{}, "no mutation runner"
	}
	return c.RunMutation(m), ""
}

// checkRepro is decided before anything runs (step1b-wiring A2, plan.md 5.2
// rule 3): a repro (and a developer's counter-test) may only add test files:
// at least one, each new, inside the repository, on the test-file path rule,
// and off the contract, protected acceptance scripts and the engine's own
// data; its command must be one of the allowed checks, the same list
// test-strength mutations use. The engine never runs a command a reviewer
// wrote. Without a candidate to read, an allowed list or a test-file path
// rule, nothing can be verified: it fails closed.
func checkRepro(r Repro, c *AdmitContext) string {
	if strings.TrimSpace(r.Cmd) == "" {
		return "the repro has no command"
	}
	if c.IsAllowedCheck == nil || !c.IsAllowedCheck(r.Cmd) {
		return "the repro command is not in the allowed check list: the engine runs only listed checks, never a command written in a receipt"
	}
	if c.Repo == nil {
		return "no candidate to check the repro files against"
	}
	if c.IsTestPath == nil {
		return "no test-file paths are configured: a repro may only add test files, and none can be recognised"
	}
	if len(r.Files) == 0 {
		return "a repro must add at least one test file"
	}
	for _, f := range r.Files {
		p, ok := CleanPath(f.Path)
		switch {
		case !ok:
			return "the repro file leaves the repository: " + f.Path
		case c.Contract != nil && c.Contract.IsContractPath(p):
			return "a repro may not write the contract or a protected acceptance script: " + p
		case c.IsEngineData != nil && c.IsEngineData(p):
			return "a repro may not write the engine's own data: " + p
		case !c.IsTestPath(p):
			return "a repro may only add test files, and this one is outside the test-file paths: " + p
		}
		if _, err := c.Repo.ReadFile(p); err == nil {
			return "a repro may only add files, and this one exists: " + p
		}
	}
	return ""
}
