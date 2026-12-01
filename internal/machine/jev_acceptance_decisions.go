package machine

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/decision"
	"github.com/ckanner/flywheel/internal/planning"
	"github.com/ckanner/flywheel/internal/prompts"
)

// evaluateBoundedJEV runs one Go-preauthorized finite multiple-choice semantic
// decision through the configured JEV engine, returning (selection, adopted).
// When JEV is disabled, lacks the required data category, lacks credentials, or
// fails/abstains below threshold, it returns (zero, false) so the caller falls
// back safely to deterministic Go policy.
func (c *Context) evaluateBoundedJEV(id string, category decision.Category, summary string, missing []string, actions []decision.Action, baselineID string) (decision.Selection, bool) {
	j, _ := c.runtimeJEVConfig(nil)
	if j == nil || !slices.Contains(j.AllowedData, category) || (j.Backend != "subscription" && c.decisionOptions(j).APIKey == "") {
		return decision.Selection{}, false
	}
	snap := decision.Snapshot{
		Version: 2,
		ID:      id,
		Identity: decision.Identity{
			TaskID:          firstNonEmpty(c.State.Slug, "task"),
			RunID:           sessionHash(c.TaskDir),
			Revision:        c.revision + 1,
			ContractHash:    sessionHash(summary),
			CandidateHash:   sessionHash(id),
			ObservationHash: sessionHash([]any{id, summary, len(actions)}),
		},
		Facts: []decision.Fact{
			{Category: category, Text: boundedDecisionText(summary, 2048)},
		},
		MissingFacts:        missing,
		Actions:             actions,
		BaselineID:          baselineID,
		SemanticUncertainty: true,
	}
	policy := j.DecisionPolicy()
	opts := c.decisionOptions(j)
	receipt, err := decision.Evaluate(c.decisionContext(), filepath.Join(c.TaskDir, ".investigation", "runtime-decisions"), snap, policy, opts)
	if err != nil {
		return decision.Selection{}, false
	}
	sel := decision.Select(snap, receipt, policy, opts)
	return sel, sel.Adopted
}

// maybeScreenBriefGranularity is JEV decision point #5 (v0.45.0): when a brief
// does not explicitly lock compact or full mode, JEV screens whether the goal
// fits a compact single-unit preparation or requires full system planning.
func (c *Context) maybeScreenBriefGranularity(p *planning.State) {
	if p == nil || p.Brief.DesignGranularity != "" || p.Brief.Mode == "full" || len(p.Designs) > 0 || len(p.Requests) > 0 {
		return
	}
	summary := fmt.Sprintf("Goal: %s\nOriginalRequest: %s\nConstraints: %s",
		p.Brief.Goal, p.Brief.OriginalRequest, strings.Join(p.Brief.Constraints, "; "))
	sel, adopted := c.evaluateBoundedJEV(
		"brief-granularity-"+p.Brief.ID,
		decision.TaskSummary,
		summary,
		[]string{"Task scope granularity (compact single-unit vs full multi-milestone system) is not explicitly specified."},
		[]decision.Action{
			{ID: "system", Kind: decision.Diagnostic, Description: "Use full system design and progressive milestone planning (multi-module, risky, or cross-cutting scope).", BindingHash: sessionHash("granularity-system")},
			{ID: "compact", Kind: decision.Replan, Description: "Use compact single-packet design+plan preparation (localized, low-risk, self-contained change).", BindingHash: sessionHash("granularity-compact")},
		},
		"system",
	)
	if !adopted || sel.ActionID != "compact" {
		return
	}
	reason := firstNonEmpty(sel.Reason, "JEV classified brief as localized compact scope")
	p.Brief.DesignGranularity = "compact"
	p.Brief.GranularityReason = reason
	if len(p.Brief.Evidence) == 0 {
		p.Brief.Evidence = []string{"jev-granularity-screen: " + reason}
	}
	c.Log(fmt.Sprintf("jev brief granularity: selected compact (%s)", reason))
	c.save()
}

