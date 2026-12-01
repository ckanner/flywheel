package machine

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/config"
	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/drivers"
	"github.com/ckanner/flywheel/internal/errs"
	"github.com/ckanner/flywheel/internal/imageinput"
	"github.com/ckanner/flywheel/internal/state"
)

func sessionKey(role, scope string) string { return role + "/" + scope }

func sessionHash(value any) string {
	raw, _ := json.Marshal(value) // all callers pass concrete JSON-safe values
	// Evidence is typed before save and maps after load; canonical key ordering
	// makes a checkpoint's identity independent of that representation.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var canonical any
	_ = decoder.Decode(&canonical)
	raw, _ = json.Marshal(canonical)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func sessionMetrics(ledger *state.SessionLedger, id string) any {
	if ledger != nil && id != "" {
		for _, record := range ledger.Records {
			if record.Last.ID == id {
				return record
			}
		}
	}
	return nil
}

func (c *Context) trackedSessions(role, harness string) bool {
	driverRole := role
	if role == "judge-panel" {
		driverRole = "judge"
	}
	if c.Config.DriverKind(driverRole) == "mock" {
		return false
	}
	return config.SupportsScopedSessions(harness)
}

func (c *Context) scopedSessions(role, harness string) bool {
	if sessionQualityMode(role, c.Config.Sessions) != "scoped" || !c.trackedSessions(role, harness) {
		return false
	}
	p := c.Config.Loops["plan"]
	return role != "plan" || !p.ResidentSessionSet || p.ResidentSession
}

// Acceptance and context changes can reuse history under an unchanged declared
// goal. Applying a received result requires the exact original contract instead.
func (c *Context) sessionIdentities(scope string, a drivers.CallArgs) (string, string, string) {
	if c.State.Planning != nil && (c.Spec == nil || strings.HasPrefix(scope, "planning:")) {
		return c.planningSessionIdentities(scope, a)
	}
	requirements := make([][3]string, 0, len(c.Spec.Requirements))
	for _, r := range c.Spec.Requirements {
		requirements = append(requirements, [3]string{r.ID, r.Title, r.Milestone})
	}
	goal := []any{c.Spec.Goal, c.Spec.NonGoals, requirements}
	contractInput := []any{c.Spec}
	if p := c.Packets[strings.TrimPrefix(scope, "final:")]; p != nil {
		goal = append(goal, p.Goal, p.Requirements, p.Boundaries, p.Body)
		if p.InputImages != nil {
			goal = append(goal, p.InputImages)
		}
		contractInput = append(contractInput, p, p.Body)
	} else {
		for _, milestone := range c.Spec.Milestones {
			if milestone.ID == scope {
				goal = append(goal, [2]string{milestone.ID, milestone.Title})
				break
			}
		}
		for _, p := range c.PacketList {
			if milestone, _ := contract.MilestoneOfPacket(p.PacketID); milestone == scope {
				// Plan/Judge history belongs to this milestone's declared packet
				// goals, not merely its ID. Acceptance-only revisions stay compatible.
				goal = append(goal, []any{p.PacketID, p.Goal, p.Requirements, p.Boundaries, p.Body})
				if p.InputImages != nil {
					goal = append(goal, p.InputImages)
				}
				contractInput = append(contractInput, p, p.Body)
			}
		}
	}
	// A saved terminal result needs its declared credential references, never a
	// currently available credential value. Keep those names when a secret is
	// removed between dispatch and result application, without changing child env.
	identityArgs := a
	identityArgs.APIKeys = map[string]string{}
	for name := range a.APIKeys {
		identityArgs.APIKeys[name] = ""
	}
	if key := c.Config.Channels[a.Binding.Channel].EnvKey; key != nil {
		identityArgs.APIKeys[*key] = ""
	}
	if packet := c.Packets[a.PacketID]; packet != nil && packet.NeedsLiveCredentials {
		if credentials, ok := c.State.Packets[a.PacketID].Evidence.Credentials.(map[string]any); ok {
			if injected, ok := credentials["injected-env"].([]any); ok {
				for _, value := range injected {
					if name, ok := value.(string); ok {
						identityArgs.APIKeys[name] = ""
					}
				}
			}
		}
	}
	bindingInput := []any{config.SessionPolicyVersion, a.Binding, a.Model, a.PermissionMode,
		c.Config.Channels[a.Binding.Channel].EnvKey, sessionRuntimeIdentity(identityArgs)}
	if a.Binding.NativeProfile != "" {
		bindingInput = append(bindingInput, c.Config.NativeProfiles[a.Binding.NativeProfile])
	}
	if a.SessionMode != "" {
		bindingInput = append(bindingInput, a.SessionMode)
	}
	binding := sessionHash(bindingInput)
	return binding, sessionHash(goal), sessionHash(contractInput)
}

func (c *Context) planningSessionIdentities(scope string, a drivers.CallArgs) (string, string, string) {
	identityArgs := a
	identityArgs.APIKeys = map[string]string{}
	for key := range a.APIKeys {
		identityArgs.APIKeys[key] = ""
	}
	if key := c.Config.Channels[a.Binding.Channel].EnvKey; key != nil {
		identityArgs.APIKeys[*key] = ""
	}
	binding := sessionHash([]any{config.SessionPolicyVersion, a.Binding, a.Model, a.PermissionMode,
		sessionRuntimeIdentity(identityArgs), c.Config.NativeProfiles[a.Binding.NativeProfile], a.SessionMode})
	p := c.State.Planning
	return binding, sessionHash([]any{p.Brief.Goal, p.Brief.OriginalRequest, scope}),
		sessionHash([]any{p.Brief, p.InputRevision, p.CurrentDesign, p.CurrentPlans, p.Feedback, c.State.PreparationSource})
}

// Persist the original role boundary so restart cannot reset its baseline to
// an already-mutated candidate. Review/Judge also bind the actual input proof.
func (c *Context) sessionGuard(role, scope string) (string, error) {
	if c.State.Planning != nil && (planningRole(role) || role == "plan") {
		return c.planningGuard()
	}
	switch role {
	case "execute":
		return c.inputImageGuard(c.Packets[scope])
	case "plan":
		return c.planScopeIdentity()
	case "review":
		packet := c.Packets[strings.TrimPrefix(scope, "final:")]
		if packet == nil {
			return "", fmt.Errorf("session review scope has no current packet")
		}
		identity, err := c.verificationIdentity(packet)
		if err != nil {
			return "", err
		}
		evidence := c.State.Packets[packet.PacketID].Evidence
		return sessionHash([]any{identity, evidence.L1, evidence.FinalGate, evidence.DefectInjection}), nil
	case "judge", "judge-panel":
		candidate, err := c.candidateFingerprint(c.Cwd)
		if err != nil {
			return "", err
		}
		return sessionHash([]any{candidate, c.State.Milestones[scope].Gate}), nil
	default: // Other stage roles have no image or verification input guard.
		return "", nil
	}
}

func rejectChangedSessionGuard(role, before, after string, result *drivers.Result) {
	if before == "" || after == "" || before == after {
		return
	}
	result.Session.ResumeCandidate = false
	result.ErrorCode = errs.INVALID_REQUEST
	message := fmt.Sprintf("%s role guard changed during the recorded invocation; result rejected and history retired", role)
	result.ErrorMessage = &message
}

func (c *Context) sessionRecord(role, scope string) *state.SessionRecord {
	if c.State.Sessions == nil {
		return nil
	}
	return c.State.Sessions.Records[sessionKey(role, scope)]
}

func (c *Context) sessionReplay(role, scope string) bool {
	r := c.sessionRecord(role, scope)
	return r != nil && r.Last.Status == "received"
}

func (c *Context) sessionGuardViolated(role, scope string) bool {
	r := c.sessionRecord(role, scope)
	return r != nil && r.Last.GuardBefore != "" && r.Last.GuardAfter != "" && r.Last.GuardBefore != r.Last.GuardAfter
}

func timeoutRecoverySource(result drivers.Result) string {
	if result.IdleTimedOut {
		return "watchdog:idle-timeout"
	}
	if result.WallTimedOut {
		return "watchdog:wall-timeout"
	}
	return "watchdog:timeout"
}

// canAutoRecoverTimeout checks the strict mechanical boundary for automatic
// timeout thread retirement (docs/design.md §6.1, OBS-59):
//   - real watchdog timeout (not user cancellation, not truncation)
//   - confirmed process-group cleanup with zero CleanupError
//   - verified dispatch (Dispatch=="dispatched", Outcome=="unknown"; legacy
//     unknown-dispatch calls still require explicit human reconciliation)
//   - safe role side-effect boundary:
//   - read-only roles: GuardBefore != "" && GuardBefore == GuardAfter
//   - execute role: packet exists and !NeedsLiveCredentials
func (c *Context) canAutoRecoverTimeout(role, scope string, r *state.SessionRecord, result drivers.Result) bool {
	if c.err() != nil || !result.TimedOut || result.Truncated {
		return false
	}
	s := result.Session
	if s == nil || s.RequestID != r.Last.ID || !s.CleanupConfirmed || result.CleanupError != "" {
		return false
	}
	if r.Last.CandidateAfter == "" || r.Last.Dispatch != "dispatched" || r.Last.Outcome != "unknown" {
		return false
	}
	if r.Configuration != nil && r.Configuration.SessionMode == "legacy-plan" {
		return false
	}
	if role == "execute" {
		pkt := c.Packets[scope]
		return pkt != nil && !pkt.NeedsLiveCredentials
	}
	if abandonableSessionRole(role) {
		return r.Last.GuardBefore != "" && r.Last.GuardAfter == r.Last.GuardBefore
	}
	return false
}

func (c *Context) autoRetireTimedOutSession(key, role, scope string, args drivers.CallArgs, r *state.SessionRecord, result drivers.Result) error {
	c.recordSpawnMetrics(spawnMetricsArgs{
		role:      role,
		packetID:  args.PacketID,
		model:     args.Model,
		channel:   args.Binding.Channel,
		prompt:    args.Prompt,
		result:    &result,
		errorCode: errs.TIMEOUT,
	})
	oldThread := r.ThreadID
	if oldThread == "" {
		oldThread = r.Last.RequestedThread
	}
	source := timeoutRecoverySource(result)
	reason := "automatic timeout recovery (" + source + "): confirmed cleanup within safe side-effect boundary; retired timed-out thread for fresh retry"
	r.Last.Abandon = &state.SessionAbandon{
		At:         c.nowISO(),
		Reason:     reason,
		Authority:  "engine-timeout-policy",
		Invocation: r.Last.ID,
		ThreadID:   oldThread,
		Source:     source,
	}
	r.Last.Status = "abandoned"
	r.Action = "abandon"
	r.Reason = reason
	r.ResumeCandidate = false
	r.ThreadID = ""
	r.Context = nil
	c.Log(fmt.Sprintf("session %s: auto-retired timed-out invocation %s (%s); starting fresh on next retry", key, r.Last.ID, source))
	c.appendRetro(fmt.Sprintf("- %s session %s: engine-timeout-policy retired timed-out invocation %s (%s)", c.nowISO(), key, r.Last.ID, source))
	c.save()
	return c.fatal
}

func (c *Context) sessionBlock(key, detail string) error {
	err := fmt.Errorf("session %s requires reconciliation: %s; resume and fresh replay are blocked", key, detail)
	c.State.Status = "escalated"
	entry := map[string]any{"at": c.nowISO(), "reason": err.Error(), "session-key": key}
	c.State.Inbox = append(c.State.Inbox, entry)
	c.appendInbox(entry)
	if c.State.Sessions != nil {
		if r := c.State.Sessions.Records[key]; r != nil {
			r.Action, r.Reason, r.ResumeCandidate = "wait", detail, false
		}
	}
	c.save()
	if c.fatal == nil {
		c.fatal = err
	}
	return c.fatal
}

func safeSessionOutcome(r drivers.Result, id string) bool {
	s := r.Session
	return s != nil && s.RequestID == id && s.CleanupConfirmed && r.CleanupError == "" &&
		(s.Dispatch == "dispatched" || s.Dispatch == "not-dispatched") &&
		(s.Outcome == "completed" || s.Outcome == "failed" || s.Outcome == "cancelled")
}

func applySessionFacts(record *state.SessionRecord, result drivers.Result, digest, candidate string) {
	s := result.Session
	// Native persistence preserves inspectable history; only the saved scoped
	// policy may make it eligible for managed reuse. Older records without an
	// explicit policy retain their original persistence semantics.
	reusable := record.Last.Persistent && (record.Configuration == nil || record.Configuration.SessionMode != "fresh")
	record.Last.ReceiptDigest, record.Last.CandidateAfter = digest, candidate
	record.Last.Status, record.ResumeCandidate = "blocked", false
	if s != nil {
		record.Last.Dispatch, record.Last.Outcome = s.Dispatch, s.Outcome
		record.Last.CleanupConfirmed, record.Last.UsageStatus = s.CleanupConfirmed, s.UsageStatus
		record.Protocol = s.Protocol
		if s.RequestID == record.Last.ID && s.SessionID != "" {
			record.ThreadID = s.SessionID
		}
	}
	truncatedSafe := !result.Truncated || (record.Last.CandidateBefore != "" && candidate == record.Last.CandidateBefore &&
		record.Last.GuardBefore == record.Last.GuardAfter)
	if safeSessionOutcome(result, record.Last.ID) && candidate != "" && truncatedSafe {
		record.Last.Status = "received"
		record.ResumeCandidate = reusable && s.ResumeCandidate && s.SessionID != ""
		// A proven startup/admission failure did not touch the previously
		// confirmed history. Keep that checkpoint for the existing bounded retry,
		// unless the resume itself failed from output/frame truncation or context
		// overflow (retrying the same oversized thread would fail deterministically).
		if reusable && record.Last.RequestedThread != "" && (s.SessionID == "" || s.SessionID == record.Last.RequestedThread) &&
			s.Dispatch == "not-dispatched" && s.Outcome != "completed" &&
			!result.Truncated && result.ErrorCode != errs.CONTEXT_WINDOW_EXCEEDED {
			record.ThreadID, record.ResumeCandidate = record.Last.RequestedThread, true
		}
	}
	observeSessionQuality(record, result)
}

var persistSessionReceipt = state.WriteSessionReceipt
var loadSessionReceipt = state.ReadSessionReceipt

func (c *Context) readSessionResult(key string, r *state.SessionRecord) (*state.SessionReceipt, drivers.Result, string, error) {
	receipt, digest, err := loadSessionReceipt(c.TaskDir, key, r.Last.ID, r.Last.ReceiptDigest)
	if err != nil {
		return nil, drivers.Result{}, "", err
	}
	if receipt.Cwd != r.Cwd || receipt.Binding != r.Binding {
		return nil, drivers.Result{}, "", fmt.Errorf("receipt binding or directory changed")
	}
	var result drivers.Result
	if err := json.Unmarshal(receipt.Result, &result); err != nil {
		return nil, result, "", err
	}
	s := result.Session
	if s == nil || s.RequestID != r.Last.ID || s.Protocol == "" ||
		(s.Dispatch != "dispatched" && s.Dispatch != "not-dispatched" && s.Dispatch != "unknown") ||
		(s.Outcome != "completed" && s.Outcome != "failed" && s.Outcome != "cancelled" && s.Outcome != "unknown") ||
		(s.UsageStatus != "complete" && s.UsageStatus != "partial" && s.UsageStatus != "unknown") {
		return nil, result, "", fmt.Errorf("receipt invocation identity or facts are invalid")
	}
	if u := result.Usage; (u != nil && (u.Input < 0 || u.Output < 0 || u.Reasoning < 0 || u.CacheRead < 0 || u.CacheWrite < 0 || u.TotalTokens < 0)) || (result.CostUSD != nil && *result.CostUSD < 0) {
		return nil, result, "", fmt.Errorf("receipt usage or cost is invalid")
	}
	if r.Role != "execute" && (r.Last.GuardBefore == "" || receipt.GuardBefore != r.Last.GuardBefore) {
		return nil, result, "", fmt.Errorf("original role guard checkpoint is missing or mismatched")
	}
	if !safeSessionOutcome(result, r.Last.ID) {
		// The bound receipt can attest usage without granting permission to
		// replay effects. Return that evidence so recovery accounts it first.
		return receipt, result, digest, fmt.Errorf("dispatch, outcome or cleanup remains unknown")
	}
	if r.Role != "execute" {
		if receipt.GuardAfter == "" {
			return receipt, result, digest, fmt.Errorf("terminal role guard checkpoint is missing")
		}
		rejectChangedSessionGuard(r.Role, receipt.GuardBefore, receipt.GuardAfter, &result)
	}
	return receipt, result, digest, nil
}

func (c *Context) accountSessionReceipt(r *state.SessionRecord, result drivers.Result) {
	if result.Recovered && r.Last.Accounted && r.Last.Accounting != nil {
		if err := c.reconcileSessionAccounting(r, result); err != nil && c.fatal == nil {
			c.fatal = err
		}
		return
	}
	packetID := ""
	if r.Role == "execute" || r.Role == "review" {
		packetID = strings.TrimPrefix(r.Scope, "final:")
	}
	c.recordSpawnMetrics(spawnMetricsArgs{role: r.Role, packetID: packetID, model: result.Model, result: &result, attempt: &r.Last.Attempt})
}

// Always reconcile under the task lease, including after a mode/backend change.
// A lost terminal receipt never grants permission to repeat its possible effects.
func (c *Context) reconcileSessionReceipts() error {
	if err := c.reconcileWorkerPrewarm(); err != nil {
		return err
	}
	if legacy, ok := c.State.PlanSession.(map[string]any); ok && legacy["outcome-unknown"] == true {
		return c.sessionBlock("plan/legacy", "previous resident Plan result remains unknown")
	}
	if c.State.Sessions == nil {
		return nil
	}
	for key, r := range c.State.Sessions.Records {
		if r.Last.Status != "intent" && r.Last.Status != "blocked" && (r.Last.Status != "received" || r.Last.Accounted) {
			continue
		}
		recovered := r.Last.Status != "received"
		receipt, result, digest, err := c.readSessionResult(key, r)
		if err != nil && r.Last.Recovery != nil {
			if recoveryErr := c.recoverSessionReceipt(key, r); recoveryErr == nil {
				receipt, result, digest, err = c.readSessionResult(key, r)
			} else if receipt == nil {
				err = recoveryErr
			}
		}
		if err != nil {
			if receipt != nil {
				r.Last.GuardAfter = receipt.GuardAfter
				applySessionFacts(r, result, digest, receipt.CandidateAfter)
				// A missing post-call proof still forbids application even when
				// the process itself has an otherwise safe terminal result.
				r.Last.Status, r.ResumeCandidate = "blocked", false
				c.accountSessionReceipt(r, result)
			}
			return c.sessionBlock(key, err.Error())
		}
		r.Last.GuardAfter = receipt.GuardAfter
		applySessionFacts(r, result, digest, receipt.CandidateAfter)
		// Attribution does not depend on today's candidate, binding or guards.
		// Account the original bound receipt before any replay prerequisite can
		// block it, keeping the role result unconsumed for normal application.
		c.accountSessionReceipt(r, result)
		if r.Last.Status != "received" {
			return c.sessionBlock(key, "terminal candidate checkpoint is missing")
		}
		if recovered {
			r.Action, r.Reason = "reconcile", "durable terminal receipt recovered; apply without dispatch"
		}
		c.save()
		if c.fatal != nil {
			return c.fatal
		}
	}
	return nil
}

// Resolve before computing any runtime/history identity, including manual
// takeover. Native Kimi uses the managed ledger, never legacy CLI history IDs.
func (c *Context) resolveInvocationNative(role string, args *drivers.CallArgs) error {
	if args.Binding.NativeProfile != "" {
		profile, exists := c.Config.NativeProfiles[args.Binding.NativeProfile]
		if !exists || profile.Harness != args.Binding.Harness {
			return fmt.Errorf("native profile %q does not support %s", args.Binding.NativeProfile, args.Binding.Harness)
		}
		args.Native = profile.Options
	}
	if args.Binding.Harness == "kimi" && (len(args.Native) != 0 || args.Binding.NativeProfile != "") {
		var native struct {
			Version int    `json:"version"`
			Mode    string `json:"mode"`
		}
		if err := json.Unmarshal(args.Native, &native); err != nil || native.Version != 1 || (native.Mode != "agent" && native.Mode != "swarm" && native.Mode != "tower") {
			return fmt.Errorf("native Kimi history requires a valid version 1 agent, swarm or tower profile")
		}
		if native.Mode == "tower" {
			args.SessionMode = "fresh"
		} else if args.SessionMode == "" && role == "plan" && c.Config.Loops["plan"].ResidentSession &&
			c.Config.Sessions.ModeForRole("plan") == "fresh" && c.Config.Sessions.Roles["plan"] != "fresh" {
			// Preserve the explicit legacy resident intent through real scoped
			// receipts. A deliberate role-level fresh selection still wins.
			args.SessionMode = "scoped"
		}
	}
	return nil
}

// Received results remain replayable until their stage and accounting are saved
// together. requestId correlates evidence; it is not a backend idempotency key.
func (c *Context) invokeScoped(role, scope string, args drivers.CallArgs, call func(drivers.CallArgs) drivers.Result) (out drivers.Result, callErr error) {
	defer c.measureManagedInvocation(role, scope)()
	args.Subscription = c.Config.Subscription
	if c.State.Planning != nil && !planningRole(role) && role != "plan" {
		if err := c.admitReviewedExecution(); err != nil {
			return drivers.Result{}, err
		}
	}
	if err := c.resolveInvocationNative(role, &args); err != nil {
		return drivers.Result{}, err
	}
	if c.parallel != nil {
		release, err := c.parallel.enter(c, args.Binding.Channel)
		if err != nil {
			return drivers.Result{}, err
		}
		c.parallel.release = release
		defer func() {
			if callErr != nil {
				c.parallel.finishTurn()
			}
		}()
	}

	if err := c.err(); err != nil {
		return drivers.Result{}, err
	}
	if err := c.reconcileSessionReceipts(); err != nil {
		return drivers.Result{}, err
	}
	if c.State.Planning != nil && !c.sessionReplay(role, scope) {
		pending, err := c.planningQueuePending()
		if err != nil {
			return drivers.Result{}, err
		}
		if pending {
			return drivers.Result{}, errPlanningQueued
		}
	}
	key := sessionKey(role, scope)
	if c.sessionReports == nil {
		c.sessionReports = map[string][]byte{}
	}
	r := c.sessionRecord(role, scope)
	if err := c.checkPendingSessionRole(key, role, scope); err != nil {
		return drivers.Result{}, err
	}
	if err := c.resolveInvocationImages(role, scope, &args); err != nil {
		return drivers.Result{}, err
	}
	var scopeErr error
	args.CandidateScope, scopeErr = c.sharedInvocationScope(role, scope)
	if scopeErr != nil {
		return drivers.Result{}, scopeErr
	}
	if r != nil && (r.Last.Status == "received" || args.ExpectedSessionID != "") {
		args.CandidateScope = r.CandidateScope
	}
	args.WorkspaceCwd = c.WorkspaceCwd
	// A terminal result from the previous version must first reconcile with its
	// original identity. A later invocation may rebuild in the project workspace.
	if r != nil && (r.Last.Status == "received" || (r.WorkspaceCwd == "" && r.Cwd == c.WorkspaceCwd)) {
		args.WorkspaceCwd = r.WorkspaceCwd
	}
	args.SessionTitle = c.sessionTitle(role, scope)
	originalPrompt := args.Prompt
	args.Prompt = c.sessionPrompt(role, scope, args)
	tracked, scoped := c.trackedSessions(role, args.Binding.Harness), c.scopedSessions(role, args.Binding.Harness)
	if args.SessionMode != "" {
		scoped = args.SessionMode == "scoped" && tracked
	}
	if r == nil && !tracked {
		return call(args), nil
	}
	if r != nil && r.Last.Status != "received" && !tracked {
		r.ResumeCandidate, r.Action, r.Reason = false, "rebuild", "backend does not support durable invocation tracking"
		c.save()
		if err := c.err(); err != nil {
			return drivers.Result{}, err
		}
		return call(args), nil
	}
	cwd, err := canonicalDirectory(args.Cwd)
	if err != nil {
		return drivers.Result{}, err
	}
	args.Cwd = cwd
	binding, goal, contractIdentity := c.sessionIdentities(scope, args)
	if r != nil && r.Last.Status == "received" {
		// Plan may have changed its own contracts. The exact post-call candidate
		// plus its original outside-contract guard bind those permitted outputs.
		if r.Task != c.TaskDir || r.Cwd != cwd || r.Binding != binding || (role != "plan" && (r.Goal != goal || r.Contract != contractIdentity)) {
			return drivers.Result{}, c.sessionBlock(key, "pending result belongs to different task, binding, goal or contract")
		}
		receipt, result, _, err := c.readSessionResult(key, r)
		if err != nil {
			return drivers.Result{}, c.sessionBlock(key, err.Error())
		}
		candidate, err := c.sessionCandidateFingerprint(cwd, args.CandidateScope)
		if err != nil || candidate != receipt.CandidateAfter {
			return drivers.Result{}, c.sessionBlock(key, "candidate changed after the recorded terminal result")
		}
		guard, err := c.sessionGuard(role, scope)
		if err != nil || guard != receipt.GuardAfter {
			return drivers.Result{}, c.sessionBlock(key, "role guard or original verification evidence changed after the recorded result")
		}
		c.sessionReports[key] = receipt.Report
		c.Log(fmt.Sprintf("session %s: reconcile invocation %s without model dispatch", key, r.Last.ID))
		return result, nil
	}
	if c.State.Sessions == nil {
		c.State.Sessions = &state.SessionLedger{Version: 2, Records: map[string]*state.SessionRecord{}}
	}
	c.State.Sessions.Version = max(2, c.State.Sessions.Version)
	action, reason, generation, thread := "create", "first invocation in this role scope", 1, ""
	protocol := "flywheel/admission-v1"
	if r != nil {
		generation = r.Generation
		if scoped && r.Task == c.TaskDir && r.Cwd == cwd && r.Binding == binding && r.Goal == goal && r.ResumeCandidate {
			action, reason, thread = "resume", "same role, goal and effective binding after confirmed terminal receipt", r.ThreadID
			protocol = r.Protocol
		} else {
			action, reason, generation = "rebuild", "history unavailable or scope, goal, directory or binding changed", generation+1
		}
	}
	if action == "resume" {
		if qualityReason := sessionQualityReason(role, r, c.Config.Sessions.Quality); qualityReason != "" {
			action, reason, generation, thread = "rebuild", qualityReason, generation+1, ""
		}
	}
	if !scoped && len(args.Native) == 0 && role == "plan" && args.SessionID != "" && c.Config.Sessions.Roles["plan"] != "fresh" {
		action, reason, thread = "resume", "explicit legacy resident Plan binding matched", args.SessionID
	}
	if args.ExpectedSessionID != "" && (thread != args.ExpectedSessionID || action != "resume") {
		return drivers.Result{}, fmt.Errorf("exact session resume refused: %s", reason)
	}
	candidate, err := c.sessionCandidateFingerprint(cwd, args.CandidateScope)
	if err != nil {
		return drivers.Result{}, err
	}
	guardBefore, err := c.sessionGuard(role, scope)
	if err != nil {
		return drivers.Result{}, err
	}
	attempt := 0
	if ps := c.State.Packets[scope]; ps != nil {
		attempt = ps.Attempts
	}
	previous := r
	contextArgs := args
	contextArgs.Prompt = originalPrompt
	contextCheckpoint, contextPrompt := c.sessionContextPrompt(role, scope, action, candidate, previous, contextArgs)
	contextArgs.Prompt = contextPrompt
	args.Prompt = c.sessionPrompt(role, scope, contextArgs)
	if action == "rebuild" {
		args.Prompt = sessionRebuildHandoff(previous, reason) + args.Prompt
	}
	historyMode := "fresh"
	if scoped {
		historyMode = "scoped"
	} else if action == "resume" && role == "plan" {
		historyMode = "legacy-plan"
	}
	// Fresh governs input history, not whether a native client can inspect the
	// completed session. These machine adapters otherwise delete fresh history.
	// Record the exact request for lifecycle matching and later read-only recovery.
	persistent := scoped || args.Binding.Harness == "codex-pro" || args.Binding.Harness == "claude-code-pro" || args.Binding.Harness == "antigravity"
	r = &state.SessionRecord{Context: contextCheckpoint, Configuration: &state.SessionConfiguration{InputImages: imageinput.Describe(args.Images), Subscription: args.Subscription, EvidenceOnly: args.EvidenceOnly, NativeOptions: args.Native, NativeProfile: args.Binding.NativeProfile, Harness: args.Binding.Harness, Model: args.Model, Provider: args.Binding.Provider, Channel: args.Binding.Channel, Thinking: args.Binding.Thinking, Permission: args.PermissionMode, SessionMode: historyMode}, Task: c.TaskDir, Role: role, Scope: scope, Cwd: cwd, WorkspaceCwd: args.WorkspaceCwd, CandidateScope: args.CandidateScope, Binding: binding, Goal: goal, Contract: contractIdentity,
		Generation: generation, Action: action, Reason: reason, ThreadID: thread,
		Quality: nextSessionQuality(previous, action, reason),
		Last: &state.SessionInvocation{EngineRunID: c.runID, ID: "call-" + rand.Text(), Status: "intent", StartedAt: c.nowISO(), Attempt: attempt,
			Persistent: persistent, RequestedThread: thread, CandidateBefore: candidate, GuardBefore: guardBefore,
			Dispatch: "unknown", Outcome: "unknown", UsageStatus: "unknown"}}
	r.Last.DecisionID = c.executionDecisionForInvocation(r)
	if !persistent {
		r.ThreadID = ""
	}
	c.State.Sessions.Records[key] = r
	if err := c.prepareSessionLifecycle(r, &args); err != nil {
		return drivers.Result{}, err
	}
	c.save()
	if c.fatal != nil {
		return drivers.Result{}, c.fatal
	}
	args.SessionID, args.PersistentSession, args.RequestID = thread, persistent, r.Last.ID
	if len(args.Native) != 0 {
		args.Managed = &drivers.NativeAdmission{Version: 1, RunID: c.runID, InvocationID: r.Last.ID,
			Role: role, Scope: scope, CandidateID: candidate, Channel: args.Binding.Channel, TaskDir: c.TaskDir}
	}
	c.Log(fmt.Sprintf("session %s: %s (%s)", key, action, reason))
	var result drivers.Result
	cancelledBeforeDispatch := c.err() != nil
	if cancelledBeforeDispatch {
		// Go has not called the adapter, so this exact invocation has no
		// backend effects or charges. Save that positive local fact instead
		// of leaving an ambiguous intent or inventing a physical exit code.
		r.Reason = "cancelled locally before adapter dispatch; no backend call or charge"
		result = drivers.Result{Harness: args.Binding.Harness, Model: args.Model, Cancelled: true,
			Usage: &drivers.Usage{}, CostUSD: new(float64),
			Session: &drivers.SessionOutcome{Protocol: protocol, RequestID: args.RequestID,
				Dispatch: "not-dispatched", Outcome: "cancelled", CleanupConfirmed: true, UsageStatus: "complete"}}
	} else {
		if err := c.claimReviewPrewarm(role, scope, &args); err != nil {
			return drivers.Result{}, err
		}
		liveTrace := openLiveTrace(c.TaskDir, key, role, scope, r, args, c.nowISO)
		if liveTrace != nil {
			prevOnEvent := args.OnEvent
			args.OnEvent = func(line string) {
				liveTrace.event(line)
				if prevOnEvent != nil {
					prevOnEvent(line)
				}
			}
		}
		result = call(args)
		result.WirePromptBytes = len(args.Prompt)
		liveTrace.finish(result)
		if args.Prewarm != nil {
			if err := args.Prewarm.Close(); err != nil {
				result.CleanupError = strings.TrimPrefix(result.CleanupError+"; "+err.Error(), "; ")
			}
		}
	}
	if result.Session != nil {
		unsent := safeSessionOutcome(result, r.Last.ID) && result.Session.Dispatch == "not-dispatched" && result.Session.Outcome != "completed"
		invalid := thread != "" && ((result.Session.SessionID != "" && result.Session.SessionID != thread) || (!unsent && (result.Session.SessionID != thread || !result.Session.ResumeAccepted)))
		for otherKey, other := range c.State.Sessions.Records {
			if otherKey != key && result.Session.SessionID != "" && other.ThreadID == result.Session.SessionID && other.Protocol == result.Session.Protocol {
				invalid = true
			}
		}
		if invalid {
			result.Session.Dispatch, result.Session.Outcome, result.Session.UsageStatus = "unknown", "unknown", "unknown"
			result.Session.ResumeCandidate, result.Session.SessionID = false, ""
			result.Usage, result.CostUSD = nil, nil
		}
	}
	if result.Session == nil || result.Session.RequestID != r.Last.ID {
		result.Session = &drivers.SessionOutcome{RequestID: r.Last.ID, Protocol: "unconfirmed", Dispatch: "unknown", Outcome: "unknown", UsageStatus: "unknown"}
		result.Usage, result.CostUSD = nil, nil
	}
	after, snapshotErr := c.sessionCandidateFingerprint(cwd, args.CandidateScope)
	guardAfter, guardErr := c.sessionGuard(role, scope)
	rejectChangedSessionGuard(role, guardBefore, guardAfter, &result)
	var report []byte
	if role == "execute" {
		report, _ = readUnitReport(cwd, filepath.Join(c.taskDirPrefix(), "reports", scope+".done.json"))
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return drivers.Result{}, c.sessionBlock(key, "result cannot be serialized")
	}
	digest, err := persistSessionReceipt(c.TaskDir, key, state.SessionReceipt{Version: 1, InvocationID: r.Last.ID, Key: key,
		Task: c.TaskDir, Cwd: cwd, Binding: binding, CandidateAfter: after, GuardBefore: guardBefore, GuardAfter: guardAfter, Report: report, Result: raw})
	if err != nil {
		return drivers.Result{}, c.sessionBlock(key, "terminal receipt could not be saved: "+err.Error())
	}
	r.Last.GuardAfter = guardAfter
	applySessionFacts(r, result, digest, after)
	if c.sessionGuardViolated(role, scope) {
		r.Reason = *result.ErrorMessage
	}
	c.sessionReports[key] = report
	c.save()
	if c.fatal != nil {
		return drivers.Result{}, c.fatal
	}
	if snapshotErr == nil && guardErr == nil && r.Last.Status == "blocked" && c.canAutoRecoverTimeout(role, scope, r, result) {
		if err := c.autoRetireTimedOutSession(key, role, scope, args, r, result); err != nil {
			return drivers.Result{}, err
		}
		return result, nil
	}
	if snapshotErr != nil || guardErr != nil || r.Last.Status == "blocked" {
		c.recordSpawnMetrics(spawnMetricsArgs{role: role, packetID: args.PacketID, model: args.Model, channel: args.Binding.Channel, prompt: args.Prompt, result: &result})
		return result, c.sessionBlock(key, "dispatch, outcome, cleanup or terminal candidate is unconfirmed")
	}
	if c.err() != nil {
		// Cancellation prevents stage application, not durable accounting of
		// the invocation that already returned. Keep normal results received
		// for later replay; a local no-dispatch admission has no stage output.
		c.recordSpawnMetrics(spawnMetricsArgs{role: role, packetID: args.PacketID, model: args.Model, channel: args.Binding.Channel, prompt: args.Prompt, result: &result})
		if cancelledBeforeDispatch {
			c.consumeSession(role, scope)
		}
		c.save()
		return result, c.err()
	}
	return result, nil
}

func (c *Context) checkPendingSessionRole(key, role, scope string) error {
	if c.State.Sessions != nil {
		for otherKey, other := range c.State.Sessions.Records {
			if otherKey != key && other.Last.Status == "received" && !(role == "judge-panel" && other.Role == "judge" && other.Scope == scope) && !(role == "judge" && other.Role == "judge-panel" && other.Scope == scope) {
				return c.sessionBlock(otherKey, "apply the recorded role result before starting another invocation")
			}
		}
	}
	return nil
}

func (c *Context) consumeSession(role, scope string) {
	if r := c.sessionRecord(role, scope); r != nil && r.Last.Status == "received" {
		r.Last.Status = "consumed"
	}
}

func (c *Context) retireSession(role, scope, reason string) {
	if r := c.sessionRecord(role, scope); r != nil {
		r.ResumeCandidate, r.Reason = false, reason
		if r.Last.Accounted {
			c.consumeSession(role, scope)
		}
	}
}

func (c *Context) pendingSessionMilestone(milestone string) bool {
	if c.State.Sessions == nil {
		return false
	}
	for _, r := range c.State.Sessions.Records {
		scope := strings.TrimPrefix(r.Scope, "final:")
		if r.Last.Status == "received" && r.Role != "plan" && (scope == milestone || strings.HasPrefix(scope, strings.ReplaceAll(milestone, "-", "")+"-")) {
			return true
		}
	}
	return false
}
