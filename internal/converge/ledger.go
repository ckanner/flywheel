package converge

import (
	"fmt"
	"sort"
	"strings"
)

// Scope is where finding IDs are valid: one artifact (a packet, a plan) in one
// milestone (plan.md 5.2 "编号只在一份产物、一个里程碑之内有效"). The same ID in
// another scope is another finding, never a recurrence. One Ledger serves one
// scope.
type Scope struct {
	Artifact  string `json:"artifact"`
	Milestone string `json:"milestone,omitempty"`
}

// Entry statuses.
const (
	EntryOpen      = "open"
	EntryClosed    = "closed"
	EntryWithdrawn = "withdrawn"
)

// Entry is one admitted finding of the scope.
type Entry struct {
	ReproKept    bool   `json:"repro-kept,omitempty"`
	ID           string `json:"id"`
	Lane         string `json:"lane"`
	Finding      Finding
	TestStrength bool   `json:"test-strength,omitempty"`
	TestDefect   bool   `json:"test-defect,omitempty"`
	Status       string `json:"status"`
	EverClosed   bool   `json:"ever-closed,omitempty"`
	OpenedRound  int    `json:"opened-round"` // lane round it was last admitted in
	// Mutation is the recorded mutation a test-strength finding closes on;
	// a reviewer may replace it only when it no longer applies.
	Mutation *Mutation `json:"mutation,omitempty"`
	// Latest is the most recent still-open report, LastClose the most recent
	// engine closure run: repair feedback uses these, not the first version.
	Latest         *CarriedStatus `json:"latest,omitempty"`
	LastClose      *CloseResult   `json:"last-close,omitempty"`
	WithdrawReason string         `json:"withdraw-reason,omitempty"`
}

// LaneState is one lane's history: the developer lane and the architect lane
// of a packet each have their own rounds and their own escalation.
type LaneState struct {
	Rounds    []Round            `json:"rounds"`
	Decisions []ProgressDecision `json:"decisions"`
	Escalated bool               `json:"escalated,omitempty"`
}

// Options configure a ledger. ExpectedRounds applies to the main lane only:
// architect rounds are counted separately (plan.md 5.4).
type Options struct {
	Main           string `json:"main"`
	ExpectedRounds int    `json:"expected-rounds,omitempty"`
	ChurnWindow    int    `json:"churn-window,omitempty"`
}

// DistinctUse records one finding that declared distinct-from, so statistics
// can tell whether reviewers use it to dodge merges (decided by the user on
// 2026-12-07). Waived names the earlier findings on the same target and
// criterion when the finding was raised; Matched says distinct-from named one
// of them, which is what lifted the suspected-rename return.
type DistinctUse struct {
	Lane     string   `json:"lane"`
	Round    int      `json:"round"` // the lane round the finding was raised in
	ID       string   `json:"id"`
	From     string   `json:"from"`
	Waived   []string `json:"waived,omitempty"`
	Matched  bool     `json:"matched,omitempty"`
	Admitted bool     `json:"admitted,omitempty"`
}

// Ledger is the per-scope record of findings and lanes. The zero value is an
// empty ledger with no options; a nil *Ledger has no entries and processes
// nothing.
type Ledger struct {
	Scope    Scope                 `json:"scope"`
	Options  Options               `json:"options"`
	Entries  []*Entry              `json:"entries"`
	Lanes    map[string]*LaneState `json:"lanes"`
	Distinct []DistinctUse         `json:"distinct,omitempty"`
	// Reviews counts the receipts judged in this scope (each one a round of
	// one or more lanes): the admission threshold counts these (R11).
	Reviews int `json:"reviews,omitempty"`
}

// ReviewCount is the scope's judged receipts so far. A ledger saved before
// Reviews was kept has at least as many as its longest lane; a nil ledger
// has none.
func (l *Ledger) ReviewCount() int {
	if l == nil {
		return 0
	}
	n := l.Reviews
	for _, ls := range l.Lanes {
		if ls != nil {
			n = max(n, len(ls.Rounds))
		}
	}
	return n
}

