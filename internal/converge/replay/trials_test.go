package replay

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/converge"
)

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

const twoHunkPatch = "diff --git a/src/a.js b/src/a.js\n--- a/src/a.js\n+++ b/src/a.js\n" +
	"@@ -1,3 +1,3 @@\n a1\n-a2\n+a2 MUT1\n a3\n" +
	"@@ -7,3 +7,3 @@\n a7\n-a8\n+a8 MUT2\n a9\n"

// trialFixture builds a work directory whose object store holds three
// candidate trees, an a- snapshot of round 1, criteria, experiment-A records
// and two runs of trial records.
//
//	round 1: check.sh passes everything (the mutation is admitted)
//	round 2: check.sh catches MUT1 only (hunk 2 still passes); line 5 changes
//	round 3: check.sh catches both hunks
type trialFix struct {
	root, work, aSnap, criteria, reviews, run1, run2 string
	trees                                            [3]string
}

func writeRound(t *testing.T, dir, check, line5 string) {
	writeFile(t, filepath.Join(dir, "src/a.js"), "a1\na2\na3\na4\n"+line5+"\na6\na7\na8\na9\n")
	writeFile(t, filepath.Join(dir, "tests/a.test.js"), "t1\nt2\n")
	writeFile(t, filepath.Join(dir, "check.sh"), check+"\n")
}

func trialFixture(t *testing.T) trialFix {
	f := trialFix{root: t.TempDir()}
	f.work = filepath.Join(f.root, "w")
	gitT(t, f.root, "init", "-q", "w")
	writeFile(t, filepath.Join(f.work, ".gitignore"), "node_modules/\n")
	writeFile(t, filepath.Join(f.work, "node_modules/keep.txt"), "kept across restores\n")
	rounds := []struct{ check, line5 string }{
		{"exit 0", "a5"},
		{"! grep -q MUT1 src/a.js", "a5x"},
		{"! grep -q MUT src/a.js", "a5x"},
	}
	for i, r := range rounds {
		writeRound(t, f.work, r.check, r.line5)
		gitT(t, f.work, "add", "-A")
		f.trees[i] = gitT(t, f.work, "write-tree")
		if i == 0 {
			gitT(t, f.work, "commit", "-q", "-m", "base")
		}
	}
	gitT(t, f.work, "reset", "-q")
	f.aSnap = filepath.Join(f.root, "a-w")
	writeRound(t, f.aSnap, rounds[0].check, rounds[0].line5)
	writeFile(t, filepath.Join(f.aSnap, ".gitignore"), "node_modules/\n")
	f.criteria = filepath.Join(f.root, "criteria")
	writeJSON(t, filepath.Join(f.criteria, "P.json"), hf{"id": "P", "requirements": []string{"R-1"}, "criteria": []hf{
		{"id": "P/A1.1", "judge": "check", "covers": []string{"R-1"}, "cmd": "sh  check.sh", "pass": "exit-0"},
		{"id": "P/A2", "judge": "review", "covers": []string{"R-1"}},
	}})
	f.reviews = filepath.Join(f.root, "reviews")
	f.run1 = filepath.Join(f.root, "c-run")
	f.run2 = filepath.Join(f.root, "c2-run")
	return f
}

func tsFinding() hf {
	return hf{"id": "T-1", "severity": "blocker", "target": hf{"kind": "file", "path": "tests/a.test.js"}, "basis": hf{"criterion-id": "P/A1.1"},
		"evidence": []hf{{"kind": "file-lines", "path": "tests/a.test.js", "start-line": 1, "end-line": 1, "quote": "t1"}},
		"mutation": hf{"patch": strings.TrimSuffix(twoHunkPatch, "\n"), "cmd": "sh check.sh"}}
}

func lineEv(n int, q string) []hf {
	return []hf{{"kind": "file-lines", "path": "src/a.js", "start-line": n, "end-line": n, "quote": q}}
}

