package replay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/converge"
	"github.com/ckanner/flywheel/internal/sandbox"
)

// Trial C / C2 replay (plan.md 16, first group): the receipts reviewers wrote
// in experiments/c-run and c2-run go through converge.Ledger.Review again.
// Test-strength closures re-run every recorded mutation on the round's
// candidate, whole and per hunk, in a throwaway copy; changed lines come from
// `git diff` of the recorded candidate trees. The experiment work directories
// are only read: everything that writes happens under TrialConfig.Tmp.

// runCmd runs one command; tests replace it to inject failures.
var runCmd = runLocal

// TrialConfig names the inputs; nothing is hard-coded.
type TrialConfig struct {
	RunDirs      []string // experiments/c-run, experiments/c2-run
	CriteriaDir  string   // experiments/criteria
	ReviewsDir   string   // experiments/reviews (experiment A receipts = round 1)
	Tmp          string   // scratch directory for clones
	Only         []string // product IDs; empty = all
	CheckTimeout time.Duration
	// Deps holds dependencies installed once (npm ci) from the work
	// directories' lock file: its package-lock.json and node_modules. When
	// set, node_modules is copied into each work directory's clone, so every
	// candidate and check copy has it; the work directories stay untouched.
	Deps string
}

type trialProduct struct {
	ID         string `json:"id"`
	Packet     string `json:"packet"`
	WorkDir    string `json:"workDir"`
	Branch     string `json:"branch"`
	ASnapshot  string `json:"snapshotOfAProduct"`
	Round1Tree string `json:"round1Tree"`
	RedoOf     string `json:"redoOf"`
	Outcome    string `json:"outcome"`
	PassRound  int    `json:"passRound"`
	Ledger     []struct {
		ID           string `json:"id"`
		TestStrength bool   `json:"testStrength"`
		OpenedRound  int    `json:"openedRound"`
	} `json:"ledger"`
	Rounds []trialRound `json:"rounds"`
}

type trialRound struct {
	N             int    `json:"n"`
	CandidateTree string `json:"candidateTree"`
	Closure       []struct {
		ID         string `json:"id"`
		Source     string `json:"source"`
		Result     string `json:"result"`
		HunksAlone []struct {
			Index            int  `json:"index"`
			Applied          bool `json:"applied"`
			StillPassesAlone bool `json:"stillPassesAlone"`
		} `json:"hunksAlone"`
	} `json:"closure"`
	Reviews []struct {
		Seq           int      `json:"seq"`
		ReturnReasons []string `json:"returnReasons"`
	} `json:"reviews"`
	Carried []struct {
		ID       string `json:"id"`
		Reported string `json:"reported"`
		Engine   string `json:"engine"`
		Final    string `json:"final"`
	} `json:"carried"`
	New []struct {
		ID              string `json:"id"`
		Admitted        bool   `json:"admitted"`
		Category        string `json:"category"`
		TargetOnChanged bool   `json:"targetOnChanged"`
	} `json:"new"`
	Decision struct {
		Action  string `json:"Action"`
		Pattern string `json:"Pattern"`
	} `json:"decision"`
	Scrub struct {
		Replacements [][2]string `json:"replacements"`
	} `json:"scrub"`
}

type reviewRecord struct {
	Receipt  converge.ReviewReceipt `json:"receipt"`
	Findings []recordedAdmission    `json:"findings"`
	Scrub    struct {
		Replacements [][2]string `json:"replacements"`
	} `json:"scrub"`
}

// recordedAdmission is experiment A's admission of a round-1 finding.
type recordedAdmission struct {
	ID           string `json:"id"`
	Admitted     bool   `json:"admitted"`
	Downgrade    string `json:"downgrade"`
	TestStrength bool   `json:"testStrength"`
}

type criteriaFile struct {
	ID           string                     `json:"id"`
	Requirements []string                   `json:"requirements"`
	Criteria     []converge.PacketCriterion `json:"criteria"`
}

// ReceiptReplay is one receipt as the package saw it.
type ReceiptReplay struct {
	Seq            int
	Amended        bool // missing still-open explanations filled by the replay
	Result         converge.ReviewResult
	RecordedReturn []string // the experiment's return reasons for this call
}

