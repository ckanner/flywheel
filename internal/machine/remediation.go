package machine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/errs"
	"github.com/ckanner/flywheel/internal/fallback"
	"github.com/ckanner/flywheel/internal/imageinput"
	"github.com/ckanner/flywheel/internal/prompts"
	"github.com/ckanner/flywheel/internal/state"
	"github.com/ckanner/flywheel/internal/verify"
	"gopkg.in/yaml.v3"
)

func (c *Context) extractGateFindings(scope string, levels map[string]any) []prompts.RemediationFinding {
	var out []prompts.RemediationFinding
	for _, lvl := range []string{"prepare", "L2", "L3"} {
		raw, ok := levels[lvl]
		if !ok || raw == nil {
			continue
		}
		b, _ := json.Marshal(raw)
		var g struct {
			Pass    bool `json:"pass"`
			Results []struct {
				Cmd      string `json:"cmd"`
				Pass     bool   `json:"pass"`
				ExitCode *int   `json:"exitCode"`
				Stderr   string `json:"stderr"`
			} `json:"results"`
			IdentityError string `json:"identity-error"`
		}
		if json.Unmarshal(b, &g) != nil || g.Pass {
			continue
		}
		src := strings.ToLower(lvl) + "-gate"
		if lvl == "prepare" {
			src = "l2-gate"
		}
		added := 0
		for i, r := range g.Results {
			if r.Pass {
				continue
			}
			added++
			ev := fmt.Sprintf("%s failed: %s", lvl, r.Cmd)
			if r.ExitCode != nil {
				ev += fmt.Sprintf(" (exit %d)", *r.ExitCode)
			}
			if s := strings.TrimSpace(r.Stderr); s != "" {
				ev += ": " + boundedDecisionText(s, 300)
			}
			out = append(out, prompts.RemediationFinding{
				ID:       fmt.Sprintf("%s-%s-%02d", scope, strings.ToUpper(lvl), i+1),
				Source:   src,
				Severity: "blocker",
				Category: "regression",
				Target:   r.Cmd,
				Evidence: ev,
				Fix:      "Fix implementation/tests so gate command passes: " + r.Cmd,
				Status:   "open",
			})
		}
		if added == 0 {
			ev := firstNonEmpty(g.IdentityError, lvl+" gate failed")
			out = append(out, prompts.RemediationFinding{
				ID:       fmt.Sprintf("%s-%s-01", scope, strings.ToUpper(lvl)),
				Source:   src,
				Severity: "blocker",
				Category: "regression",
				Target:   lvl,
				Evidence: ev,
				Fix:      "Resolve " + lvl + " gate failure",
				Status:   "open",
			})
		}
	}
	return out
}

func extractJudgeBlockingFindings(scope, source string, v *prompts.Verdict) []prompts.RemediationFinding {
	if v == nil || v.Verdict == "pass" {
		return nil
	}
	var out []prompts.RemediationFinding
	for _, f := range v.Findings {
		if f.Status == "resolved" || f.Severity == "minor" {
			continue
		}
		if f.Source == "" {
			f.Source = source
		}
		if f.Status == "" {
			f.Status = "open"
		}
		if f.Severity == "" {
			f.Severity = "blocker"
		}
		if isVerificationGapFinding(f) {
			f.Category = "verification-gap"
		}
		out = append(out, f)
	}
	if len(out) > 0 {
		return out
	}
	cat := "behavior-mismatch"
	if v.Verdict == "verification-gap" {
		cat = "verification-gap"
	}
	for i, r := range v.Reasons {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		out = append(out, prompts.RemediationFinding{
			ID:       fmt.Sprintf("%s-J-%02d", scope, i+1),
			Source:   source,
			Severity: "blocker",
			Category: cat,
			Target:   scope,
			Evidence: r,
			Fix:      "Resolve judge finding: " + r,
			Status:   "open",
		})
	}
	return out
}

func remediationRoundFromFindings(round int, findings []prompts.RemediationFinding, at string) (state.RemediationRound, ConvergenceRound) {
	var openB, openM int
	var openIDs, resolvedIDs []string
	for _, f := range findings {
		if f.Status == "resolved" {
			resolvedIDs = append(resolvedIDs, f.ID)
			continue
		}
		if f.Severity == "blocker" {
			openB++
			openIDs = append(openIDs, f.ID)
		} else if f.Severity != "minor" {
			openM++
			openIDs = append(openIDs, f.ID)
		}
	}
	sort.Strings(openIDs)
	sort.Strings(resolvedIDs)
	return state.RemediationRound{
		Round:        round,
		OpenBlockers: openB,
		OpenMajors:   openM,
		OpenIDs:      openIDs,
		ResolvedIDs:  resolvedIDs,
		At:           at,
	}, ConvergenceRound{
		OpenBlockers: openB,
		OpenMajors:   openM,
		OpenIDs:      openIDs,
		ResolvedIDs:  resolvedIDs,
	}
}

func remediationOpenFindingsAny(findings []prompts.RemediationFinding) []any {
	out := make([]any, 0, len(findings))
	for _, f := range findings {
		b, _ := json.Marshal(f)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		out = append(out, m)
	}
	return out
}

func priorRemediationFindings(rem *state.RemediationState) []prompts.RemediationFinding {
	if rem == nil || len(rem.OpenFindings) == 0 {
		return nil
	}
	b, _ := json.Marshal(rem.OpenFindings)
	var out []prompts.RemediationFinding
	_ = json.Unmarshal(b, &out)
	return out
}

func (c *Context) nextRemediationPacketID(scope string) string {
	prefix := "FINAL-FIX-"
	if scope != "FINAL" {
		num := strings.TrimPrefix(scope, "M-")
		prefix = "M" + num + "-FIX-"
	}
	maxN := 0
	scan := func(id string) {
		if strings.HasPrefix(id, prefix) {
			if n, err := strconv.Atoi(strings.TrimPrefix(id, prefix)); err == nil && n > maxN {
				maxN = n
			}
		}
	}
	for id := range c.Packets {
		scan(id)
	}
	if c.State != nil {
		for id := range c.State.Packets {
			scan(id)
		}
	}
	return fmt.Sprintf("%s%02d", prefix, maxN+1)
}