// deterministicFinalAcceptanceTier evaluates pure config/spec/state rules for
// Tier 3 System Final Acceptance without making any LLM call.
func (c *Context) deterministicFinalAcceptanceTier() (tier string, decided bool, reason string) {
	switch c.Config.Acceptance.FinalTier {
	case "off":
		return "tier-standard", true, "config acceptance.final-tier=off"
	case "always":
		return "tier-system-final", true, "config acceptance.final-tier=always"
	}
	if c.State != nil && c.State.FinalAcceptance != nil && c.State.FinalAcceptance.Tier == "tier-system-final" {
		return "tier-system-final", true, firstNonEmpty(c.State.FinalAcceptance.TierReason, "persisted tier-system-final state")
	}
	if len(c.Spec.SystemJourneys) > 0 {
		return "tier-system-final", true, "spec declares system-journeys"
	}
	if c.Spec.LiveAcceptance != nil && c.Spec.LiveAcceptance.Mode == "required" {
		return "tier-system-final", true, "spec declares required live-acceptance"
	}
	if len(c.Spec.Milestones) <= 1 && c.quick() {
		return "tier-standard", true, "quick single-milestone workflow"
	}
	if !c.Config.JEV.Enabled {
		if c.Spec.LiveAcceptance != nil && c.Spec.LiveAcceptance.Mode != "none" && c.Spec.LiveAcceptance.Server != nil {
			return "tier-system-final", true, "spec declares runnable live-acceptance server"
		}
		return "tier-standard", true, "default tier-standard (no system-journeys or JEV escalation)"
	}
	return "", false, ""
}

// finalAcceptanceSatisfied reports whether Tier 3 System Final Acceptance is
// either already passed or deterministically not required. When allowUndecided
// is false (used by milestone-accept on the last milestone), an undecided JEV
// task returns false so the main loop executes runFinalAcceptance() instead of
// skipping Stage 3.
func (c *Context) finalAcceptanceSatisfied(allowUndecided bool) bool {
	if c.State != nil && c.State.FinalAcceptance != nil && c.State.FinalAcceptance.Status == "passed" {
		return true
	}
	tier, decided, _ := c.deterministicFinalAcceptanceTier()
	if !decided {
		return allowUndecided
	}
	return tier != "tier-system-final"
}

// selectFinalAcceptanceTier is JEV decision point #6 (v0.45.0): decides whether
// the task requires Tier 3 System Final Acceptance after the final milestone
// closes, eliminating magic milestone-count thresholds.
func (c *Context) selectFinalAcceptanceTier() (tier string, reason string) {
	if t, decided, r := c.deterministicFinalAcceptanceTier(); decided {
		return t, r
	}
	msTitles := make([]string, 0, len(c.Spec.Milestones))
	for _, m := range c.Spec.Milestones {
		msTitles = append(msTitles, m.ID+":"+m.Title)
	}
	summary := fmt.Sprintf("Spec: %s\nGoal: %s\nMilestones (%d): %s\nRequirements (%d)\nLiveAcceptance: %v",
		c.Spec.Title, c.Spec.Goal, len(c.Spec.Milestones), strings.Join(msTitles, "; "), len(c.Spec.Requirements), c.Spec.LiveAcceptance != nil)
	sel, adopted := c.evaluateBoundedJEV(
		"final-acceptance-tier-"+c.State.Slug,
		decision.TaskSummary,
		summary,
		[]string{"Determine whether full-system cross-milestone final acceptance (L3 + L4 + System Judge) is warranted."},
		[]decision.Action{
			{ID: "tier-system-final", Kind: decision.Diagnostic, Description: "Run Tier 3 System Final Acceptance: full-system L3 + L4 live runtime/GUI verification + System Final Judge across all Spec requirements.", BindingHash: sessionHash("tier-system-final")},
			{ID: "tier-standard", Kind: decision.Replan, Description: "Milestone-level gates and judges are sufficient; close task directly without an extra system-wide final pass.", BindingHash: sessionHash("tier-standard")},
		},
		"tier-standard",
	)
	if adopted && sel.ActionID == "tier-system-final" {
		return "tier-system-final", firstNonEmpty(sel.Reason, "JEV selected Tier 3 system final acceptance")
	}
	if adopted && sel.ActionID == "tier-standard" {
		return "tier-standard", firstNonEmpty(sel.Reason, "JEV selected standard milestone completion")
	}
	if c.Spec.LiveAcceptance != nil && c.Spec.LiveAcceptance.Mode != "none" && c.Spec.LiveAcceptance.Server != nil {
		return "tier-system-final", "spec declares runnable live-acceptance server"
	}
	return "tier-standard", "default tier-standard (no system-journeys or JEV escalation)"
}

