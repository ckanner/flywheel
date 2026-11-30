package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/config"
	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/drivers"
	"github.com/ckanner/flywheel/internal/errs"
	"github.com/ckanner/flywheel/internal/imageinput"
	"github.com/ckanner/flywheel/internal/planning"
	"github.com/ckanner/flywheel/internal/prompts"
	"github.com/ckanner/flywheel/internal/state"
	"github.com/ckanner/flywheel/internal/verify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestV045CoverageJEVErrorAndAlternativeBranches(t *testing.T) {
	fx := newGitFixture(t)
	cfg, err := config.Load(fx.taskDir, fx.root)
	require.NoError(t, err)
	spec, err := contract.LoadSpec(fx.taskDir)
	require.NoError(t, err)
	st, err := state.Load(fx.taskDir)
	require.NoError(t, err)

	c := &Context{
		TaskDir:   fx.taskDir,
		Cwd:       fx.root,
		Config:    cfg,
		Spec:      spec,
		State:     st,
		EnvLookup: os.LookupEnv,
		Now:       time.Now,
		Log:       func(string) {},
	}

	// Dead JEV endpoint exercises decision.Evaluate error branch cleanly.
	enableMockJEV(t, fx.taskDir, c.Config, "http://127.0.0.1:1/v1/systemone")
	c.Config.JEV.TimeoutMS = 500
	_, adopted := c.evaluateBoundedJEV("err-case", "task-summary", "s", nil, nil, "b")
	assert.False(t, adopted)

	// JEV returning baseline "system" and "tier-standard" covers non-compact / tier-standard branches.
	srv := startMockJEVServer(t, func(choices map[string]string, _ string) string {
		if _, ok := choices["system"]; ok {
			return "system"
		}
		if _, ok := choices["tier-standard"]; ok {
			return "tier-standard"
		}
		return "targeted-fix-packet"
	})
	enableMockJEV(t, fx.taskDir, c.Config, srv.URL+"/v1/systemone")

	pState, err := planning.New(planning.Brief{
		Version: 1, ID: "b2", Goal: "Big system", OriginalRequest: "Build system",
		Policy: "review-first", Evidence: []string{}, Constraints: []string{},
	})
	require.NoError(t, err)
	c.maybeScreenBriefGranularity(pState)
	assert.Empty(t, pState.Brief.DesignGranularity)

	tier, _ := c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-standard", tier)
}

func TestV045CoverageLiveAcceptanceAllBranches(t *testing.T) {
	// 1. listenLoopback error seam in allocLoopbackPort
	origListen := listenLoopback
	t.Cleanup(func() { listenLoopback = origListen })
	listenLoopback = func(network, address string) (net.Listener, error) {
		return nil, errors.New("bind denied")
	}
	_, err := allocLoopbackPort()
	require.ErrorContains(t, err, "bind denied")
	listenLoopback = origListen

	fx := newGitFixture(t)
	cfg, err := config.Load(fx.taskDir, fx.root)
	require.NoError(t, err)
	spec, err := contract.LoadSpec(fx.taskDir)
	require.NoError(t, err)
	st, err := state.Load(fx.taskDir)
	require.NoError(t, err)
	c := &Context{
		TaskDir:   fx.taskDir,
		Cwd:       fx.root,
		Config:    cfg,
		Spec:      spec,
		State:     st,
		EnvLookup: os.LookupEnv,
		Now:       time.Now,
		Log:       func(string) {},
		Drivers:   happyDrivers().set(),
	}

	// 2. startManagedLiveServer: default timeoutMs fallback, nonexistent cwd cmd.Start error, SIGKILL grace path
	c.Config.Acceptance.ServerReadyTimeoutMs = 0
	badC := *c
	badC.Cwd = filepath.Join(t.TempDir(), "does-not-exist")
	_, _, err = badC.startManagedLiveServer(&contract.LiveAcceptanceServer{Cmd: "true", ReadyURL: "http://127.0.0.1:${PORT}/"})
	require.ErrorContains(t, err, "start live acceptance server")

	// SIGKILL fallback when process ignores SIGTERM
	c.Config.Watchdog.KillGraceMs = 50
	_, _, err = c.startManagedLiveServer(&contract.LiveAcceptanceServer{
		Cmd:            "trap '' TERM; sleep 5",
		ReadyURL:       "http://127.0.0.1:${PORT}/",
		ReadyTimeoutMs: 150,
	})
	require.ErrorContains(t, err, "did not become ready")
	c.Config.Watchdog.KillGraceMs = 0 // exercises grace <= 0 default 500ms

	// 3. liveAcceptanceViewports fallback when both spec and config are empty
	c.Config.Acceptance.Viewports = nil
	assert.Equal(t, []string{"1280x800", "840x848", "375x667"}, c.liveAcceptanceViewports())

	// 4. collectVerifiedLiveScreenshots + detectRasterMIME edge cases (subdirs, non-image, corrupt PNG, >MaxImages cap, empty/dup declared paths)
	artRel := filepath.ToSlash(filepath.Join("docs", filepath.Base(fx.taskDir), "reports", "live-acceptance", "edge"))
	artAbs := filepath.Join(fx.root, filepath.FromSlash(artRel))
	require.NoError(t, os.MkdirAll(filepath.Join(artAbs, "subdir"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(artAbs, "notes.txt"), []byte("not an image"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(artAbs, "bad.png"), []byte("\x89PNG\r\n\x1a\ncorrupt"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(artAbs, "fake.png"), []byte("plain text"), 0o644))
	pngBytes := makeValidPNGBytes(t)
	for i := 1; i <= 5; i++ {
		require.NoError(t, os.WriteFile(filepath.Join(artAbs, "shot-"+string(rune('0'+i))+".png"), pngBytes, 0o644))
	}
	shots, imgs := c.collectVerifiedLiveScreenshots(artRel, []prompts.LiveScreenshot{
		{Path: ""},
		{Path: artRel + "/missing.png"},
		{Path: artRel + "/shot-1.png"},
		{Path: artRel + "/shot-1.png"},
	})
	assert.Len(t, shots, imageinput.MaxImages)
	assert.Len(t, imgs, imageinput.MaxImages)
	assert.Equal(t, "", detectRasterMIME([]byte("hello")))

	// withManagedLoopbackOrigin covers empty/invalid/non-loopback/disabled-lcu/new-config/existing-origin branches
	assert.Nil(t, withManagedLoopbackOrigin(nil, "http://127.0.0.1:8080/"))
	rawBase := json.RawMessage(`{"version":1,"lcu":{"enabled":true}}`)
	assert.Equal(t, rawBase, withManagedLoopbackOrigin(rawBase, "://bad-url"))
	assert.Equal(t, rawBase, withManagedLoopbackOrigin(rawBase, "https://example.com/"))
	assert.Equal(t, json.RawMessage(`not-json`), withManagedLoopbackOrigin(json.RawMessage(`not-json`), "http://127.0.0.1:8080/"))
	rawOff := json.RawMessage(`{"version":1,"lcu":{"enabled":false}}`)
	assert.Equal(t, rawOff, withManagedLoopbackOrigin(rawOff, "http://127.0.0.1:8080/"))
	injected := withManagedLoopbackOrigin(rawBase, "http://127.0.0.1:51234/")
	assert.Contains(t, string(injected), "http://127.0.0.1:51234")
	// Deduplicates if origin is already present alongside another origin
	rawDup := json.RawMessage(`{"version":1,"lcu":{"enabled":true,"config":{"allowedOrigins":["http://localhost:3000","http://127.0.0.1:51234"]}}}`)
	deduped := withManagedLoopbackOrigin(rawDup, "http://127.0.0.1:51234/")
	assert.Equal(t, 1, strings.Count(string(deduped), "http://127.0.0.1:51234"))
	// collectVerifiedLiveScreenshots handles empty extraRel and missing dir cleanly
	sExtra, _ := c.collectVerifiedLiveScreenshots(artRel+"/missing-dir", nil, "")
	assert.Empty(t, sExtra)

	// 5. extractLiveFindings: nil report, resolved/minor skipped, empty source/status, console & page errors (incl. blank)
	assert.Empty(t, extractLiveFindings("M-01", nil))
	lf := extractLiveFindings("M-01", &prompts.LiveAcceptanceReport{
		ConsoleErrors: []string{"  ", "TypeError: x is undefined"},
		PageErrors:    []string{"", "Uncaught ReferenceError"},
		Findings: []prompts.RemediationFinding{
			{ID: "F-skip1", Severity: "minor", Status: "open"},
			{ID: "F-skip2", Severity: "blocker", Status: "resolved"},
			{ID: "F-open", Severity: "major", Evidence: "bad"},
		},
	})
	require.Len(t, lf, 3)
	assert.Equal(t, "l4-live-lcu", lf[0].Source)
	assert.Equal(t, "open", lf[0].Status)

	// 6. runLiveAcceptance edge paths: cancelled ctx, budget stop, missing binding, beforeErr, server error, native-profile, nil driver, unparseable output, pass=false w/o findings, unverified visual-delivery
	c.Config.Acceptance.LiveMode = "required"
	ctxCancel, cancel := context.WithCancel(context.Background())
	cancel()
	c.RunContext = ctxCancel
	_, err = c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	require.Error(t, err)
	c.fatal = nil
	c.metricsFile = filepath.Join(fx.taskDir, "metrics.jsonl")
	c.RunContext = context.Background()

	// Budget hard stop
	c.Config.Budget.Enforce = "hard"
	limit := int64(1)
	c.Config.Budget.DailyTokenLimit = &limit
	c.State.Budget.Daily = map[string]state.DailyBucket{time.Now().UTC().Format("2006-01-02"): {Tokens: 100}}
	out, err := c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	require.NoError(t, err)
	assert.True(t, out.Stopped)
	c.Config.Budget.Enforce = "off"
	c.Config.Budget.DailyTokenLimit = nil

	// Missing loops.live-verify
	delete(c.Config.Loops, "live-verify")
	out, err = c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	require.NoError(t, err)
	assert.False(t, out.Pass)
	assert.Contains(t, out.Record["error"], "not configured")

	// beforeErr via snapshotLstat seam
	c.Config.Loops["live-verify"] = config.LoopBinding{Harness: "dsh", Model: "gpt-6.2-astra", Channel: "chatgpt", NativeProfile: "dsh-lcu-verifier"}
	c.Config.NativeProfiles = map[string]config.NativeProfile{"dsh-lcu-verifier": {Harness: "dsh", Options: json.RawMessage(`{"version":1}`)}}
	origLstat := snapshotLstat
	snapshotLstat = func(string) (os.FileInfo, error) { return nil, errors.New("stat boom") }
	out, err = c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	snapshotLstat = origLstat
	require.NoError(t, err)
	assert.False(t, out.Pass)
	assert.Contains(t, out.Record["identity-error"], "stat boom")

	// Managed server startup error
	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{
		Mode:   "required",
		Server: &contract.LiveAcceptanceServer{Cmd: "exit 1", ReadyURL: "http://127.0.0.1:${PORT}/", ReadyTimeoutMs: 1000},
	}
	out, err = c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	require.NoError(t, err)
	assert.False(t, out.Pass)
	assert.Contains(t, out.Record["server-error"], "exited before ready")
	c.Spec.LiveAcceptance = nil

	// Nil driver returns error
	origDrivers := c.Drivers
	c.Drivers = &drivers.Drivers{}
	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{
		Mode:   "required",
		Server: &contract.LiveAcceptanceServer{Cmd: "node -e \"require('http').createServer((q,s)=>{s.end('ok')}).listen(${PORT},'127.0.0.1')\"", ReadyURL: "http://127.0.0.1:${PORT}/", ReadyTimeoutMs: 5000},
	}
	_, err = c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	require.ErrorContains(t, err, "no driver for live-verify")
	c.Spec.LiveAcceptance = nil
	c.Drivers = origDrivers

	// Unconfirmed cleanup error
	c.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			assert.NotNil(t, a.Managed, "native-profile sets Managed admission")
			return drivers.MockResult(func(r *drivers.Result) { r.CleanupError = "kill failed" })
		},
	}
	_, err = c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	require.Error(t, err)
	c.fatal = nil
	c.metricsFile = filepath.Join(fx.taskDir, "metrics.jsonl")

	// Unparseable output + stdout fallback
	c.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			return drivers.MockResult(func(r *drivers.Result) { r.Text = ""; r.Stdout = "not json" })
		},
	}
	out, err = c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	require.NoError(t, err)
	assert.False(t, out.Pass)
	assert.NotEmpty(t, out.ErrorCode)

	// afterErr via snapshotLstat failing on second call
	c.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			snapshotLstat = func(string) (os.FileInfo, error) { return nil, errors.New("after stat boom") }
			return drivers.MockResult(func(r *drivers.Result) { r.Text = `{"pass":true,"summary":"ok"}` })
		},
	}
	out, err = c.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	snapshotLstat = origLstat
	require.NoError(t, err)
	assert.False(t, out.Pass)
	assert.Contains(t, out.Record["identity-error"], "after stat boom")

	// pass=false with empty findings synthesizes fallback finding + non-multimodal judge marks visual-delivery="unverified"
	c.Config.Loops["judge"] = config.LoopBinding{Harness: "codex-pro", Model: "gpt-6.2-astra", Channel: "chatgpt-subscription"}
	c.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			dir := filepath.Join(fx.taskDir, "reports", "live-acceptance", "M-01-r9")
			_ = os.MkdirAll(dir, 0o755)
			_ = os.WriteFile(filepath.Join(dir, "s.png"), pngBytes, 0o644)
			return drivers.MockResult(func(r *drivers.Result) { r.Text = `{"pass":false,"summary":"failed without findings"}` })
		},
	}
	out, err = c.runLiveAcceptance("M-01", &spec.Milestones[0], 9, nil)
	require.NoError(t, err)
	assert.False(t, out.Pass)
	assert.Equal(t, "unverified", out.VisualDelivery)
	require.Len(t, out.Findings, 1)

	// TaskDir outside Cwd fallback for artifactRel
	outC := *c
	outC.TaskDir = t.TempDir()
	outC.metricsFile = filepath.Join(outC.TaskDir, "metrics.jsonl")
	outC.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			return drivers.MockResult(func(r *drivers.Result) { r.Text = `{"pass":true,"summary":"ok"}` })
		},
	}
	out, err = outC.runLiveAcceptance("M-01", &spec.Milestones[0], 1, nil)
	require.NoError(t, err)
	assert.True(t, out.Pass, "record: %+v", out.Record)
}

