package machine

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/config"
	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/decision"
	"github.com/ckanner/flywheel/internal/drivers"
	"github.com/ckanner/flywheel/internal/planning"
	"github.com/ckanner/flywheel/internal/prompts"
	"github.com/ckanner/flywheel/internal/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeValidPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 180, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func startMockJEVServer(t *testing.T, pick func(choices map[string]string, reqBody string) string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)
		var request struct {
			Questions map[string]struct {
				Criteria map[string]string `json:"criteria"`
			} `json:"questions"`
		}
		require.NoError(t, json.Unmarshal(body.Bytes(), &request))
		choices := request.Questions["action"].Criteria
		selected := pick(choices, body.String())
		require.Contains(t, choices, selected)
		probs := map[string]float64{}
		for id := range choices {
			probs[id] = 0
		}
		probs[selected] = 1
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "jev-1.14.0",
			"answers": map[string]any{
				"action":     map[string]any{"type": "choice", "choice": selected, "confidence": 1.0, "probabilities": probs},
				"applicable": map[string]any{"type": "noul", "noul": 1.0},
			},
			"usage": map[string]any{"input_tokens": 120, "output_tokens": 20},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func mustJSONString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func enableMockJEV(t *testing.T, taskDir string, cfg *config.Config, endpoint string) {
	t.Helper()
	t.Setenv("TEST_JEV_KEY", "test-secret")
	cfg.JEV = config.JEVConfig{
		Enabled:          true,
		Backend:          "http",
		Endpoint:         endpoint,
		Model:            "jev-1.14.0",
		KeyEnv:           "TEST_JEV_KEY",
		TimeoutMS:        5000,
		MaxCalls:         100,
		MinApplicability: 0.65,
		MinChoice:        0.55,
		AllowedData:      []decision.Category{decision.TaskSummary, decision.DiagnosticFacts},
	}
	raw, err := os.ReadFile(filepath.Join(taskDir, "flywheel.config.json"))
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	m["jev"] = cfg.JEV
	out, err := json.MarshalIndent(m, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "flywheel.config.json"), out, 0o644))
}

