# Changelog

This file records source changes. Published package identities and validation
results are recorded separately in the [release runbook](docs/en/releasing.md)
and [validation index](docs/validation/README.md). Historical entries retain
their original language.

## 0.45.2 — 2026-12-01 (Go Doctor LCU 0.5.2 Compatibility, Sibling Ledger Status Filtering & Archived Delivery Copy)

- **Go `doctor` LCU `0.5.2` compatibility (`internal/diagnostic/native.go`, `internal/diagnostic/native_test.go`, `plugins/dsh/src/client/views/SettingsPage.tsx`, `ChatStreamView.tsx`, `locale.ts`)**:
  - Accept `dsh-plugin-lcu` `0.5.2` (alongside `0.5.0` and `0.5.1`) in Go `dshNative()` so `flywheel doctor --json` passes `native.lcu` and `native.manifest` when `dsh-plugin-lcu@0.5.2` is installed.
  - Update Settings / Stage 3 UI labels from `(0.5.1)` to `(0.5.2)`.
- **Sibling Flywheel task ledger filtering in delivery status (`internal/machine/delivery_handoff.go`, `internal/machine/delivery_v047_test.go`)**:
  - Exclude sibling historical Flywheel task ledgers (`docs/<other-slug>/` containing `state.json`, `brief.md`, or `.ignore`) in `readFilteredStatus()` alongside the current task's ledger, preventing archived main-repo delivery views from misreporting other tasks' untracked ledger artifacts as uncommitted business changes.
- **Post-merge archived delivery copy alignment (`plugins/dsh/src/client/views/ChatStreamView.tsx`, `DeliveryHandoffCard.tsx`, `plugins/dsh/test/v047-delivery-sidebar.test.js`)**:
  - Update the Stage 4 header link to `右侧审阅本次变更` when `diffMode === "merged-commit"`, and update Step 3's handoff button to `交给 DSH Agent 后续处理` (defaulting the modal intent to `custom`) once delivery is archived.

## 0.45.1 — 2026-12-01 (Delivery Handoff Architecture, Post-Merge Archive Diff & File Tree, Dismissible Error Banners, Tier 3 & LCU 0.5.2 Hardening, Stage 1.5 Feedback Visibility & Delivery Settings)

- **Post-merge archived diff & repo-file browsing + dismissible error banners (`internal/machine/delivery.go`, `delivery_handoff.go`, `plugins/dsh/src/client/types.ts`, `store.ts`, `WorkbenchPage.tsx`, `WorkbenchRightSidebar.tsx`, `DeliveryHandoffCard.tsx`)**:
  - When a task is merged into its base branch and `base...HEAD` becomes empty, automatically inspect the recorded `state.delivery.merge-sha` commit (`diffMode: "merged-commit"`, `diffCommit`) across `InspectDeliveryView`, `InspectDeliveryFileDiff`, and `InspectDeliveryTree` (still filtering out `docs/<slug>/` ledger files), so users can continue inspecting all delivered business files, unified diffs, and status badges in the main repo even after worktree and branch cleanup.
  - Adapt Stage 4 & Right Sidebar labels across the delivery lifecycle (`分支变更` / `Worktree 文件` before merge → `本次变更` / `主仓文件` + `已合并归档` after merge & cleanup), add `×` dismiss buttons (and local retry buttons) to `runsError`, `treeError`, `diffFileError`, `browserError`, and `previewServer.error`, eliminate duplicate global/sidebar error stacking, and auto-clear stale path errors on task migration or switch.
- **Post-cleanup migration cwd handoff, Stage 3 `--only final` routing & LCU 0.5.2 compatibility (`internal/machine/console.go`, `remediation.go`, `internal/cli/control.go`, `internal/prompts/`, `plugins/dsh/src/client/store.ts`, `native-doctor.js`, `scripts/release-preflight.js`)**:
  - Route `--only final` directly into Stage 3 `runFinalAcceptanceStep()` when milestones are closed and Tier 3 acceptance has not yet passed, and render a dedicated running light-ring card in Stage 3 while L3/L4 starts.
  - Return migrated `cwd` (`workspaceCwd`) from `control deliver` (`cleanup-worktree`) and switch `selectedTaskDir` + `selectedCwd` atomically in `store.ts` before refreshing, eliminating spurious `ENOENT` errors after worktree removal (`OBS-67`).
  - Reuse the already-passed L2/L3 deterministic gate receipt during `rerun-verification` rounds when the repository candidate identity is unchanged, and clarify L3 vs L4 ownership (multi-touch simulation, sub-frame timing races, CSS `:hover` pseudo-states) in both `BuildLiveAcceptancePrompt` and `BuildJudgePrompt` (`OBS-65`).
  - Accept `dsh-plugin-lcu` `0.5.0 || 0.5.1 || 0.5.2` across optional peer declarations, `native-doctor.js`, and `release-preflight.js`.
- **Go deterministic delivery inspection, local merge, ledger-safe worktree cleanup & generic push (`internal/machine/delivery.go`, `delivery_handoff.go`, `delivery_local.go`, `internal/cli/control.go`, `internal/config/config.go`, `internal/state/state.go`, `templates/state.schema.json`)**:
  - Extend `control delivery` (`inspect`, `file-diff`, `tree`) to serve GitHub, generic remote, and pure-local/worktree tasks with deterministic `handoff` metadata: Worktree vs main-repo location, adaptive Runbook (`kind: web-app|service|cli-or-lib|docs-or-config`, `scale: compact|full`, concise `displayCommand` + `rawCommand` + `serverCapable`, deduplicated across `spec.live-acceptance` / `package.json` / `go.mod` / `pyproject.toml` / `Cargo.toml` / `Makefile`), ledger-filtered `base..HEAD` business file diff & commits, `git merge-tree --write-tree` conflict preflight (safely ignoring historical Flywheel task ledgers in the main repo that do not collide with incoming changes), and worktree cleanup preflight.
  - Add confirmed `control deliver` actions: `merge-local` (`squash` default, `merge`, `ff-only` with conflict detection), `cleanup-worktree` (strictly gated on merge proof + clean business tree, atomically migrating `docs/<slug>/` ledger including `.traces/`/screenshots/`state.json` into `<workspaceCwd>/docs/<slug>/` and updating run index before removing the worktree), `push` (works with any HTTPS/SSH `origin`), `record-handoff` (persists Stage 4 DSH handoff sessions into `state.delivery.handoff-sessions[]`), and explicit `draft` override on `create`.
  - Align `deliveredCandidate()` with v0.46 `finalAcceptanceSatisfied()` so required Tier 3 acceptance cannot be bypassed before delivery.
  - Extend `DeliveryConfig` (`local-merge-strategy`, `migrate-ledger-on-cleanup`, `handoff.{provider,model,reasoning-effort,agent-preset,permission-mode,agent-team}`) with best-practice defaults (`squash`, migrate `true`, `chatgpt/gpt-6.2-sol · high`, `heavy`, `default`, `agent-team: false`).
- **DSH-style unified 3-tab Right Sidebar, Stage 1.5 visible feedback, Stage 4 inline Handoff Card, managed preview server & DSH Agent Handoff bridge (`plugins/dsh/src/console-read.js`, `control.js`, `client/components/Icons.tsx`, `client/views/WorkbenchRightSidebar.tsx`, `DeliveryHandoffCard.tsx`, `WorkbenchPage.tsx`, `ChatStreamView.tsx`, `SettingsPage.tsx`)**:
  - Surface `planning['ui-prototype'].feedback` directly inside Stage 1.5 card body and the Right Sidebar Preview strip, with `Rev #1 / Rev #2` switching via `readUIPrototype.availableRevisions`.
  - Replace standalone `PreviewPane` with a unified 3-tab `WorkbenchRightSidebar` with universal expand/restore (`Maximize`/`Minimize`) across all 3 tabs, monochrome linear SVG icons (`Icons.tsx`), `Preview` browser shell with host-managed local preview server (`preview-server` start/probe/logs/stop in an isolated process group, auto-cleaned on dispose), `Git Diff` (`base..HEAD` grouped files & unified diff with inline error state), and `Files` (lazy-loaded Worktree & ledger tree with Git badges & Finder reveal).
  - Render Stage 4 `DeliveryHandoffCard` adaptively (`compact` single card for small Quick/CLI/docs tasks vs `full` archetype-tailored cards, split-screen-safe layout & non-overflowing screenshot chips), adding `launch-delivery-handoff` host orchestration (Option B `workspaceRegistry` workspace attachment, `heavy` preset with fallback, `sandboxPolicy.registerWritableRoot` cross-worktree safeguard, `modelCatalog` provider resolution, `agentTeams.setEnabled(agent, ...)`, `sessionController.prompt(req, signal)`, and Go `record-handoff`).
  - Add the **Delivery & DSH Handoff** configuration card to `SettingsPage.tsx` and de-emphasize optional/unconfigured channels in the health strip.

## Unreleased (v0.46 First-Principles Hardening: Stage-3 Invariants, Tiered Timeout Recovery, Bounded L4 Retries & Truthful UI Projection)

- **Stage-2 vs Stage-3 ownership & unbypassable Tier 3 invariants (`internal/machine/jev_acceptance_decisions.go`, `run.go`, `milestone_triage.go`, `remediation.go`, `internal/cli/console_milestone.go`, `internal/prompts/`)**:
  - Extract pure deterministic `deterministicFinalAcceptanceTier()` / `finalAcceptanceSatisfied()` guards: `milestone-accept` on the final milestone now pauses (`status: paused`) instead of skipping Stage 3 when Tier 3 is required, and `finishTask()` mechanically refuses `status: completed` while required Tier 3 acceptance has not passed (`OBS-63`).
  - Clarify Stage 2 (`L4-MXX-*` only) vs Stage 3 (`SJ-*` and full cross-milestone regression) boundaries in `design-plan`, `plan`, `plan-review`, and `milestone-judge` prompts so `judge/M-XX` never deadlocks demanding Stage 3 receipts before closing `M-XX` (`OBS-62`).
  - Extend `milestone-triage` (`remediate` / `retry` / `accept`), `state.schema.json`, `fa.Gate["identity"]`, `console_milestone.go`, and DSH Stage 3 UI to support symmetric human triage on `FINAL`.
- **Unified tiered timeout recovery & bounded `live-verify` retries (`internal/machine/sessions.go`, `steps_execute.go`, `live_acceptance.go`, `templates/state.schema.json`, `docs/design.md`, `docs/*/session-recovery.md`)**:
  - Add `abandon.authority: "engine-timeout-policy"` for confirmed-cleanup watchdog timeouts (`TimedOut && Dispatch=="dispatched" && Outcome=="unknown" && CleanupConfirmed`) within strict side-effect boundaries (unchanged read-only guard or `!needs-live-credentials` `execute`), accounting once, retiring the timed-out thread without forging `outcome`, and feeding back into standard bounded retry/fallback loops while keeping unsafe/unconfirmed cases strictly `blocked` (`OBS-59`).
  - Add bounded exponential-backoff transient retries (`SERVER`/`TRANSPORT`/`RATE_LIMIT`/`TIMEOUT`/`EMPTY_RESPONSE`, up to `min(retry.max-transport-retries, 2)`) to `runLiveAcceptance` with per-attempt isolated screenshot subdirectories (`<scope>-r<round>-a<attempt>`), sharing the retry cap with `OBS-22` LCU infra recovery and preserving real upstream provider errors instead of overwriting them with JSON parse errors (`OBS-60`, `OBS-61a`).
- **Truthful remediation & Tier 3 UI projection (`internal/machine/remediation.go`, `plugins/dsh/src/client/stageGate.ts`, `ChatStreamView.tsx`)**:
  - Record `remediation.patched-candidate` and `status: "pending-reverify"` after a remediation packet merges, clear stale `fa.Judge` on fresh gate runs, and surface merged Round-1 findings under a dedicated "Awaiting re-verification" group with **Re-verify Only** as the primary CTA when Round-2 `live-verify` errors before Judge runs (`OBS-61b`).
  - Stop fabricating `tier3Status = 'passed'` from `state.status === 'completed'` in `stageGate.ts` when no `final-acceptance` record exists (`tier3Status = 'skipped'`).

## 0.45.0 — 2026-11-28 (Fractal Milestone & System Final Acceptance Loops, L4 Live/LCU 0.5.1 Bridge, 8-Point JEV Semantic Routing & Best-Practice Defaults)

- **L4 Live Runtime & GUI Acceptance with Sampling-vs-Adjudication Separation (`internal/machine/live_acceptance.go`, `internal/prompts/live_acceptance.go`, `templates/spec.schema.json`)**:
  - Remove the legacy diff-only blind `frontend-ux-review` audit cleanly across Go, schemas, DSH host/client, and tests.
  - Add Go-managed local server lifecycle (`startManagedLiveServer`: free loopback port allocation, `${PORT}` substitution, process-group watchdog, HTTP readiness poll, guaranteed teardown) and strict zero-code-mutation guard (`beforeIdentity == afterIdentity` after server teardown; any candidate mutation fails closed with `identity-error`).
  - Dispatch `loops.live-verify` (default `dsh` + `dsh-lcu-verifier` native profile with `dsh-plugin-lcu@0.5.1` and cross-process `local-desktop` lease), verify archived screenshots via `internal/imageinput`, and deliver verified PNG/JPEG/WebP bytes to multimodal read-only `Judge` backends (or record `visual-delivery: "unverified"` when the Judge harness does not support native images).
- **Unified Fractal Remediation & Tier 3 System Final Acceptance (`internal/machine/remediation.go`, `internal/contract/contract.go`, `internal/state/state.go`, `templates/task-packet.schema.json`, `templates/state.schema.json`)**:
  - Unify `RemediationFinding` across Packet Review, L2/L3 Gates, L4 Live/LCU, Milestone Judge, and System Final Judge.
  - Replace open-loop Milestone escalation and direct post-milestone `finishTask()` with convergence-driven **Milestone Remediation Loops** (`MXX-FIX-NN`) and **Tier 3 System Final Acceptance Loops** (`FINAL-FIX-NN`, full-system L3 + L4 + all-requirement `R-01..R-N` `System Final Judge`), both governed by `EvaluateConvergence` with high physical safety fuse `guardrails.convergence-fuse: 8` (immediate circuit-break on stall/rebound).
- **8-Point JEV Semantic Routing & Out-of-the-Box Best-Practice Defaults (`internal/machine/jev_acceptance_decisions.go`, `internal/config/`)**:
  - Add 4 new Go-preauthorized finite-choice JEV decision points: Brief granularity (`compact` vs `system`), Tier 3 Final Acceptance scale (`tier-standard` vs `tier-system-final`), L4 applicability (`l4-run` vs `l4-not-applicable`), and Remediation triage (`targeted-fix-packet` / `milestone-replan` / `escalate-human`).
  - Upgrade defaults across Go `Default()`, bundled example templates, and DSH Settings UI: `sessions.mode="scoped"`, `sessions.context="verified-incremental"`, `scheduler.dispatch="ready-queue"`, `scheduler.max-parallel=3`, `guardrails` (`5/3/500`, `convergence-fuse=8`, `max-plan-revisions=3`), `jev` (`max-calls=100` up to `500`, `min-applicability=0.65`, `min-choice=0.55`, `timeout-ms=10000`), `acceptance` (`final-tier="auto"`, `live-mode="auto"`, `viewports=["1280x800","840x848","375x667"]`), `loops.live-verify`, and Watchdog role timeouts (`design/plan: 1200s`, `execute/live-verify: 600s`, `wall: 7200s`).
