package flow

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
	cv "github.com/ckanner/flywheel/internal/converge"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

const testCmd = "/usr/bin/python3 -B -m unittest discover -v"
const contract = `# 数字限幅
原话：负数和零变为一
交：代码
大小：小
开发：日常
样子：不用 没有界面
碰到：clamp.py test_*.py
## 要做
- R1 返回输入和 1 中较大的数
## 不做
- N1 不解析文本
## 验收
- A1 [检查，现在不过] ` + testCmd + ` （R1）
  - A1.1 负数得到一
- A2 [评审] 零和正数符合约定 （R1）
`
const negative = "import unittest, clamp\nclass Cases(unittest.TestCase):\n def test_neg(self): self.assertEqual(1,clamp.limit(-2))\n"
const zeroTest = "import unittest, clamp\nclass Cases(unittest.TestCase):\n def test_zero(self): self.assertEqual(1,clamp.limit(0))\n"
const broken = "def limit(n): return 1 if n < 0 else n"
const good = "def limit(n): return max(1,n)"
const mapping = `{"A1.1":"test_clamp.py#test_neg"}`

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func put(t *testing.T, root, path, value string) {
	t.Helper()
	check(t, os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0700))
	check(t, os.WriteFile(filepath.Join(root, path), []byte(value), 0600))
}
func git(t *testing.T, repo string, argv ...string) string {
	t.Helper()
	c := exec.Command("/usr/bin/git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Fixture", "-c", "user.email=tests@example.org"}, argv...)...)
	c.Dir = repo
	c.Env = sandbox.Environment(os.TempDir())
	b, e := c.CombinedOutput()
	if e != nil {
		t.Fatalf("%v %v %s", argv, e, b)
	}
	return strings.TrimSpace(string(b))
}
func fixture(t *testing.T) (Order, Job) {
	t.Helper()
	parent := t.TempDir()
	home := parent + "/home"
	repo := parent + "/repo"
	tree := home + "/work/T1/tree"
	put(t, repo, "clamp.py", "def limit(n): return n\n")
	put(t, repo, "test_clamp.py", negative)
	put(t, repo, ".claude/CLAUDE.md", "baseline")
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "base")
	check(t, os.MkdirAll(filepath.Dir(tree), 0700))
	git(t, repo, "worktree", "add", "-q", "--detach", tree, "HEAD")
	p, e := agreement.Parse(contract)
	check(t, e)
	o := Order{Task: "T1", Tree: tree, Root: repo, Version: 1, Commit: git(t, repo, "rev-parse", "HEAD"), Base: git(t, repo, "rev-parse", "HEAD^{tree}"), Target: "main", Raw: contract,
		Developer: task.Client{Native: true, Door: "claude", Command: []string{"claude"}}, Reviewer: task.Client{Native: true, Door: "codex", Command: []string{"codex"}}}
	o.Project.Check = map[string]agreement.Command{"all": {Run: testCmd}}
	o.Project.Paths.Tests = []string{"test_*.py"}
	suite := evidence.Suite{Lab: evidence.Lab{Home: home, Dir: parent, User: parent}, Page: p, Project: o.Project, Original: repo}
	o.Before, e = suite.Baseline(t.Context(), o.Base)
	check(t, e)
	if len(o.Before.Questions) != 0 || o.Before.Observed["A1"].OK {
		t.Fatal(o.Before)
	}
	_, e = Seal(home, o)
	check(t, e)
	spec, e := o.Spec()
	check(t, e)
	put(t, tree, ".fw/task.md", o.Raw)
	j := Job{Input: Input{Stage: "check", Order: spec.Order, Instance: task.Token(), Reports: map[string]task.Certificate{}}, Dir: home + "/tasks/T1/", Home: home, Spec: spec, Binary: home + "/fw", User: parent}
	j.RestoreTree = func(id, path string) error {
		old := repo
		if id != o.Base {
			old = parent + "/saved/" + id
		}
		return sandbox.CopyTree(old, path, func(s string) bool { return s == ".fw" || s == ".git" })
	}
	return o, j
}
func loadCandidate(t *testing.T, j *Job, n int, stage string) {
	t.Helper()
	tree := j.Spec.Tree
	git(t, tree, "add", "-A", "--", ".", ":(exclude).fw")
	code := git(t, tree, "write-tree")
	j.Stage = stage
	j.Key = []string{"1", "1", code, agreement.Digest(mapping), task.Num(n)}
	if j.Dispute != nil {
		j.Key[4] = j.Dispute.ID
	}
	dir := j.Dir + "rounds/" + task.Num(n) + "/" + stage + "-" + task.Token()
	j.Source = dir + "/tree"
	j.Out = dir + "/out"
	check(t, os.MkdirAll(j.Out, 0700))
	skip := func(name string) bool { return name == ".fw" || name == ".git" }
	check(t, sandbox.CopyTree(tree, j.Source, skip))
	path := filepath.Dir(j.Home) + "/saved/" + code
	if _, e := os.Stat(path); os.IsNotExist(e) {
		check(t, sandbox.CopyTree(j.Source, path, skip))
	}
	put(t, j.Source, ".fw/cases.json", mapping)
}
func do(t *testing.T, j Job) Record {
	t.Helper()
	rec, e := j.Run(t.Context())
	check(t, e)
	if rec.Hold != "" {
		t.Fatal(j.Stage, rec.Hold)
	}
	check(t, rec.Save(j.Out, j.Input))
	r, c, e := Inspect(j.Dir, j.Out, j.Input)
	check(t, e)
	j.Reports[j.Slot(j.Stage)] = c
	if j.Stage == "appeal" {
		j.Reports[j.Slot("review")] = c
	}
	return r
}
func respond(a any) seat.Reply {
	return seat.Reply{Body: task.JSON(a), Session: "review-thread", MS: 10}
}
func cleanAnswer() reviewAnswer {
	return reviewAnswer{Matrix: []Verdict{{"A1", "通过", "test_clamp.py 3"}, {"A2", "核对零和正数", "clamp.py 1"}}, Findings: []finding{}, Carried: []carried{}}
}
func failAnswer() reviewAnswer {
	a := cleanAnswer()
	f := finding{ID: "F1", Severity: "blocker", Target: "clamp.py", Criterion: "A2", Fix: "zero must yield one", Evidence: []quote{{"clamp.py", 1, 1, broken}}, Command: testCmd, Files: []cv.File{{Path: "test_zero.py", Content: zeroTest}}}
	bad := f
	bad.ID = "F2"
	bad.Files = []cv.File{}
	bad.Command = ""
	bad.Evidence = []quote{{"clamp.py", 1, 1, "not in candidate"}}
	a.Findings = []finding{f, bad}
	return a
}