func TestV045JEVSemanticDecisionsAndOverrides(t *testing.T) {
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

	// 1. selectFinalAcceptanceTier hard overrides + fallbacks
	c.Config.Acceptance.FinalTier = "off"
	tier, _ := c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-standard", tier)

	c.Config.Acceptance.FinalTier = "always"
	tier, _ = c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-system-final", tier)

	c.Config.Acceptance.FinalTier = "auto"
	c.Spec.SystemJourneys = []contract.LiveJourney{{ID: "SJ-01", Goal: "full flow"}}
	tier, _ = c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-system-final", tier)
	c.Spec.SystemJourneys = nil

	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{Mode: "required"}
	tier, _ = c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-system-final", tier)

	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{
		Mode:   "optional",
		Server: &contract.LiveAcceptanceServer{Cmd: "true", ReadyURL: "http://127.0.0.1:${PORT}/"},
	}
	tier, _ = c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-system-final", tier)
	c.Spec.LiveAcceptance = nil

	// Quick single-milestone returns tier-standard
	c.State.Workflow = &state.WorkflowState{WorkflowSelection: contract.WorkflowSelection{Effective: "quick"}}
	tier, _ = c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-standard", tier)
	c.State.Workflow = nil

	// Default auto without JEV or live-acceptance returns tier-standard
	tier, _ = c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-standard", tier)

	// 2. selectL4Applicability hard overrides + fallbacks
	c.Config.Acceptance.LiveMode = "off"
	ok, _ := c.selectL4Applicability("M-01", &spec.Milestones[0])
	assert.False(t, ok)

	c.Config.Acceptance.LiveMode = "auto"
	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{Mode: "none"}
	ok, _ = c.selectL4Applicability("M-01", &spec.Milestones[0])
	assert.False(t, ok)

	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{Mode: "required"}
	ok, _ = c.selectL4Applicability("M-01", &spec.Milestones[0])
	assert.True(t, ok)

	c.Spec.LiveAcceptance = nil
	c.Config.Acceptance.LiveMode = "required"
	ok, _ = c.selectL4Applicability("M-01", &spec.Milestones[0])
	assert.True(t, ok)

	c.Config.Acceptance.LiveMode = "auto"
	ok, _ = c.selectL4Applicability("M-01", &spec.Milestones[0])
	assert.False(t, ok)

	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{
		Mode:   "optional",
		Server: &contract.LiveAcceptanceServer{Cmd: "true", ReadyURL: "http://127.0.0.1:${PORT}/"},
	}
	ok, _ = c.selectL4Applicability("M-01", &spec.Milestones[0])
	assert.True(t, ok)

	// 3. JEV enabled semantic routing for all 4 new decision points
	jevSrv := startMockJEVServer(t, func(choices map[string]string, _ string) string {
		if _, ok := choices["compact"]; ok {
			return "compact"
		}
		if _, ok := choices["tier-system-final"]; ok {
			return "tier-system-final"
		}
		if _, ok := choices["l4-not-applicable"]; ok {
			return "l4-not-applicable"
		}
		return "escalate-human"
	})
	enableMockJEV(t, fx.taskDir, c.Config, jevSrv.URL+"/v1/systemone")

	// Brief granularity JEV screen
	pState, err := planning.New(planning.Brief{
		Version: 1, ID: "b1", Goal: "Add ghost toggle", OriginalRequest: "Add toggle",
		Policy: "review-first", Evidence: []string{}, Constraints: []string{},
	})
	require.NoError(t, err)
	c.State.Planning = pState
	c.maybeScreenBriefGranularity(pState)
	assert.Equal(t, "compact", pState.Brief.DesignGranularity)
	assert.NotEmpty(t, pState.Brief.Evidence)
	// No-op when already set or nil
	c.maybeScreenBriefGranularity(nil)
	c.maybeScreenBriefGranularity(pState)

	// Final tier via JEV
	c.Spec.LiveAcceptance = nil
	tier, _ = c.selectFinalAcceptanceTier()
	assert.Equal(t, "tier-system-final", tier)

	// L4 applicability via JEV
	c.Spec.LiveAcceptance = &contract.LiveAcceptanceSpec{
		Mode:   "optional",
		Server: &contract.LiveAcceptanceServer{Cmd: "true", ReadyURL: "http://127.0.0.1:${PORT}/"},
	}
	ok, _ = c.selectL4Applicability("M-01", &spec.Milestones[0])
	assert.False(t, ok)

	// Remediation triage via JEV
	act, _ := c.triageRemediation("M-01", []prompts.RemediationFinding{
		{ID: "F-1", Severity: "blocker", Category: "missing-requirement", Target: "ui", Evidence: "ambiguous", Fix: "clarify", Status: "open"},
		{ID: "F-2", Severity: "minor", Status: "open"},
		{ID: "F-3", Severity: "blocker", Status: "resolved"},
	}, 1)
	assert.Equal(t, "escalate-human", act)
}