// createRemediationPacket synthesizes a schema-valid standard task-packet-<fixID>.md
// anchored to the scope's requirements, protected boundaries, and deterministic
// L1 commands, registers it in state/planning projection, and persists it cleanly.
func (c *Context) createRemediationPacket(scope string, findings []prompts.RemediationFinding, l4 *liveAcceptanceOutcome) (*contract.Packet, error) {
	fixID := c.nextRemediationPacketID(scope)
	reqSet := map[string]bool{}
	var reqs []string
	for _, f := range findings {
		for _, r := range f.RequirementIDs {
			if c.Spec.ReqIDs[r] && !reqSet[r] {
				reqSet[r] = true
				reqs = append(reqs, r)
			}
		}
	}
	if len(reqs) == 0 {
		for _, r := range c.Spec.Requirements {
			if (scope == "FINAL" || r.Milestone == scope) && !reqSet[r.ID] {
				reqSet[r.ID] = true
				reqs = append(reqs, r.ID)
			}
		}
	}
	sort.Strings(reqs)

	route := "default"
	for _, f := range findings {
		if f.Source == "l4-live-lcu" || f.Category == "visual-clipping" {
			route = "frontend"
			break
		}
	}

	var scopePackets []*contract.Packet
	var l1Cmds []contract.GateEntry
	seenCmd := map[string]bool{}
	for _, p := range c.PacketList {
		if scope != "FINAL" {
			if m, err := contract.MilestoneOfPacket(p.PacketID); err != nil || m != scope {
				continue
			}
		}
		scopePackets = append(scopePackets, p)
		for _, g := range p.Acceptance.L1 {
			k := g.Command() + "|" + g.Expect
			if !seenCmd[k] && len(l1Cmds) < 6 {
				seenCmd[k] = true
				l1Cmds = append(l1Cmds, g)
			}
		}
	}
	if len(l1Cmds) == 0 {
		l1Cmds = []contract.GateEntry{{Cmd: "true", Expect: "exit 0"}}
	}
	mustNotTouch := sharedRemediationBoundaries(scopePackets, findings)

	var findingIDs []string
	var bodyLines []string
	bodyLines = append(bodyLines,
		fmt.Sprintf("# Remediation Packet %s (%s)", fixID, scope),
		"",
		"> Scope boundary: Fix the code, layout, and logic root causes below and add deterministic unit/static regression checks. Do NOT attempt to invoke orchestrator-owned L4 live browser/LCU harnesses inside this packet — the orchestrator automatically re-runs Gate + L4 Live Acceptance (LCU) + Judge immediately after this packet is committed.",
		"",
		"## Open blocking findings to resolve",
		"",
	)
	for _, f := range findings {
		findingIDs = append(findingIDs, f.ID)
		bodyLines = append(bodyLines, fmt.Sprintf("- **%s** (`%s`, `%s`, source=`%s`, target=`%s`): %s", f.ID, f.Severity, f.Category, f.Source, f.Target, f.Evidence))
		if f.Fix != "" {
			bodyLines = append(bodyLines, "  - Required fix: "+f.Fix)
		}
	}
	if l4 != nil && len(l4.Screenshots) > 0 {
		bodyLines = append(bodyLines, "", "## L4 Live Acceptance screenshots")
		for _, s := range l4.Screenshots {
			bodyLines = append(bodyLines, fmt.Sprintf("- `%s` (viewport=%s, sha256=%s)", s.Path, s.Viewport, s.SHA256))
		}
	}
	if scope != "FINAL" {
		if hg := strings.TrimSpace(c.State.Milestones[scope].HumanGuidance); hg != "" {
			bodyLines = append(bodyLines, "", "## Human triage guidance (authoritative)", hg)
		}
	} else if c.State.FinalAcceptance != nil {
		if hg := strings.TrimSpace(c.State.FinalAcceptance.HumanGuidance); hg != "" {
			bodyLines = append(bodyLines, "", "## Human triage guidance (authoritative)", hg)
		}
	}

	l1Items := make([]map[string]any, 0, len(l1Cmds))
	for _, g := range l1Cmds {
		item := map[string]any{"expect": g.Expect}
		if g.Cmd != "" {
			item["cmd"] = g.Cmd
		} else {
			item["script"] = g.Script
		}
		l1Items = append(l1Items, item)
	}
	fm := map[string]any{
		"packet-id":              fixID,
		"contract-version":       1,
		"goal":                   fmt.Sprintf("Resolve %d blocking acceptance finding(s) for %s: %s", len(findings), scope, strings.Join(findingIDs, ", ")),
		"requirements":           reqs,
		"route":                  route,
		"needs-live-credentials": false,
		"context-files":          []string{},
		"cache-scope":            []string{},
		"boundaries": map[string]any{
			"must-not-touch": mustNotTouch,
			"max-files":      20,
		},
		"acceptance": map[string]any{
			"L1": l1Items,
		},
		"review-rubric": fmt.Sprintf("Pass line: score >= 0.85. Every code, logic, and layout root cause for the listed blocking findings (%s) is concretely fixed with deterministic regression verification and zero scope creep. Do NOT block this packet for missing orchestrator-owned L4 live browser/LCU re-runs or live screenshots — the orchestrator automatically re-runs Gate + L4 Live Acceptance (LCU) + Judge immediately after this remediation packet is committed.", strings.Join(findingIDs, ", ")),
		"escalation": map[string]any{
			"max-retries": 3,
			"on-fail":     "inbox",
		},
		"done-report-format": map[string]any{
			"requirements-covered": []string{},
			"changed-files":        []string{},
			"commands-run":         []string{},
			"failures":             []string{},
		},
	}
	yamlBytes, _ := yaml.Marshal(fm) // fm contains only plain JSON/YAML primitives; Marshal cannot fail.
	content := "---\n" + string(yamlBytes) + "---\n\n" + strings.Join(bodyLines, "\n") + "\n"
	fileName := "task-packet-" + fixID + ".md"
	fullPath := filepath.Join(c.TaskDir, fileName)
	if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
		return nil, err
	}
	trustedPlans := c.snapshotTrustedPlanCheckpoints()
	c.registerRemediationPlanningFile(fileName, []byte(content))
	if err := c.reloadPackets(); err != nil {
		return nil, err
	}
	if err := c.persistPlanContracts(fmt.Sprintf("docs(%s): add remediation packet %s", c.State.Slug, fixID)); err != nil {
		return nil, err
	}
	c.refreshTrustedPlanCheckpoints(trustedPlans)
	c.save()
	return c.Packets[fixID], c.err()
}

