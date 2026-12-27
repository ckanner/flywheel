package converge

// Closure statuses of a test-strength finding.
const (
	CloseClosed           = "closed"
	CloseStillOpen        = "still-open"
	CloseReturnToReviewer = "return-to-reviewer"
	// CloseUnverifiable: the check does not run to completion and pass on an
	// untouched copy of the candidate; nothing is concluded (Baseline).
	CloseUnverifiable = "unverifiable"
)

// HunkResult is one hunk of a mutation applied and checked on its own.
type HunkResult struct {
	Index   int  `json:"index"` // 1-based, in patch order
	Applied bool `json:"applied"`
	Ran     bool `json:"ran"`
	Passed  bool `json:"passed"` // the check still passed: this hunk was not caught
}

// CloseResult is the engine's closure verdict on a test-strength finding.
type CloseResult struct {
	Status string         `json:"status"`
	Whole  MutationResult `json:"whole"`
	Hunks  []HunkResult   `json:"hunks,omitempty"`
	// Uncaught lists the hunk indexes whose check still passed; 0 stands for
	// the whole patch. It goes into the repair feedback.
	Uncaught     []int         `json:"uncaught,omitempty"`
	Note         string        `json:"note,omitempty"`
	Unverifiable *Unverifiable `json:"unverifiable,omitempty"`
}

// CloseMutation decides whether a test-strength finding closes on the current
// candidate, regardless of what the reviewer reported (plan.md 5.1). The whole
// patch runs first; when it has several hunks (files count separately) each
// hunk then runs on its own. It closes only if the whole patch and every hunk
// are caught. A patch or hunk that no longer applies, or cannot be run, goes
// back to the reviewer for a new mutation or a withdrawal, which does not
// count as a developer round. A check that does not hold on an untouched copy
// of the candidate decides nothing: the result is CloseUnverifiable.
func CloseMutation(m Mutation, c *AdmitContext) CloseResult {
	c = facts(c)
	whole, note := runMutation(m, c)
	r := CloseResult{Whole: whole, Note: note}
	if u := unverifiable(m.Cmd, whole.Baseline); note == "" && u != nil {
		r.Status, r.Unverifiable = CloseUnverifiable, u
		return r
	}
	switch {
	case note != "" || !whole.Applied || !whole.Ran:
		r.Status = CloseReturnToReviewer
		return r
	case whole.Passed:
		r.Status, r.Uncaught = CloseStillOpen, []int{0}
		return r
	}
	hunks := SplitHunks(m.Patch)
	if len(hunks) > 1 {
		for i, h := range hunks {
			res := c.RunMutation(Mutation{Patch: h, Cmd: m.Cmd})
			if u := unverifiable(m.Cmd, res.Baseline); u != nil {
				r.Status, r.Unverifiable, r.Hunks = CloseUnverifiable, u, nil
				return r
			}
			r.Hunks = append(r.Hunks, HunkResult{Index: i + 1, Applied: res.Applied, Ran: res.Ran, Passed: res.Passed})
		}
	}
	for _, h := range r.Hunks {
		if !h.Applied || !h.Ran {
			r.Status = CloseReturnToReviewer
			return r
		}
	}
	for _, h := range r.Hunks {
		if h.Passed {
			r.Uncaught = append(r.Uncaught, h.Index)
		}
	}
	if len(r.Uncaught) > 0 {
		r.Status = CloseStillOpen
		return r
	}
	r.Status = CloseClosed
	return r
}