func TestV045CoverageRemediationAndSystemFinalAllBranches(t *testing.T) {
	fx := newGitFixture(t)
	cfg, err := config.Load(fx.taskDir, fx.root)
	require.NoError(t, err)
	spec, err := contract.LoadSpec(fx.taskDir)
	require.NoError(t, err)
	pkts, err := contract.LoadPackets(fx.taskDir, spec)
	require.NoError(t, err)
	st, err := state.Load(fx.taskDir)
	require.NoError(t, err)
	c := &Context{
		TaskDir:    fx.taskDir,
		Cwd:        fx.root,
		Config:     cfg,
		Spec:       spec,
		PacketList: pkts,
		Packets:    map[string]*contract.Packet{"M01-T01": pkts[0], "M01-T02": pkts[1]},
		State:      st,
		EnvLookup:  os.LookupEnv,
		Now:        time.Now,
		Sleep:      func(time.Duration) {},
		Log:        func(string) {},
		Drivers:    happyDrivers().set(),
	}

	// 1. extractGateFindings: prepare fail, L2 result fail with exitCode+stderr, L3 identity-error without results, nil/pass skip
	exit1 := 1
	gf := c.extractGateFindings("M-01", map[string]any{
		"prepare": map[string]any{"pass": false, "results": []any{map[string]any{"cmd": "npm ci", "pass": false, "exitCode": exit1, "stderr": "err"}}},
		"L2":      map[string]any{"pass": true},
		"L3":      map[string]any{"pass": false, "identity-error": "tree mutated"},
	})
	require.Len(t, gf, 2)
	assert.Equal(t, "l2-gate", gf[0].Source)
	assert.Equal(t, "l3-gate", gf[1].Source)

	// 2. extractJudgeBlockingFindings: nil/pass, minor/resolved skip, empty source/status/severity defaults, verification-gap reasons-only
	assert.Nil(t, extractJudgeBlockingFindings("M-01", "milestone-judge", nil))
	assert.Nil(t, extractJudgeBlockingFindings("M-01", "milestone-judge", &prompts.Verdict{Verdict: "pass"}))
	jf1 := extractJudgeBlockingFindings("M-01", "milestone-judge", &prompts.Verdict{
		Verdict: "return",
		Findings: []prompts.RemediationFinding{
			{ID: "skip1", Severity: "minor"},
			{ID: "skip2", Status: "resolved"},
			{ID: "f1", Evidence: "broken"},
		},
	})
	require.Len(t, jf1, 1)
	assert.Equal(t, "blocker", jf1[0].Severity)
	assert.Equal(t, "milestone-judge", jf1[0].Source)

	jf2 := extractJudgeBlockingFindings("M-01", "milestone-judge", &prompts.Verdict{
		Verdict: "verification-gap",
		Reasons: []string{" ", "missing test oracle"},
	})
	require.Len(t, jf2, 1)
	assert.Equal(t, "verification-gap", jf2[0].Category)

	// 3. remediationRoundFromFindings resolved + minor + major + blocker
	rec, conv := remediationRoundFromFindings(1, []prompts.RemediationFinding{
		{ID: "a", Severity: "blocker", Status: "open"},
		{ID: "b", Severity: "major", Status: "open"},
		{ID: "c", Severity: "minor", Status: "open"},
		{ID: "d", Severity: "blocker", Status: "resolved"},
	}, "2026-01-01T00:00:00Z")
	assert.Equal(t, 1, rec.OpenBlockers)
	assert.Equal(t, 1, rec.OpenMajors)
	assert.Equal(t, []string{"d"}, conv.ResolvedIDs)

	// 4. runRemediationCycle: empty findings -> escalate
	rem := &state.RemediationState{Status: "idle"}
	remed, stopped, stopReason, err := c.runRemediationCycle("M-01", &spec.Milestones[0], rem, nil, nil)
	require.NoError(t, err)
	assert.False(t, remed)
	assert.False(t, stopped)
	assert.Contains(t, stopReason, "no actionable")

	// 5. createRemediationPacket with script L1, empty L1 fallback, Planning.Active.Files update
	c.metricsFile = filepath.Join(fx.taskDir, "metrics.jsonl")
	c.Config.Sessions.Mode = "fresh"
	c.PacketList = []*contract.Packet{{
		PacketID:   "M01-T01",
		Boundaries: contract.Boundaries{MustNotTouch: []string{"oracles/"}},
		Acceptance: contract.Acceptance{L1: []contract.GateEntry{{Script: "scripts/check.sh", Expect: "exit 0"}}},
	}}
	c.State.Planning = &planning.State{Active: &planning.Activation{}}
	c.registerRemediationPlanningFile("task-packet-FINAL-FIX-01.md", []byte("content"))
	assert.NotEmpty(t, c.State.Planning.Active.Files["task-packet-FINAL-FIX-01.md"])
	c.State.Planning = nil
	fixPkt, err := c.createRemediationPacket("FINAL", []prompts.RemediationFinding{
		{ID: "F-1", Severity: "major", Source: "l4-live-lcu", Category: "visual-clipping", Evidence: "clipped", Fix: "fix css"},
	}, &liveAcceptanceOutcome{Screenshots: []prompts.LiveScreenshot{{Path: "docs/t/shot.png", Viewport: "840x848", SHA256: "abc"}}})
	require.NoError(t, err)
	assert.Equal(t, "FINAL-FIX-01", fixPkt.PacketID)
	assert.Equal(t, "frontend", fixPkt.Route)

	// Empty L1 fallback in createRemediationPacket
	c.PacketList = nil
	fixPkt2, err := c.createRemediationPacket("M-01", []prompts.RemediationFinding{
		{ID: "F-2", Severity: "blocker", Evidence: "x"},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "M01-FIX-01", fixPkt2.PacketID)
	assert.Equal(t, "true", fixPkt2.Acceptance.L1[0].Cmd)

	// 6. systemL3GateStep: passing L3, failing L3, beforeErr, mutation during L3, afterErr
	c.PacketList = []*contract.Packet{{
		PacketID:   "M01-T01",
		Acceptance: contract.Acceptance{L3: []contract.GateEntry{{Cmd: "true", Expect: "exit 0"}, {Cmd: "true", Expect: "exit 0"}}},
	}}
	assert.True(t, c.systemL3GateStep().Pass)

	// beforeErr
	origLstat := snapshotLstat
	snapshotLstat = func(string) (os.FileInfo, error) { return nil, errors.New("l3 stat fail") }
	assert.False(t, c.systemL3GateStep().Pass)
	snapshotLstat = origLstat

	// mutation during L3 command
	c.PacketList[0].Acceptance.L3 = []contract.GateEntry{{Cmd: "touch mutated_by_l3.txt", Expect: "exit 0"}}
	gMut := c.systemL3GateStep()
	assert.False(t, gMut.Pass)
	assert.Contains(t, gMut.Levels["identity-error"], "candidate changed")
	_ = os.Remove(filepath.Join(fx.root, "mutated_by_l3.txt"))

	// 7. systemFinalJudgeStep edge paths: cancelled ctx, beforeErr, missing judge binding, budget stop, non-multimodal harness, error verdict
	ctxCancel, cancel := context.WithCancel(context.Background())
	cancel()
	c.RunContext = ctxCancel
	_, err = c.systemFinalJudgeStep(map[string]any{}, nil, nil)
	require.Error(t, err)
	c.RunContext = context.Background()

	snapshotLstat = func(string) (os.FileInfo, error) { return nil, errors.New("judge stat fail") }
	jOut, err := c.systemFinalJudgeStep(map[string]any{}, nil, nil)
	snapshotLstat = origLstat
	require.NoError(t, err)
	assert.Equal(t, "INVALID_REQUEST", string(jOut.ErrorCode))

	origJudgeLoop := c.Config.Loops["judge"]
	delete(c.Config.Loops, "judge")
	_, err = c.systemFinalJudgeStep(map[string]any{}, nil, nil)
	require.Error(t, err)
	c.Config.Loops["judge"] = origJudgeLoop

	// Non-multimodal judge strips images cleanly and handles unparseable response
	c.Config.Loops["judge"] = config.LoopBinding{Harness: "codex-pro", Model: "gpt-6.2-astra", Channel: "chatgpt-subscription"}
	sd := happyDrivers()
	sd.judgeFn = func(a drivers.CallArgs) drivers.Result {
		assert.Empty(t, a.Images, "non-multimodal judge must not receive native image bytes")
		return drivers.MockResult(func(r *drivers.Result) { r.Text = "garbage" })
	}
	c.Drivers = sd.set()
	jOut, err = c.systemFinalJudgeStep(map[string]any{}, &liveAcceptanceOutcome{
		Applicable: true, VisualDelivery: "attached",
		VerifiedImages: []imageinput.Image{{MIMEType: "image/png", Data: makeValidPNGBytes(t)}},
	}, nil)
	require.NoError(t, err)
	assert.False(t, jOut.Pass)
	assert.NotEmpty(t, jOut.ErrorCode)
}

func TestV045CoverageJEVTriageMilestoneReplanAndEscalateHuman(t *testing.T) {
	// 1. JEV escalates immediately on first milestone Judge return
	t.Run("jev escalate-human halts remediation immediately", func(t *testing.T) {
		fx := newGitFixture(t)
		jevSrv := startMockJEVServer(t, func(choices map[string]string, _ string) string {
			if _, ok := choices["escalate-human"]; ok {
				return "escalate-human"
			}
			for k := range choices {
				return k
			}
			return ""
		})
		sd := happyDrivers()
		sd.judgeFn = func(a drivers.CallArgs) drivers.Result {
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = `{"verdict":"return","score":0.4,"reasons":["ambiguous spec"]}`
			})
		}
		opts := runOpts(fx, sd.set())
		enableMockJEV(t, fx.taskDir, opts.Config, jevSrv.URL+"/v1/systemone")
		summary, err := RunTask(opts)
		require.NoError(t, err)
		assert.Equal(t, "escalated", summary.Status)
		st := loadFixtureState(t, fx)
		last, _ := st.Inbox[len(st.Inbox)-1].(map[string]any)
		assert.Contains(t, last["reason"], "JEV triage escalated to human")
	})

	// 2. JEV routes to milestone-replan -> replan succeeds -> re-verifies and closes!
	t.Run("jev milestone-replan reopens planner and closes milestone", func(t *testing.T) {
		fx := newGitFixture(t)
		jevSrv := startMockJEVServer(t, func(choices map[string]string, _ string) string {
			if _, ok := choices["milestone-replan"]; ok {
				return "milestone-replan"
			}
			if _, ok := choices["tier-standard"]; ok {
				return "tier-standard"
			}
			for k := range choices {
				return k
			}
			return ""
		})
		sd := happyDrivers()
		judgeCalls := 0
		sd.judgeFn = func(a drivers.CallArgs) drivers.Result {
			judgeCalls++
			if judgeCalls == 1 {
				return drivers.MockResult(func(r *drivers.Result) {
					r.Text = `{"verdict":"return","score":0.5,"reasons":["contract mismatch"]}`
				})
			}
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = `{"verdict":"pass","score":0.95,"reasons":["replan resolved mismatch"]}`
			})
		}
		opts := runOpts(fx, sd.set())
		enableMockJEV(t, fx.taskDir, opts.Config, jevSrv.URL+"/v1/systemone")
		summary, err := RunTask(opts)
		require.NoError(t, err)
		assert.Equal(t, "completed", summary.Status)
		assert.Equal(t, 2, judgeCalls)
		st := loadFixtureState(t, fx)
		require.NotNil(t, st.Milestones["M-01"].Remediation)
		assert.Equal(t, "milestone-replan", st.Milestones["M-01"].Remediation.LastTriage)
	})

	// 3. Tier 3 Final Acceptance: L3 failure -> FINAL-FIX-01 heals -> passes; and L3 stall -> escalates
	t.Run("final acceptance L3 failure heals via FINAL-FIX-01", func(t *testing.T) {
		fx := newGitFixture(t)
		pkt1 := strings.Replace(fixturePacket("M01-T01", "R-01"),
			`  L1:
    - {cmd: "test -f build/M01-T01.txt", expect: "exit 0"}`,
			`  L1:
    - {cmd: "test -f build/M01-T01.txt", expect: "exit 0"}
  L3:
    - {cmd: "test -f build/final-ok.txt", expect: "exit 0"}`, 1)
		writeFile(t, filepath.Join(fx.taskDir, "task-packet-M01-T01.md"), pkt1)
		sd := happyDrivers()
		mockExec := drivers.NewMockDriver(nil)
		sd.execFn = func(a drivers.CallArgs) drivers.Result {
			_ = os.MkdirAll(filepath.Join(a.Cwd, "build"), 0o755)
			if a.PacketID == "M01-FIX-01" || a.PacketID == "FINAL-FIX-01" {
				_ = os.WriteFile(filepath.Join(a.Cwd, "build", "final-ok.txt"), []byte("ok"), 0o644)
			}
			_ = os.WriteFile(filepath.Join(a.Cwd, "build", "M01-T01.txt"), []byte("ok"), 0o644)
			_ = os.WriteFile(filepath.Join(a.Cwd, "build", "M01-T02.txt"), []byte("ok"), 0o644)
			return mockExec.Execute(a)
		}
		opts := runOpts(fx, sd.set())
		opts.Config.Acceptance.FinalTier = "always"
		summary, err := RunTask(opts)
		require.NoError(t, err)
		assert.Equal(t, "completed", summary.Status)
		st := loadFixtureState(t, fx)
		require.NotNil(t, st.FinalAcceptance)
		assert.Equal(t, "passed", st.FinalAcceptance.Status)
	})

	// 4. Tier 3 Final Acceptance: Judge error & L4 error escalate cleanly
	t.Run("final acceptance judge error escalates", func(t *testing.T) {
		fx := newGitFixture(t)
		sd := happyDrivers()
		judgeCalls := 0
		sd.judgeFn = func(a drivers.CallArgs) drivers.Result {
			judgeCalls++
			if judgeCalls == 1 {
				return drivers.MockResult(func(r *drivers.Result) { r.Text = `{"verdict":"pass","score":0.99,"reasons":["m1 ok"]}` })
			}
			return drivers.MockResult(func(r *drivers.Result) { r.Text = "garbage" })
		}
		opts := runOpts(fx, sd.set())
		opts.Config.Acceptance.FinalTier = "always"
		summary, err := RunTask(opts)
		require.NoError(t, err)
		assert.Equal(t, "escalated", summary.Status)
		st := loadFixtureState(t, fx)
		require.NotNil(t, st.FinalAcceptance)
		assert.Equal(t, "escalated", st.FinalAcceptance.Status)
	})
}

