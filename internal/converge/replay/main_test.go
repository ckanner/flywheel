package replay

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/leftover"
)

// TestMain keeps the host's environment, its API keys above all, out of the
// tests.
func TestMain(m *testing.M) {
	os.Exit(leftover.Run(func() int {
		path, tmp := os.Getenv("PATH"), os.TempDir()
		os.Clearenv()
		os.Setenv("PATH", path)
		os.Setenv("TMPDIR", tmp)
		home, err := os.MkdirTemp(tmp, "fw-replay-")
		if err != nil {
			panic(err)
		}
		os.Setenv("HOME", home)
		code := m.Run()
		os.RemoveAll(home)
		return code
	}))
}

func runMain(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := Main(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestMainUsage(t *testing.T) {
	cases := []struct {
		args []string
		code int
		err  string
	}{
		{nil, 1, "usage"},
		{[]string{"nope"}, 1, "unknown subcommand"},
		{[]string{"history"}, 1, "needs -v1"},
		{[]string{"history", "-bogus"}, 1, "flag provided but not defined"},
		{[]string{"scenarios", "-bogus"}, 1, "flag provided but not defined"},
		{[]string{"trials"}, 1, "needs -run"},
		{[]string{"trials", "-bogus"}, 1, "flag provided but not defined"},
		{[]string{"trials", "-run", "/nonexistent-run", "-criteria", "c", "-reviews", "r", "-tmp", "t"}, 1, "nonexistent-run"},
		{[]string{"history", "-v1", "/nonexistent", "-v2", "x", "-freetext", "y"}, 1, "state.json"},
	}
	for _, tc := range cases {
		code, _, errs := runMain(tc.args...)
		if code != tc.code || !strings.Contains(errs, tc.err) {
			t.Errorf("%v: %d %q", tc.args, code, errs)
		}
	}
}

func TestMainSubcommands(t *testing.T) {
	task, ftp := historyFixture(t)
	if code, out, errs := runMain("history", "-v1", task, "-v2", task, "-freetext", ftp); code != 0 || !strings.Contains(out, "## 假设 3") || !strings.Contains(out, "## 假设 2") {
		t.Errorf("history: %d %q", code, errs)
	}
	if code, _, _ := runMain("history", "-v1", task, "-v2", filepath.Join(task, "x"), "-freetext", ftp); code != 1 {
		t.Error("history: bad v2")
	}
	if code, _, _ := runMain("history", "-v1", task, "-v2", task, "-freetext", filepath.Join(task, "x")); code != 1 {
		t.Error("history: bad freetext")
	}
	if code, out, _ := runMain("scenarios"); code != 0 || !strings.Contains(out, "### 4c") {
		t.Errorf("scenarios: %d", code)
	}
	f := trialFixture(t)
	f.goodProduct(t)
	code, out, errs := runMain("trials", "-run", f.run1, "-criteria", f.criteria, "-reviews", f.reviews, "-tmp", filepath.Join(f.root, "tmp"), "-only", "P-r1", "-check-timeout", "1m")
	if code != 0 || !strings.Contains(out, "### c-run / P-r1") {
		t.Errorf("trials: %d %q", code, errs)
	}
	orig := scenarioList
	t.Cleanup(func() { scenarioList = orig })
	scenarioList = func() []Scenario {
		return []Scenario{{Name: "bad", Steps: []step{{fresh: []fresh{{id: "A"}}}}, Expected: []string{"pass"}}}
	}
	if code, _, _ := runMain("scenarios"); code != 3 {
		t.Errorf("mismatching scenario: %d", code)
	}
	var m multi
	_ = m.Set("a")
	_ = m.Set("b")
	if m.String() != "a,b" {
		t.Error("multi")
	}
}