func (c *Context) snapshotTrustedPlanCheckpoints() map[string]state.PlanCheckpoint {
	trusted := map[string]state.PlanCheckpoint{}
	for id, ms := range c.State.Milestones {
		p := ms.Plan
		if p != nil && p.Status == "passed" && p.FinishedAt != "" && p.Checkpoint != nil &&
			p.Checkpoint.Version == planCheckpointVersion && p.Checkpoint.Milestone == id &&
			p.Checkpoint.Receipt != "" && p.Checkpoint.Head != "" {
			trusted[id] = *p.Checkpoint
		}
	}
	return trusted
}

func (c *Context) refreshTrustedPlanCheckpoints(trusted map[string]state.PlanCheckpoint) {
	if len(trusted) == 0 {
		return
	}
	head, ok := verify.GetBaseRef(c.Cwd)
	validHead := ok && head != "" && head != verify.EmptyTree
	if validHead && c.State.Planning != nil && c.State.Planning.Active != nil {
		c.State.Planning.Active.Head = head
	}
	contractsHash := sessionHash(c.State.ContractFingerprints)
	for id, cp := range trusted {
		ms := c.State.Milestones[id]
		cp.Inputs = c.planInputIdentity(id)
		if validHead {
			cp.Head = head
		}
		ms.Plan.Status = "passed"
		ms.Plan.Contracts = contractsHash
		ms.Plan.Checkpoint = &cp
		c.State.Milestones[id] = ms
	}
}

func livePriorFindings(prior []prompts.RemediationFinding) []prompts.RemediationFinding {
	var out []prompts.RemediationFinding
	for _, f := range prior {
		if strings.EqualFold(strings.TrimSpace(f.Status), "resolved") {
			continue
		}
		src := strings.TrimSpace(f.Source)
		cat := strings.TrimSpace(f.Category)
		if strings.EqualFold(src, "l4-live-lcu") || strings.EqualFold(cat, "visual-clipping") {
			out = append(out, f)
		}
	}
	return out
}

func mergeAcceptanceFindings(scope, judgeSource string, l4 liveAcceptanceOutcome, judge judgeOutcome) []prompts.RemediationFinding {
	judgeResolved := map[string]bool{}
	if judge.Verdict != nil {
		for _, f := range judge.Verdict.Findings {
			if strings.EqualFold(strings.TrimSpace(f.Status), "resolved") && strings.TrimSpace(f.ID) != "" {
				judgeResolved[f.ID] = true
			}
		}
	}
	var combined []prompts.RemediationFinding
	if l4.Applicable && !l4.Pass {
		for _, f := range l4.Findings {
			if f.ID != "" && judgeResolved[f.ID] {
				continue
			}
			combined = append(combined, f)
		}
	}
	if !judge.Pass {
		combined = append(combined, extractJudgeBlockingFindings(scope, judgeSource, judge.Verdict)...)
	}
	return dedupeRemediationFindings(combined)
}

func resetRemediationForRetry(rem *state.RemediationState) {
	if rem == nil {
		return
	}
	rem.Status = "idle"
	rem.Rounds = 0
	rem.History = nil
	rem.LastTriage = ""
	rem.LastTriageReason = ""
	rem.PatchedCandidate = ""
	rem.PendingDirectFix = false
	rem.PendingDirectCandidate = ""
}

// extractActionableMilestoneFindings distills concrete open code/behavior/gate
// defects for a milestone from both Remediation.OpenFindings and the latest
// Judge/Gate record, suppressing findings already marked resolved, classified
// as pure verification-gaps, or already patched by a completed remediation
// packet awaiting re-verification.
func (c *Context) extractActionableMilestoneFindings(scope string, ms state.MilestoneState) []prompts.RemediationFinding {
	var judgeObj, liveObj any
	if gmap, ok := ms.Gate.(map[string]any); ok {
		judgeObj = gmap["judge"]
		liveObj = gmap["live-acceptance"]
	}
	return c.extractActionableAcceptanceFindings(scope, ms.Gate, judgeObj, liveObj, ms.Remediation)
}

func (c *Context) remediationAwaitingReverify(rem *state.RemediationState, judgeObj, liveObj any) bool {
	if rem == nil || strings.TrimSpace(rem.LastPacketID) == "" {
		return false
	}
	ps := c.State.Packets[rem.LastPacketID]
	if ps == nil || ps.Status != "completed" {
		return false
	}
	if judgeObj != nil {
		return false
	}
	if rem.Status == "pending-reverify" {
		return true
	}
	if lmap, ok := liveObj.(map[string]any); ok {
		if errText, _ := lmap["error"].(string); strings.TrimSpace(errText) != "" {
			return true
		}
	}
	return false
}