// writeProduct writes one product of a run; extra edits the product JSON.
func (f trialFix) writeProduct(t *testing.T, run, id string, product hf, receipts map[int][]hf) {
	writeJSON(t, filepath.Join(run, id, "product.json"), product)
	for n, rs := range receipts {
		for seq, rc := range rs {
			writeJSON(t, filepath.Join(run, id, "round-"+itoa(n), "review", "receipt-"+itoa(seq)+".json"), rc)
		}
	}
	writeJSON(t, filepath.Join(f.reviews, id+"-sol", "record.json"), hf{
		"receipt": hf{"round": 1, "findings": []hf{tsFinding(),
			{"id": "F-1", "severity": "blocker", "target": hf{"kind": "file", "path": "src/a.js"}, "basis": hf{"criterion-id": "P/A2"}, "evidence": lineEv(4, "a4")},
			{"id": "G-1", "severity": "blocker", "target": hf{"kind": "file", "path": "src/a.js"}, "basis": hf{"criterion-id": "P/A2"}, "evidence": lineEv(4, "/work/a4")},
		}},
		"findings": []hf{{"id": "T-1", "admitted": true, "testStrength": true}, {"id": "F-1", "admitted": true}, {"id": "G-1", "admitted": false, "downgrade": "evidence-mismatch"}},
		"scrub":    hf{"replacements": [][2]string{{"/nowhere", "/review"}}},
	})
}

func itoa(n int) string { return string(rune('0' + n)) }

func (f trialFix) goodProduct(t *testing.T) {
	f.writeProduct(t, f.run1, "P-r1", hf{"id": "P-r1", "packet": "P", "workDir": f.work, "branch": "flywheel/slug/P", "snapshotOfAProduct": f.aSnap,
		"outcome": "pass", "passRound": 3, "ledger": []hf{{"id": "T-1", "testStrength": true, "openedRound": 1}},
		"rounds": []hf{{"n": 1},
			{"n": 2, "candidateTree": f.trees[1], "reviews": []hf{{"seq": 0, "returnReasons": []string{"rule 1: F-1 without unresolved"}}, {"seq": 1}},
				"closure":  []hf{{"id": "T-1", "source": "pre-review", "result": "caught", "hunksAlone": []hf{{"index": 1, "applied": true}, {"index": 2, "applied": true, "stillPassesAlone": true}}}},
				"carried":  []hf{{"id": "T-1", "reported": "resolved", "engine": "caught", "final": "closed"}},
				"new":      []hf{{"id": "N-1", "admitted": true, "category": "changed-file", "targetOnChanged": true}},
				"decision": hf{"Action": "continue"}, "scrub": hf{"replacements": [][2]string{{"/nowhere", "/review"}}}},
			{"n": 3, "candidateTree": f.trees[2], "decision": hf{"Action": "pass"}},
		}}, map[int][]hf{
		2: {
			{"round": 2, "carried": []hf{{"id": "F-1", "status": "still-open", "evidence": lineEv(4, "a4")}, {"id": "T-1", "status": "resolved"}}},
			{"round": 2, "carried": []hf{{"id": "F-1", "status": "still-open", "unresolved": "a4 unchanged", "evidence": lineEv(4, "a4")}, {"id": "T-1", "status": "resolved"}},
				"findings": []hf{{"id": "N-1", "severity": "blocker", "target": hf{"kind": "file", "path": "src/a.js"}, "basis": hf{"criterion-id": "P/A2"}, "evidence": lineEv(5, "a5x"), "distinct-from": "F-1"}}},
		},
		3: {
			{"round": 3, "carried": []hf{{"id": "F-1", "status": "still-open", "evidence": lineEv(4, "a4")}, {"id": "T-1", "status": "still-open", "unresolved": "hunk 2", "evidence": lineEv(8, "a8")}, {"id": "N-1", "status": "resolved", "evidence": lineEv(5, "a5x")}}},
		},
	})
}