func TestV045CoverageExactEdgeBranches(t *testing.T) {
	newCtx := func(t *testing.T) (fixture, *Context) {
		t.Helper()
		fx := newGitFixture(t)
		cfg := mustConfig(t, fx)
		spec, err := contract.LoadSpec(fx.taskDir)
		require.NoError(t, err)
		pkts, err := contract.LoadPackets(fx.taskDir, spec)
		require.NoError(t, err)
		st := loadFixtureState(t, fx)
		pm := map[string]*contract.Packet{}
		for _, p := range pkts {
			pm[p.PacketID] = p
		}
		return fx, &Context{
			TaskDir:     fx.taskDir,
			Cwd:         fx.root,
			Config:      cfg,
			Spec:        spec,
			PacketList:  pkts,
			Packets:     pm,
			State:       st,
			EnvLookup:   os.LookupEnv,
			Now:         time.Now,
			Sleep:       func(time.Duration) {},
			Log:         func(string) {},
			Drivers:     happyDrivers().set(),
			metricsFile: filepath.Join(fx.taskDir, "metrics.jsonl"),
		}
	}

	// 1. extractGateFindings skips passing result inside a failing gate level
	_, c := newCtx(t)
	gf := c.extractGateFindings("M-01", map[string]any{
		"L2": map[string]any{
			"pass": false,
			"results": []any{
				map[string]any{"cmd": "true", "pass": true},
				map[string]any{"cmd": "false", "pass": false},
			},
		},
	})
	require.Len(t, gf, 1)
	assert.Equal(t, "false", gf[0].Target)

	// 2. createRemediationPacket skips packets from other milestones, intersects shared boundaries while unblocking finding targets, deduplicates findings, and surfaces write/reload/persist errors
	dedupedFindings := dedupeRemediationFindings([]prompts.RemediationFinding{
		{ID: "L4-01", Source: "l4-live-lcu", Category: "visual-clipping", Severity: "major", Evidence: "clipped in chrome"},
		{ID: "L4-01", Source: "milestone-judge", Severity: "major", Target: "index.html:22", Evidence: "fixed width 1200px"},
		{ID: "F-02", Source: "milestone-judge", Severity: "blocker", Evidence: "other"},
	})
	require.Len(t, dedupedFindings, 2)
	assert.Equal(t, "l4-live-lcu", dedupedFindings[0].Source)
	assert.Equal(t, "visual-clipping", dedupedFindings[0].Category)
	assert.Equal(t, "index.html:22", dedupedFindings[0].Target)
	c.PacketList = append(c.PacketList,
		&contract.Packet{PacketID: "M01-T03", Boundaries: contract.Boundaries{MustNotTouch: []string{"oracles/", "index.html"}}},
		&contract.Packet{PacketID: "M02-T01", Boundaries: contract.Boundaries{MustNotTouch: []string{"other.go"}}},
	)
	c.PacketList[0].Boundaries.MustNotTouch = []string{"oracles/", "index.html", "only-p1.go"}
	c.PacketList[1].Boundaries.MustNotTouch = []string{"oracles/", "index.html"}
	remedPkt, err := c.createRemediationPacket("M-01", []prompts.RemediationFinding{{ID: "F-1", Severity: "blocker", Target: "index.html:22", Evidence: "clipped"}}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"oracles/"}, remedPkt.Boundaries.MustNotTouch)

	// writeFile error (missing TaskDir)
	badWrite := *c
	badWrite.TaskDir = filepath.Join(t.TempDir(), "no-such-dir", "sub")
	_, err = badWrite.createRemediationPacket("M-01", []prompts.RemediationFinding{{ID: "F-1", Severity: "blocker", Evidence: "x"}}, nil)
	require.Error(t, err)

	// reloadPackets error (malformed sibling packet)
	fxReload, cReload := newCtx(t)
	writeFile(t, filepath.Join(fxReload.taskDir, "task-packet-M01-T99.md"), "---\npacket-id: [broken\n---\n")
	_, err = cReload.createRemediationPacket("M-01", []prompts.RemediationFinding{{ID: "F-1", Severity: "blocker", Evidence: "x"}}, nil)
	require.Error(t, err)

	// persistPlanContracts error (locked git index)
	fxPersist, cPersist := newCtx(t)
	writeFile(t, filepath.Join(fxPersist.root, ".git", "index.lock"), "locked")
	_, err = cPersist.createRemediationPacket("M-01", []prompts.RemediationFinding{{ID: "F-1", Severity: "blocker", Evidence: "x"}}, nil)
	require.Error(t, err)

	// 3. evaluateRemediationContinuation + runRemediationCycle stall -> circuit-break immediately
	_, cStall := newCtx(t)
	remStall := &state.RemediationState{Status: "idle"}
	stallFindings := []prompts.RemediationFinding{{ID: "F-STALL", Severity: "blocker", Evidence: "same"}}
	allow, _ := cStall.evaluateRemediationContinuation(remStall, stallFindings)
	require.True(t, allow)
	remed, stopped, stopReason, err := cStall.runRemediationCycle("M-01", &cStall.Spec.Milestones[0], remStall, stallFindings, nil)
	require.NoError(t, err)
	assert.False(t, remed)
	assert.False(t, stopped)
	assert.Contains(t, stopReason, "remediation halted")
	assert.Equal(t, "escalated", remStall.Status)

	// 4. runRemediationCycle milestone-replan error / stopped / failed / persist-error branches
	jevReplanSrv := startMockJEVServer(t, func(choices map[string]string, _ string) string {
		return "milestone-replan"
	})
	// 4a. perr != nil (unconfirmed cleanup during replan)
	fxRepErr, cRepErr := newCtx(t)
	enableMockJEV(t, fxRepErr.taskDir, cRepErr.Config, jevReplanSrv.URL+"/v1/systemone")
	sdPlanErr := happyDrivers()
	sdPlanErr.planFn = func(a drivers.CallArgs) drivers.Result {
		return drivers.MockResult(func(r *drivers.Result) { r.CleanupError = "orphan" })
	}
	cRepErr.Drivers = sdPlanErr.set()
	_, _, _, err = cRepErr.runRemediationCycle("M-01", &cRepErr.Spec.Milestones[0], &state.RemediationState{Status: "idle"}, stallFindings, nil)
	require.Error(t, err)

	// 4b. plan.Stopped (hard budget stop tripped right after JEV selects milestone-replan)
	fxRepStop, cRepStop := newCtx(t)
	lim1 := int64(1)
	cRepStop.Config.Budget.DailyTokenLimit = &lim1
	cRepStop.State.Budget.Daily = map[string]state.DailyBucket{time.Now().UTC().Format("2006-01-02"): {Tokens: 100}}
	jevReplanThenStop := startMockJEVServer(t, func(choices map[string]string, _ string) string {
		cRepStop.Config.Budget.Enforce = "hard"
		return "milestone-replan"
	})
	enableMockJEV(t, fxRepStop.taskDir, cRepStop.Config, jevReplanThenStop.URL+"/v1/systemone")
	remed, stopped, _, err = cRepStop.runRemediationCycle("M-01", &cRepStop.Spec.Milestones[0], &state.RemediationState{Status: "idle"}, stallFindings, nil)
	require.NoError(t, err)
	assert.False(t, remed)
	assert.True(t, stopped)

	// 4c. !plan.OK (planner driver fails)
	fxRepFail, cRepFail := newCtx(t)
	enableMockJEV(t, fxRepFail.taskDir, cRepFail.Config, jevReplanSrv.URL+"/v1/systemone")
	sdPlanFail := happyDrivers()
	sdPlanFail.planFn = func(a drivers.CallArgs) drivers.Result {
		return drivers.MockResult(func(r *drivers.Result) { ec := 1; r.ExitCode = &ec; r.Stderr = "HTTP 401 unauthorized" })
	}
	cRepFail.Drivers = sdPlanFail.set()
	remed, stopped, stopReason, err = cRepFail.runRemediationCycle("M-01", &cRepFail.Spec.Milestones[0], &state.RemediationState{Status: "idle"}, stallFindings, nil)
	require.NoError(t, err)
	assert.False(t, remed)
	assert.False(t, stopped)
	assert.Contains(t, stopReason, "remediation replan failed")

	// 4d. persistPlanContracts error after replan succeeds
	fxRepPersist, cRepPersist := newCtx(t)
	enableMockJEV(t, fxRepPersist.taskDir, cRepPersist.Config, jevReplanSrv.URL+"/v1/systemone")
	sdPlanPersist := happyDrivers()
	origPlan := drivers.NewMockDriver(nil)
	sdPlanPersist.planFn = func(a drivers.CallArgs) drivers.Result {
		res := origPlan.Plan(a)
		writeFile(t, filepath.Join(fxRepPersist.root, ".git", "index.lock"), "locked")
		return res
	}
	cRepPersist.Drivers = sdPlanPersist.set()
	_, _, _, err = cRepPersist.runRemediationCycle("M-01", &cRepPersist.Spec.Milestones[0], &state.RemediationState{Status: "idle"}, stallFindings, nil)
	require.Error(t, err)

	// 5. runRemediationCycle targeted-fix-packet error / processPacket-error / stopped branches
	// 5a. createRemediationPacket error
	_, cFixCreateErr := newCtx(t)
	cFixCreateErr.TaskDir = filepath.Join(t.TempDir(), "missing")
	_, _, _, err = cFixCreateErr.runRemediationCycle("M-01", &cFixCreateErr.Spec.Milestones[0], &state.RemediationState{Status: "idle"}, stallFindings, nil)
	require.Error(t, err)

	// 5b. processPacket returns error (unconfirmed cleanup)
	_, cFixProcErr := newCtx(t)
	sdFixErr := happyDrivers()
	sdFixErr.execFn = func(a drivers.CallArgs) drivers.Result {
		return drivers.MockResult(func(r *drivers.Result) { r.CleanupError = "orphan" })
	}
	cFixProcErr.Drivers = sdFixErr.set()
	_, _, _, err = cFixProcErr.runRemediationCycle("M-01", &cFixProcErr.Spec.Milestones[0], &state.RemediationState{Status: "idle"}, stallFindings, nil)
	require.Error(t, err)

	// 5d. processPacket pauses (pauseBefore = "review")
	_, cFixPause := newCtx(t)
	cFixPause.pauseBefore = "review"
	remed, stopped, _, err = cFixPause.runRemediationCycle("M-01", &cFixPause.Spec.Milestones[0], &state.RemediationState{Status: "idle"}, stallFindings, nil)
	require.NoError(t, err)
	assert.False(t, remed)
	assert.True(t, stopped)

	// 6. runAcceptanceRemediationLoop every error / stop / onEscalate path
	newLoopSpec := func(ctx *Context, rem *state.RemediationState) acceptanceLoopSpec {
		return acceptanceLoopSpec{
			scope:       "FINAL",
			scopeLabel:  "system final acceptance",
			judgeSource: "system-judge",
			gateLabel:   "system L3",
			ensureRem:   func() *state.RemediationState { return rem },
			saveRem:     func(*state.RemediationState) {},
			runGate:     func() (gateOutcome, error) { return gateOutcome{Pass: true}, nil },
			runJudge: func(gateOutcome, *liveAcceptanceOutcome, []prompts.RemediationFinding) (judgeOutcome, error) {
				return judgeOutcome{Pass: true, Verdict: &prompts.Verdict{Verdict: "pass"}}, nil
			},
		}
	}

	// 6a. beforeGate returns error
	_, cLoop := newCtx(t)
	sp := newLoopSpec(cLoop, &state.RemediationState{Status: "idle"})
	sp.beforeGate = func() (bool, error) { return false, errors.New("before gate boom") }
	_, _, err = cLoop.runAcceptanceRemediationLoop(sp)
	require.ErrorContains(t, err, "before gate boom")

	// 6b. runGate returns error
	sp = newLoopSpec(cLoop, &state.RemediationState{Status: "idle"})
	sp.runGate = func() (gateOutcome, error) { return gateOutcome{}, errors.New("gate boom") }
	_, _, err = cLoop.runAcceptanceRemediationLoop(sp)
	require.ErrorContains(t, err, "gate boom")

	// 6c. !gate.Pass -> rerr != nil, stopped == true, and !remediated + onEscalate
	sp = newLoopSpec(cLoop, &state.RemediationState{Status: "idle"})
	sp.runGate = func() (gateOutcome, error) {
		return gateOutcome{Pass: false, Levels: map[string]any{"L3": map[string]any{"pass": false, "identity-error": "bad"}}}, nil
	}
	cLoopErr := *cLoop
	cLoopErr.TaskDir = filepath.Join(t.TempDir(), "missing")
	_, _, err = cLoopErr.runAcceptanceRemediationLoop(sp)
	require.Error(t, err)

	_, cLoopStop := newCtx(t)
	cLoopStop.pauseBefore = "review"
	spStop := newLoopSpec(cLoopStop, &state.RemediationState{Status: "idle"})
	spStop.runGate = sp.runGate
	passed, _, err := cLoopStop.runAcceptanceRemediationLoop(spStop)
	require.NoError(t, err)
	assert.False(t, passed)

	_, cLoopEsc := newCtx(t)
	escCalled := false
	spEsc := newLoopSpec(cLoopEsc, &state.RemediationState{Status: "idle"})
	spEsc.runGate = func() (gateOutcome, error) { return gateOutcome{Pass: false, Levels: map[string]any{}}, nil }
	spEsc.onEscalate = func() { escCalled = true }
	passed, _, err = cLoopEsc.runAcceptanceRemediationLoop(spEsc)
	require.NoError(t, err)
	assert.False(t, passed)
	assert.True(t, escCalled)

	// 6d. runLiveAcceptance error, stopped, and L4 ErrorCode + onEscalate
	_, cL4Err := newCtx(t)
	cL4Err.Config.Acceptance.LiveMode = "required"
	cL4Err.Config.Loops["live-verify"] = config.LoopBinding{Harness: "dsh", Model: "gpt-6.2-astra", Channel: "chatgpt"}
	cL4Err.Drivers = &drivers.Drivers{}
	_, _, err = cL4Err.runAcceptanceRemediationLoop(newLoopSpec(cL4Err, &state.RemediationState{Status: "idle"}))
	require.ErrorContains(t, err, "no driver for live-verify")

	_, cL4Stop := newCtx(t)
	cL4Stop.Config.Acceptance.LiveMode = "required"
	cL4Stop.Config.Budget.Enforce = "hard"
	cL4Stop.Config.Budget.DailyTokenLimit = &lim1
	cL4Stop.State.Budget.Daily = map[string]state.DailyBucket{time.Now().UTC().Format("2006-01-02"): {Tokens: 100}}
	passed, _, err = cL4Stop.runAcceptanceRemediationLoop(newLoopSpec(cL4Stop, &state.RemediationState{Status: "idle"}))
	require.NoError(t, err)
	assert.False(t, passed)

	_, cL4Code := newCtx(t)
	cL4Code.Config.Acceptance.LiveMode = "required"
	delete(cL4Code.Config.Loops, "live-verify")
	escL4 := false
	spL4 := newLoopSpec(cL4Code, &state.RemediationState{Status: "idle"})
	spL4.onEscalate = func() { escL4 = true }
	passed, _, err = cL4Code.runAcceptanceRemediationLoop(spL4)
	require.NoError(t, err)
	assert.False(t, passed)
	assert.True(t, escL4)

	// 6e. runJudge error, stopped, and !judge.Pass -> rerr / stopped / onEscalate
	sp = newLoopSpec(cLoop, &state.RemediationState{Status: "idle"})
	sp.runJudge = func(gateOutcome, *liveAcceptanceOutcome, []prompts.RemediationFinding) (judgeOutcome, error) {
		return judgeOutcome{}, errors.New("judge boom")
	}
	_, _, err = cLoop.runAcceptanceRemediationLoop(sp)
	require.ErrorContains(t, err, "judge boom")

	sp = newLoopSpec(cLoop, &state.RemediationState{Status: "idle"})
	sp.runJudge = func(gateOutcome, *liveAcceptanceOutcome, []prompts.RemediationFinding) (judgeOutcome, error) {
		return judgeOutcome{Stopped: true}, nil
	}
	passed, _, err = cLoop.runAcceptanceRemediationLoop(sp)
	require.NoError(t, err)
	assert.False(t, passed)

	spJudgeFail := func(ctx *Context, rem *state.RemediationState) acceptanceLoopSpec {
		s := newLoopSpec(ctx, rem)
		s.runJudge = func(gateOutcome, *liveAcceptanceOutcome, []prompts.RemediationFinding) (judgeOutcome, error) {
			return judgeOutcome{Pass: false, Verdict: &prompts.Verdict{Verdict: "return", Reasons: []string{"bad"}}}, nil
		}
		return s
	}
	cJudgeErr := *cLoop
	cJudgeErr.TaskDir = filepath.Join(t.TempDir(), "missing")
	_, _, err = cJudgeErr.runAcceptanceRemediationLoop(spJudgeFail(&cJudgeErr, &state.RemediationState{Status: "idle"}))
	require.Error(t, err)

	_, cJudgeStop := newCtx(t)
	cJudgeStop.pauseBefore = "review"
	passed, _, err = cJudgeStop.runAcceptanceRemediationLoop(spJudgeFail(cJudgeStop, &state.RemediationState{Status: "idle"}))
	require.NoError(t, err)
	assert.False(t, passed)

	_, cJudgeEsc := newCtx(t)
	escJudge := false
	spJE := newLoopSpec(cJudgeEsc, &state.RemediationState{Status: "idle"})
	spJE.runJudge = func(gateOutcome, *liveAcceptanceOutcome, []prompts.RemediationFinding) (judgeOutcome, error) {
		return judgeOutcome{Pass: false, Verdict: &prompts.Verdict{Verdict: "return", Reasons: nil}}, nil
	}
	spJE.onEscalate = func() { escJudge = true }
	passed, _, err = cJudgeEsc.runAcceptanceRemediationLoop(spJE)
	require.NoError(t, err)
	assert.False(t, passed)
	assert.True(t, escJudge)

	// 7. runMilestoneVerificationLoop beforeGate error & pause paths
	_, cMsFatal := newCtx(t)
	cMsFatal.fatal = errors.New("preexisting fatal")
	_, err = cMsFatal.runMilestoneVerificationLoop(cMsFatal.Spec.Milestones[0], 0, 0)
	require.ErrorContains(t, err, "preexisting fatal")

	_, cMsProcErr := newCtx(t)
	cMsProcErr.Drivers = sdFixErr.set()
	_, err = cMsProcErr.runMilestoneVerificationLoop(cMsProcErr.Spec.Milestones[0], 0, 0)
	require.Error(t, err)

	_, cMsPause := newCtx(t)
	cMsPause.pauseBefore = "review"
	closed, err := cMsPause.runMilestoneVerificationLoop(cMsPause.Spec.Milestones[0], 0, 0)
	require.NoError(t, err)
	assert.False(t, closed)

	// 8. systemL3GateStep afterErr branch
	_, cL3After := newCtx(t)
	cL3After.PacketList = []*contract.Packet{{
		PacketID:   "M01-T01",
		Acceptance: contract.Acceptance{L3: []contract.GateEntry{{Cmd: "true", Expect: "exit 0"}}},
	}}
	origLstat := snapshotLstat
	firstCount := 0
	snapshotLstat = func(path string) (os.FileInfo, error) {
		firstCount++
		return origLstat(path)
	}
	_, _ = cL3After.candidateFingerprint(cL3After.Cwd)
	lstatCalls := 0
	snapshotLstat = func(path string) (os.FileInfo, error) {
		lstatCalls++
		if lstatCalls > firstCount {
			return nil, errors.New("after l3 stat boom")
		}
		return origLstat(path)
	}
	gAfter := cL3After.systemL3GateStep()
	snapshotLstat = origLstat
	assert.False(t, gAfter.Pass)

	// 9. systemFinalJudgeStep ferr != nil, r.Stopped, and mutation after judge
	_, cFJErr := newCtx(t)
	sdFJErr := happyDrivers()
	sdFJErr.judgeFn = func(a drivers.CallArgs) drivers.Result {
		return drivers.MockResult(func(r *drivers.Result) { r.CleanupError = "orphan" })
	}
	cFJErr.Drivers = sdFJErr.set()
	_, err = cFJErr.systemFinalJudgeStep(map[string]any{}, nil, nil)
	require.Error(t, err)

	_, cFJStop := newCtx(t)
	cFJStop.Config.Budget.Enforce = "hard"
	cFJStop.Config.Budget.DailyTokenLimit = &lim1
	cFJStop.State.Budget.Daily = map[string]state.DailyBucket{time.Now().UTC().Format("2006-01-02"): {Tokens: 100}}
	jStop, err := cFJStop.systemFinalJudgeStep(map[string]any{}, nil, nil)
	require.NoError(t, err)
	assert.True(t, jStop.Stopped)

	fxFJMut, cFJMut := newCtx(t)
	sdFJMut := happyDrivers()
	sdFJMut.judgeFn = func(a drivers.CallArgs) drivers.Result {
		_ = os.WriteFile(filepath.Join(fxFJMut.root, "mutated_by_judge.txt"), []byte("x"), 0o644)
		return drivers.MockResult(func(r *drivers.Result) { r.Text = `{"verdict":"pass","score":0.99,"reasons":["ok"]}` })
	}
	cFJMut.Drivers = sdFJMut.set()
	jMut, err := cFJMut.systemFinalJudgeStep(map[string]any{}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "INVALID_REQUEST", string(jMut.ErrorCode))

	// 10. judgeStepWithLive with JudgePanel non-multimodal stripping + resolveInvocationImages judge valid/invalid
	fxPanel, cPanel := newCtx(t)
	cPanel.Config.Loops["judge"] = config.LoopBinding{Harness: "claude-code-pro", Model: "claude-opus-4-7", Channel: "claude-subscription"}
	cPanel.Config.JudgePanel = &config.LoopBinding{Harness: "codex-pro", Model: "gpt-6.2-astra", Channel: "chatgpt-subscription"}
	pngBytes := makeValidPNGBytes(t)
	shotRel := "docs/minitask/reports/shot.png"
	writeFile(t, filepath.Join(fxPanel.root, filepath.FromSlash(shotRel)), string(pngBytes))
	_, loadedImgs := cPanel.collectVerifiedLiveScreenshots("docs/minitask/reports", nil)
	require.Len(t, loadedImgs, 1)
	sdPanel := happyDrivers()
	sdPanel.judgeFn = func(a drivers.CallArgs) drivers.Result {
		if a.Binding.Harness == "codex-pro" {
			assert.Empty(t, a.Images, "non-multimodal judge-panel must strip images")
		} else {
			assert.Len(t, a.Images, 1, "multimodal primary judge receives verified images")
		}
		return drivers.MockResult(func(r *drivers.Result) { r.Text = `{"verdict":"pass","score":0.95,"reasons":["ok"]}` })
	}
	cPanel.Drivers = sdPanel.set()
	jPanel, err := cPanel.judgeStepWithLive(cPanel.Spec.Milestones[0], &liveAcceptanceOutcome{
		Applicable:     true,
		VisualDelivery: "attached",
		VerifiedImages: loadedImgs,
	}, nil)
	require.NoError(t, err)
	assert.True(t, jPanel.Pass)

	// 11. OBS-22 & OBS-23: LCU transient infra failure classification, fresh-session retry,
	//     and pure verification-gap rerun-verification remediation without dummy FIX packet.
	assert.False(t, isTransientLCUInfraFailure(nil))
	assert.False(t, isTransientLCUInfraFailure(&prompts.LiveAcceptanceReport{Pass: true}))
	assert.False(t, isTransientLCUInfraFailure(&prompts.LiveAcceptanceReport{Pass: false, ConsoleErrors: []string{"err"}}))
	assert.False(t, isTransientLCUInfraFailure(&prompts.LiveAcceptanceReport{
		Pass:     false,
		Summary:  "GUI resource has unconfirmed cleanup",
		Findings: []prompts.RemediationFinding{{ID: "APP-1", Severity: "major", Evidence: "button clipped", Status: "open"}},
	}))
	assert.True(t, isTransientLCUInfraFailure(&prompts.LiveAcceptanceReport{
		Pass:    false,
		Summary: "blocked",
		Findings: []prompts.RemediationFinding{
			{ID: "MIN-1", Severity: "minor", Evidence: "note", Status: "open"},
			{ID: "L4-1", Severity: "blocker", Evidence: "Capability is not available: visibility", Status: "open"},
		},
		Journeys: []prompts.LiveJourneyResult{{ID: "J-1", Pass: false, Evidence: []string{"GUI resource has unconfirmed cleanup"}}},
	}))
	lcuFindings := extractLiveFindings("M-01", &prompts.LiveAcceptanceReport{
		Pass:     false,
		Findings: []prompts.RemediationFinding{{ID: "L4-1", Severity: "blocker", Category: "runtime-error", Evidence: "GUI resource has unconfirmed cleanup"}},
		Journeys: []prompts.LiveJourneyResult{{ID: "J-1", Pass: false, Evidence: []string{"Capability is not available: visibility"}}},
	})
	require.Len(t, lcuFindings, 2)
	assert.Equal(t, "verification-gap", lcuFindings[0].Category)
	assert.Equal(t, "verification-gap", lcuFindings[1].Category)

	// Auto fresh-session retry on transient LCU failure succeeds on attempt 2.
	_, cL4Retry := newCtx(t)
	cL4Retry.Config.Acceptance.LiveMode = "required"
	cL4Retry.Config.Loops["live-verify"] = config.LoopBinding{Harness: "dsh", Model: "gpt-6.2-astra", Channel: "chatgpt"}
	l4Calls := 0
	cL4Retry.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			l4Calls++
			if l4Calls == 1 {
				return drivers.MockResult(func(r *drivers.Result) {
					r.Text = `{"pass":false,"summary":"LCU blocked","journeys":[{"id":"J-1","pass":false,"evidence":["GUI resource has unconfirmed cleanup"]}],"findings":[{"id":"L4-01","severity":"blocker","category":"runtime-error","evidence":"Capability is not available: visibility"}]}`
				})
			}
			assert.Contains(t, a.Prompt, "Prior open findings")
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = `{"pass":true,"summary":"all viewports clean","journeys":[{"id":"J-1","pass":true,"evidence":["ok"]}]}`
			})
		},
	}
	l4Out, l4Err := cL4Retry.runLiveAcceptance("M-01", &cL4Retry.Spec.Milestones[0], 1, nil)
	require.NoError(t, l4Err)
	assert.Equal(t, 2, l4Calls)
	assert.True(t, l4Out.Pass)

	// Pure verification-gap findings route to rerun-verification (no dummy FIX packet).
	assert.False(t, allFindingsVerificationGaps(nil))
	assert.False(t, allFindingsVerificationGaps([]prompts.RemediationFinding{{Category: "behavior-mismatch"}}))
	assert.True(t, allFindingsVerificationGaps([]prompts.RemediationFinding{{Category: "verification-gap"}}))
	_, cGap := newCtx(t)
	remGap := &state.RemediationState{Status: "idle"}
	remediated, stopped, stopReason, gapErr := cGap.runRemediationCycle("M-01", &cGap.Spec.Milestones[0], remGap, []prompts.RemediationFinding{
		{ID: "L4-01", Severity: "blocker", Category: "verification-gap", Evidence: "LCU session interrupted", Status: "open"},
	}, nil)
	require.NoError(t, gapErr)
	assert.True(t, remediated)
	assert.False(t, stopped)
	assert.Empty(t, stopReason)
	assert.Equal(t, "rerun-verification", remGap.LastTriage)
	assert.Empty(t, remGap.LastPacketID)

	// 12. OBS-17: validatePlanningFiles field-specific error diagnostics.
	_, cPlanVal := newCtx(t)
	digest64 := strings.Repeat("a", 64)
	designRef := planning.Ref{Revision: 1, Digest: digest64}
	cPlanVal.State.Planning = &planning.State{
		Brief:         planning.Brief{Goal: "Approved Goal"},
		CurrentDesign: &designRef,
		Designs: []planning.Design{{
			Ref:          designRef,
			Requirements: []planning.Requirement{{ID: "R-01", Title: "Req 1", Milestone: "M-01"}},
			Milestones:   []planning.Milestone{{ID: "M-01", Title: "MS 1"}},
		}},
	}
	baseValidSpec := func(extraFront, goal, reqs, mss string) map[string]string {
		return map[string]string{
			"spec.md": "---\nspec-version: 1\ntitle: T\ngoal: \"" + goal + "\"\n" + extraFront + "requirements:\n" + reqs + "milestones:\n" + mss + "---\n# Spec\n",
		}
	}
	reqOne := "  - {id: R-01, title: Req 1, milestone: M-01}\n"
	msOne := "  - {id: M-01, title: MS 1}\n"
	planRefYAML := "planning-ref:\n  version: 1\n  design:\n    revision: 1\n    digest: " + digest64 + "\n  plans:\n    - revision: 1\n      digest: " + digest64 + "\n"
	require.ErrorContains(t, cPlanVal.validatePlanningFiles(baseValidSpec(planRefYAML, "Approved Goal", reqOne, msOne), planning.Request{}), "planning-ref must be omitted")
	require.ErrorContains(t, cPlanVal.validatePlanningFiles(baseValidSpec("", "Wrong Goal", reqOne, msOne), planning.Request{}), "differs from approved brief.goal")
	require.ErrorContains(t, cPlanVal.validatePlanningFiles(baseValidSpec("", "Approved Goal", reqOne+"  - {id: R-02, title: Extra, milestone: M-01}\n", msOne), planning.Request{}), "spec.md has 2 requirements")
	require.ErrorContains(t, cPlanVal.validatePlanningFiles(baseValidSpec("", "Approved Goal", reqOne, msOne+"  - {id: M-02, title: Extra}\n"), planning.Request{}), "spec.md has 2 milestones")

	// 13. OBS-27, OBS-29, OBS-30: remediation preserves trusted Plan checkpoints,
	//     filters L4 prior findings & honors Judge-resolved L4 findings, and resets
	//     stale remediation history on retry (milestone + FINAL).
	assert.Contains(t, prompts.BuildLiveAcceptancePrompt(prompts.LiveAcceptanceArgs{
		Spec: cPlanVal.Spec, Scope: "M-01", AppURL: "http://127.0.0.1:4173", ArtifactDir: "reports/live-acceptance/M-01-r1",
	}), "L4 vs L3 verification boundary")

	filteredL4Prior := livePriorFindings([]prompts.RemediationFinding{
		{ID: "F-01", Source: "milestone-judge", Category: "verification-gap", Status: "open"},
		{ID: "L4-RESOLVED", Source: "l4-live-lcu", Category: "visual-clipping", Status: "resolved"},
		{ID: "L4-01", Source: "l4-live-lcu", Category: "behavior-mismatch", Status: "open"},
		{ID: "VIS-01", Source: "milestone-judge", Category: "visual-clipping", Status: "open"},
	})
	require.Len(t, filteredL4Prior, 2)
	assert.Equal(t, "L4-01", filteredL4Prior[0].ID)
	assert.Equal(t, "VIS-01", filteredL4Prior[1].ID)

	merged := mergeAcceptanceFindings(
		"M-01",
		"milestone-judge",
		liveAcceptanceOutcome{
			Applicable: true,
			Pass:       false,
			Findings: []prompts.RemediationFinding{
				{ID: "F-01", Source: "l4-live-lcu", Severity: "blocker", Evidence: "echoed CLI finding", Status: "open"},
				{ID: "L4-02", Source: "l4-live-lcu", Severity: "major", Evidence: "still open", Status: "open"},
			},
		},
		judgeOutcome{
			Pass: false,
			Verdict: &prompts.Verdict{
				Verdict: "return",
				Findings: []prompts.RemediationFinding{
					{ID: "F-01", Status: "resolved"},
					{ID: "F-02", Severity: "major", Evidence: "audio unlock bug", Status: "open"},
				},
			},
		},
	)
	require.Len(t, merged, 2)
	assert.Equal(t, "L4-02", merged[0].ID)
	assert.Equal(t, "F-02", merged[1].ID)

	// When Judge passes and explicitly resolves every L4 finding, acceptance passes cleanly.
	_, cResolvedL4 := newCtx(t)
	cResolvedL4.Config.Acceptance.LiveMode = "required"
	cResolvedL4.Config.Loops["live-verify"] = config.LoopBinding{Harness: "dsh", Model: "gpt-6.2-astra", Channel: "chatgpt"}
	cResolvedL4.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(drivers.CallArgs) drivers.Result {
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = `{"pass":false,"summary":"sandbox note","findings":[{"id":"L4-SANDBOX","source":"l4-live-lcu","severity":"major","category":"verification-gap","evidence":"AudioContext unavailable in sandbox","status":"open"}]}`
			})
		},
	}
	remResL4 := &state.RemediationState{Status: "remediating", Rounds: 1}
	spResL4 := acceptanceLoopSpec{
		scope: "M-01", scopeLabel: "milestone M-01", milestone: &cResolvedL4.Spec.Milestones[0],
		judgeSource: "milestone-judge", gateLabel: "gate",
		ensureRem: func() *state.RemediationState { return remResL4 },
		saveRem:   func(r *state.RemediationState) { remResL4 = r },
		runGate:   func() (gateOutcome, error) { return gateOutcome{Pass: true}, nil },
		runJudge: func(gateOutcome, *liveAcceptanceOutcome, []prompts.RemediationFinding) (judgeOutcome, error) {
			return judgeOutcome{
				Pass: true,
				Verdict: &prompts.Verdict{
					Verdict:  "pass",
					Findings: []prompts.RemediationFinding{{ID: "L4-SANDBOX", Status: "resolved"}},
				},
			}, nil
		},
	}
	passedResL4, _, err := cResolvedL4.runAcceptanceRemediationLoop(spResL4)
	require.NoError(t, err)
	assert.True(t, passedResL4)
	assert.Equal(t, "resolved", remResL4.Status)

	// resetRemediationForRetry handles nil and resets stale convergence history while preserving OpenFindings.
	resetRemediationForRetry(nil)
	remStale := &state.RemediationState{
		Status: "escalated", Rounds: 2, LastTriage: "targeted-fix-packet", LastTriageReason: "old",
		History:      []state.RemediationRound{{Round: 1, OpenMajors: 3}, {Round: 2, OpenMajors: 3}},
		OpenFindings: []any{map[string]any{"id": "F-02"}},
	}
	resetRemediationForRetry(remStale)
	assert.Equal(t, "idle", remStale.Status)
	assert.Equal(t, 0, remStale.Rounds)
	assert.Empty(t, remStale.History)
	assert.Len(t, remStale.OpenFindings, 1)

	// Tier 3 runFinalAcceptance resets escalated remediation state on resume.
	fxFinRetry := newGitFixture(t)
	cFinRetry := unitTestContext(t, fxFinRetry)
	cFinRetry.Config.Acceptance.FinalTier = "always"
	cFinRetry.Config.Acceptance.LiveMode = "off"
	cFinRetry.State.FinalAcceptance = &state.FinalAcceptanceState{
		Status: "escalated",
		Remediation: &state.RemediationState{
			Status:  "escalated",
			Rounds:  2,
			History: []state.RemediationRound{{Round: 1, OpenBlockers: 2}},
		},
	}
	sdFin := happyDrivers()
	cFinRetry.Drivers = sdFin.set()
	finOK, finErr := cFinRetry.runFinalAcceptance()
	require.NoError(t, finErr)
	assert.True(t, finOK)
	assert.Equal(t, "passed", cFinRetry.State.FinalAcceptance.Status)
	assert.Equal(t, 0, cFinRetry.State.FinalAcceptance.Remediation.Rounds)

	// createRemediationPacket preserves trusted milestone Plan checkpoints in Git repos (OBS-27).
	_, cPlanKeep := trustedPlanFixture(t)
	fixPkt, fixErr := cPlanKeep.createRemediationPacket("M-01", []prompts.RemediationFinding{
		{ID: "F-02", Source: "milestone-judge", Severity: "major", Category: "behavior-mismatch", Target: "src/app.ts", Evidence: "bug", Fix: "fix it"},
	}, nil)
	require.NoError(t, fixErr)
	require.NotNil(t, fixPkt)
	needReplan, planReason := cPlanKeep.needsPlan("M-01")
	assert.False(t, needReplan, "creating a remediation packet must preserve trusted Plan checkpoint: %s", planReason)
	newHead, okNewHead := verify.GetBaseRef(cPlanKeep.Cwd)
	require.True(t, okNewHead)
	cPlanKeep.State.Planning = &planning.State{
		Active: &planning.Activation{Head: "old-head", Files: map[string]string{}},
	}
	cPlanKeep.refreshTrustedPlanCheckpoints(cPlanKeep.snapshotTrustedPlanCheckpoints())
	assert.Equal(t, newHead, cPlanKeep.State.Planning.Active.Head)

	// 14. OBS-31: orthogonal milestone `remediate` action, actionable defect filtering,
	//     HumanGuidance injection into remediation packets, and zero-waste PendingDirectFix loop.
	fxRem := newGitFixture(t, "build/M01-T01.txt", "build/M01-T02.txt")
	cRem := unitTestContext(t, fxRem)
	cRem.State.Revision = 1
	cRem.State.Milestones["M-01"] = state.MilestoneState{
		Status: "in-progress",
		Gate: map[string]any{
			"pass": true,
			"judge": map[string]any{
				"verdict": "return",
				"findings": []any{
					map[string]any{"id": "F-01", "severity": "major", "category": "verification-gap", "status": "resolved"},
					map[string]any{"id": "M-01-L4J-01", "severity": "blocker", "category": "verification-gap", "status": "open"},
					map[string]any{"id": "F-02", "severity": "major", "category": "behavior-mismatch", "target": "src/bootstrap.ts:772", "evidence": "audio skip", "fix": "call unlock", "status": "open"},
					map[string]any{"id": "MIN-01", "severity": "minor", "category": "behavior-mismatch", "status": "open"},
				},
			},
		},
		Remediation: &state.RemediationState{
			Status: "escalated",
			Rounds: 2,
			OpenFindings: []any{
				map[string]any{"id": "F-01", "severity": "major", "category": "behavior-mismatch", "status": "open"},
				map[string]any{"id": "M-01-L4J-01", "severity": "blocker", "category": "behavior-mismatch", "status": "open"},
				map[string]any{"id": "F-02", "severity": "major", "category": "behavior-mismatch", "target": "src/bootstrap.ts:772", "evidence": "audio skip", "fix": "call unlock", "status": "open"},
			},
		},
	}
	actionable := cRem.extractActionableMilestoneFindings("M-01", cRem.State.Milestones["M-01"])
	require.Len(t, actionable, 1)
	assert.Equal(t, "F-02", actionable[0].ID)

	// Fallback to failed gate levels when judge/remediation findings are empty.
	gateOnly := cRem.extractActionableMilestoneFindings("M-01", state.MilestoneState{
		Gate: map[string]any{
			"pass": false,
			"levels": map[string]any{
				"L2": map[string]any{"pass": false, "results": []any{map[string]any{"cmd": "npm test", "pass": false}}},
			},
		},
	})
	require.Len(t, gateOnly, 1)

	// triageMilestone `remediate` rejects empty defects when no guidance is supplied.
	cRemEmpty := unitTestContext(t, newGitFixture(t))
	cRemEmpty.State.Revision = 1
	cRemEmpty.State.Milestones["M-01"] = state.MilestoneState{Status: "in-progress"}
	emptyRemReq := MilestoneCommand{Action: "remediate", MilestoneID: "M-01", Revision: cRemEmpty.State.Revision, Reason: "fix"}
	emptyRemReq.UserAction = &MilestoneUserAction{Kind: "tty", TaskDir: cRemEmpty.TaskDir, MilestoneID: "M-01", Revision: emptyRemReq.Revision, Action: "remediate", Reason: "fix"}
	_, err = cRemEmpty.triageMilestone(emptyRemReq)
	require.ErrorContains(t, err, "no actionable open defects")

	// triageMilestone `remediate` with guidance synthesizes finding when none exist & creates RemediationState when nil.
	guidedReq := MilestoneCommand{Action: "remediate", MilestoneID: "M-01", Revision: cRemEmpty.State.Revision, Reason: "fix", Guidance: "fix mute click"}
	guidedReq.UserAction = &MilestoneUserAction{Kind: "tty", TaskDir: cRemEmpty.TaskDir, MilestoneID: "M-01", Revision: guidedReq.Revision, Action: "remediate", Reason: "fix", Guidance: "fix mute click"}
	_, err = cRemEmpty.triageMilestone(guidedReq)
	require.NoError(t, err)
	require.NotNil(t, cRemEmpty.State.Milestones["M-01"].Remediation)
	assert.True(t, cRemEmpty.State.Milestones["M-01"].Remediation.PendingDirectFix)
	assert.Equal(t, "fix mute click", cRemEmpty.State.Milestones["M-01"].HumanGuidance)

	// createRemediationPacket embeds HumanGuidance into packet body.
	fixGuided, err := cRemEmpty.createRemediationPacket("M-01", priorRemediationFindings(cRemEmpty.State.Milestones["M-01"].Remediation), nil)
	require.NoError(t, err)
	rawGuided, err := os.ReadFile(filepath.Join(cRemEmpty.TaskDir, "task-packet-"+fixGuided.PacketID+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(rawGuided), "Human triage guidance (authoritative)")
	assert.Contains(t, string(rawGuided), "fix mute click")

	// triageMilestone `remediate` on real M-01 state + PendingDirectFix skips redundant first gate/L4/Judge!
	realRemReq := MilestoneCommand{Action: "remediate", MilestoneID: "M-01", Revision: cRem.State.Revision, Reason: "fix F-02", Guidance: "preserve KeyM"}
	realRemReq.UserAction = &MilestoneUserAction{Kind: "tty", TaskDir: cRem.TaskDir, MilestoneID: "M-01", Revision: realRemReq.Revision, Action: "remediate", Reason: "fix F-02", Guidance: "preserve KeyM"}
	_, err = cRem.triageMilestone(realRemReq)
	require.NoError(t, err)
	remDirect := cRem.State.Milestones["M-01"].Remediation
	require.True(t, remDirect.PendingDirectFix)
	require.Len(t, priorRemediationFindings(remDirect), 1)
	assert.Equal(t, "F-02", priorRemediationFindings(remDirect)[0].ID)

	// PendingDirectFix happy path: executes fix packet BEFORE calling runGate (runGate called once, after fix!).
	gateCalls := 0
	cRem.Config.Acceptance.LiveMode = "off"
	cRem.Drivers = happyDrivers().set()
	spDirect := acceptanceLoopSpec{
		scope: "M-01", scopeLabel: "milestone M-01", milestone: &cRem.Spec.Milestones[0],
		judgeSource: "milestone-judge", gateLabel: "gate",
		ensureRem: func() *state.RemediationState { return cRem.State.Milestones["M-01"].Remediation },
		saveRem: func(r *state.RemediationState) {
			ms := cRem.State.Milestones["M-01"]
			ms.Remediation = r
			cRem.State.Milestones["M-01"] = ms
		},
		runGate: func() (gateOutcome, error) {
			gateCalls++
			return gateOutcome{Pass: true}, nil
		},
		runJudge: func(gateOutcome, *liveAcceptanceOutcome, []prompts.RemediationFinding) (judgeOutcome, error) {
			return judgeOutcome{Pass: true, Verdict: &prompts.Verdict{Verdict: "pass"}}, nil
		},
	}
	okDirect, _, err := cRem.runAcceptanceRemediationLoop(spDirect)
	require.NoError(t, err)
	assert.True(t, okDirect)
	assert.Equal(t, 1, gateCalls, "direct remediation must skip redundant pre-fix gate/L4/Judge pass")
	assert.Equal(t, "M01-FIX-01", cRem.State.Milestones["M-01"].Remediation.LastPacketID)

	// PendingDirectFix error, stopped, halted+onEscalate, and candidate-changed fallback branches.
	_, cDirErr := newCtx(t)
	cDirErr.TaskDir = filepath.Join(t.TempDir(), "missing")
	remDirErr := &state.RemediationState{PendingDirectFix: true, OpenFindings: remediationOpenFindingsAny(actionable)}
	spDirErr := spDirect
	spDirErr.ensureRem = func() *state.RemediationState { return remDirErr }
	spDirErr.saveRem = func(r *state.RemediationState) { remDirErr = r }
	_, _, err = cDirErr.runAcceptanceRemediationLoop(spDirErr)
	require.Error(t, err)

	_, cDirStop := newCtx(t)
	cDirStop.pauseBefore = "review"
	remDirStop := &state.RemediationState{PendingDirectFix: true, OpenFindings: remediationOpenFindingsAny(actionable)}
	spDirStop := spDirect
	spDirStop.ensureRem = func() *state.RemediationState { return remDirStop }
	spDirStop.saveRem = func(r *state.RemediationState) { remDirStop = r }
	okDirStop, _, err := cDirStop.runAcceptanceRemediationLoop(spDirStop)
	require.NoError(t, err)
	assert.False(t, okDirStop)

	_, cDirHalt := newCtx(t)
	remDirHalt := &state.RemediationState{
		PendingDirectFix: true,
		Rounds:           1,
		History:          []state.RemediationRound{{Round: 1, OpenMajors: 1, OpenIDs: []string{"F-02"}}},
		OpenFindings:     remediationOpenFindingsAny(actionable),
	}
	dirEscCalled := false
	spDirHalt := spDirect
	spDirHalt.ensureRem = func() *state.RemediationState { return remDirHalt }
	spDirHalt.saveRem = func(r *state.RemediationState) { remDirHalt = r }
	spDirHalt.onEscalate = func() { dirEscCalled = true }
	okDirHalt, _, err := cDirHalt.runAcceptanceRemediationLoop(spDirHalt)
	require.NoError(t, err)
	assert.False(t, okDirHalt)
	assert.True(t, dirEscCalled)

	// When human modified workspace after clicking remediate (candidate mismatch), fall straight into verification.
	_, cDirChanged := newCtx(t)
	cDirChanged.Config.Acceptance.LiveMode = "off"
	remDirChanged := &state.RemediationState{
		PendingDirectFix:       true,
		PendingDirectCandidate: "different-candidate-digest",
		OpenFindings:           remediationOpenFindingsAny(actionable),
	}
	changedGateCalls := 0
	spDirChanged := spDirect
	spDirChanged.ensureRem = func() *state.RemediationState { return remDirChanged }
	spDirChanged.saveRem = func(r *state.RemediationState) { remDirChanged = r }
	spDirChanged.runGate = func() (gateOutcome, error) {
		changedGateCalls++
		return gateOutcome{Pass: true}, nil
	}
	okDirChanged, _, err := cDirChanged.runAcceptanceRemediationLoop(spDirChanged)
	require.NoError(t, err)
	assert.True(t, okDirChanged)
	assert.Equal(t, 1, changedGateCalls)
	assert.Empty(t, remDirChanged.LastPacketID)

	// 15. OBS-32 & OBS-33: nextRemediationPacketID scans retired state.Packets,
	//     and reopened route-changed packets reset stale ExecutionPolicy cleanly.
	_, cFixID := newCtx(t)
	cFixID.State.Packets["M01-FIX-01"] = &state.PacketState{Status: "completed", Milestone: "M-01"}
	assert.Equal(t, "M01-FIX-02", cFixID.nextRemediationPacketID("M-01"))

	_, cPolReset := newCtx(t)
	enableExecutionPolicy(cPolReset)
	pReset := cPolReset.Packets["M01-T01"]
	psReset := cPolReset.State.Packets[pReset.PacketID]
	psReset.ExecutionPolicy = &state.ExecutionPolicyRecord{Version: 1, Route: "frontend", Current: "opus-ui", Identity: strings.Repeat("a", 64)}
	psReset.EvidenceHistory = []any{map[string]any{"at": "2026-01-01T00:00:00Z"}}
	recReset, _, err := cPolReset.executionPolicy(pReset)
	require.NoError(t, err)
	require.NotNil(t, recReset)
	assert.Equal(t, "default", recReset.Route)

	// Contract revision with changed route resets ExecutionPolicy on reload.
	_, cRevRoute := newCtx(t)
	cRevRoute.State.Packets["M01-T01"].Route = "frontend"
	cRevRoute.State.Packets["M01-T01"].ExecutionPolicy = &state.ExecutionPolicyRecord{Version: 1, Route: "frontend", Current: "opus-ui"}
	cRevRoute.State.ContractFingerprints = map[string]string{"M01-T01": "old-fp"}
	require.NoError(t, cRevRoute.reconcileContractRevisions())
	assert.Nil(t, cRevRoute.State.Packets["M01-T01"].ExecutionPolicy)

	// 16. OBS-40..OBS-42: Unified verification-gap taxonomy, dedupe preservation,
	//     two-axis convergence (bounded verification reruns never trip code-regression
	//     circuit-break), and JEV rerun-verification routing.
	assert.True(t, isVerificationGapFinding(prompts.RemediationFinding{
		ID:       "L4-01",
		Category: "runtime-error",
		Target:   "L4 verifier / Chrome GUI session",
		Evidence: "Subsequent tab access and reset were blocked by unconfirmed GUI cleanup. This is a verification blocker, not an observed game defect.",
	}))
	assert.False(t, isVerificationGapFinding(prompts.RemediationFinding{
		ID:       "F-02",
		Category: "behavior-mismatch",
		Target:   "src/app/bootstrap.ts:772",
		Evidence: "mute click skips audio unlock",
	}))

	// Judge echoing L4-01 as runtime-error must be normalized to verification-gap and never overwrite L4's verification-gap during dedupe.
	judgeGapOut := extractJudgeBlockingFindings("M-01", "milestone-judge", &prompts.Verdict{
		Verdict: "verification-gap",
		Findings: []prompts.RemediationFinding{
			{ID: "L4-01", Severity: "blocker", Category: "runtime-error", Target: "L4 验证器 / Chrome GUI 会话", Evidence: "故障发生在游戏收到点击之前"},
		},
	})
	require.Len(t, judgeGapOut, 1)
	assert.Equal(t, "verification-gap", judgeGapOut[0].Category)

	dedupedGap := dedupeRemediationFindings([]prompts.RemediationFinding{
		{ID: "L4-01", Source: "l4-live-lcu", Severity: "blocker", Category: "verification-gap", Evidence: "LCU cleanup failed"},
		{ID: "L4-01", Source: "milestone-judge", Severity: "blocker", Category: "runtime-error", Evidence: "generic restatement"},
	})
	require.Len(t, dedupedGap, 1)
	assert.Equal(t, "verification-gap", dedupedGap[0].Category)

	// Axis 1: After Round 1 code fix (1 major), Round 2 pure verification-gaps (2 blockers)
	// MUST run bounded rerun-verification (up to maxVerificationReruns=2) instead of false code-regression escalation!
	_, cTwoAxis := newCtx(t)
	remTwoAxis := &state.RemediationState{
		Status: "remediating",
		Rounds: 1,
		History: []state.RemediationRound{
			{Round: 1, OpenMajors: 1, OpenIDs: []string{"F-02"}, Triage: "targeted-fix-packet", PacketID: "M01-FIX-01"},
		},
	}
	gapBatch := []prompts.RemediationFinding{
		{ID: "L4-01", Severity: "blocker", Category: "runtime-error", Target: "L4 verifier / Chrome GUI session", Evidence: "blocked by unconfirmed GUI cleanup", Status: "open"},
		{ID: "M-01-L4J-01", Severity: "blocker", Category: "verification-gap", Target: "L4-M01", Evidence: "remaining viewports not run", Status: "open"},
	}
	for i := 1; i <= maxVerificationReruns; i++ {
		okRerun, stopRerun, reasonRerun, rErr := cTwoAxis.runRemediationCycle("M-01", &cTwoAxis.Spec.Milestones[0], remTwoAxis, gapBatch, nil)
		require.NoError(t, rErr)
		assert.True(t, okRerun, "verification rerun %d should be allowed", i)
		assert.False(t, stopRerun)
		assert.Empty(t, reasonRerun)
		assert.Equal(t, "rerun-verification", remTwoAxis.LastTriage)
		assert.Equal(t, i, verificationRerunCount(remTwoAxis.History))
	}
	// Next persistent verification-gap exceeds bounded verification rerun cap and escalates cleanly.
	okCap, stopCap, reasonCap, capErr := cTwoAxis.runRemediationCycle("M-01", &cTwoAxis.Spec.Milestones[0], remTwoAxis, gapBatch, nil)
	require.NoError(t, capErr)
	assert.False(t, okCap)
	assert.False(t, stopCap)
	assert.Contains(t, reasonCap, "verification-gap persisted")
	assert.Equal(t, "escalated", remTwoAxis.Status)

	// Axis 2: A prior rerun-verification round must be skipped from code-defect convergence history,
	// and mixed findings filter out verification-gaps so code FIX packets only receive code defects.
	_, cSkipGap := newCtx(t)
	remSkipGap := &state.RemediationState{
		Status: "remediating",
		Rounds: 1,
		History: []state.RemediationRound{
			{Round: 1, OpenBlockers: 2, OpenIDs: []string{"L4-01", "M-01-L4J-01"}, Triage: "rerun-verification"},
		},
	}
	mixed := []prompts.RemediationFinding{
		{ID: "L4-01", Severity: "blocker", Category: "verification-gap", Evidence: "LCU cleanup", Status: "open"},
		{ID: "F-03", Severity: "major", Category: "behavior-mismatch", Evidence: "audio state mismatch", Status: "open"},
	}
	codeOnly := filterCodeFindings(mixed)
	require.Len(t, codeOnly, 1)
	assert.Equal(t, "F-03", codeOnly[0].ID)
	allowAfterGap, decAfterGap := cSkipGap.evaluateRemediationContinuation(remSkipGap, codeOnly)
	assert.True(t, allowAfterGap)
	assert.Equal(t, "initial-remediation", decAfterGap.Policy)

	// JEV selecting rerun-verification on a finding routes through case "rerun-verification" cleanly.
	fxJevRerun, cJevRerun := newCtx(t)
	jevRerunSrv := startMockJEVServer(t, func(choices map[string]string, _ string) string {
		if _, ok := choices["rerun-verification"]; ok {
			return "rerun-verification"
		}
		for k := range choices {
			return k
		}
		return ""
	})
	enableMockJEV(t, fxJevRerun.taskDir, cJevRerun.Config, jevRerunSrv.URL+"/v1/systemone")
	remJevRerun := &state.RemediationState{Status: "idle"}
	okJevRerun, stopJevRerun, reasonJevRerun, errJevRerun := cJevRerun.runRemediationCycle(
		"M-01",
		&cJevRerun.Spec.Milestones[0],
		remJevRerun,
		[]prompts.RemediationFinding{{ID: "F-04", Severity: "major", Category: "behavior-mismatch", Evidence: "transient receipt issue", Status: "open"}},
		nil,
	)
	require.NoError(t, errJevRerun)
	assert.True(t, okJevRerun)
	assert.False(t, stopJevRerun)
	assert.Empty(t, reasonJevRerun)
	assert.Equal(t, "rerun-verification", remJevRerun.LastTriage)
	assert.Empty(t, remJevRerun.LastPacketID)

	// 17. OBS-48 & OBS-52: Non-crash verification-gap never triggers transient LCU retry,
	//     weaker retry preserves richer attempt-1 evidence, and runID scopes L4 invID.
	assert.False(t, isTransientLCUInfraFailure(&prompts.LiveAcceptanceReport{
		Pass:        false,
		Summary:     "All 3 viewports exercised; 19 screenshots saved; background-tab visibilityState stayed visible.",
		Screenshots: []prompts.LiveScreenshot{{Path: "reports/live-acceptance/M-01-r1/shot.png"}},
		Findings: []prompts.RemediationFinding{
			{ID: "M-01-L4J-01", Severity: "blocker", Category: "verification-gap", Evidence: "visibilityState remained visible"},
		},
	}))

	// When retry fails with fewer screenshots (or error), runLiveAcceptance preserves attempt 1's richer evidence.
	_, cPreserve := newCtx(t)
	cPreserve.Config.Acceptance.LiveMode = "required"
	cPreserve.Config.Loops["live-verify"] = config.LoopBinding{Harness: "dsh", Model: "gpt-6.2-astra", Channel: "chatgpt"}
	obs52PngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
		0xde, 0x00, 0x00, 0x00, 0x0c, 0x49, 0x44, 0x41,
		0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d,
		0xb0, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e,
		0x44, 0xae, 0x42, 0x60, 0x82,
	}
	preserveCalls := 0
	cPreserve.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			preserveCalls++
			if preserveCalls == 1 {
				shotDir := filepath.Join(cPreserve.TaskDir, "reports", "live-acceptance", "M-01-r1")
				require.NoError(t, os.MkdirAll(shotDir, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(shotDir, "shot-1.png"), obs52PngBytes, 0o644))
				return drivers.MockResult(func(r *drivers.Result) {
					r.Text = `{"pass":false,"summary":"LCU cleanup warning after capture","screenshots":[{"path":"docs/demo/reports/live-acceptance/M-01-r1/shot-1.png"}],"findings":[{"id":"L4-01","severity":"blocker","category":"verification-gap","evidence":"GUI resource has unconfirmed cleanup"}]}`
				})
			}
			// Retry returns error (0 screenshots, weaker than attempt 1)
			return drivers.MockResult(func(r *drivers.Result) {
				code := 1
				r.ExitCode = &code
				r.ErrorCode = errs.TRANSPORT
				r.Text = ""
			})
		},
	}
	preservedOut, preservedErr := cPreserve.runLiveAcceptance("M-01", &cPreserve.Spec.Milestones[0], 1, nil)
	require.NoError(t, preservedErr)
	assert.Equal(t, 2, preserveCalls)
	assert.Len(t, preservedOut.Screenshots, 1, "richer attempt 1 outcome must be preserved when retry crashes")
	assert.Empty(t, preservedOut.ErrorCode)

	// When both attempts fail with equal (0) screenshots and no error, return retryOut cleanly.
	_, cBothFail := newCtx(t)
	cBothFail.Config.Acceptance.LiveMode = "required"
	cBothFail.Config.Loops["live-verify"] = config.LoopBinding{Harness: "dsh", Model: "gpt-6.2-astra", Channel: "chatgpt"}
	bothCalls := 0
	cBothFail.Drivers.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			bothCalls++
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = fmt.Sprintf(`{"pass":false,"summary":"attempt %d LCU failed","findings":[{"id":"L4-01","severity":"blocker","category":"verification-gap","evidence":"GUI resource has unconfirmed cleanup"}]}`, bothCalls)
			})
		},
	}
	bothOut, bothErr := cBothFail.runLiveAcceptance("M-01", &cBothFail.Spec.Milestones[0], 1, nil)
	require.NoError(t, bothErr)
	assert.Equal(t, 2, bothCalls)
	assert.Contains(t, bothOut.Report.Summary, "attempt 2")
}