func TestV045MilestoneRemediationConvergesAcrossTwoFixPacketsAndCloses(t *testing.T) {
	fx := newGitFixture(t)
	sd := happyDrivers()
	mockExec := drivers.NewMockDriver(nil)

	// Make executor write build/<packet>.txt + valid done-report so L1 passes for original and FIX packets.
	sd.execFn = func(a drivers.CallArgs) drivers.Result {
		_ = os.MkdirAll(filepath.Join(a.Cwd, "build"), 0o755)
		_ = os.WriteFile(filepath.Join(a.Cwd, "build", "M01-T01.txt"), []byte("ok"), 0o644)
		_ = os.WriteFile(filepath.Join(a.Cwd, "build", "M01-T02.txt"), []byte("ok"), 0o644)
		return mockExec.Execute(a)
	}

	judgeCalls := 0
	sd.judgeFn = func(a drivers.CallArgs) drivers.Result {
		judgeCalls++
		switch judgeCalls {
		case 1:
			// Round 1: 2 blocking findings -> triggers M01-FIX-01
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = `{"verdict":"return","score":0.5,"reasons":["missing R-01 edge case","missing R-02 label"],"findings":[{"id":"M01-F-01","source":"milestone-judge","severity":"blocker","category":"missing-requirement","requirement-ids":["R-01"],"target":"a.ts","evidence":"missing A","fix":"implement A","status":"open"},{"id":"M01-F-02","source":"milestone-judge","severity":"major","category":"behavior-mismatch","requirement-ids":["R-02"],"target":"b.ts","evidence":"missing B","fix":"implement B","status":"open"}]}`
			})
		case 2:
			// Round 2: 1 remaining finding (2 -> 1 strictly converging!) -> triggers M01-FIX-02
			require.Contains(t, a.Prompt, "Prior open remediation findings")
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = `{"verdict":"return","score":0.8,"reasons":["M01-F-02 still open"],"findings":[{"id":"M01-F-01","severity":"blocker","evidence":"ok","status":"resolved","resolution":"fixed"},{"id":"M01-F-02","source":"milestone-judge","severity":"major","category":"behavior-mismatch","requirement-ids":["R-02"],"target":"b.ts","evidence":"still missing B","fix":"implement B","status":"open"}]}`
			})
		default:
			// Round 3: all resolved -> closes milestone!
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = `{"verdict":"pass","score":0.98,"reasons":["all findings resolved"],"findings":[{"id":"M01-F-02","severity":"major","evidence":"ok","status":"resolved","resolution":"fixed"}]}`
			})
		}
	}

	opts := runOpts(fx, sd.set())
	summary, err := RunTask(opts)
	require.NoError(t, err)
	assert.Equal(t, "completed", summary.Status)
	assert.Equal(t, 3, judgeCalls)

	st := loadFixtureState(t, fx)
	assert.Equal(t, "closed", st.Milestones["M-01"].Status)
	require.NotNil(t, st.Milestones["M-01"].Remediation)
	assert.Equal(t, "resolved", st.Milestones["M-01"].Remediation.Status)
	assert.Equal(t, 2, st.Milestones["M-01"].Remediation.Rounds)
	assert.Equal(t, "M01-FIX-02", st.Milestones["M-01"].Remediation.LastPacketID)
	assert.Equal(t, "completed", st.Packets["M01-FIX-01"].Status)
	assert.Equal(t, "completed", st.Packets["M01-FIX-02"].Status)
	assert.NoError(t, contract.ValidateStateValue(toAnyMap(t, st)))
}