func TestReplayTrialsEndToEnd(t *testing.T) {
	f := trialFixture(t)
	f.goodProduct(t)
	// Run 2 redoes the product with the recorded round-1 tree and stops on a
	// withdrawal without reason that the replay cannot fill in.
	f.writeProduct(t, f.run2, "P-r1", hf{"id": "P-r1", "packet": "P", "workDir": f.work, "branch": "flywheel/slug/P", "round1Tree": f.trees[0],
		"rounds": []hf{{"n": 1}, {"n": 2, "candidateTree": f.trees[1]}}}, map[int][]hf{
		2: {{"round": 2, "carried": []hf{{"id": "F-1", "status": "withdrawn"}, {"id": "T-1", "status": "resolved"}}}},
	})
	writeFile(t, filepath.Join(f.run2, "not-a-product", "x"), "")
	tmp := filepath.Join(f.root, "tmp")
	before := gitT(t, f.work, "status", "--porcelain") + gitT(t, f.work, "rev-parse", "HEAD")
	ps, err := ReplayTrials(TrialConfig{RunDirs: []string{f.run1, f.run2}, CriteriaDir: f.criteria, ReviewsDir: f.reviews, Tmp: tmp, CheckTimeout: time.Minute})
	if err != nil || len(ps) != 2 {
		t.Fatalf("%v %d", err, len(ps))
	}
	p := ps[0]
	if p.Err != "" || !p.Round1Computed || p.Round1Tree != f.trees[0] || len(p.Rounds) != 3 {
		t.Fatalf("product: err=%q computed=%v tree=%s/%s rounds=%d", p.Err, p.Round1Computed, p.Round1Tree, f.trees[0], len(p.Rounds))
	}
	r1 := p.Rounds[0].Receipts[0].Result
	if len(r1.New) != 3 || !r1.New[0].Admission.Admitted || !r1.New[0].Admission.TestStrength || r1.New[2].Admission.Admitted {
		t.Errorf("round 1: %+v", r1.New)
	}
	r2 := p.Rounds[1]
	if len(r2.Receipts) != 2 || !r2.Receipts[0].Result.Returned || r2.Receipts[0].Result.Reasons[0].Code != converge.ReturnStillOpenNoReason {
		t.Fatalf("round 2 receipts: %+v", r2.Receipts)
	}
	if r2.ChangedLines != 2 || len(r2.Changes.Changed) != 2 {
		t.Errorf("round 2 changes: %+v lines=%d", r2.Changes, r2.ChangedLines)
	}
	acc := r2.lastAccepted().Result
	ts := acc.Carried[0]
	if ts.ID != "T-1" || ts.Final != converge.StatusStillOpen || !ts.EngineOverrode || len(ts.Close.Hunks) != 2 || ts.Close.Uncaught[0] != 2 {
		t.Errorf("T-1 round 2: %+v %+v", ts, ts.Close)
	}
	if n := acc.New[0]; !n.Admission.Admitted || !n.Admission.OnChanged {
		t.Errorf("N-1: %+v", n.Admission)
	}
	r3 := p.Rounds[2]
	if len(r3.Receipts) != 2 || !r3.Receipts[1].Amended || r3.Receipts[1].Result.Returned || r3.lastAccepted().Result.Decisions[converge.KindCode].Action != converge.ActionContinue {
		t.Errorf("round 3: %+v", r3.Receipts)
	}
	if c := r3.lastAccepted().Result.Carried[0]; c.Final != converge.EntryClosed || !c.EngineOverrode {
		t.Errorf("T-1 round 3: %+v", c)
	}
	if p.MutationRuns == 0 {
		t.Error("mutations ran")
	}
	q := ps[1]
	if q.Err != "" || q.Round1Computed || len(q.Rounds) != 2 || !strings.Contains(q.Rounds[1].Stuck, "withdrawn-without-reason") {
		t.Errorf("run 2: %+v", q)
	}
	// The work directory itself is untouched.
	if after := gitT(t, f.work, "status", "--porcelain") + gitT(t, f.work, "rev-parse", "HEAD"); after != before {
		t.Errorf("work dir changed: %q → %q", before, after)
	}
	var sb strings.Builder
	RenderTrials(&sb, ps)
	for _, want := range []string{"### c-run / P-r1", "从 a- 快照的副本算出", "**退回**，still-open-without-unresolved F-1", "块1 抓住，块2 仍通过", "回放补了", "回放到此为止", "试验甲：成立=true", "记为建议：T-1(overruled-still-open)", "按文件判：true", "pre-review:caught 块1 抓住 块2 仍通过"} {
		if !strings.Contains(sb.String(), want) {
			t.Errorf("render lacks %q", want)
		}
	}
	// A second run into the same scratch directory is refused.
	ps, _ = ReplayTrials(TrialConfig{RunDirs: []string{f.run1}, CriteriaDir: f.criteria, ReviewsDir: f.reviews, Tmp: tmp, Only: []string{"P-r1"}})
	if !strings.Contains(ps[0].Err, "already exists") {
		t.Errorf("reused tmp: %q", ps[0].Err)
	}
	ps, _ = ReplayTrials(TrialConfig{RunDirs: []string{f.run1}, Tmp: tmp, Only: []string{"other"}})
	if len(ps) != 0 {
		t.Error("only filter")
	}
	if _, err := ReplayTrials(TrialConfig{RunDirs: []string{filepath.Join(f.root, "none")}}); err == nil {
		t.Error("missing run directory")
	}
}

