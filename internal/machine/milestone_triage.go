package machine

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/prompts"
	"github.com/ckanner/flywheel/internal/state"
)

// MilestoneCommand carries a revision-bound human triage decision for a
// milestone whose L2/L3 gate or Judge escalated: remediate (directly spawn a
// targeted fix packet for located open defects before re-verifying), retry
// (re-verify current HEAD with optional Judge guidance), or accept (human
// sign-off when all milestone units are completed and L2/L3 deterministic gate
// passed on current HEAD).
type MilestoneCommand struct {
	Action      string               `json:"action"` // remediate | retry | accept
	MilestoneID string               `json:"milestone-id"`
	Revision    int64                `json:"revision"`
	Reason      string               `json:"reason"`
	Guidance    string               `json:"guidance,omitempty"`
	UserAction  *MilestoneUserAction `json:"-"`
}

// MilestoneUserAction is the non-serialized human proof supplied by the DSH
// host command boundary or an interactive controlling terminal. A model tool
// cannot mint it.
type MilestoneUserAction struct {
	Kind        string `json:"kind"` // dsh | tty
	SessionID   string `json:"sessionId,omitempty"`
	CommandID   string `json:"commandId,omitempty"`
	TaskDir     string `json:"taskDir"`
	MilestoneID string `json:"milestoneId"`
	Revision    int64  `json:"revision"`
	Action      string `json:"action"`
	Reason      string `json:"reason"`
	Guidance    string `json:"guidance,omitempty"`
}

// Validate checks shape and bounds for a milestone triage request.
func (m *MilestoneCommand) Validate() error {
	if m == nil {
		return fmt.Errorf("missing milestone command")
	}
	switch m.Action {
	case "remediate", "retry", "accept":
	default:
		return fmt.Errorf("milestone triage action must be remediate, retry, or accept")
	}
	if strings.TrimSpace(m.MilestoneID) == "" || len(m.MilestoneID) > 100 || strings.ContainsAny(m.MilestoneID, "\x00\r\n") {
		return fmt.Errorf("milestone triage requires a bounded milestone-id")
	}
	if m.Revision < 1 {
		return fmt.Errorf("milestone triage requires a positive revision")
	}
	if strings.TrimSpace(m.Reason) == "" || len(m.Reason) > 1000 || strings.ContainsRune(m.Reason, 0) {
		return fmt.Errorf("milestone triage requires a bounded reason")
	}
	if len(m.Guidance) > 2000 || strings.ContainsRune(m.Guidance, 0) {
		return fmt.Errorf("milestone triage guidance must be at most 2000 bytes without NUL")
	}
	return nil
}

func (a *MilestoneUserAction) validate(request MilestoneCommand, taskDir string) (string, error) {
	if a == nil {
		return "", fmt.Errorf("milestone triage requires a verified human command or controlling terminal")
	}
	if a.Kind != "dsh" && a.Kind != "tty" {
		return "", fmt.Errorf("milestone triage proof has an invalid kind")
	}
	proofDir, err := filepath.EvalSymlinks(a.TaskDir)
	if err != nil || proofDir != taskDir || a.Action != request.Action || a.MilestoneID != request.MilestoneID ||
		a.Revision != request.Revision || a.Reason != request.Reason || a.Guidance != request.Guidance {
		return "", fmt.Errorf("milestone triage proof does not match this exact command")
	}
	if a.Kind == "dsh" {
		if strings.TrimSpace(a.SessionID) == "" || len(a.SessionID) > 200 ||
			strings.TrimSpace(a.CommandID) == "" || len(a.CommandID) > 200 ||
			strings.ContainsAny(a.SessionID+a.CommandID, "\x00\r\n") {
			return "", fmt.Errorf("milestone triage host proof is invalid")
		}
		return "dsh:" + a.SessionID + ":" + a.CommandID, nil
	}
	return "tty", nil
}

