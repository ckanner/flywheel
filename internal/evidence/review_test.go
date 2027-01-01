package evidence

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	cv "github.com/ckanner/flywheel/internal/converge"
)

func bug(quote string) cv.Finding {
	return cv.Finding{ID: "F1", Severity: cv.SeverityBlocker, Target: cv.Target{Kind: cv.TargetFile, Path: "maths.py"}, Basis: cv.Basis{CriterionID: "A1"}, Fix: "negative inputs must be nonnegative", Evidence: []cv.Evidence{{Kind: cv.EvidenceFileLines, Path: "maths.py", StartLine: 1, EndLine: 1, Quote: quote}}}
}
func TestReviewedDefectNeedsRegressionAgainstExactSnapshot(t *testing.T) {
	s := demo(t)
	fixed := s.Source
	s.Source = s.Original
	r := Review{Suite: s, Prior: s.NewBook(), Candidate: "broken"}
	f := bug("def positive(n): return n")
	f.Repro = &cv.Repro{Kind: "test", Cmd: runUnit, Files: []cv.File{{Path: "test_sign.py", Content: negTest}}}
	fake := bug("def positive(n): return n*2")
	fake.ID = "invented"
	next, result, e := r.Judge(t.Context(), cv.ReviewReceipt{Round: 1, Findings: []cv.Finding{f, fake}})
	if e != nil || result.Returned || len(next.Ledger.Open()) != 1 || len(next.Advice) != 1 || len(next.Regressions) != 1 || next.Regressions["F1"].Tree != "broken" || r.Prior.Ledger.ReviewCount() != 0 {
		t.Fatalf("first %+v %+v %v", next, result, e)
	}
	r.Prior = next
	r.Source = fixed
	r.Candidate = "fixed"
	r.Restore = func(id string) (string, error) {
		if id != "broken" {
			t.Fatal(id)
		}
		return s.Source, nil
	}
	close := cv.ReviewReceipt{Round: 2, Carried: []cv.CarriedStatus{{ID: "F1", Status: cv.StatusResolved}}}
	// Merely asserting the new test still passes is insufficient.
	write(t, fixed, "test_sign.py", strings.Replace(negTest, "maths.positive(-2)", "2", 1))
	if n, x, err := r.Judge(t.Context(), close); err != nil || x.Returned || n.Ledger.Passed() {
		t.Fatal("ineffective test was accepted", x, err)
	}
	write(t, fixed, "test_sign.py", negTest)
	if n, x, err := r.Judge(t.Context(), close); err != nil || x.Returned || !n.Ledger.Passed() {
		t.Fatal("valid closure refused", x, err)
	}
}
func TestMutationReallyChangesOnlyImplementation(t *testing.T) {
	s := demo(t)
	r := Review{Suite: s, Prior: s.NewBook(), Candidate: "clean"}
	f := bug("def positive(n): return abs(n)")
	f.Target.Path = "test_sign.py"
	f.Basis.CriterionID = "A1.1"
	const patch = `diff --git a/maths.py b/maths.py
--- a/maths.py
+++ b/maths.py
@@ -1 +1 @@
-def positive(n): return abs(n)
+def positive(n): return n
`
	f.Mutation = &cv.Mutation{Patch: patch, Cmd: runUnit}
	check := func(want string) {
		t.Helper()
		_, res, e := r.Judge(t.Context(), cv.ReviewReceipt{Round: 1, Findings: []cv.Finding{f}})
		if e != nil || res.Returned || len(res.New) != 1 {
			t.Fatal(e, res)
		}
		a := res.New[0].Admission
		if want == "" && !a.Admitted || want != "" && (a.Downgrade == nil || a.Downgrade.Reason != want) {
			t.Fatal(want, a, a.Downgrade)
		}
	}
	check(cv.ReasonMutationCaught)
	f.Mutation.Patch = strings.Replace(patch, "+def positive(n): return n", "+def positive(n): return 2", 1)
	check("")
	f.Mutation.Patch = strings.ReplaceAll(patch, "maths.py", "test_sign.py")
	check(cv.ReasonMutationInvalid)
	f.Mutation.Cmd = "touch should-never-run"
	check(cv.ReasonMutationInvalid)
	if _, e := os.Stat(s.Source + "/should-never-run"); !os.IsNotExist(e) {
		t.Fatal("unapproved command")
	}
}
func TestBrokenVerificationDoesNotBecomeAdvice(t *testing.T) {
	s := demo(t)
	s.Source = s.Original
	r := Review{Suite: s, Prior: s.NewBook(), Candidate: "broken"}
	f := bug("def positive(n): return n")
	f.Repro = &cv.Repro{Kind: "test", Cmd: runUnit, Files: []cv.File{{Path: "test_sign.py", Content: negTest}}}
	r.Lab.Dir += "/does-not-exist"
	if n, _, e := r.Judge(t.Context(), cv.ReviewReceipt{Round: 1, Findings: []cv.Finding{f}}); e == nil || n.Ledger.ReviewCount() != 0 || len(n.Advice) != 0 {
		t.Fatal("failed runner accepted", n, e)
	}
}
func TestDiffIncludesModeAndDeletedPaths(t *testing.T) {
	d := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = d
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatal(e, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	write(t, d, "原件", "abc")
	write(t, d, "mode", "x")
	git("add", ".")
	a := git("write-tree")
	if e := os.Rename(d+"/原件", d+"/new"); e != nil {
		t.Fatal(e)
	}
	git("add", "-A")
	git("update-index", "--chmod=+x", "mode")
	b := git("write-tree")
	ch, e := Diff(t.Context(), d, a, b)
	if e != nil || strings.Join(ch.Changed, ",") != "mode,new,原件" {
		t.Fatal(ch, e)
	}
}