func TestReplayTrialsErrors(t *testing.T) {
	f := trialFixture(t)
	base := hf{"id": "X", "packet": "P", "workDir": f.work, "branch": "flywheel/slug/P", "round1Tree": f.trees[0], "rounds": []hf{{"n": 1}, {"n": 2, "candidateTree": f.trees[1]}}}
	with := func(k string, v any) hf {
		m := hf{}
		for a, b := range base {
			m[a] = b
		}
		m[k] = v
		return m
	}
	cases := map[string]struct {
		product  hf
		receipts map[int][]hf
		want     string
	}{
		"branch":   {with("branch", "main"), nil, "flywheel/<slug>/<packet>"},
		"criteria": {with("packet", "Q"), nil, "Q.json"},
		"workdir":  {with("workDir", filepath.Join(f.root, "gone")), nil, "cp"},
		"snapshot": {with("round1Tree", ""), nil, "cp"},
		"tree":     {with("rounds", []hf{{"n": 1}, {"n": 2, "candidateTree": "0000000000000000000000000000000000000000"}}), nil, "git"},
		"receipt":  {base, map[int][]hf{}, "receipt-0.json"},
	}
	for name, tc := range cases {
		id := "E-" + name
		tc.product["id"] = id
		f.writeProduct(t, f.run1, id, tc.product, tc.receipts)
		if name == "receipt" {
			writeFile(t, filepath.Join(f.run1, id, "round-2", "review", "receipt-0.json"), "{")
		}
		if name == "snapshot" {
			tc.product["snapshotOfAProduct"] = filepath.Join(f.root, "no-snapshot")
			writeJSON(t, filepath.Join(f.run1, id, "product.json"), tc.product)
		}
	}
	writeFile(t, filepath.Join(f.run1, "E-json", "product.json"), "{")
	// A round without receipts ends the replay of that round; a receipt still
	// returned after the explanation is filled stops the product.
	f.writeProduct(t, f.run1, "E-noreceipt", with("id", "E-noreceipt"), nil)
	f.writeProduct(t, f.run1, "E-stuck", with("id", "E-stuck"), map[int][]hf{2: {{"round": 2, "carried": []hf{{"id": "F-1", "status": "still-open"}, {"id": "T-1", "status": "resolved"}}}}})
	writeJSON(t, filepath.Join(f.run1, "E-record", "product.json"), with("id", "E-record"))
	ps, err := ReplayTrials(TrialConfig{RunDirs: []string{f.run1}, CriteriaDir: f.criteria, ReviewsDir: f.reviews, Tmp: filepath.Join(f.root, "tmp")})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range ps {
		got[p.ID] = p.Err
		if p.ID == "" {
			got["json"] = p.Err
		}
	}
	for name, tc := range cases {
		if !strings.Contains(got["E-"+name], tc.want) {
			t.Errorf("%s: %q", name, got["E-"+name])
		}
	}
	if !strings.Contains(got["json"], "product.json") || !strings.Contains(got["E-record"], "record.json") {
		t.Errorf("json/record: %v", got)
	}
	for _, p := range ps {
		switch p.ID {
		case "E-noreceipt":
			if p.Err != "" || len(p.Rounds) != 2 || len(p.Rounds[1].Receipts) != 0 {
				t.Errorf("no receipt: %+v", p)
			}
		case "E-stuck":
			if p.Rounds[1].Stuck != "amended receipt still returned" {
				t.Errorf("stuck: %+v", p.Rounds[1])
			}
		}
	}
	if ps, _ := ReplayTrials(TrialConfig{RunDirs: []string{f.run1}, CriteriaDir: f.criteria, ReviewsDir: f.reviews, Tmp: filepath.Join(f.run1, "E-json", "product.json"), Only: []string{"E-stuck"}}); !strings.Contains(ps[0].Err, "not a directory") {
		t.Errorf("tmp under a file: %+v", ps)
	}
	var sb strings.Builder
	RenderTrials(&sb, ps)
	if !strings.Contains(sb.String(), "回放失败") {
		t.Error("render shows failures")
	}
}