// RoundReplay is one trial round replayed.
type RoundReplay struct {
	N            int
	Tree         string
	Changes      converge.Changes
	Receipts     []ReceiptReplay
	Recorded     trialRound
	Stuck        string // why the replay could not go on
	ChangedLines int
}

// ProductReplay is one trial product replayed.
type ProductReplay struct {
	ID, Packet, Run string
	Round1Tree      string
	Round1Computed  bool
	Round1Recorded  []recordedAdmission
	Recorded        trialProduct
	Rounds          []RoundReplay
	Ledger          *converge.Ledger
	MutationRuns    int
	BaselineRuns    int // checks run on an untouched copy of a round's candidate
	TimeoutReruns   int
	Err             string
}

// projectChecks mirrors the trial's project standard (experiments/runner/criteria.go).
var projectChecks = []string{"npm run typecheck", "npm run check:boundaries", "npm test", "npm run test:coverage", "npm run test:perf", "npm run build"}

var testPathRe = regexp.MustCompile(`^(tests|e2e)/|\.(test|spec)\.[cm]?[jt]sx?$`)

func normCmd(s string) string { return strings.Join(strings.Fields(s), " ") }

// trialContract adds the trial's contract-path rule (oracles, spec.md and
// task packets of the ledger) to the packet's criteria.
type trialContract struct {
	*converge.Contract
	slug string
}

func (c trialContract) IsContractPath(p string) bool {
	q, ok := converge.CleanPath(p)
	if !ok {
		return false
	}
	led := "docs/" + c.slug + "/"
	return strings.HasPrefix(q, led+"oracles/") || q == led+"spec.md" || (strings.HasPrefix(q, led+"task-packet-") && strings.HasSuffix(q, ".md"))
}

// ReplayTrials replays every product under the run directories.
func ReplayTrials(cfg TrialConfig) ([]ProductReplay, error) {
	var out []ProductReplay
	for _, run := range cfg.RunDirs {
		ents, err := os.ReadDir(run)
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			pj := filepath.Join(run, e.Name(), "product.json")
			if _, err := os.Stat(pj); err != nil {
				continue
			}
			if len(cfg.Only) > 0 && !containsStr(cfg.Only, e.Name()) {
				continue
			}
			pr := replayProduct(cfg, run, filepath.Join(run, e.Name()))
			out = append(out, pr)
		}
	}
	return out, nil
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func readJSON(p string, v any) error {
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	return nil
}

// trial is the working state of one product replay.
type trial struct {
	cfg       TrialConfig
	dir       string // the product's record directory
	tmp       string
	base      string // clone of the work directory (object store with every candidate tree)
	slug      string
	p         *ProductReplay
	cands     map[int]string
	files     map[string][]byte
	mutCache  map[string]converge.MutationResult
	baseCache map[string]converge.Baseline
}

func replayProduct(cfg TrialConfig, run, dir string) ProductReplay {
	pr := ProductReplay{Run: filepath.Base(run)}
	t := &trial{cfg: cfg, dir: dir, p: &pr, cands: map[int]string{}, files: map[string][]byte{}, mutCache: map[string]converge.MutationResult{},
		baseCache: map[string]converge.Baseline{}}
	if err := t.run(); err != nil {
		pr.Err = err.Error()
	}
	return pr
}

func (t *trial) git(dir string, args ...string) (string, error) {
	return t.cmd(dir, nil, "git", append([]string{"--no-optional-locks"}, args...)...)
}

func (t *trial) cmd(dir string, env []string, name string, args ...string) (string, error) {
	r := runCmd(name, args, cmdOpts{Cwd: dir, Env: env, WallTimeoutMs: 10 * 60 * 1000})
	if r.SpawnError != "" {
		return "", fmt.Errorf("%s %v: %s", name, args, r.SpawnError)
	}
	if r.ExitCode == nil || *r.ExitCode != 0 {
		return "", fmt.Errorf("%s %v: %s", name, args, strings.TrimSpace(r.Stdout+r.Stderr))
	}
	return strings.TrimRight(r.Stdout, "\n"), nil
}

// clone makes an APFS (copy-on-write where available) copy of src.
func (t *trial) clone(src, name string) (string, error) {
	dst := filepath.Join(t.tmp, name)
	if _, err := t.cmd("", nil, "/bin/cp", sandbox.CopyFlags, src, dst); err != nil {
		return "", err
	}
	return dst, nil
}