- **DSH Settings UI & Workbench Sync (`plugins/dsh/src/client/views/SettingsPage.tsx`, `locale.ts`, `workflowTimeline.ts`, `WorkbenchPage.tsx`, `ChatStreamView.tsx`)**:
  - Add LCU 0.5.1 and JEV status cards to the health strip, fix `Antigravity (CLI)` label, add `dsh` harness + `loops.live-verify` + `native-profile` editing to the Stage Matrix, add `sessions.context`, `planning.clarify`, `acceptance.*`, `convergence-fuse`, and `execute`/`live-verify` Watchdog controls, and support `MXX-FIX-NN` / `FINAL-FIX-NN` remediation packets and `live-verify` traces across Workbench and host controls.

## 0.44.0 — 2026-11-28 (Systemic Context Engine, Convergence-Driven Kernel, Shared Read-Only Sandbox Discipline & Provider-Agnostic Cache Telemetry)

- **Unified verified-incremental context engine (`internal/machine/session_context.go`, `internal/prompts/prompts.go`, `internal/machine/steps_verdict.go`)**:
  - Consolidate all six incremental roles (`design-plan`, `design-review`, `plan`, `plan-review`, `execute`, `review`) through one shared `verifyIncrementalResume` admission gate.
  - Separate execution authority from writable outputs: bind `execute` incremental checkpoints to `ps.BaseRef` and exclude the packet's own `schedule.writes` targets (`isPacketWriteTarget`) from mutable worktree file hashing, eliminating false self-write `full` fallbacks while still invalidating on `base-ref` or external read-only context changes.
  - Extend `verified-incremental` to packet `review` (`reviewContextVersion = 3`, `prompts.ReviewLayer3Heading`): when the packet contract, `project-context.md`, and `human-guidance` remain unchanged, resume turns omit static Layer 1/2 contract/rubric/discipline scaffolding and send only Layer 3 (L1 evidence, diff, prior open findings); Quick final review (`finalSpec != nil`) stays on full prompts.
- **Unified convergence-driven retry kernel (`internal/machine/convergence.go`, `internal/machine/units.go`, `internal/machine/planning_engine.go`, `internal/planning/transitions.go`)**:
  - Replace ad-hoc execution grace rules and rigid 3-round cliffs with ONE `EvaluateConvergence(ConvergenceInput)` kernel shared across both Execution and Planning loops (`MaxExecutionGraceRounds = 3`, `MaxPlanningGraceRounds = 3`).
  - Strictly converging review loops (`0 < currOpen < prevOpen`), Case-B prior-ID-cleared single-remaining loops, and first-review-after-L1-failure loops continue automatically up to the explicit safety ceiling; stalled, oscillating, or rebounding loops circuit-break immediately.
  - Exclude grace retry entries from `reviewReturnCount` so bounded grace rounds never double-count review returns.
- **Single-source read-only sandbox discipline & provider-agnostic cache telemetry (`internal/prompts/prompts.go`, `internal/prompts/planning.go`, `internal/state/state.go`, `plugins/dsh/src/client/components/ComposerTelemetryDock.tsx`)**:
  - Extract one static `readOnlySandboxDiscipline` constant shared across all four read-only evaluators (`design-review`, `plan-review`, `review`, `judge`) preventing worktree/tmp artifact writes and enforcing batch single-command read-only inspection.
  - Record per-provider `calls` in `state.ProviderCache` (`budget.cache.by-provider.<provider>.calls`), remove the stale Antigravity ACP footnote from `ComposerTelemetryDock`, show per-provider `calls` and `Cache Write`, and classify small-sample / high-cache-write cold-start priming as neutral `[预热]` / `[warming]` instead of false `danger` red.

## 0.43.3 — 2026-11-27 (Bundled Antigravity 0.3.3 Failure Guard, First-Review Grace, Accurate Wire Prompt Telemetry & Systemic UI Timeline/Status/Co-Located Triage Overhaul)

- **Bundled `@ckanner/dsh-subagent-antigravity@0.3.3` inline-error guard (`plugins/dsh/vendor/antigravity.json`, `plugins/dsh/package.json`)**:
  - Upgrade bundled Antigravity adapter to `0.3.3`, which detects `agy` exit-0 inline executor errors (such as `⚠ failed to construct executor: unknown model key ...: model not found` with `usage.status === "unknown"`) and marks them `ok: false, outcome: "failed", session.resumable: false` so Flywheel retires poisoned threads instead of retrying them silently.
- **Go orchestrator review-budget decoupling, bounded inbox feedback & accurate wire prompt telemetry (`internal/machine/units.go`, `internal/drivers/drivers.go`, `internal/machine/sessions.go`, `internal/machine/context.go`)**:
  - Grant one bounded `first-review-grace` attempt when a packet reaches its base retry limit after L1 retries and encounters its **first-ever** Review `return` (`reviewReturnCount == 1`), preventing L1 failures from prematurely starving the packet's initial code-review fix cycle.
  - Compact `ps.LastFeedback` inside `packetEscalationFeedback` via `compactInboxLastFeedback` so escalation feedback stays bounded even on verbose L1 failures.
  - Record exact wire `len(args.Prompt)` via `drivers.Result.WirePromptBytes` in `metrics.jsonl` so verified-incremental delta prompts report truthful wire bytes instead of full-prompt lengths.
- **Systemic DSH UI timeline segmentation, strict parent-child status invariant & node-co-located `<TriageCard>` (`plugins/dsh/src/client/workflowTimeline.ts`, `ChatStreamView.tsx`, `WorkbenchPage.tsx`, `locale.ts`, `flywheel.module.css`)**:
  - Segment shared `planning:milestone/M-XX` scopes chronologically into distinct episodes via `buildPlanningScopeGroups` and match them to their exact `planning.requests` records: mid-execution local revisions (`engine-1-17`/`18`/`19`) attach directly beneath their triggering packet instead of jumping above completed packets, and blocked milestone planning requests (`engine-1-20`) render red `规划阻塞` instead of falsely green `已完成`.
  - Enforce the strict Parent-Child Status Invariant in `buildMilestoneTimeline` and `formatLocalizedStepStatus`: a milestone never displays gray `进行中` with zero running children (`blocked` → red `规划阻塞`, `paused` → amber `已暂停`, `closed` → green `已完成`, `pending` → gray `待开始` with zero `用时 0ms` noise); unify status vocabulary across Main Stream and TopBar (`实时流` → `进行中`, `待执行` → `待开始`, explicit `l1-failed` → `测试未通过` / `修订中`, `l1-passed` → `测试已通过`, `review-failed` → `待返修`, paused `executing` → `已暂停`).
  - Co-locate human `<TriageCard>` actions directly beneath their owning node: Packet `inbox` triage renders directly under its packet card, blocked/budget-stopped Milestone Planning triage renders inside `① 里程碑拆包规划与审查` with `重试 M-XX 拆包规划`, and Milestone Judge/Gate triage renders inside `③ 里程碑终验与裁决`; reserve the bottom `main-escalation-summary` exclusively for unattached/global blockers.

## 0.43.2 — 2026-11-27 (Unified 360° Orbiting Light-Ring, Seamless Packet Card Shell & Reviewer `verification-gap` Routing Discipline)

- **True 360° orbiting light-ring & CSS Cascade fix (`plugins/dsh/src/client/styles/flywheel.module.css`, `StyleScope.tsx`)**:
  - Replace the frozen `background: ... !important` horizontal gradient (`fwBorderFlow`, whose shorthand `!important` overrode `@keyframes` `background-position` per CSS Cascade) with a single-source `@property --fw-ring-angle` + `@keyframes fwRingSpin` (`2.2s linear infinite`) + high-contrast `conic-gradient(from var(--fw-ring-angle), ...)` placed at the end of `flywheel.module.css` with **zero `!important`** and preserved `:hover` / `prefers-reduced-motion` behavior.
  - Register `--fw-ring-angle` idempotently on mount via `CSS.registerProperty` inside `StyleScope.tsx` (zero import-time side effects) for Shadow DOM safety.
- **Unified packet card shell & consistent running-state liveness (`plugins/dsh/src/client/views/ChatStreamView.tsx`, `ExecutionBoard.tsx`)**:
  - Wrap each packet's header button and `.packetTimelineRow` micro-timeline inside a single rounded `.packetCardShell` (`overflow: hidden`) so active packets render ONE continuous orbiting light-ring around the entire card instead of a top-half-blue / bottom-half-gray split.
  - Share `isPacketEffectivelyRunning` in `ExecutionBoard.tsx` and `@mention` targets so `l1-passed` packets with an active Review trace stay visibly live everywhere.
- **Compiled CSS animation & shell integrity guard (`plugins/dsh/test/styles-integrity.test.js`, `milestone-and-ui.test.js`)**:
  - Enforce directly against compiled `dist/client.js` that `@property --fw-ring-angle`, `@keyframes flywheel_fwRingSpin_`, and `conic-gradient(from var(--fw-ring-angle)` survive bundling, forbid `background !important` on `.runningFlowCard`, forbid an outer border on `.packetTimelineRow`, and assert `.packetCardShell` wraps both packet header and timeline strip.
- **Reviewer `verification-gap` vs `return` routing discipline (`internal/prompts/prompts.go`, `prompts_test.go`)**:
  - Clarify in `BuildReviewPrompt` that `verification-gap` is strictly for missing/placeholder packet acceptance contracts or protected oracles requiring Plan Loop strengthening; when the contract already mandates real unit/regression tests and the executor only missed assertions in its writable test files, return `return` so Execute fixes them directly without an unnecessary Plan Loop detour.

## 0.43.1 — 2026-11-27 (Real-Data Multi-Milestone Audit Fixes: Retry Supersession, Inbox L1 Diagnostics, Fragment-Stripped Incremental Context, Concise Toolchain Memory & Chronological Switcher)

- **Retry-target supersession (`internal/machine/planning_projection.go`, `plugins/dsh/src/client/workflowTimeline.ts`)**: exclude explicitly `cancelled` planning requests from failed retry targets and stop inheriting older failures once a newer `completed` planning request supersedes them, ensuring `planning.projection.retry-target` stays anchored on the active milestone (`milestone / <current>`, `continue-execution: true`).
- **Self-contained `inbox` L1 failure diagnostics (`internal/machine/projection.go`, `plugins/dsh/src/client/views/ChatStreamView.tsx`)**: retain `failed-commands` and bounded failing L1 command output tails (up to 4 commands × 420 runes) on `inbox` packet projections via `compactInboxLastFeedback`; surface failing L1 commands and output tails directly inside `<TriageCard>` and deduplicate packet titles when `title === id`.
- **Canonical anchor-stripped context resolution & concise toolchain memory (`internal/machine/session_context.go`, `internal/machine/planning_activation.go`, `internal/machine/units.go`)**: strip Markdown `#anchor` fragments (`spec.md#M-02` → `spec.md`) via `normalizeContextRef` so worktree `verified-incremental` context reuse activates cleanly on anchored packet specs; filter inline eval scripts (`-e`/`-c`, multiline, `>160` chars) out of `project-context.md` `## Verified Workspace & Toolchain Facts`; and ensure `packetEscalationFeedback` falls back to `Evidence.Review` or `{}` rather than emitting literal `"null"` on `verification-gap` returns.
- **Chronological milestone attribution & continuous live-state truth (`plugins/dsh/src/client/workflowTimeline.ts`, `WorkbenchPage.tsx`, `ChatStreamView.tsx`, `store.ts`)**: recognize compact milestone/packet slugs (`m01t01` → `M-01`) and attribute legacy unscoped planning scopes by chronological milestone start timestamps so historical `M-01` revisions never trail below active `M-02` in the TopBar dropdown or Main Stream; merge contiguous global design headers; share `isPacketEffectivelyRunning` across Main Stream and TopBar `⚡ 当前运行中` quick-jump so executing packets stay visibly live during L1 checks; keep historical non-running plan cards collapsed; and tighten idle polling from 12s to 4s.

## 0.43.0 — 2026-11-27 (Whole-System Architectural Consolidation: Planning Control & Retry Projection, Unified Convergence Kernel, Single-Source Context Memory, Antigravity ACP Per-Turn Accounting & Milestone-Nested Workbench)

- **Declarative planning recovery, `cancel-plan`, `continue-execution` & engine-projected `retry-target` (`internal/machine/planning_control.go`, `internal/machine/planning_projection.go`, `internal/cli/planning.go`)**:
  - Add idempotent `planning.action = "cancel-plan"` (audited in `st.Inbox` as `planning-cancel`) to cleanly cancel an interrupted or mistargeted `pending`/`running` planning request and deterministically restore `planning.phase` (`ready` / `approved` / `awaiting-design-approval` / `cancelled`) without hand-editing `state.json`.
  - Add `continue-execution: true` on `planning.action = "plan"` (strictly gated on `milestone`/`packet` scope and existing `StartAllowed(p, *p.CurrentDesign)`), allowing the CLI & DSH retry button to resume milestone planning and flow straight into execution (`--planning-only` omitted) once approved.
  - Project a canonical `planning.projection.retry-target` (`scope`, `scope-id`, `continue-execution`, `failed-request-id`, `cancellable-request-id`) from Go so DSH never guesses or hardcodes `scope: "design"` when retrying a stopped milestone plan.
- **Unified convergence kernel & bounded planning grace (`internal/machine/convergence.go`, `internal/machine/planning_engine.go`, `internal/machine/units.go`, `templates/planning.schema.json`)**:
  - Unify Execute/Review and Plan/Plan-Review convergence checks behind one pure `EvaluateConvergence` kernel; allow strictly converging planning requests (monotonic open-finding drop and `<= 2` open blockers) up to `MaxPlanningGraceRounds = 2` (`grace-rounds` in `planning.schema.json`) while keeping `max-rounds` immutable, and emit open-findings diagnostics for both `design` and `milestone`/`packet` scopes.
- **Single-source deterministic `project-context.md` renderer (`internal/machine/planning_activation.go`, `internal/machine/milestone_triage.go`, `internal/machine/run.go`)**:
  - Replace ad-hoc appends with one pure idempotent `renderProjectContext(st, prepareCmd)` synthesizer rendering stable planning authority, `## Delivered Milestones` (derived directly from closed `st.Milestones` and completed packets), and `## Verified Workspace & Toolchain Facts` (verified L1 commands + `verify.prepare-cmd`) so milestone memory is never overwritten or duplicated across re-activations.
