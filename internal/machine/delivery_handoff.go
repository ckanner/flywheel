package machine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/ckanner/flywheel/internal/config"
	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/state"
	"github.com/ckanner/flywheel/internal/watchdog"
)

var (
	deliveryMaxDiffBytes = 256 * 1024
	deliveryMaxTreeItems = 500
	deliveryWatchdogRun  = watchdog.Run
)

const maxDeliveryCommits = 50

// deliveryGit runs a bounded read-only git command without requiring GitHub CLI.
var deliveryGit = func(ctx context.Context, cwd string, args ...string) (string, error) {
	result := deliveryWatchdogRun("git", args, watchdog.Opts{
		Context:       ctx,
		Cwd:           cwd,
		WallTimeoutMs: 15000,
		IdleTimeoutMs: 15000,
	})
	if result.ExitCode == nil || *result.ExitCode != 0 || result.Cancelled || result.TimedOut || result.Signal != "" {
		return "", fmt.Errorf("git %s failed: %s", strings.Join(args, " "), strings.TrimSpace(result.Stderr+result.Stdout))
	}
	return result.Stdout, nil
}

// InspectDeliveryView returns a unified delivery snapshot for GitHub, generic
// remote, and pure-local/worktree tasks, enriched with deterministic handoff
// metadata (Runbook, base..HEAD business diff summary, ledger-filtered status,
// local merge preflight, and worktree cleanup preflight).
func InspectDeliveryView(
	ctx context.Context,
	taskDir, cwd, headBranch string,
	githubInspector func(context.Context, string, ...string) (*DeliverySnapshot, error),
) (*DeliverySnapshot, error) {
	if githubInspector == nil {
		githubInspector = InspectDelivery
	}
	snapshot, ghErr := githubInspector(ctx, cwd, headBranch)
	if ghErr != nil {
		localSnap, localErr := inspectLocalDeliverySnapshot(ctx, cwd, headBranch)
		if localErr != nil {
			return nil, ghErr
		}
		snapshot = localSnap
	} else {
		snapshot.RemoteStatus = "ok"
	}
	enrichDeliverySnapshot(ctx, snapshot, taskDir, cwd)
	return snapshot, nil
}

