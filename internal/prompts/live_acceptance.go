package prompts

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ckanner/flywheel/internal/contract"
)

// LiveJourneyResult captures one verified runtime/GUI user journey from L4 Live Acceptance.
type LiveJourneyResult struct {
	ID       string   `json:"id"`
	Pass     bool     `json:"pass"`
	Evidence []string `json:"evidence"`
}

// LiveScreenshot records one archived screenshot captured during L4 Live Acceptance.
type LiveScreenshot struct {
	Path      string `json:"path"`
	Viewport  string `json:"viewport,omitempty"`
	Label     string `json:"label,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	MediaType string `json:"media-type,omitempty"`
}

// LiveAcceptanceReport is the structured JSON contract returned by loops.live-verify.
type LiveAcceptanceReport struct {
	Pass          bool                 `json:"pass"`
	Summary       string               `json:"summary"`
	Journeys      []LiveJourneyResult  `json:"journeys,omitempty"`
	ConsoleErrors []string             `json:"console-errors,omitempty"`
	PageErrors    []string             `json:"page-errors,omitempty"`
	Screenshots   []LiveScreenshot     `json:"screenshots,omitempty"`
	Findings      []RemediationFinding `json:"findings,omitempty"`
}

// LiveAcceptanceArgs configures the L4 Live Acceptance prompt for loops.live-verify.
type LiveAcceptanceArgs struct {
	Spec          *contract.Spec
	Scope         string // M-01..M-NN or FINAL
	AppURL        string
	ArtifactDir   string // repo-relative directory where screenshots must be saved
	Viewports     []string
	Journeys      []contract.LiveJourney
	PriorFindings []RemediationFinding
}

// BuildLiveAcceptancePrompt builds the bounded L4 Live Acceptance instruction
// for loops.live-verify (DSH + LCU 0.5.1). The live verifier MUST NEVER mutate
// repository source code, tests, or contracts; Go enforces beforeIdentity == afterIdentity.
func BuildLiveAcceptancePrompt(a LiveAcceptanceArgs) string {
	journeysJSON, _ := json.MarshalIndent(a.Journeys, "", "  ")
	if len(a.Journeys) == 0 {
		journeysJSON = []byte("[]")
	}
	sections := []string{
		"You are the L4 Live Runtime & GUI Verifier for the Flywheel system.",
		"Your ONLY job is to interact with the live running application via real browser/desktop controls (LCU), exercise every declared user journey and viewport, capture clean visual evidence screenshots, and report objective runtime/UI findings.",
		"",
		"## Hard invariants (enforced mechanically by the Go orchestrator)",
		"- ZERO CODE MUTATION: NEVER edit, create, or delete any repository source file, test file, dependency, or contract file. The Go orchestrator hashes the entire repository tree before and after your run; any mutation outside the task ledger invalidates this L4 run immediately.",
		"- Save captured screenshots ONLY inside the designated task ledger artifact directory: `" + a.ArtifactDir + "` (PNG or JPEG files, e.g. `shot-1280x800.png`).",
		"- Exercise EVERY viewport listed below and verify: no horizontal overflow (`scrollWidth <= clientWidth`), no clipped buttons/labels/keycaps, no overlapping controls, zero uncaught page errors or console errors, and genuine end-to-end interactive state transitions.",
		"- Report only concrete, observed evidence. Never fabricate a pass or claim to have checked a viewport/journey you did not run.",
		"",
		"## LCU 0.5.x browser safety rules (CRITICAL — keeps the GUI session fast and reliable)",
		"- NEVER pass `visible` or `visibility` options to `lcu_cua.createBrowserTab(...)` (LCU rejects `visibility` with `Capability is not available: visibility`). Always omit `visible`.",
		"- NEVER call unsupported Canvas APIs (such as `canvas.getContext('2d')` / `getImageData`) inside `lcu_cua.evaluate(...)` — LCU's DOM sandbox does not expose `canvas.getContext`. Verify canvas/theme visuals via LCU screenshots plus DOM computed styles, bounding rects, and `data-*` state attributes.",
		"- Wrap EVERY `lcu_cua.evaluate(...)` expression in a single-line `(() => { try { ... } catch (e) { return { __evalError: String(e) }; } })()` with NO raw unescaped newlines so JavaScript parsing errors never abort the step.",
		"- Prefer exact, unique selectors (`#id`, `[data-testid=...]`, `[data-mode=...]`, or `getByRole(..., { exact: true })`) and always `await` locator resolution before `.click()` so strict-mode multi-matches do not waste steps.",
		"",
		"## L4 vs L3 verification boundary & finding category discipline (LCU 0.5.x sandbox scope)",
		"- L4 owns real browser visual rendering, layout/overflow/clipping/contrast, real user clicks/keyboard/reload interactions, DOM/UI state transitions, localStorage persistence, and LCU browser console errors across all required viewports.",
		"- LCU 0.5.x's `evaluate` sandbox intentionally does not expose certain low-level APIs (`window.AudioContext`, `canvas.getContext`, Playwright `pageerror` event hooks), does not reliably trigger OS-level tab occlusion (`document.visibilityState === 'hidden'`) when opening a second tab, cannot reliably simulate simultaneous multi-finger touch gestures or sub-frame lock-delay/animation race freeze-frames in desktop headless Chrome, and does not run repository CLI commands (such as `npm run verify` or unit tests). Those deterministic checks (including multi-touch pointer dispatch, sub-frame timing invariants, and CSS `:hover` pseudo-state rules once normal and `:focus-visible` contrast pass) are owned by L1/L2/L3 deterministic Playwright/unit gates before L4 runs.",
		"- Do NOT mark a journey or the overall L4 report `pass: false` solely because a low-level Web API, multi-finger touch simulation, sub-frame timing race, or CLI gate is outside LCU's sandbox — note the boundary factually in `evidence`, and judge `pass` strictly on observable live browser behavior, visual/layout integrity, real interactions, state persistence, and console errors.",
		"- Category discipline: use `category: \"runtime-error\"` STRICTLY for actual application console errors, uncaught page errors, or crashes inside the app under test. If L4 is blocked by an LCU/Chrome GUI session error, locator/verifier crash, or `GUI resource has unconfirmed cleanup` with NO observed application defect, you MUST emit `category: \"verification-gap\"` (never `runtime-error`).",
		"",
		"## Target live application",
		"Scope: " + a.Scope,
		"Spec goal: " + a.Spec.Goal,
		"Live URL (managed by Go watchdog, already verified ready): " + a.AppURL,
		"Required viewports: " + strings.Join(a.Viewports, ", "),
		"Screenshot output directory (repo-relative): " + a.ArtifactDir,
		"",
		"## User journeys to verify",
		string(journeysJSON),
	}
	if len(a.PriorFindings) > 0 {
		pfJSON, _ := json.MarshalIndent(a.PriorFindings, "", "  ")
		sections = append(sections,
			"",
			"## Prior open findings (verify whether each defect is now fixed on the live app)",
			string(pfJSON),
		)
	}
	sections = append(sections,
		"",
		"## Output",
		"End your reply with a final line containing ONLY this JSON:",
		`{"pass":true|false,"summary":"concise factual summary","journeys":[{"id":"J-01","pass":true|false,"evidence":["observed step and result"]}],"console-errors":[],"page-errors":[],"screenshots":[{"path":"`+a.ArtifactDir+`/shot-1280x800.png","viewport":"1280x800","label":"main screen"}],"findings":[{"id":"L4-01","source":"l4-live-lcu","severity":"blocker|major|minor","category":"visual-clipping|runtime-error|behavior-mismatch|missing-requirement|verification-gap","requirement-ids":["R-01"],"target":"viewport or component","evidence":"concrete observed defect and screenshot path","fix":"minimal concrete fix","status":"open|resolved"}]}`,
	)
	return strings.Join(sections, "\n")
}

// ParseLiveAcceptanceReport extracts the final JSON LiveAcceptanceReport line.
func ParseLiveAcceptanceReport(text string) (*LiveAcceptanceReport, error) {
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("empty live acceptance output")
	}
	var parsed *LiveAcceptanceReport
	if scanTailJSONLine(text, func(line string) bool {
		var r LiveAcceptanceReport
		if json.Unmarshal([]byte(line), &r) != nil || strings.TrimSpace(r.Summary) == "" {
			return false
		}
		parsed = &r
		return true
	}) {
		return parsed, nil
	}
	return nil, fmt.Errorf("no live acceptance JSON report found in output")
}