- **Bundled `@ckanner/dsh-subagent-antigravity@0.3.2` & ACP per-turn usage accounting (`internal/drivers/antigravity.go`, `plugins/dsh/vendor/antigravity.json`)**:
  - Upgrade bundled Antigravity adapter to `0.3.2`: ACP `session/prompt` returns `usage.scope = "turn"` (retaining `scope = "conversation"` for legacy headless CLI) and streams redacted single-line `[tool]` / throttled `[thought]` live progress without polluting `outputText`.
  - Update `parseAntigravityUsage` in Go to extract exact per-turn `Usage` (`Input = inputTokens + cacheReadTokens`, `CacheRead`, `Output`, `Reasoning`, `TotalTokens`, `UsageStatus = "complete"`) only when `scope == "turn" && status == "complete"`, preserving zero double-counting for legacy `conversation` receipts.
- **Milestone-nested DSH Workbench v2, unified `<TriageCard>`, flowing active borders & permanent static CSS guard (`plugins/dsh/src/client/`)**:
  - Organize Main Stream Stage 2 and the TopBar node switcher hierarchically by milestone (`M-01 已关闭 → M-02 进行中 → M-03 待开始`) with a pinned `⚡ 当前运行中` quick-jump group, per-round & schema-retry step labels (`第 N 轮` / `校验重试` / `审查通过` / `需修订`), localized status pills, neutral completed borders, and animated `.runningFlowCard` borders (with `prefers-reduced-motion` fallback).
  - Unify Packet and Milestone Triage cards onto `<TriageCard>` using defined `.decisionCard` styles (header → body → deduplicated reasons → optional note input → action buttons below), wire dynamic retry & `取消中断规划请求` controls to Go's `retry-target` projection, include `'milestone'` in `remote.ts` `ACT_ACTIONS` with actionable `installation.json` HTTP 404 guidance, and enforce zero undefined `styles.*` references permanently via `plugins/dsh/test/styles-integrity.test.js`.
- **Contract schema & read-only plan-review hygiene (`templates/task-packet.schema.json`, `internal/prompts/planning.go`)**:
  - Raise `feedback-command.purpose.maxLength` from `160` to `320` characters and explicitly instruct read-only plan reviewers to batch inspection without running write-requiring build tools (`vite`/`npm run build`) or heredoc syntax traps.

## 0.42.0 — 2026-11-27 (Orchestration Convergence, First-Class Milestone Triage, Worktree Lifecycle & Context/Prompt/Memory/UI Polish)

- **Review convergence guardrails & bounded +1 grace (`internal/machine/units.go`, `internal/machine/steps_verdict.go`)**: ordinary code-review returns (`REVIEW_RETURNED`) never auto-route to a full-milestone Plan Loop rewrite (reserving automatic Plan Loop revision for `verification-gap` and persistent L1 failures); when a converging review (`review.Converging == true`) has at most 2 open findings at the base attempt limit, grant at most one bounded `+1` `convergence-grace` attempt before routing straight to human `inbox`.
- **Protect frozen `spec.md` in `patch` mode (`internal/prompts/planning.go`)**: explicitly instruct `mode: "patch"` planners to keep unchanged `spec.md` in `keep` rather than rewriting from memory, and auto-preserve existing `spec.md` in `DecodePlanOutput` unless re-emitted or explicitly listed in `remove`.
- **First-class human Milestone Triage protocol (`internal/machine/milestone_triage.go`, `internal/cli/console_milestone.go`, `internal/cli/milestone.go`, `plugins/dsh/src/milestone-control.js`)**: add human-only `control milestone` and interactive `flywheel milestone <taskDir> --id <M-01> (--retry|--accept) --reason <text> [--guidance <text>]` (`FLYWHEEL_MILESTONE_USER_ACTION` host proof or TTY confirmation, strictly blocked from LLM tools):
  - `retry`: persists authoritative `human-guidance` on the milestone (injected into the next Judge prompt) and re-arms the task as `paused` for gate/Judge re-verification.
  - `accept`: strictly gated on every milestone packet being `completed` and deterministic L2/L3 `ms.gate` passing on the exact current repository `HEAD` candidate fingerprint; records candidate-bound `human-signoff`, closes the milestone, writes a deterministic delivery line to `project-context.md`, and completes or pauses the task.
  - Compact console projections (`internal/machine/projection.go`) preserve milestone `gate` pass/identity, failing `prepare`/`L2`/`L3` command output tails, and Judge verdict/score/reasons.
- **Generic worktree dependency lifecycle (`internal/config/config.go`, `internal/machine/steps_plan.go`, `internal/prompts/planning.go`)**: add optional `verify.prepare-cmd` executed in the main checkout before `beforeIdentity` when milestone L2/L3 commands exist (recording `levels.prepare` on failure) and document self-contained L2/L3 worktree discipline in planning prompts.
- **Worktree verified-incremental ledger fallback (`internal/machine/session_context.go`)**: allow read-only task-ledger references under `docs/<slug>/` to safely fall back to `WorkspaceCwd` when computing `execute` session context hashes in worktree mode while strictly reading business source files only from the unit's worktree.
- **Prompt engineering, memory journal & watchdog defaults (`internal/prompts/prompts.go`, `internal/prompts/planning.go`, `internal/config/config.go`)**:
  - Enforce external global memory isolation (`~/.codex/memories`, `~/.claude`, etc.) across Review, Judge, and Plan-Review; forbid synthetic adversarial fuzzing against passed auxiliary scaffolding scripts; upgrade `BuildJudgePrompt` to a 3-layer contract with `project-context.md`, `HumanGuidance`, `Closed-World DoD`, `advisory`, and milestone-level scope; sharpen Plan abstraction discipline and Execute `check:changed` iteration discipline.
  - Raise `MaxProjectContextBytes` from `4_096` to `12_288`, inject `project-context.md` into Review and Judge Layer 2, and deterministically append idempotent `## Delivered Milestones` entries from Go on milestone close (both Judge pass and human `milestone accept`).
  - Set default `watchdog.roles.execute.idle-timeout-ms = 600_000` (10 minutes) while keeping global `idle-timeout-ms = 300_000`.
- **DSH Workbench UX & release resilience (`plugins/dsh/src/trace-parser.js`, `ChatStreamView.tsx`, `ComposerTelemetryDock.tsx`, `flywheel.module.css`, `scripts/release-publish.js`)**:
  - Parse top-level and nested ACP `usage_update` frames cleanly into `contextUsage` without altering Go's non-double-counting Antigravity accounting invariant.
  - Restrict Stage 1 inline blocked banners to planning roles only; unify `inbox` packets, execution/review/judge `blocked` sessions (with 1-line summary + collapsible technical details), and Milestone gate/Judge triage cards (`重新验证` / conditional `直接通过里程碑` + optional note input) in the persistent bottom escalation center.
  - Default completed mid-execution `plan-revision-card` items to collapsed (`open={rev.running}`); highlight running packet cards (including `l1-passed` packets with an active review trace) with `.subAgentRowCardRunning`; fix sub-session telemetry dock 1-based live turn counting (`第 1 轮` / `Turn 1`, never `0 轮`).
  - Handle npm `409 Cannot publish over previously staged version` in `scripts/release-publish.js` by polling `waitForPackage` until visible and verifying SHA-512 integrity.

## 0.41.1 — 2026-11-26 (4-Layer Output-Limit Defense, Read-Only Self-Recovery & Concise Triage Card UX)

- **Task-dir `.ignore` & bounded read-only inspection discipline (`internal/ledger/ledger.go`, `internal/machine/live_trace.go`, `internal/prompts/prompts.go`)**: classify `.ignore` in both `LedgerFiles` and `CommitVolatileFiles`, automatically maintain an idempotent ripgrep/fd-compatible `.ignore` in `docs/<slug>/` excluding multi-MB volatile runtime logs/traces/receipts (while preserving user-authored `.ignore` files), and remind read-only reviewers to emit concise, bounded stdout during batch inspection.
- **Align Pro/native bridge `machineOutputBytes` to 16 MiB (`plugins/dsh/src/{codex-pro,claude-code-pro,antigravity}-bridge.js`)**: raise `LIMITS.machineOutputBytes` from `1 MiB` to `16 MiB` to match Go's `watchdog.MaxBuffer` while keeping `receiptFrameBytes = 8 MiB` and remaining safely below upstream's 32 MiB default.
- **Verified read-only `output-limit` self-recovery (`internal/drivers/codex_pro.go`, `internal/machine/sessions.go`)**: when an attested `read-only` Codex Pro invocation fails strictly from adapter `output-limit` truncation with `cleanup.confirmed == true`, preserve the real diagnostic, mark `dispatch = "dispatched"` / `outcome = "failed"` / `ErrorCode = TRANSPORT`, and require unchanged `candidate` and `guard` in `applySessionFacts` so the damaged thread is retired and retried cleanly with a fresh session instead of deadlocking in `blocked` (write-capable roles or any workspace/guard mutation remain strictly `blocked`).
- **Quiet unconfigured defect-injection skips (`internal/machine/units.go`)**: record `missing-config` evidence and log a diagnostic when `defect-injection.patch`/`test-cmd` are not configured instead of appending noise to human `state.inbox`.
- **Concise Human Triage Card copy & buttons-first layout (`plugins/dsh/src/client/views/ChatStreamView.tsx`, `docs/{en,zh-CN}/session-recovery.md`)**: simplify badge copy (`测试已通过` / `Tests Passed`), place concise action buttons (`重新执行` / `修改要求` / `直接通过`, English `Retry` / `Revise Spec` / `Accept`) with hover explanations above a single-line optional note input.

## 0.41.0 — 2026-11-26 (First-Class Inbox Human Triage, Universal Closed-World Review, True Context Occupancy & Degraded Host Diagnostics)

- **First-class human `inbox` triage protocol (`internal/machine/packet_triage.go`, `internal/cli/console_packet.go`, `internal/cli/packet.go`, `plugins/dsh/src/packet-control.js`)**: add verified human-only `control packet` and interactive `flywheel packet <taskDir> --id <id> (--retry|--replan|--accept) --reason <text> [--guidance <text>]` actions (`FLYWHEEL_PACKET_USER_ACTION` host proof or TTY confirmation, strictly blocked from LLM tools):
  - `retry`: persists authoritative `human-guidance` on the packet (injected into Layer 3 of both Execute and Review and included in `session_context.go` identity), resets `failed-attempts` and spin signature, writes a `human-triage` boundary resetting `reviewReturnCount`, and re-arms the packet as `pending`.
  - `replan`: authorizes a single-packet Plan Loop revision bypassing the automatic `PlanRevisions < 1` cap, persists contracts, invalidates stale evidence, and re-arms `pending`.
  - `accept`: gated strictly on `currentL1Evidence(packet)` passing on the exact current candidate, records candidate-bound `human-signoff` in `state.json`, and commits/merges the unit cleanly (rolling back safely to `inbox` on merge/commit failure).
- **Universal closed-world review & planning convergence (`internal/prompts/planning.go`, `internal/prompts/prompts.go`, `internal/machine/steps_verdict.go`)**: add domain-agnostic software engineering principles (`Closed-World DoD`, `Test Proportionality`, `Round-2+ Delta Scope Freeze`) to planning and review prompts without project-specific hardcoding, and recognize closure of prior blockers in `steps_verdict.go` when transitioning from unstructured review rounds.
- **Persistent bottom-of-stream Human Triage Card (`ChatStreamView.tsx`, `NodeInspector.tsx`, `internal/machine/projection.go`)**: preserve structured `review.findings`, `reasons`, and `advisory` in compact console projections for `inbox` packets; render a persistent `main-escalation-summary` card at the bottom of the main chat stream whenever a task is paused/escalated with structured findings, optional guidance input, all three triage actions (`带指导重试`, `发起单包契约修订`, conditional `L1 已绿 · 人工签核放行`), and inline error display on rejection; align `NodeInspector` `session.abandon` error reporting.
- **True single-turn context occupancy, popover wrap fix & removal of false 280K cumulative rebuild (`internal/machine/session_quality.go`, `plugins/dsh/src/trace-parser.js`, `ComposerTelemetryDock.tsx`, `flywheel.module.css`)**: remove the implicit `280,000`-token rebuild on cumulative multi-step billed input (retaining explicit `max-run-input-tokens > 0` enforcement); parse true single-turn `contextUsage` and last-turn cache hit rates from Codex native rollout `token_count.info.last_token_usage` / `model_context_window` and Claude native `message.usage` (automatically reflecting provider-side compaction drops); display truthful single-turn `%` (or `—` when unavailable) and last-turn cache hit in `ComposerTelemetryDock`; and restrict `white-space: nowrap` strictly to `.telemetryMono` so prose rows wrap inside the 420px popover.
- **Degraded DSH host diagnostics & release-script polish (`plugins/dsh/src/index.js`, `scripts/release-publish.js`)**: catch `resolveFlywheelBinary` errors during Cordis `apply()` so `ConsoleReadService` still mounts and returns an actionable `npx -y @ckanner/flywheel@latest install` diagnostic error instead of a bare HTTP 404; retain both head (1,000 chars) and tail (3,000 chars) in `release-publish.js` failure logs and raise `VISIBILITY_TIMEOUT_MS` to 360s for npm CDN propagation.

## 0.40.2 — 2026-11-26 (Allow Human Abandonment of Blocked Execution/Review Sessions & Surface Errors in UI)

- **Support `session.abandon` for all managed session roles (`internal/machine/session_abandon.go`)**: extend explicit human-verified unknown-invocation abandonment (retaining all existing human-proof, `blocked`, `accounted`, `cleanup-confirmed`, unknown dispatch/outcome, and audit-trail invariants, plus clearing any incremental context checkpoint) from planning-only roles to `execute`, `review`, `judge`, and `judge-panel` so a truncated/crashed worker during execution or review no longer deadlocks a task permanently.
- **Surface `session.abandon` rejections in `ChatStreamView`**: check `res?.sessionControl?.applied` before auto-starting the task and display any backend rejection message inline inside the blocked-session recovery card.

## 0.40.1 — 2026-11-26 (Raise macOS CI Go Test Package Deadline to 25m)

- Raises `FLYWHEEL_TEST_TIMEOUT` from `15m` to `25m` in `Makefile` and extends the CI/publish verification job timeout to `55m` so the 800+ real-Git scenarios in `internal/machine` complete cleanly on GitHub-hosted `macos-latest` runners without cutting off at 99.3% (`v0.40.0` passed `ubuntu-latest` verification including `-race` and 36 paired scenarios, hit the 15m deadline on `macos-latest`, and was never published to npm).

## 0.40.0 — 2026-11-26 (DSH-Native Chat Stream, 3-Layer Context Engineering & Telemetry Workbench)