func inspectLocalDeliverySnapshot(ctx context.Context, cwd, headBranch string) (*DeliverySnapshot, error) {
	headRaw, err := deliveryGit(ctx, cwd, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	head := strings.TrimSpace(headRaw)
	localBranchRaw, err := deliveryGit(ctx, cwd, "symbolic-ref", "--quiet", "--short", "HEAD")
	localBranch := strings.TrimSpace(localBranchRaw)
	if err != nil || localBranch == "" {
		localBranch = "HEAD"
	}
	branch := localBranch
	if headBranch != "" {
		branch = headBranch
	}
	originRaw, originErr := deliveryGit(ctx, cwd, "remote", "get-url", "origin")
	origin := strings.TrimSpace(originRaw)
	mode := "local"
	remoteStatus := "no-origin"
	remoteMessage := "当前为纯本地 Git 仓库，未配置远端地址（origin）；可直接本地合并到主分支或交给 DSH Agent 处理。"
	repo := ""
	repoURL := ""
	if originErr == nil && origin != "" {
		if ghRepo, ghURL, parseErr := githubRemote(origin); parseErr == nil {
			mode = "local"
			remoteStatus = "gh-unavailable"
			remoteMessage = "已检测到 GitHub 远端，但无法连接或 gh CLI 未登录；仍可推送分支或本地合并。"
			repo = ghRepo
			repoURL = ghURL
		} else {
			mode = "remote"
			remoteStatus = "non-github"
			remoteMessage = "已配置非 GitHub Git 远端（origin）；支持直接推送分支或本地合并。"
			repo = origin
		}
	}
	return &DeliverySnapshot{
		Mode:          mode,
		RemoteStatus:  remoteStatus,
		RemoteMessage: remoteMessage,
		LocalBranch:   localBranch,
		Branch:        branch,
		Repo:          repo,
		URL:           repoURL,
		Head:          head,
		Pulls:         []PullRequest{},
	}, nil
}

func enrichDeliverySnapshot(ctx context.Context, snap *DeliverySnapshot, taskDir, cwd string) {
	var st *state.State
	var spec *contract.Spec
	var cfg *config.Config
	if taskDir != "" {
		st, _ = state.Load(taskDir)
		spec, _ = contract.LoadSpec(taskDir)
		cfg, _ = config.LoadReadOnly(taskDir, cwd)
	}
	workspaceCwd := resolveDeliveryWorkspaceCwd(ctx, cwd, st)
	isWorktree := isLinkedWorktree(cwd, workspaceCwd)
	taskRel := taskRelativePrefix(cwd, taskDir)
	baseBranch := resolveDeliveryBaseBranch(ctx, cwd, workspaceCwd, snap.DefaultBase, snap.LocalBranch, st)
	if snap.DefaultBase == "" {
		snap.DefaultBase = baseBranch
	}

	businessDirty, ledgerDirty := readFilteredStatus(ctx, cwd, taskRel)
	clean := len(businessDirty) == 0
	snap.WorkingTreeClean = &clean
	snap.ChangedFiles = businessDirty
	snap.LedgerChangesCount = ledgerDirty

	commits, aheadCount := readDeliveryCommits(ctx, cwd, baseBranch)
	diffFiles, totalIns, totalDel := readDeliveryDiffSummary(ctx, cwd, baseBranch, taskRel)
	diffMode := "branch"
	diffCommit := ""
	if len(diffFiles) == 0 {
		if mergeSHA := resolveMergedCommitSHA(ctx, cwd, st); mergeSHA != "" {
			mergedFiles, mIns, mDel := readDeliveryCommitDiffSummary(ctx, cwd, mergeSHA, taskRel)
			if len(mergedFiles) > 0 {
				diffMode = "merged-commit"
				diffCommit = mergeSHA
				diffFiles, totalIns, totalDel = mergedFiles, mIns, mDel
				if len(commits) == 0 {
					commits = readSingleDeliveryCommit(ctx, cwd, mergeSHA)
					aheadCount = len(commits)
				}
			}
		}
	}
	snap.RecentCommits = commits
	snap.DiffFiles = diffFiles

	verification := buildDeliveryVerification(st, spec, cfg, taskDir)
	runbook := buildDeliveryRunbook(cwd, st, spec, diffFiles, verification.Screenshots)
	incoming := diffFilePathSet(diffFiles)
	localMerge := computeLocalMergePreflight(ctx, workspaceCwd, cwd, taskDir, baseBranch, snap.LocalBranch, snap.Head, isWorktree, st, incoming)
	migrate := true
	if cfg != nil && cfg.Delivery.MigrateLedgerOnCleanup != nil {
		migrate = *cfg.Delivery.MigrateLedgerOnCleanup
	}
	cleanup := computeWorktreeCleanupPreflight(taskDir, workspaceCwd, cwd, isWorktree, clean, localMerge.AlreadyMerged, migrate)
	worktreeCleaned := st != nil && st.Delivery != nil && st.Delivery.WorktreeCleaned

	snap.Handoff = &DeliveryHandoff{
		Cwd:             cwd,
		WorkspaceCwd:    workspaceCwd,
		IsWorktree:      isWorktree,
		WorktreeCleaned: worktreeCleaned,
		BaseBranch:      baseBranch,
		LocalBranch:     snap.LocalBranch,
		DiffMode:        diffMode,
		DiffCommit:      diffCommit,
		AheadCount:      aheadCount,
		FilesChanged:    len(diffFiles),
		Insertions:      totalIns,
		Deletions:       totalDel,
		Runbook:         runbook,
		Verification:    verification,
		LocalMerge:      localMerge,
		WorktreeCleanup: cleanup,
	}
}

func resolveDeliveryWorkspaceCwd(ctx context.Context, cwd string, st *state.State) string {
	if st != nil && st.Project != nil && st.Project.WorkspaceCwd != "" {
		return st.Project.WorkspaceCwd
	}
	commonRaw, err := deliveryGit(ctx, cwd, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err == nil {
		commonDir := strings.TrimSpace(commonRaw)
		if filepath.Base(commonDir) == ".git" {
			return filepath.Dir(commonDir)
		}
	}
	return cwd
}

func isLinkedWorktree(cwd, workspaceCwd string) bool {
	if cwd == "" || workspaceCwd == "" {
		return false
	}
	a, errA := filepath.EvalSymlinks(cwd)
	b, errB := filepath.EvalSymlinks(workspaceCwd)
	if errA != nil || errB != nil {
		return filepath.Clean(cwd) != filepath.Clean(workspaceCwd)
	}
	return filepath.Clean(a) != filepath.Clean(b)
}

func taskRelativePrefix(cwd, taskDir string) string {
	if cwd == "" || taskDir == "" {
		return ""
	}
	rel, err := filepath.Rel(cwd, taskDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(rel))
}

func isTaskLedgerRelPath(relPath, taskRel string) bool {
	if taskRel == "" {
		return false
	}
	p := filepath.ToSlash(strings.TrimPrefix(relPath, "./"))
	return p == taskRel || strings.HasPrefix(p, taskRel+"/")
}

func resolveDeliveryBaseBranch(ctx context.Context, cwd, workspaceCwd, defaultBase, localBranch string, st *state.State) string {
	if st != nil && st.Delivery != nil && st.Delivery.Base != "" {
		return st.Delivery.Base
	}
	if defaultBase != "" {
		return defaultBase
	}
	if isLinkedWorktree(cwd, workspaceCwd) {
		if raw, err := deliveryGit(ctx, workspaceCwd, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
			if name := strings.TrimSpace(raw); name != "" && name != localBranch {
				return name
			}
		}
	}
	for _, candidate := range []string{"main", "master"} {
		if _, err := deliveryGit(ctx, cwd, "rev-parse", "--verify", "--quiet", "refs/heads/"+candidate); err == nil {
			return candidate
		}
	}
	return "main"
}

func diffFilePathSet(files []DeliveryDiffFile) map[string]bool {
	set := make(map[string]bool, len(files))
	for _, f := range files {
		set[filepath.ToSlash(f.Path)] = true
	}
	return set
}

func isOtherFlywheelLedgerPath(repoRoot, relPath string) bool {
	p := filepath.ToSlash(strings.TrimPrefix(relPath, "./"))
	if !strings.HasPrefix(p, "docs/") {
		return false
	}
	parts := strings.SplitN(p, "/", 3)
	if len(parts) < 2 || parts[1] == "" {
		return false
	}
	ledgerDir := filepath.Join(repoRoot, "docs", parts[1])
	for _, marker := range []string{"state.json", "brief.md", ".ignore"} {
		if _, err := os.Stat(filepath.Join(ledgerDir, marker)); err == nil {
			return true
		}
	}
	return false
}

func readFilteredStatus(ctx context.Context, cwd, taskRel string) ([]string, int) {
	business, ledger, otherLedger := readFilteredStatusEx(ctx, cwd, taskRel, true, nil)
	return business, ledger + otherLedger
}

func readFilteredStatusEx(
	ctx context.Context,
	cwd, taskRel string,
	excludeOtherLedgers bool,
	incoming map[string]bool,
) ([]string, int, int) {
	out, err := deliveryGit(ctx, cwd, "status", "--porcelain", "-uall")
	if err != nil || strings.TrimSpace(out) == "" {
		return []string{}, 0, 0
	}
	business := []string{}
	ledgerCount := 0
	otherLedgerCount := 0
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if len(line) < 4 {
			continue
		}
		pathPart := strings.TrimSpace(line[3:])
		if idx := strings.LastIndex(pathPart, " -> "); idx >= 0 {
			pathPart = pathPart[idx+4:]
		}
		pathPart = filepath.ToSlash(strings.Trim(pathPart, `"`))
		if isTaskLedgerRelPath(pathPart, taskRel) {
			ledgerCount++
			continue
		}
		if excludeOtherLedgers && !incoming[pathPart] && isOtherFlywheelLedgerPath(cwd, pathPart) {
			otherLedgerCount++
			continue
		}
		business = append(business, strings.TrimSpace(line))
	}
	return business, ledgerCount, otherLedgerCount
}

func resolveMergedCommitSHA(ctx context.Context, cwd string, st *state.State) string {
	if st == nil || st.Delivery == nil || strings.TrimSpace(st.Delivery.MergeSHA) == "" {
		return ""
	}
	sha := strings.TrimSpace(st.Delivery.MergeSHA)
	if _, err := deliveryGit(ctx, cwd, "rev-parse", "--verify", "--quiet", sha+"^{commit}"); err != nil {
		return ""
	}
	return sha
}

func readSingleDeliveryCommit(ctx context.Context, cwd, commit string) []DeliveryCommit {
	out, err := deliveryGit(ctx, cwd, "log", "-n", "1", "--pretty=format:%h\t%s\t%cI", commit)
	if err != nil || strings.TrimSpace(out) == "" {
		return []DeliveryCommit{}
	}
	return parseDeliveryCommitLines(out)
}

func parseDeliveryCommitLines(out string) []DeliveryCommit {
	commits := []DeliveryCommit{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		c := DeliveryCommit{SHA: parts[0], Subject: parts[1]}
		if len(parts) >= 3 {
			c.At = parts[2]
		}
		commits = append(commits, c)
	}
	return commits
}

func readDeliveryCommits(ctx context.Context, cwd, baseBranch string) ([]DeliveryCommit, int) {
	rangeSpec := baseBranch + "..HEAD"
	countRaw, countErr := deliveryGit(ctx, cwd, "rev-list", "--count", rangeSpec)
	aheadCount := 0
	logArgs := []string{"log", "-n", strconv.Itoa(maxDeliveryCommits), "--pretty=format:%h\t%s\t%cI"}
	if countErr == nil {
		aheadCount, _ = strconv.Atoi(strings.TrimSpace(countRaw))
		logArgs = append(logArgs, rangeSpec)
	}
	out, err := deliveryGit(ctx, cwd, logArgs...)
	if err != nil || strings.TrimSpace(out) == "" {
		return []DeliveryCommit{}, aheadCount
	}
	return parseDeliveryCommitLines(out), aheadCount
}

func readDeliveryDiffSummary(ctx context.Context, cwd, baseBranch, taskRel string) ([]DeliveryDiffFile, int, int) {
	rangeSpec := baseBranch + "...HEAD"
	statusOut, err := deliveryGit(ctx, cwd, "diff", "--name-status", rangeSpec)
	if err != nil || strings.TrimSpace(statusOut) == "" {
		return []DeliveryDiffFile{}, 0, 0
	}
	numOut, _ := deliveryGit(ctx, cwd, "diff", "--numstat", rangeSpec)
	return parseDeliveryDiffOutputs(statusOut, numOut, taskRel)
}

func readDeliveryCommitDiffSummary(ctx context.Context, cwd, commit, taskRel string) ([]DeliveryDiffFile, int, int) {
	statusOut, err := deliveryGit(ctx, cwd, "diff-tree", "--no-commit-id", "--name-status", "-r", "-m", "--first-parent", "--root", commit)
	if err != nil || strings.TrimSpace(statusOut) == "" {
		return []DeliveryDiffFile{}, 0, 0
	}
	numOut, _ := deliveryGit(ctx, cwd, "diff-tree", "--no-commit-id", "--numstat", "-r", "-m", "--first-parent", "--root", commit)
	return parseDeliveryDiffOutputs(statusOut, numOut, taskRel)
}

func parseDeliveryDiffOutputs(statusOut, numOut, taskRel string) ([]DeliveryDiffFile, int, int) {
	statusByPath := map[string]string{}
	order := []string{}
	for _, line := range strings.Split(strings.TrimSpace(statusOut), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		code := fields[0][:1]
		path := fields[len(fields)-1]
		if isTaskLedgerRelPath(path, taskRel) {
			continue
		}
		statusByPath[path] = code
		order = append(order, path)
	}
	insByPath := map[string]int{}
	delByPath := map[string]int{}
	binByPath := map[string]bool{}
	if strings.TrimSpace(numOut) != "" {
		for _, line := range strings.Split(strings.TrimSpace(numOut), "\n") {
			fields := strings.Split(line, "\t")
			if len(fields) < 3 {
				continue
			}
			path := fields[len(fields)-1]
			if fields[0] == "-" || fields[1] == "-" {
				binByPath[path] = true
				continue
			}
			insByPath[path], _ = strconv.Atoi(fields[0])
			delByPath[path], _ = strconv.Atoi(fields[1])
		}
	}
	files := make([]DeliveryDiffFile, 0, len(order))
	totalIns, totalDel := 0, 0
	for _, path := range order {
		ins := insByPath[path]
		del := delByPath[path]
		totalIns += ins
		totalDel += del
		files = append(files, DeliveryDiffFile{
			Path:       path,
			Status:     statusByPath[path],
			Insertions: ins,
			Deletions:  del,
			Binary:     binByPath[path],
		})
	}
	return files, totalIns, totalDel
}

func shellQuotePath(p string) string {
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

func expandRunbookPortPlaceholder(raw, cmd string) string {
	if !strings.Contains(raw, "${PORT}") && !strings.Contains(raw, "$PORT") {
		return raw
	}
	lower := strings.ToLower(cmd)
	port := "3000"
	if strings.Contains(lower, "preview") {
		port = "4173"
	} else if strings.Contains(lower, "vite") || strings.Contains(lower, "dev") {
		port = "5173"
	}
	out := strings.ReplaceAll(raw, "${PORT}", port)
	return strings.ReplaceAll(out, "$PORT", port)
}

var docOrConfigExtensions = map[string]bool{
	".md": true, ".txt": true, ".rst": true,
	".json": true, ".yaml": true, ".yml": true, ".toml": true,
}

func allDocsOrConfigDiff(files []DeliveryDiffFile) bool {
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f.Path))
		if !docOrConfigExtensions[ext] {
			return false
		}
	}
	return true
}