// failOn replaces runCmd so that a command whose arguments contain match
// fails the given way; everything else runs for real.
func failOn(t *testing.T, match string, r cmdResult) {
	t.Helper()
	orig := runCmd
	t.Cleanup(func() { runCmd = orig })
	runCmd = func(name string, args []string, o cmdOpts) cmdResult {
		if strings.Contains(name+" "+strings.Join(args, " "), match) {
			return r
		}
		return orig(name, args, o)
	}
}

func oneProduct(t *testing.T, f trialFix) ProductReplay {
	t.Helper()
	f.goodProduct(t)
	ps, err := ReplayTrials(TrialConfig{RunDirs: []string{f.run1}, CriteriaDir: f.criteria, ReviewsDir: f.reviews, Tmp: filepath.Join(f.root, "tmp"), CheckTimeout: time.Minute})
	if err != nil || len(ps) != 1 {
		t.Fatalf("%v %d", err, len(ps))
	}
	return ps[0]
}

func TestTrialCommandFailures(t *testing.T) {
	one := 1
	t.Run("spawn error", func(t *testing.T) {
		failOn(t, "add -A", cmdResult{SpawnError: "no git"})
		if p := oneProduct(t, trialFixture(t)); !strings.Contains(p.Err, "no git") {
			t.Errorf("%q", p.Err)
		}
	})
	t.Run("write-tree fails", func(t *testing.T) {
		failOn(t, "write-tree", cmdResult{ExitCode: &one, Stderr: "boom"})
		if p := oneProduct(t, trialFixture(t)); !strings.Contains(p.Err, "boom") {
			t.Errorf("%q", p.Err)
		}
	})
	// A facility fault (no candidate, no copy, no patch file) is not the
	// reviewer's: the receipt is not judged and the replay stops there, as
	// the engine would (plan.md 5.1 "引擎只认它核对得了的").
	unverified := func(t *testing.T, p ProductReplay, output string) {
		t.Helper()
		res := p.Rounds[0].Receipts[0].Result
		if a := res.New[0].Admission; a.Admitted || a.Downgrade != nil || a.Unverifiable == nil || !strings.Contains(a.Unverifiable.Output, output) {
			t.Errorf("%+v", a)
		}
		if len(res.Unverifiable) != 1 || len(p.Rounds) != 1 || !strings.Contains(p.Rounds[0].Stuck, "核对不了") {
			t.Errorf("%+v stuck=%q", res.Unverifiable, p.Rounds[0].Stuck)
		}
	}
	t.Run("candidate cannot be restored", func(t *testing.T) {
		failOn(t, "read-tree", cmdResult{ExitCode: &one})
		unverified(t, oneProduct(t, trialFixture(t)), "the candidate could not be restored")
	})
	t.Run("untouched copy fails", func(t *testing.T) {
		failOn(t, "/b-", cmdResult{ExitCode: &one})
		unverified(t, oneProduct(t, trialFixture(t)), "the untouched copy could not be made")
	})
	t.Run("mutation copy fails", func(t *testing.T) {
		failOn(t, "/m-", cmdResult{ExitCode: &one})
		unverified(t, oneProduct(t, trialFixture(t)), "the changed copy could not be made")
	})
	t.Run("check fails on the untouched copy", func(t *testing.T) {
		orig := runCmd
		t.Cleanup(func() { runCmd = orig })
		runCmd = func(name string, args []string, o cmdOpts) cmdResult {
			if name == "/bin/sh" && strings.Contains(o.Cwd, "/b-") {
				return cmdResult{ExitCode: &one, Stderr: "Cannot find module 'vitest'"}
			}
			return orig(name, args, o)
		}
		p := oneProduct(t, trialFixture(t))
		unverified(t, p, "Cannot find module")
		if p.MutationRuns != 0 || p.BaselineRuns != 1 || !p.Rounds[0].Receipts[0].Result.Unverifiable[0].Ran {
			t.Errorf("runs: mutation=%d baseline=%d", p.MutationRuns, p.BaselineRuns)
		}
		var sb strings.Builder
		RenderTrials(&sb, []ProductReplay{p})
		for _, want := range []string{"**核对不了**，`sh check.sh` 在没改的副本上就跑不过，不判", "回放到此为止：核对不了"} {
			if !strings.Contains(sb.String(), want) {
				t.Errorf("render lacks %q:\n%s", want, sb.String())
			}
		}
	})
	t.Run("check does not finish on the untouched copy", func(t *testing.T) {
		orig := runCmd
		t.Cleanup(func() { runCmd = orig })
		runCmd = func(name string, args []string, o cmdOpts) cmdResult {
			if name == "/bin/sh" && strings.Contains(o.Cwd, "/b-") {
				return cmdResult{TimedOut: true}
			}
			return orig(name, args, o)
		}
		p := oneProduct(t, trialFixture(t))
		unverified(t, p, "")
		var sb strings.Builder
		RenderTrials(&sb, []ProductReplay{p})
		if !strings.Contains(sb.String(), "在没改的副本上就没跑完") {
			t.Errorf("render:\n%s", sb.String())
		}
	})
	t.Run("patch file cannot be written", func(t *testing.T) {
		orig := runCmd
		t.Cleanup(func() { runCmd = orig })
		runCmd = func(name string, args []string, o cmdOpts) cmdResult {
			r := orig(name, args, o)
			if name == "/bin/cp" && strings.HasSuffix(args[len(args)-1], "/m-1") {
				_ = os.MkdirAll(args[len(args)-1]+".patch", 0o755)
			}
			return r
		}
		unverified(t, oneProduct(t, trialFixture(t)), "the patch could not be written")
	})
	t.Run("blob unreadable", func(t *testing.T) {
		failOn(t, "cat-file", cmdResult{ExitCode: &one})
		p := oneProduct(t, trialFixture(t))
		if p.Rounds[0].Receipts[0].Result.New[1].Admission.Downgrade.Reason != converge.ReasonEvidenceMismatch {
			t.Errorf("%+v", p.Rounds[0].Receipts[0].Result.New[1].Admission)
		}
	})
	t.Run("vitest timeouts rerun once, then time out", func(t *testing.T) {
		orig := runCmd
		t.Cleanup(func() { runCmd = orig })
		runCmd = func(name string, args []string, o cmdOpts) cmdResult {
			if name == "/bin/sh" {
				return cmdResult{ExitCode: &one, TimedOut: false, Stdout: "Tests 1 failed\nTest timed out in 5000ms\nTestTimeoutError"}
			}
			return orig(name, args, o)
		}
		p := oneProduct(t, trialFixture(t))
		if p.TimeoutReruns == 0 {
			t.Error("no rerun")
		}
	})
	t.Run("candidate copy fails", func(t *testing.T) {
		failOn(t, "/cand-", cmdResult{ExitCode: &one})
		unverified(t, oneProduct(t, trialFixture(t)), "the candidate could not be restored")
	})
	t.Run("patch does not apply", func(t *testing.T) {
		failOn(t, " apply ", cmdResult{ExitCode: &one})
		if p := oneProduct(t, trialFixture(t)); p.Rounds[0].Receipts[0].Result.New[0].Admission.Admitted {
			t.Error("admitted without applying")
		}
	})
	t.Run("check times out", func(t *testing.T) {
		orig := runCmd
		t.Cleanup(func() { runCmd = orig })
		runCmd = func(name string, args []string, o cmdOpts) cmdResult {
			if name == "/bin/sh" && strings.Contains(o.Cwd, "/m-") {
				return cmdResult{TimedOut: true}
			}
			return orig(name, args, o)
		}
		p := oneProduct(t, trialFixture(t))
		if r := p.Rounds[0].Receipts[0].Result.New[0].Admission; r.Admitted || r.Downgrade.Reason != converge.ReasonMutationInvalid {
			t.Errorf("%+v", r)
		}
	})
}