func (t *trial) run() error {
	var p trialProduct
	if err := readJSON(filepath.Join(t.dir, "product.json"), &p); err != nil {
		return err
	}
	t.p.ID, t.p.Packet, t.p.Recorded = p.ID, p.Packet, p
	parts := strings.Split(p.Branch, "/")
	if len(parts) != 3 {
		return fmt.Errorf("branch %q is not flywheel/<slug>/<packet>", p.Branch)
	}
	t.slug = parts[1]
	var cf criteriaFile
	if err := readJSON(filepath.Join(t.cfg.CriteriaDir, p.Packet+".json"), &cf); err != nil {
		return err
	}
	var rec reviewRecord
	if err := readJSON(filepath.Join(t.cfg.ReviewsDir, p.ID+"-sol", "record.json"), &rec); err != nil {
		return err
	}
	t.p.Round1Recorded = rec.Findings
	t.tmp = filepath.Join(t.cfg.Tmp, t.p.Run, p.ID)
	if _, err := os.Stat(t.tmp); err == nil {
		return fmt.Errorf("%s already exists: give an empty -tmp", t.tmp)
	}
	if err := os.MkdirAll(t.tmp, 0o755); err != nil {
		return err
	}
	var err error
	if t.base, err = t.clone(p.WorkDir, "base"); err != nil {
		return err
	}
	if t.cfg.Deps != "" {
		if err := t.addDeps(); err != nil {
			return err
		}
	}
	t.p.Round1Tree = p.Round1Tree
	if t.p.Round1Tree == "" {
		if t.p.Round1Tree, err = t.treeOf(p.ASnapshot); err != nil {
			return err
		}
		t.p.Round1Computed = true
	}
	contract := trialContract{Contract: &converge.Contract{TaskIDs: cf.Requirements,
		Packets: []converge.Packet{{ID: p.Packet, Requirements: cf.Requirements, Criteria: cf.Criteria}}}, slug: t.slug}
	allowed := map[string]bool{}
	for _, c := range projectChecks {
		allowed[c] = true
	}
	for _, c := range cf.Criteria {
		if c.Judge == converge.JudgeCheck && c.Cmd != "" {
			allowed[normCmd(c.Cmd)] = true
		}
	}
	led := "docs/" + t.slug + "/"
	ctx := converge.AdmitContext{Scope: p.Packet, Contract: contract,
		IsCheckPath: func(q string) bool { return testPathRe.MatchString(q) || strings.HasPrefix(q, led+"oracles/") },
		IsEngineData: func(q string) bool {
			return q == led+"state.json" || q == led+"metrics.jsonl" || q == led+"orchestrator.log" || strings.HasPrefix(q, led+"reports/")
		},
		IsAllowedCheck: func(c string) bool { return allowed[normCmd(c)] },
		IsTestPath:     testPathRe.MatchString}
	t.p.Ledger = converge.NewLedger(converge.Scope{Artifact: p.Packet}, converge.Options{Main: converge.KindCode, ExpectedRounds: 3, ChurnWindow: 3})
	trees := []string{t.p.Round1Tree}
	for _, r := range p.Rounds[1:] {
		trees = append(trees, r.CandidateTree)
	}
	for i, tree := range trees {
		n := i + 1
		rr := RoundReplay{N: n, Tree: tree}
		if i < len(p.Rounds) {
			rr.Recorded = p.Rounds[i]
		}
		repl := rec.Scrub.Replacements
		if n > 1 {
			repl = rr.Recorded.Scrub.Replacements
			if rr.Changes, err = t.changes(trees[i-1], tree); err != nil {
				return err
			}
			for _, ls := range rr.Changes.Lines {
				for _, x := range ls {
					rr.ChangedLines += x.End - x.Start + 1
				}
			}
		}
		c := ctx
		c.Repo = t.repo(tree, repl)
		c.RunMutation = func(m converge.Mutation) converge.MutationResult { return t.mutate(n, tree, m) }
		readReceipt := func(seq int) (converge.ReviewReceipt, bool, error) {
			if n == 1 {
				return rec.Receipt, seq == 0, nil
			}
			var rc converge.ReviewReceipt
			err := readJSON(filepath.Join(t.dir, fmt.Sprintf("round-%d", n), "review", fmt.Sprintf("receipt-%d.json", seq)), &rc)
			if os.IsNotExist(err) {
				return rc, false, nil
			}
			return rc, err == nil, err
		}
		for seq := 0; ; seq++ {
			rc, ok, err := readReceipt(seq)
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			res := t.p.Ledger.Review(converge.ReviewInput{Receipt: rc, Context: c, Changes: map[string]converge.Changes{converge.KindCode: rr.Changes}, CandidateID: tree})
			x := ReceiptReplay{Seq: seq, Result: res}
			for _, rv := range rr.Recorded.Reviews {
				if rv.Seq == seq {
					x.RecordedReturn = rv.ReturnReasons
				}
			}
			rr.Receipts = append(rr.Receipts, x)
			if len(res.Unverifiable) > 0 {
				// The engine stops here and asks the user (plan.md 5.1): a
				// check that fails on the untouched copy decides nothing.
				rr.Stuck = "核对不了：" + unverifiableText(res.Unverifiable)
				break
			}
			if !res.Returned {
				break
			}
			if _, more, _ := readReceipt(seq + 1); more {
				continue
			}
			// The reviewer's last receipt is still returned under the current
			// rules. Only a missing still-open explanation can be filled in
			// without a model; anything else stops this product here.
			amended, why := amend(rc, res.Reasons)
			if why != "" {
				rr.Stuck = why
				break
			}
			res = t.p.Ledger.Review(converge.ReviewInput{Receipt: amended, Context: c, Changes: map[string]converge.Changes{converge.KindCode: rr.Changes}, CandidateID: tree})
			rr.Receipts = append(rr.Receipts, ReceiptReplay{Seq: seq, Amended: true, Result: res})
			// The amended receipt differs only in still-open explanations: the
			// same mutations run, and their results (baselines included) are
			// cached per round, so it cannot meet a broken facility the
			// original receipt did not.
			if res.Returned {
				rr.Stuck = "amended receipt still returned"
			}
			break
		}
		t.p.Rounds = append(t.p.Rounds, rr)
		if rr.Stuck != "" {
			break
		}
	}
	return nil
}

