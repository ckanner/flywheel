package machine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/state"
)

var validHandoffIntents = map[string]bool{
	"preview":     true,
	"merge-local": true,
	"push-pr":     true,
	"custom":      true,
}

// deliverRecordHandoff persists a human-triggered Stage 4 DSH delivery session
// node into state.delivery.handoff-sessions via CAS atomic write.
func deliverRecordHandoff(opts RunOpts, request DeliveryRequest) (*DeliverySnapshot, error) {
	if request.HandoffSession == nil ||
		strings.TrimSpace(request.HandoffSession.SessionID) == "" ||
		strings.TrimSpace(request.HandoffSession.Title) == "" ||
		!validHandoffIntents[request.HandoffSession.Intent] {
		return nil, fmt.Errorf("record-handoff requires session-id, title and valid intent")
	}
	release, err := AcquireRunLease(opts.TaskDir)
	if err != nil {
		return nil, err
	}
	defer release()
	st, err := state.Load(opts.TaskDir)
	if err != nil {
		return nil, err
	}
	if request.Revision >= 1 && st.Revision != request.Revision {
		return nil, fmt.Errorf("task revision changed; refresh before recording handoff")
	}
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	snap, err := InspectDeliveryView(ctx, opts.TaskDir, opts.Cwd, request.HeadBranch, nil)
	if err != nil {
		return nil, err
	}
	entry := *request.HandoffSession
	if strings.TrimSpace(entry.CreatedAt) == "" {
		entry.CreatedAt = state.NowISO()
	}
	if st.Delivery == nil {
		repo := firstNonEmpty(snap.Repo, "local")
		base := firstNonEmpty(snap.DefaultBase, "main")
		st.Delivery = &state.Delivery{
			Base:   base,
			Action: "record-handoff",
			Repo:   repo,
			Head:   snap.Head,
			Branch: snap.Branch,
			Status: "confirmed",
			At:     entry.CreatedAt,
		}
	}
	// Idempotent deduplication by session-id.
	exists := false
	for i := range st.Delivery.HandoffSessions {
		if st.Delivery.HandoffSessions[i].SessionID == entry.SessionID {
			st.Delivery.HandoffSessions[i] = entry
			exists = true
			break
		}
	}
	if !exists {
		if len(st.Delivery.HandoffSessions) >= 50 {
			st.Delivery.HandoffSessions = st.Delivery.HandoffSessions[1:]
		}
		st.Delivery.HandoffSessions = append(st.Delivery.HandoffSessions, entry)
	}
	expected := st.Revision
	if _, err := state.Save(opts.TaskDir, st, &expected); err != nil {
		return snap, err
	}
	return snap, nil
}