func hasWebUISignal(cwd string, scripts, deps, devDeps map[string]string) bool {
	uiTokens := []string{"vite", "next", "nuxt", "astro", "webpack", "react-scripts", "svelte", "parcel", "storybook"}
	for _, script := range scripts {
		lower := strings.ToLower(script)
		for _, tok := range uiTokens {
			if strings.Contains(lower, tok) {
				return true
			}
		}
	}
	for _, m := range []map[string]string{deps, devDeps} {
		for name := range m {
			lower := strings.ToLower(name)
			for _, tok := range uiTokens {
				if lower == tok || strings.HasPrefix(lower, tok+"-") || strings.HasPrefix(lower, "@"+tok+"/") {
					return true
				}
			}
		}
	}
	_, err := os.Stat(filepath.Join(cwd, "index.html"))
	return err == nil
}

func buildDeliveryRunbook(cwd string, st *state.State, spec *contract.Spec, diffFiles []DeliveryDiffFile, screenshots []string) DeliveryRunbook {
	rb := DeliveryRunbook{Kind: "docs-or-config", Scale: "compact", Source: "none", Commands: []DeliveryRunbookCommand{}}
	if cwd == "" {
		return rb
	}
	hasLiveServer := spec != nil && spec.LiveAcceptance != nil && spec.LiveAcceptance.Server != nil
	if !hasLiveServer && allDocsOrConfigDiff(diffFiles) {
		return rb
	}
	cdPrefix := "cd " + shellQuotePath(cwd) + " && "
	sources := []string{}
	seenKind := map[string]bool{}
	hasServerCmd := false
	addCmd := func(kind, label, rawCmd string, serverCapable bool) {
		rawCmd = strings.TrimSpace(rawCmd)
		if rawCmd == "" || seenKind[kind] {
			return
		}
		seenKind[kind] = true
		if serverCapable {
			hasServerCmd = true
		}
		rb.Commands = append(rb.Commands, DeliveryRunbookCommand{
			Kind:           kind,
			Label:          label,
			Command:        cdPrefix + rawCmd,
			DisplayCommand: rawCmd,
			RawCommand:     rawCmd,
			Workdir:        cwd,
			ServerCapable:  serverCapable,
		})
	}

	if hasLiveServer {
		srv := spec.LiveAcceptance.Server
		if strings.TrimSpace(srv.ReadyURL) != "" {
			rb.PreviewURL = expandRunbookPortPlaceholder(strings.TrimSpace(srv.ReadyURL), srv.Cmd)
		}
		if strings.TrimSpace(srv.Cmd) != "" {
			sources = append(sources, "spec.live-acceptance")
			expanded := expandRunbookPortPlaceholder(srv.Cmd, srv.Cmd)
			addCmd("preview", "本地启动预览", expanded, true)
		}
	}

	webUI := false
	if rawPkg, err := os.ReadFile(filepath.Join(cwd, "package.json")); err == nil {
		var pkg struct {
			Scripts         map[string]string `json:"scripts"`
			Dependencies    map[string]string `json:"dependencies"`
			DevDependencies map[string]string `json:"devDependencies"`
		}
		if json.Unmarshal(rawPkg, &pkg) == nil && len(pkg.Scripts) > 0 {
			sources = append(sources, "package.json")
			webUI = hasWebUISignal(cwd, pkg.Scripts, pkg.Dependencies, pkg.DevDependencies)
			pm := detectNodePackageManager(cwd)
			runPrefix := pm + " run "
			if !hasServerCmd {
				if pkg.Scripts["dev"] != "" {
					label := "启动本地服务"
					if webUI {
						label = "启动开发预览"
					}
					addCmd("dev", label, runPrefix+"dev", true)
					if rb.PreviewURL == "" && strings.Contains(strings.ToLower(pkg.Scripts["dev"]), "vite") {
						rb.PreviewURL = "http://localhost:5173"
					}
				} else if pkg.Scripts["start"] != "" {
					addCmd("service", "启动本地服务", runPrefix+"start", true)
				}
			}
			if pkg.Scripts["build"] != "" && pkg.Scripts["preview"] != "" {
				addCmd("preview", "生产构建预览", runPrefix+"build && "+runPrefix+"preview", true)
			} else if pkg.Scripts["build"] != "" && !webUI {
				addCmd("build", "执行构建", runPrefix+"build", false)
			}
			if pkg.Scripts["verify"] != "" {
				addCmd("verify", "全量自动化验证", runPrefix+"verify", false)
			} else if pkg.Scripts["test"] != "" {
				addCmd("test", "运行自动化测试", runPrefix+"test", false)
			}
		}
	}

	if len(rb.Commands) == 0 {
		if _, err := os.Stat(filepath.Join(cwd, "go.mod")); err == nil {
			sources = append(sources, "go.mod")
			addCmd("build", "编译检查", "go build ./...", false)
			addCmd("test", "运行测试", "go test ./...", false)
		} else if _, err := os.Stat(filepath.Join(cwd, "pyproject.toml")); err == nil {
			sources = append(sources, "pyproject.toml")
			addCmd("test", "运行测试", "pytest", false)
		} else if _, err := os.Stat(filepath.Join(cwd, "Cargo.toml")); err == nil {
			sources = append(sources, "Cargo.toml")
			addCmd("build", "编译检查", "cargo build", false)
			addCmd("test", "运行测试", "cargo test", false)
		} else if rawMake, err := os.ReadFile(filepath.Join(cwd, "Makefile")); err == nil && strings.Contains(string(rawMake), "test:") {
			sources = append(sources, "Makefile")
			addCmd("test", "运行测试", "make test", false)
		}
	}
	if len(sources) > 0 {
		rb.Source = strings.Join(sources, "+")
	}

	switch {
	case webUI || (hasLiveServer && (rb.PreviewURL != "" || len(screenshots) > 0)):
		rb.Kind = "web-app"
	case hasServerCmd:
		rb.Kind = "service"
	case len(rb.Commands) > 0:
		rb.Kind = "cli-or-lib"
	default:
		rb.Kind = "docs-or-config"
	}

	isQuick := st != nil && st.Workflow != nil && st.Workflow.Effective == "quick"
	if isQuick || (rb.Kind != "web-app" && len(diffFiles) <= 5 && len(screenshots) == 0) {
		rb.Scale = "compact"
	} else {
		rb.Scale = "full"
	}
	return rb
}