// NewLedger starts an empty ledger.
func NewLedger(s Scope, o Options) *Ledger {
	return &Ledger{Scope: s, Options: o, Lanes: map[string]*LaneState{}}
}

// Entry returns the entry with id, or nil.
func (l *Ledger) Entry(id string) *Entry {
	if l == nil {
		return nil
	}
	for _, e := range l.Entries {
		if e != nil && e.ID == id {
			return e
		}
	}
	return nil
}

func (l *Ledger) lane(k string) *LaneState {
	if l.Lanes == nil {
		l.Lanes = map[string]*LaneState{}
	}
	if l.Lanes[k] == nil {
		l.Lanes[k] = &LaneState{}
	}
	return l.Lanes[k]
}

// Open lists the open entries, in admission order.
func (l *Ledger) Open() []*Entry {
	if l == nil {
		return nil
	}
	var out []*Entry
	for _, e := range l.Entries {
		if e != nil && e.Status == EntryOpen {
			out = append(out, e)
		}
	}
	return out
}

// Return reason codes. A returned receipt changes nothing and is not a round.
const (
	ReturnCarriedMissing    = "carried-missing"
	ReturnCarriedDuplicate  = "carried-duplicate"
	ReturnCarriedStatus     = "carried-invalid-status"
	ReturnWithdrawNoReason  = "withdrawn-without-reason"
	ReturnStillOpenNoReason = "still-open-without-unresolved"
	ReturnStillOpenNoProof  = "still-open-without-evidence"
	ReturnResolutionNoProof = "resolved-without-evidence"
	ReturnMutationStale     = "mutation-not-applicable"
	ReturnSuspectedRename   = "suspected-rename"
	ReturnIDReused          = "id-reused-while-open"
	ReturnFindingWithoutID  = "finding-without-id"
)