func deliverPush(ctx context.Context, c *Context, request DeliveryRequest) (*DeliverySnapshot, error) {
	headRaw, err := deliveryGit(ctx, c.Cwd, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	head := strings.TrimSpace(headRaw)
	if head != request.ExpectedHead {
		return nil, fmt.Errorf("local HEAD changed; refresh before pushing")
	}
	localBranchRaw, err := deliveryGit(ctx, c.Cwd, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("cannot push detached HEAD")
	}
	branch := strings.TrimSpace(localBranchRaw)
	if request.HeadBranch != "" {
		branch = request.HeadBranch
	}
	originRaw, err := deliveryGit(ctx, c.Cwd, "remote", "get-url", "--push", "origin")
	if err != nil || strings.TrimSpace(originRaw) == "" {
		return nil, fmt.Errorf("origin remote is not configured; add a remote before pushing")
	}
	pushURL := strings.TrimSpace(originRaw)
	repoLabel := pushURL
	if ghRepo, _, ghErr := githubRemote(pushURL); ghErr == nil {
		repoLabel = ghRepo
	}
	base := firstNonEmpty(request.Base, resolveDeliveryBaseBranch(ctx, c.Cwd, c.WorkspaceCwd, "", branch, c.State))
	operation := &state.Delivery{
		Base:   base,
		Action: "push",
		Repo:   repoLabel,
		Head:   head,
		Branch: branch,
		Status: "pending",
		At:     c.nowISO(),
	}
	preserveAndAssignDelivery(c, operation)
	if _, pushErr := deliveryGit(ctx, c.Cwd,
		"-c", "push.followTags=false",
		"-c", "remote.origin.mirror=false",
		"-c", "push.recurseSubmodules=no",
		"push", pushURL, head+":refs/heads/"+branch,
	); pushErr != nil {
		return failDeliveryOperation(c, operation, pushErr)
	}
	operation.Status = "confirmed"
	c.State.Delivery = operation
	c.save()
	if err := c.err(); err != nil {
		return nil, err
	}
	return InspectDeliveryView(ctx, c.TaskDir, c.Cwd, branch, nil)
}

func deliverMergeLocal(ctx context.Context, c *Context, request DeliveryRequest) (*DeliverySnapshot, error) {
	strategy := firstNonEmpty(request.Strategy, c.Config.Delivery.LocalMergeStrategy, "squash")
	switch strategy {
	case "squash", "merge", "ff-only":
	default:
		return nil, fmt.Errorf("merge-local strategy must be squash, merge, or ff-only")
	}
	headRaw, err := deliveryGit(ctx, c.Cwd, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	head := strings.TrimSpace(headRaw)
	if head != request.ExpectedHead {
		return nil, fmt.Errorf("local HEAD changed; refresh before local merge")
	}
	localBranchRaw, err := deliveryGit(ctx, c.Cwd, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("cannot merge from detached HEAD")
	}
	localBranch := strings.TrimSpace(localBranchRaw)
	workspaceCwd := resolveDeliveryWorkspaceCwd(ctx, c.Cwd, c.State)
	isWorktree := isLinkedWorktree(c.Cwd, workspaceCwd)
	baseBranch := firstNonEmpty(request.Base, resolveDeliveryBaseBranch(ctx, c.Cwd, workspaceCwd, "", localBranch, c.State))
	if !isWorktree && localBranch == baseBranch {
		return nil, fmt.Errorf("already on target branch %s", baseBranch)
	}
	targetDir := workspaceCwd
	diffFiles, _, _ := readDeliveryDiffSummary(ctx, c.Cwd, baseBranch, taskRelativePrefix(c.Cwd, c.TaskDir))
	pf := computeLocalMergePreflight(ctx, workspaceCwd, c.Cwd, c.TaskDir, baseBranch, localBranch, head, isWorktree, c.State, diffFilePathSet(diffFiles))
	if pf.AlreadyMerged {
		return InspectDeliveryView(ctx, c.TaskDir, c.Cwd, localBranch, nil)
	}
	if pf.ConflictDetected {
		snap, _ := InspectDeliveryView(ctx, c.TaskDir, c.Cwd, localBranch, nil)
		if snap != nil {
			snap.Conflicts = pf.ConflictFiles
		}
		return snap, fmt.Errorf("local merge conflicts detected in %d file(s): %s", len(pf.ConflictFiles), strings.Join(pf.ConflictFiles, ", "))
	}
	if !pf.Eligible {
		return nil, fmt.Errorf("%s", pf.BlockedReason)
	}

	operation := &state.Delivery{
		Base:     baseBranch,
		Action:   "merge-local",
		Strategy: strategy,
		Repo:     "local",
		Head:     head,
		Branch:   localBranch,
		Status:   "pending",
		At:       c.nowISO(),
	}
	preserveAndAssignDelivery(c, operation)

	if !isWorktree {
		if _, err := deliveryGit(ctx, targetDir, "checkout", baseBranch); err != nil {
			return failDeliveryOperation(c, operation, err)
		}
	}
	commitTitle := firstNonEmpty(strings.TrimSpace(request.Title), fmt.Sprintf("feat(%s): merge %s", c.State.Slug, localBranch))
	var mergeErr error
	switch strategy {
	case "ff-only":
		_, mergeErr = deliveryGit(ctx, targetDir, "merge", "--ff-only", head)
	case "merge":
		_, mergeErr = deliveryGit(ctx, targetDir, "merge", "--no-ff", "-m", commitTitle, head)
	case "squash":
		if _, mergeErr = deliveryGit(ctx, targetDir, "merge", "--squash", head); mergeErr == nil {
			_, mergeErr = deliveryGit(ctx, targetDir, "commit", "-m", commitTitle)
		}
	}
	if mergeErr != nil {
		return failDeliveryOperation(c, operation, mergeErr)
	}
	mergeSHARaw, err := deliveryGit(ctx, targetDir, "rev-parse", "HEAD")
	if err != nil {
		return failDeliveryOperation(c, operation, err)
	}
	operation.MergeSHA = strings.TrimSpace(mergeSHARaw)
	operation.Status = "confirmed"
	c.State.Delivery = operation
	c.save()
	if err := c.err(); err != nil {
		return nil, err
	}
	return InspectDeliveryView(ctx, c.TaskDir, c.Cwd, localBranch, nil)
}

func deliverCleanupWorktree(ctx context.Context, c *Context, request DeliveryRequest) (*DeliverySnapshot, error) {
	headRaw, err := deliveryGit(ctx, c.Cwd, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	head := strings.TrimSpace(headRaw)
	if head != request.ExpectedHead {
		return nil, fmt.Errorf("local HEAD changed; refresh before worktree cleanup")
	}
	localBranchRaw, err := deliveryGit(ctx, c.Cwd, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("cannot clean up worktree from detached HEAD")
	}
	localBranch := strings.TrimSpace(localBranchRaw)
	workspaceCwd := resolveDeliveryWorkspaceCwd(ctx, c.Cwd, c.State)
	isWorktree := isLinkedWorktree(c.Cwd, workspaceCwd)
	baseBranch := firstNonEmpty(request.Base, resolveDeliveryBaseBranch(ctx, c.Cwd, workspaceCwd, "", localBranch, c.State))
	taskRel := taskRelativePrefix(c.Cwd, c.TaskDir)
	businessDirty, _ := readFilteredStatus(ctx, c.Cwd, taskRel)
	mergePF := computeLocalMergePreflight(ctx, workspaceCwd, c.Cwd, c.TaskDir, baseBranch, localBranch, head, isWorktree, c.State, nil)
	migrate := true
	if c.Config.Delivery.MigrateLedgerOnCleanup != nil {
		migrate = *c.Config.Delivery.MigrateLedgerOnCleanup
	}
	cleanPF := computeWorktreeCleanupPreflight(c.TaskDir, workspaceCwd, c.Cwd, isWorktree, len(businessDirty) == 0, mergePF.AlreadyMerged, migrate)
	if !cleanPF.Eligible {
		return nil, fmt.Errorf("%s", cleanPF.BlockedReason)
	}

	operation := &state.Delivery{
		Base:            baseBranch,
		Action:          "cleanup-worktree",
		WorktreeCleaned: true,
		Repo:            "local",
		Head:            head,
		Branch:          localBranch,
		Status:          "confirmed",
		At:              c.nowISO(),
	}
	if c.State.Delivery != nil && c.State.Delivery.MergeSHA != "" {
		operation.MergeSHA = c.State.Delivery.MergeSHA
	}
	preserveAndAssignDelivery(c, operation)
	if c.State.Project == nil {
		c.State.Project = &state.ProjectIdentity{Cwd: workspaceCwd, WorkspaceCwd: workspaceCwd}
	} else {
		c.State.Project.Cwd = workspaceCwd
		c.State.Project.WorkspaceCwd = workspaceCwd
	}

	migratedTaskDir := ""
	if cleanPF.WillMigrateLedger && cleanPF.LedgerTargetDir != "" {
		if err := migrateLedgerDir(c.TaskDir, cleanPF.LedgerTargetDir); err != nil {
			return nil, fmt.Errorf("migrate task ledger before worktree cleanup: %w", err)
		}
		// Persist the updated delivery receipt directly inside the migrated ledger.
		expected := c.State.Revision
		if saved, err := state.Save(cleanPF.LedgerTargetDir, c.State, &expected); err != nil {
			return nil, fmt.Errorf("persist migrated ledger state: %w", err)
		} else {
			c.State = saved
		}
		_ = updateRunIndexAfterMigration(c.TaskDir, cleanPF.LedgerTargetDir, workspaceCwd)
		migratedTaskDir = cleanPF.LedgerTargetDir
	} else {
		c.save()
		if err := c.err(); err != nil {
			return nil, err
		}
	}

	// Safe because we already proved zero uncommitted business files outside docs/<slug>/
	// and atomically migrated the ledger above; --force is needed solely for untracked
	// volatile ledger files (orchestrator.log, .traces/, .sessions/) inside the removed worktree.
	if _, err := deliveryGit(ctx, workspaceCwd, "worktree", "remove", "--force", c.Cwd); err != nil {
		return nil, fmt.Errorf("remove worktree %s: %w", c.Cwd, err)
	}
	// Delete the merged task branch (use -D only when squash-merged & already verified via receipt).
	if _, err := deliveryGit(ctx, workspaceCwd, "branch", "-d", localBranch); err != nil {
		_, _ = deliveryGit(ctx, workspaceCwd, "branch", "-D", localBranch)
	}

	finalTaskDir := c.TaskDir
	if migratedTaskDir != "" {
		finalTaskDir = migratedTaskDir
	}
	snap, err := InspectDeliveryView(ctx, finalTaskDir, workspaceCwd, baseBranch, nil)
	if err != nil {
		return nil, err
	}
	snap.MigratedTaskDir = migratedTaskDir
	return snap, nil
}

func preserveAndAssignDelivery(c *Context, operation *state.Delivery) {
	if old := c.State.Delivery; old != nil {
		operation.HandoffSessions = append([]state.DeliveryHandoffSession(nil), old.HandoffSessions...)
		c.State.Inbox = append(c.State.Inbox, map[string]any{"at": c.nowISO(), "action": "delivery-history", "receipt": old})
	}
	c.State.Delivery = operation
}

func failDeliveryOperation(c *Context, operation *state.Delivery, opErr error) (*DeliverySnapshot, error) {
	operation.Status = "unknown"
	operation.Error = opErr.Error()
	c.State.Delivery = operation
	c.save()
	return nil, opErr
}

var skipMigrateFiles = map[string]bool{
	".state.lock":      true,
	".run.lock":        true,
	".stop-request":    true,
	"orchestrator.pid": true,
}

func migrateLedgerDir(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(srcDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil || rel == "." {
			return err
		}
		if skipMigrateFiles[d.Name()] {
			return nil
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyRegularFile(path, target)
	})
}

func copyRegularFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o644)
}

func updateRunIndexAfterMigration(oldTaskDir, newTaskDir, newCwd string) error {
	dir, err := RunIndexDirectory()
	if err != nil {
		return err
	}
	runs, err := ListRuns(dir)
	if err != nil {
		return err
	}
	oldClean := filepath.Clean(oldTaskDir)
	for i := range runs {
		if filepath.Clean(runs[i].TaskDir) != oldClean {
			continue
		}
		runs[i].TaskDir = newTaskDir
		runs[i].Cwd = newCwd
		if err := writeRunRecord(dir, &runs[i]); err != nil {
			return err
		}
	}
	return nil
}
