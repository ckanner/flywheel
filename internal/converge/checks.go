package converge

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

// CheckFailure is one failed machine check. Machine-check failures are counted
// on their own and never enter a review Round (plan.md 5.2 rule 6).
type CheckFailure struct {
	CheckID   string `json:"check-id"`
	Signature string `json:"signature"` // FailureSignature of its output
	Candidate string `json:"candidate"` // fingerprint of the content it ran on
}

var (
	ansiRe     = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	clockRe    = regexp.MustCompile(`\b\d{1,2}:\d{2}:\d{2}(?:\.\d+)?\b`)
	dateRe     = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}(?:[T ]\S*)?`)
	durationRe = regexp.MustCompile(`\b\d+(?:\.\d+)?\s?(?:ms|s|m|µs|us|ns)\b`)
	absPathRe  = regexp.MustCompile(`(?:/[A-Za-z0-9._@+-]+)+/`)
	lineColRe  = regexp.MustCompile(`:\d+(?::\d+)?\b`)
	spaceRe    = regexp.MustCompile(`[ \t]+`)
)

// FailureSignature normalises a failure output (colour codes, clock times,
// dates, durations, absolute path prefixes, line and column numbers) and hashes
// it, so the same failure on changed content has the same signature.
func FailureSignature(output string) string {
	s := ansiRe.ReplaceAllString(output, "")
	s = dateRe.ReplaceAllString(s, "<date>")
	s = clockRe.ReplaceAllString(s, "<time>")
	s = durationRe.ReplaceAllString(s, "<dur>")
	s = absPathRe.ReplaceAllString(s, "")
	s = lineColRe.ReplaceAllString(s, ":N")
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(spaceRe.ReplaceAllString(l, " ")); l != "" {
			lines = append(lines, l)
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// CheckStalled reports a machine-check failure that survived a change of
// content: the same check with the same signature, on a different candidate.
// The caller treats it as no progress (plan.md 5.2 rules 5 and 6).
func CheckStalled(prev, cur []CheckFailure) bool {
	for _, c := range cur {
		for _, p := range prev {
			if c.CheckID == p.CheckID && c.Signature == p.Signature && c.Candidate != p.Candidate {
				return true
			}
		}
	}
	return false
}

// Fuses are the resource-only safety limits (plan.md 5.4). They guard against
// runaway programs or models, not quality, and none of them counts rounds.
// A zero limit is off.
type Fuses struct {
	PacketActive    time.Duration `json:"packet-active,omitempty"`
	SegmentCalls    int           `json:"segment-calls,omitempty"`
	SegmentActive   time.Duration `json:"segment-active,omitempty"`
	TaskActive      time.Duration `json:"task-active,omitempty"`
	PrechecksPerDay int           `json:"prechecks-per-day,omitempty"`
}

// Usage is the measured resource use. Active time excludes waiting for the
// user, for quota or for a login.
type Usage struct {
	PacketActive    time.Duration
	SegmentCalls    int
	SegmentActive   time.Duration
	TaskActive      time.Duration
	PrechecksPerDay int
}

// FuseTripped returns the first tripped fuse.
func FuseTripped(f Fuses, u Usage) (string, bool) {
	switch {
	case f.PacketActive > 0 && u.PacketActive >= f.PacketActive:
		return "packet-active", true
	case f.SegmentCalls > 0 && u.SegmentCalls >= f.SegmentCalls:
		return "segment-calls", true
	case f.SegmentActive > 0 && u.SegmentActive >= f.SegmentActive:
		return "segment-active", true
	case f.TaskActive > 0 && u.TaskActive >= f.TaskActive:
		return "task-active", true
	case f.PrechecksPerDay > 0 && u.PrechecksPerDay >= f.PrechecksPerDay:
		return "prechecks-per-day", true
	}
	return "", false
}

// Dispute kinds (plan.md 5.2 rule 7).
const (
	DisputeCounterTest = "counter-test"
	DisputeNonGoal     = "non-goal"
)

// Dispute is a developer's objection to one blocker (plan.md 5.2 rule 7):
// a counter-test the engine runs, or the ID of an "explicitly not doing" item.
// Reason is the developer's basis, shown to the reviewer and the user.
type Dispute struct {
	FindingID string `json:"finding-id"`
	Kind      string `json:"kind"`
	Test      *Repro `json:"test,omitempty"`
	NonGoalID string `json:"non-goal-id,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// CheckDispute says why the engine refuses a dispute, or "" when it accepts
// it for the reviewer to look at again: a counter-test must meet the repro
// constraints (new test files only, an allowed check; A2) and must run and
// pass in a copy of the candidate; a non-goal must be a numbered "explicitly
// not doing" item of the contract. When the counter-test's check does not run
// to completion and pass on an untouched copy of the candidate, the dispute
// is neither accepted nor refused: the second result names the check, and the
// dispute waits until the facility is repaired.
func CheckDispute(d Dispute, c *AdmitContext) (string, *Unverifiable) {
	c = facts(c)
	switch d.Kind {
	case DisputeCounterTest:
		if d.Test == nil {
			return "a counter-test dispute needs a test", nil
		}
		if reason := checkRepro(*d.Test, c); reason != "" {
			return "the counter-test is not admissible: " + strings.Replace(reason, "repro", "counter-test", -1), nil
		}
		if c.RunRepro == nil {
			return "no runner for the counter-test", nil
		}
		r := c.RunRepro(*d.Test)
		if u := unverifiable(d.Test.Cmd, r.Baseline); u != nil {
			return "", u
		}
		switch {
		case !r.Ran:
			return "the counter-test did not run to completion", nil
		case r.Failed:
			return "the counter-test failed on the candidate: the behaviour it asserts does not hold", nil
		}
		return "", nil
	case DisputeNonGoal:
		if c.Contract == nil || !c.Contract.IsNonGoal(d.NonGoalID) {
			return "no numbered non-goal " + d.NonGoalID + " in the contract", nil
		}
		return "", nil
	}
	return "unknown dispute kind " + d.Kind, nil
}

// AcceptDispute reports whether the engine accepts a dispute (CheckDispute).
func AcceptDispute(d Dispute, c *AdmitContext) bool {
	reason, u := CheckDispute(d, c)
	return reason == "" && u == nil
}

// CheckDispute refuses a dispute of anything but an open blocker of the
// developer lane: the developer disputes findings on its own code, never the
// architect lane's (plan.md 5.2 rule 7), and a closed or withdrawn finding has
// nothing left to dispute. Otherwise it checks the dispute itself.
func (l *Ledger) CheckDispute(d Dispute, c *AdmitContext) (string, *Unverifiable) {
	e := l.Entry(d.FindingID)
	switch {
	case e == nil:
		return "no finding " + d.FindingID + " in this packet's ledger", nil
	case e.Status != EntryOpen:
		return "finding " + d.FindingID + " is " + e.Status + ", not an open blocker", nil
	case e.Lane != KindCode:
		return "finding " + d.FindingID + " is on the " + e.Lane + " lane; only the developer lane's blockers can be disputed", nil
	}
	return CheckDispute(d, c)
}
