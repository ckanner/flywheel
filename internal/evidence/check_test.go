package evidence

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
)

const runUnit = "/usr/bin/python3 -B -m unittest discover -v"
const bugPage = `# 取绝对值
原话：让负数也能得到正确的结果
交：代码
大小：小
碰到：maths.py test_*.py
样子：不用　没有界面
## 要做
- R1 返回距离零的绝对值
## 验收
- A1 [检查，现在不过] ` + runUnit + ` （R1）
  - A1.1 -2 得到 2
`
const negTest = "import unittest, maths\nclass Values(unittest.TestCase):\n def test_negative(self): self.assertEqual(2,maths.positive(-2))\n"

func demo(t *testing.T) Suite {
	l, src := labFor(t)
	base := t.TempDir()
	write(t, base, "maths.py", "def positive(n): return n\n")
	write(t, src, "maths.py", "def positive(n): return abs(n)\n")
	write(t, src, "test_sign.py", negTest)
	p, e := agreement.Parse(bugPage)
	if e != nil {
		t.Fatal(e)
	}
	s := Suite{Page: p, Lab: l, Original: base, Source: src, Changed: []string{"maths.py", "test_sign.py"}, Cases: map[string]string{"A1.1": "test_sign.py#test_negative"}}
	s.Project.Paths.Tests = []string{"test_*.py"}
	s.Project.Check = map[string]agreement.Command{"test": {Run: runUnit}}
	return s
}
func TestNewTestOnOpeningTree(t *testing.T) {
	s := demo(t)
	b, e := s.Baseline(t.Context(), "old")
	if e != nil || len(b.Questions) != 1 || b.Confirm(s.Page, "old", nil) == nil || b.Confirm(s.Page, "old", map[string]string{"A1": Leave}) == nil || b.Confirm(s.Page, "old", map[string]string{"A1": Fix}) != nil {
		t.Fatal(b, e)
	}
	s.Before = b
	run := func() Checks {
		c, e := s.Check(t.Context())
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	if c := run(); len(c.Fails) > 0 || len(c.ForReview) > 0 || c.Cases["A1.1"].Outcome != Pass || c.Replay["A1"].Exit == 0 || len(c.Replay["A1"].Digest) != 64 || c.Replay["A1"].Outcomes["test_negative"] != Failed {
		t.Fatal(c)
	}
	if _, err := os.Stat(s.Original + "/test_sign.py"); !os.IsNotExist(err) {
		t.Fatal("changed original code")
	}
	write(t, s.Original, "maths.py", "def positive(n): return abs(n)\n")
	if c := run(); len(c.Fails) != 1 || c.Replay["A1"].Outcomes["test_negative"] != Pass || !strings.Contains(c.Fails[0].Text, "没有复现") {
		t.Fatal(c)
	}
	write(t, s.Original, "maths.py", "def older(n): return n\n")
	if c := run(); len(c.ForReview) != 1 || c.Replay["A1"].Outcomes["test_negative"] == Failed {
		t.Fatal("missing API treated as a reproduced regression", c)
	}
	write(t, s.Source, "test_sign.py", strings.Replace(negTest, " def test_negative", " @unittest.skip('incomplete')\n def test_negative", 1))
	if c := run(); len(c.Fails) != 1 || c.Fails[0].ID != "A1.1" {
		t.Fatal(c)
	}
}
func TestCheckAllBeforeReturning(t *testing.T) {
	s := demo(t)
	s.Page.Criteria = append(s.Page.Criteria, agreement.Criterion{ID: "A0", Kind: agreement.Check, Text: "false", Expect: agreement.NowPasses})
	s.Project.Check["other"] = agreement.Command{Run: "false"}
	s.Cases = nil
	write(t, s.Source, "maths.py", "def positive(n): return n\n")
	c, e := s.Check(t.Context())
	if e != nil || len(c.Fails) != 3 {
		t.Fatal(c, e)
	}
}
func TestWaiveOnlyOldIdentifiableFailure(t *testing.T) {
	s := demo(t)
	cmd := `cat report > results.xml; exit 1`
	s.Page.Criteria = []agreement.Criterion{{ID: "A0", Kind: agreement.Check, Text: cmd, Expect: agreement.NowPasses}}
	s.Project.Check["all"] = agreement.Command{Run: cmd, Report: "results.xml"}
	old := `<testsuite><testcase name="test_a"><failure message="minus"/></testcase></testsuite>`
	write(t, s.Source, "report", old)
	write(t, s.Original, "report", old)
	b, e := s.Baseline(t.Context(), "base")
	s.Decisions = map[string]string{"A0": Leave}
	s.Before = b
	if e != nil || b.Confirm(s.Page, "base", s.Decisions) != nil || b.Confirm(s.Page, "later", s.Decisions) == nil {
		t.Fatal(e, b)
	}
	s.Cases = nil
	c, e := s.Check(t.Context())
	if e != nil || len(c.Fails) > 0 || !slices.Equal(c.Exempt, []string{"A0"}) {
		t.Fatal(c, e)
	}
	for _, news := range []string{strings.Replace(old, "minus", "plus", 1), strings.Replace(old, "test_a", "test_b", 1), strings.Replace(old, "</testsuite>", `<testcase name="other"><failure/></testcase></testsuite>`, 1)} {
		write(t, s.Source, "report", news)
		c, e = s.Check(t.Context())
		if e != nil || len(c.Fails) != 1 || len(c.Exempt) != 0 {
			t.Fatal(c, e)
		}
	}
}