func TestTrialHelpers(t *testing.T) {
	if tailText("abcdef", 3) != "…def" || tailText("abc", 3) != "abc" {
		t.Error("tailText")
	}
	for out, want := range map[string]bool{
		"Tests 2 failed\nTest timed out in 5000ms\nTest timed out in 5000ms\n": true,
		"Tests 1 failed\nTest timed out in 5000ms\nAssertionError":             false,
		"Tests 2 failed\nTest timed out in 5000ms":                             false,
		"all good": false,
	} {
		if onlyVitestTimeouts(out) != want {
			t.Errorf("onlyVitestTimeouts(%q)", out)
		}
	}
	c := trialContract{Contract: &converge.Contract{}, slug: "s"}
	for p, want := range map[string]bool{"docs/s/oracles/v.mjs": true, "docs/s/spec.md": true, "docs/s/task-packet-P.md": true, "docs/s/task-packet-P.txt": false, "src/a.ts": false, "/abs": false} {
		if c.IsContractPath(p) != want {
			t.Errorf("IsContractPath(%s)", p)
		}
	}
	if _, why := amend(converge.ReviewReceipt{}, []converge.ReturnReason{{Code: converge.ReturnCarriedMissing, ID: "X"}}); why == "" {
		t.Error("amend cannot fill a missing entry")
	}
	if (RoundReplay{}).lastAccepted() != nil {
		t.Error("no receipts")
	}
	if short8("abc") != "abc" || pat("") != "" || orNone(nil) != "无" {
		t.Error("render helpers")
	}
	if closeText(nil) != "" || !strings.Contains(closeText(&converge.CloseResult{Status: "x", Hunks: []converge.HunkResult{{Index: 1}, {Index: 2, Applied: true}}}), "块1 打不上，块2 没跑完") {
		t.Error("closeText")
	}
	if short("other") != "other" || verdictLetters([]string{"odd"}, 0) != "?" {
		t.Error("short/verdictLetters")
	}
}