func detectNodePackageManager(cwd string) string {
	if _, err := os.Stat(filepath.Join(cwd, "pnpm-lock.yaml")); err == nil {
		return "pnpm"
	}
	if _, err := os.Stat(filepath.Join(cwd, "yarn.lock")); err == nil {
		return "yarn"
	}
	return "npm"
}

func buildDeliveryVerification(st *state.State, spec *contract.Spec, cfg *config.Config, taskDir string) DeliveryVerificationSummary {
	summary := DeliveryVerificationSummary{Tier3Status: "not-applicable"}
	if spec != nil {
		summary.RequirementsTotal = len(spec.Requirements)
		summary.MilestonesTotal = len(spec.Milestones)
	}
	if st != nil {
		for _, ms := range st.Milestones {
			if ms.Status == "closed" || ms.Status == "completed" {
				summary.MilestonesPassed++
			}
		}
		if st.FinalAcceptance != nil {
			switch st.FinalAcceptance.Status {
			case "completed", "passed":
				summary.Tier3Status = "passed"
			case "pending", "running", "pending-reverify":
				summary.Tier3Status = "pending"
			default:
				summary.Tier3Status = "skipped"
			}
		} else if spec != nil && len(spec.SystemJourneys) > 0 {
			summary.Tier3Status = "skipped"
		}
	}
	if st != nil && spec != nil && cfg != nil {
		tmp := &Context{State: st, Spec: spec, Config: cfg}
		summary.Tier3Blocked = !tmp.finalAcceptanceSatisfied(true)
	}
	if taskDir != "" {
		summary.Screenshots = collectDeliveryScreenshots(taskDir, 6)
	}
	return summary
}