- **DSH-native Chat Stream & New-Task Chat (`ChatStreamView`)**: redesign the Flywheel Workbench into a clean DeepSeek Harness–style chat stream. Empty or new tasks open on a centered welcome screen with intent cards (`Auto` / `Quick` / `Investigate`) and a floating bottom composer (editable workspace directory, mode toggle, repo image picker, and routing settings link) so sending the first message creates and starts the task immediately. Active tasks display the user's requirement bubble on the right and left-aligned orchestrator stage blocks (Planning with clickable sub-agent trace cards, inline blocked diagnostics, and inline human approval; Investigation; Wave parallel execution packet cards; and Delivery summary), with a main composer supporting design feedback, investigation follow-ups, and `@packetId` directed messaging.
- **DSH Agent-Team Breadcrumb Switcher & Live Provider Sub-Session (`SubSessionView`)**: clicking any stage or packet card drills directly into that node's live Provider chat stream; the minimal 50px top-left header switches to `← 主流程 / [● 节点 ▾]` to jump between the Main Stream and any node. Sub-sessions render right-aligned orchestrator/user bubbles and left-aligned borderless model turns (collapsible `思考过程`, compact expandable tool calls, Markdown replies, and failure diagnostics) with direct **Interrupt & Take Over** (`stop` → `session.claim` → `session.send`) and a green takeover bar with **Hand Back to Engine** (`session.return`).
- **Event-Driven Real-Time Live Streaming (`fs.watch` `waitSinceBytes`)**: add incremental growth watching on `.traces/live-*.jsonl` in `plugins/dsh/src/console-read.js` and `FlywheelStore.pumpLiveTraceStream` so in-flight sub-session thinking, tool calls, and text stream in near real time (~60ms) without breaking DSH RPC compatibility.
- **Provider Native Session Popover & One-Click Warp Resume**: persist `sessionTitle` in Go live trace `start` frames (`internal/machine/live_trace.go`) and expose `sessionTitle` + `byteSize` in `trace-parser.js`; add a top-right Provider Session capsule (`SessionPopover`) and lightweight session top strip showing Session Name, copyable Session ID, `cwd`, CLI resume command, **Open in Warp ↗** (auto-detecting `/Applications/Warp.app` on macOS via ephemeral `0o600` launch YAML + `warp://launch/...` with fallback to `Terminal.app`), and **Open in DSH ↗** for native `dsh` sessions.
- **On-Demand Full-Canvas Workspace Overlays & Design Studio UX**: replace partial slide-over drawers with full-canvas workspace overlays (`← 主流程` / `✕`); add single-pane full-width reading expansion in Side-by-Side dual-draft comparison, collapsible independent review sidebar, readable reviewer badges instead of raw 64-char SHA-256 hashes, `streamdown`-rendered raw drafts with Markdown source toggle, and interactive expandable review finding cards.
- **Stage 0 Requirements Clarification & Objective Quality Gates (`planning.clarify` / `brief.clarify-mode`)**: add configurable `off` / `auto` (JEV-assisted skip-or-clarify) / `always` Stage 0 flow surfacing 2–4 targeted questions and translating subjective goals into mechanically verifiable quality gates (e.g., 100% unit test coverage) locked into `state.planning.clarification`.
- **Stage 1.5 Independent UI/UX Interactive Prototype (`planning.ui-prototype` / `brief.ui-prototype-mode`)**: add conditional pre-implementation UI/UX stage for frontend tasks generating self-contained HTML/CSS/SVG prototypes (`ui-prototypes/ui-prototype-NNNNNN.html`) with Design Tokens, independent UX review, inline sandboxed `iframe` preview, visual feedback revisions, and human approval before execution planning.
- **Planning Convergence Rubric, Chronological Round Timeline & Native Transcript Enrichment**: codify the 5 convergence principles in synthesis/review prompts with non-convergence diagnostics; replace flat planning grids with auto-collapsing chronological Round Timelines with timestamps/durations; group thinking and tool calls into native-grade auto-collapsing Thought & Tool Chains enriched from native Claude Code / Codex / Antigravity session transcripts; eliminate truncated-tail JSON duplication and hide raw contract JSON from normal chat; humanize interrupted session recovery banners; and add local-first Git delivery checklists when no GitHub `origin` remote is configured.
- **Execution Review Monotone Convergence, Inbox Routing & Planner Contract Hygiene**: add structured `findings` (`id`/`severity`/`target`/`evidence`/`fix`/`status`/`resolution`) and prior-round open findings closure to Execution Review (`internal/prompts`, `internal/machine/steps_verdict.go`, `internal/machine/units.go`), allowing strictly converging reviews to finish past `max-review-rounds` while routing stagnating `REVIEW_RETURNED` loops straight to human `inbox` (reserving automatic Plan Loop revision for `verification-gap`); enforce Planner contract hygiene (forbidding orchestrator `state.json`/ledger receipts in acceptance and >10-line inline YAML L1 scripts); exclude sibling Flywheel task ledgers during unit delivery and candidate snapshotting; and auto-retire oversized `codex-pro` `thread-resume` slots (`not-dispatched` `Truncated`/`CONTEXT_WINDOW_EXCEEDED`) for clean rebuild.
- **DSH Workbench Timeline Clarity, Smart Auto-Scroll & Streaming Plan Unwrapper**: add `useSmartAutoScroll` with floating `↓ 跳到最新` button across Main Stream and Sub-Sessions; align the node switcher dropdown 1:1 chronologically across all stages and rounds; preserve full non-truncated prompts (256 KB), encrypted reasoning markers (`encrypted_content`/`redacted_thinking`), and `HH:MM:SS` step timestamps; unwrap streaming or mildly malformed `{"files": {...}}` plan JSON incrementally into formatted YAML + Markdown; embed clickable `执行 #N → 审查 #N` micro-timelines inside Stage 3 Wave packet cards; and place mid-execution plan revisions chronologically below Stage 3 waves with trigger context.
- **Bundled `@ckanner/dsh-subagent-antigravity@0.3.1` & Repo-Root Resume Target**: upgrade bundled Antigravity subagent to `0.3.1` for graceful shutdown without SIGKILLs, and target stable repo root (`workspaceCwd`) rather than ephemeral worktrees for non-DSH native CLI resume commands.
- **3-Layer Context Engineering, Canonical Planning Session Reuse & Escape-Free Multi-File Plans**: reorder Execute, Review, Frontend UX, Planning, Synthesis, and Prototype prompts into strict 3-layer cache-friendly prefixes with pointer-first budgeting (>8 KB designs, >24 KB contracts/diffs, >16 KB raw feedback) and derived `project-context.md` stable project memory; switch planning session scopes from per-request IDs to canonical scopes (`planning:design`, `planning:milestone:<id>`, `planning:packet:<id>`) with verified Layer-3 incremental delta resume, a default `280,000`-token auto-rebuild guardrail, and `prompt-bytes`/`promptBytes` telemetry; introduce the escape-free `<<<FLYWHEEL_PLAN_META>>>` / `<<<FLYWHEEL_FILE path="...">>>` multi-file plan protocol (with `patch`/`keep`/`remove` merging and legacy JSON fallback) plus standalone protected acceptance oracles (`oracles/verify-*.mjs|.sh`) with mechanical `node --check`/`sh -n` syntax pre-checks in `templates/planning.schema.json` and `internal/machine/planning_activation.go`.
- **DSH Workbench Space Model Grammar, 3-Pill Telemetry Dock, `@` Mention Popover & Visual Polish**: preserve `agy models` display names in `model-catalog.js` and format all model badges as `<Model Display Name> <Effort Display Name>` separated by a space with raw ID tooltips; add DSH-style 3-Pill bottom `<ComposerTelemetryDock />` with 14px SVG context rings and upward hover/click popovers for both Main Stream (whole-task per-provider cache breakdown) and Sub-Sessions (per-node model/effort/turns, cache hit %, and ACP `usage_update` context occupancy); upgrade Main Stream `@` mention into an upward fuzzy-search popover covering packets and active sessions with keyboard navigation and atomic pill deletion on single `Backspace`; and polish workbench hierarchy with grouped node switchers, left vertical stage rails, 16px floating composer focus rings, and hairline thought chains.

## 0.39.9 — 2026-11-24 (Fix Dual-Draft Subscription + Claude Peer Resolution + Planning Studio UI)

- **Fix Dual-Draft missing `subscription-only` policy & add live traces**: populate `Subscription`, `WorkspaceCwd`, and `SessionTitle` in `planningCallArgs` (`internal/machine/dual_draft.go`), and wire race-free `.traces/live-*.jsonl` streaming for both parallel blind drafts so Antigravity subscription execution succeeds and live drafting progress is visible in real time.
- **Resolve DSH profile `dsh-subagent-claude-code-pro@0.7.0` from host control boundary**: when `dsh-subagent-claude-code-pro@0.7.0` is installed alongside `@ckanner/flywheel` inside a DSH profile, `plugins/dsh/src/control.js` forwards its own sibling `claude-code-pro-worker.mjs` via `FLYWHEEL_CLAUDE_CODE_PRO_WORKER` unless explicitly overridden, so DSH Desktop tasks using `claude-code-pro` work seamlessly with a globally installed CLI launcher.
- **Align Design Studio & Workbench routing with real Go `state.planning` schema**: add `plugins/dsh/src/client/planning.ts` normalizing Go `phase`, `brief`, `requests[]`, `designs[]`, `current-design`, `reviews[]`, `approvals[]`, `reason`, and nested `design-candidates` `meta.json`; keep planning tasks on the **Design Studio** tab until approved and packets exist; synchronize live `running`, `status`, and `planning.phase` between the header badge and Task Switcher list (`规划中` / `规划阻塞` / `待你拍板` / `运行中`).
- **Modern Design Studio & Pre-Execution UX**: add expandable Task Brief card, 4-step Planning Stepper, Live Dual-Draft activity cards with trace previews from `trace-parser.js`, prominent Blocked Diagnostic Banner with one-click **Retry Planning** (`planning.plan`), **Requirements & Decisions** structured view, one-click **Quote in Feedback** on Astra review findings, tab status badges, and clear pre-execution guidance on the Execution Board.

## 0.39.8 — 2026-11-24 (Fix Create Task `planning prepare` Contract)

- **Fix Create Task failing with `planning requires a typed, version-bound planning command`**: construct a schema-complete `planning.brief` (`version: 1`, sanitized `id`, `goal`, `original-request`, `constraints`, `evidence`, `policy`, `mode`, `implementation-authorized`, and explicit `authorization` for Quick/delegated mode) in `FlywheelStore.createBuildTask`, removing the invalid top-level `planning.policy` and `brief.images` keys (carrying selected image paths via `brief.evidence` + `brief.constraints` instead).
- **Fix investigation continue key & modal UX**: use hyphenated `'read-paths'` in `continueInvestigation`, add a timestamp suffix to auto-generated task slugs to avoid same-day collisions, and display submission errors inline inside `CreateTaskModal`.

## 0.39.7 — 2026-11-24 (Per-Harness `xhigh` Thinking & Antigravity Slug Sync)

- **Add `xhigh` thinking option & per-harness effort filtering in Settings**: expose `xhigh` for Codex Pro, Claude Code Pro, and Antigravity Gemini 4 Neon/Hydrogen in `SettingsPage`, constrain Carbon/Argon to `low`/`medium`/`high`, lock Antigravity Orchestrator models to native fixed effort (`""`), and constrain Kimi to `low`/`high`/`max`.
- **Automatic Antigravity model-suffix ↔ thinking sync**: changing thinking level on `gemini-4-(hydrogen|neon|carbon|argon)-*` automatically keeps the model slug suffix aligned with Go's `ValidateAntigravityBinding` contract (and vice versa), and adds `gemini-4-neon-xhigh` / `gemini-4-hydrogen-xhigh` to the model suggestions.

## 0.39.6 — 2026-11-24 (JEV HTTP Independence + Gateway Alias + Switch Polish)

- **Allow independent HTTP JEV under `subscription-only`**: decouple `jev.backend = "http"` from the workflow-stage `subscription-only` lock so users can keep all Plan/Execute/Review stages strictly on subscriptions while routing bounded JEV decisions to their own System One HTTP endpoint (e.g. `https://merouter.play.one2x.ai/v1/systemone`).
- **Support gateway route alias `"jev"` alongside pinned `"jev-x.y.z"`**: update `templates/jev-config.schema.json`, `templates/preparation.schema.json`, `internal/decision`, and `SettingsPage` to accept `"jev"` as an HTTP request route alias while still enforcing a concrete `jev-x.y.z` version string in the server response and persisted receipt.
- **Fix Switch toggle visibility & unify Settings switches**: replace the undefined `--fw-accent-contrast` CSS token that caused enabled Switch knobs to disappear into solid black pills, add balanced off/on track colors (`#2563eb` active track + crisp `#ffffff` thumb), soften selected `allowed-data` chip borders, and upgrade the remaining raw checkboxes in `SettingsPage` (Dual-Draft, UX Audit, Dollar Budget) to the unified Switch component.

## 0.39.5 — 2026-11-23 (Single Settings Entry + Concurrency, Timeouts & Retry Controls)

- **Remove duplicate DSH global Settings entry**: unregister the redundant `settings.section` slot so DSH's global Settings sidebar stays clean; Flywheel configuration lives exclusively inside the Flywheel Workbench's inline **Settings** tab.
- **Concurrency, Watchdog Timeouts & Transport Retries UI**: add a dedicated **Concurrency, Timeouts & Transport Retries** card in `SettingsPage` covering `scheduler` (`mode`: `parallel`/`serial`, `max-parallel` 1–8, `dispatch`: `batch`/`ready-queue`, `prewarm`), `worktree.enabled`, `watchdog` timeouts in human-friendly seconds with live minute/hour hints (`idle-timeout-ms`, planning-role `roles.*.idle-timeout-ms`, `wall-timeout-ms`, `kill-grace-ms`), and collapsible `retry` backoff controls (`max-transport-retries`, `base-delay-ms`, `max-delay-ms`, `jitter`) with Go-aligned pre-save validation.

## 0.39.4 — 2026-11-23 (JEV Settings Controls)

- **JEV Bounded Decisions UI card in Settings**: restore dedicated visual controls for `jev` directly in `SettingsPage` (both inline in the Workbench **Settings** tab and DSH `settings.section`), including the single `jev.enabled` toggle switch, separate effective-runtime status bar (`effectiveConfig.jev` + `effectiveConfig.jevBinding` + scope), mutually exclusive `subscription` / `http` backend switching (strictly clearing incompatible schema fields), eligible tool-free Antigravity profile picker with resolved model/effort preview, `max-calls` / `timeout-ms` / `min-applicability` / `min-choice` inputs, 5-category `allowed-data` chips, and pre-save schema & `subscription-only` validation.
- **Settings scope switch deduplication**: load configuration once on initial mount in `SettingsPage` instead of re-fetching on every `configScope` transition so switching between Global and Project scopes does not issue a duplicate concurrent `config-edit` fetch that can overwrite in-flight edits; pass selected `taskDir` to `config` inspection so the effective JEV bar reflects task-level overrides accurately.

