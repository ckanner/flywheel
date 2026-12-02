package machine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/config"
	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/prompts"
	"github.com/ckanner/flywheel/internal/state"
	"github.com/ckanner/flywheel/internal/watchdog"
	"github.com/stretchr/testify/require"
)

func TestV047DeliveryInspectRunbookDiffAndTree(t *testing.T) {
	// Create a main repo and a linked worktree to exercise all local + worktree inspection paths.
	fx := newGitFixture(t)
	writeFile(t, filepath.Join(fx.root, "package.json"), `{"name":"demo","scripts":{"dev":"vite","build":"vite build","preview":"vite preview","verify":"vitest run"}}`)
	writeFile(t, filepath.Join(fx.root, "pnpm-lock.yaml"), "lockfileVersion: 9\n")
	writeFile(t, filepath.Join(fx.root, "src", "app.ts"), "export const v = 1;\n")
	gitCmd(t, fx.root, "add", ".")
	gitCmd(t, fx.root, "commit", "-q", "-m", "chore: seed project")

	wtDir := filepath.Join(t.TempDir(), "wt-v047")
	gitCmd(t, fx.root, "worktree", "add", "-b", "feat/demo-v047", wtDir)
	t.Cleanup(func() {
		_, _ = deliveryGit(context.Background(), fx.root, "worktree", "remove", "--force", wtDir)
	})

	wtTask := filepath.Join(wtDir, "docs", "demo-v047")
	require.NoError(t, os.MkdirAll(filepath.Join(wtTask, "reports", "screenshots"), 0o755))
	writeFile(t, filepath.Join(wtTask, "reports", "screenshots", "s1.png"), "png")
	writeFile(t, filepath.Join(wtTask, "reports", "screenshots", "s2.jpg"), "jpg")
	writeFile(t, filepath.Join(wtTask, "reports", "screenshots", "s3.jpeg"), "jpeg")
	writeFile(t, filepath.Join(wtTask, "reports", "screenshots", "s4.webp"), "webp")
	writeFile(t, filepath.Join(wtTask, "reports", "screenshots", "s5.png"), "png")
	writeFile(t, filepath.Join(wtTask, "reports", "screenshots", "s6.png"), "png")
	writeFile(t, filepath.Join(wtTask, "reports", "screenshots", "s7.png"), "png")
	writeFile(t, filepath.Join(wtDir, "src", "app.ts"), "export const v = 2;\nexport const extra = true;\n")
	writeFile(t, filepath.Join(wtDir, "src", "bin.dat"), "\x00\x01\x02\x03")
	gitCmd(t, wtDir, "add", "src/app.ts", "src/bin.dat")
	gitCmd(t, wtDir, "commit", "-q", "-m", "feat: update app and binary")
	// Leave untracked ledger file inside wtTask to confirm ledger filtering keeps workingTreeClean == true.
	writeFile(t, filepath.Join(wtTask, "orchestrator.log"), "live log\n")

	snap, err := InspectDeliveryView(context.Background(), wtTask, wtDir, "", nil)
	require.NoError(t, err)
	require.Equal(t, "local", snap.Mode)
	require.Equal(t, "no-origin", snap.RemoteStatus)
	require.NotNil(t, snap.WorkingTreeClean)
	require.True(t, *snap.WorkingTreeClean)
	require.GreaterOrEqual(t, snap.LedgerChangesCount, 1)
	require.NotNil(t, snap.Handoff)
	require.True(t, snap.Handoff.IsWorktree)
	require.Equal(t, 1, snap.Handoff.AheadCount)
	require.Equal(t, 2, snap.Handoff.FilesChanged)
	require.Equal(t, "http://localhost:5173", snap.Handoff.Runbook.PreviewURL)
	require.GreaterOrEqual(t, len(snap.Handoff.Runbook.Commands), 3)
	require.Equal(t, 6, len(snap.Handoff.Verification.Screenshots))
	require.True(t, snap.Handoff.LocalMerge.Eligible, "localMerge=%+v mainStatus=%q", snap.Handoff.LocalMerge, gitCmd(t, fx.root, "status", "--porcelain", "-uall"))
	require.False(t, snap.Handoff.WorktreeCleanup.Eligible)
	require.True(t, snap.Handoff.WorktreeCleanup.WillMigrateLedger)

	// Single-file diff (base..HEAD and commit mode + error cases).
	fd, err := InspectDeliveryFileDiff(context.Background(), wtTask, wtDir, DeliveryRequest{Path: "src/app.ts"})
	require.NoError(t, err)
	require.Contains(t, fd.Diff, "+export const extra = true;")
	require.False(t, fd.Binary)

	headSHA := strings.TrimSpace(gitCmd(t, wtDir, "rev-parse", "HEAD"))
	fdCommit, err := InspectDeliveryFileDiff(context.Background(), wtTask, wtDir, DeliveryRequest{Path: "src/bin.dat", Commit: headSHA})
	require.NoError(t, err)
	require.True(t, fdCommit.Binary)

	_, err = InspectDeliveryFileDiff(context.Background(), wtTask, wtDir, DeliveryRequest{Path: ""})
	require.Error(t, err)
	_, err = InspectDeliveryFileDiff(context.Background(), wtTask, wtDir, DeliveryRequest{Path: "../escape"})
	require.Error(t, err)
	_, err = InspectDeliveryFileDiff(context.Background(), wtTask, wtDir, DeliveryRequest{Path: "src/app.ts", Commit: "-bad"})
	require.Error(t, err)
	_, err = InspectDeliveryFileDiff(context.Background(), wtTask, wtDir, DeliveryRequest{Path: "src/app.ts", Base: "-bad"})
	require.Error(t, err)

	// Tree listing (worktree root, subdir, ledger root, showHidden, symlink escape, invalid root).
	tree, err := InspectDeliveryTree(context.Background(), wtTask, wtDir, DeliveryRequest{Root: "worktree"})
	require.NoError(t, err)
	require.NotEmpty(t, tree.Entries)

	srcTree, err := InspectDeliveryTree(context.Background(), wtTask, wtDir, DeliveryRequest{Root: "worktree", Dir: "src"})
	require.NoError(t, err)
	foundModified := false
	for _, e := range srcTree.Entries {
		if e.Path == "src/app.ts" && e.Status == "M" {
			foundModified = true
		}
	}
	require.True(t, foundModified)

	ledgerTree, err := InspectDeliveryTree(context.Background(), wtTask, wtDir, DeliveryRequest{Root: "ledger", ShowHidden: true})
	require.NoError(t, err)
	require.NotEmpty(t, ledgerTree.Entries)

	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(wtDir, "link-out")))
	_, err = InspectDeliveryTree(context.Background(), wtTask, wtDir, DeliveryRequest{Root: "worktree", Dir: "link-out"})
	require.ErrorContains(t, err, "symlink")
	_, err = InspectDeliveryTree(context.Background(), wtTask, wtDir, DeliveryRequest{Root: "bad"})
	require.Error(t, err)
	_, err = InspectDeliveryTree(context.Background(), wtTask, wtDir, DeliveryRequest{Root: "worktree", Dir: "/abs"})
	require.Error(t, err)
	_, err = InspectDeliveryTree(context.Background(), wtTask, wtDir, DeliveryRequest{Root: "worktree", Dir: "../up"})
	require.Error(t, err)
	_, err = InspectDeliveryTree(context.Background(), wtTask, wtDir, DeliveryRequest{Root: "worktree", Dir: "does-not-exist"})
	require.Error(t, err)
}