func collectDeliveryScreenshots(taskDir string, limit int) []string {
	reportsDir := filepath.Join(taskDir, "reports")
	found := []string{}
	_ = filepath.WalkDir(reportsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".webp" {
			if rel, relErr := filepath.Rel(taskDir, path); relErr == nil {
				found = append(found, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	sort.Strings(found)
	if len(found) > limit {
		found = found[len(found)-limit:]
	}
	return found
}

func computeLocalMergePreflight(
	ctx context.Context,
	workspaceCwd, cwd, taskDir, baseBranch, localBranch, head string,
	isWorktree bool,
	st *state.State,
	incoming map[string]bool,
) DeliveryLocalMergePreflight {
	pf := DeliveryLocalMergePreflight{}
	if baseBranch == "" || head == "" {
		pf.BlockedReason = "缺少基线分支或当前 HEAD 信息"
		return pf
	}
	if !isWorktree && localBranch == baseBranch {
		pf.AlreadyMerged = true
		pf.TargetBranchClean = true
		pf.TargetCheckedOutBranch = baseBranch
		pf.BlockedReason = "当前已在目标基线分支上，无需重复合并"
		return pf
	}
	targetDir := workspaceCwd
	if targetDir == "" {
		targetDir = cwd
	}
	if raw, err := deliveryGit(ctx, targetDir, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		pf.TargetCheckedOutBranch = strings.TrimSpace(raw)
	}
	if _, err := deliveryGit(ctx, targetDir, "merge-base", "--is-ancestor", head, baseBranch); err == nil {
		pf.AlreadyMerged = true
		pf.TargetBranchClean = true
		return pf
	}
	if st != nil && st.Delivery != nil && st.Delivery.Status == "confirmed" &&
		st.Delivery.Head == head && (st.Delivery.Action == "merge-local" || st.Delivery.Action == "merge") {
		pf.AlreadyMerged = true
		pf.TargetBranchClean = true
		return pf
	}
	dirtyTarget, _, ignoredLedgers := readFilteredStatusEx(ctx, targetDir, taskRelativePrefix(targetDir, taskDir), true, incoming)
	pf.IgnoredMainLedgerCount = ignoredLedgers
	pf.TargetBranchClean = len(dirtyTarget) == 0
	if !pf.TargetBranchClean {
		pf.BlockedReason = fmt.Sprintf("主仓库 %s 存在 %d 处未提交业务改动，请先提交或暂存后再合并", targetDir, len(dirtyTarget))
		return pf
	}
	if isWorktree && pf.TargetCheckedOutBranch != "" && pf.TargetCheckedOutBranch != baseBranch {
		pf.BlockedReason = fmt.Sprintf("主仓库当前检出分支为 %s，而非目标分支 %s", pf.TargetCheckedOutBranch, baseBranch)
		return pf
	}
	conflicts, conflictErr := detectMergeConflicts(ctx, targetDir, baseBranch, head)
	if conflictErr != nil {
		pf.BlockedReason = conflictErr.Error()
		return pf
	}
	if len(conflicts) > 0 {
		pf.ConflictDetected = true
		pf.ConflictFiles = conflicts
		pf.BlockedReason = fmt.Sprintf("检测到 %d 个文件存在合并冲突，建议一键转交 DSH Agent 自动解冲突", len(conflicts))
		return pf
	}
	pf.Eligible = true
	return pf
}

func detectMergeConflicts(ctx context.Context, cwd, baseBranch, head string) ([]string, error) {
	result := deliveryWatchdogRun("git", []string{"merge-tree", "--write-tree", "--name-only", baseBranch, head}, watchdog.Opts{
		Context:       ctx,
		Cwd:           cwd,
		WallTimeoutMs: 15000,
		IdleTimeoutMs: 15000,
	})
	if result.ExitCode == nil || result.Cancelled || result.TimedOut {
		return nil, fmt.Errorf("无法完成合并冲突预检")
	}
	if *result.ExitCode == 0 {
		return nil, nil
	}
	conflicts := []string{}
	lines := strings.Split(strings.TrimSpace(result.Stdout), "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if i == 0 || line == "" || strings.HasPrefix(line, "CONFLICT ") {
			continue
		}
		conflicts = append(conflicts, line)
	}
	if len(conflicts) == 0 {
		return nil, fmt.Errorf("合并预检失败：%s", strings.TrimSpace(result.Stderr+result.Stdout))
	}
	return conflicts, nil
}

func computeWorktreeCleanupPreflight(
	taskDir, workspaceCwd, cwd string,
	isWorktree, cleanBusiness, alreadyMerged, migrate bool,
) DeliveryWorktreeCleanupPreflight {
	pf := DeliveryWorktreeCleanupPreflight{}
	if !isWorktree {
		pf.BlockedReason = "当前任务运行在主仓库中，没有独立的临时 Worktree 需要清理"
		return pf
	}
	if taskRel := taskRelativePrefix(cwd, taskDir); taskRel != "" && migrate {
		pf.WillMigrateLedger = true
		pf.LedgerTargetDir = filepath.Join(workspaceCwd, filepath.FromSlash(taskRel))
	}
	if !alreadyMerged {
		pf.BlockedReason = "任务分支尚未合入目标分支；为防止丢失代码，必须先完成合并才允许清理 Worktree"
		return pf
	}
	if !cleanBusiness {
		pf.BlockedReason = "Worktree 存在未提交的业务代码改动，请先提交或处理后再清理"
		return pf
	}
	pf.Eligible = true
	return pf
}

// InspectDeliveryFileDiff returns a bounded unified diff for a single file
// across base..HEAD or for one specific commit SHA.
func InspectDeliveryFileDiff(ctx context.Context, taskDir, cwd string, req DeliveryRequest) (*DeliveryFileDiff, error) {
	relPath := strings.TrimSpace(req.Path)
	if relPath == "" || filepath.IsAbs(relPath) || strings.Contains(relPath, "\x00") {
		return nil, fmt.Errorf("file-diff requires a valid relative path")
	}
	cleanRel := filepath.ToSlash(filepath.Clean(relPath))
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, "../") {
		return nil, fmt.Errorf("file-diff path escapes repository root")
	}
	var args []string
	var st *state.State
	if taskDir != "" {
		st, _ = state.Load(taskDir)
	}
	base := strings.TrimSpace(req.Base)
	commit := strings.TrimSpace(req.Commit)
	if commit != "" {
		if strings.HasPrefix(commit, "-") || strings.ContainsAny(commit, "\x00\r\n ") {
			return nil, fmt.Errorf("invalid commit selector")
		}
		args = []string{"show", "--format=", "--unified=3", commit, "--", cleanRel}
	} else {
		if base == "" {
			ws := resolveDeliveryWorkspaceCwd(ctx, cwd, st)
			base = resolveDeliveryBaseBranch(ctx, cwd, ws, "", "", st)
		}
		if strings.HasPrefix(base, "-") || strings.ContainsAny(base, "\x00\r\n ") {
			return nil, fmt.Errorf("invalid base branch")
		}
		args = []string{"diff", "--unified=3", base + "...HEAD", "--", cleanRel}
	}
	out, err := deliveryGit(ctx, cwd, args...)
	if err != nil {
		return nil, err
	}
	if commit == "" && strings.TrimSpace(out) == "" {
		if mergeSHA := resolveMergedCommitSHA(ctx, cwd, st); mergeSHA != "" {
			if mergedOut, mErr := deliveryGit(ctx, cwd, "show", "--format=", "--unified=3", mergeSHA, "--", cleanRel); mErr == nil && strings.TrimSpace(mergedOut) != "" {
				out = mergedOut
				commit = mergeSHA
			}
		}
	}
	binary := strings.Contains(out, "Binary files ") || strings.Contains(out, "GIT binary patch")
	truncated := false
	if len(out) > deliveryMaxDiffBytes {
		out = out[:deliveryMaxDiffBytes]
		truncated = true
	}
	return &DeliveryFileDiff{
		Path:      cleanRel,
		Base:      base,
		Commit:    commit,
		Diff:      out,
		Truncated: truncated,
		Binary:    binary,
	}, nil
}

var defaultIgnoredTreeNames = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	".DS_Store":    true,
	"__pycache__":  true,
}

// InspectDeliveryTree lists one directory inside either the task worktree or
// the task ledger directory, enforcing strict realpath containment.
func InspectDeliveryTree(ctx context.Context, taskDir, cwd string, req DeliveryRequest) (*DeliveryTree, error) {
	rootKind := req.Root
	if rootKind == "" {
		rootKind = "worktree"
	}
	var baseDir string
	switch rootKind {
	case "worktree":
		baseDir = cwd
	case "ledger":
		baseDir = taskDir
	default:
		return nil, fmt.Errorf("tree root must be worktree or ledger")
	}
	resolvedBase, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		return nil, fmt.Errorf("resolve tree root: %w", err)
	}
	relDir := strings.TrimSpace(req.Dir)
	targetDir := resolvedBase
	cleanRelDir := ""
	if relDir != "" && relDir != "." {
		if filepath.IsAbs(relDir) || strings.Contains(relDir, "\x00") {
			return nil, fmt.Errorf("tree dir must be relative")
		}
		cleanRelDir = filepath.ToSlash(filepath.Clean(relDir))
		if cleanRelDir == ".." || strings.HasPrefix(cleanRelDir, "../") {
			return nil, fmt.Errorf("tree dir escapes root")
		}
		candidate := filepath.Join(resolvedBase, filepath.FromSlash(cleanRelDir))
		resolvedTarget, targetErr := filepath.EvalSymlinks(candidate)
		if targetErr != nil {
			return nil, fmt.Errorf("resolve tree dir: %w", targetErr)
		}
		if resolvedTarget != resolvedBase && !strings.HasPrefix(resolvedTarget, resolvedBase+string(filepath.Separator)) {
			return nil, fmt.Errorf("tree dir escapes root via symlink")
		}
		targetDir = resolvedTarget
	}

	// Map changed files from base..HEAD when browsing worktree so tree rows can show Git badges.
	statusMap := map[string]string{}
	if rootKind == "worktree" {
		var st *state.State
		if taskDir != "" {
			st, _ = state.Load(taskDir)
		}
		ws := resolveDeliveryWorkspaceCwd(ctx, cwd, st)
		base := resolveDeliveryBaseBranch(ctx, cwd, ws, "", "", st)
		taskRel := taskRelativePrefix(cwd, taskDir)
		diffFiles, _, _ := readDeliveryDiffSummary(ctx, cwd, base, taskRel)
		if len(diffFiles) == 0 {
			if mergeSHA := resolveMergedCommitSHA(ctx, cwd, st); mergeSHA != "" {
				diffFiles, _, _ = readDeliveryCommitDiffSummary(ctx, cwd, mergeSHA, taskRel)
			}
		}
		for _, f := range diffFiles {
			statusMap[f.Path] = f.Status
		}
	}

	dirEntries, err := os.ReadDir(targetDir)
	if err != nil {
		return nil, err
	}
	entries := make([]DeliveryTreeEntry, 0, len(dirEntries))
	truncated := false
	for _, de := range dirEntries {
		name := de.Name()
		if !req.ShowHidden && (defaultIgnoredTreeNames[name] || strings.HasPrefix(name, ".")) {
			continue
		}
		relPath := name
		if cleanRelDir != "" {
			relPath = cleanRelDir + "/" + name
		}
		kind := "file"
		var size int64
		if de.IsDir() {
			kind = "dir"
		} else if info, infoErr := de.Info(); infoErr == nil {
			size = info.Size()
		}
		entries = append(entries, DeliveryTreeEntry{
			Name:   name,
			Path:   relPath,
			Kind:   kind,
			Size:   size,
			Status: statusMap[relPath],
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind == "dir"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	if len(entries) > deliveryMaxTreeItems {
		entries = entries[:deliveryMaxTreeItems]
		truncated = true
	}
	return &DeliveryTree{
		Root:       rootKind,
		BaseDir:    resolvedBase,
		Dir:        cleanRelDir,
		Entries:    entries,
		Truncated:  truncated,
		ShowHidden: req.ShowHidden,
	}, nil
}