func TestV045L4LiveAcceptanceManagedServerMultimodalJudgeAndFinalFixLoop(t *testing.T) {
	fx := newGitFixture(t)
	// Spec with live-acceptance + system-journeys (activates Tier 3 System Final Acceptance + L4)
	specWithLive := `---
spec-version: 1
title: Live UI Task
goal: Deliver verified UI with zero overflow.
non-goals: []
milestones:
  - id: M-01
    title: UI Feature
    gate: L2/L3 + L4 live green.
requirements:
  - id: R-01
    title: Render main view cleanly
    milestone: M-01
    verification: test -f build/M01-T01.txt
  - id: R-02
    title: Responsive narrow desktop
    milestone: M-01
    verification: test -f build/M01-T02.txt
live-acceptance:
  mode: required
  server:
    cmd: "node -e \"require('http').createServer((q,s)=>{s.writeHead(200);s.end('ok')}).listen(${PORT},'127.0.0.1')\""
    ready-url: "http://127.0.0.1:${PORT}/"
    ready-timeout-ms: 10000
  viewports: ["1280x800", "840x848"]
  journeys:
    - id: J-01
      milestone: M-01
      requirements: ["R-01", "R-02"]
      goal: Verify clean layout with zero overflow
system-journeys:
  - id: SJ-01
    requirements: ["R-01", "R-02"]
    goal: Full end-to-end visual verification
---
`
	writeFile(t, filepath.Join(fx.taskDir, "spec.md"), specWithLive)
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", "spec with live acceptance"}} {
		cmd := exec.Command("git", append([]string{"-C", fx.root}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}

	pngBytes := makeValidPNGBytes(t)
	sd := happyDrivers()
	mockExec := drivers.NewMockDriver(nil)
	sd.execFn = func(a drivers.CallArgs) drivers.Result {
		_ = os.MkdirAll(filepath.Join(a.Cwd, "build"), 0o755)
		_ = os.WriteFile(filepath.Join(a.Cwd, "build", "M01-T01.txt"), []byte("ok"), 0o644)
		_ = os.WriteFile(filepath.Join(a.Cwd, "build", "M01-T02.txt"), []byte("ok"), 0o644)
		return mockExec.Execute(a)
	}

	liveCalls := 0
	liveDriver := &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			liveCalls++
			// Extract artifact directory from prompt and save a real verified PNG screenshot!
			scopeDir := "M-01-r1"
			if strings.Contains(a.Prompt, "FINAL-r1") {
				scopeDir = "FINAL-r1"
			} else if strings.Contains(a.Prompt, "FINAL-r2") {
				scopeDir = "FINAL-r2"
			}
			shotRel := filepath.ToSlash(filepath.Join("docs", filepath.Base(fx.taskDir), "reports", "live-acceptance", scopeDir, "shot-840x848.png"))
			shotAbs := filepath.Join(fx.root, filepath.FromSlash(shotRel))
			require.NoError(t, os.MkdirAll(filepath.Dir(shotAbs), 0o755))
			require.NoError(t, os.WriteFile(shotAbs, pngBytes, 0o644))

			// On FINAL round 1, report visual clipping so FINAL-FIX-01 self-heals!
			if scopeDir == "FINAL-r1" {
				return drivers.MockResult(func(r *drivers.Result) {
					r.Text = mustJSONString(prompts.LiveAcceptanceReport{
						Pass:    false,
						Summary: "QUICK KEYS clipped at 840x848",
						Journeys: []prompts.LiveJourneyResult{
							{ID: "SJ-01", Pass: false, Evidence: []string{"right edge clipped 14px"}},
						},
						Screenshots: []prompts.LiveScreenshot{
							{Path: shotRel, Viewport: "840x848", Label: "narrow desktop"},
						},
						Findings: []prompts.RemediationFinding{
							{ID: "L4-01", Source: "l4-live-lcu", Severity: "major", Category: "visual-clipping", RequirementIDs: []string{"R-02"}, Target: "840x848", Evidence: "clipped", Fix: "responsive side columns", Status: "open"},
						},
					})
				})
			}
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = mustJSONString(prompts.LiveAcceptanceReport{
					Pass:     true,
					Summary:  "All viewports clean with zero overflow",
					Journeys: []prompts.LiveJourneyResult{{ID: "J-01", Pass: true, Evidence: []string{"0 overflow"}}},
					Screenshots: []prompts.LiveScreenshot{
						{Path: shotRel, Viewport: "840x848", Label: "clean"},
					},
				})
			})
		},
	}

	var judgeSawImages int
	sd.judgeFn = func(a drivers.CallArgs) drivers.Result {
		if len(a.Images) > 0 {
			judgeSawImages++
		}
		if strings.Contains(a.Prompt, "QUICK KEYS clipped at 840x848") {
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = `{"verdict":"return","score":0.6,"reasons":["L4 visual clipping at 840x848"],"findings":[{"id":"L4-01","source":"system-judge","severity":"major","category":"visual-clipping","requirement-ids":["R-02"],"target":"840x848","evidence":"clipped","fix":"fix css","status":"open"}]}`
			})
		}
		return drivers.MockResult(func(r *drivers.Result) {
			r.Text = `{"verdict":"pass","score":0.99,"reasons":["all verified including L4 screenshots"]}`
		})
	}

	dset := sd.set()
	dset.LiveVerify = liveDriver
	opts := runOpts(fx, dset)
	opts.Config.Loops["live-verify"] = config.LoopBinding{Harness: "dsh", Model: "gpt-6.2-astra", Channel: "chatgpt"}
	// Use multimodal antigravity harness for judge so verified L4 screenshots are attached!
	opts.Config.Loops["judge"] = config.LoopBinding{Harness: "antigravity", Model: "gemini-4-neon-high", Channel: "antigravity", Thinking: "high"}

	summary, err := RunTask(opts)
	require.NoError(t, err)
	assert.Equal(t, "completed", summary.Status)
	assert.Equal(t, 3, liveCalls, "M-01 L4 + FINAL r1 L4 (fail) + FINAL r2 L4 (pass)")
	assert.Equal(t, 3, judgeSawImages, "multimodal judge received verified L4 PNG bytes on every call")

	st := loadFixtureState(t, fx)
	require.NotNil(t, st.FinalAcceptance)
	assert.Equal(t, "tier-system-final", st.FinalAcceptance.Tier)
	assert.Equal(t, "passed", st.FinalAcceptance.Status)
	require.NotNil(t, st.FinalAcceptance.Remediation)
	assert.Equal(t, "resolved", st.FinalAcceptance.Remediation.Status)
	assert.Equal(t, "FINAL-FIX-01", st.FinalAcceptance.Remediation.LastPacketID)
	assert.Equal(t, "completed", st.Packets["FINAL-FIX-01"].Status)
	assert.NoError(t, contract.ValidateStateValue(toAnyMap(t, st)))
}