// ReturnReason is one reason a receipt goes back to the reviewer.
type ReturnReason struct {
	ID     string `json:"id"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// CarriedOutcome is the engine's verdict on one blocker left by the previous round.
type CarriedOutcome struct {
	ID           string       `json:"id"`
	Lane         string       `json:"lane"`
	TestStrength bool         `json:"test-strength,omitempty"`
	Reported     string       `json:"reported,omitempty"` // "" when the receipt missed it
	Close        *CloseResult `json:"close,omitempty"`
	Final        string       `json:"final"` // closed | still-open | withdrawn
	// EngineOverrode: the engine's mutation run decided against the report.
	EngineOverrode bool           `json:"engine-overrode,omitempty"`
	Report         *CarriedStatus `json:"report,omitempty"`
	// ReplacedMutation is the reviewer's new mutation, adopted because the
	// recorded one no longer applies.
	ReplacedMutation *Mutation `json:"replaced-mutation,omitempty"`
}

// NewOutcome is the verdict on one finding raised this round.
type NewOutcome struct {
	Finding   Finding   `json:"finding"`
	Lane      string    `json:"lane"`
	Admission Admission `json:"admission"`
	Recurred  bool      `json:"recurred,omitempty"`
}

// Advice is one item listed for the user at delivery.
type Advice struct {
	ID     string `json:"id"`
	Source string `json:"source"` // written | downgraded | overruled-still-open
	Text   string `json:"text"`
}

// ReviewInput is one receipt with the facts of the round it closes.
type ReviewInput struct {
	Receipt ReviewReceipt
	// Context holds the shared facts; the ledger fills RoundN, Kind and
	// Changes per lane.
	Context     AdmitContext
	Changes     map[string]Changes // per lane, computed by the engine
	CandidateID string
}

// ErrNoLedger is ReviewResult.Error when Review is called on a nil ledger.
const ErrNoLedger = "no ledger for this scope: nothing was checked or applied"

// ReviewResult is what processing one receipt produced.
type ReviewResult struct {
	// Error is an engine-side fault: the receipt was not processed and must
	// not go back to the reviewer.
	Error     string                      `json:"error,omitempty"`
	Returned  bool                        `json:"returned"`
	Reasons   []ReturnReason              `json:"reasons,omitempty"`
	Carried   []CarriedOutcome            `json:"carried"`
	New       []NewOutcome                `json:"new"`
	Advice    []Advice                    `json:"advice,omitempty"`
	Rounds    map[string]Round            `json:"rounds,omitempty"`
	Decisions map[string]ProgressDecision `json:"decisions,omitempty"`
	Distinct  []DistinctUse               `json:"distinct,omitempty"`
	// Unverifiable lists the checks this receipt needed that do not run to
	// completion and pass on an untouched copy of the candidate: the checking
	// facility is broken. The receipt is not judged: the ledger is unchanged,
	// no round is recorded, and it does not go back to the reviewer (plan.md
	// 5.1 "引擎只认它核对得了的"). The engine keeps it for when the facility
	// is repaired and asks the user.
	Unverifiable []Unverifiable `json:"unverifiable,omitempty"`
}

func (l *Ledger) contextFor(in ReviewInput, kind string) *AdmitContext {
	c := in.Context
	c.Kind = kind
	// Read without creating the lane: a receipt that is returned or not
	// judged leaves the ledger exactly as it was.
	c.RoundN = 1
	if ls := l.Lanes[kind]; ls != nil {
		c.RoundN = len(ls.Rounds) + 1
	}
	c.ScopeReview = l.ReviewCount() + 1
	c.Changes = in.Changes[kind]
	c.WalkthroughUsed = false
	return &c
}

// Review processes one receipt. Receipt completeness, test-strength closure
// and suspected renames are checked first; any problem returns the receipt to
// the reviewer, changes nothing and is not a round (plan.md 5.1, 5.2). A check
// the receipt needs that does not hold on an untouched copy of the candidate
// outranks everything: the receipt is not judged at all (Unverifiable). Then
// the carried statuses and new findings are applied and each lane with
// blockers before or after records a round and gets its progress decision; a
// receipt that touches no lane is a round of the main lane.
func (l *Ledger) Review(in ReviewInput) ReviewResult {
	var res ReviewResult
	if l == nil {
		res.Error = ErrNoLedger
		return res
	}
	ctx := map[string]*AdmitContext{}
	laneCtx := func(kind string) *AdmitContext {
		if ctx[kind] == nil {
			ctx[kind] = l.contextFor(in, kind)
		}
		return ctx[kind]
	}
	back := func(id, code, detail string) {
		res.Reasons = append(res.Reasons, ReturnReason{ID: id, Code: code, Detail: detail})
	}
	got := map[string]CarriedStatus{}
	for _, c := range in.Receipt.Carried {
		if _, dup := got[c.ID]; dup {
			back(c.ID, ReturnCarriedDuplicate, "")
		}
		got[c.ID] = c
	}
	for _, e := range l.Open() {
		c, ok := got[e.ID]
		out := CarriedOutcome{ID: e.ID, Lane: e.Lane, TestStrength: e.TestStrength}
		if ok {
			rep := c
			out.Reported, out.Report = c.Status, &rep
		}
		switch {
		case !ok:
			back(e.ID, ReturnCarriedMissing, "every blocker left open must be reported")
		case c.Status != StatusResolved && c.Status != StatusStillOpen && c.Status != StatusWithdrawn:
			back(e.ID, ReturnCarriedStatus, c.Status)
		case c.Status == StatusWithdrawn && strings.TrimSpace(c.Reason) == "":
			back(e.ID, ReturnWithdrawNoReason, "a withdrawal needs its reason")
		case c.Status == StatusWithdrawn:
			out.Final = EntryWithdrawn
		case c.Status == StatusStillOpen && e.TestStrength:
			// The engine's rerun decides closure and the uncaught patch or
			// hunks are the developer's feedback: no explanation or quote is
			// required (decided by the user on 2026-12-07).
		case c.Status == StatusStillOpen && strings.TrimSpace(c.Unresolved) == "":
			back(e.ID, ReturnStillOpenNoReason, "say which point of the original finding is still unresolved; if all of it is fixed and you see a different problem, report this one resolved and raise the other under a new ID")
		case c.Status == StatusStillOpen && !carriedProof(c.Evidence, laneCtx(e.Lane)):
			back(e.ID, ReturnStillOpenNoProof, "a still-open report needs this round's evidence")
		}
		switch {
		case out.Final == EntryWithdrawn:
		case e.TestStrength:
			l.closeTestStrength(e, c, ok, &out, laneCtx(e.Lane), back)
		case ok && c.Status == StatusResolved:
			ctx := laneCtx(e.Lane)
			switch {
			case e.ReproKept:
				out.Close = keptClosure(e, ctx)
				if out.Close.Status == CloseClosed {
					out.Final = EntryClosed
				} else {
					out.EngineOverrode = true
				}
			case !carriedProof(c.Evidence, ctx):
				back(e.ID, ReturnResolutionNoProof, "quote the current candidate and explain the fix")
			default:
				out.Final = EntryClosed
			}
		}
		if out.Final == "" {
			out.Final = StatusStillOpen // still open, or provisional while the receipt goes back
		}
		if out.EngineOverrode && out.Final == EntryClosed && strings.TrimSpace(c.Unresolved) != "" {
			res.Advice = append(res.Advice, Advice{ID: e.ID, Source: "overruled-still-open", Text: c.Unresolved})
		}
		res.Carried = append(res.Carried, out)
	}
	for _, f := range in.Receipt.Findings {
		if f.ID == "" {
			back("", ReturnFindingWithoutID, "")
			continue
		}
		if old := l.Entry(f.ID); old != nil && old.Status == EntryOpen {
			back(f.ID, ReturnIDReused, "an open blocker is reported in carried, not raised again")
			continue
		}
		lane := Route(f.Target, in.Context.Contract, l.Options.Main)
		n := NewOutcome{Finding: f, Lane: lane, Admission: AdmitFinding(f, laneCtx(lane))}
		if !n.Admission.Admitted {
			src := "written"
			if n.Admission.Downgrade != nil {
				src = "downgraded"
			}
			res.Advice = append(res.Advice, Advice{ID: f.ID, Source: src, Text: adviceText(f)})
		} else if old := l.Entry(f.ID); old != nil && old.Status == EntryClosed {
			n.Recurred = true
		} else if prev := l.renameHint(f); prev != "" {
			back(f.ID, ReturnSuspectedRename, fmt.Sprintf("same target and criterion as %s: report it under that ID, or set distinct-from to one of them if it is a different problem", prev))
		}
		res.New = append(res.New, n)
	}
	if us := unverifiedChecks(res); len(us) > 0 {
		return ReviewResult{Unverifiable: us, Carried: res.Carried, New: res.New}
	}
	if len(res.Reasons) > 0 {
		res.Returned = true
		return res
	}
	mark := len(l.Distinct)
	res.Rounds, res.Decisions = l.apply(res.Carried, res.New, in.Changes, in.CandidateID)
	res.Distinct = append([]DistinctUse(nil), l.Distinct[mark:]...)
	return res
}

// closeTestStrength runs the engine closure. The engine decides, whatever the
// reviewer reported (plan.md 5.1 "引擎和评审说法相反时，以引擎为准").
// An entry without a recorded mutation (possible only in a ledger built or
// loaded by hand) is treated like one whose mutation no longer applies.
func (l *Ledger) closeTestStrength(e *Entry, c CarriedStatus, reported bool, out *CarriedOutcome, ctx *AdmitContext, back func(string, string, string)) {
	cr := CloseResult{Status: CloseReturnToReviewer, Note: "no mutation is recorded for this finding"}
	if e.Mutation != nil {
		cr = CloseMutation(*e.Mutation, ctx)
	}
	if cr.Status == CloseUnverifiable {
		// Nothing is concluded on a broken facility: Review does not judge
		// the receipt (ReviewResult.Unverifiable).
		out.Close, out.Final = &cr, StatusStillOpen
		return
	}
	if cr.Status == CloseReturnToReviewer && reported && c.Mutation != nil {
		cr = CloseMutation(*c.Mutation, ctx)
		if cr.Status == CloseClosed || cr.Status == CloseStillOpen {
			m := *c.Mutation
			out.ReplacedMutation = &m
		}
	}
	out.Close = &cr
	switch cr.Status {
	case CloseUnverifiable:
		out.Final = StatusStillOpen
		return
	case CloseReturnToReviewer:
		detail := "the recorded mutation (or one of its hunks) no longer applies or cannot run: give a new mutation in this carried entry, or withdraw with a reason"
		if cr.Note != "" {
			detail += " (" + cr.Note + ")"
		}
		back(e.ID, ReturnMutationStale, detail)
		return
	case CloseClosed:
		out.Final = EntryClosed
	default:
		out.Final = StatusStillOpen
	}
	out.EngineOverrode = reported && ((c.Status == StatusResolved && out.Final == StatusStillOpen) || (c.Status == StatusStillOpen && out.Final == EntryClosed))
}

// unverifiedChecks lists, once per command, the checks of a receipt's
// closures and admissions that did not hold on an untouched copy.
func unverifiedChecks(res ReviewResult) []Unverifiable {
	var out []Unverifiable
	seen := map[string]bool{}
	add := func(u *Unverifiable) {
		if u != nil && !seen[u.Cmd] {
			seen[u.Cmd] = true
			out = append(out, *u)
		}
	}
	for _, c := range res.Carried {
		if c.Close != nil {
			add(c.Close.Unverifiable)
		}
	}
	for _, n := range res.New {
		add(n.Admission.Unverifiable)
	}
	return out
}

// Check every cited item against this candidate, including when a reviewer
// changes its mind. Never close an issue solely on a reported status.
func carriedProof(ev []Evidence, c *AdmitContext) bool {
	reason, _ := CheckEvidence(Finding{Evidence: ev}, c)
	return reason == ""
}

func keptClosure(e *Entry, c *AdmitContext) *CloseResult {
	r := e.Finding.Repro
	if r == nil || c.RunKept == nil {
		return &CloseResult{Status: CloseUnverifiable, Unverifiable: &Unverifiable{Cmd: e.ID, Output: "missing regression runner or original test"}}
	}
	b := c.RunKept(e.ID, *r)
	if !b.Ran {
		return &CloseResult{Status: CloseUnverifiable, Unverifiable: unverifiable(r.Cmd, b)}
	}
	if !b.Passed {
		return &CloseResult{Status: CloseStillOpen, Note: b.Output}
	}
	return &CloseResult{Status: CloseClosed}
}

// renameCandidates lists earlier findings with the same target and criterion
// but a different ID (plan.md 5.2 "认定同一个问题").
func (l *Ledger) renameCandidates(f Finding) []string {
	key := renameKey(f)
	if key == "" {
		return nil
	}
	var same []string
	for _, e := range l.Entries {
		if e != nil && e.ID != f.ID && renameKey(e.Finding) == key {
			same = append(same, e.ID)
		}
	}
	return same
}

// renameHint returns the IDs to name in a suspected-rename return, or "" when
// there are none or the finding declares itself distinct from one of them
// (in its first receipt already, or answering the hint).
func (l *Ledger) renameHint(f Finding) string {
	same := l.renameCandidates(f)
	if contains(same, f.DistinctFrom) {
		return ""
	}
	return strings.Join(same, ", ")
}

func renameKey(f Finding) string {
	where := f.Target.Path
	if where == "" {
		where = f.Target.Section
	}
	if where == "" || f.Basis.CriterionID == "" {
		return ""
	}
	return where + "\x00" + f.Basis.CriterionID
}

func adviceText(f Finding) string {
	if f.Fix != "" {
		return f.Fix
	}
	return f.Target.Path + f.Target.Section
}

// Commit applies externally established facts: every open entry needs exactly
// one carried outcome with a final status, and every new outcome a lane. It
// is the same bookkeeping Review uses, for callers that already know the facts
// (for example a replay of history). An admitted test-strength finding needs
// its mutation, which later closure runs on.
func (l *Ledger) Commit(carried []CarriedOutcome, news []NewOutcome, changes map[string]Changes, candidate string) (map[string]Round, map[string]ProgressDecision, error) {
	if l == nil {
		return nil, nil, fmt.Errorf("converge: %s", ErrNoLedger)
	}
	seen := map[string]bool{}
	for _, c := range carried {
		e := l.Entry(c.ID)
		switch {
		case e == nil || e.Status != EntryOpen:
			return nil, nil, fmt.Errorf("converge: %s is not open", c.ID)
		case seen[c.ID]:
			return nil, nil, fmt.Errorf("converge: %s reported twice", c.ID)
		case c.Final != EntryClosed && c.Final != StatusStillOpen && c.Final != EntryWithdrawn:
			return nil, nil, fmt.Errorf("converge: %s has final status %q", c.ID, c.Final)
		}
		seen[c.ID] = true
	}
	for _, e := range l.Open() {
		if !seen[e.ID] {
			return nil, nil, fmt.Errorf("converge: open blocker %s has no outcome", e.ID)
		}
	}
	for _, n := range news {
		if n.Lane == "" || n.Finding.ID == "" {
			return nil, nil, fmt.Errorf("converge: new finding %q without lane", n.Finding.ID)
		}
		if n.Admission.Admitted && n.Admission.TestStrength && n.Finding.Mutation == nil {
			return nil, nil, fmt.Errorf("converge: test-strength finding %s without mutation", n.Finding.ID)
		}
	}
	r, d := l.apply(carried, news, changes, candidate)
	return r, d, nil
}

func (l *Ledger) apply(carried []CarriedOutcome, news []NewOutcome, changes map[string]Changes, candidate string) (map[string]Round, map[string]ProgressDecision) {
	before := map[string][]string{}
	for _, e := range l.Open() {
		before[e.Lane] = append(before[e.Lane], e.ID)
	}
	rounds := map[string]*Round{}
	round := func(kind string) *Round {
		if rounds[kind] == nil {
			ch := changes[kind]
			rounds[kind] = &Round{N: len(l.lane(kind).Rounds) + 1, Kind: kind, CandidateID: candidate,
				Changed: ch.Changed, ChangedLines: ch.Lines, OpenBefore: before[kind]}
		}
		return rounds[kind]
	}
	for kind := range before {
		round(kind)
	}
	for _, c := range carried {
		e := l.Entry(c.ID)
		r := round(e.Lane)
		switch c.Final {
		case EntryClosed:
			e.Status, e.EverClosed = EntryClosed, true
			r.Closed = append(r.Closed, e.ID)
		case EntryWithdrawn:
			e.Status = EntryWithdrawn
			if c.Report != nil {
				e.WithdrawReason = c.Report.Reason
			}
			r.Withdrawn = append(r.Withdrawn, e.ID)
		default:
			e.Latest = nil
			if c.Report != nil && c.Report.Status == StatusStillOpen {
				rep := *c.Report
				e.Latest = &rep
			}
			r.StillOpen = append(r.StillOpen, e.ID)
		}
		if c.ReplacedMutation != nil {
			m := *c.ReplacedMutation
			e.Mutation = &m
		}
		e.LastClose = c.Close
	}
	waived := make([][]string, len(news))
	for i, n := range news {
		if n.Finding.DistinctFrom != "" {
			waived[i] = l.renameCandidates(n.Finding)
		}
	}
	var downs = map[string][]Downgrade{}
	for i, n := range news {
		if n.Finding.DistinctFrom != "" {
			rn := 1
			if ls := l.Lanes[n.Lane]; ls != nil {
				rn = len(ls.Rounds) + 1
			}
			l.Distinct = append(l.Distinct, DistinctUse{Lane: n.Lane, Round: rn, ID: n.Finding.ID, From: n.Finding.DistinctFrom,
				Waived: waived[i], Matched: contains(waived[i], n.Finding.DistinctFrom), Admitted: n.Admission.Admitted})
		}
		if !n.Admission.Admitted {
			if n.Admission.Downgrade != nil {
				downs[n.Lane] = append(downs[n.Lane], *n.Admission.Downgrade)
			}
			continue
		}
		r := round(n.Lane)
		e := l.Entry(n.Finding.ID)
		if e == nil {
			e = &Entry{ID: n.Finding.ID}
			l.Entries = append(l.Entries, e)
		}
		e.Lane, e.Finding, e.Status, e.OpenedRound = n.Lane, n.Finding, EntryOpen, r.N
		e.TestStrength, e.TestDefect = n.Admission.TestStrength, n.Admission.TestDefect
		e.ReproKept = n.Admission.ReproKept || n.Admission.Via == ViaRepro
		e.Latest, e.LastClose, e.WithdrawReason, e.Mutation = nil, nil, "", nil
		if n.Finding.Mutation != nil {
			m := *n.Finding.Mutation
			e.Mutation = &m
		}
		if n.Recurred {
			r.Recurred = append(r.Recurred, e.ID)
			continue
		}
		r.NewAdmitted = append(r.NewAdmitted, e.ID)
		if n.Admission.OnChanged {
			r.NewOnChanged = append(r.NewOnChanged, e.ID)
		}
		if n.Admission.ReproDropped != "" {
			r.ReprosDropped = append(r.ReprosDropped, Downgrade{ID: e.ID, Reason: "repro-not-kept", Note: n.Admission.ReproDropped})
		}
	}
	// A judged receipt is always a round. One that carried nothing and had
	// nothing admitted (a clean first review, or advice only) touches no
	// lane, so it is the main lane's round, and passes: a scope reviewed and
	// found clean is told apart from one never reviewed (step1c fix 2).
	if len(rounds) == 0 && l.Options.Main != "" {
		round(l.Options.Main)
	}
	if len(rounds) > 0 {
		// A receipt the ledger recorded (every one, once the scope has a
		// main lane) is one of the scope's reviews.
		l.Reviews = l.ReviewCount() + 1
	}
	outR := map[string]Round{}
	outD := map[string]ProgressDecision{}
	kinds := make([]string, 0, len(rounds))
	for k := range rounds {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		r := rounds[k]
		r.Downgraded = downs[k]
		ls := l.lane(k)
		ls.Rounds = append(ls.Rounds, *r)
		expected := 0
		if k == l.Options.Main {
			expected = l.Options.ExpectedRounds
		}
		d := EvaluateProgress(ProgressInput{Rounds: ls.Rounds, Escalated: ls.Escalated, ExpectedRounds: expected, ChurnWindow: l.Options.ChurnWindow})
		if d.Action == ActionEscalate {
			ls.Escalated = true
		}
		ls.Decisions = append(ls.Decisions, d)
		outR[k], outD[k] = *r, d
	}
	return outR, outD
}

// Passed reports a scope with no open blocker in any lane.
// A nil ledger has reviewed nothing and does not pass.
func (l *Ledger) Passed() bool { return l != nil && len(l.Open()) == 0 }

// FeedbackItem is one open blocker as the developer (or architect) receives it
// for repair: always the latest review's version (plan.md 5.2 rule 2).
type FeedbackItem struct {
	ID      string  `json:"id"`
	Finding Finding `json:"finding"`
	New     bool    `json:"new,omitempty"` // admitted in the latest round: full text
	// Unresolved and Evidence come from the latest still-open report.
	Unresolved string     `json:"unresolved,omitempty"`
	Evidence   []Evidence `json:"evidence,omitempty"`
	// Mutation and Uncaught: for test-strength, the patch and the parts the
	// checks still let through.
	Mutation *Mutation `json:"mutation,omitempty"`
	Uncaught []int     `json:"uncaught,omitempty"`
}

// Feedback lists the open blockers of a lane in their latest version.
func (l *Ledger) Feedback(lane string) []FeedbackItem {
	if l == nil {
		return nil
	}
	cur := len(l.lane(lane).Rounds)
	var out []FeedbackItem
	for _, e := range l.Open() {
		if e.Lane != lane {
			continue
		}
		it := FeedbackItem{ID: e.ID, Finding: e.Finding, New: e.OpenedRound == cur, Mutation: e.Mutation}
		if e.Latest != nil {
			it.Unresolved, it.Evidence = e.Latest.Unresolved, e.Latest.Evidence
		}
		if e.LastClose != nil {
			it.Uncaught = e.LastClose.Uncaught
		}
		out = append(out, it)
	}
	return out
}