## 0.39.3 — 2026-11-23 (Live Traces & Provider Session Resume)

- **Real-time invocation trace streaming**: Go engine appends bounded live NDJSON frames (`start` / `event` / `end` with thinking, tool events, stdout/stderr tails, exit code, and native session ID) into the commit-volatile `<taskDir>/.traces/live-<invocationId>.jsonl` zone while invocations are running, preserving every failed attempt without expanding the bounded per-scope `.sessions/` checkpoint slot.
- **Live Traces Viewer & Node Inspector Output tab**: add a dedicated **Live Traces** (`运行记录`) tab and a **Model Output** (`模型输出`) tab inside `NodeInspector` that stream in-flight thinking, tool calls, tool results, Markdown replies, and highlighted failure diagnostics across all 5 provider wire formats (`antigravity` ACP, `claude-code-pro`, `codex-pro`, `kimi`, and `dsh`), with `All` / `Running` / `Failed` filters and raw-event inspection.
- **Provider Native Session Jump & Resume**: surface each invocation's underlying provider session ID with one-click native DSH session jump (`uiWorkspace.openSession`) for `dsh` invocations, and verified shell-quoted CLI resume commands (`claude --resume`, `codex resume`, `kimi --session` / `kimi vis`, `agy --conversation`) with one-click copy and safe macOS Terminal launch (`open-terminal` RPC).

## 0.39.2 — 2026-11-23 (Flywheel Next UI Polish & Editable Settings)

- **Native DSH Light/Dark Theme**: replace hardcoded dark CSS fallbacks and neon accents across all Flywheel views, Settings, and DAG SVG markers with native DSH `--dsw-alias-*` semantic tokens (`color-mix` derived tints, crisp borders, and restrained surfaces that match DSH Desktop light and dark modes automatically).
- **Single-Column Full-Bleed Workbench & Task Switcher Popover**: remove the redundant 240px left task sidebar that overlapped DSH's own navigation rail; move task switching into a searchable top-header popover that normalizes nested Go `runs` (`summary.slug`, `summary.status`), deduplicates repeated runs by `taskDir` with run count, and hides `/tmp` / `/private/tmp` demo records by default (with an opt-in toggle).
- **Direct Inline Settings & Editable Model/Session Matrix**: add a dedicated **Settings** tab directly inside the Workbench (alongside `settings.section`), upgrade the role table into an interactive per-stage / per-route / dual-draft editor supporting Profile selection, Harness/Provider, Model (with live `models` catalog refresh), Thinking level, one-click Reset to Defaults, and explicit **Session Reuse (`scoped` / `fresh`)** controls synchronized with `execution-policy` bindings; display active session reuse metadata in `NodeInspector`.

## 0.39.1 — 2026-11-23 (Flywheel Next)

Fixes lockfile integrity for the bundled settings-only `@ckanner/dsh-subagent-antigravity@0.3.0` tarball (`v0.39.0` failed CI pre-publish lockfile check and was never published to npm).

## 0.39.0 — 2026-11-23 (Flywheel Next)

This entry records the Flywheel Next release prepared for `v0.39.0`.

- **Antigravity ACP default & native image support**: bundle
  `@ckanner/dsh-subagent-antigravity@0.3.0` (`transport: "acp"` default, native
  image input redacted into manifest metadata on invoke/recover, isolated
  `evidence-only` temp dir, and graceful stdin EOF shutdown). Allow `antigravity`
  alongside `claude-code-pro` in `templates/state.schema.json` and Go driver
  image admission.
- **4-subscription default matrix & Kimi native tools**: update default config
  and profile templates (`neon`, `hydrogen-local`, `orchestrator-neon`,
  `hydrogen-summary`), lock read-only review/judge/investigate/UX bindings to
  `read-only`, unlock Kimi native subscription tools (`WebSearch`, `FetchURL`,
  `Agent`, `AgentSwarm`), and emit a bounded redacted stderr tail on unexpected
  Codex subscription proxy exits.
- **Run Guardrails & default-off dollar budget**: set default `budget.enforce`
  to `"off"` and enforce lightweight deterministic run guardrails
  (`max-packet-attempts: 3`, `max-review-rounds: 2`, `max-task-calls: 60`) with
  persistent `budget.totals.calls`.
- **Full Dual-Draft Design & Synthesis**: add `planning.dual-draft` blind
  parallel drafting (`Gemini 4 Carbon` + `Claude Opus 5.5`), immutable ledger
  persistence under `design-candidates/rev-NNNNNN-{primary.md,secondary.md,meta.json}`,
  and single-document synthesis with a provenance table before independent
  read-only review and single human approval (skipped on `Quick`/`compact`).
- **Default Frontend UX & Microcopy Audit**: run read-only `Gemini 4 Neon` UX
  and microcopy review (`frontend-ux-review`) after L1 on `frontend` route
  packets, persisting `reports/<id>.ux-review.json` with at most one Claude
  refinement pass before independent Codex review.
- **Tiered Review, Investigation Shorthand & Delivery Endpoint**: split review
  verdicts into `blocking` vs `advisory` with a 2-round return cap and mandatory
  regression/guard tests on `REVIEW_RETURNED` retries; accept one-sentence `goal`
  shorthand on `control investigate start`; add configurable `delivery.endpoint`
  (`local` | `draft-pr` | `pr-review` | `auto-merge`) with `--draft` support.
- **Zero-debt DSH UI Plugin v2**: delete legacy `conversation.view`, 9 legacy
  UI files, `:has([data-composer-seat])`, and `/flywheel {...}` chat tunneling.
  Upgrade `flywheelConsole` to Direct Typert Remote (`query`, `act`,
  `listRepoImages`) with human-only host proof while keeping LLM tools blocked
  from `planning.approve` and `session.abandon`. Rebuild in TypeScript + TSX +
  esbuild + lightningcss across 4 native DSH slots (`main` + `sidebar.panellist`,
  `sidebar.right.pane.tab`, `conversation.chat.commandview`, `settings.section`)
  with Wave Swimlanes, full interactive DAG Canvas (no 6-node pagination),
  Dual-Design Studio, 4-tab Node Inspector, 30s Create Task Modal, Investigation
  Board, Delivery Track, and 3-tier Settings.

## 0.38.1 — 2026-11-22

- Accept Antigravity evidence-only results with a nonempty CLI tool catalog when
  the pinned adapter proves the exact managed agent, invocation, workspace and
  confirmed cleanup. Keep actual tool/subagent activity and missing or conflicting
  proof rejected. Apply the same checks to read-only recovery so subscription JEV
  decisions and investigation reports can consume legitimate completed results.
- Keep a verified successful Antigravity receipt's raw stdout out of legacy text
  error matching. Subscription metadata such as `extraBilling:"unknown"` and
  quoted evidence no longer turn an accepted analysis into QUOTA or hide an
  invalid review verdict's EMPTY_RESPONSE. Physical failures, typed errors and
  stderr checks retain their existing behavior.
- Add real adapter/worker regression coverage for nonempty catalogs and malformed
  agent identities, without making model calls or widening evidence permissions.
- Include Antigravity provenance and a dated companion registry verification in
  both package file lists; verify their presence in actual packed and installed
  artifacts. Preserve the original source-build metadata.
- Correct current release descriptions, notice links and bilingual Antigravity
  guidance, including catalog versus allowlist semantics and unknown Swarm member
  observations.

## 0.38.0 — Subscription CLI workflows

Publication follow-up (2026-11-22): the official npm registry reports this version
published at `2026-11-22T07:47:48.081Z`. This later registry observation does not
change the scope of the original candidate-validation notes below or establish
which version is installed in a user's environment. Verify with
`npm view @ckanner/flywheel time --json --registry=https://registry.npmjs.org`.

- Complete existing-packet image input editing through inspected original bytes,
  frozen references and independent plan review; retain explicit removal and
  unknown-result recovery. Add task creation while keeping an existing task open.
- Link decision cards to exact subsequent invocations and retain their confirmed
  outcomes. Distinguish live accepted lifecycle evidence from terminal engine
  dispatch receipts without changing replay authority or inventing old history.

- Add explicit read-only native model catalogs for Antigravity, Codex Pro and
  Claude Code Pro, with provider-bound responses, manual exact model IDs, bounded
  cleanup and no inference or account-entitlement claims. Unsupported catalog
  transports remain explicit instead of returning an invented static list.
- Complete structured execution candidate, per-route quality order and channel
  fallback editing. Shared references and permissions require explicit changes.
- Show per-packet eligibility using the execution engine's input checks and exact
  current contract/configuration evidence. Add a version-bound collaboration
  editor that saves an immutable plan revision and starts independent review only.
- Prepare a new package version because npm 0.37.3 already identifies previously
  published bytes; candidate validation does not establish registry publication.

- Retain a bounded frozen snapshot of the next execution binding after model
  switches and display its requested Antigravity native/subagents/Swarm mode.
  Preserve legacy decision recovery hashes and unknown historical metadata.
- Keep malformed native-profile JSON drafts editable without crashing the model
  form. Show a missing native observation only after a successful matching query,
  preserving pending and failed reads as separate states.
- Resolve effective route initial bindings consistently across diagnostics and run
  snapshots; distinguish initial, selected-next and actual invocation facts. Keep
  fixed Orchestrator effort empty and preserve unknown legacy history.
- Reject Antigravity Swarm for non-Execute roles. Add common candidate/native
  controls without rewriting shared authority; show JEV's resolved subscription
  binding and the task's effective configuration source after settings saves.
- Freeze display bindings for JEV decisions, explain suggestions and adoption,
  and link reviewed collaboration scopes to invocation-matched native observations.
- Add desktop goal intake with Auto/review-first defaults and explicit delegation,
  bounded report-only investigation, and repository image inspection/PNG previews.
  New task directories are created by Go; images remain unreviewed brief evidence
  until packet approval and do not imply Antigravity headless image transport.

- Add the independent Antigravity DSH plugin and bundled Flywheel machine worker,
  using the official `agy` CLI without ACP. Preserve durable invocation receipts,
  owned history, cancellation, explicit model/effort and evidence-only admission.
- Adopt a single Gemini/Claude/Codex/Kimi subscription default table, with seven
  execution routes, explicit system/compact planning bindings and native Kimi
  agent access. Strict reachability and native preflight reject API/credits routes;
  missing billing evidence stays unknown. Pin the reviewed Claude 0.7.0 candidate.
- Carry frozen packet image inputs through Execute and the official Claude SDK.
  Validate actual image bytes and bounded repository paths, retain input digests
  in durable receipts, and reconcile recovery without replaying or replacing images.
- Implement compact design plus one packet with one independent joint review.
  Keep Quick/Full depth separate from review-first/delegated authority and retain
  exact-version approval. Complex preparation can upgrade without resetting budgets.
- Add managed Neon investigation analysis and explicit new-evidence rounds in the
  same task, with immutable history, exact revision checks, original scope and
  cumulative accounting. Unknown dispatch or cleanup blocks continuation.
- Route optional JEV through a frozen evidence-only subscription profile; keep its
  single switch off by default and retain explicit legacy HTTP compatibility.
- Extend the Antigravity companion to 0.2.0 with the three fixed-effort
  Orchestrator models, explicit subagents and controlled official CLI Swarm.
  Record actual child observations separately from requested collaboration,
  enforce the observed-member threshold, and reject truncated or unobserved
  explicit collaboration. Preserve unknown remote-child lifecycle and usage.
  Classify collaboration-policy failures and native cutoffs as non-retryable
  requests without changing invocation outcome or cleanup evidence.
- Add reviewed, disjoint packet collaboration scopes and require Full without
  images before Flywheel admits Swarm. Planning gathers Antigravity subagents
  in the foreground; native verification does not replace independent Review.
- Supply complete execution candidates for all seven subscription routes while
  preserving initial models and default-off JEV. When enabled, the same JEV
  switch may choose once before first Execute and after confirmed failure,
  sharing durable decision/switch budgets and refusing unsafe replay. Initial
  snapshots use version 3; existing investigation/failure identities remain valid.
- Add preview/CAS/backup migration `subscription-cli`, preserving existing user
  permissions, budgets, verification and scheduling. Freeze the historical preset.
  Update the editor, embedded entry skills and paired guides with the same contracts.
- This source change does not publish npm packages, migrate user settings, prove
  real-account inference or claim an optimal model allocation.

## 0.37.3 — DSH 0.3 compatibility window

- Accept DSH 0.2.1-rc.5 through 0.3 for the host engine and peers; capability
  admission remains fail-closed.
- Align the optional Claude Code Pro and LCU peers with the compatible 0.6.1 and
  0.5.1 releases.

## 0.37.2 — DSH 0.3 compatibility window

- Widen the DSH engine and peer ranges from the 0.2 series to
  `>=0.2.1-rc.5 <0.4.0-0` with explicit tested prerelease peer lines. Routine
  0.2/0.3 upgrades no longer require a manifest change; capability admission
  remains fail-closed and incompatible releases are fixed in code.
- Cover the 0.3 host decision in the compatibility regression test and update
  the paired user guides, protocol, and design contract.

## 0.37.1 — Full-page workbench

- Give the Session-scoped Flywheel workbench the complete conversation content
  area and hide the unrelated host composer while that view is mounted. The
  resident composer and its draft return when the user switches back to Chat.
- Stabilize the existing progress-limit fixture so its display-bound regression
  crosses the 1 MiB threshold deterministically on loaded macOS runners.

## 0.37.0 — Kimi 2.5.3 admission, native history and the Claude Agent SDK

- Integrate the reviewed Claude Code Pro 0.6.0 source candidate with official
  Agent SDK 0.3.326, keeping the configured local native executable, persistent
  named sessions, real root/child activity, durable receipts and owned process
  cleanup. Preserve independent Review/interactive Team and the machine v1
  contract. Exercise the actual SDK and its locked dependencies in installed
  package checks; document native runtime compatibility and API authentication.
- New Claude resource selections in the desktop editor use the explicit
  `claude-api` / `ANTHROPIC_API_KEY` preset. Existing channels, credential mappings
  and resource bindings are preserved.
- Accept the Kimi 2.5.3 registry/`/meta` server-id difference only when the
  registry host version and the authenticated server version match; preserve
  both ids for diagnostics and retain the strict check for unknown runtimes.
- Preserve deterministic Kimi print-session preparation failures as
  non-retryable compatibility/configuration errors instead of treating every
  preparation failure as a transport retry. No task prompt is dispatched.
- Initialize Kimi 2.5.3's freshly created, empty print histories through its
  supported profile API when creation ignores ownership/configuration fields;
  verify retained ownership and effective model/auto permissions/plan state
  before print dispatch. Native execution still requires its full public API.
- Keep rejected Kimi HTTP endpoints outside cleanup authority: terminate and
  reap the spawned process without sending shutdown or remote-control writes
  to an endpoint that did not pass admission. Reject malformed identity and
  response envelopes as deterministic protocol failures.
