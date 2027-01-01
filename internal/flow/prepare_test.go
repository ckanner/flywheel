package flow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/seat"
)

func trial(t *testing.T, extra string) Prepare {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	repo := dir + "/repo"
	put(t, repo, "clamp.py", "def limit(n): return n\n")
	put(t, repo, "test_clamp.py", negative)
	put(t, repo, ".gitignore", "local/\n")
	put(t, repo, "project.toml", "[git]\nfrom='main'\ninto='main'\n[check.all]\nrun='"+testCmd+"'\n[paths]\ntests=['test_*.py']\n"+extra)
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "base")
	dev, review, err := (seat.Config{}).Pair("日常", "codex")
	check(t, err)
	return Prepare{Home: dir + "/home", User: dir + "/user", ID: "First", Root: repo, Raw: contract, ProjectPath: repo + "/project.toml", Developer: dev, Reviewer: review}
}
func TestPrepareAndApprove(t *testing.T) {
	ctx := t.Context()
	p := trial(t, "bring=['local/样本.txt']\n")
	put(t, p.Root, "local/样本.txt", "dummy")
	put(t, p.Root, "clamp.py", "do not touch")
	v, e := p.Prepare(ctx)
	check(t, e)
	if v.Order.Before.Observed["A1"].OK || len(v.Order.Before.Questions) != 0 || v.Order.Base != git(t, p.Root, "rev-parse", "HEAD^{tree}") {
		t.Fatal(v)
	}
	if _, err := os.Lstat(v.Order.Tree + "/local/样本.txt"); !os.IsNotExist(err) {
		t.Fatal("copied before approval")
	}
	bad := v
	bad.Order.Target = "other"
	if _, e = bad.Approve(ctx, p.Home, nil); e == nil {
		t.Fatal("edited approval")
	}
	if _, e = v.Approve(ctx, p.Home, map[string]string{"A1": evidence.Leave}); e == nil {
		t.Fatal("extra decision")
	}
	spec, e := v.Approve(ctx, p.Home, nil)
	check(t, e)
	loaded, e := Load(p.Home, p.ID, spec)
	check(t, e)
	if loaded.Tree != spec.Tree || loaded.Digest() != spec.Order || loaded.Developer.Door != "codex" || loaded.Reviewer.Door != "claude" {
		t.Fatal("selection")
	}
	for file, value := range map[string]string{spec.Tree + "/local/样本.txt": "dummy", spec.Tree + "/.fw/task.md": contract, p.Root + "/clamp.py": "do not touch"} {
		b, e := os.ReadFile(file)
		if e != nil || string(b) != value {
			t.Fatal(e, file)
		}
	}
}
func TestApprovalStaleOrUntrusted(t *testing.T) {
	ctx := t.Context()
	p := trial(t, "")
	p.Raw = strings.Replace(contract, "现在不过", "现在就过", 1)
	v, err := p.Prepare(ctx)
	check(t, err)
	if len(v.Order.Before.Questions) != 1 {
		t.Fatal("no baseline decision")
	}
	if _, err = v.Approve(ctx, p.Home, nil); err == nil {
		t.Fatal("missing decision")
	}
	put(t, v.Order.Tree, "clamp.py", "changed")
	if _, err = v.Approve(ctx, p.Home, map[string]string{"A1": evidence.Fix}); err == nil {
		t.Fatal("dirty tree")
	}
	git(t, v.Order.Tree, "restore", "clamp.py")
	put(t, p.Root, "note", "update")
	git(t, p.Root, "add", "note")
	git(t, p.Root, "commit", "-qm", "later")
	if _, err = v.Approve(ctx, p.Home, map[string]string{"A1": evidence.Fix}); err == nil {
		t.Fatal("advanced base")
	}
	p.ID = "Second"
	put(t, p.Root, "project.toml", "[git]\nfrom='main'\ninto='main'\n")
	if _, err = p.Prepare(ctx); err == nil {
		t.Fatal("uncommitted project configuration")
	}
}
func TestOnlyOwnedReviewCopyCanBeCleaned(t *testing.T) {
	h := t.TempDir()
	const id = "1798374382117000000-1ee1c56c3dd7c7ae"
	parent := h + "/work/T/review"
	path := parent + "/copy-" + id
	put(t, path, "one", "1")
	if CleanReview(h, "T", id) == nil {
		t.Fatal("no ownership")
	}
	put(t, parent, "owned-"+id, id)
	check(t, CleanReview(h, "T", id))
	if _, e := os.Lstat(path); !os.IsNotExist(e) {
		t.Fatal("left copy")
	}
	if CleanReview(h, "../T", id) == nil || CleanReview(h, "T", "..") == nil {
		t.Fatal("unsafe component")
	}
}

func TestApprovalRejectsFilesThatCouldEnterGit(t *testing.T) {
	p := trial(t, "bring=['example']\n")
	put(t, p.Root, "example", "local")
	v, e := p.Prepare(t.Context())
	check(t, e)
	if _, e = v.Approve(t.Context(), p.Home, nil); e == nil {
		t.Fatal("unignored local data copied")
	}
	if _, e = os.Stat(v.Order.Tree + "/.fw"); !os.IsNotExist(e) {
		t.Fatal("wrote control before validation")
	}
	if _, e = os.Stat(v.Order.Tree + "/example"); !os.IsNotExist(e) {
		t.Fatalf("staged local file %v", e)
	}
}