func (c *Context) extractActionableAcceptanceFindings(scope string, gateObj, judgeObj, liveObj any, rem *state.RemediationState) []prompts.RemediationFinding {
	suppressed := map[string]bool{}
	var judgeFindings []prompts.RemediationFinding
	var gateLevels map[string]any
	if gmap, ok := gateObj.(map[string]any); ok {
		gateLevels, _ = gmap["levels"].(map[string]any)
	}
	if jmap, ok := judgeObj.(map[string]any); ok {
		if rawFindings, ok := jmap["findings"]; ok && rawFindings != nil {
			b, _ := json.Marshal(rawFindings)
			_ = json.Unmarshal(b, &judgeFindings)
		}
	}
	for _, f := range judgeFindings {
		if id := strings.TrimSpace(f.ID); id != "" &&
			(strings.EqualFold(strings.TrimSpace(f.Status), "resolved") || isVerificationGapFinding(f)) {
			suppressed[id] = true
		}
	}
	var raw []prompts.RemediationFinding
	if !c.remediationAwaitingReverify(rem, judgeObj, liveObj) {
		raw = append(raw, priorRemediationFindings(rem)...)
	}
	raw = append(raw, judgeFindings...)
	var out []prompts.RemediationFinding
	for _, f := range raw {
		if strings.EqualFold(strings.TrimSpace(f.Status), "resolved") ||
			strings.EqualFold(strings.TrimSpace(f.Severity), "minor") ||
			isVerificationGapFinding(f) {
			continue
		}
		if id := strings.TrimSpace(f.ID); id != "" && suppressed[id] {
			continue
		}
		out = append(out, f)
	}
	out = dedupeRemediationFindings(out)
	if len(out) == 0 && len(gateLevels) > 0 {
		out = c.extractGateFindings(scope, gateLevels)
	}
	return out
}

func dedupeRemediationFindings(findings []prompts.RemediationFinding) []prompts.RemediationFinding {
	if len(findings) <= 1 {
		return findings
	}
	indexByID := map[string]int{}
	out := make([]prompts.RemediationFinding, 0, len(findings))
	for _, f := range findings {
		if f.ID != "" {
			if idx, exists := indexByID[f.ID]; exists {
				// Later (Judge) entries often carry file/line anchors; keep richer evidence/fix while preserving L4 source and verification-gap classification.
				prev := out[idx]
				if prev.Source == "l4-live-lcu" {
					f.Source = prev.Source
				}
				if strings.EqualFold(strings.TrimSpace(prev.Category), "verification-gap") || isVerificationGapFinding(f) {
					f.Category = "verification-gap"
				} else if f.Category == "" {
					f.Category = prev.Category
				}
				out[idx] = f
				continue
			}
			indexByID[f.ID] = len(out)
		}
		out = append(out, f)
	}
	return out
}

func sharedRemediationBoundaries(packets []*contract.Packet, findings []prompts.RemediationFinding) []string {
	out := []string{}
	if len(packets) == 0 {
		return out
	}
	counts := map[string]int{}
	for _, p := range packets {
		seen := map[string]bool{}
		for _, pat := range p.Boundaries.MustNotTouch {
			if !seen[pat] {
				seen[pat] = true
				counts[pat]++
			}
		}
	}
	var findingText strings.Builder
	for _, f := range findings {
		findingText.WriteString(f.Target)
		findingText.WriteByte('\n')
		findingText.WriteString(f.Evidence)
		findingText.WriteByte('\n')
		findingText.WriteString(f.Fix)
		findingText.WriteByte('\n')
	}
	needle := findingText.String()
	for pat, n := range counts {
		if n != len(packets) {
			continue
		}
		clean := strings.TrimSuffix(filepath.ToSlash(strings.TrimSpace(pat)), "/")
		if clean != "" && strings.Contains(needle, clean) {
			continue
		}
		out = append(out, pat)
	}
	sort.Strings(out)
	return out
}

func (c *Context) registerRemediationPlanningFile(fileName string, content []byte) {
	if c.State.Planning == nil || c.State.Planning.Active == nil {
		return
	}
	if c.State.Planning.Active.Files == nil {
		c.State.Planning.Active.Files = map[string]string{}
	}
	sum := sha256.Sum256(content)
	c.State.Planning.Active.Files[fileName] = hex.EncodeToString(sum[:])
}

const maxVerificationReruns = 2

func verificationRerunCount(history []state.RemediationRound) int {
	n := 0
	for _, h := range history {
		if h.Triage == "rerun-verification" {
			n++
		}
	}
	return n
}

func filterCodeFindings(findings []prompts.RemediationFinding) []prompts.RemediationFinding {
	var out []prompts.RemediationFinding
	for _, f := range findings {
		if !isVerificationGapFinding(f) {
			out = append(out, f)
		}
	}
	return out
}

// evaluateRemediationContinuation appends the current code-defect round to rem
// and uses EvaluateConvergence (with physical safety fuse c.convergenceFuse())
// to decide whether bounded remediation may proceed or must circuit-break.
// Prior pure verification-gap rerun rounds are excluded from code-convergence
// comparisons so transient L4/LCU environment faults never masquerade as code
// regressions.
func (c *Context) evaluateRemediationContinuation(rem *state.RemediationState, findings []prompts.RemediationFinding) (allow bool, dec ConvergenceDecision) {
	nextRound := rem.Rounds + 1
	rec, convRound := remediationRoundFromFindings(nextRound, findings, c.nowISO())
	history := make([]ConvergenceRound, 0, len(rem.History)+1)
	for _, h := range rem.History {
		if h.Triage == "rerun-verification" {
			continue
		}
		history = append(history, ConvergenceRound{
			OpenBlockers: h.OpenBlockers,
			OpenMajors:   h.OpenMajors,
			OpenIDs:      h.OpenIDs,
			ResolvedIDs:  h.ResolvedIDs,
		})
	}
	history = append(history, convRound)
	rem.Rounds = nextRound
	rem.OpenFindings = remediationOpenFindingsAny(findings)
	rem.History = append(rem.History, rec)

	fuse := c.convergenceFuse()
	if len(history) == 1 && fuse > 0 && nextRound <= fuse {
		rem.Status = "remediating"
		return true, ConvergenceDecision{
			AllowGrace: true,
			Policy:     "initial-remediation",
			Reason:     fmt.Sprintf("initial remediation round for %d blocking finding(s)", convRound.openTotal()),
		}
	}
	dec = EvaluateConvergence(ConvergenceInput{
		History:   history,
		GraceUsed: nextRound - 1,
		MaxGrace:  fuse,
	})
	if dec.AllowGrace {
		rem.Status = "remediating"
		return true, dec
	}
	rem.Status = "escalated"
	return false, dec
}