- Separate fresh conversation input from native history retention. Managed
  Codex and Claude fresh calls keep distinct named histories, while scoped
  reuse still requires matching policy and confirmed invocation evidence.
  Preserve observed DSH/Kimi fresh IDs without granting continuation.
- Retain independent named Pro histories for Intake/Garden advice and safe
  retries, without adding role-ledger reuse. Give supported DSH/Kimi advice
  calls readable metadata titles while preserving their existing protocols.
- Show native history IDs and client entry guidance from the current invocation
  only. Require a confirmed receipt digest before showing the latest response;
  recover display IDs for older fresh records without mutating their ledger.
  Distinguish native storage, list filtering and supported Desktop handoff.
- Pin the reviewed Claude Code Pro 0.5.3 source candidate, which rejects a
  forwarded native history opt-out before persistent task dispatch and preserves
  explicit ephemeral calls. This does not publish the companion or Flywheel.
- Pin Codex Pro 0.10.2, which carries configured durable-history intent and
  originator through the generic DSH Host provider. Each Host task stays fresh;
  standalone defaults, explicit ephemeral and dedicated review remain unchanged.

## 0.36.1 — Retained view state

- Retain the Workflow, History or Settings page, selected settings section and
  unsaved configuration draft when a live conversation view is hidden and reopened.
  Keep drafts with the renderer's actual view binding, so a replacement binding
  or plugin reload starts fresh even when the Session ID is reused.
- Preserve accepted scope changes and reloads while their reads are pending.
  Consume a configuration save confirmed while the view was hidden without
  reporting a false external conflict; retain real revision conflicts and
  unconfirmed-save protection.

## 0.36.0 — Session liveness, provider recovery and readable sessions

- Preserve real root and owned-child activity across DSH, Codex Pro and Claude
  Code Pro, independently of completed messages, native ledger deduplication and
  explicit native settings. Expose a metadata-only public activity contract and
  an optional DSH host service; no timer fabricates provider progress.
- Bound individual frames, retained results and display history instead of
  accumulating the entire raw progress stream. Keep the final receipt available
  after long healthy output, and preserve protocol/identity errors.
- Preserve TIMEOUT as the initiating cause when cleanup cancels a native child,
  retaining trusted cleanup and session evidence without inventing a model outcome.
  The legacy Codex exec transport uses wall-only, as Kimi print does.
- Name new DSH, Codex Pro, Claude Code Pro and Kimi sessions from the task and
  role, preserving names on resume. Kimi print prepares a named empty history
  through its public local API, with no prompt or extra model call and the same
  wall budget and original print policy. The first named print call adds one
  native startup/shutdown, including configured SessionStart/SessionEnd hooks;
  its business prompt is still dispatched once.
- Pin reviewed Codex Pro 0.10.1 and Claude Code Pro 0.5.2 candidate archives.
  Claude queries verify supported partial/child streaming CLI flags before task
  dispatch. Source/candidate verification does not publish either companion.
- Reject stale or foreign Codex child attribution, bound retained native/usage
  evidence, and keep Claude ambient watchers separate from current task runs.
  An incomplete child-ownership ledger cannot attest remote cleanup; local
  process cleanup remains independently recorded.
- Preserve Codex child turn and closure facts over delayed creation snapshots,
  including V2 started markers; genuine subsequent turns and queued follow-up
  work still require completion. Regress both event orders through the worker
  and Go driver using the exact bundled companion.
- Preserve parent-only Codex child terminal evidence through repeated creation
  snapshots before any child turn ID is known, without inventing turn or usage
  facts. Pin the repaired companion archive and exercise its public worker.
- Require confirmed Codex naming before a new persistent machine task is sent.
  A failed explicit or fallback title write preserves the known thread,
  not-dispatched status and physical cleanup in the durable failure receipt.
- Count Kimi native retained state instead of cumulative snapshot traffic, with
  the same bounded accounting for WebSocket updates and final HTTP reconciliation.
  Verify a new native history's requested title and ownership before dispatch.
- Require intact, correlated evidence for provider stop and cleanup facts.
  Valid worker observation errors can still preserve independently verified
  cleanup; derived cancellation never hides the original error or grants resume.

- Add per-role watchdog overrides. Planning roles default to a 900-second idle
  timeout while execute/review keep 300 seconds where output activity can be
  observed. Kimi print buffers output and omits thinking/child progress, so it
  uses its finite role wall deadline and cancellation without an idle timer.
  Native Kimi forwards actual item/step progress as metadata. Recheck current
  idle deadlines to reject stale queued timer callbacks. Process-group cleanup
  remains mandatory.
- Make the planning prompt capability-aware: when the harness has no observable
  native child lifecycle (plain Kimi print), background/async subagents are
  explicitly disallowed and investigation must stay in the foreground to collect
  results within the owned call. This prompt constraint is not a liveness proof.
- Add an explicit human-only retirement action for blocked planning invocations
  with unknown dispatch/outcome. It preserves the unknown facts and audit trail,
  applies no result, never resumes the old thread, cancels the associated
  planning request, and allows a later explicit Plan to create a new generation.
  The model tool cannot call it; the CLI requires a controlling terminal and the
  Flywheel view requires an exact user command. The proof is bound to the task
  directory, key, revision, reason and exact invocation; a matching planning
  request must still be pending/running and the audit records the invocation.
  Abandoned records count as settled in console reopen and investigation gates.
  Retire a precisely matching legacy Kimi resident Plan cache atomically and
  retain thread/unknown facts in the audit history across later generations.
  Validate the original DSH user command before binding its proof to a canonical
  task path; aliases remain usable without weakening cross-task protection.
- Return an explicit `session-control.applied/status/message/invocation` receipt
  for asynchronous session commands instead of leaving callers to infer success
  from the control envelope. Compute it from the command's before/after state so
  send, return, claim and release cannot report a stale success. Clarify that the
  workbench refresh only reconciles the plugin's unconfirmed control action.
  Reconcile also reports a real pending-handoff transition after pre-dispatch
  cancellation, even when the invocation receipt was already consumed.
  If the pre-command invocation is unavailable, preserve the observed after-state
  and report that the effect cannot be verified; do not mislabel an existing
  handoff or consumed receipt as success by the latest command.
- Add schema, engine, CLI and DSH plugin tests; update English and Chinese guides.
- Give defect-injection rollback its effective independent 1–10 second budget
  in both the cancellation context and command watchdog, preserving the
  10-second unspecified default. Keep timeout/cancellation and cleanup assertions
  while removing unrelated sub-second Git and shell-fork timing dependencies
  from the liveness regression fixtures.

## 0.35.0 — Reviewed planning

- Start New from a thin original brief, run bounded design and independent
  design review, and pause for approval of the exact version. Keep design
  approval separate from authorization to start implementation. Explicit Task
  delegation retains its original authority and is never labelled human approval.
- Make Plan perform real design or an explicit milestone/packet refinement.
  Independently review child plans within the approved root, retain cumulative
  review findings and round/usage accounting, and plan future milestones when
  they become actionable. Explicit planning never starts implementation.
- Reuse the current native provider adapters and profiles with independent
  design-plan, design-review and plan-review roles. Show inherited bindings and
  retain explicit permission and paid-channel fallback boundaries.
- Add versioned planning control, trusted user approval buttons, durable queued
  feedback, complete activation/recovery, and explicit legacy migration fences.
  Preserve existing task history, investigation provenance and implementation
  workspaces. Update the DSH views, button skills and both language editions of
  the operating guides. These are source changes, not a registry release claim.

## 0.34.6 — Compact configuration scope selection

- Remove the checkmark from the selected global/project scope and retain the
  filled accent selection state with accessible aria-pressed semantics.

## 0.34.5 — Explicit configuration scope

- Give the global/project configuration switch a filled selected scope, a
  checkmark and stronger foreground contrast. Keep `aria-pressed` as the
  accessible state and add a client regression test for the selected tab.

## 0.34.4 — Claude native child-agent effort

- Preserve explicit Claude native agent effort (`low`, `medium`, `high`, `xhigh`,
  `max`) through profile validation, the public machine API and CLI agent
  definitions, independently of the parent stage's effort. Keep omitted child
  effort absent and reject unsupported values before dispatch.
- Pin the optional Claude companion to the reviewed 0.5.1 source candidate,
  retaining exact worker, receipt and recovery identities. CI validates the
  candidate archive; publication remains dependent on the same bytes being
  released as Claude Code Pro 0.5.1. No default model, native profile or user
  setting is changed.

## 0.34.3 — Provider-neutral JEV settings

- Rename the endpoint field to JEV API URL and the model field to Model ID. Explain the System One endpoint and editable pinned-version default without changing validation, routing or existing credential-variable names.

## 0.34.2 — Conversation tasks and navigation styling

- Use compact rounded hover targets for workflow and inspector navigation, keep
  selected underlines separate, and bound segmented controls across mouse/touch layouts.
- Add conversation-scoped multi-task navigation with one entry per task, explicit
  recorded-status labels and read-only switching. Keep manual choices during
  catalog polling and lock switching during pending or uncertain operations.
- Allow exact-identity reads of confirmed preparation history in the owning
  conversation, even before a task has a registered run.

## 0.34.1 — Session workbench layout and editing

- Reorganize the DSH session workbench: validated task titles and separate task IDs,
  header paths, one status/action toolbar, a default task overview and compact
  single-stage results. Keep settings navigation together and size the view above
  the host composer.
- Edit stage model assignments in the settings page with one explicit save action;
  retain revision checks, unsaved-change protection and failed-save drafts.

## 0.34.0 — Native harness capabilities

- Align native companion fixtures and provenance with published Codex 0.10.0, Claude 0.5.0, LCU 0.5.0 and ChatGPT 0.1.20; verify the exact registry Claude tarball in CI and release jobs. Document separate desktop, worker and SDK dependency trees.

- Add versioned native profiles across loops, routes, model profiles, second
  opinions and allowed execution bindings, including workbench selection,
  frozen history identity, durable native receipts and import-only diagnostics.
- Run DSH PTC composition from the shared generator with actual behavior probes,
  native subagents/Team/Workflow and managed LCU. Serialize desktop ownership,
  retain epoch-safe handles and durable media, and prove journal/physical cleanup.
- Add an owned Kimi Server worker for Agent/Swarm/Tower. Use independent Tower
  Git candidates, preserve dirty/untracked/binary changes and transfer only after
  completion, cleanup and source/contract checks.
- Integrate Codex Pro 0.10.0 and Claude Code Pro 0.5.0 native controls, child events
  and truthful accounting. Add independent Review/interactive Team job commands;
  unknown cloud work, child usage and cleanup never become inferred success.
- Preserve role independence, explicit accounts/permissions and existing JEV
  controls. Keep one complete npm package, bundle generator 0.4.0 and record the
  reviewed companion source artifacts without claiming registry publication.
- Refresh the bundled generator to create a profile's first preset patch or a
  new output file, preserving existing settings and concurrent file creation.

## 0.33.1 — Strict desktop read codecs

- Fix task discovery and configuration reads rejected by the actual DSH Client
  Gateway. Supply strict schema factories for session identity, read requests and
  result envelopes; consume the dynamic namespace through an owned injected
  scope, use the host Agent registry's `agentId` wire field, and preserve session
  isolation, teardown and silent reads.
- Exercise the shipped Client descriptor through the real public Client and Host
  Gateway on both supported host fixtures instead of mocking Remote mounting.

## 0.33.0 — One complete npm distribution

- Consolidate the CLI, DSH host/client, workers, embedded skills and four native
  engines into one `@ckanner/flywheel` npm tarball. Resolve and verify bundled
  native files locally; do not download or borrow platform packages at runtime.
- Migrate the old desktop package through the official DSH CLI, verifying the
  replacement before removal and retaining explicit rollback/cancellation state.
  Keep user configuration, modified skills and task histories intact.
- Publish one immutable candidate through OIDC, test its registry installation,
  then promote its single latest tag. Historical split packages remain unchanged.

## 0.32.1 — DSH compatible-series upgrades

- Admit compatible DSH 0.2-series rc and patch upgrades from 0.2.1-rc.5, while
  keeping the 0.3 series (including prereleases) outside the compatibility boundary.
  Replace per-version host/SDK allowlists, retain permission and cleanup checks,
  and validate the locked 0.2.2-rc.3 host alongside the legacy host fixture.

## 0.32.0 — Session-scoped workbench and bounded runtime decisions

- Bound unused DSH prewarm cleanup receipts to 8 KiB of serialized UTF-8, including
  JSON escaping and the trailing newline. Truncate only oversized diagnostic text
  while preserving identity, dispatch and cleanup evidence and normal short errors.
- Synchronize prewarm expiry fixtures after prepare admission before testing safe
  cold fallback. Cover expiry before admission separately, retaining bounded
  cleanup and rejection of fallback without a trustworthy receipt.

- Use accessible switches for the JEV master setting, DSH Review preparation and
  automatic Worktree management. Keep dispatch as a policy selector with explicit
  eligibility, preserve unrelated settings, and discard only invalid hidden drafts
  when disabling a feature. Clarify JEV live-disable behavior in the Settings form.

- Add optional ready-queue dispatch for independent Full packets in automatically
  managed Worktrees. Refill bounded Execute/L1 lanes as they finish; keep Review,
  Plan, shared-candidate validation and Git integration behind quiescence barriers.
- Add optional DSH SDK initialization during serial packet verification. Send the
  real Review prompt only after normal admission, preserve scoped history, and
  bind unused-worker cleanup to durable receipts and a version 3 session ledger.
  Other harnesses retain their public startup paths. Defaults remain batch
  dispatch and no prewarming pending live benefit acceptance.
- Honor `--pause-before review` after successful parallel batches and ready
  queues. Preserve verified candidates for resume before any Review or Git
  integration, without dispatching their Execute work again.
- Recheck current activity deadlines and process completion before applying
  queued prewarm timeouts. Stale callbacks cannot cancel a recently active Review,
  overwrite a completed result, or turn failed preparation into a cold call.
- Keep ready-queue replacements from reconciling a still-running sibling's
  invocation. The coordinator retains live-call ownership, shared accounting and
  history checks; genuinely unfinished prior calls still require recovery.
- Preserve proven DSH initialization error codes when consuming a prepared
  runtime, so authentication and invalid-request failures keep their normal
  retry rules instead of becoming transport failures.
- Preserve lowercase and mixed-case JEV credential variable names when freezing
  investigation contracts. Keep the existing configuration length limit and
  compatibility with previously valid preparation records.
- Extend bounded investigation with explicitly authorized reproduction commands
  in private input copies and exact GET/HEAD requests. Record physical outcomes,
  output limits and cleanup without presenting host processes as OS sandboxes.
- Add real failure-action decisions under the same JEV master switch: bounded
  repair, approved feedback checks, replanning and existing allowed model/effort
  bindings. Preserve final gates, role isolation and unchanged provider defaults.