// AmendNote marks explanations the replay had to fill in: trial C's
// receipts had no "unresolved" field.
const AmendNote = "（回放补：这份回执写于“仍在要附说明”之前，没有这个字段）"

func amend(rc converge.ReviewReceipt, reasons []converge.ReturnReason) (converge.ReviewReceipt, string) {
	fill := map[string]bool{}
	for _, r := range reasons {
		if r.Code != converge.ReturnStillOpenNoReason {
			return rc, fmt.Sprintf("%s %s: cannot be filled without the reviewer", r.Code, r.ID)
		}
		fill[r.ID] = true
	}
	out := rc
	out.Carried = append([]converge.CarriedStatus(nil), rc.Carried...)
	for i := range out.Carried {
		if fill[out.Carried[i].ID] {
			out.Carried[i].Unresolved = AmendNote
		}
	}
	return out, ""
}

// addDeps copies the shared installed dependencies into the base clone, from
// which every round's candidate and every check copy is cloned. They must have
// been installed from the same lock file as the work directory's. "dir/." is
// copied as the contents of dir: a node_modules that exists (holding the
// trial's caches) keeps its files, a missing one is created.
func (t *trial) addDeps() error {
	want, err := os.ReadFile(filepath.Join(t.cfg.Deps, "package-lock.json"))
	if err != nil {
		return fmt.Errorf("dependencies: %w", err)
	}
	got, err := os.ReadFile(filepath.Join(t.base, "package-lock.json"))
	if err != nil {
		return fmt.Errorf("dependencies: %w", err)
	}
	if !bytes.Equal(want, got) {
		return fmt.Errorf("dependencies: %s was installed from another lock file than this work directory's", t.cfg.Deps)
	}
	if _, err := t.cmd("", nil, "/bin/cp", sandbox.CopyFlags, filepath.Join(t.cfg.Deps, "node_modules")+"/.", filepath.Join(t.base, "node_modules")); err != nil {
		return fmt.Errorf("dependencies: %w", err)
	}
	return nil
}

// treeOf computes the content tree of a directory the way the experiment did
// (`git add -A; git write-tree`), writing only into the base clone's object
// store, with a separate index and a throwaway copy of the directory.
func (t *trial) treeOf(dir string) (string, error) {
	work, err := t.clone(dir, "round1")
	if err != nil {
		return "", err
	}
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(t.tmp, "round1.index"), "GIT_DIR=" + filepath.Join(t.base, ".git"), "GIT_WORK_TREE=" + work}
	if _, err := t.cmd(work, env, "git", "add", "-A"); err != nil {
		return "", err
	}
	return t.cmd(work, env, "git", "write-tree")
}

