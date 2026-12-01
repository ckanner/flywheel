package machine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/config"
	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/drivers"
	"github.com/ckanner/flywheel/internal/errs"
	"github.com/ckanner/flywheel/internal/planning"
	"github.com/ckanner/flywheel/internal/prompts"
	"github.com/ckanner/flywheel/internal/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestV046Plane1Stage3InvariantsAndFinalTriage(t *testing.T) {
	fx := newGitFixture(t)
	cfg, err := config.Load(fx.taskDir, fx.root)
	require.NoError(t, err)
	spec, err := contract.LoadSpec(fx.taskDir)
	require.NoError(t, err)
	pkts, err := contract.LoadPackets(fx.taskDir, spec)
	require.NoError(t, err)
	st, err := state.Load(fx.taskDir)
	require.NoError(t, err)

	pktMap := map[string]*contract.Packet{}
	for _, p := range pkts {
		pktMap[p.PacketID] = p
		st.Packets[p.PacketID] = &state.PacketState{
			Milestone: "M-01",
			Status:    "completed",
			Route:     p.Route,
		}
	}
	c := &Context{
		TaskDir:     fx.taskDir,
		Cwd:         fx.root,
		metricsFile: filepath.Join(fx.taskDir, "metrics.jsonl"),
		Config:      cfg,
		Spec:        spec,
		Packets:     pktMap,
		PacketList:  pkts,
		State:       st,
		Drivers:     happyDrivers().set(),
		EnvLookup:   func(string) (string, bool) { return "test-token", true },
		Now:         time.Now,
		Log:         func(string) {},
	}

	// 1. deterministicFinalAcceptanceTier & finalAcceptanceSatisfied matrix.
	c.Config.Acceptance.FinalTier = "off"
	tier, decided, _ := c.deterministicFinalAcceptanceTier()
	assert.True(t, decided)
	assert.Equal(t, "tier-standard", tier)
	assert.True(t, c.finalAcceptanceSatisfied(false))

	c.Config.Acceptance.FinalTier = "always"
	tier, decided, _ = c.deterministicFinalAcceptanceTier()
	assert.True(t, decided)
	assert.Equal(t, "tier-system-final", tier)
	assert.False(t, c.finalAcceptanceSatisfied(true))

	c.Config.Acceptance.FinalTier = "auto"
	c.State.FinalAcceptance = &state.FinalAcceptanceState{Tier: "tier-system-final", Status: "escalated"}
	tier, decided, _ = c.deterministicFinalAcceptanceTier()
	assert.True(t, decided)
	assert.Equal(t, "tier-system-final", tier)
	assert.False(t, c.finalAcceptanceSatisfied(true))

	c.State.FinalAcceptance.Status = "passed"
	assert.True(t, c.finalAcceptanceSatisfied(false))

	c.State.FinalAcceptance = nil
	c.Spec.SystemJourneys = []contract.LiveJourney{{ID: "SJ-01", Goal: "e2e"}}
	tier, decided, _ = c.deterministicFinalAcceptanceTier()
	assert.True(t, decided)
	assert.Equal(t, "tier-system-final", tier)

	c.Spec.SystemJourneys = nil
	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{Mode: "required"}
	tier, decided, _ = c.deterministicFinalAcceptanceTier()
	assert.True(t, decided)
	assert.Equal(t, "tier-system-final", tier)

	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{Mode: "optional", Server: &contract.LiveAcceptanceServer{Cmd: "true", ReadyURL: "http://127.0.0.1:${PORT}"}}
	c.Config.JEV.Enabled = false
	tier, decided, _ = c.deterministicFinalAcceptanceTier()
	assert.True(t, decided)
	assert.Equal(t, "tier-system-final", tier)

	c.Spec.LiveAcceptance = nil
	tier, decided, _ = c.deterministicFinalAcceptanceTier()
	assert.True(t, decided)
	assert.Equal(t, "tier-standard", tier)

	c.Config.JEV.Enabled = true
	_, decided, _ = c.deterministicFinalAcceptanceTier()
	assert.False(t, decided)
	assert.True(t, c.finalAcceptanceSatisfied(true))
	assert.False(t, c.finalAcceptanceSatisfied(false))

	// JEV enabled but unreachable falls back deterministically in selectFinalAcceptanceTier.
	enableMockJEV(t, fx.taskDir, c.Config, "http://127.0.0.1:1/v1/systemone")
	c.Config.JEV.TimeoutMS = 200
	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{Mode: "optional", Server: &contract.LiveAcceptanceServer{Cmd: "true", ReadyURL: "http://127.0.0.1:${PORT}"}}
	tier, _ = c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-system-final", tier)
	c.Spec.LiveAcceptance = nil
	tier, _ = c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-standard", tier)

	// 2. OBS-63: finishTask refuses completed when Tier 3 is required and unpassed.
	c.Config.JEV.Enabled = false
	c.Spec.SystemJourneys = []contract.LiveJourney{{ID: "SJ-01", Goal: "e2e"}}
	closedAt := c.nowISO()
	cand, err := c.candidateFingerprint(fx.root)
	require.NoError(t, err)
	c.State.Milestones["M-01"] = state.MilestoneState{
		Status:   "closed",
		ClosedAt: &closedAt,
		Gate:     map[string]any{"pass": true, "identity": cand},
	}
	err = c.finishTask()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tier-3 system final acceptance")

	// 3. OBS-63: milestone-accept on the last milestone pauses for Stage 3 instead of skipping Tier 3.
	c.State.Status = "escalated"
	c.State.Milestones["M-01"] = state.MilestoneState{
		Status: "in-progress",
		Gate:   map[string]any{"pass": true, "identity": cand},
	}
	c.save()
	require.NoError(t, c.err())
	acceptM1 := MilestoneCommand{
		Action: "accept", MilestoneID: "M-01", Revision: c.State.Revision, Reason: "M-01 green; proceed to Tier 3",
		Guidance: "defer SJ-01 to Tier 3",
	}
	acceptM1.UserAction = &MilestoneUserAction{
		Kind: "tty", TaskDir: fx.taskDir, MilestoneID: "M-01",
		Revision: acceptM1.Revision, Action: "accept", Reason: acceptM1.Reason, Guidance: acceptM1.Guidance,
	}
	_, err = c.triageMilestone(acceptM1)
	require.NoError(t, err)
	assert.Equal(t, "closed", c.State.Milestones["M-01"].Status)
	assert.Equal(t, "paused", c.State.Status, "last milestone accept must pause for Tier 3, never jump to completed")

	// 4. Symmetric Stage 3 FINAL human triage (remediate / retry / accept + all error guards).
	mkFinalCmd := func(action, reason, guidance string) MilestoneCommand {
		cmd := MilestoneCommand{Action: action, MilestoneID: "FINAL", Revision: c.State.Revision, Reason: reason, Guidance: guidance}
		cmd.UserAction = &MilestoneUserAction{
			Kind: "tty", TaskDir: fx.taskDir, MilestoneID: "FINAL",
			Revision: cmd.Revision, Action: action, Reason: reason, Guidance: guidance,
		}
		return cmd
	}

	// Invalid human proof on FINAL.
	badProof := MilestoneCommand{Action: "retry", MilestoneID: "FINAL", Revision: c.State.Revision, Reason: "r"}
	_, err = c.triageMilestone(badProof)
	require.Error(t, err)

	// Not started yet.
	_, err = c.triageMilestone(mkFinalCmd("retry", "r", ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "has not started")

	// Already passed.
	c.State.FinalAcceptance = &state.FinalAcceptanceState{Tier: "tier-system-final", Status: "passed"}
	_, err = c.triageMilestone(mkFinalCmd("retry", "r", ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already passed")

	// Remediate: no actionable findings & no guidance -> error.
	c.State.FinalAcceptance = &state.FinalAcceptanceState{Tier: "tier-system-final", Status: "escalated"}
	_, err = c.triageMilestone(mkFinalCmd("remediate", "fix", ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no actionable open defects")

	// Remediate: guidance-only synthesizes FINAL-HUMAN-01 and arms PendingDirectFix.
	_, err = c.triageMilestone(mkFinalCmd("remediate", "fix", "fix HUD overlap"))
	require.NoError(t, err)
	assert.Equal(t, "paused", c.State.Status)
	assert.Equal(t, "in-progress", c.State.FinalAcceptance.Status)
	require.NotNil(t, c.State.FinalAcceptance.Remediation)
	assert.True(t, c.State.FinalAcceptance.Remediation.PendingDirectFix)
	assert.Equal(t, "fix HUD overlap", c.State.FinalAcceptance.HumanGuidance)

	// createRemediationPacket injects FINAL HumanGuidance cleanly.
	fixPkt, err := c.createRemediationPacket("FINAL", []prompts.RemediationFinding{{
		ID: "FINAL-HUMAN-01", Source: "human-triage", Severity: "major", Category: "behavior-mismatch",
		Target: "FINAL", Evidence: "HUD overlap", Fix: "adjust layout", Status: "open",
	}}, nil)
	require.NoError(t, err)
	fixRaw, err := os.ReadFile(filepath.Join(fx.taskDir, "task-packet-"+fixPkt.PacketID+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(fixRaw), "fix HUD overlap")

	// Retry on FINAL resets remediation and pauses.
	c.State.FinalAcceptance.Status = "escalated"
	_, err = c.triageMilestone(mkFinalCmd("retry", "rerun L4", "check mobile"))
	require.NoError(t, err)
	assert.Equal(t, "paused", c.State.Status)
	assert.Equal(t, "in-progress", c.State.FinalAcceptance.Status)
	assert.Equal(t, "check mobile", c.State.FinalAcceptance.HumanGuidance)
	assert.False(t, c.State.FinalAcceptance.Remediation.PendingDirectFix)

	// Accept error guards: open milestone, unfinished FINAL-FIX packet, missing gate, mismatched candidate, finishTask error.
	c.State.FinalAcceptance.Status = "escalated"
	c.State.Milestones["M-01"] = state.MilestoneState{Status: "in-progress"}
	_, err = c.triageMilestone(mkFinalCmd("accept", "ok", ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "still open")

	c.State.Milestones["M-01"] = state.MilestoneState{Status: "closed", ClosedAt: &closedAt}
	c.State.Packets[fixPkt.PacketID] = &state.PacketState{Milestone: "FINAL", Status: "pending", Route: "default"}
	_, err = c.triageMilestone(mkFinalCmd("accept", "ok", ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not completed")

	c.State.Packets[fixPkt.PacketID].Status = "completed"
	c.State.FinalAcceptance.Gate = nil
	_, err = c.triageMilestone(mkFinalCmd("accept", "ok", ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "passing deterministic L3 gate")

	c.State.FinalAcceptance.Gate = map[string]any{"pass": true, "identity": "stale-candidate-hash"}
	_, err = c.triageMilestone(mkFinalCmd("accept", "ok", ""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not match the current repository candidate")

	// finishTask failure rollback when dirty untracked file violates PersistedHead.
	dirtyPath := filepath.Join(fx.root, "dirty-uncommitted.txt")
	require.NoError(t, os.WriteFile(dirtyPath, []byte("dirty"), 0o644))
	dirtyCand, err := c.candidateFingerprint(fx.root)
	require.NoError(t, err)
	c.State.FinalAcceptance.Gate = map[string]any{"pass": true, "identity": dirtyCand}
	_, err = c.triageMilestone(mkFinalCmd("accept", "ok", "signoff note"))
	require.Error(t, err)
	assert.Equal(t, "escalated", c.State.Status)
	assert.Equal(t, "escalated", c.State.FinalAcceptance.Status)
	assert.Nil(t, c.State.FinalAcceptance.HumanSignoff)
	require.NoError(t, os.Remove(dirtyPath))

	// Clean FINAL accept succeeds -> fa.Status=passed, task status=completed!
	for _, m := range c.Spec.Milestones {
		ms := c.State.Milestones[m.ID]
		ms.Status = "closed"
		ms.ClosedAt = &closedAt
		c.State.Milestones[m.ID] = ms
	}
	for _, p := range c.PacketList {
		if ps := c.State.Packets[p.PacketID]; ps != nil {
			ps.Status = "completed"
		}
	}
	cleanCand, err := c.candidateFingerprint(fx.root)
	require.NoError(t, err)
	c.State.FinalAcceptance.Gate = map[string]any{"pass": true, "identity": cleanCand}
	_, err = c.triageMilestone(mkFinalCmd("accept", "all verified", "ship it"))
	require.NoError(t, err)
	assert.Equal(t, "passed", c.State.FinalAcceptance.Status)
	assert.Equal(t, "completed", c.State.Status)
	require.NotNil(t, c.State.FinalAcceptance.HumanSignoff)
	assert.Equal(t, "all verified", c.State.FinalAcceptance.HumanSignoff.Reason)
}

func TestV046Plane1PromptsStage2VsStage3Boundary(t *testing.T) {
	pState, err := planning.New(planning.Brief{
		Version: 1, ID: "b1", Goal: "Web game", OriginalRequest: "Build game",
		Policy: "review-first", Evidence: []string{}, Constraints: []string{},
	})
	require.NoError(t, err)
	designPlanPrompt := prompts.BuildPlanningPrompt(pState, planning.Request{ID: "req-1", Scope: "design"}, false, nil)
	assert.Contains(t, designPlanPrompt, "Stage 3")
	designReviewPrompt := prompts.BuildPlanningPrompt(pState, planning.Request{ID: "req-1", Scope: "design"}, true, nil)
	assert.Contains(t, designReviewPrompt, "Stage 2 与 Stage 3")
	milePlanPrompt := prompts.BuildPlanningPrompt(pState, planning.Request{ID: "req-2", Scope: "milestone", ScopeID: "M-03"}, false, nil)
	assert.Contains(t, milePlanPrompt, "Stage 2 vs Stage 3")

	spec := &contract.Spec{
		Goal:       "Web game",
		Milestones: []contract.Milestone{{ID: "M-03", Title: "Polish"}},
	}
	st := &state.State{Packets: map[string]*state.PacketState{}}
	msJudge := prompts.BuildJudgePrompt(spec, spec.Milestones[0], nil, st, nil)
	assert.Contains(t, msJudge, "Stage 2 vs Stage 3 ownership boundary")
	assert.Contains(t, msJudge, "NEVER emit `verification-gap`")

	finalJudge := prompts.BuildJudgePrompt(spec, contract.Milestone{ID: "FINAL", Title: "System Final"}, nil, st, nil, prompts.JudgeOptions{SystemFinal: true})
	assert.Contains(t, finalJudge, "Stage 3 FINAL")
	assert.Contains(t, finalJudge, "system-journeys")
}

func TestV046Plane2TieredTimeoutAutoRecovery(t *testing.T) {
	fx := newGitFixture(t)
	cfg, err := config.Load(fx.taskDir, fx.root)
	require.NoError(t, err)
	cfg.Drivers = map[string]string{"execute": "real", "review": "real"}
	cfg.Sessions.Mode = "scoped"
	spec, err := contract.LoadSpec(fx.taskDir)
	require.NoError(t, err)
	pkts, err := contract.LoadPackets(fx.taskDir, spec)
	require.NoError(t, err)
	st, err := state.Load(fx.taskDir)
	require.NoError(t, err)

	pkt := pkts[0]
	pktMap := map[string]*contract.Packet{pkt.PacketID: pkt}
	st.Packets[pkt.PacketID] = &state.PacketState{Milestone: "M-01", Status: "executing", Route: pkt.Route, Attempts: 1}
	c := &Context{
		TaskDir:     fx.taskDir,
		Cwd:         fx.root,
		metricsFile: filepath.Join(fx.taskDir, "metrics.jsonl"),
		Config:      cfg,
		Spec:        spec,
		Packets:     pktMap,
		PacketList:  pkts,
		State:       st,
		Drivers:     happyDrivers().set(),
		EnvLookup:   func(string) (string, bool) { return "test-token", true },
		Now:         time.Now,
		Log:         func(string) {},
	}

	assert.Equal(t, "watchdog:idle-timeout", timeoutRecoverySource(drivers.Result{IdleTimedOut: true}))
	assert.Equal(t, "watchdog:wall-timeout", timeoutRecoverySource(drivers.Result{WallTimedOut: true}))
	assert.Equal(t, "watchdog:timeout", timeoutRecoverySource(drivers.Result{}))

	// 1. Safe execute timeout (CleanupConfirmed=true, Dispatch=dispatched, Outcome=unknown, !NeedsLiveCredentials)
	// auto-retires with authority="engine-timeout-policy", accounts once, and returns (result, nil)!
	callArgs := drivers.CallArgs{
		TaskDir:        fx.taskDir,
		Cwd:            fx.root,
		WorkspaceCwd:   fx.root,
		PacketID:       pkt.PacketID,
		Model:          "gemini-4-neon-high",
		Prompt:         "implement feature",
		PermissionMode: "danger-full-access",
		Binding:        config.LoopBinding{Harness: "antigravity", Model: "gemini-4-neon-high", Channel: "google-subscription"},
	}
	timeoutCall := func(a drivers.CallArgs) drivers.Result {
		return drivers.Result{
			Harness:      "antigravity",
			Model:        a.Model,
			TimedOut:     true,
			IdleTimedOut: true,
			Session: &drivers.SessionOutcome{
				Protocol:         "antigravity/v1",
				RequestID:        a.RequestID,
				SessionID:        "conv-timed-out-1",
				Dispatch:         "dispatched",
				Outcome:          "unknown",
				CleanupConfirmed: true,
				UsageStatus:      "unknown",
			},
		}
	}
	res, err := c.invokeScoped("execute", pkt.PacketID, callArgs, timeoutCall)
	require.NoError(t, err)
	assert.True(t, res.TimedOut)
	rec := c.sessionRecord("execute", pkt.PacketID)
	require.NotNil(t, rec)
	assert.Equal(t, "abandoned", rec.Last.Status)
	assert.Equal(t, "unknown", rec.Last.Outcome)
	assert.True(t, rec.Last.Accounted)
	assert.False(t, rec.ResumeCandidate)
	assert.Empty(t, rec.ThreadID)
	assert.Nil(t, rec.Context)
	require.NotNil(t, rec.Last.Abandon)
	assert.Equal(t, "engine-timeout-policy", rec.Last.Abandon.Authority)
	assert.Equal(t, "watchdog:idle-timeout", rec.Last.Abandon.Source)
	assert.Equal(t, "conv-timed-out-1", rec.Last.Abandon.ThreadID)

	// Calling recordSpawnMetrics again is an idempotent no-op (no double counting).
	beforeCalls := c.State.Budget.Totals.Calls
	c.recordSpawnMetrics(spawnMetricsArgs{role: "execute", packetID: pkt.PacketID, model: "gemini-4-neon-high", result: &res, errorCode: errs.TIMEOUT})
	assert.Equal(t, beforeCalls, c.State.Budget.Totals.Calls)

	// Next invocation rebuilds fresh generation=2 with empty SessionID (never resumes killed thread).
	var seenSessionID string
	okCall := func(a drivers.CallArgs) drivers.Result {
		seenSessionID = a.SessionID
		return drivers.Result{
			Harness:  "antigravity",
			Model:    a.Model,
			Settled:  true,
			ExitCode: new(0),
			Text:     "done",
			Session: &drivers.SessionOutcome{
				Protocol:         "antigravity/v1",
				RequestID:        a.RequestID,
				SessionID:        "conv-fresh-2",
				Dispatch:         "dispatched",
				Outcome:          "completed",
				CleanupConfirmed: true,
				ResumeCandidate:  true,
				UsageStatus:      "complete",
			},
		}
	}
	okRes, err := c.invokeScoped("execute", pkt.PacketID, callArgs, okCall)
	require.NoError(t, err)
	assert.Empty(t, seenSessionID)
	assert.Equal(t, 2, c.sessionRecord("execute", pkt.PacketID).Generation)
	c.recordSpawnMetrics(spawnMetricsArgs{role: "execute", packetID: pkt.PacketID, model: "gemini-4-neon-high", result: &okRes})
	c.consumeSession("execute", pkt.PacketID)

	// 2. Read-only role (review) with unchanged GuardBefore==GuardAfter auto-retires cleanly.
	revRes, err := c.invokeScoped("review", pkt.PacketID, callArgs, func(a drivers.CallArgs) drivers.Result {
		return drivers.Result{
			Harness:      "codex-pro",
			Model:        "gpt-6.2-sol",
			TimedOut:     true,
			WallTimedOut: true,
			Session: &drivers.SessionOutcome{
				Protocol:         "codex-pro/v1",
				RequestID:        a.RequestID,
				SessionID:        "",
				Dispatch:         "dispatched",
				Outcome:          "unknown",
				CleanupConfirmed: true,
				UsageStatus:      "unknown",
			},
		}
	})
	require.NoError(t, err)
	assert.True(t, revRes.TimedOut)
	revRec := c.sessionRecord("review", pkt.PacketID)
	assert.Equal(t, "abandoned", revRec.Last.Status)
	assert.Equal(t, "watchdog:wall-timeout", revRec.Last.Abandon.Source)

	// 3. Negative safety gates: every unsafe case returns false from canAutoRecoverTimeout.
	baseRec := &state.SessionRecord{
		Role:  "execute",
		Scope: pkt.PacketID,
		Last: &state.SessionInvocation{
			ID: "call-1", CandidateAfter: "abc", Dispatch: "dispatched", Outcome: "unknown",
			GuardBefore: "g1", GuardAfter: "g1",
		},
	}
	baseRes := drivers.Result{
		TimedOut: true,
		Session:  &drivers.SessionOutcome{RequestID: "call-1", CleanupConfirmed: true},
	}
	assert.True(t, c.canAutoRecoverTimeout("execute", pkt.PacketID, baseRec, baseRes))

	// User-cancelled context -> false
	ctxCancelled, cancel := context.WithCancel(context.Background())
	cancel()
	c.RunContext = ctxCancelled
	assert.False(t, c.canAutoRecoverTimeout("execute", pkt.PacketID, baseRec, baseRes))
	c.RunContext = nil

	// Cleanup unconfirmed -> false
	badCleanup := baseRes
	badCleanup.Session = &drivers.SessionOutcome{RequestID: "call-1", CleanupConfirmed: false}
	assert.False(t, c.canAutoRecoverTimeout("execute", pkt.PacketID, baseRec, badCleanup))

	// Unknown dispatch (legacy Kimi print) -> false
	unkDispatch := *baseRec
	unkLast := *baseRec.Last
	unkLast.Dispatch = "unknown"
	unkDispatch.Last = &unkLast
	assert.False(t, c.canAutoRecoverTimeout("execute", pkt.PacketID, &unkDispatch, baseRes))

	// legacy-plan -> false
	legRec := *baseRec
	legRec.Configuration = &state.SessionConfiguration{SessionMode: "legacy-plan"}
	assert.False(t, c.canAutoRecoverTimeout("plan", "M-01", &legRec, baseRes))

	// needs-live-credentials -> false
	pkt.NeedsLiveCredentials = true
	assert.False(t, c.canAutoRecoverTimeout("execute", pkt.PacketID, baseRec, baseRes))
	pkt.NeedsLiveCredentials = false

	// Read-only role with mutated guard -> false
	mutRec := *baseRec
	mutLast := *baseRec.Last
	mutLast.GuardAfter = "g2"
	mutRec.Last = &mutLast
	assert.False(t, c.canAutoRecoverTimeout("review", pkt.PacketID, &mutRec, baseRes))

	// Unknown/non-abandonable role -> false
	assert.False(t, c.canAutoRecoverTimeout("live-verify", "M-01", baseRec, baseRes))

	// RequestedThread fallback in autoRetireTimedOutSession + c.fatal error propagation.
	reqThreadRec := &state.SessionRecord{
		Role: "review", Scope: pkt.PacketID,
		Last: &state.SessionInvocation{ID: "call-req", RequestedThread: "prev-thread", CandidateAfter: "abc", Dispatch: "dispatched", Outcome: "unknown", GuardBefore: "g1", GuardAfter: "g1"},
	}
	c.fatal = errors.New("disk full")
	err = c.autoRetireTimedOutSession("review/"+pkt.PacketID, "review", pkt.PacketID, callArgs, reqThreadRec, drivers.Result{
		TimedOut: true, Session: &drivers.SessionOutcome{RequestID: "call-req", CleanupConfirmed: true},
	})
	require.Error(t, err)
	assert.Equal(t, "prev-thread", reqThreadRec.Last.Abandon.ThreadID)
	c.fatal = nil

	// invokeScoped propagates autoRetireTimedOutSession save error.
	c.TaskDir = filepath.Join(t.TempDir(), "nonexistent", "dir")
	// Force fatal during autoRetireTimedOutSession by making state save fail while keeping receipt persistable?
	// Even simpler: test via steps_execute timeout LastFeedback hint!
	c.TaskDir = fx.taskDir
	c.Config.Retry.MaxTransportRetries = 1
	c.Config.Retry.BaseDelayMs = 1
	c.Config.Retry.MaxDelayMs = 1
	c.Sleep = func(time.Duration) {}
	execCalls := 0
	c.Drivers = happyDrivers().set()
	c.Drivers.Execute = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			execCalls++
			return timeoutCall(a)
		},
	}
	execOut, err := c.executeStep(pkt)
	require.NoError(t, err)
	assert.Equal(t, errs.TIMEOUT, execOut.ErrorCode)
	assert.Equal(t, 2, execCalls, "executeStep should auto-retry after engine-timeout-policy retirement")
	fb, _ := c.State.Packets[pkt.PacketID].LastFeedback.(map[string]any)
	details, _ := fb["details"].([]string)
	assert.True(t, len(details) >= 2 && containsSubstring(details, "git status / git diff"))

	// Force invokeScoped autoRetireTimedOutSession error return branch via unwritable metricsFile.
	c2 := *c
	c2.State.Sessions.Records = map[string]*state.SessionRecord{}
	c2.metricsFile = t.TempDir()
	_, err = c2.invokeScoped("execute", pkt.PacketID, callArgs, timeoutCall)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "metrics could not be persisted")
}

func containsSubstring(items []string, sub string) bool {
	for _, s := range items {
		if len(s) >= len(sub) {
			for i := 0; i <= len(s)-len(sub); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
		}
	}
	return false
}

func TestV046Plane2LiveVerifyBoundedRetriesErrorPreservationAndPlane3Reverify(t *testing.T) {
	fx := newGitFixture(t)
	cfg, err := config.Load(fx.taskDir, fx.root)
	require.NoError(t, err)
	cfg.Acceptance.LiveMode = "required"
	cfg.Loops["live-verify"] = config.LoopBinding{Harness: "dsh", Model: "gpt-6.2-astra", Channel: "chatgpt"}
	cfg.Retry.MaxTransportRetries = 5 // capped at maxLiveVerifyTransientRetries=2
	cfg.Retry.BaseDelayMs = 1
	cfg.Retry.MaxDelayMs = 1
	spec, err := contract.LoadSpec(fx.taskDir)
	require.NoError(t, err)
	spec.LiveAcceptance = &contract.LiveAcceptanceSpec{Mode: "required"}
	pkts, err := contract.LoadPackets(fx.taskDir, spec)
	require.NoError(t, err)
	st, err := state.Load(fx.taskDir)
	require.NoError(t, err)

	c := &Context{
		TaskDir:     fx.taskDir,
		Cwd:         fx.root,
		metricsFile: filepath.Join(fx.taskDir, "metrics.jsonl"),
		Config:      cfg,
		Spec:        spec,
		Packets:     map[string]*contract.Packet{pkts[0].PacketID: pkts[0]},
		PacketList:  pkts,
		State:       st,
		EnvLookup:   os.LookupEnv,
		Now:         time.Now,
		Sleep:       func(time.Duration) {},
		Log:         func(string) {},
	}

	// 1. liveVerifyErrorMessage covers all branches honestly.
	msg := "The ChatGPT user is temporarily unavailable"
	assert.Equal(t, msg, liveVerifyErrorMessage(drivers.Result{ErrorMessage: &msg}, errs.SERVER, errors.New("no json"), true))
	assert.Equal(t, "exec failed", liveVerifyErrorMessage(drivers.Result{SpawnError: "exec failed"}, errs.TRANSPORT, errors.New("no json"), true))
	assert.Equal(t, "502 bad gateway", liveVerifyErrorMessage(drivers.Result{Stderr: "502 bad gateway"}, errs.SERVER, errors.New("no json"), true))
	assert.Equal(t, "TIMEOUT", liveVerifyErrorMessage(drivers.Result{}, errs.TIMEOUT, errors.New("no json"), true))
	assert.Equal(t, "no live acceptance JSON report found in output", liveVerifyErrorMessage(drivers.Result{}, errs.EMPTY_RESPONSE, errors.New("no live acceptance JSON report found in output"), false))

	// 2. OBS-60 + OBS-61a: 2 transient SERVER failures -> succeeds on 3rd attempt with isolated screenshot dirs (-r1, -r1-a1, -r1-a2).
	var seenPrompts []string
	attempts := 0
	c.Drivers = happyDrivers().set()
	c.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			attempts++
			seenPrompts = append(seenPrompts, a.Prompt)
			if attempts <= 2 {
				em := "The ChatGPT user is temporarily unavailable"
				return drivers.Result{
					Harness:      "dsh",
					Model:        a.Model,
					ExitCode:     new(1),
					Settled:      true,
					ErrorCode:    errs.SERVER,
					ErrorMessage: &em,
				}
			}
			rep, _ := json.Marshal(prompts.LiveAcceptanceReport{Pass: true, Summary: "all 3 viewports verified"})
			return drivers.Result{Harness: "dsh", Model: a.Model, ExitCode: new(0), Settled: true, Text: string(rep)}
		},
	}
	out, err := c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	require.NoError(t, err)
	assert.True(t, out.Pass, "got errorCode=%q errorMsg=%q record=%v", out.ErrorCode, out.ErrorMessage, out.Record)
	require.Equal(t, 3, attempts)
	assert.Contains(t, seenPrompts[0], "M-01-r1`")
	assert.Contains(t, seenPrompts[1], "M-01-r1-a1`")
	assert.Contains(t, seenPrompts[2], "M-01-r1-a2`")

	// 3. Non-retryable AUTH error fails fast in 1 attempt and preserves real error message.
	attempts = 0
	c.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			attempts++
			em := "account token invalid"
			return drivers.Result{Harness: "dsh", Model: a.Model, ExitCode: new(1), Settled: true, ErrorCode: errs.AUTH, ErrorMessage: &em}
		},
	}
	out, err = c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	require.NoError(t, err)
	assert.False(t, out.Pass)
	assert.Equal(t, 1, attempts)
	assert.Equal(t, errs.AUTH, out.ErrorCode)
	assert.Equal(t, "account token invalid", out.ErrorMessage)
	assert.Equal(t, "account token invalid", out.Record["error"])
	assert.Equal(t, "AUTH", out.Record["error-code"])

	// 4. Exhausted transient SERVER retries escalate with descriptive error message in runAcceptanceRemediationLoop.
	c.Config.Retry.MaxTransportRetries = 0
	c.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			em := "The ChatGPT user is temporarily unavailable"
			return drivers.Result{Harness: "dsh", Model: a.Model, ExitCode: new(1), Settled: true, ErrorCode: errs.SERVER, ErrorMessage: &em}
		},
	}
	passed, _, err := c.runAcceptanceRemediationLoop(acceptanceLoopSpec{
		scope: "M-01", scopeLabel: "milestone M-01", milestone: &spec.Milestones[0],
		ensureRem: func() *state.RemediationState { return &state.RemediationState{Status: "idle"} },
		saveRem:   func(*state.RemediationState) {},
		runGate:   func() (gateOutcome, error) { return gateOutcome{Pass: true}, nil },
		runJudge: func(gateOutcome, *liveAcceptanceOutcome, []prompts.RemediationFinding) (judgeOutcome, error) {
			return judgeOutcome{}, nil
		},
	})
	require.NoError(t, err)
	assert.False(t, passed)
	lastInbox, _ := c.State.Inbox[len(c.State.Inbox)-1].(map[string]any)
	assert.Contains(t, lastInbox["reason"], "The ChatGPT user is temporarily unavailable")

	// 5. Plane 3: remediationAwaitingReverify suppresses already-patched Round-1 open findings after fix packet merges.
	c.State.Packets["M01-FIX-01"] = &state.PacketState{Milestone: "M-01", Status: "completed", Route: "frontend"}
	rem := &state.RemediationState{
		Rounds:       1,
		Status:       "pending-reverify",
		LastPacketID: "M01-FIX-01",
		OpenFindings: remediationOpenFindingsAny([]prompts.RemediationFinding{{
			ID: "M-01-L4J-01", Source: "l4-live-lcu", Severity: "major", Category: "visual-clipping",
			Evidence: "badge clipped", Status: "open",
		}}),
	}
	assert.True(t, c.remediationAwaitingReverify(rem, nil, nil))
	remEscalated := *rem
	remEscalated.Status = "escalated"
	assert.True(t, c.remediationAwaitingReverify(&remEscalated, nil, map[string]any{"error": "SERVER"}))
	assert.False(t, c.remediationAwaitingReverify(&remEscalated, nil, nil))
	assert.False(t, c.remediationAwaitingReverify(rem, map[string]any{"verdict": "return"}, nil))
	c.State.Packets["M01-FIX-01"].Status = "executing"
	assert.False(t, c.remediationAwaitingReverify(rem, nil, nil))
	c.State.Packets["M01-FIX-01"].Status = "completed"

	msPatched := state.MilestoneState{
		Status:      "in-progress",
		Gate:        map[string]any{"pass": true, "live-acceptance": map[string]any{"error": "SERVER"}},
		Remediation: rem,
	}
	assert.Empty(t, c.extractActionableMilestoneFindings("M-01", msPatched))
}