- Persist implementation decision intents, effects and usage across cancellation,
  recovery, investigation handoff and parallel workers without resetting budgets
  or replaying unknown actions. Document engineering results separately from
  deferred live model, performance and desktop acceptance.
- Unify JEV under one default-off `jev.enabled` setting shared by configuration,
  desktop, investigation preparation/resume and explicit online evaluation. Remove
  the automatic shadow observer and separate legacy request client; preserve a
  migration error for the retired command and read-only legacy config migration.
- Automatically freeze enabled investigation policy, choose approved evidence
  actions, defer redundant collection and hand evidence to the analyst early.
  Record exact decision/evidence bindings without treating collection choices as
  proven root causes or completed implementation.
- Recheck current activation and policy before dispatch/adoption, preserve unknown
  request/action recovery and cumulative budgets, and show actual adopted/baseline
  behavior with the last observed JEV status. Retain local offline replay.
- Update Task/New/Run guidance and paired JEV/configuration/investigation guides;
  preserve Quick/Full eligibility, verification and provider/model defaults.
- Rebuild the console as a canvas-first workspace with separate Settings, fixed-height
  navigation, compact node actions, actual session receipts, and separate PR/Merge nodes.
- Expose inline role-history overrides, reconcile explicit Kimi Plan history choices,
  and hide token thresholds when budgets are off without disabling usage accounting.
- Dispatch ordinary revision-bound node actions directly; keep reason/confirmation
  for reopening completed work and retain all backend admission and recovery gates.

- Bind the DSH console to the current conversation, remove cross-session task selection,
  and ignore legacy passive status logs when rebuilding task associations.
- Move console reads to a session-scoped read-only Remote so polling no longer adds
  JSON command receipts to chat; keep durable records for explicit mutations and recovery.
- Show locations and action groups directly, align buttons, separate prepared-task
  launch from continuation, and move diagnostics out of the configuration form.

## 0.31.1 — Feedback-driven workflows and DSH rc.2 compatibility

- Declare DSH `0.2.2-rc.2` alongside `0.2.1-rc.5` and `0.2.2-rc.1`; the host gate
  now admits the current desktop release without an exact-version exemption.
- Keep all six Flywheel package versions and exact internal dependency pins at
  0.31.1. The vendored Codex Pro 0.9.0 candidate and optional Claude Code Pro
  0.4.0 peer remain unchanged; preserve prior test results in the validation record.
- Regenerate the lockfile against rc.2 dev dependencies; `npm ci --ignore-scripts`
  still resolves the reviewed `vendor/dsh-subagent-codex-pro-0.9.0.tgz`.

- Add versioned, Go-owned bounded investigations with background control, token-bound
  cancellation, evidence reports, original-scope repair handoff and nonduplicating usage.
- Preserve Task, New, Run and direct stages while retaining Auto as a Quick/Full selector.
- Reuse trusted persisted Plan checkpoints; provide structured comparable feedback and
  conservative progress detection without weakening complete acceptance or review.
- Add opt-in complete execution-binding allowlists and verified same-role incremental
  context; retain default providers/models, cold-start identity checks and unknown blocking.
- Add paired Choice/Noul decisions with separate data opt-in, durable unknown recovery and
  atomic diagnostic-action adoption; move legacy automatic shadow HTTP off the task path.
- Measure observable engine phase intervals with unknown coverage and separate cumulative
  durations from wall-time interval unions. Real model speed/quality remains uncalibrated.

- Make English the default root and DSH plugin README, with matching Simplified
  Chinese editions and compatibility links from the previous English paths.
- Organize bilingual guides, architecture, plans, validation records, and
  archives behind documentation indexes; reconcile current workflow and
  workbench descriptions with the implementation.
- Adopt the MIT License for Flywheel source and all six npm packages, retain
  third-party notices, and include both language editions in distributions.
- Define the AI agent change workflow, documentation ownership and update rules,
  bilingual review checklist, and evidence requirements in AGENTS.md and the
  contribution guides.
- Align skill instructions with task selection and read-only association, remove
  retired path-form guidance, and distinguish configured scheduling, unmanaged
  execution directories, and serial versus parallel Worktree failure behavior.

## 0.31.0 — 项目归属与执行目录分离

- Session 归属原仓库，执行、验收与交付仍绑定实际任务目录；提示词和界面分别展示两层位置。
- DSH SDK Session 使用稳定项目 header 和公开目录切换；桌面 Host 通过 Workspace 注册表补齐归属，探测会话使用临时持久化目录。
- 自动管理 Worktree 默认开启，与并行策略解耦；新默认允许并行，最大并发 2，仍核对任务依赖及写入范围。
- 共享目录并发采用批次验收：所有执行结束后验证完整共同候选，返修导致旧证据失效时重验，全部通过后统一提交并原子完成整组；保留未知调用和清理阻断。
- 关闭自动管理后允许并发，也支持执行者在实现前提交结构化目录提案；核对同仓库、基线、分支、干净状态和独占归属后登记，后续执行／Review／交付跟随该目录，外部 Worktree 保留。
- 旧回执先按原身份核对；同项目的旧会话可继续使用，不重写历史头部。无法分离 workspace-write 沙箱根的后端明确拒绝该权限组合，不静默扩大权限。
- 插件测试按文件串行运行，避免并发启动的测试进程挤占用于故障注入的真实截止时间；未放宽断言或 timeout。

六包正式发布、官方 registry 安装、全部 latest 与 Mac 桌面升级均已验收；详见 [0.31.0 发行记录](docs/validation/2026-11-11-release-0.31.0.md)。

## 0.30.2 — 画布优先的流程工作台

- 大画布、原生专注视图、任务子图、跨分页定位与窄窗口列表；节点详情按进展／会话／本次配置组织。
- 配置自动读取、中文阶段与推理选项、分钟／秒换算、相邻保存按钮；保护未保存草稿，恢复缓存时重新核对文件 revision。
- 重试与运行确认绑定原 revision，待交付依赖不可绕过；受管会话续接命令使用原会话工作目录。
- Quick 验证同时核对 L1 与终验结果；关闭的 PR 不冒充合并，旧远端快照在状态变更后失效。
- 运行记录以列表与详情呈现，对照对象不改变指标查询目标；费用缺失不显示为零。
- 保持 Go 控制边界和默认配置语义；JEV 继续默认关闭、只提供可选影子建议。

本条描述发行内容；六包 registry 完整性、latest 与真实桌面安装分别验收。

## 0.30.1 — 任务发现与可选影子评估

- 画布以任务选择为入口：按 DSH 会话 ID 找回 CLI 运行，旧记录一键选择；删除路径输入框，有实际位置时自动显示只读信息。
- 单阶段回执独立呈现；Review 默认展示 L1 → Review、记录评分和整体交付边界，完整流程可展开。
- 单阶段技能补充只读状态关联，区分加载技能、准备任务和实际启动。
- JEV 默认关闭，可选全局／项目开关；开启只做有界影子评估，失败不阻断原工作流，不参与实际 Quick／Full 选择。
- 修正 Claude 关闭 stdin 故障用例的额外子进程时序，并保留逐函数 100% 门禁。

源码、开发候选与正式发布分别验收；0.30.0 安装不会自动获得本轮变更。

## 0.30.0 — 流程控制台

- DSH 横向画布：规划／拆分、调度、任务、集成、终验、PR、Merge；节点运行、重跑与完整证据。
- 全局／项目配置编辑、逐阶段权限、Provider／模型／thinking 映射及角色历史策略。
- CLI 运行登记、多任务关联、运行归属与按 invocation 对账的成本／时延／验收统计。
- 受管 Provider session 交互、核对回执、验证交回与保持暂停退出；会话账本 v2 防止旧引擎忽略接管。
- 显式依赖／写入范围下的并行 Execute/L1、集中 CAS 与预算、串行 Review／合成候选复验。
- 明确授权的 PR 推送／创建和精确 HEAD 合并；保留未知或排队中的远端结果。

源码门禁与同候选双平台安装已通过；npm 可用性以六包 registry 完整性、公开安装及 latest 复核为准。

## 0.29.1

- 完成会话 P3 源码：Codex Pro 0.9.0／Claude Code Pro 0.4.0 公开 lifecycle v1、独立 durable journal 与只读 recovery，经 worker v3 接入 Go。派发检查点先 fsync 再 ACK；恢复终态仍绑定原候选和角色 guard，未知不盲目重放。
- 完成 P4 策略与实验工具：可按角色覆盖 fresh/scoped，按确认轮数、Execute 候选停滞和实测单次输入做有界重建；默认阈值关闭。固定源码与独立 oracle 比较三种策略，覆盖六场景并重复配对；离线 native fixture 不被当作真实模型质量或节省证据。
- 恢复可归属的迟到 usage 时写独立 correction，保留原调用／provider／日期，不重复计数或复活已过期日桶；metrics 与状态成功前同步文件与目录，持久化失败可安全重试。
- Codex 0.9.0 以已审查、真实 npm tarball 随 DSH 插件 bundle，保留源码与摘要，安装不依赖未发布 registry 版本。Claude 0.4.0 保持精确 optional peer；默认模型、loop 和账号渠道不变。

- 新增可选 `claude-code-pro` harness：通过 `dsh-subagent-claude-code-pro@0.4.0` 公开 machine v1 运行本地 Claude Code CLI，明确模型／thinking、full-access、fresh／同角色 scoped 续接和原始调用回执。添加可选 profile、worker、无推理 doctor、安装路径和双语指南，暂不改变任何默认 loop／route。0.4.0 是配套源码版本，本条不表示它或 Flywheel 已发布 npm。
- 修正已跟踪调用的派发前拒绝／取消：确认未启动就保存已知未派发与零消耗，配置修复后可继续；未知结果仍阻断。Intake／Garden 对有结构化事实的未知派发或结果也停止重试，进程清理不被误当作业务完成。
- 校准显式 pricing 估算：Claude／Codex Pro／DSH 的总输入包含缓存量，估价前拆成不相交桶，避免缓存 token 被按普通输入重复计价；legacy pi 的原分桶语义不变，缺失／矛盾数据继续 unknown。
- 实现 Auto／Quick／Full：宿主先研究并准备契约，Go 校验资格并持久化策略。Quick 保留 Execute、全部必需验证、独立最终 Review 与同一候选的 Git 交付；合格时 Plan／Judge 记为不适用。旧任务继续 Full，发现风险或验证缺口只允许向 Full 升级，保留预算、工作区和审计历史。
- 新增 `flywheel-task` 统一准备启动 skill、`flywheel_launch` 模型工具及 `control launch --mode auto|quick|full`。通过 DSH 公开会话投影关联确切任务，覆盖会话重放、fork 隔离与未确认操作；视图显示请求模式、生效策略、阶段适用性和升级原因。
- 补齐 11 个内嵌 skills 的安装校验、双语工作流／配置／入门指南，以及引擎、控制接口和真实 DSH 发布包的离线回归。模型、账号与权限配置继续沿用现有选择。

- 按任务、范围和角色复用 Codex Pro、DSH 和 Kimi 会话。对已保存的终态回执进行对账，避免重复调用和计量。旧任务配置保持原有默认行为。
- 修复 macOS 上临时目录别名导致的配对评估误拒，并校正 CLI、DSH 和 worker 测试夹具。Kimi 取消测试使用单进程夹具，避免子进程回收时序干扰断言。

## 0.28.5

- 将 Flywheel 自定义会话视图排到内置“对话／轨迹／统计”之后，保持内置视图顺序；不修改宿主 DOM，不改变任务、模型和权限行为。六包统一 0.28.5。

## 0.28.4

- DSH 兼容声明覆盖已核对的 0.2.1-rc.5 与 0.2.2-rc.1，并同步 Cordis 4.0／4.1 和 host peer 范围；未知版本继续由宿主拒绝，不需要版本豁免。
- SDK 权限事件移至 Session 创建公告完成后的公开 agent/created 阶段，并通过公开 approval.overrideOf 读取回执，保留显式 never、沙箱探测及缺失回执时不发送模型请求的约束。
- 使用新版实际发布的 renderer 和锁定的 rc.5 renderer 验证同一构建的插件生命周期；以真实 DSH 版本门禁检查包声明。六包统一 0.28.4，现有账号配置保持。

## 0.28.3

- 发行复核补齐 DSH 清理回执保护：worker 已启动但缺少可信终态时记录清理未确认，保留协议诊断并停止本次运行，避免自动重试重叠执行；启动前拒绝不误判为遗留进程。

- 将 DeepSeek Flash 默认与显式 subscriptions 预设改为 DSH 已登录的 `deepseek-account`，复用同一 DSH home 的账号授权；保留用户明确配置的 `deepseek-official` API Key。已有配置不随升级改写，新增从已发布 0.28.2 API 预设预览、备份并迁移到账号的回归。
- 将 DSH 账号未登录、token 失效及精确的账号退出取消事件归入既有 AUTH，账号额度不足保持 QUOTA，保留原始诊断并说明恢复方式；结构化码贯穿 Go 消费端，进程失败与清理未知优先，不把认证错误当成可重试服务器故障。默认预设没有 API 后备，保留用户显式配置的后备策略。
- 桌面控制入口省略项目目录时读取 DSH `workingDirectory.get(session)` 的当前目录，跟随会话切换 worktree；显式目录优先，读取失败在 Go 派发前返回可确认错误，不回退到过时的 `session.header.cwd`。
- 修正 DSH `/flywheel-*` 与 Kimi `/skill:flywheel-*` 的宿主语法区别，说明 Skill 主流程无需预填面板，以及任务资料目录和项目目录的作用。记录各模型实际支持的推理等级、high 基线依据和未做项目 A/B 的边界；不自动调整档位。

统一六包版本为 0.28.3。升级保留用户配置；采用新的账号预设需要显式预览并应用迁移。发行完成以六包 registry 完整性、安装和 latest 复核为准。

## 0.28.2

- 修复 macOS 迁移故障测试的平台假设：使用路径解析 I/O 注入缝稳定验证无法解析相对全局路径时的无写入行为；生产路径解析仍使用 `filepath.Abs`，不跳过测试或放宽 100% 覆盖率门禁。

- 新增显式 `config migrate --preset subscriptions`：预览并备份更新实际生效的旧模型配置，保留非模型设置，清理旧 Z.AI 后备路径，采用 ChatGPT／Kimi Code K3.1 Pro／DeepSeek Flash 与约定的 thinking；安装报告明确升级会保留旧配置。Kimi 缺省模型同步为 K3.1 Pro。
- 新模板与显式迁移使用 `permissions.mode: full-access`，通过 DSH／Codex Pro 公开接口落实所有阶段完全权限和无需逐步确认；旧文件缺省保留 role-based。编排、预检、恢复身份与实际权限回执一致，保留冻结验收、候选身份和进程清理门禁。
- 将 UI 路径和排障文案改为“任务资料目录”“项目目录（可选）”“检查安装与配置”“检查 DSH 接入”，说明任务由对话助手准备、项目目录可沿用会话、检查不发送模型消息，配置表展示可理解的权限名称。