// selectL4Applicability is JEV decision point #7 (v0.45.0): determines whether
// L4 Live Runtime & GUI Acceptance (managed server + LCU 0.5.1) applies to a
// milestone or final acceptance scope.
func (c *Context) selectL4Applicability(scope string, milestone *contract.Milestone) (bool, string) {
	if c.Config.Acceptance.LiveMode == "off" {
		return false, "config acceptance.live-mode=off"
	}
	if c.Spec.LiveAcceptance != nil && c.Spec.LiveAcceptance.Mode == "none" {
		return false, "spec live-acceptance.mode=none"
	}
	if c.Spec.LiveAcceptance != nil && c.Spec.LiveAcceptance.Mode == "required" {
		return true, "spec live-acceptance.mode=required"
	}
	if c.Config.Acceptance.LiveMode == "required" {
		return true, "config acceptance.live-mode=required"
	}
	// Auto mode requires either a spec live-acceptance server or an explicit live-verify binding + runnable server.
	if c.Spec.LiveAcceptance == nil || c.Spec.LiveAcceptance.Server == nil {
		return false, "no runnable spec live-acceptance server configured"
	}
	scopeDesc := scope
	if milestone != nil {
		scopeDesc = milestone.ID + " " + milestone.Title
	}
	summary := fmt.Sprintf("Scope: %s\nSpec: %s\nGoal: %s\nServer: %s\nJourneys: %d",
		scopeDesc, c.Spec.Title, c.Spec.Goal, c.Spec.LiveAcceptance.Server.ReadyURL, len(c.Spec.LiveAcceptance.Journeys))
	sel, adopted := c.evaluateBoundedJEV(
		"l4-applicability-"+scope,
		decision.TaskSummary,
		summary,
		[]string{"Decide whether live browser/desktop L4 verification applies to this scope."},
		[]decision.Action{
			{ID: "l4-run", Kind: decision.Diagnostic, Description: "Run L4 Live Acceptance (managed server + LCU browser/desktop probe + screenshot archival) for this scope.", BindingHash: sessionHash("l4-run")},
			{ID: "l4-not-applicable", Kind: decision.Replan, Description: "Scope has no live UI/runtime surface requiring L4; skip L4 and rely on L2/L3 + Judge.", BindingHash: sessionHash("l4-not-applicable")},
		},
		"l4-run",
	)
	if adopted {
		return sel.ActionID == "l4-run", firstNonEmpty(sel.Reason, "JEV selected "+sel.ActionID)
	}
	return true, "spec declares runnable live-acceptance server"
}

// triageRemediation is JEV decision point #8 (v0.45.0): when a milestone or
// system final acceptance gate/judge fails with open blocking findings and
// convergence allows continuation, JEV routes to targeted-fix-packet,
// milestone-replan, or escalate-human.
func (c *Context) triageRemediation(scope string, findings []prompts.RemediationFinding, round int) (action string, reason string) {
	lines := make([]string, 0, len(findings))
	for _, f := range findings {
		if f.Status == "resolved" || f.Severity == "minor" {
			continue
		}
		lines = append(lines, fmt.Sprintf("[%s/%s/%s] %s: %s (fix: %s)", f.ID, f.Severity, f.Category, f.Target, f.Evidence, f.Fix))
	}
	summary := fmt.Sprintf("Scope: %s (remediation round %d)\nOpen blocking findings (%d):\n%s",
		scope, round, len(lines), strings.Join(lines, "\n"))
	actions := []decision.Action{
		{ID: "targeted-fix-packet", Kind: decision.Repair, Description: "Generate a minimal standard FIX packet (MXX-FIX-NN / FINAL-FIX-NN) to fix localized missing requirements, bugs, or visual defects.", BindingHash: sessionHash("targeted-fix-packet")},
		{ID: "rerun-verification", Kind: decision.Repair, Description: "Re-run Gate/L4/Judge without modifying code when findings reflect transient verification environment/session faults or missing receipts rather than product bugs.", BindingHash: sessionHash("rerun-verification")},
		{ID: "escalate-human", Kind: decision.Replan, Description: "Escalate immediately to human inbox because findings indicate requirement ambiguity, external blockers, or unresolvable policy conflicts.", BindingHash: sessionHash("escalate-human")},
	}
	if scope != "FINAL" {
		actions = append(actions, decision.Action{
			ID:          "milestone-replan",
			Kind:        decision.Replan,
			Description: "Reopen milestone planning because findings show cross-packet architectural or contract conflicts.",
			BindingHash: sessionHash("milestone-replan"),
		})
	}
	sel, adopted := c.evaluateBoundedJEV(
		fmt.Sprintf("remediation-triage-%s-r%d", scope, round),
		decision.DiagnosticFacts,
		summary,
		[]string{"Choose the lowest-risk remediation route for open acceptance findings."},
		actions,
		"targeted-fix-packet",
	)
	if adopted && (sel.ActionID == "targeted-fix-packet" || sel.ActionID == "rerun-verification" || sel.ActionID == "milestone-replan" || sel.ActionID == "escalate-human") {
		return sel.ActionID, firstNonEmpty(sel.Reason, "JEV selected "+sel.ActionID)
	}
	return "targeted-fix-packet", "default convergence-driven targeted remediation packet"
}