func allFindingsVerificationGaps(findings []prompts.RemediationFinding) bool {
	if len(findings) == 0 {
		return false
	}
	for _, f := range findings {
		if !isVerificationGapFinding(f) {
			return false
		}
	}
	return true
}

// runRemediationCycle runs one two-axis convergence-gated remediation action
// for a milestone or FINAL acceptance failure:
//   - Axis 1 (pure verification-gaps, zero code defects): bounded automatic
//     `rerun-verification` up to maxVerificationReruns without spawning code
//     FIX packets or tripping code-regression circuit-breakers.
//   - Axis 2 (open code/product defects): code-only convergence check followed
//     by JEV triage (`targeted-fix-packet`, `rerun-verification`,
//     `milestone-replan`, or `escalate-human`).
//
// Returns (remediated, stopped, stopReason, err).
func (c *Context) runRemediationCycle(scope string, milestone *contract.Milestone, rem *state.RemediationState, findings []prompts.RemediationFinding, l4 *liveAcceptanceOutcome) (remediated bool, stopped bool, stopReason string, err error) {
	if len(findings) == 0 {
		rem.Status = "escalated"
		return false, false, "no actionable structured findings", nil
	}
	if allFindingsVerificationGaps(findings) {
		reruns := verificationRerunCount(rem.History)
		nextRound := rem.Rounds + 1
		rec, _ := remediationRoundFromFindings(nextRound, findings, c.nowISO())
		rem.Rounds = nextRound
		rem.OpenFindings = remediationOpenFindingsAny(findings)
		if reruns >= maxVerificationReruns || nextRound > c.convergenceFuse() {
			rem.History = append(rem.History, rec)
			rem.Status = "escalated"
			c.save()
			return false, false, fmt.Sprintf("verification-gap persisted after %d bounded verification rerun(s)", reruns), c.err()
		}
		reason := "all open findings are orchestrator-owned verification-gaps; re-running verification without spawning a code packet"
		rec.Triage = "rerun-verification"
		rem.History = append(rem.History, rec)
		rem.Status = "remediating"
		rem.LastTriage = "rerun-verification"
		rem.LastTriageReason = reason
		c.Log(fmt.Sprintf("%s remediation round %d: rerun-verification (%s; verification-rerun %d/%d)", scope, rem.Rounds, reason, reruns+1, maxVerificationReruns))
		c.save()
		return true, false, "", c.err()
	}

	codeFindings := filterCodeFindings(findings)
	allow, dec := c.evaluateRemediationContinuation(rem, codeFindings)
	if !allow {
		c.save()
		return false, false, "remediation halted: " + dec.Reason, c.err()
	}
	action, reason := c.triageRemediation(scope, codeFindings, rem.Rounds)
	rem.LastTriage = action
	rem.LastTriageReason = reason
	if len(rem.History) > 0 {
		rem.History[len(rem.History)-1].Triage = action
	}
	c.Log(fmt.Sprintf("%s remediation round %d: %s (%s; %s)", scope, rem.Rounds, action, reason, dec.Reason))

	switch action {
	case "rerun-verification":
		c.save()
		return true, false, "", c.err()

	case "escalate-human":
		rem.Status = "escalated"
		c.save()
		return false, false, fmt.Sprintf("JEV triage escalated to human: %s", reason), c.err()

	case "milestone-replan":
		feedback := fmt.Sprintf("Milestone %s acceptance remediation (round %d, %s): resolve %d open findings",
			milestone.ID, rem.Rounds, reason, len(codeFindings))
		plan, perr := c.planUntilValidForReason(*milestone, feedback)
		if perr != nil {
			return false, false, "", perr
		}
		if plan.Stopped {
			return false, true, "", c.err()
		}
		if !plan.OK {
			rem.Status = "escalated"
			c.save()
			return false, false, fmt.Sprintf("remediation replan failed (%s)", plan.ErrorCode), c.err()
		}
		if err := c.persistPlanContracts(fmt.Sprintf("docs(%s): remediation replan %s", c.State.Slug, milestone.ID)); err != nil {
			return false, false, "", err
		}
		c.save()
		return true, false, "", c.err()

	default: // targeted-fix-packet
		fixPkt, cerr := c.createRemediationPacket(scope, codeFindings, l4)
		if cerr != nil {
			return false, false, "", cerr
		}
		rem.LastPacketID = fixPkt.PacketID
		rem.History[len(rem.History)-1].PacketID = fixPkt.PacketID
		c.save()
		outcome, perr := c.processPacket(fixPkt, processOpts{PauseBefore: c.pauseBefore})
		if perr != nil {
			return false, false, "", perr
		}
		if outcome == "stop" || outcome == "pause" || c.State.Packets[fixPkt.PacketID].Status != "completed" {
			return false, true, "", nil
		}
		if cand, cerr := c.candidateFingerprint(c.Cwd); cerr == nil && cand != "" {
			rem.PatchedCandidate = cand
		}
		rem.Status = "pending-reverify"
		c.save()
		return true, false, "", nil
	}
}

func (c *Context) escalateAcceptance(milestoneID, reason string) error {
	c.State.Status = "escalated"
	entry := map[string]any{
		"at":        c.nowISO(),
		"packet-id": nil,
		"reason":    reason,
	}
	if milestoneID != "" {
		entry["milestone"] = milestoneID
	}
	c.State.Inbox = append(c.State.Inbox, entry)
	c.appendInbox(entry)
	c.save()
	return c.err()
}