## 0.28.1

- 将 DSH 桌面控制界面迁入顶部原生 `conversation.view` 的 Flywheel 标签，移除遮挡对话和输入框的底部大浮层。按外部 plain-JS 插件规范只加载 React，控件、样式和快照由插件持有，通过公开 StoreHandle 与槽位接入宿主会话生命周期；使用宿主 locale 与语义颜色。配置按可换行卡片展示，桌面对话、轨迹、输入框和原生侧栏继续由 DSH 管理。
- 补齐界面异常恢复：单会话单个在途请求、启动／停止时锁定目标、忽略旧路径的迟到响应，显示最近确认时间；确定未派发的错误可修正后重试，执行结果未知则查询原目标确认后才允许新的变更。界面开关不自动启动、停止或探测任务。独立 SDK worker 的能力边界与桌面 UI 分开说明。

- 新增仓库内 `release:local` 交互发布入口。维护者可从已固定的 release tag 在本机构建六包，再依次完成候选安装测试、远端 tag／源码／完整性复核、候选上传、registry 安装及 `latest` 提升，无需下载外部候选归档或人工复制发布适配器。新入口位于维护工具 checkout，支持独立的已打 tag 源码 worktree；保留既有标签与 CI 流程，失败时复用原候选。

## 0.28.0

Codex Pro 默认接入。安装和迁移见 [配置指南](docs/zh-CN/configuration.md#codex-pro-与旧配置迁移)；源码、测试、CI 和 registry 发布证据分别记录，不用离线通过代替用户 Mac 实测。

- 新增 `codex-pro` Go driver 与独立 Node worker，直接使用 `dsh-subagent-codex-pro@0.8.0` 的公开 machine API。默认 hard 路由使用此插件；DSH Flash 默认执行、Kimi CLI 规划／前端、DSH 原生 GPT 评审保持原角色。旧 `codex` CLI 仅作为用户显式配置的兼容入口。
- 完整传递模型、effort、目录、权限、取消与 deadline。每次使用 ephemeral 新会话；结果必须同时满足外层 worker 和插件终态／清理要求，正常 app-server 主动终止不冒充调用方取消。
- 指标保存完整 `codex-pro-receipt`；usage 只有 complete 才进入已知预算，partial/unknown 与美元未知成本保持可见。effort accepted 不伪造为已证实实际强度，不用账号 channel 冒充实际 provider。
- npm 自动安装精确插件依赖并解析同版本 worker，保持 hoisted dependency、GUI 启动入口、用户配置与 skills 保护；统一六包版本 0.28.0，Node 最低 22.18.0。
- 本地 doctor 验证插件公开 API、精确版本、Node 和 Codex 命令，不调用模型。配置错误、缺依赖与版本不符明确失败，不自动改走旧 CLI。
- worker 意外退出或清理回执缺失时明确记录清理未知；所有模型循环保存升级诊断、保留工作区并停止本次运行，禁止自动重试／降级与 Plan 冷启动，避免 guardian 清理期间出现重叠执行。正常错误且清理已确认时仍可重试。
- 明确 0.8.0 权限边界：插件在运行前验证模型／cwd／权限模式，完整 sandboxPolicy 由 Flywheel 在运行后核对；事后拒绝交付不能阻止自定义 Codex 配置已允许的访问。需运行前完整策略 guard 的环境仍待上游能力。
- 更新设计、安装／迁移教程、协议和相关技能按钮，增加协议、计量、生命周期、真实 npm 安装与跨进程回归。
- 补齐 10 个内置 skills 的任务 worktree、分支与绝对路径约定，区分任务集成目录和 packet 候选目录；恢复复用原任务，状态查询／停止保持可用，PR 合并仍由获授权宿主处理。
- 新增英文 README、入门／配置／工作流、DSH 插件说明、贡献和发行指南，并将英文用户文档纳入 npm 包。补充 CI 不可用时经维护者授权的手动发行流程，沿用精确源码、同一候选、六包 integrity 与 registry 安装门禁。

## 0.27.3

当前统一 npm 发行目标。本节记录修复内容，不代表本版门禁、registry 发布、latest 提升或用户 Mac 实机验收已完成。0.27.0／0.27.1 未上传 npm 包；0.27.2 的发行在验证阶段主动取消，未上传包，旧 tag 均保留不移动。

- 兼容 npm 12 `view --json` 的单元素数组结果，同时保留 npm 11 标量结果；多结果、错误结构与缺失 integrity 仍拒绝，只有结构化 E404 可表示版本不存在。
- 增加真实 npm CLI 对隔离本地 registry 的 `view` 协议回归，覆盖 latest、integrity、缺失字段及 E404／E403；不调用发布接口或真实账号。
- CI、六包候选构建、双平台验证与 publish 统一固定 Node 24.22.1／npm 12.2.1，并记录实际工具版本，避免测试与发布使用不同 npm 协议；原有权限、候选身份和全部门禁保留。
- 六个包、精确同版依赖、插件锁文件、构建入口和当前安装教程统一到 0.27.3。

## 0.27.2

[PR #19 CI](https://github.com/ckanner/flywheel/actions/runs/41388914605) 与 [main CI](https://github.com/ckanner/flywheel/actions/runs/41389529756) 均通过。随后预核真实 npm 12 的 `view --json` 发现单值结果变为数组，[0.27.2 发行 run](https://github.com/ckanner/flywheel/actions/runs/41389716920)在 preflight／build 成功后的 verify 阶段主动取消；未执行 npm 上传，不是 CI 失败。原 tag 保留不移动，后续修正版使用 0.27.3。

- 控制面测试夹具通过原子替换发布完整状态 JSON，消除模拟引擎直接覆写文件时被并发读取到半写内容的竞态；控制接口和生产状态文件契约不变。
- 发行构建兼容 npm 11 的单元素数组及 npm 12 按完整包名索引的单包对象 `pack --json` 输出，继续严格核对对象键、包名、版本、文件名及候选 integrity。
- 六个包、精确同版依赖、插件锁文件、构建入口及当前安装教程统一到 0.27.2；保留旧版本的实际验证证据和失败发行记录。

## 0.27.1

修复私有 GitHub 仓库的 npm 发行路径。`v0.27.0` 的首个 publish run 在上传前因裸 `git fetch` 缺少认证而停止，未发布任何 0.27.0 npm 包；该 tag 保留为源码和验证记录，不移动。随后 [0.27.1 发行 run](https://github.com/ckanner/flywheel/actions/runs/41387321980) 的 macOS 验证通过，但 Ubuntu 验证因控制面测试夹具的状态文件写入竞态失败，publish job 跳过，未上传任何 0.27.1 npm 包。0.27.1 tag 同样保留，后续修正版使用 0.27.2。

- 发布 job 在工具链准备后，通过官方 checkout 的短暂只读认证刷新 source 与完整 refs，随后下载候选并检查精确 tag；不再执行凭证已清理后的远端 fetch。
- 发布命令要求显式仓库可见性。public 保留 provenance；private 使用 `--provenance=false`，符合 npm 不支持私有源码仓库证明的限制，未知值在 registry 请求前失败。仓库可见性、六包 integrity、完整门禁和 latest 提升顺序不变。
- 增加私有仓库发布协议回归，实测显式参数覆盖 npm 环境默认值；六包、锁文件、构建入口和当前用户教程同步到 0.27.1。

## 0.27.0

DSH 桌面集成、可靠交付闭环与 npm 一条命令安装。此节记录对应版本的源码变更，不单独证明 npm 已发布或用户 Mac 已验收；用 `npm view @ckanner/flywheel version` 核对实际发行。旧 0.22.1 不包含本节新增安装和 DSH 接口。安装与迁移见 [入门教程](docs/zh-CN/getting-started.md)。

- **启动期间的停止快照**：修复真实子进程已经运行、`Cmd.Start` 尚未返回登记时，`KillActiveChildren` 可能取得空快照的竞态；启动与登记由同一把快照锁保护，失败路径也释放锁。新增真实进程的确定性回归，原验收停止测试及 3 秒期限保持不变。正常 machine SIGTERM 路径已有 context 取消兜底，本修复补足独立 kill snapshot 的已启动进程契约。
- **npm 一条命令安装**：新增 `npx -y @ckanner/flywheel@latest install` 与 `flywheel setup`，全局安装精确同版 CLI、平台二进制、worker、10 个内嵌 skills，再通过已有桌面 DSH 的正式接口注册并核验插件。支持 prefix／project／DSH 命令／profile、显式跳过、超时和 JSON 输出；普通 npm 包安装不通过 postinstall 修改用户目录。
- **软件安装与运行准备分开报告**：本地 doctor 有效失败保留完整检查项，允许 `ok:true, ready:false`；账号状态保持 unknown，不自动安装／登录其他 harness，不发送模型 prompt。取消、超时、损坏协议和版本漂移阻止安装成功，报告已完成步骤。
- **Mac GUI 自动入口**：生成使用绝对 Node／CLI 路径的 launcher 和带 SHA-256 的安装记录，桌面插件自动发现并验证；用户显式 `flywheelBinary` 优先。损坏或改动的入口明确失败，不静默使用其他版本，无需手写 GUI 启动脚本。
- **skills 更新保护**：快照清单校验内容、类型和模式，用户修改、新增／删除文件及未归属目录保留并报告冲突；逐 skill 暂存、rename 和失败回滚。旧纯文本标记仅在完整内容匹配时迁移。新增 `install-skills --json` 的完整逐项结果。
- **npm 启动器生命周期**：异步启动真实 Go 进程，传递取消信号并等待清理完成；核对原生包／worker 的精确版本，兼容依赖提升，避免启动旧二进制或留下 wrapper 的子进程。
- **六包发行门禁**：meta、四个平台包和 DSH 插件统一版本。先构建 worker，在隔离副本构建并打包一次，再于 Linux／macOS 验证同一候选的真实 npm 安装。发布要求 HEAD 精确 tag 与干净来源；已存在版本核对 integrity，只有明确 404 视为不存在；全部包与精确版本安装验证通过后才更新 latest，且不倒退标签。
- **GitHub 可信发布**：参考现有 DSH 插件的 Actions 流程，固定发布工具链为 Node 24.22.1／npm 12.2.1，支持 OIDC 的 publish 与 dist-tag；无 token 时使用独立空 npmrc，有 token 时保留后备认证。补充六包逐项授权、精确 tag 触发及原候选重试的维护者指南。

- **配置与模型 profiles**：新增可复用 `profiles`、阶段引用与显式覆盖；DSH `provider` 和账号 `channel` 分离，所有角色和渠道降级均传递实际 provider；指标分别保留两者。严格拒绝未知字段、无效引用和 provider 冲突，兼容旧内联绑定与合法显式零值。
- **只读预检**：新增 `config inspect`、`doctor` 和相应 control actions；检查有效配置、工具和任务所需路由。可选 SDK probe 验证配置、目录、沙箱与关闭，零推理，整体验证有界；账号、额度与实际模型能力明确标为未验证。
- **桌面可观察性**：面板展示配置、逐项诊断、完整 packet 状态与未知计量；区分完成、暂停、停止和升级，路径切换后忽略迟到的旧响应；增加宿主 React 18 对应的真实 DOM 交互回归。
- **DSH 入口与 worker**：新增 `control start/status/stop`、桌面面板、人工命令与模型工具。Go 继续独占状态；worker 校验 provider/model/cwd/effort、权限、可靠终态及 SDK 关闭。
- **模型路由**：默认 DeepSeek Flash 实现，Kimi CLI 规划／前端／整理，DSH ChatGPT provider 评审／终验，独立 Codex CLI 处理困难任务。Kimi 不使用 ACP；外部 Codex Pro adapter 与原生 LLM provider 分开，当前路由不隐式消费外部 subagent 工具。
- **可靠性**：验证证据绑定候选和契约；契约修订跨重启失效旧证据；L1、Review、里程碑 gate 与 Judge 前后检查身份；提交及合并后确认持久化结果，失败保留 worktree。
- **发布前复核**：修复从子目录漏读项目配置；持久化检查独立核对执行位与链接类型；验收输出截断不能因退出码符合预期而通过。CI 增加 Linux／macOS 插件、跨进程和 npm 安装检查；Actions artifact 用于传递和审查候选，正式用户从 npm 安装。
- **Mac CI 修复**：任务目录和 Git 执行根统一使用物理路径，避免 `/var`／`/private/var` 别名造成账本、报告和恢复判断失真；补充真实符号链接启动／恢复回归，并消除 Kimi 路径断言与 Zcode fixture 的写入／退出竞态。进程组清理探测的暂态 `EPERM` 在原宽限内重试，仍须确认 `ESRCH`；持续权限错误继续阻止交付。
- **生命周期与计量**：按运行 token 停止、运行 lease 防重入、超时／取消／清理失败严格区分；未知 usage/cost 不再当成零。
- **测试与文档**：普通单测／回归可随实现修改，冻结验收显式保护；保留逐函数 100% Go statement coverage；更新全部内嵌 skills 的控制接口、单环语义与配置说明，补充完整 Mac 安装和首个任务教程。
- **兼容边界**：旧配置不自动迁移；任务／项目／全局配置选择首个完整文件，不深度合并。Mac 桌面渲染、Seatbelt 和真实账号调用仍需用户环境验收；离线通过不等于实机通过。

## 0.22.1 (2026-09-14)

修复 0.22.0 meta 包缺 bin shim：`bin/flywheel.js` 此前被 .gitignore 的 `/bin/`（postinstall 下载目录时代的遗留规则）挡在 git 之外——CI checkout 无此文件，发布的 meta 包只有 3 个文件、`flywheel` 命令不存在。本版将 shim 入库并全量 bump 版本；旧 0.22.0 meta 请勿使用。

## 0.22.0 (2026-09-12)

三厂商 harness 定稿 + 完全自包含分发（安装用法人人一致，无需源码仓库）。

- **Harness 矩阵（DESIGN v0.22）**：Execute default/multimodal/Intake = zcode（app-server 协议，按会话指定模型与思考档）；Review + Judge 复核面板 = Codex（GPT-6-Astra）；Plan/frontend/hard/Judge 主判/Garden = kimi code + K3。跨厂商制衡升级（GLM 执行 ↔ OpenAI 评审）。
- **自包含分发**：契约 schema、skills 快照、§13 法定配置表全部内嵌二进制；`flywheel install-skills` 默认从内嵌快照物化（`--link` 为开发机源码树软链专用）；`flywheel template` 打印内嵌模板。
- **配置四级发现链**：任务目录 → 项目根 → 全局 `~/.config/flywheel/flywheel.config.json`（首装自动物化，可直接编辑）→ 内嵌法定表兜底。
- watchdog 交互钩子（协议驱动）、multimodal 执行路由、`FLYWHEEL_CONFIG` 覆盖。

更早历史见 [历史设计](docs/archive/design-v0.24.md) 的变更记录。
