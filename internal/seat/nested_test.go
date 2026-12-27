package seat

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestNestedWorkspaceKeepsControlAndCredentialsPrivate(t *testing.T) {
	r := testRequest(t, "codex")
	r.Home = r.User + "/.flywheel/rex"
	r.Tree = r.Home + "/work/T2/tree"
	for _, d := range []string{r.Tree, r.Home + "/work/T1", r.Home + "/auxiliary", r.User + "/.flywheel/legacy"} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	hidden := r.hidden()
	for _, p := range []string{r.Home + "/work/T1", r.Home + "/auxiliary", r.Home + "/tasks", r.Home + "/clients", r.User + "/.flywheel/legacy", r.User + "/.codex", r.Home + "/work/T2/review"} {
		if !slices.Contains(hidden, p) {
			t.Errorf("%s left visible", p)
		}
	}
	for _, p := range hidden {
		if strings.HasPrefix(r.Tree, p+"/") || p == r.Tree {
			t.Errorf("client told that working directory is private: %s", p)
		}
	}
	if !strings.Contains(r.codexConfig(false), `"." = "read"`) || strings.Contains(r.codexConfig(false), `"." = "write"`) || !strings.Contains(r.codexConfig(true), `".fw/task.md" = "read"`) {
		t.Fatal("wrong per-role access")
	}
	r.Tree = r.Home + "/work/missing/subdir"
	if !slices.Contains(r.hidden(), r.Home) {
		t.Fatal("incomplete path opened control files")
	}
	r.Tree = r.Home + "/work/../clients"
	if !slices.Contains(r.hidden(), r.Home) {
		t.Fatal("unclean path was used")
	}
}
