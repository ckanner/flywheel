// Package converge holds the Flywheel 2.0 review-convergence rules: the finding
// format, admission (two gates, test-strength mutations, later-round rules),
// mutation closure, per-line change tracking, receipt completeness, the
// per-scope ledger with its two lanes, and the progress decision.
//
// 设计依据：design/flywheel-2/plan.md 第 5 节（以它为准）与 tech-design.md 第 4 节。
// The package is pure: every file read, command run or patch application is
// injected by the caller, so the rules stay mechanically checkable and the
// engine is not an agent. Nothing here counts rounds to stop a loop: expected
// rounds only set a statistics flag (plan.md 5.4).
package converge

// Severities. Only two levels exist (plan.md 5.1).
const (
	SeverityBlocker = "blocker"
	SeverityAdvice  = "advice"
)

// Lane / round kinds (tech-design 4.2 Round.Kind).
const (
	KindCode       = "code"
	KindPlan       = "plan"
	KindAcceptance = "acceptance"
	KindContract   = "contract"
)

// Target kinds (tech-design 4.2 Target.Kind).
const (
	TargetFile            = "file"
	TargetArtifactSection = "artifact-section"
	TargetPacket          = "packet"
	TargetJourneyStep     = "journey-step"
	TargetContractCheck   = "contract-check"
	TargetTestDefect      = "test-defect"
)

// Evidence kinds (tech-design 4.2 Evidence.Kind).
const (
	EvidenceFileLines       = "file-lines"
	EvidenceArtifactSection = "artifact-section"
	EvidenceCommandOutput   = "command-output"
	EvidenceScreenshot      = "screenshot"
	EvidenceCollectedFile   = "collected-file"
)

// Carried statuses a reviewer may report (plan.md 5.2 rule 2).
const (
	StatusResolved  = "resolved"
	StatusStillOpen = "still-open"
	StatusWithdrawn = "withdrawn"
)

// Downgrade reasons (tech-design 4.2 Downgrade.Reason).
const (
	ReasonNoEvidence             = "no-evidence"
	ReasonEvidenceMismatch       = "evidence-mismatch"
	ReasonNoBasis                = "no-basis"
	ReasonOutOfScope             = "criterion-out-of-scope"
	ReasonNoMutation             = "no-mutation"
	ReasonMutationCaught         = "mutation-caught"
	ReasonMutationInvalid        = "mutation-invalid"
	ReasonNoRepro                = "no-repro"
	ReasonReproDidNotFail        = "repro-did-not-fail"
	ReasonReproInvalid           = "repro-invalid"
	ReasonNoCounterexample       = "no-counterexample"
	ReasonCounterexampleUnproved = "counterexample-not-verified"
	ReasonWalkthroughQuota       = "walkthrough-quota"
)

// DefectClasses are the five objective defect classes of gate two (plan.md 5.1).
var DefectClasses = map[string]bool{
	"crash": true, "data": true, "concurrency": true, "security": true, "regression": true,
}

// Finding is one review finding, shared by code review, plan review and
// acceptance verdicts (tech-design 4.2).
type Finding struct {
	ID       string          `json:"id"`
	Severity string          `json:"severity"`
	Target   Target          `json:"target"`
	Basis    Basis           `json:"basis"`
	Evidence []Evidence      `json:"evidence"`
	Fix      string          `json:"fix,omitempty"`
	Repro    *Repro          `json:"repro,omitempty"`
	Counter  *Counterexample `json:"counter,omitempty"`
	Mutation *Mutation       `json:"mutation,omitempty"`
	// DistinctFrom is the earlier ID this finding is NOT a re-raise of. The
	// engine cannot tell whether two findings on the same target and criterion
	// are one problem, so the reviewer may say they are not: in the first
	// receipt already, or answering a suspected-rename return (plan.md 5.2
	// "提示评审合并"). Every use is recorded in Ledger.Distinct for statistics.
	DistinctFrom string `json:"distinct-from,omitempty"`
}

// Target says where a finding lands; it decides the lane (plan.md 5.1).
type Target struct {
	Kind    string `json:"kind"`
	Path    string `json:"path,omitempty"`
	Section string `json:"section,omitempty"`
}

// Basis is gate two: a numbered criterion, or a defect class with its mechanism.
type Basis struct {
	CriterionID string `json:"criterion-id,omitempty"`
	DefectClass string `json:"defect-class,omitempty"`
	Mechanism   string `json:"mechanism,omitempty"`
}