// changes diffs two candidate trees, excluding the ledger's reports as the
// experiment did.
func (t *trial) changes(prev, cur string) (converge.Changes, error) {
	d, err := t.git(t.base, "diff", "-U0", "--no-color", "--no-renames", "--no-ext-diff", prev, cur, "--", ".", ":(exclude)docs/"+t.slug+"/reports")
	if err != nil {
		return converge.Changes{}, err
	}
	return converge.ChangesFromDiff(d + "\n")
}

type treeRepo struct {
	t    *trial
	tree string
	repl [][2]string
}

// ReadFile reads a file of the candidate tree, seen through the same path
// replacement the reviewer's scrubbed clone received.
func (r treeRepo) ReadFile(p string) ([]byte, error) {
	key := r.tree + ":" + p
	b, ok := r.t.files[key]
	if !ok {
		res := runCmd("git", []string{"--no-optional-locks", "cat-file", "blob", key}, cmdOpts{Cwd: r.t.base, WallTimeoutMs: 60 * 1000})
		if res.SpawnError != "" || res.ExitCode == nil || *res.ExitCode != 0 {
			return nil, fmt.Errorf("%s: not in the candidate", p)
		}
		b = []byte(res.Stdout)
		r.t.files[key] = b
	}
	s := string(b)
	for _, x := range r.repl {
		s = strings.ReplaceAll(s, x[0], x[1])
	}
	return []byte(s), nil
}

func (t *trial) repo(tree string, repl [][2]string) converge.Repo {
	return treeRepo{t: t, tree: tree, repl: repl}
}

// candidate returns a directory holding round n's candidate, restored from
// its tree in a clone of the base (node_modules and other ignored files stay).
func (t *trial) candidate(n int, tree string) (string, error) {
	if d, ok := t.cands[n]; ok {
		return d, nil
	}
	d, err := t.clone(t.base, fmt.Sprintf("cand-%d", n))
	if err != nil {
		return "", err
	}
	for _, args := range [][]string{{"read-tree", tree}, {"checkout-index", "-a", "-f"}, {"clean", "-fdq"}, {"reset", "-q"}} {
		if _, err := t.git(d, args...); err != nil {
			return "", err
		}
	}
	t.cands[n] = d
	return d, nil
}

var (
	failedTestsRe = regexp.MustCompile(`Tests\s+(\d+) failed`)
	timeoutErrRe  = regexp.MustCompile(`TestTimeoutError|Test timed out in \d+ms`)
)

// onlyVitestTimeouts mirrors the experiment's one-time rerun rule: a check
// that failed only on vitest timeouts runs once more.
func onlyVitestTimeouts(out string) bool {
	m := failedTestsRe.FindStringSubmatch(out)
	if m == nil {
		return false
	}
	var failed int
	fmt.Sscan(m[1], &failed)
	return failed > 0 && strings.Count(out, "Test timed out in") >= failed && !strings.Contains(out, "AssertionError") && timeoutErrRe.MatchString(out)
}

// unverifiableText names each check that did not hold on the untouched copy.
func unverifiableText(us []converge.Unverifiable) string {
	var parts []string
	for _, u := range us {
		how := "没跑完"
		if u.Ran {
			how = "跑不过"
		}
		parts = append(parts, fmt.Sprintf("`%s` 在没改的副本上就%s", u.Cmd, how))
	}
	return strings.Join(parts, "；")
}

// runCheck runs a check command in dir with the experiment's one-time rerun
// rule: a check that failed only on vitest timeouts runs once more.
func (t *trial) runCheck(dir, cmd string) (ran, passed bool, out string) {
	check := func() (cmdResult, string) {
		r := runCmd("/bin/sh", []string{"-c", cmd}, cmdOpts{Cwd: dir, WallTimeoutMs: t.cfg.CheckTimeout.Milliseconds(),
			Env: []string{"FORCE_COLOR=0", "NO_COLOR=1", "CI=1"}})
		return r, r.Stdout + r.Stderr
	}
	r, out := check()
	if r.ExitCode != nil && *r.ExitCode != 0 && onlyVitestTimeouts(out) {
		t.p.TimeoutReruns++
		r, out = check()
	}
	ran = r.SpawnError == "" && !r.TimedOut && r.ExitCode != nil
	return ran, ran && *r.ExitCode == 0, out
}