func TestV047LocalMergeConflictCleanupAndRecordHandoff(t *testing.T) {
	// Run a completed task inside a linked worktree, then exercise record-handoff,
	// conflict detection, squash merge-local, and cleanup-worktree with ledger migration!
	t.Setenv("FLYWHEEL_RUNS_DIR", filepath.Join(t.TempDir(), "runs"))
	mainFx := newGitFixture(t)
	mainBranch := strings.TrimSpace(gitCmd(t, mainFx.root, "symbolic-ref", "--short", "HEAD"))

	wtDir := filepath.Join(t.TempDir(), "wt-deliver")
	gitCmd(t, mainFx.root, "worktree", "add", "-b", "feat/deliver-local", wtDir)
	wtFx := mainFx
	wtFx.root = wtDir
	wtFx.taskDir = filepath.Join(wtDir, "docs", filepath.Base(mainFx.taskDir))
	opts := runOpts(wtFx, happyDrivers().set())
	summary, err := RunTask(opts)
	require.NoError(t, err)
	require.Equal(t, "completed", summary.Status)

	// 1. Record a Stage 4 DSH handoff session node (and verify idempotent update + validation).
	_, err = Deliver(opts.RunOpts, DeliveryRequest{Action: "record-handoff"})
	require.Error(t, err)

	st := loadFixtureState(t, wtFx)
	_, err = Deliver(opts.RunOpts, DeliveryRequest{
		Action:   "record-handoff",
		Revision: st.Revision + 99,
		HandoffSession: &state.DeliveryHandoffSession{
			SessionID: "ses-handoff-1",
			Intent:    "preview",
			Title:     "Flywheel 交付 · demo-task",
		},
	})
	require.ErrorContains(t, err, "revision changed")

	_, err = Deliver(opts.RunOpts, DeliveryRequest{
		Action:   "record-handoff",
		Revision: st.Revision,
		HandoffSession: &state.DeliveryHandoffSession{
			SessionID:       "ses-handoff-1",
			Intent:          "preview",
			Title:           "Flywheel 交付 · demo-task (试玩)",
			AgentPreset:     "heavy",
			Provider:        "chatgpt",
			Model:           "gpt-6.2-sol",
			ReasoningEffort: "high",
			PermissionMode:  "default",
		},
	})
	require.NoError(t, err)
	st = loadFixtureState(t, wtFx)
	require.NotNil(t, st.Delivery)
	require.Len(t, st.Delivery.HandoffSessions, 1)
	require.Equal(t, "ses-handoff-1", st.Delivery.HandoffSessions[0].SessionID)

	// Upsert same session ID keeps len == 1.
	_, err = Deliver(opts.RunOpts, DeliveryRequest{
		Action:   "record-handoff",
		Revision: st.Revision,
		HandoffSession: &state.DeliveryHandoffSession{
			SessionID: "ses-handoff-1",
			Intent:    "merge-local",
			Title:     "Updated title",
		},
	})
	require.NoError(t, err)
	st = loadFixtureState(t, wtFx)
	require.Len(t, st.Delivery.HandoffSessions, 1)
	require.Equal(t, "merge-local", st.Delivery.HandoffSessions[0].Intent)

	// 2. Test merge-local (squash) into mainRepo!
	head := strings.TrimSpace(gitCmd(t, wtDir, "rev-parse", "HEAD"))
	// Cleanup before merge must be refused.
	_, err = Deliver(opts.RunOpts, DeliveryRequest{
		Action:       "cleanup-worktree",
		Confirmed:    true,
		Revision:     st.Revision,
		ExpectedHead: head,
		Base:         mainBranch,
	})
	require.ErrorContains(t, err, "先完成合并")

	// Invalid strategy refused.
	_, err = Deliver(opts.RunOpts, DeliveryRequest{
		Action:       "merge-local",
		Confirmed:    true,
		Revision:     st.Revision,
		ExpectedHead: head,
		Base:         mainBranch,
		Strategy:     "rebase",
	})
	require.ErrorContains(t, err, "strategy")

	// Execute squash merge-local.
	mergeSnap, err := Deliver(opts.RunOpts, DeliveryRequest{
		Action:       "merge-local",
		Confirmed:    true,
		Revision:     st.Revision,
		ExpectedHead: head,
		Base:         mainBranch,
		Strategy:     "squash",
		Title:        "feat(demo): squash deliver",
	})
	require.NoError(t, err)
	require.True(t, mergeSnap.Handoff.LocalMerge.AlreadyMerged)
	require.True(t, mergeSnap.Handoff.WorktreeCleanup.Eligible)
	st = loadFixtureState(t, wtFx)
	require.Equal(t, "merge-local", st.Delivery.Action)
	require.Equal(t, "squash", st.Delivery.Strategy)
	require.NotEmpty(t, st.Delivery.MergeSHA)
	// Handoff session preserved across merge-local!
	require.Len(t, st.Delivery.HandoffSessions, 1)

	// 3. Execute cleanup-worktree: migrates ledger to main repo & removes worktree + branch!
	writeFile(t, filepath.Join(wtFx.taskDir, "orchestrator.log"), "keep me across migration\n")
	cleanSnap, err := Deliver(opts.RunOpts, DeliveryRequest{
		Action:       "cleanup-worktree",
		Confirmed:    true,
		Revision:     st.Revision,
		ExpectedHead: head,
		Base:         mainBranch,
	})
	require.NoError(t, err)
	expectedMigrated := filepath.Join(mainFx.root, "docs", filepath.Base(mainFx.taskDir))
	require.Equal(t, expectedMigrated, cleanSnap.MigratedTaskDir)
	require.FileExists(t, filepath.Join(expectedMigrated, "orchestrator.log"))
	require.NoDirExists(t, wtDir)
	migratedState, err := state.Load(expectedMigrated)
	require.NoError(t, err)
	require.True(t, migratedState.Delivery.WorktreeCleaned)
	require.Len(t, migratedState.Delivery.HandoffSessions, 1)

	// 4. Post-merge archive view: base...HEAD is empty on main, so InspectDeliveryView,
	//    InspectDeliveryFileDiff, and InspectDeliveryTree automatically inspect merge-sha.
	require.True(t, cleanSnap.Handoff.WorktreeCleaned)
	require.Equal(t, "merged-commit", cleanSnap.Handoff.DiffMode)
	require.Equal(t, migratedState.Delivery.MergeSHA, cleanSnap.Handoff.DiffCommit)
	require.NotEmpty(t, cleanSnap.DiffFiles)
	require.Len(t, cleanSnap.RecentCommits, 1)

	mergedDiffPath := cleanSnap.DiffFiles[0].Path
	mergedFileDiff, err := InspectDeliveryFileDiff(context.Background(), expectedMigrated, mainFx.root, DeliveryRequest{
		Action: "file-diff",
		Path:   mergedDiffPath,
	})
	require.NoError(t, err)
	require.Equal(t, migratedState.Delivery.MergeSHA, mergedFileDiff.Commit)
	require.NotEmpty(t, mergedFileDiff.Diff)

	mergedTree, err := InspectDeliveryTree(context.Background(), expectedMigrated, mainFx.root, DeliveryRequest{
		Action: "tree",
		Root:   "worktree",
	})
	require.NoError(t, err)
	require.NotEmpty(t, mergedTree.Entries)

	// Error/invalid SHA edge cases for merge-sha helpers.
	require.Empty(t, resolveMergedCommitSHA(context.Background(), mainFx.root, &state.State{
		Delivery: &state.Delivery{MergeSHA: "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"},
	}))
	require.Empty(t, readSingleDeliveryCommit(context.Background(), mainFx.root, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"))
	badFiles, _, _ := readDeliveryCommitDiffSummary(context.Background(), mainFx.root, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", "")
	require.Empty(t, badFiles)
}

func TestV047MergeConflictsAndPushAndRunbookVariants(t *testing.T) {
	// Exercise conflict detection via merge-tree and generic remote push.
	fx := newGitFixture(t)
	bare := filepath.Join(t.TempDir(), "remote.git")
	gitCmd(t, t.TempDir(), "init", "--bare", bare)
	gitCmd(t, fx.root, "remote", "add", "origin", bare)
	opts := runOpts(fx, happyDrivers().set())
	summary, err := RunTask(opts)
	require.NoError(t, err)
	require.Equal(t, "completed", summary.Status)

	// Inspect non-github remote mode.
	snap, err := InspectDeliveryView(context.Background(), fx.taskDir, fx.root, "", nil)
	require.NoError(t, err)
	require.Equal(t, "remote", snap.Mode)
	require.Equal(t, "non-github", snap.RemoteStatus)

	// Push to bare remote without gh CLI!
	head := strings.TrimSpace(gitCmd(t, fx.root, "rev-parse", "HEAD"))
	st := loadFixtureState(t, fx)
	pushSnap, err := Deliver(opts.RunOpts, DeliveryRequest{
		Action:       "push",
		Confirmed:    true,
		Revision:     st.Revision,
		ExpectedHead: head,
	})
	require.NoError(t, err)
	require.Equal(t, head, pushSnap.Head)
	require.Equal(t, "push", loadFixtureState(t, fx).Delivery.Action)

	// Runbook variants: empty cwd, docs-or-config, backend service (yarn start), go.mod, pyproject.toml, Cargo.toml, Makefile, web-app.
	require.Equal(t, "none", buildDeliveryRunbook("", nil, nil, nil, nil).Source)
	docsRB := buildDeliveryRunbook(fx.root, nil, nil, []DeliveryDiffFile{{Path: "README.md", Status: "M"}}, nil)
	require.Equal(t, "docs-or-config", docsRB.Kind)
	require.Equal(t, "compact", docsRB.Scale)
	require.Empty(t, docsRB.Commands)

	// Pure backend Node service (no UI framework, has start/build/test) -> kind=service, scale=compact for small diff.
	yarnDir := t.TempDir()
	writeFile(t, filepath.Join(yarnDir, "yarn.lock"), "")
	writeFile(t, filepath.Join(yarnDir, "package.json"), `{"scripts":{"start":"node server.js","build":"tsc","test":"jest"}}`)
	rbSvc := buildDeliveryRunbook(yarnDir, nil, nil, []DeliveryDiffFile{{Path: "server.ts", Status: "M"}}, nil)
	require.Equal(t, "service", rbSvc.Kind)
	require.Equal(t, "compact", rbSvc.Scale)
	require.True(t, rbSvc.Commands[0].ServerCapable)
	require.Equal(t, "yarn run start", rbSvc.Commands[0].DisplayCommand)

	// Live acceptance server + web UI package.json -> kind=web-app, scale=full, deduplicates redundant dev.
	rbLive := buildDeliveryRunbook(yarnDir, nil, &contract.Spec{
		LiveAcceptance: &contract.LiveAcceptanceSpec{
			Server: &contract.LiveAcceptanceServer{Cmd: "yarn start", ReadyURL: "http://127.0.0.1:3000"},
		},
	}, []DeliveryDiffFile{{Path: "server.ts", Status: "M"}}, nil)
	require.Equal(t, "web-app", rbLive.Kind)
	require.Equal(t, "full", rbLive.Scale)
	require.Equal(t, "http://127.0.0.1:3000", rbLive.PreviewURL)
	require.Contains(t, rbLive.Source, "spec.live-acceptance")
	require.Contains(t, rbLive.Source, "package.json")

	// Go, Python, Rust, Makefile CLI/lib repos -> cli-or-lib, no preview URL.
	goDir := t.TempDir()
	writeFile(t, filepath.Join(goDir, "go.mod"), "module example.com/test\n")
	rbGo := buildDeliveryRunbook(goDir, &state.State{Workflow: &state.WorkflowState{Effective: "quick"}}, nil, nil, nil)
	require.Equal(t, "cli-or-lib", rbGo.Kind)
	require.Equal(t, "compact", rbGo.Scale)
	require.Equal(t, "go.mod", rbGo.Source)
	require.Empty(t, rbGo.PreviewURL)
	require.Len(t, rbGo.Commands, 2)

	pyDir := t.TempDir()
	writeFile(t, filepath.Join(pyDir, "pyproject.toml"), "[project]\nname='demo'\n")
	rbPy := buildDeliveryRunbook(pyDir, nil, nil, nil, nil)
	require.Equal(t, "cli-or-lib", rbPy.Kind)
	require.Equal(t, "pytest", rbPy.Commands[0].DisplayCommand)

	rsDir := t.TempDir()
	writeFile(t, filepath.Join(rsDir, "Cargo.toml"), "[package]\nname='demo'\n")
	rbRs := buildDeliveryRunbook(rsDir, nil, nil, nil, nil)
	require.Equal(t, "cli-or-lib", rbRs.Kind)
	require.Equal(t, "cargo build", rbRs.Commands[0].DisplayCommand)

	mkDir := t.TempDir()
	writeFile(t, filepath.Join(mkDir, "Makefile"), "test:\n\techo ok\n")
	rbMk := buildDeliveryRunbook(mkDir, nil, nil, nil, nil)
	require.Equal(t, "cli-or-lib", rbMk.Kind)
	require.Equal(t, "make test", rbMk.Commands[0].DisplayCommand)

	// Empty project with no manifests -> docs-or-config.
	require.Equal(t, "docs-or-config", buildDeliveryRunbook(t.TempDir(), nil, nil, nil, nil).Kind)

	// Web UI detected via devDependencies (even without vite in script text) + index.html fallback.
	depDir := t.TempDir()
	writeFile(t, filepath.Join(depDir, "package.json"), `{"scripts":{"dev":"node dev.js"},"devDependencies":{"next":"15.0.0"}}`)
	require.Equal(t, "web-app", buildDeliveryRunbook(depDir, nil, nil, nil, nil).Kind)
	idxDir := t.TempDir()
	writeFile(t, filepath.Join(idxDir, "index.html"), "<html></html>")
	writeFile(t, filepath.Join(idxDir, "package.json"), `{"scripts":{"dev":"node serve.js"}}`)
	require.Equal(t, "web-app", buildDeliveryRunbook(idxDir, nil, nil, nil, nil).Kind)

	// Real conflict detection test.
	conflictRepo := t.TempDir()
	gitCmd(t, conflictRepo, "init", "-b", "main")
	gitCmd(t, conflictRepo, "config", "user.email", "t@example.com")
	gitCmd(t, conflictRepo, "config", "user.name", "T")
	writeFile(t, filepath.Join(conflictRepo, "shared.txt"), "base\n")
	gitCmd(t, conflictRepo, "add", ".")
	gitCmd(t, conflictRepo, "commit", "-q", "-m", "base")
	gitCmd(t, conflictRepo, "checkout", "-b", "feat/c")
	writeFile(t, filepath.Join(conflictRepo, "shared.txt"), "feature\n")
	gitCmd(t, conflictRepo, "commit", "-am", "feat")
	gitCmd(t, conflictRepo, "checkout", "main")
	writeFile(t, filepath.Join(conflictRepo, "shared.txt"), "main-change\n")
	gitCmd(t, conflictRepo, "commit", "-am", "main")
	featHead := strings.TrimSpace(gitCmd(t, conflictRepo, "rev-parse", "feat/c"))
	conflicts, err := detectMergeConflicts(context.Background(), conflictRepo, "main", featHead)
	require.NoError(t, err)
	require.Contains(t, conflicts, "shared.txt")

	// GitHub remote without gh available reports gh-unavailable cleanly.
	ghRepo := t.TempDir()
	gitCmd(t, ghRepo, "init", "-b", "main")
	gitCmd(t, ghRepo, "config", "user.email", "t@example.com")
	gitCmd(t, ghRepo, "config", "user.name", "T")
	writeFile(t, filepath.Join(ghRepo, "a.txt"), "a\n")
	gitCmd(t, ghRepo, "add", ".")
	gitCmd(t, ghRepo, "commit", "-q", "-m", "init")
	gitCmd(t, ghRepo, "remote", "add", "origin", "https://github.com/example/demo.git")
	ghSnap, err := InspectDeliveryView(context.Background(), "", ghRepo, "", func(context.Context, string, ...string) (*DeliverySnapshot, error) {
		return nil, fmt.Errorf("gh not logged in")
	})
	require.NoError(t, err)
	require.Equal(t, "gh-unavailable", ghSnap.RemoteStatus)
	require.Equal(t, "github.com/example/demo", ghSnap.Repo)
}

func TestV047DeliveredCandidateTier3AndDraftOverride(t *testing.T) {
	fx, opts, f := deliveryFixture(t)
	// Missing confirmation/head/revision on remote and local delivery actions.
	_, err := Deliver(opts, DeliveryRequest{Action: "create"})
	require.ErrorContains(t, err, "require explicit confirmation")
	_, err = Deliver(opts, DeliveryRequest{Action: "push"})
	require.ErrorContains(t, err, "requires explicit confirmation")

	// Explicit Draft=true overrides non-draft endpoint.
	req := deliveryRequestFor(t, fx, f)
	draftTrue := true
	req.Draft = &draftTrue
	_, err = Deliver(opts, req)
	require.NoError(t, err)

	// Tier 3 final acceptance gate inside deliveredCandidate().
	c, err := CreateContext(Opts{TaskDir: fx.taskDir, Cwd: fx.root, Config: opts.Config, Drivers: opts.Drivers})
	require.NoError(t, err)
	require.NoError(t, c.deliveredCandidate())
	c.Spec.SystemJourneys = []contract.LiveJourney{{ID: "SJ1"}}
	c.State.FinalAcceptance = nil
	require.ErrorContains(t, c.deliveredCandidate(), "Tier 3")
	// Explicit audited human override admits delivery and appends a delivery-tier3-override inbox record.
	require.NoError(t, c.deliveredCandidateFor(true))
	require.NotEmpty(t, c.State.Inbox)
	require.Equal(t, "delivery-tier3-override", c.State.Inbox[len(c.State.Inbox)-1].(map[string]any)["action"])
}

func TestV047DeliveryHandoffHelpersCoverage(t *testing.T) {
	ctx := context.Background()
	nonGit := t.TempDir()

	// InspectDeliveryView: both fail -> returns ghErr; gh succeeds -> RemoteStatus="ok".
	_, err := InspectDeliveryView(ctx, "", nonGit, "", func(context.Context, string, ...string) (*DeliverySnapshot, error) {
		return nil, errors.New("gh failed")
	})
	require.ErrorContains(t, err, "gh failed")

	okSnap, err := InspectDeliveryView(ctx, "", nonGit, "", func(context.Context, string, ...string) (*DeliverySnapshot, error) {
		return &DeliverySnapshot{Mode: "github", Repo: "github.com/x/y", Head: "abc", Branch: "feat", Pulls: []PullRequest{}}, nil
	})
	require.NoError(t, err)
	require.Equal(t, "ok", okSnap.RemoteStatus)

	// inspectLocalDeliverySnapshot: detached HEAD + explicit headBranch override.
	detRepo := t.TempDir()
	gitCmd(t, detRepo, "init", "-b", "develop")
	gitCmd(t, detRepo, "config", "user.email", "t@example.com")
	gitCmd(t, detRepo, "config", "user.name", "T")
	writeFile(t, filepath.Join(detRepo, "f.txt"), "one\n")
	gitCmd(t, detRepo, "add", ".")
	gitCmd(t, detRepo, "commit", "-q", "-m", "init")
	gitCmd(t, detRepo, "checkout", "--detach", "HEAD")
	detSnap, err := inspectLocalDeliverySnapshot(ctx, detRepo, "custom-head")
	require.NoError(t, err)
	require.Equal(t, "HEAD", detSnap.LocalBranch)
	require.Equal(t, "custom-head", detSnap.Branch)

	// resolveDeliveryWorkspaceCwd, isLinkedWorktree, taskRelativePrefix, isTaskLedgerRelPath, resolveDeliveryBaseBranch.
	require.Equal(t, "/explicit/ws", resolveDeliveryWorkspaceCwd(ctx, nonGit, &state.State{Project: &state.ProjectIdentity{WorkspaceCwd: "/explicit/ws"}}))
	require.Equal(t, nonGit, resolveDeliveryWorkspaceCwd(ctx, nonGit, nil))
	require.False(t, isLinkedWorktree("", nonGit))
	require.True(t, isLinkedWorktree("/nonexistent/a", "/nonexistent/b"))
	require.Equal(t, "", taskRelativePrefix(nonGit, filepath.Dir(nonGit)))
	require.False(t, isTaskLedgerRelPath("docs/a/spec.md", ""))
	require.Equal(t, "release", resolveDeliveryBaseBranch(ctx, detRepo, detRepo, "", "", &state.State{Delivery: &state.Delivery{Base: "release"}}))
	require.Equal(t, "defbase", resolveDeliveryBaseBranch(ctx, detRepo, detRepo, "defbase", "", nil))
	require.Equal(t, "main", resolveDeliveryBaseBranch(ctx, detRepo, detRepo, "", "", nil))

	// Stub deliveryGit to cover readFilteredStatus / readDeliveryCommits / readDeliveryDiffSummary edge lines.
	origGit := deliveryGit
	t.Cleanup(func() { deliveryGit = origGit })
	deliveryGit = func(_ context.Context, _ string, args ...string) (string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(joined, "status --porcelain"):
			return "x\nR  old.txt -> new.txt\n M src/app.ts\n?? docs/t/a.md\n", nil
		case strings.HasPrefix(joined, "rev-list --count"):
			return "", errors.New("no base")
		case strings.HasPrefix(joined, "log "):
			return "malformed\nabc123\tsubject\t2026-01-01T00:00:00Z\n", nil
		case strings.HasPrefix(joined, "diff --name-status"):
			return "bad\nM\tdocs/t/a.md\nM\tsrc/app.ts\n", nil
		case strings.HasPrefix(joined, "diff --numstat"):
			return "bad\n4\t2\tsrc/app.ts\n", nil
		}
		return "", errors.New("unexpected")
	}
	dirty, ledgerCnt := readFilteredStatus(ctx, detRepo, "docs/t")
	require.Len(t, dirty, 2)
	require.Equal(t, 1, ledgerCnt)
	commits, ahead := readDeliveryCommits(ctx, detRepo, "main")
	require.Equal(t, 0, ahead)
	require.Len(t, commits, 1)
	dFiles, ins, del := readDeliveryDiffSummary(ctx, detRepo, "main", "docs/t")
	require.Len(t, dFiles, 1)
	require.Equal(t, 4, ins)
	require.Equal(t, 2, del)

	// readDeliveryCommits log error branch.
	deliveryGit = func(_ context.Context, _ string, _ ...string) (string, error) {
		return "", errors.New("git log failed")
	}
	emptyCommits, _ := readDeliveryCommits(ctx, detRepo, "main")
	require.Empty(t, emptyCommits)
	deliveryGit = origGit

	// buildDeliveryRunbook (npm default PM + duplicate preview kind skip + empty rawCmd guard).
	npmDir := t.TempDir()
	writeFile(t, filepath.Join(npmDir, "package.json"), `{"scripts":{"dev":"vite","build":"vite build","preview":"vite preview","test":"vitest"}}`)
	rb := buildDeliveryRunbook(npmDir, nil, &contract.Spec{
		LiveAcceptance: &contract.LiveAcceptanceSpec{
			Server: &contract.LiveAcceptanceServer{Cmd: "npm run preview", ReadyURL: "http://127.0.0.1:4173"},
		},
	}, nil, nil)
	require.Equal(t, "npm", detectNodePackageManager(npmDir))
	require.Contains(t, rb.Source, "spec.live-acceptance+package.json")
	require.Equal(t, "http://127.0.0.1:5173", expandRunbookPortPlaceholder("http://127.0.0.1:${PORT}", "npm run dev -- --port ${PORT}"))
	require.Equal(t, "http://127.0.0.1:4173", expandRunbookPortPlaceholder("http://127.0.0.1:$PORT", "vite preview"))
	require.Equal(t, "http://127.0.0.1:3000", expandRunbookPortPlaceholder("http://127.0.0.1:${PORT}", "node server.js"))

	// Strategy A: other historical Flywheel task ledger in main repo is ignored, while non-ledger docs/ files still block!
	otherLedgerDir := t.TempDir()
	writeFile(t, filepath.Join(otherLedgerDir, "docs", "old-task", "state.json"), "{}")
	require.True(t, isOtherFlywheelLedgerPath(otherLedgerDir, "docs/old-task/retro.md"))
	require.False(t, isOtherFlywheelLedgerPath(otherLedgerDir, "README.md"))
	require.False(t, isOtherFlywheelLedgerPath(otherLedgerDir, "docs/"))
	require.False(t, isOtherFlywheelLedgerPath(otherLedgerDir, "docs/regular-doc/guide.md"))

	// readFilteredStatus also excludes sibling Flywheel task ledgers so archived main-repo views
	// do not misreport other tasks' ledger artifacts as uncommitted business changes.
	deliveryGit = func(_ context.Context, _ string, args ...string) (string, error) {
		if strings.HasPrefix(strings.Join(args, " "), "status --porcelain") {
			return "?? docs/current/state.json\n?? docs/old-task/retro.md\n M docs/regular-doc/guide.md\n", nil
		}
		return "", errors.New("unexpected")
	}
	filteredDirty, filteredLedgers := readFilteredStatus(ctx, otherLedgerDir, "docs/current")
	require.Equal(t, []string{"M docs/regular-doc/guide.md"}, filteredDirty)
	require.Equal(t, 2, filteredLedgers)
	deliveryGit = origGit

	// buildDeliveryVerification all status variants + Tier3Blocked parity with finalAcceptanceSatisfied.
	defCfg := config.Default()
	vPassed := buildDeliveryVerification(&state.State{
		Milestones:      map[string]state.MilestoneState{"M01": {Status: "closed"}, "M02": {Status: "completed"}},
		FinalAcceptance: &state.FinalAcceptanceState{Status: "completed"},
	}, &contract.Spec{Requirements: []contract.Requirement{{ID: "R1"}}}, &defCfg, "")
	require.Equal(t, "passed", vPassed.Tier3Status)
	require.Equal(t, 2, vPassed.MilestonesPassed)
	vPending := buildDeliveryVerification(&state.State{FinalAcceptance: &state.FinalAcceptanceState{Status: "pending"}}, nil, nil, "")
	require.Equal(t, "pending", vPending.Tier3Status)
	vFailed := buildDeliveryVerification(&state.State{FinalAcceptance: &state.FinalAcceptanceState{Status: "failed"}}, nil, nil, "")
	require.Equal(t, "skipped", vFailed.Tier3Status)
	vNoFA := buildDeliveryVerification(&state.State{}, &contract.Spec{SystemJourneys: []contract.LiveJourney{{ID: "SJ1"}}}, &defCfg, "")
	require.Equal(t, "skipped", vNoFA.Tier3Status)
	require.True(t, vNoFA.Tier3Blocked)

	// computeLocalMergePreflight branches.
	require.NotEmpty(t, computeLocalMergePreflight(ctx, "", "", "", "", "", "", false, nil, nil).BlockedReason)
	sameBr := computeLocalMergePreflight(ctx, detRepo, detRepo, "", "main", "main", "abc", false, nil, nil)
	require.True(t, sameBr.AlreadyMerged)

	// Ancestor already merged + dirty target + ignored other Flywheel ledger + wrong target branch + conflict error + conflict detected.
	mRepo := t.TempDir()
	gitCmd(t, mRepo, "init", "-b", "main")
	gitCmd(t, mRepo, "config", "user.email", "t@example.com")
	gitCmd(t, mRepo, "config", "user.name", "T")
	writeFile(t, filepath.Join(mRepo, "shared.txt"), "base\n")
	gitCmd(t, mRepo, "add", ".")
	gitCmd(t, mRepo, "commit", "-q", "-m", "base")
	baseHead := strings.TrimSpace(gitCmd(t, mRepo, "rev-parse", "HEAD"))
	// workspaceCwd == "" falls back to cwd and hits merge-base --is-ancestor.
	ancPF := computeLocalMergePreflight(ctx, "", mRepo, "", "main", "feat/x", baseHead, true, nil, nil)
	require.True(t, ancPF.AlreadyMerged)

	// Feature branch with conflict against main.
	gitCmd(t, mRepo, "checkout", "-b", "feat/div")
	writeFile(t, filepath.Join(mRepo, "shared.txt"), "feat-val\n")
	gitCmd(t, mRepo, "commit", "-am", "feat")
	divHead := strings.TrimSpace(gitCmd(t, mRepo, "rev-parse", "HEAD"))
	gitCmd(t, mRepo, "checkout", "main")
	writeFile(t, filepath.Join(mRepo, "shared.txt"), "main-val\n")
	gitCmd(t, mRepo, "commit", "-am", "main")

	// Historical Flywheel ledger in main repo is ignored (Strategy A) and counted in IgnoredMainLedgerCount.
	writeFile(t, filepath.Join(mRepo, "docs", "old-run", "state.json"), "{}\n")
	writeFile(t, filepath.Join(mRepo, "docs", "old-run", "orchestrator.log"), "log\n")
	ledPF := computeLocalMergePreflight(ctx, mRepo, mRepo, "", "main", "feat/div", divHead, true, nil, map[string]bool{"shared.txt": true})
	require.True(t, ledPF.TargetBranchClean)
	require.Equal(t, 2, ledPF.IgnoredMainLedgerCount)
	require.NoError(t, os.RemoveAll(filepath.Join(mRepo, "docs")))

	// Dirty target business file still blocks preflight.
	writeFile(t, filepath.Join(mRepo, "dirty.txt"), "dirty\n")
	dirtyPF := computeLocalMergePreflight(ctx, mRepo, mRepo, "", "main", "feat/div", divHead, true, nil, nil)
	require.False(t, dirtyPF.TargetBranchClean)
	require.Contains(t, dirtyPF.BlockedReason, "未提交业务改动")
	require.NoError(t, os.Remove(filepath.Join(mRepo, "dirty.txt")))

	// Wrong checked out branch in target blocks worktree merge.
	gitCmd(t, mRepo, "checkout", "-b", "other")
	wrongBrPF := computeLocalMergePreflight(ctx, mRepo, mRepo, "", "main", "feat/div", divHead, true, nil, nil)
	require.Contains(t, wrongBrPF.BlockedReason, "而非目标分支")
	gitCmd(t, mRepo, "checkout", "main")

	// Conflict detected via real merge-tree.
	confPF := computeLocalMergePreflight(ctx, mRepo, mRepo, "", "main", "feat/div", divHead, true, nil, nil)
	require.True(t, confPF.ConflictDetected)
	require.Contains(t, confPF.ConflictFiles, "shared.txt")

	// detectMergeConflicts watchdog timeout / exit-1-no-files error + computeLocalMergePreflight conflictErr branch.
	origWD := deliveryWatchdogRun
	t.Cleanup(func() { deliveryWatchdogRun = origWD })
	deliveryWatchdogRun = func(string, []string, watchdog.Opts) watchdog.Result {
		return watchdog.Result{TimedOut: true}
	}
	errPF := computeLocalMergePreflight(ctx, mRepo, mRepo, "", "main", "feat/div", divHead, true, nil, nil)
	require.Contains(t, errPF.BlockedReason, "无法完成合并冲突预检")

	exitOne := 1
	deliveryWatchdogRun = func(string, []string, watchdog.Opts) watchdog.Result {
		return watchdog.Result{ExitCode: &exitOne, Stdout: "tree-oid\nCONFLICT (content)\n", Stderr: "merge-tree err"}
	}
	_, err = detectMergeConflicts(ctx, mRepo, "main", divHead)
	require.ErrorContains(t, err, "合并预检失败")
	deliveryWatchdogRun = origWD

	// computeWorktreeCleanupPreflight: !isWorktree and !cleanBusiness.
	require.Contains(t, computeWorktreeCleanupPreflight("", mRepo, mRepo, false, true, true, true).BlockedReason, "没有独立的临时 Worktree")
	require.Contains(t, computeWorktreeCleanupPreflight("", mRepo, mRepo, true, false, true, true).BlockedReason, "未提交的业务代码改动")

	// InspectDeliveryFileDiff: git error & truncation.
	_, err = InspectDeliveryFileDiff(ctx, "", mRepo, DeliveryRequest{Path: "shared.txt", Base: "no-such-branch"})
	require.Error(t, err)
	origMaxDiff := deliveryMaxDiffBytes
	t.Cleanup(func() { deliveryMaxDiffBytes = origMaxDiff })
	deliveryMaxDiffBytes = 10
	truncDiff, err := InspectDeliveryFileDiff(ctx, "", mRepo, DeliveryRequest{Path: "shared.txt", Commit: divHead})
	require.NoError(t, err)
	require.True(t, truncDiff.Truncated)
	deliveryMaxDiffBytes = origMaxDiff

	// InspectDeliveryTree: empty root default, EvalSymlinks fail, ReadDir fail (file as dir), truncation.
	origMaxTree := deliveryMaxTreeItems
	t.Cleanup(func() { deliveryMaxTreeItems = origMaxTree })
	deliveryMaxTreeItems = 1
	writeFile(t, filepath.Join(mRepo, "z-extra.txt"), "z\n")
	tRes, err := InspectDeliveryTree(ctx, "", mRepo, DeliveryRequest{})
	require.NoError(t, err)
	require.Equal(t, "worktree", tRes.Root)
	require.True(t, tRes.Truncated)
	deliveryMaxTreeItems = origMaxTree

	_, err = InspectDeliveryTree(ctx, "", filepath.Join(nonGit, "missing"), DeliveryRequest{Root: "worktree"})
	require.ErrorContains(t, err, "resolve tree root")
	_, err = InspectDeliveryTree(ctx, "", mRepo, DeliveryRequest{Root: "worktree", Dir: "shared.txt"})
	require.Error(t, err)
}

func TestV047DeliveryLocalEdgeAndFaultBranches(t *testing.T) {
	ctx := context.Background()
	t.Setenv("FLYWHEEL_RUNS_DIR", filepath.Join(t.TempDir(), "runs"))

	// 1. deliverRecordHandoff faults: lease held, missing state, inspect fail, 50-item cap + CreatedAt, save fail.
	fx := newGitFixture(t)
	opts := runOpts(fx, happyDrivers().set())
	_, err := RunTask(opts)
	require.NoError(t, err)

	release, err := AcquireRunLease(fx.taskDir)
	require.NoError(t, err)
	_, err = Deliver(opts.RunOpts, DeliveryRequest{
		Action:         "record-handoff",
		HandoffSession: &state.DeliveryHandoffSession{SessionID: "s1", Intent: "preview", Title: "t1"},
	})
	release()
	require.Error(t, err)

	emptyDir := t.TempDir()
	_, err = Deliver(RunOpts{TaskDir: emptyDir, Cwd: fx.root}, DeliveryRequest{
		Action:         "record-handoff",
		HandoffSession: &state.DeliveryHandoffSession{SessionID: "s1", Intent: "preview", Title: "t1"},
	})
	require.Error(t, err)

	_, err = Deliver(RunOpts{TaskDir: fx.taskDir, Cwd: t.TempDir()}, DeliveryRequest{
		Action:         "record-handoff",
		HandoffSession: &state.DeliveryHandoffSession{SessionID: "s1", Intent: "preview", Title: "t1"},
	})
	require.Error(t, err)

	// Fill 50 sessions then append 51st with explicit CreatedAt.
	st := loadFixtureState(t, fx)
	sessions := make([]state.DeliveryHandoffSession, 50)
	for i := range sessions {
		sessions[i] = state.DeliveryHandoffSession{SessionID: fmt.Sprintf("old-%d", i), Intent: "preview", Title: "old", CreatedAt: "2026-12-01T00:00:00Z"}
	}
	st.Delivery = &state.Delivery{Base: "main", Action: "record-handoff", Repo: "local", Head: "h", Branch: "b", Status: "confirmed", At: state.NowISO(), HandoffSessions: sessions}
	_, err = state.Save(fx.taskDir, st, nil)
	require.NoError(t, err)
	_, err = Deliver(opts.RunOpts, DeliveryRequest{
		Action: "record-handoff",
		HandoffSession: &state.DeliveryHandoffSession{
			SessionID: "new-51", Intent: "custom", Title: "fifty-one", CreatedAt: "2026-12-01T00:00:00Z",
		},
	})
	require.NoError(t, err)
	st = loadFixtureState(t, fx)
	require.Len(t, st.Delivery.HandoffSessions, 50)
	require.Equal(t, "old-1", st.Delivery.HandoffSessions[0].SessionID)

	// Save failure via tmp blocker dir.
	blocker := state.StateFile(fx.taskDir) + fmt.Sprintf(".tmp-%d", os.Getpid())
	require.NoError(t, os.Mkdir(blocker, 0700))
	_, err = Deliver(opts.RunOpts, DeliveryRequest{
		Action:         "record-handoff",
		HandoffSession: &state.DeliveryHandoffSession{SessionID: "fail-save", Intent: "preview", Title: "fail"},
	})
	require.NoError(t, os.Remove(blocker))
	require.Error(t, err)

	// 2. deliverPush edge & fault branches using deliveryGit stub.
	c, err := CreateContext(Opts{TaskDir: fx.taskDir, Cwd: fx.root, Config: opts.Config, Drivers: opts.Drivers})
	require.NoError(t, err)
	head := strings.TrimSpace(gitCmd(t, fx.root, "rev-parse", "HEAD"))
	origGit := deliveryGit
	t.Cleanup(func() { deliveryGit = origGit })

	// rev-parse fail
	deliveryGit = func(context.Context, string, ...string) (string, error) { return "", errors.New("rev-parse err") }
	_, err = deliverPush(ctx, c, DeliveryRequest{ExpectedHead: head})
	require.ErrorContains(t, err, "rev-parse err")

	// head mismatch
	deliveryGit = func(context.Context, string, ...string) (string, error) { return "other-head\n", nil }
	_, err = deliverPush(ctx, c, DeliveryRequest{ExpectedHead: head})
	require.ErrorContains(t, err, "local HEAD changed")

	// detached HEAD
	deliveryGit = func(_ context.Context, _ string, args ...string) (string, error) {
		if args[0] == "rev-parse" {
			return head + "\n", nil
		}
		return "", errors.New("detached")
	}
	_, err = deliverPush(ctx, c, DeliveryRequest{ExpectedHead: head})
	require.ErrorContains(t, err, "detached HEAD")

	// missing origin + HeadBranch override
	deliveryGit = func(_ context.Context, _ string, args ...string) (string, error) {
		switch args[0] {
		case "rev-parse":
			return head + "\n", nil
		case "symbolic-ref":
			return "feat\n", nil
		case "remote":
			return "", errors.New("no origin")
		}
		return "", nil
	}
	_, err = deliverPush(ctx, c, DeliveryRequest{ExpectedHead: head, HeadBranch: "custom-br"})
	require.ErrorContains(t, err, "origin remote is not configured")

	// GitHub remote label + push failure -> failDeliveryOperation
	deliveryGit = func(_ context.Context, _ string, args ...string) (string, error) {
		switch args[0] {
		case "rev-parse":
			return head + "\n", nil
		case "symbolic-ref":
			return "feat\n", nil
		case "remote":
			return "https://github.com/org/repo.git\n", nil
		default:
			return "", errors.New("push rejected")
		}
	}
	_, err = deliverPush(ctx, c, DeliveryRequest{ExpectedHead: head, Base: "main"})
	require.ErrorContains(t, err, "push rejected")
	require.Equal(t, "unknown", loadFixtureState(t, fx).Delivery.Status)

	// Push succeeds, c.save() fails via blocker.
	c, err = CreateContext(Opts{TaskDir: fx.taskDir, Cwd: fx.root, Config: opts.Config, Drivers: opts.Drivers})
	require.NoError(t, err)
	deliveryGit = func(_ context.Context, _ string, args ...string) (string, error) {
		switch args[0] {
		case "rev-parse":
			return head + "\n", nil
		case "symbolic-ref":
			return "feat\n", nil
		case "remote":
			return "https://github.com/org/repo.git\n", nil
		default:
			return "ok\n", nil
		}
	}
	require.NoError(t, os.Mkdir(blocker, 0700))
	_, err = deliverPush(ctx, c, DeliveryRequest{ExpectedHead: head, Base: "main"})
	require.NoError(t, os.Remove(blocker))
	require.Error(t, err)
	deliveryGit = origGit

	// 3. deliverMergeLocal edge & fault branches.
	c, err = CreateContext(Opts{TaskDir: fx.taskDir, Cwd: fx.root, Config: opts.Config, Drivers: opts.Drivers})
	require.NoError(t, err)

	deliveryGit = func(context.Context, string, ...string) (string, error) { return "", errors.New("rev err") }
	_, err = deliverMergeLocal(ctx, c, DeliveryRequest{ExpectedHead: head})
	require.ErrorContains(t, err, "rev err")

	deliveryGit = func(context.Context, string, ...string) (string, error) { return "wrong\n", nil }
	_, err = deliverMergeLocal(ctx, c, DeliveryRequest{ExpectedHead: head})
	require.ErrorContains(t, err, "local HEAD changed")

	deliveryGit = func(_ context.Context, _ string, args ...string) (string, error) {
		if args[0] == "rev-parse" {
			return head + "\n", nil
		}
		return "", errors.New("detached")
	}
	_, err = deliverMergeLocal(ctx, c, DeliveryRequest{ExpectedHead: head})
	require.ErrorContains(t, err, "detached HEAD")
	deliveryGit = origGit

	// Non-worktree on same branch as base.
	curBr := strings.TrimSpace(gitCmd(t, fx.root, "symbolic-ref", "--short", "HEAD"))
	_, err = deliverMergeLocal(ctx, c, DeliveryRequest{ExpectedHead: head, Base: curBr})
	require.ErrorContains(t, err, "already on target branch")

	// Non-worktree ff-only and merge (--no-ff) + AlreadyMerged + conflict + dirty + checkout/merge/rev-parse/save faults.
	ffRepo := newGitFixture(t)
	baseBr := strings.TrimSpace(gitCmd(t, ffRepo.root, "symbolic-ref", "--short", "HEAD"))
	gitCmd(t, ffRepo.root, "checkout", "-b", "feat/ff")
	ffOpts := runOpts(ffRepo, happyDrivers().set())
	_, err = RunTask(ffOpts)
	require.NoError(t, err)
	// Commit tracked ledger files from the fixture so git checkout baseBr does not refuse to overwrite them.
	gitCmd(t, ffRepo.root, "add", "docs")
	gitCmd(t, ffRepo.root, "commit", "-q", "-m", "chore: commit fixture ledger")
	ffHead := strings.TrimSpace(gitCmd(t, ffRepo.root, "rev-parse", "HEAD"))
	ffC, err := CreateContext(Opts{TaskDir: ffRepo.taskDir, Cwd: ffRepo.root, Config: ffOpts.Config, Drivers: ffOpts.Drivers})
	require.NoError(t, err)

	// Dirty target -> !pf.Eligible
	writeFile(t, filepath.Join(ffRepo.root, "dirty-untracked.txt"), "x\n")
	_, err = deliverMergeLocal(ctx, ffC, DeliveryRequest{ExpectedHead: ffHead, Base: baseBr, Strategy: "ff-only"})
	require.NoError(t, os.Remove(filepath.Join(ffRepo.root, "dirty-untracked.txt")))
	require.ErrorContains(t, err, "未提交业务改动")

	// Checkout fail -> failDeliveryOperation
	deliveryGit = func(c2 context.Context, dir string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "checkout" {
			return "", errors.New("checkout fail")
		}
		return origGit(c2, dir, args...)
	}
	_, err = deliverMergeLocal(ctx, ffC, DeliveryRequest{ExpectedHead: ffHead, Base: baseBr, Strategy: "ff-only"})
	require.ErrorContains(t, err, "checkout fail")

	// Merge fail -> failDeliveryOperation
	ffC, err = CreateContext(Opts{TaskDir: ffRepo.taskDir, Cwd: ffRepo.root, Config: ffOpts.Config, Drivers: ffOpts.Drivers})
	require.NoError(t, err)
	deliveryGit = func(c2 context.Context, dir string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "checkout" {
			return "", nil
		}
		if len(args) > 0 && args[0] == "merge" {
			return "", errors.New("merge fail")
		}
		return origGit(c2, dir, args...)
	}
	_, err = deliverMergeLocal(ctx, ffC, DeliveryRequest{ExpectedHead: ffHead, Base: baseBr, Strategy: "merge"})
	require.ErrorContains(t, err, "merge fail")

	// Post-merge rev-parse fail -> failDeliveryOperation
	ffC, err = CreateContext(Opts{TaskDir: ffRepo.taskDir, Cwd: ffRepo.root, Config: ffOpts.Config, Drivers: ffOpts.Drivers})
	require.NoError(t, err)
	revCalls := 0
	deliveryGit = func(c2 context.Context, dir string, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "rev-parse" && args[1] == "HEAD" {
			revCalls++
			if revCalls >= 2 {
				return "", errors.New("post-merge rev-parse fail")
			}
		}
		if len(args) > 0 && (args[0] == "checkout" || args[0] == "merge") {
			return "", nil
		}
		return origGit(c2, dir, args...)
	}
	_, err = deliverMergeLocal(ctx, ffC, DeliveryRequest{ExpectedHead: ffHead, Base: baseBr, Strategy: "ff-only"})
	require.ErrorContains(t, err, "post-merge rev-parse fail")

	// Post-merge c.save() fail.
	ffC, err = CreateContext(Opts{TaskDir: ffRepo.taskDir, Cwd: ffRepo.root, Config: ffOpts.Config, Drivers: ffOpts.Drivers})
	require.NoError(t, err)
	ffBlocker := state.StateFile(ffRepo.taskDir) + fmt.Sprintf(".tmp-%d", os.Getpid())
	deliveryGit = func(c2 context.Context, dir string, args ...string) (string, error) {
		if len(args) > 0 && (args[0] == "checkout" || args[0] == "merge") {
			return "", nil
		}
		return origGit(c2, dir, args...)
	}
	require.NoError(t, os.Mkdir(ffBlocker, 0700))
	_, err = deliverMergeLocal(ctx, ffC, DeliveryRequest{ExpectedHead: ffHead, Base: baseBr, Strategy: "ff-only"})
	require.NoError(t, os.Remove(ffBlocker))
	require.Error(t, err)
	deliveryGit = origGit

	// Real ff-only merge + subsequent AlreadyMerged short-circuit!
	// Reset tracked state.json modified by prior simulated failure sub-cases.
	gitCmd(t, ffRepo.root, "checkout", "--", "docs/minitask/state.json")
	ffC, err = CreateContext(Opts{TaskDir: ffRepo.taskDir, Cwd: ffRepo.root, Config: ffOpts.Config, Drivers: ffOpts.Drivers})
	require.NoError(t, err)
	_, err = deliverMergeLocal(ctx, ffC, DeliveryRequest{ExpectedHead: ffHead, Base: baseBr, Strategy: "ff-only"})
	require.NoError(t, err)
	// Switch back to feat/ff; now feat/ff is an ancestor of baseBr -> hits pf.AlreadyMerged!
	gitCmd(t, ffRepo.root, "checkout", "--", "docs/minitask/state.json")
	gitCmd(t, ffRepo.root, "checkout", "feat/ff")
	ffC, err = CreateContext(Opts{TaskDir: ffRepo.taskDir, Cwd: ffRepo.root, Config: ffOpts.Config, Drivers: ffOpts.Drivers})
	require.NoError(t, err)
	alreadySnap, err := deliverMergeLocal(ctx, ffC, DeliveryRequest{ExpectedHead: ffHead, Base: baseBr, Strategy: "ff-only"})
	require.NoError(t, err)
	require.True(t, alreadySnap.Handoff.LocalMerge.AlreadyMerged)

	// Real --no-ff merge AND conflict path in deliverMergeLocal.
	gitCmd(t, ffRepo.root, "checkout", baseBr)
	gitCmd(t, ffRepo.root, "checkout", "-b", "feat/noff")
	writeFile(t, filepath.Join(ffRepo.root, "noff.txt"), "noff\n")
	gitCmd(t, ffRepo.root, "add", "noff.txt")
	gitCmd(t, ffRepo.root, "commit", "-q", "-m", "feat: noff")
	noffHead := strings.TrimSpace(gitCmd(t, ffRepo.root, "rev-parse", "HEAD"))
	ffC, err = CreateContext(Opts{TaskDir: ffRepo.taskDir, Cwd: ffRepo.root, Config: ffOpts.Config, Drivers: ffOpts.Drivers})
	require.NoError(t, err)
	_, err = deliverMergeLocal(ctx, ffC, DeliveryRequest{ExpectedHead: noffHead, Base: baseBr, Strategy: "merge"})
	require.NoError(t, err)

	// Conflict path in deliverMergeLocal.
	gitCmd(t, ffRepo.root, "checkout", "--", "docs/minitask/state.json")
	gitCmd(t, ffRepo.root, "checkout", "-b", "feat/conf")
	writeFile(t, filepath.Join(ffRepo.root, "noff.txt"), "from-feat\n")
	gitCmd(t, ffRepo.root, "commit", "-am", "feat conflict")
	confHead := strings.TrimSpace(gitCmd(t, ffRepo.root, "rev-parse", "HEAD"))
	gitCmd(t, ffRepo.root, "checkout", baseBr)
	writeFile(t, filepath.Join(ffRepo.root, "noff.txt"), "from-base\n")
	gitCmd(t, ffRepo.root, "commit", "-am", "base conflict")
	gitCmd(t, ffRepo.root, "checkout", "feat/conf")
	ffC, err = CreateContext(Opts{TaskDir: ffRepo.taskDir, Cwd: ffRepo.root, Config: ffOpts.Config, Drivers: ffOpts.Drivers})
	require.NoError(t, err)
	confSnap, err := deliverMergeLocal(ctx, ffC, DeliveryRequest{ExpectedHead: confHead, Base: baseBr, Strategy: "squash"})
	require.ErrorContains(t, err, "conflicts detected")
	require.NotNil(t, confSnap)
	require.Contains(t, confSnap.Conflicts, "noff.txt")

	// 4. deliverCleanupWorktree fault branches & MigrateLedgerOnCleanup=false.
	mainFx := newGitFixture(t)
	mBr := strings.TrimSpace(gitCmd(t, mainFx.root, "symbolic-ref", "--short", "HEAD"))
	wtDir := filepath.Join(t.TempDir(), "wt-clean-faults")
	gitCmd(t, mainFx.root, "worktree", "add", "-b", "feat/clean-faults", wtDir)
	t.Cleanup(func() {
		_, _ = origGit(ctx, mainFx.root, "worktree", "remove", "--force", wtDir)
	})
	wtFx := mainFx
	wtFx.root = wtDir
	wtFx.taskDir = filepath.Join(wtDir, "docs", filepath.Base(mainFx.taskDir))
	wtOpts := runOpts(wtFx, happyDrivers().set())
	_, err = RunTask(wtOpts)
	require.NoError(t, err)
	wtHead := strings.TrimSpace(gitCmd(t, wtDir, "rev-parse", "HEAD"))
	// Squash-merge so AlreadyMerged becomes true.
	_, err = Deliver(wtOpts.RunOpts, DeliveryRequest{
		Action: "merge-local", Confirmed: true, Revision: loadFixtureState(t, wtFx).Revision,
		ExpectedHead: wtHead, Base: mBr, Strategy: "squash",
	})
	require.NoError(t, err)

	wtC, err := CreateContext(Opts{TaskDir: wtFx.taskDir, Cwd: wtDir, Config: wtOpts.Config, Drivers: wtOpts.Drivers})
	require.NoError(t, err)

	// rev-parse fail, head mismatch, detached HEAD.
	deliveryGit = func(context.Context, string, ...string) (string, error) { return "", errors.New("rev fail") }
	_, err = deliverCleanupWorktree(ctx, wtC, DeliveryRequest{ExpectedHead: wtHead})
	require.ErrorContains(t, err, "rev fail")
	deliveryGit = func(context.Context, string, ...string) (string, error) { return "other\n", nil }
	_, err = deliverCleanupWorktree(ctx, wtC, DeliveryRequest{ExpectedHead: wtHead})
	require.ErrorContains(t, err, "local HEAD changed")
	deliveryGit = func(_ context.Context, _ string, args ...string) (string, error) {
		if args[0] == "rev-parse" {
			return wtHead + "\n", nil
		}
		return "", errors.New("detached")
	}
	_, err = deliverCleanupWorktree(ctx, wtC, DeliveryRequest{ExpectedHead: wtHead})
	require.ErrorContains(t, err, "detached HEAD")
	deliveryGit = origGit

	// migrateLedgerDir error (put a file blocking the ledger target path) + Project == nil.
	ledgerTarget := filepath.Join(mainFx.root, "docs", filepath.Base(mainFx.taskDir))
	require.NoError(t, os.RemoveAll(ledgerTarget))
	writeFile(t, ledgerTarget, "file-blocker")
	wtC.State.Project = nil
	_, err = deliverCleanupWorktree(ctx, wtC, DeliveryRequest{ExpectedHead: wtHead, Base: mBr})
	require.ErrorContains(t, err, "migrate task ledger")
	require.NoError(t, os.Remove(ledgerTarget))

	// state.Save error in migrated ledger dir.
	wtC, err = CreateContext(Opts{TaskDir: wtFx.taskDir, Cwd: wtDir, Config: wtOpts.Config, Drivers: wtOpts.Drivers})
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(ledgerTarget, 0755))
	migBlocker := state.StateFile(ledgerTarget) + fmt.Sprintf(".tmp-%d", os.Getpid())
	require.NoError(t, os.Mkdir(migBlocker, 0700))
	_, err = deliverCleanupWorktree(ctx, wtC, DeliveryRequest{ExpectedHead: wtHead, Base: mBr})
	require.NoError(t, os.RemoveAll(ledgerTarget))
	require.ErrorContains(t, err, "persist migrated ledger state")

	// MigrateLedgerOnCleanup=false -> c.save() failure, then worktree remove failure, then InspectDeliveryView failure.
	migrateFalse := false
	wtOptsNoMig := wtOpts
	cfgCopy := *wtOpts.Config
	cfgCopy.Delivery = config.DeliveryConfig{Endpoint: "local", LocalMergeStrategy: "squash", MigrateLedgerOnCleanup: &migrateFalse}
	wtOptsNoMig.Config = &cfgCopy
	wtC, err = CreateContext(Opts{TaskDir: wtFx.taskDir, Cwd: wtDir, Config: wtOptsNoMig.Config, Drivers: wtOptsNoMig.Drivers})
	require.NoError(t, err)
	wtBlocker := state.StateFile(wtFx.taskDir) + fmt.Sprintf(".tmp-%d", os.Getpid())
	require.NoError(t, os.Mkdir(wtBlocker, 0700))
	_, err = deliverCleanupWorktree(ctx, wtC, DeliveryRequest{ExpectedHead: wtHead, Base: mBr})
	require.NoError(t, os.Remove(wtBlocker))
	require.Error(t, err)

	// worktree remove failure (with non-nil Project to cover the else branch).
	wtC, err = CreateContext(Opts{TaskDir: wtFx.taskDir, Cwd: wtDir, Config: wtOptsNoMig.Config, Drivers: wtOptsNoMig.Drivers})
	require.NoError(t, err)
	wtC.State.Delivery.Action = "merge-local"
	wtC.State.Project = &state.ProjectIdentity{Cwd: wtDir}
	deliveryGit = func(c2 context.Context, dir string, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "worktree" && args[1] == "remove" {
			return "", errors.New("remove fail")
		}
		return origGit(c2, dir, args...)
	}
	_, err = deliverCleanupWorktree(ctx, wtC, DeliveryRequest{ExpectedHead: wtHead, Base: mBr})
	require.ErrorContains(t, err, "remove worktree")

	// Final InspectDeliveryView failure after worktree remove.
	wtC, err = CreateContext(Opts{TaskDir: wtFx.taskDir, Cwd: wtDir, Config: wtOptsNoMig.Config, Drivers: wtOptsNoMig.Drivers})
	require.NoError(t, err)
	wtC.State.Delivery.Action = "merge-local"
	removed := false
	deliveryGit = func(c2 context.Context, dir string, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "worktree" && args[1] == "remove" {
			removed = true
			return "", nil
		}
		if removed && len(args) > 0 && args[0] == "branch" {
			return "", nil
		}
		if removed {
			return "", errors.New("post-remove inspect fail")
		}
		return origGit(c2, dir, args...)
	}
	_, err = deliverCleanupWorktree(ctx, wtC, DeliveryRequest{ExpectedHead: wtHead, Base: mBr})
	require.Error(t, err)
	require.True(t, removed)
	deliveryGit = origGit

	// 5. migrateLedgerDir, copyRegularFile, updateRunIndexAfterMigration direct edge tests.
	tmp := t.TempDir()
	fileNotDir := filepath.Join(tmp, "file")
	writeFile(t, fileNotDir, "x")
	require.Error(t, migrateLedgerDir(tmp, filepath.Join(fileNotDir, "sub")))
	require.Error(t, migrateLedgerDir(filepath.Join(tmp, "does-not-exist"), filepath.Join(tmp, "dst")))
	srcSkip := filepath.Join(tmp, "src-skip")
	require.NoError(t, os.MkdirAll(srcSkip, 0755))
	writeFile(t, filepath.Join(srcSkip, ".state.lock"), "lock")
	dstSkip := filepath.Join(tmp, "dst-skip")
	require.NoError(t, migrateLedgerDir(srcSkip, dstSkip))
	require.NoFileExists(t, filepath.Join(dstSkip, ".state.lock"))
	require.Error(t, copyRegularFile(filepath.Join(tmp, "missing-src"), filepath.Join(tmp, "dst-file")))

	// updateRunIndexAfterMigration: relative FLYWHEEL_RUNS_DIR, file-as-dir ListRuns error, match+skip, writeRunRecord error.
	t.Setenv("FLYWHEEL_RUNS_DIR", "relative/runs")
	require.Error(t, updateRunIndexAfterMigration("/a", "/b", "/c"))

	t.Setenv("FLYWHEEL_RUNS_DIR", fileNotDir)
	require.Error(t, updateRunIndexAfterMigration("/a", "/b", "/c"))

	runsDir := filepath.Join(tmp, "runs-ok")
	t.Setenv("FLYWHEEL_RUNS_DIR", runsDir)
	require.NoError(t, writeRunRecord(runsDir, &RunRecord{Version: 1, ID: "run-other", TaskDir: "/other/task", Cwd: "/other"}))
	require.NoError(t, writeRunRecord(runsDir, &RunRecord{Version: 1, ID: "run-match", TaskDir: "/old/task", Cwd: "/old"}))
	require.NoError(t, updateRunIndexAfterMigration("/old/task", "/new/task", "/new"))
	runs, err := ListRuns(runsDir)
	require.NoError(t, err)
	foundUpdated := false
	for _, r := range runs {
		if r.ID == "run-match" && r.TaskDir == "/new/task" && r.Cwd == "/new" {
			foundUpdated = true
		}
	}
	require.True(t, foundUpdated)

	// Make runsDir read-only so writeRunRecord fails.
	require.NoError(t, os.Chmod(runsDir, 0500))
	t.Cleanup(func() { _ = os.Chmod(runsDir, 0700) })
	require.Error(t, updateRunIndexAfterMigration("/new/task", "/newer/task", "/newer"))
}

func TestV047RunFinalStageRunsTier3SystemFinalAcceptance(t *testing.T) {
	// 1. All milestones already closed (legacy completed task missing Tier 3):
	//    runFinalStage() must run Stage 3 runFinalAcceptance() directly, NOT re-run milestone Judge.
	fx := newGitFixture(t)
	d := happyDrivers()
	opts := runOpts(fx, d.set())
	_, err := RunTask(opts)
	require.NoError(t, err)

	c, err := CreateContext(Opts{TaskDir: fx.taskDir, Cwd: fx.root, Config: opts.Config, Drivers: opts.Drivers})
	require.NoError(t, err)
	c.Spec.SystemJourneys = []contract.LiveJourney{{ID: "SJ-01"}}
	c.State.FinalAcceptance = nil
	ok, err := c.runFinalStage()
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, c.State.FinalAcceptance)
	require.Equal(t, "passed", c.State.FinalAcceptance.Status)
	require.Equal(t, "completed", c.State.Status)

	// 2. When the last milestone is still open and Tier 3 is required, RunSingleStep(Only: "final") closes it and chains into Tier 3.
	fx2 := newGitFixture(t)
	opts2 := runOpts(fx2, happyDrivers().set())
	opts2.Config.Acceptance.FinalTier = "always"
	for _, packet := range []string{"M01-T01", "M01-T02"} {
		for _, stage := range []string{"execute", "review", "integrate"} {
			res, stepErr := RunSingleStep(RunSingleStepOpts{RunOpts: opts2.RunOpts, Only: stage, PacketID: packet})
			require.NoError(t, stepErr)
			require.True(t, res.Step.OK)
		}
	}
	resFinal, err := RunSingleStep(RunSingleStepOpts{RunOpts: opts2.RunOpts, Only: "final"})
	require.NoError(t, err)
	require.True(t, resFinal.Step.OK)
	st2 := loadFixtureState(t, fx2)
	require.NotNil(t, st2.FinalAcceptance)
	require.Equal(t, "passed", st2.FinalAcceptance.Status)
	require.Equal(t, "completed", st2.Status)

	// 3. Cancelled runFinalAcceptanceStep pauses state cleanly instead of leaving it running.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	c2, err := CreateContext(Opts{TaskDir: fx2.taskDir, Cwd: fx2.root, Config: opts2.Config, Drivers: opts2.Drivers, Context: cancelCtx})
	require.NoError(t, err)
	c2.Spec.SystemJourneys = []contract.LiveJourney{{ID: "SJ-01"}}
	c2.State.FinalAcceptance = nil
	ok, err = c2.runFinalAcceptanceStep()
	require.False(t, ok)
	require.NotEqual(t, "running", c2.State.Status)
}