// Evidence is one checkable piece of evidence (gate one).
type Evidence struct {
	Kind       string `json:"kind"`
	Path       string `json:"path,omitempty"`
	StartLine  int    `json:"start-line,omitempty"`
	EndLine    int    `json:"end-line,omitempty"`
	Quote      string `json:"quote,omitempty"`
	Section    string `json:"section,omitempty"`
	Command    string `json:"command,omitempty"`
	OutputHash string `json:"output-hash,omitempty"`
	Step       string `json:"step,omitempty"`
}

// File is one file a repro adds.
type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// Repro is an executable reproduction: a test or command that must fail.
type Repro struct {
	Kind  string `json:"kind"`
	Files []File `json:"files,omitempty"`
	Cmd   string `json:"cmd"`
}

// Mutation is the proof of a test-strength finding: with Patch applied to the
// implementation, Cmd still passes.
type Mutation struct {
	Patch string `json:"patch"`
	Cmd   string `json:"cmd"`
}

// Counterexample is an engine-checkable counterexample for plan and split
// reviews (plan.md 5.3).
type Counterexample struct {
	Kind          string    `json:"kind"`
	RequirementID string    `json:"requirement-id,omitempty"`
	Missing       string    `json:"missing,omitempty"`
	Claim         *Evidence `json:"claim,omitempty"`
	Fact          *Evidence `json:"fact,omitempty"`
	Structure     string    `json:"structure,omitempty"`
	Packets       []string  `json:"packets,omitempty"`
	Given         string    `json:"given,omitempty"`
	// GivenSections and GivenCriteria are the plan sections and contract
	// criteria the premise relies on. Optional; every one written must exist.
	GivenSections []string `json:"given-sections,omitempty"`
	GivenCriteria []string `json:"given-criteria,omitempty"`
	Steps         []string `json:"steps,omitempty"`
	Then          string   `json:"then,omitempty"`
	Violates      string   `json:"violates,omitempty"`
}

// Counterexample kinds.
const (
	CounterCoverageGap    = "coverage-gap"
	CounterRepoFact       = "repo-fact"
	CounterSplitStructure = "split-structure"
	CounterWalkthrough    = "walkthrough"
)

// ReviewReceipt is what a reviewer hands back each round (tech-design 4.2).
type ReviewReceipt struct {
	Round    int             `json:"round"`
	Carried  []CarriedStatus `json:"carried"`
	Findings []Finding       `json:"findings"`
}

// CarriedStatus reports one blocker left open by the previous round.
type CarriedStatus struct {
	ID         string     `json:"id"`
	Status     string     `json:"status"`
	Reason     string     `json:"reason,omitempty"`
	Unresolved string     `json:"unresolved,omitempty"`
	Evidence   []Evidence `json:"evidence"`
	Mutation   *Mutation  `json:"mutation,omitempty"`
}

// LineRange is a closed range of new-side line numbers.
type LineRange struct{ Start, End int }

// Downgrade records why a blocker-as-written became advice.
type Downgrade struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
	Note   string `json:"note,omitempty"`
}

// Round is the engine's record of one round of one lane. The progress
// decision reads only this (tech-design 4.2).
type Round struct {
	N            int                    `json:"n"`
	Kind         string                 `json:"kind"`
	CandidateID  string                 `json:"candidate-id,omitempty"`
	Changed      []string               `json:"changed,omitempty"`
	ChangedLines map[string][]LineRange `json:"changed-lines,omitempty"`
	OpenBefore   []string               `json:"open-before,omitempty"`
	Closed       []string               `json:"closed,omitempty"`
	StillOpen    []string               `json:"still-open,omitempty"`
	Withdrawn    []string               `json:"withdrawn,omitempty"`
	Recurred     []string               `json:"recurred,omitempty"`
	NewAdmitted  []string               `json:"new-admitted,omitempty"`
	NewOnChanged []string               `json:"new-on-changed,omitempty"`
	Downgraded   []Downgrade            `json:"downgraded,omitempty"`
	// ReprosDropped are the first-round repros of findings admitted this
	// round that were not kept, with why (R30); the findings stand.
	ReprosDropped []Downgrade `json:"repros-dropped,omitempty"`
}