// The shared dependencies are copied into the base clone, merged with what
// the work directory's node_modules holds; a dependency directory from
// another lock file, without one, or that cannot be copied fails the product.
func TestTrialDependencies(t *testing.T) {
	setup := func(t *testing.T, workLock, depsLock string) (trialFix, string) {
		f := trialFixture(t)
		if workLock != "" {
			writeFile(t, filepath.Join(f.work, "package-lock.json"), workLock)
		}
		deps := filepath.Join(f.root, "deps")
		if depsLock != "" {
			writeFile(t, filepath.Join(deps, "package-lock.json"), depsLock)
		}
		writeFile(t, filepath.Join(deps, "node_modules", "dep", "index.js"), "module.exports = 1\n")
		f.goodProduct(t)
		return f, deps
	}
	replay := func(t *testing.T, f trialFix, deps string) ProductReplay {
		t.Helper()
		ps, err := ReplayTrials(TrialConfig{RunDirs: []string{f.run1}, CriteriaDir: f.criteria, ReviewsDir: f.reviews, Tmp: filepath.Join(f.root, "tmp"), CheckTimeout: time.Minute, Deps: deps})
		if err != nil || len(ps) != 1 {
			t.Fatalf("%v %d", err, len(ps))
		}
		return ps[0]
	}
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	t.Run("copied into the clone", func(t *testing.T) {
		f, deps := setup(t, "{\"lockfileVersion\":3}\n", "{\"lockfileVersion\":3}\n")
		p := replay(t, f, deps)
		if p.Err != "" {
			t.Fatal(p.Err)
		}
		base := filepath.Join(f.root, "tmp", "c-run", p.ID, "base", "node_modules")
		if !exists(filepath.Join(base, "dep", "index.js")) || !exists(filepath.Join(base, "keep.txt")) {
			t.Error("the dependencies are merged into the clone's node_modules")
		}
		if exists(filepath.Join(f.work, "node_modules", "dep", "index.js")) {
			t.Error("the work directory is untouched")
		}
	})
	for name, tc := range map[string]struct{ work, deps, want string }{
		"another lock file": {"{\"a\":1}\n", "{\"b\":1}\n", "installed from another lock file"},
		"no lock in deps":   {"{\"a\":1}\n", "", "dependencies: open"},
		"no lock in work":   {"", "{\"a\":1}\n", "dependencies: open"},
	} {
		t.Run(name, func(t *testing.T) {
			f, deps := setup(t, tc.work, tc.deps)
			if got := replay(t, f, deps).Err; !strings.Contains(got, tc.want) {
				t.Errorf("%q", got)
			}
		})
	}
	t.Run("copy fails", func(t *testing.T) {
		f, deps := setup(t, "{}\n", "{}\n")
		one := 1
		failOn(t, "node_modules/.", cmdResult{ExitCode: &one, Stderr: "no space"})
		if got := replay(t, f, deps).Err; !strings.Contains(got, "no space") {
			t.Errorf("%q", got)
		}
	})
}
