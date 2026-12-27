package converge

import "fmt"

// Progress actions.
const (
	ActionPass     = "pass"
	ActionContinue = "continue"
	ActionEscalate = "escalate"
	ActionAskUser  = "ask-user"
)

// No-progress patterns (plan.md 5.2 rule 5).
const (
	PatternNoClose    = "no-close"
	PatternRecurrence = "recurrence"
	PatternChurn      = "churn"
)

// ProgressInput is one lane's history (tech-design 4.5).
type ProgressInput struct {
	Rounds    []Round
	Escalated bool // this lane has already been escalated once
	// ExpectedRounds only sets OverExpected for statistics; 0 sets nothing.
	ExpectedRounds int
	// ChurnWindow is how many consecutive rounds, each raising new blockers
	// with at least one on just-changed code, make the "fix one, break one"
	// pattern; 0 disables it.
	// It recognises a shape and never caps the number of rounds.
	ChurnWindow int
}

// ProgressDecision is the verdict after one round.
type ProgressDecision struct {
	Action       string `json:"action"`
	Pattern      string `json:"pattern,omitempty"`
	Reason       string `json:"reason,omitempty"`
	OverExpected bool   `json:"over-expected,omitempty"` // statistics only; never changes Action
}

// ReasonNoRound is the reason given when there is no round to judge.
const ReasonNoRound = "no round recorded yet: nothing to judge, review first"

// EvaluateProgress judges progress after every round. There is no round limit
// anywhere: a lane continues as long as it closes at least one of the blockers
// the previous round left and nothing closed comes back (plan.md 5.2 rule 4).
// With no round there is no review to pass and no pattern to see: the lane
// continues to its first review.
func EvaluateProgress(in ProgressInput) ProgressDecision {
	if len(in.Rounds) == 0 {
		return ProgressDecision{Action: ActionContinue, Reason: ReasonNoRound}
	}
	cur := in.Rounds[len(in.Rounds)-1]
	d := ProgressDecision{OverExpected: in.ExpectedRounds > 0 && cur.N > in.ExpectedRounds}
	if len(cur.StillOpen)+len(cur.Recurred)+len(cur.NewAdmitted) == 0 {
		d.Action = ActionPass
		return d
	}
	left := len(cur.OpenBefore) - len(cur.Withdrawn) // withdrawn neither stays nor counts as progress
	switch {
	case left > 0 && len(cur.Closed) == 0:
		d.Pattern = PatternNoClose
		d.Reason = fmt.Sprintf("none of the %d blockers left by the previous round was closed", left)
	case len(cur.Recurred) > 0:
		d.Pattern = PatternRecurrence
		d.Reason = fmt.Sprintf("closed blockers came back: %v", cur.Recurred)
	case churn(in.Rounds, in.ChurnWindow):
		d.Pattern = PatternChurn
		d.Reason = fmt.Sprintf("%d rounds in a row raised new blockers, each with at least one on just-changed code", in.ChurnWindow)
	}
	switch {
	case d.Pattern == "":
		d.Action = ActionContinue
	case !in.Escalated:
		d.Action = ActionEscalate
	default:
		d.Action = ActionAskUser
	}
	return d
}

// churn: in each of the last window rounds (never the first round) new
// blockers were admitted and at least one of them is on just-changed code
// (plan.md 5.2 rule 5; "至少一条" decided by the user on 2026-12-07: the rule
// recognises that a change brought a new problem, and another new blocker of
// the same round admitted by a repro on untouched lines does not undo that).
// NewOnChanged never holds a finding admitted on a criterion the architect
// just added or rewrote, test-strength findings included.
func churn(rounds []Round, window int) bool {
	if window <= 0 || len(rounds) < window+1 {
		return false
	}
	for _, r := range rounds[len(rounds)-window:] {
		if len(r.NewOnChanged) == 0 {
			return false
		}
	}
	return true
}