type acceptanceLoopSpec struct {
	scope       string
	scopeLabel  string
	milestone   *contract.Milestone
	judgeSource string
	gateLabel   string
	ensureRem   func() *state.RemediationState
	saveRem     func(*state.RemediationState)
	beforeGate  func() (bool, error)
	runGate     func() (gateOutcome, error)
	onL4        func(liveAcceptanceOutcome)
	runJudge    func(gate gateOutcome, l4 *liveAcceptanceOutcome, prior []prompts.RemediationFinding) (judgeOutcome, error)
	onJudge     func(judgeOutcome)
	onEscalate  func()
}

// runAcceptanceRemediationLoop is the single fractal verification + remediation
// engine shared by Milestone Acceptance and Tier 3 System Final Acceptance.
func (c *Context) runAcceptanceRemediationLoop(s acceptanceLoopSpec) (bool, judgeOutcome, error) {
	msID := ""
	if s.milestone != nil {
		msID = s.milestone.ID
	}
	var lastPassedGate *gateOutcome
	var lastPassedCandidate string
	for {
		if s.beforeGate != nil {
			ok, err := s.beforeGate()
			if err != nil || !ok {
				return false, judgeOutcome{}, err
			}
		}
		rem := s.ensureRem()
		if rem.PendingDirectFix {
			directCandidate := rem.PendingDirectCandidate
			rem.PendingDirectFix = false
			rem.PendingDirectCandidate = ""
			s.saveRem(rem)
			c.save()
			directFindings := priorRemediationFindings(rem)
			candidateUnchanged := true
			if directCandidate != "" {
				cur, candErr := c.candidateFingerprint(c.Cwd)
				candidateUnchanged = candErr == nil && cur == directCandidate
			}
			if candidateUnchanged && len(directFindings) > 0 {
				c.Log(fmt.Sprintf("%s: executing human-authorized direct remediation for %d open defect(s) before re-verification", s.scope, len(directFindings)))
				remediated, stopped, stopReason, rerr := c.runRemediationCycle(s.scope, s.milestone, rem, directFindings, nil)
				s.saveRem(rem)
				if rerr != nil {
					return false, judgeOutcome{}, rerr
				}
				if stopped {
					return false, judgeOutcome{}, nil
				}
				if remediated {
					c.appendRetro(fmt.Sprintf("- %s %s: direct human-authorized remediation round %d", c.nowISO(), s.scope, rem.Rounds))
					continue
				}
				if s.onEscalate != nil {
					s.onEscalate()
				}
				return false, judgeOutcome{}, c.escalateAcceptance(msID, fmt.Sprintf("%s direct remediation halted (%s)", s.scopeLabel, stopReason))
			}
		}
		remRound := rem.Rounds + 1

		var gate gateOutcome
		var err error
		reusedGate := false
		if lastPassedGate != nil && rem.LastTriage == "rerun-verification" && lastPassedCandidate != "" {
			if cur, candErr := c.candidateFingerprint(c.Cwd); candErr == nil && cur == lastPassedCandidate {
				gate = *lastPassedGate
				reusedGate = true
				c.Log(fmt.Sprintf("%s: reusing passed %s for unchanged candidate during rerun-verification", s.scope, s.gateLabel))
			}
		}
		if !reusedGate {
			gate, err = s.runGate()
			if err != nil {
				return false, judgeOutcome{}, err
			}
			if gate.Pass {
				g := gate
				lastPassedGate = &g
				if cur, candErr := c.candidateFingerprint(c.Cwd); candErr == nil {
					lastPassedCandidate = cur
				}
			}
		}
		if !gate.Pass {
			gateFindings := c.extractGateFindings(s.scope, gate.Levels)
			remediated, stopped, stopReason, rerr := c.runRemediationCycle(s.scope, s.milestone, rem, gateFindings, nil)
			s.saveRem(rem)
			if rerr != nil {
				return false, judgeOutcome{}, rerr
			}
			if stopped {
				return false, judgeOutcome{}, nil
			}
			if remediated {
				c.appendRetro(fmt.Sprintf("- %s %s: remediation round %d after %s failure", c.nowISO(), s.scope, rem.Rounds, s.gateLabel))
				continue
			}
			if s.onEscalate != nil {
				s.onEscalate()
			}
			reason := fmt.Sprintf("%s failed (%s)", s.gateLabel, stopReason)
			return false, judgeOutcome{}, c.escalateAcceptance(msID, reason)
		}

		prior := priorRemediationFindings(rem)
		l4, err := c.runLiveAcceptance(s.scope, s.milestone, remRound, livePriorFindings(prior))
		if err != nil {
			return false, judgeOutcome{}, err
		}
		if l4.Stopped {
			return false, judgeOutcome{}, c.err()
		}
		if l4.Applicable && s.onL4 != nil {
			s.onL4(l4)
		}
		if l4.Applicable && !l4.Pass && l4.ErrorCode != "" {
			if s.onEscalate != nil {
				s.onEscalate()
			}
			msg := fmt.Sprintf("%s L4 live acceptance error (%s)", s.scopeLabel, l4.ErrorCode)
			if l4.ErrorMessage != "" && l4.ErrorMessage != string(l4.ErrorCode) {
				msg += ": " + l4.ErrorMessage
			}
			return false, judgeOutcome{}, c.escalateAcceptance(msID, msg)
		}

		judge, err := s.runJudge(gate, &l4, prior)
		if err != nil {
			return false, judgeOutcome{}, err
		}
		if judge.Stopped {
			return false, judgeOutcome{}, c.err()
		}
		if s.onJudge != nil {
			s.onJudge(judge)
		}
		var combined []prompts.RemediationFinding
		acceptanceFailed := !judge.Pass || (l4.Applicable && !l4.Pass)
		if acceptanceFailed {
			if judge.ErrorCode != "" && judge.Verdict == nil {
				if s.onEscalate != nil {
					s.onEscalate()
				}
				return false, judgeOutcome{}, c.escalateAcceptance(msID, fmt.Sprintf("%s judge verdict: %s — see metrics", s.scopeLabel, judge.ErrorCode))
			}
			combined = mergeAcceptanceFindings(s.scope, s.judgeSource, l4, judge)
			if judge.Pass && len(combined) == 0 {
				acceptanceFailed = false
			}
		}
		if acceptanceFailed {
			remediated, stopped, stopReason, rerr := c.runRemediationCycle(s.scope, s.milestone, rem, combined, &l4)
			s.saveRem(rem)
			if rerr != nil {
				return false, judgeOutcome{}, rerr
			}
			if stopped {
				return false, judgeOutcome{}, nil
			}
			if remediated {
				c.appendRetro(fmt.Sprintf("- %s %s: remediation round %d after acceptance findings", c.nowISO(), s.scope, rem.Rounds))
				continue
			}
			if s.onEscalate != nil {
				s.onEscalate()
			}
			verdictText := string(judge.ErrorCode)
			reasons := "see metrics"
			if judge.Verdict != nil {
				verdictText = judge.Verdict.Verdict
				if len(judge.Verdict.Reasons) > 0 {
					reasons = strings.Join(judge.Verdict.Reasons, "; ")
				}
			}
			reason := fmt.Sprintf("%s judge verdict: %s — %s (%s)", s.scopeLabel, verdictText, reasons, stopReason)
			return false, judgeOutcome{}, c.escalateAcceptance(msID, reason)
		}
		if rem.Rounds > 0 {
			rem.Status = "resolved"
			rem.OpenFindings = nil
			rem.PatchedCandidate = ""
			s.saveRem(rem)
		}
		return true, judge, nil
	}
}