func TestApprovedJobCheckReturnReviewReturnThenRecheck(t *testing.T) {
	o, j := fixture(t)
	loadCandidate(t, &j, 1, "check")
	if r := do(t, j); len(r.Failures()) == 0 {
		t.Fatal("bad candidate passed")
	}
	put(t, o.Tree, "clamp.py", broken+"\n")
	loadCandidate(t, &j, 2, "check")
	if r := do(t, j); len(r.Failures()) > 0 {
		t.Fatal(r.Failures())
	}
	attempts := 0
	j.ask = func(_ context.Context, req seat.Request, schema []byte) (seat.Reply, error) {
		attempts++
		if !json.Valid(schema) || req.Client.Door != "codex" || req.Tree == o.Tree || req.Role != "review" {
			t.Fatal(req)
		}
		if b, err := os.ReadFile(req.Tree + "/.claude/CLAUDE.md"); err != nil || string(b) != "baseline" {
			t.Fatal(err)
		}
		if _, err := os.Stat(req.Tree + "/.git"); !os.IsNotExist(err) {
			t.Fatal("git internals leaked")
		}
		if attempts == 1 {
			a := cleanAnswer()
			a.Matrix = a.Matrix[:1]
			return respond(a), nil
		}
		if req.Session != "review-thread" {
			t.Fatal(req.Session)
		}
		if attempts == 2 {
			return respond(failAnswer()), nil
		}
		a := cleanAnswer()
		a.Carried = []carried{{ID: "F1", Status: "resolved", Reason: "uses max", Evidence: []quote{{"clamp.py", 1, 1, good}}}}
		return respond(a), nil
	}
	loadCandidate(t, &j, 2, "review")
	r := do(t, j)
	if len(r.Failures()) != 1 || len(r.Book.Advice) != 1 || len(r.Calls) != 2 || r.Book.Ledger.ReviewCount() != 1 || !strings.Contains(r.Failures()[0].Text, "test_zero.py") {
		t.Fatalf("%+v %+v", r, r.Failures())
	}
	prior := r.Book.Candidate
	put(t, o.Tree, "clamp.py", good+"\n")
	put(t, o.Tree, "test_zero.py", zeroTest)
	loadCandidate(t, &j, 3, "review")
	if r, e := j.Run(t.Context()); e != nil || !strings.Contains(r.Hold, "同一次") || attempts != 2 {
		t.Fatal(r, e)
	}
	loadCandidate(t, &j, 3, "check")
	do(t, j)
	loadCandidate(t, &j, 3, "review")
	r = do(t, j)
	if len(r.Failures()) > 0 || !r.Book.Ledger.Passed() || r.Book.Ledger.ReviewCount() != 2 || attempts != 3 || r.Book.Candidate == prior ||
		slices.Contains(j.Reports[j.Slot("review")].Pins, prior) {
		t.Fatal(r)
	}
}
func TestFrozenTaskRejectsReplacementMissingAndCrossedResults(t *testing.T) {
	o, j := fixture(t)
	spec := j.Spec
	for _, mutate := range []func(*task.Spec){
		func(s *task.Spec) { s.Order = ".." }, func(s *task.Spec) { s.Name = "other" }, func(s *task.Spec) { s.Tree = o.Root }, func(s *task.Spec) { s.Dev.Door = "codex" },
	} {
		s := spec
		mutate(&s)
		if _, e := Load(j.Home, "T1", s); e == nil {
			t.Fatal(s)
		}
	}
	loadCandidate(t, &j, 1, "check")
	do(t, j)
	c := j.Reports[j.Slot("check")]
	for n := range j.Key {
		bad := j.Input
		bad.Key = slices.Clone(j.Key)
		bad.Key[n] += "3"
		if _, _, e := Inspect(j.Dir, j.Out, bad); e == nil {
			t.Errorf("accepted different key %d", n)
		}
	}
	put(t, j.Out, "receipt.json", "{}")
	if _, e := Restore(j.Dir, c); e == nil {
		t.Fatal("changed receipt accepted")
	}
	put(t, o.Tree, ".fw/task.md", o.Raw+" ")
	loadCandidate(t, &j, 2, "check")
	if r := do(t, j); r.Failures()[0].ID != "scope" {
		t.Fatal(r)
	}
	put(t, o.Tree, ".fw/task.md", o.Raw)
	put(t, o.Tree, "outside.txt", "outside")
	loadCandidate(t, &j, 3, "check")
	if r, e := j.Run(t.Context()); e != nil || !strings.Contains(r.Hold, "确认") {
		t.Fatal(r, e)
	}
	put(t, j.Home, "orders/"+spec.Order+".json", "{}")
	if _, e := Load(j.Home, "T1", spec); e == nil {
		t.Fatal("changed approval accepted")
	}
}