// triageMilestone applies a verified human triage action to an open milestone
// without ever editing state.json by hand.
func (c *Context) triageMilestone(request MilestoneCommand) (TaskSummary, error) {
	if err := request.Validate(); err != nil {
		return c.summary(), err
	}
	if c.State.Handoff != nil {
		return c.summary(), fmt.Errorf("the task is under human session control; return it before triaging a milestone")
	}
	if request.MilestoneID == "FINAL" {
		source, err := request.UserAction.validate(request, c.TaskDir)
		if err != nil {
			return c.summary(), err
		}
		return c.triageFinalAcceptance(request, source, strings.TrimSpace(request.Guidance), c.nowISO())
	}
	_, found := c.milestoneByID(request.MilestoneID)
	ms, exists := c.State.Milestones[request.MilestoneID]
	if !found || !exists {
		return c.summary(), fmt.Errorf("milestone %s not found", request.MilestoneID)
	}
	if ms.Status == "closed" {
		return c.summary(), fmt.Errorf("milestone %s is already closed", request.MilestoneID)
	}
	source, err := request.UserAction.validate(request, c.TaskDir)
	if err != nil {
		return c.summary(), err
	}

	guidance := strings.TrimSpace(request.Guidance)
	at := c.nowISO()
	switch request.Action {
	case "remediate":
		actionable := c.extractActionableMilestoneFindings(request.MilestoneID, ms)
		if len(actionable) == 0 && guidance != "" {
			actionable = []prompts.RemediationFinding{{
				ID:       request.MilestoneID + "-HUMAN-01",
				Source:   "human-triage",
				Severity: "major",
				Category: "behavior-mismatch",
				Target:   request.MilestoneID,
				Evidence: "Human-directed remediation guidance: " + guidance,
				Fix:      guidance,
				Status:   "open",
			}}
		}
		if len(actionable) == 0 {
			return c.summary(), fmt.Errorf("milestone %s has no actionable open defects to remediate; provide guidance or use retry to re-verify", request.MilestoneID)
		}
		candidate, _ := c.candidateFingerprint(c.Cwd)
		if ms.Remediation == nil {
			ms.Remediation = &state.RemediationState{Status: "idle"}
		}
		resetRemediationForRetry(ms.Remediation)
		ms.Remediation.OpenFindings = remediationOpenFindingsAny(actionable)
		ms.Remediation.PendingDirectFix = true
		ms.Remediation.PendingDirectCandidate = candidate
		ms.HumanGuidance = guidance
		ms.HumanSignoff = nil
		c.State.Milestones[request.MilestoneID] = ms
		c.State.Status = "paused"
		entry := map[string]any{
			"at":        at,
			"action":    "milestone-remediate",
			"milestone": request.MilestoneID,
			"reason":    request.Reason,
			"source":    source,
			"defects":   len(actionable),
		}
		if guidance != "" {
			entry["guidance"] = guidance
		}
		c.State.Inbox = append(c.State.Inbox, entry)
		c.appendInbox(entry)
		c.appendRetro(fmt.Sprintf("- %s milestone %s: human-triage direct remediate (%d defect(s); %s)", at, request.MilestoneID, len(actionable), request.Reason))
		c.Log(fmt.Sprintf("%s: human armed direct remediation for %d defect(s) before re-verification (%s)", request.MilestoneID, len(actionable), request.Reason))
		return c.finishTriage("milestone-remediate")

	case "retry":
		ms.HumanGuidance = guidance
		ms.HumanSignoff = nil
		resetRemediationForRetry(ms.Remediation)
		c.State.Milestones[request.MilestoneID] = ms
		c.State.Status = "paused"
		entry := map[string]any{
			"at":        at,
			"action":    "milestone-retry",
			"milestone": request.MilestoneID,
			"reason":    request.Reason,
			"source":    source,
		}
		if guidance != "" {
			entry["guidance"] = guidance
		}
		c.State.Inbox = append(c.State.Inbox, entry)
		c.appendInbox(entry)
		c.appendRetro(fmt.Sprintf("- %s milestone %s: human-triage retry (%s)", at, request.MilestoneID, request.Reason))
		c.Log(fmt.Sprintf("%s: human re-armed milestone for gate/judge re-verification (%s)", request.MilestoneID, request.Reason))
		return c.finishTriage("milestone-retry")

	default: // accept
		var milestonePackets int
		for _, p := range c.PacketList {
			if m, err := contract.MilestoneOfPacket(p.PacketID); err == nil && m == request.MilestoneID {
				milestonePackets++
				ps := c.State.Packets[p.PacketID]
				if ps == nil || ps.Status != "completed" {
					return c.summary(), fmt.Errorf("milestone %s cannot be accepted while packet %s is not completed", request.MilestoneID, p.PacketID)
				}
			}
		}
		if milestonePackets == 0 {
			return c.summary(), fmt.Errorf("milestone %s has no completed packets to accept", request.MilestoneID)
		}
		gmap, ok := ms.Gate.(map[string]any)
		gateIdentity := evidenceIdentity(ms.Gate)
		if !ok || gmap["pass"] != true || gateIdentity == "" {
			return c.summary(), fmt.Errorf("milestone %s does not have a passing deterministic L2/L3 gate; retry instead of accepting", request.MilestoneID)
		}
		candidate, candErr := c.candidateFingerprint(c.Cwd)
		if candErr != nil || candidate != gateIdentity {
			return c.summary(), fmt.Errorf("milestone %s gate evidence does not match the current repository candidate; re-verify before accepting", request.MilestoneID)
		}

		prev := ms
		ms.HumanGuidance = guidance
		ms.HumanSignoff = &state.PacketSignoff{
			At:        at,
			Reason:    request.Reason,
			Authority: "human",
			Source:    source,
			Candidate: candidate,
		}
		ms.Status = "closed"
		ms.ClosedAt = &at
		c.State.Milestones[request.MilestoneID] = ms
		if c.currentMilestone() == nil && c.finalAcceptanceSatisfied(false) {
			if err := c.finishTask(); err != nil {
				c.State.Milestones[request.MilestoneID] = prev
				c.State.Status = "escalated"
				c.save()
				return c.summary(), err
			}
		} else {
			c.State.Status = "paused"
			if c.currentMilestone() == nil {
				c.Log(fmt.Sprintf("%s: all milestones closed; entering Stage 3 Tier 3 system final acceptance on next run", request.MilestoneID))
			}
		}
		c.touchProgress()
		entry := map[string]any{
			"at":        at,
			"action":    "milestone-accept",
			"milestone": request.MilestoneID,
			"reason":    request.Reason,
			"source":    source,
			"candidate": candidate,
		}
		if guidance != "" {
			entry["guidance"] = guidance
		}
		c.State.Inbox = append(c.State.Inbox, entry)
		c.appendInbox(entry)
		c.appendRetro(fmt.Sprintf("- %s milestone %s: human-triage accepted with L2/L3 gate green (%s)", at, request.MilestoneID, request.Reason))
		_ = c.syncProjectContext()
		c.Log(fmt.Sprintf("%s: human signed off and closed milestone (%s)", request.MilestoneID, request.Reason))
		return c.finishTriage("milestone-accept")
	}
}