func TestV045L4ZeroMutationGuardRejectsTamperedTree(t *testing.T) {
	fx := newGitFixture(t)
	sd := happyDrivers()
	// live-verify mutates a source file -> MUST fail closed with identity-error!
	dset := sd.set()
	dset.LiveVerify = &mockCallbackDriver{
		execFn: func(a drivers.CallArgs) drivers.Result {
			_ = os.WriteFile(filepath.Join(a.Cwd, "tampered.txt"), []byte("mutated!"), 0o644)
			return drivers.MockResult(func(r *drivers.Result) {
				r.Text = `{"pass":true,"summary":"fake green"}`
			})
		},
	}
	opts := runOpts(fx, dset)
	opts.Config.Acceptance.LiveMode = "required"
	opts.Config.Loops["live-verify"] = config.LoopBinding{Harness: "dsh", Model: "gpt-6.2-astra", Channel: "chatgpt"}

	summary, err := RunTask(opts)
	require.NoError(t, err)
	assert.Equal(t, "escalated", summary.Status)

	st := loadFixtureState(t, fx)
	gate, _ := st.Milestones["M-01"].Gate.(map[string]any)
	l4, _ := gate["live-acceptance"].(map[string]any)
	assert.Equal(t, false, l4["pass"])
	assert.Contains(t, l4["identity-error"], "zero-mutation invariant violated")
}

func TestV045ManagedServerErrorsAndEdgePaths(t *testing.T) {
	fx := newGitFixture(t)
	cfg, err := config.Load(fx.taskDir, fx.root)
	require.NoError(t, err)
	c := &Context{TaskDir: fx.taskDir, Cwd: fx.root, Config: cfg}

	// Port allocation error seam
	origAlloc := allocLoopbackPort
	t.Cleanup(func() { allocLoopbackPort = origAlloc })
	allocLoopbackPort = func() (int, error) { return 0, errors.New("no ports") }
	_, _, err = c.startManagedLiveServer(&contract.LiveAcceptanceServer{Cmd: "true", ReadyURL: "http://127.0.0.1:${PORT}/"})
	require.ErrorContains(t, err, "allocate loopback port")
	allocLoopbackPort = origAlloc

	// Server exits immediately before ready
	_, _, err = c.startManagedLiveServer(&contract.LiveAcceptanceServer{Cmd: "exit 1", ReadyURL: "http://127.0.0.1:${PORT}/", ReadyTimeoutMs: 2000})
	require.ErrorContains(t, err, "exited before ready")

	// Invalid ready URL
	_, _, err = c.startManagedLiveServer(&contract.LiveAcceptanceServer{Cmd: "sleep 5", ReadyURL: "://bad-url", ReadyTimeoutMs: 2000})
	require.ErrorContains(t, err, "invalid live acceptance ready-url")

	// Ready timeout
	_, _, err = c.startManagedLiveServer(&contract.LiveAcceptanceServer{Cmd: "sleep 5", ReadyURL: "http://127.0.0.1:${PORT}/", ReadyTimeoutMs: 200})
	require.ErrorContains(t, err, "did not become ready")
}

type mockCallbackDriver struct {
	execFn func(drivers.CallArgs) drivers.Result
}

func (m *mockCallbackDriver) Name() string                              { return "mock" }
func (m *mockCallbackDriver) Plan(a drivers.CallArgs) drivers.Result    { return m.execFn(a) }
func (m *mockCallbackDriver) Execute(a drivers.CallArgs) drivers.Result { return m.execFn(a) }
func (m *mockCallbackDriver) Review(a drivers.CallArgs) drivers.Result  { return m.execFn(a) }
func (m *mockCallbackDriver) Judge(a drivers.CallArgs) drivers.Result   { return m.execFn(a) }
func (m *mockCallbackDriver) Intake(a drivers.CallArgs) drivers.Result  { return m.execFn(a) }
func (m *mockCallbackDriver) Garden(a drivers.CallArgs) drivers.Result  { return m.execFn(a) }

func toAnyMap(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out any
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}