// tailText keeps the end of a check's output.
func tailText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// baseline runs a check on an untouched copy of round n's candidate, once per
// round and command (plan.md 5.1 "引擎只认它核对得了的"): only a check that
// runs to completion and passes there says anything about a mutation.
func (t *trial) baseline(n int, tree, cmd string) converge.Baseline {
	key := fmt.Sprintf("%d\x00%s", n, normCmd(cmd))
	if b, ok := t.baseCache[key]; ok {
		return b
	}
	b := t.baselineOnce(n, tree, cmd)
	t.baseCache[key] = b
	return b
}

func (t *trial) baselineOnce(n int, tree, cmd string) converge.Baseline {
	cand, err := t.candidate(n, tree)
	if err != nil {
		return converge.Baseline{Output: "the candidate could not be restored: " + err.Error()}
	}
	t.p.BaselineRuns++
	dir, err := t.clone(cand, fmt.Sprintf("b-%d", t.p.BaselineRuns))
	if err != nil {
		return converge.Baseline{Output: "the untouched copy could not be made: " + err.Error()}
	}
	defer os.RemoveAll(dir)
	ran, passed, out := t.runCheck(dir, cmd)
	b := converge.Baseline{Ran: ran, Passed: passed}
	if !b.Holds() {
		b.Output = tailText(out, 4000)
	}
	return b
}

// mutate applies a mutation to a copy of round n's candidate and runs its
// check, after the same check held on an untouched copy. Results are cached
// per round, patch and command.
func (t *trial) mutate(n int, tree string, m converge.Mutation) converge.MutationResult {
	key := fmt.Sprintf("%d\x00%s\x00%s", n, m.Patch, m.Cmd)
	if r, ok := t.mutCache[key]; ok {
		return r
	}
	r := t.mutateOnce(n, tree, m)
	t.mutCache[key] = r
	return r
}

func (t *trial) mutateOnce(n int, tree string, m converge.Mutation) converge.MutationResult {
	b := t.baseline(n, tree, m.Cmd)
	if !b.Holds() {
		return converge.MutationResult{Baseline: b}
	}
	cand, _ := t.candidate(n, tree) // restored by the baseline already
	t.p.MutationRuns++
	name := fmt.Sprintf("m-%d", t.p.MutationRuns)
	dir, err := t.clone(cand, name)
	if err != nil {
		// Not the reviewer's patch: the facility could not make the copy.
		return converge.MutationResult{Baseline: converge.Baseline{Output: "the changed copy could not be made: " + err.Error()}}
	}
	defer os.RemoveAll(dir)
	patch := m.Patch
	if !strings.HasSuffix(patch, "\n") {
		patch += "\n"
	}
	pf := filepath.Join(t.tmp, name+".patch")
	if err := os.WriteFile(pf, []byte(patch), 0o644); err != nil {
		return converge.MutationResult{Baseline: converge.Baseline{Output: "the patch could not be written: " + err.Error()}}
	}
	defer os.Remove(pf)
	if _, err := t.git(dir, "apply", "--whitespace=nowarn", pf); err != nil {
		return converge.MutationResult{Baseline: b}
	}
	ran, passed, _ := t.runCheck(dir, m.Cmd)
	return converge.MutationResult{Baseline: b, Applied: true, Ran: ran, Passed: passed}
}

// ---- comparison helpers used by the report ----

// recordedFinal maps the experiment's carried finals.
func (rr RoundReplay) recordedFinal(id string) (reported, engine, final string) {
	for _, c := range rr.Recorded.Carried {
		if c.ID == id {
			return c.Reported, c.Engine, c.Final
		}
	}
	return "", "", ""
}

// lastAccepted is the receipt the round was decided on (nil if none).
func (rr RoundReplay) lastAccepted() *ReceiptReplay {
	for i := len(rr.Receipts) - 1; i >= 0; i-- {
		if res := rr.Receipts[i].Result; !res.Returned && len(res.Unverifiable) == 0 {
			return &rr.Receipts[i]
		}
	}
	return nil
}