// triageFinalAcceptance applies a verified human triage action (remediate,
// retry, or accept) symmetrically to Stage 3 Tier 3 System Final Acceptance.
func (c *Context) triageFinalAcceptance(request MilestoneCommand, source, guidance, at string) (TaskSummary, error) {
	fa := c.State.FinalAcceptance
	if fa == nil {
		return c.summary(), fmt.Errorf("system final acceptance has not started")
	}
	if fa.Status == "passed" {
		return c.summary(), fmt.Errorf("system final acceptance has already passed")
	}
	switch request.Action {
	case "remediate":
		actionable := c.extractActionableAcceptanceFindings("FINAL", fa.Gate, fa.Judge, fa.LiveAcceptance, fa.Remediation)
		if len(actionable) == 0 && guidance != "" {
			actionable = []prompts.RemediationFinding{{
				ID:       "FINAL-HUMAN-01",
				Source:   "human-triage",
				Severity: "major",
				Category: "behavior-mismatch",
				Target:   "FINAL",
				Evidence: "Human-directed remediation guidance: " + guidance,
				Fix:      guidance,
				Status:   "open",
			}}
		}
		if len(actionable) == 0 {
			return c.summary(), fmt.Errorf("system final acceptance has no actionable open defects to remediate; provide guidance or use retry to re-verify")
		}
		candidate, _ := c.candidateFingerprint(c.Cwd)
		if fa.Remediation == nil {
			fa.Remediation = &state.RemediationState{Status: "idle"}
		}
		resetRemediationForRetry(fa.Remediation)
		fa.Remediation.OpenFindings = remediationOpenFindingsAny(actionable)
		fa.Remediation.PendingDirectFix = true
		fa.Remediation.PendingDirectCandidate = candidate
		fa.HumanGuidance = guidance
		fa.HumanSignoff = nil
		fa.Status = "in-progress"
		c.State.Status = "paused"
		entry := map[string]any{
			"at":        at,
			"action":    "milestone-remediate",
			"milestone": "FINAL",
			"reason":    request.Reason,
			"source":    source,
			"defects":   len(actionable),
		}
		if guidance != "" {
			entry["guidance"] = guidance
		}
		c.State.Inbox = append(c.State.Inbox, entry)
		c.appendInbox(entry)
		c.appendRetro(fmt.Sprintf("- %s FINAL acceptance: human-triage direct remediate (%d defect(s); %s)", at, len(actionable), request.Reason))
		c.Log(fmt.Sprintf("FINAL: human armed direct remediation for %d defect(s) before re-verification (%s)", len(actionable), request.Reason))
		return c.finishTriage("milestone-remediate")

	case "retry":
		fa.HumanGuidance = guidance
		fa.HumanSignoff = nil
		fa.Status = "in-progress"
		resetRemediationForRetry(fa.Remediation)
		c.State.Status = "paused"
		entry := map[string]any{
			"at":        at,
			"action":    "milestone-retry",
			"milestone": "FINAL",
			"reason":    request.Reason,
			"source":    source,
		}
		if guidance != "" {
			entry["guidance"] = guidance
		}
		c.State.Inbox = append(c.State.Inbox, entry)
		c.appendInbox(entry)
		c.appendRetro(fmt.Sprintf("- %s FINAL acceptance: human-triage retry (%s)", at, request.Reason))
		c.Log(fmt.Sprintf("FINAL: human re-armed system final acceptance for re-verification (%s)", request.Reason))
		return c.finishTriage("milestone-retry")

	default: // accept
		if c.currentMilestone() != nil {
			return c.summary(), fmt.Errorf("system final acceptance cannot be accepted while milestone %s is still open", c.currentMilestone().ID)
		}
		for _, p := range c.PacketList {
			if m, err := contract.MilestoneOfPacket(p.PacketID); err == nil && m == "FINAL" {
				ps := c.State.Packets[p.PacketID]
				if ps == nil || ps.Status != "completed" {
					return c.summary(), fmt.Errorf("system final acceptance cannot be accepted while packet %s is not completed", p.PacketID)
				}
			}
		}
		gmap, ok := fa.Gate.(map[string]any)
		gateIdentity := evidenceIdentity(fa.Gate)
		if !ok || gmap["pass"] != true || gateIdentity == "" {
			return c.summary(), fmt.Errorf("system final acceptance does not have a passing deterministic L3 gate; retry instead of accepting")
		}
		candidate, candErr := c.candidateFingerprint(c.Cwd)
		if candErr != nil || candidate != gateIdentity {
			return c.summary(), fmt.Errorf("system final acceptance gate evidence does not match the current repository candidate; re-verify before accepting")
		}
		prevStatus, prevCompletedAt, prevGuidance, prevSignoff := fa.Status, fa.CompletedAt, fa.HumanGuidance, fa.HumanSignoff
		fa.HumanGuidance = guidance
		fa.HumanSignoff = &state.PacketSignoff{
			At:        at,
			Reason:    request.Reason,
			Authority: "human",
			Source:    source,
			Candidate: candidate,
		}
		fa.Status = "passed"
		fa.CompletedAt = &at
		if err := c.finishTask(); err != nil {
			fa.Status, fa.CompletedAt, fa.HumanGuidance, fa.HumanSignoff = prevStatus, prevCompletedAt, prevGuidance, prevSignoff
			c.State.Status = "escalated"
			c.save()
			return c.summary(), err
		}
		c.touchProgress()
		entry := map[string]any{
			"at":        at,
			"action":    "milestone-accept",
			"milestone": "FINAL",
			"reason":    request.Reason,
			"source":    source,
			"candidate": candidate,
		}
		if guidance != "" {
			entry["guidance"] = guidance
		}
		c.State.Inbox = append(c.State.Inbox, entry)
		c.appendInbox(entry)
		c.appendRetro(fmt.Sprintf("- %s FINAL acceptance: human-triage accepted with L3 gate green (%s)", at, request.Reason))
		_ = c.syncProjectContext()
		c.Log(fmt.Sprintf("FINAL: human signed off and closed system final acceptance (%s)", request.Reason))
		return c.finishTriage("milestone-accept")
	}
}