// runMilestoneVerificationLoop executes the post-packet Milestone Gate (L2/L3),
// optional L4 Live Acceptance (managed server + LCU 0.5.1), read-only Milestone
// Judge, and bounded fractal Milestone Remediation Loop until closed or escalated.
func (c *Context) runMilestoneVerificationLoop(milestone contract.Milestone, budgetStartTokens int64, budgetStartCost float64) (bool, error) {
	passed, judge, err := c.runAcceptanceRemediationLoop(acceptanceLoopSpec{
		scope:       milestone.ID,
		scopeLabel:  "milestone " + milestone.ID,
		milestone:   &milestone,
		judgeSource: "milestone-judge",
		gateLabel:   fmt.Sprintf("milestone %s gate (L2/L3)", milestone.ID),
		ensureRem: func() *state.RemediationState {
			ms := c.State.Milestones[milestone.ID]
			if ms.Remediation == nil {
				return &state.RemediationState{Status: "idle"}
			}
			return ms.Remediation
		},
		saveRem: func(rem *state.RemediationState) {
			ms := c.State.Milestones[milestone.ID]
			ms.Remediation = rem
			c.State.Milestones[milestone.ID] = ms
		},
		beforeGate: func() (bool, error) {
			for {
				if ferr := c.err(); ferr != nil {
					return false, ferr
				}
				packet := c.nextActionablePacket(milestone.ID)
				if packet == nil {
					return true, nil
				}
				outcome, perr := c.processPacket(packet, processOpts{PauseBefore: c.pauseBefore})
				if perr != nil {
					return false, perr
				}
				if outcome == "stop" || outcome == "pause" {
					return false, nil
				}
			}
		},
		runGate: func() (gateOutcome, error) {
			return c.sessionMilestoneGate(milestone)
		},
		onL4: func(l4 liveAcceptanceOutcome) {
			ms := c.State.Milestones[milestone.ID]
			if gmap, ok := ms.Gate.(map[string]any); ok {
				gmap["live-acceptance"] = l4.Record
				c.State.Milestones[milestone.ID] = ms
				c.save()
			}
		},
		runJudge: func(_ gateOutcome, l4 *liveAcceptanceOutcome, prior []prompts.RemediationFinding) (judgeOutcome, error) {
			return c.judgeStepWithLive(milestone, l4, prior)
		},
	})
	if err != nil || !passed {
		return false, err
	}
	ms := c.State.Milestones[milestone.ID]
	ms.Status = "closed"
	closedAt := c.nowISO()
	ms.ClosedAt = &closedAt
	c.State.Milestones[milestone.ID] = ms
	c.touchProgress()
	judgeScore := "n/a"
	if judge.Verdict != nil && judge.Verdict.Score != nil {
		judgeScore = strconv.FormatFloat(*judge.Verdict.Score, 'g', -1, 64)
	}
	c.appendRetro(fmt.Sprintf("- %s milestone %s: closed (gate pass, judge %s)", c.nowISO(), milestone.ID, judgeScore))
	c.appendRetro(c.milestoneSummaryLine(milestone, budgetStartTokens, budgetStartCost))
	_ = c.syncProjectContext()
	c.save()
	return true, c.err()
}

// systemL3GateStep runs the union of all L3 commands across all packets in the
// entire Spec with a strict beforeIdentity == afterIdentity guard.
func (c *Context) systemL3GateStep() gateOutcome {
	var commands []contract.GateEntry
	seen := map[string]bool{}
	for _, p := range c.PacketList {
		for _, g := range p.Acceptance.L3 {
			k := g.Command() + "|" + g.Expect
			if !seen[k] {
				seen[k] = true
				commands = append(commands, g)
			}
		}
	}
	levels := map[string]any{}
	if len(commands) == 0 {
		levels["L3"] = map[string]any{"pass": true, "results": []any{}, "skipped": true}
		identity, _ := c.candidateFingerprint(c.Cwd)
		return gateOutcome{Pass: true, Levels: levels, Identity: identity}
	}
	beforeIdentity, beforeErr := c.candidateFingerprint(c.Cwd)
	if beforeErr != nil {
		levels["L3"] = map[string]any{"pass": false, "results": []any{}, "identity-error": beforeErr.Error()}
		return gateOutcome{Pass: false, Levels: levels}
	}
	gate := verify.RunGateCommands(commands, verify.GateOpts{
		Context:      c.RunContext,
		Cwd:          c.Cwd,
		TimeoutMS:    c.Config.Verify.CommandTimeoutMs,
		EnvAllowlist: c.Config.Verify.EnvAllowlist,
	})
	levels["L3"] = gate
	afterIdentity, afterErr := c.candidateFingerprint(c.Cwd)
	pass := gate.Pass
	if afterErr != nil || afterIdentity != beforeIdentity {
		pass = false
		errMsg := "candidate changed during system L3 acceptance"
		if afterErr != nil {
			errMsg = afterErr.Error()
		}
		levels["identity-error"] = errMsg
	}
	return gateOutcome{Pass: pass, Levels: levels, Identity: afterIdentity}
}

