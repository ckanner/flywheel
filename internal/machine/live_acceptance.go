package machine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/config"
	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/drivers"
	"github.com/ckanner/flywheel/internal/errs"
	"github.com/ckanner/flywheel/internal/fallback"
	"github.com/ckanner/flywheel/internal/imageinput"
	"github.com/ckanner/flywheel/internal/prompts"
	"github.com/ckanner/flywheel/internal/state"
)

// liveAcceptanceOutcome carries the verified result of an L4 Live Runtime & GUI
// Acceptance pass (managed server + LCU 0.5.1 + zero-mutation guard).
type liveAcceptanceOutcome struct {
	Applicable     bool
	SkipReason     string
	Pass           bool
	Stopped        bool
	ErrorCode      errs.ErrorCode
	ErrorMessage   string
	Report         *prompts.LiveAcceptanceReport
	VerifiedImages []imageinput.Image
	Screenshots    []prompts.LiveScreenshot
	VisualDelivery string // attached | unverified | none
	Record         map[string]any
	Findings       []prompts.RemediationFinding
}

var listenLoopback = net.Listen

var allocLoopbackPort = func() (int, error) {
	ln, err := listenLoopback("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

// startManagedLiveServer spawns the declared app server in an owned process
// group on an allocated loopback port, polls readyURL until HTTP 2xx/3xx or
// timeout, and returns (resolvedURL, stopFn, err). Calling stopFn always kills
// the entire process group and awaits exit before returning.
func (c *Context) startManagedLiveServer(srv *contract.LiveAcceptanceServer) (string, func(), error) {
	port, err := allocLoopbackPort()
	if err != nil {
		return "", nil, fmt.Errorf("allocate loopback port: %w", err)
	}
	portStr := strconv.Itoa(port)
	cmdText := strings.ReplaceAll(srv.Cmd, "${PORT}", portStr)
	readyURL := strings.ReplaceAll(srv.ReadyURL, "${PORT}", portStr)
	timeoutMs := srv.ReadyTimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = int(c.Config.Acceptance.ServerReadyTimeoutMs)
	}
	if timeoutMs <= 0 {
		timeoutMs = 15_000
	}

	parentCtx := c.RunContext
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	cmd := exec.Command("sh", "-c", cmdText)
	cmd.Dir = c.Cwd
	cmd.Env = append(os.Environ(), "PORT="+portStr)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		cancel()
		return "", nil, fmt.Errorf("start live acceptance server: %w", err)
	}
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- cmd.Wait()
	}()
	stop := func() {
		cancel()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		grace := time.Duration(c.Config.Watchdog.KillGraceMs) * time.Millisecond
		if grace <= 0 || grace > 2*time.Second {
			grace = 500 * time.Millisecond
		}
		select {
		case <-doneCh:
			return
		case <-time.After(grace):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-doneCh
		}
	}

	client := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	for {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, readyURL, nil)
		if reqErr != nil {
			stop()
			return "", nil, fmt.Errorf("invalid live acceptance ready-url %q: %w", readyURL, reqErr)
		}
		resp, getErr := client.Do(req)
		if getErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				return readyURL, stop, nil
			}
		}
		select {
		case waitErr := <-doneCh:
			cancel()
			return "", nil, fmt.Errorf("live acceptance server exited before ready (%s): %v", readyURL, waitErr)
		default:
		}
		if !time.Now().Before(deadline) {
			stop()
			return "", nil, fmt.Errorf("live acceptance server did not become ready at %s within %dms", readyURL, timeoutMs)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (c *Context) resolveLiveVerifyBinding() (fallback.Binding, error) {
	if b, ok := c.Config.Loops["live-verify"]; ok && strings.TrimSpace(b.Harness) != "" {
		return loopToBinding(b), nil
	}
	return fallback.Binding{}, fmt.Errorf("loops.live-verify is not configured")
}

func (c *Context) liveAcceptanceJourneys(scope string, milestone *contract.Milestone) []contract.LiveJourney {
	var out []contract.LiveJourney
	if scope == "FINAL" {
		out = append(out, c.Spec.SystemJourneys...)
		if c.Spec.LiveAcceptance != nil {
			out = append(out, c.Spec.LiveAcceptance.Journeys...)
		}
		return out
	}
	if c.Spec.LiveAcceptance != nil {
		for _, j := range c.Spec.LiveAcceptance.Journeys {
			if j.Milestone == "" || (milestone != nil && j.Milestone == milestone.ID) {
				out = append(out, j)
			}
		}
	}
	return out
}

func (c *Context) liveAcceptanceViewports() []string {
	if c.Spec.LiveAcceptance != nil && len(c.Spec.LiveAcceptance.Viewports) > 0 {
		return c.Spec.LiveAcceptance.Viewports
	}
	if len(c.Config.Acceptance.Viewports) > 0 {
		return c.Config.Acceptance.Viewports
	}
	return []string{"1280x800", "840x848", "375x667"}
}

// withManagedLoopbackOrigin appends the exact loopback origin (127.0.0.1 / localhost)
// of a Go-managed live server to lcu.config.allowedOrigins for this single
// live-verify invocation. External origins are never auto-authorized.
func withManagedLoopbackOrigin(raw json.RawMessage, appURL string) json.RawMessage {
	if len(raw) == 0 || appURL == "" {
		return raw
	}
	u, err := url.Parse(appURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return raw
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "localhost" {
		return raw
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return raw
	}
	lcu, ok := doc["lcu"].(map[string]any)
	if !ok || lcu["enabled"] != true {
		return raw
	}
	cfg, ok := lcu["config"].(map[string]any)
	if !ok {
		cfg = map[string]any{}
		lcu["config"] = cfg
	}
	origin := u.Scheme + "://" + u.Host
	var origins []string
	seen := false
	if existing, ok := cfg["allowedOrigins"].([]any); ok {
		for _, item := range existing {
			if s, ok := item.(string); ok {
				if s == origin {
					seen = true
				}
				origins = append(origins, s)
			}
		}
	}
	if !seen {
		origins = append(origins, origin)
	}
	cfg["allowedOrigins"] = origins
	b, _ := json.Marshal(doc)
	return b
}

// collectVerifiedLiveScreenshots inspects declared screenshots and any PNG/JPG/WebP
// files archived in scanDirs (up to imageinput.MaxImages), validating each via
// imageinput.Load so corrupted or tampered images are never passed to Judge.
func (c *Context) collectVerifiedLiveScreenshots(artifactRel string, declared []prompts.LiveScreenshot, extraRels ...string) ([]prompts.LiveScreenshot, []imageinput.Image) {
	seen := map[string]bool{}
	var candidates []prompts.LiveScreenshot
	for _, s := range declared {
		clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(s.Path)))
		if clean == "" || clean == "." || seen[clean] {
			continue
		}
		seen[clean] = true
		s.Path = clean
		candidates = append(candidates, s)
	}
	scanDirs := append([]string{artifactRel}, extraRels...)
	for _, dirRel := range scanDirs {
		if dirRel == "" {
			continue
		}
		fullDir := filepath.Join(c.Cwd, filepath.FromSlash(dirRel))
		entries, err := os.ReadDir(fullDir)
		if err != nil {
			continue
		}
		var names []string
		for _, e := range entries {
			if !e.IsDir() {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			ext := strings.ToLower(filepath.Ext(name))
			if ext != ".png" && ext != ".jpg" && ext != ".jpeg" && ext != ".webp" && ext != ".gif" {
				continue
			}
			rel := filepath.ToSlash(filepath.Join(dirRel, name))
			if !seen[rel] {
				seen[rel] = true
				candidates = append(candidates, prompts.LiveScreenshot{Path: rel, Label: name})
			}
		}
	}
	var verifiedMeta []prompts.LiveScreenshot
	var imgs []imageinput.Image
	for _, cand := range candidates {
		if len(imgs) >= imageinput.MaxImages {
			break
		}
		full := filepath.Join(c.Cwd, filepath.FromSlash(cand.Path))
		raw, err := os.ReadFile(full)
		if err != nil || len(raw) == 0 || len(raw) > imageinput.MaxImageBytes {
			continue
		}
		mediaType := detectRasterMIME(raw)
		if mediaType == "" {
			continue
		}
		sum := sha256.Sum256(raw)
		digest := hex.EncodeToString(sum[:])
		ref := imageinput.Reference{Path: cand.Path, SHA256: digest, MediaType: mediaType}
		loaded, err := imageinput.Load(c.Cwd, &imageinput.References{Version: 1, Images: []imageinput.Reference{ref}})
		if err != nil {
			continue
		}
		cand.SHA256 = digest
		cand.MediaType = mediaType
		verifiedMeta = append(verifiedMeta, cand)
		imgs = append(imgs, loaded[0])
	}
	return verifiedMeta, imgs
}

func detectRasterMIME(raw []byte) string {
	switch detected := http.DetectContentType(raw); detected {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return detected
	default:
		return ""
	}
}

var lcuInfraFailureMarkers = []string{
	"unconfirmed cleanup",
	"unconfirmed gui cleanup",
	"capability is not available",
	"stale gui lease",
	"gui resource",
	"lcu browser session",
	"lcu session recovery",
	"lcu could not recover",
	"l4 verifier",
	"l4 验证器",
	"chrome gui 会话",
	"not an observed game defect",
	"not an observed app",
	"no application defect was observed",
	"故障发生在游戏收到点击之前",
}

func isLCUInfraFailureText(s string) bool {
	lower := strings.ToLower(s)
	for _, marker := range lcuInfraFailureMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isLCUInfraFailureFinding(f prompts.RemediationFinding) bool {
	return isLCUInfraFailureText(f.Evidence) ||
		isLCUInfraFailureText(f.Fix) ||
		isLCUInfraFailureText(f.Target)
}

// isVerificationGapFinding is the single source of truth classifying whether a
// finding represents a verification-environment / LCU-verifier / evidence gap
// rather than an actionable code or product defect.
func isVerificationGapFinding(f prompts.RemediationFinding) bool {
	return strings.EqualFold(strings.TrimSpace(f.Category), "verification-gap") ||
		isLCUInfraFailureFinding(f)
}

// isTransientLCUInfraFailure returns true ONLY when an L4 run failed due to a
// genuine transient LCU/Chrome GUI session, lease, or capability error (zero
// console/page errors and zero non-infra defects). Completed runs with normal
// non-crash verification-gaps (such as sandbox limits) are NOT treated as
// crashed LCU sessions, preventing accidental discard of captured screenshots.
func isTransientLCUInfraFailure(report *prompts.LiveAcceptanceReport) bool {
	if report == nil || report.Pass || len(report.ConsoleErrors) > 0 || len(report.PageErrors) > 0 {
		return false
	}
	matched := isLCUInfraFailureText(report.Summary)
	for _, f := range report.Findings {
		if f.Status == "resolved" || f.Severity == "minor" {
			continue
		}
		if isLCUInfraFailureFinding(f) {
			matched = true
		} else {
			return false
		}
	}
	for _, j := range report.Journeys {
		if !j.Pass && isLCUInfraFailureText(strings.Join(j.Evidence, "; ")) {
			matched = true
		}
	}
	return matched
}

func extractLiveFindings(scope string, report *prompts.LiveAcceptanceReport) []prompts.RemediationFinding {
	var out []prompts.RemediationFinding
	if report == nil {
		return out
	}
	for _, f := range report.Findings {
		if f.Status == "resolved" || f.Severity == "minor" {
			continue
		}
		if f.Source == "" {
			f.Source = "l4-live-lcu"
		}
		if f.Status == "" {
			f.Status = "open"
		}
		if isVerificationGapFinding(f) {
			f.Category = "verification-gap"
		}
		out = append(out, f)
	}
	for i, j := range report.Journeys {
		if !j.Pass {
			evidence := strings.Join(j.Evidence, "; ")
			category := "behavior-mismatch"
			fix := "Fix live user journey " + j.ID + " so it passes on the running application"
			if isLCUInfraFailureText(evidence) {
				category = "verification-gap"
				fix = "Re-run live user journey " + j.ID + " in a fresh Chrome/LCU 0.5.1 session without unsupported options or uncaught evaluate exceptions"
			}
			out = append(out, prompts.RemediationFinding{
				ID:       fmt.Sprintf("%s-L4J-%02d", scope, i+1),
				Source:   "l4-live-lcu",
				Severity: "blocker",
				Category: category,
				Target:   "journey:" + j.ID,
				Evidence: evidence,
				Fix:      fix,
				Status:   "open",
			})
		}
	}
	for i, e := range report.ConsoleErrors {
		if strings.TrimSpace(e) == "" {
			continue
		}
		out = append(out, prompts.RemediationFinding{
			ID:       fmt.Sprintf("%s-L4C-%02d", scope, i+1),
			Source:   "l4-live-lcu",
			Severity: "major",
			Category: "runtime-error",
			Target:   "browser:console",
			Evidence: e,
			Fix:      "Resolve browser console error observed during L4 live acceptance",
			Status:   "open",
		})
	}
	for i, e := range report.PageErrors {
		if strings.TrimSpace(e) == "" {
			continue
		}
		out = append(out, prompts.RemediationFinding{
			ID:       fmt.Sprintf("%s-L4P-%02d", scope, i+1),
			Source:   "l4-live-lcu",
			Severity: "blocker",
			Category: "runtime-error",
			Target:   "browser:pageerror",
			Evidence: e,
			Fix:      "Resolve uncaught browser page error observed during L4 live acceptance",
			Status:   "open",
		})
	}
	return out
}

const maxLiveVerifyTransientRetries = 2

func liveVerifyErrorMessage(res drivers.Result, errCode errs.ErrorCode, parseErr error, driverFailed bool) string {
	if driverFailed {
		if res.ErrorMessage != nil && strings.TrimSpace(*res.ErrorMessage) != "" {
			return boundedDecisionText(strings.TrimSpace(*res.ErrorMessage), 400)
		}
		if strings.TrimSpace(res.SpawnError) != "" {
			return boundedDecisionText(strings.TrimSpace(res.SpawnError), 400)
		}
		if strings.TrimSpace(res.Stderr) != "" {
			return boundedDecisionText(strings.TrimSpace(res.Stderr), 400)
		}
		return string(errCode)
	}
	return parseErr.Error()
}

// runLiveAcceptance executes L4 Live Runtime & GUI Acceptance (managed app server
// + LCU 0.5.1 live-verify worker + beforeIdentity == afterIdentity zero-mutation
// guard + verified screenshot archival for multimodal Judge adjudication).
// Transient upstream provider/transport failures (SERVER/TRANSPORT/RATE_LIMIT/
// TIMEOUT/EMPTY_RESPONSE) retry with bounded exponential backoff up to
// min(retry.max-transport-retries, 2); transient LCU GUI lease/capability
// failures retry once with a fresh LCU session and isolated screenshot
// subdirectory, without consuming outer convergence rounds.
func (c *Context) runLiveAcceptance(scope string, milestone *contract.Milestone, round int, priorFindings []prompts.RemediationFinding) (liveAcceptanceOutcome, error) {
	applicable, reason := c.selectL4Applicability(scope, milestone)
	if !applicable {
		return liveAcceptanceOutcome{Applicable: false, SkipReason: reason, Pass: true, VisualDelivery: "none"}, nil
	}
	defer c.measurePhase("live-verify", scope)()

	maxTransport := c.Config.Retry.MaxTransportRetries
	if maxTransport > maxLiveVerifyTransientRetries {
		maxTransport = maxLiveVerifyTransientRetries
	}
	maxTotalExtra := maxTransport
	if maxTotalExtra < 1 {
		maxTotalExtra = 1
	}

	transportRetries := 0
	lcuRetried := false
	prior := priorFindings
	var bestLCU *liveAcceptanceOutcome

	for attempt := 0; ; attempt++ {
		out, err := c.runLiveAcceptanceOnce(scope, milestone, round, attempt, reason, prior)
		if err != nil || out.Stopped || out.Pass {
			return out, err
		}
		if bestLCU != nil && (out.ErrorCode != "" || len(out.Screenshots) < len(bestLCU.Screenshots)) {
			c.Log(fmt.Sprintf("live-verify %s: fresh-session retry produced weaker evidence (%d vs %d screenshots); preserving earlier outcome", scope, len(out.Screenshots), len(bestLCU.Screenshots)))
			return *bestLCU, nil
		}
		if attempt >= maxTotalExtra || c.err() != nil {
			return out, nil
		}
		if out.ErrorCode != "" {
			if errs.IsRetryable(out.ErrorCode) && transportRetries < maxTransport {
				delay := errs.ComputeBackoff(transportRetries, errs.BackoffOptions{
					BaseDelayMs: c.Config.Retry.BaseDelayMs,
					MaxDelayMs:  c.Config.Retry.MaxDelayMs,
					Jitter:      c.Config.Retry.Jitter,
				})
				transportRetries++
				c.Log(fmt.Sprintf("live-verify %s: transient error (%s: %s); retrying (%d/%d) after backoff",
					scope, out.ErrorCode, firstNonEmpty(out.ErrorMessage, string(out.ErrorCode)), transportRetries, maxTransport))
				c.waitRetry(time.Duration(delay)*time.Millisecond, "")
				continue
			}
			return out, nil
		}
		if !lcuRetried && isTransientLCUInfraFailure(out.Report) {
			lcuRetried = true
			copied := out
			bestLCU = &copied
			c.Log(fmt.Sprintf("live-verify %s: transient LCU infrastructure failure detected; retrying once with a fresh LCU session", scope))
			prior = append(append([]prompts.RemediationFinding{}, priorFindings...), out.Findings...)
			continue
		}
		return out, nil
	}
}

func (c *Context) runLiveAcceptanceOnce(scope string, milestone *contract.Milestone, round, infraAttempt int, reason string, priorFindings []prompts.RemediationFinding) (liveAcceptanceOutcome, error) {
	if err := c.err(); err != nil {
		return liveAcceptanceOutcome{}, err
	}
	if c.budgetGate() == "stop" {
		return liveAcceptanceOutcome{Applicable: true, Stopped: true}, nil
	}

	binding, bindErr := c.resolveLiveVerifyBinding()
	if bindErr != nil {
		finding := prompts.RemediationFinding{
			ID:       scope + "-L4-CONFIG",
			Source:   "l4-live-lcu",
			Severity: "blocker",
			Category: "verification-gap",
			Target:   "loops.live-verify",
			Evidence: bindErr.Error(),
			Fix:      "Configure loops.live-verify (e.g. dsh + dsh-lcu-verifier profile) or set acceptance.live-mode=off",
			Status:   "open",
		}
		return liveAcceptanceOutcome{
			Applicable:     true,
			Pass:           false,
			ErrorCode:      errs.INVALID_REQUEST,
			VisualDelivery: "none",
			Findings:       []prompts.RemediationFinding{finding},
			Record: map[string]any{
				"pass": false, "applicable": true, "reason": reason,
				"error": bindErr.Error(), "visual-delivery": "none", "at": c.nowISO(),
			},
		}, nil
	}

	beforeIdentity, beforeErr := c.candidateFingerprint(c.Cwd)
	if beforeErr != nil {
		return liveAcceptanceOutcome{
			Applicable:     true,
			Pass:           false,
			ErrorCode:      errs.INVALID_REQUEST,
			VisualDelivery: "none",
			Record: map[string]any{
				"pass": false, "applicable": true, "identity-error": beforeErr.Error(), "at": c.nowISO(),
			},
		}, nil
	}

	appURL := ""
	var stopServer func()
	if c.Spec.LiveAcceptance != nil && c.Spec.LiveAcceptance.Server != nil {
		url, stop, srvErr := c.startManagedLiveServer(c.Spec.LiveAcceptance.Server)
		if srvErr != nil {
			finding := prompts.RemediationFinding{
				ID:       scope + "-L4-SERVER",
				Source:   "l4-live-lcu",
				Severity: "blocker",
				Category: "runtime-error",
				Target:   c.Spec.LiveAcceptance.Server.Cmd,
				Evidence: srvErr.Error(),
				Fix:      "Ensure the application builds and starts cleanly on the configured server command and ready-url",
				Status:   "open",
			}
			return liveAcceptanceOutcome{
				Applicable:     true,
				Pass:           false,
				VisualDelivery: "none",
				Findings:       []prompts.RemediationFinding{finding},
				Record: map[string]any{
					"pass": false, "applicable": true, "reason": reason,
					"server-error": srvErr.Error(), "visual-delivery": "none", "at": c.nowISO(),
				},
			}, nil
		}
		appURL = url
		stopServer = stop
	}

	runDirName := fmt.Sprintf("%s-r%d", scope, round)
	if infraAttempt > 0 {
		runDirName = fmt.Sprintf("%s-r%d-a%d", scope, round, infraAttempt)
	}
	artifactDirAbs := filepath.Join(c.TaskDir, "reports", "live-acceptance", runDirName)
	_ = os.MkdirAll(artifactDirAbs, 0o755)
	artifactRel, relErr := filepath.Rel(c.Cwd, artifactDirAbs)
	if relErr != nil || strings.HasPrefix(artifactRel, "..") {
		artifactRel = filepath.ToSlash(filepath.Join("reports", "live-acceptance", runDirName))
	}
	artifactRel = filepath.ToSlash(artifactRel)

	prompt := prompts.BuildLiveAcceptancePrompt(prompts.LiveAcceptanceArgs{
		Spec:          c.Spec,
		Scope:         scope,
		AppURL:        firstNonEmpty(appURL, "(desktop/local target)"),
		ArtifactDir:   artifactRel,
		Viewports:     c.liveAcceptanceViewports(),
		Journeys:      c.liveAcceptanceJourneys(scope, milestone),
		PriorFindings: priorFindings,
	})

	provider := fallback.ResolveProvider(c.Config, binding.Harness, binding.Provider, binding.Channel)
	invID := "call-lv" + sessionHash([]any{c.runID, scope, round, infraAttempt, beforeIdentity})[:16]
	args := drivers.CallArgs{
		Subscription:   c.Config.Subscription,
		TaskDir:        c.TaskDir,
		Cwd:            c.Cwd,
		WorkspaceCwd:   c.WorkspaceCwd,
		PermissionMode: c.Config.PermissionMode("live-verify", binding.Harness),
		Prompt:         prompt,
		Model:          binding.Model,
		SessionTitle:   c.sessionTitle("live-verify", scope),
		RequestID:      invID,
		Binding: config.LoopBinding{
			NativeProfile: binding.NativeProfile,
			Harness:       binding.Harness,
			Provider:      provider,
			Model:         binding.Model,
			Channel:       binding.Channel,
			Thinking:      binding.Thinking,
		},
		APIKey:   c.channelApiKey(binding.Channel),
		APIKeys:  c.apiKeysFor(binding.Channel),
		Watchdog: c.wdogFor("live-verify"),
	}
	if binding.NativeProfile != "" {
		if profile, exists := c.Config.NativeProfiles[binding.NativeProfile]; exists && profile.Harness == binding.Harness {
			args.Native = withManagedLoopbackOrigin(profile.Options, appURL)
			args.Managed = &drivers.NativeAdmission{
				Version: 1, RunID: c.runID, InvocationID: invID,
				Role: "live-verify", Scope: scope, CandidateID: beforeIdentity,
				Channel: binding.Channel, TaskDir: c.TaskDir,
			}
		}
	}

	driver := c.Drivers.ForRole("live-verify")
	if driver == nil {
		if stopServer != nil {
			stopServer()
		}
		return liveAcceptanceOutcome{}, fmt.Errorf("no driver for live-verify")
	}

	trace := openLiveTrace(c.TaskDir, "live-verify/"+scope, "live-verify", scope, &state.SessionRecord{
		Action: "fresh",
		Last:   &state.SessionInvocation{ID: invID, Attempt: round},
	}, args, c.nowISO)
	if trace != nil {
		args.OnEvent = trace.event
	}
	res := driver.Execute(args)
	if trace != nil {
		trace.finish(res)
	}
	// Always stop managed server BEFORE checking afterIdentity so server temp state is quiesced.
	if stopServer != nil {
		stopServer()
	}
	c.recordSpawnMetrics(spawnMetricsArgs{role: "live-verify", model: binding.Model, channel: binding.Channel, prompt: prompt, result: &res})
	if err := c.stopForUnconfirmedCleanup("live-verify", "", res); err != nil {
		return liveAcceptanceOutcome{}, err
	}

	afterIdentity, afterErr := c.candidateFingerprint(c.Cwd)
	if afterErr != nil || afterIdentity != beforeIdentity {
		idErr := "live-verify mutated candidate tree; L4 evidence rejected (zero-mutation invariant violated)"
		if afterErr != nil {
			idErr = fmt.Sprintf("after live-verify candidate snapshot failed: %v", afterErr)
		}
		finding := prompts.RemediationFinding{
			ID:       scope + "-L4-MUTATION",
			Source:   "l4-live-lcu",
			Severity: "blocker",
			Category: "runtime-error",
			Target:   "candidate-tree",
			Evidence: idErr,
			Fix:      "Restore clean workspace; L4 live-verify must never modify repository files",
			Status:   "open",
		}
		return liveAcceptanceOutcome{
			Applicable:     true,
			Pass:           false,
			ErrorCode:      errs.INVALID_REQUEST,
			VisualDelivery: "none",
			Findings:       []prompts.RemediationFinding{finding},
			Record: map[string]any{
				"pass": false, "applicable": true, "identity-before": beforeIdentity,
				"identity-after": afterIdentity, "identity-error": idErr, "at": c.nowISO(),
			},
		}, nil
	}

	text := res.Text
	if text == "" {
		text = res.Stdout
	}
	driverFailed := res.ExitCode == nil || *res.ExitCode != 0 || !res.Settled ||
		res.TimedOut || res.Cancelled || res.ErrorCode != "" || res.SpawnError != ""
	var report *prompts.LiveAcceptanceReport
	var parseErr error
	if !driverFailed {
		report, parseErr = prompts.ParseLiveAcceptanceReport(text)
	}
	if driverFailed || parseErr != nil {
		errCode := errs.ClassifyError(toSpawnResult(res))
		if errCode == "" {
			errCode = errs.EMPTY_RESPONSE
		}
		errMsg := liveVerifyErrorMessage(res, errCode, parseErr, driverFailed)
		return liveAcceptanceOutcome{
			Applicable:     true,
			Pass:           false,
			ErrorCode:      errCode,
			ErrorMessage:   errMsg,
			VisualDelivery: "none",
			Record: map[string]any{
				"pass": false, "applicable": true, "reason": reason, "url": appURL,
				"identity": afterIdentity, "error-code": string(errCode), "error": errMsg,
				"visual-delivery": "none", "at": c.nowISO(),
			},
		}, nil
	}

	nativeEvidenceAbs := filepath.Join(c.TaskDir, "reports", "native", invID)
	nativeEvidenceRel, nRelErr := filepath.Rel(c.Cwd, nativeEvidenceAbs)
	if nRelErr != nil || strings.HasPrefix(nativeEvidenceRel, "..") {
		nativeEvidenceRel = ""
	}
	verifiedShots, verifiedImgs := c.collectVerifiedLiveScreenshots(artifactRel, report.Screenshots, filepath.ToSlash(nativeEvidenceRel))
	findings := extractLiveFindings(scope, report)
	pass := report.Pass && len(findings) == 0 && len(report.ConsoleErrors) == 0 && len(report.PageErrors) == 0
	if !pass && len(findings) == 0 {
		findings = append(findings, prompts.RemediationFinding{
			ID:       scope + "-L4-FAIL",
			Source:   "l4-live-lcu",
			Severity: "blocker",
			Category: "behavior-mismatch",
			Target:   appURL,
			Evidence: report.Summary,
			Fix:      "Investigate and resolve the failure reported by L4 live acceptance",
			Status:   "open",
		})
	}
	visualDelivery := "none"
	if len(verifiedImgs) > 0 {
		visualDelivery = "unverified"
		if jb, err := fallback.ResolveBinding(c.Config, "judge", ""); err == nil &&
			(jb.Harness == "claude-code-pro" || jb.Harness == "antigravity") {
			visualDelivery = "attached"
		}
	}
	rec := map[string]any{
		"pass":            pass,
		"applicable":      true,
		"reason":          reason,
		"url":             appURL,
		"identity":        afterIdentity,
		"summary":         report.Summary,
		"journeys":        report.Journeys,
		"console-errors":  report.ConsoleErrors,
		"page-errors":     report.PageErrors,
		"screenshots":     verifiedShots,
		"findings":        findings,
		"visual-delivery": visualDelivery,
		"at":              c.nowISO(),
	}
	return liveAcceptanceOutcome{
		Applicable:     true,
		Pass:           pass,
		Report:         report,
		VerifiedImages: verifiedImgs,
		Screenshots:    verifiedShots,
		VisualDelivery: visualDelivery,
		Record:         rec,
		Findings:       findings,
	}, nil
}