func TestV047RerunVerificationReusesPassedGateOnUnchangedCandidate(t *testing.T) {
	fx := newGitFixture(t)
	opts := runOpts(fx, happyDrivers().set())
	c, err := CreateContext(Opts{TaskDir: fx.taskDir, Cwd: fx.root, Config: opts.Config, Drivers: opts.Drivers})
	require.NoError(t, err)
	c.Config.Acceptance.LiveMode = "off"

	rem := &state.RemediationState{Status: "idle"}
	gateCalls := 0
	judgeCalls := 0
	passed, _, err := c.runAcceptanceRemediationLoop(acceptanceLoopSpec{
		scope:       "FINAL",
		scopeLabel:  "system final acceptance",
		judgeSource: "system-judge",
		gateLabel:   "system L3 gate",
		ensureRem:   func() *state.RemediationState { return rem },
		saveRem:     func(r *state.RemediationState) { rem = r },
		runGate: func() (gateOutcome, error) {
			gateCalls++
			return gateOutcome{Pass: true}, nil
		},
		runJudge: func(gateOutcome, *liveAcceptanceOutcome, []prompts.RemediationFinding) (judgeOutcome, error) {
			judgeCalls++
			if judgeCalls == 1 {
				return judgeOutcome{
					Pass: false,
					Verdict: &prompts.Verdict{
						Verdict: "verification-gap",
						Findings: []prompts.RemediationFinding{{
							ID:       "L4-GAP-01",
							Category: "verification-gap",
							Severity: "blocker",
							Status:   "open",
							Evidence: "transient browser gap",
						}},
					},
				}, nil
			}
			return judgeOutcome{
				Pass:    true,
				Verdict: &prompts.Verdict{Verdict: "pass"},
			}, nil
		},
	})
	require.NoError(t, err)
	require.True(t, passed)
	require.Equal(t, 1, gateCalls, "rerun-verification on unchanged candidate must reuse the already-passed deterministic gate")
	require.Equal(t, 2, judgeCalls)
}