// systemFinalJudgeStep runs the read-only System Final Judge against the full
// Spec R-01..R-N requirement matrix, system L3 gate, and L4 live acceptance.
func (c *Context) systemFinalJudgeStep(gateLevels map[string]any, l4 *liveAcceptanceOutcome, priorFindings []prompts.RemediationFinding) (judgeOutcome, error) {
	defer c.measurePhase("judge", "FINAL")()
	if err := c.err(); err != nil {
		return judgeOutcome{}, err
	}
	beforeIdentity, beforeErr := c.candidateFingerprint(c.Cwd)
	if beforeErr != nil {
		return judgeOutcome{ErrorCode: errs.INVALID_REQUEST}, nil
	}
	var l4Rec any
	var imgs []imageinput.Image
	if l4 != nil && l4.Applicable {
		l4Rec = l4.Record
		if l4.VisualDelivery == "attached" {
			imgs = l4.VerifiedImages
		}
	}
	humanGuidance := ""
	if c.State.FinalAcceptance != nil {
		humanGuidance = c.State.FinalAcceptance.HumanGuidance
	}
	prompt := prompts.BuildJudgePrompt(c.Spec, contract.Milestone{ID: "FINAL", Title: "System Final Acceptance"}, c.PacketList, c.State, gateLevels, prompts.JudgeOptions{
		TaskDir:        c.TaskDir,
		HumanGuidance:  humanGuidance,
		LiveAcceptance: l4Rec,
		PriorFindings:  priorFindings,
		SystemFinal:    true,
		SystemJourneys: c.Spec.SystemJourneys,
	})
	binding, err := fallback.ResolveBinding(c.Config, "judge", "")
	if err != nil {
		return judgeOutcome{}, err
	}
	if binding.Harness != "claude-code-pro" && binding.Harness != "antigravity" {
		imgs = nil
	}
	r, ferr := c.agentVerdictStep(verdictArgs{
		role:         "judge",
		binding:      binding,
		prompt:       prompt,
		sessionScope: "FINAL",
		images:       imgs,
	})
	if ferr != nil {
		return judgeOutcome{}, ferr
	}
	if r.Stopped {
		return judgeOutcome{Stopped: true}, nil
	}
	afterIdentity, afterErr := c.candidateFingerprint(c.Cwd)
	if afterErr != nil || afterIdentity != beforeIdentity {
		return judgeOutcome{ErrorCode: errs.INVALID_REQUEST}, nil
	}
	if !r.OK {
		return judgeOutcome{ErrorCode: r.ErrorCode}, nil
	}
	c.consumeSession("judge", "FINAL")
	return judgeOutcome{Pass: r.Verdict.Verdict == "pass", Verdict: r.Verdict}, nil
}

// runFinalAcceptance executes Tier 3 System-Scale Final Acceptance after all
// milestones close and before finishTask() can mark the task completed.
// Returns (passed, err).
func (c *Context) runFinalAcceptance() (bool, error) {
	tier, reason := c.selectFinalAcceptanceTier()
	if tier != "tier-system-final" {
		return true, nil
	}
	if c.State.FinalAcceptance == nil {
		c.State.FinalAcceptance = &state.FinalAcceptanceState{}
	}
	fa := c.State.FinalAcceptance
	if fa.Remediation != nil && fa.Remediation.Status == "escalated" {
		resetRemediationForRetry(fa.Remediation)
	}
	fa.Tier = tier
	fa.TierReason = reason
	fa.Status = "in-progress"
	c.save()

	passed, _, err := c.runAcceptanceRemediationLoop(acceptanceLoopSpec{
		scope:       "FINAL",
		scopeLabel:  "system final acceptance",
		judgeSource: "system-judge",
		gateLabel:   "system final acceptance L3 gate",
		ensureRem: func() *state.RemediationState {
			if fa.Remediation == nil {
				fa.Remediation = &state.RemediationState{Status: "idle"}
			}
			return fa.Remediation
		},
		saveRem: func(rem *state.RemediationState) {
			fa.Remediation = rem
		},
		runGate: func() (gateOutcome, error) {
			gate := c.systemL3GateStep()
			fa.Gate = map[string]any{"pass": gate.Pass, "levels": gate.Levels, "identity": gate.Identity, "at": c.nowISO()}
			fa.Judge = nil
			c.save()
			return gate, nil
		},
		onL4: func(l4 liveAcceptanceOutcome) {
			fa.LiveAcceptance = l4.Record
			c.save()
		},
		runJudge: func(gate gateOutcome, l4 *liveAcceptanceOutcome, prior []prompts.RemediationFinding) (judgeOutcome, error) {
			return c.systemFinalJudgeStep(gate.Levels, l4, prior)
		},
		onJudge: func(judge judgeOutcome) {
			if judge.Verdict != nil {
				vb, _ := json.Marshal(judge.Verdict)
				jm := map[string]any{}
				_ = json.Unmarshal(vb, &jm)
				jm["at"] = c.nowISO()
				fa.Judge = jm
			} else if judge.ErrorCode != "" {
				fa.Judge = map[string]any{"verdict": "error", "error": string(judge.ErrorCode), "at": c.nowISO()}
			}
			c.save()
		},
		onEscalate: func() {
			fa.Status = "escalated"
		},
	})
	if err != nil || !passed {
		return false, err
	}
	fa.Status = "passed"
	doneAt := c.nowISO()
	fa.CompletedAt = &doneAt
	c.appendRetro(fmt.Sprintf("- %s FINAL acceptance: passed (tier=%s)", c.nowISO(), tier))
	c.save()
	return true, c.err()
}
