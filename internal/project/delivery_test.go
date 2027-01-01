package project

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

type repoLab struct {
	*testing.T
	Git
	base, code string
}

func newRepo(t *testing.T) repoLab {
	t.Helper()
	d, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	r := repoLab{T: t, Git: Git{Dir: d}}
	r.git("init", "-q", "-b", "main")
	r.git("config", "user.name", "Example")
	r.git("config", "user.email", "one@example.invalid")
	r.put("code", "v1")
	r.put(".gitignore", "secret\n")
	r.git("add", ".")
	r.git("commit", "-qm", "start")
	r.base = r.git("rev-parse", "HEAD")
	r.put("code", "v2")
	r.git("add", ".")
	r.code = r.git("write-tree")
	r.git("restore", "--source=HEAD", "--staged", "--worktree", "code")
	return r
}
func (r repoLab) git(a ...string) string {
	r.Helper()
	s, e := r.Git.Run(r.Context(), a...)
	if e != nil {
		r.Fatal(a, e)
	}
	return s
}
func (r repoLab) put(name, data string) {
	r.Helper()
	if e := os.WriteFile(filepath.Join(r.Dir, name), []byte(data), 0600); e != nil {
		r.Fatal(e)
	}
}
func (r repoLab) read(name string) string {
	r.Helper()
	b, e := os.ReadFile(filepath.Join(r.Dir, name))
	if e != nil {
		r.Fatal(e)
	}
	return string(b)
}
func (r repoLab) prepare() task.Transfer {
	r.Helper()
	p, e := r.Prepare(r.Context(), "main", r.base, r.code, "fix: preserve line endings")
	if e != nil {
		r.Fatal(e)
	}
	return p
}
func (r repoLab) apply(p task.Transfer) {
	r.Helper()
	if e := r.Apply(r.Context(), p); e != nil {
		r.Fatal(e)
	}
}
func TestDeliverBothCheckoutPaths(t *testing.T) {
	for _, mode := range []string{"main", "free", "linked"} {
		t.Run(mode, func(t *testing.T) {
			r := newRepo(t)
			if mode != "main" {
				r.git("switch", "-qc", "other")
			}
			other := filepath.Join(t.TempDir(), "other path")
			if mode == "linked" {
				r.git("worktree", "add", "-q", other, "main")
			}
			original := r.git("write-tree")
			p := r.prepare()
			if p.NeedsCheck() || r.git("rev-parse", "main") != r.base || r.git("write-tree") != original || r.read("code") != "v1" {
				t.Fatal("preview changed the checkout")
			}
			r.apply(p)
			r.apply(p)
			if r.git("rev-parse", "main") != p.End || r.git("show", "main:code") != "v2" || r.git("show", "-s", "--format=%P", p.End) != r.base || r.git("status", "--porcelain") != "" {
				t.Fatal(p)
			}
			if mode == "main" && r.read("code") != "v2" || mode != "main" && r.read("code") != "v1" {
				t.Fatal("wrong checkout")
			}
			if mode == "linked" {
				b, e := os.ReadFile(other + "/code")
				if e != nil || string(b) != "v2" {
					t.Fatal(e, string(b))
				}
			}
		})
	}
}
func TestDeliveryFollowsTargetOnlyAfterRecheck(t *testing.T) {
	r := newRepo(t)
	first := r.prepare()
	r.put("other", "theirs")
	r.git("add", ".")
	r.git("commit", "-qm", "other")
	second := r.prepare()
	if !second.NeedsCheck() || second.Head == r.base || r.git("show", second.End+":other") != "theirs" || r.git("show", second.End+":code") != "v2" {
		t.Fatal(second)
	}
	if e := r.Apply(t.Context(), first); !errors.Is(e, ErrMoved) {
		t.Fatal(e)
	}
	r.git("reset", "-q", "--hard", r.base)
	if e := r.Apply(t.Context(), second); !errors.Is(e, ErrMoved) {
		t.Fatal(e)
	}
	if r.git("rev-parse", "main") != r.base {
		t.Fatal("rewind lost")
	}
	r.git("reset", "-q", "--hard", second.Head)
	r.apply(second)
	if r.git("rev-list", "--count", r.base+"..main") != "2" || r.read("other") != "theirs" {
		t.Fatal("merged an extra commit")
	}
	noop := r.prepare()
	if noop.End != second.End {
		t.Fatal("already integrated", noop)
	}
}
func TestConflictsAndConcurrentDeliveries(t *testing.T) {
	r := newRepo(t)
	p := r.prepare()
	r.put("code", "mine")
	if e := r.Apply(t.Context(), p); e == nil || r.read("code") != "mine" || r.git("rev-parse", "main") != r.base {
		t.Fatal("dirty checkout", e)
	}
	r.git("add", ".")
	r.git("commit", "-qm", "different")
	head := r.git("rev-parse", "HEAD")
	if _, e := r.Prepare(t.Context(), "main", r.base, r.code, "fix: protect changes"); e == nil || r.read("code") != "mine" || r.git("rev-parse", "HEAD") != head {
		t.Fatal("merge conflict", e)
	}
	lock, e := r.lock(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Close()
	if e = r.Apply(t.Context(), p); e == nil || errors.Is(e, ErrMoved) {
		t.Fatal("lock", e)
	}
}
func TestDeliveryPreservesLocalAndIgnoredFiles(t *testing.T) {
	for _, file := range []string{"secret", "note"} {
		t.Run(file, func(t *testing.T) {
			r := newRepo(t)
			r.put(file, "versioned")
			r.git("add", "-f", file)
			r.code = r.git("write-tree")
			r.git("restore", "--staged", file)
			p := r.prepare()
			r.put(file, "private")
			if e := r.Apply(t.Context(), p); e == nil || r.read(file) != "private" || r.git("rev-parse", "main") != r.base {
				t.Fatal("local file overwritten", e)
			}
		})
	}
}
func TestRejectWrongDeliveryProof(t *testing.T) {
	r := newRepo(t)
	for _, branch := range []string{"", "--other", "refs/heads/main", "HEAD", "no such", "missing"} {
		if _, e := r.Prepare(t.Context(), branch, r.base, r.code, "ok"); e == nil {
			t.Fatal(branch)
		}
	}
	p := r.prepare()
	p.Tree = r.git("rev-parse", "HEAD^{tree}")
	if e := r.Apply(t.Context(), p); e == nil || r.git("rev-parse", "main") != r.base {
		t.Fatal(e)
	}
}

func TestDeliveryRejectsBranchMergeOptions(t *testing.T) {
	r := newRepo(t)
	p := r.prepare()
	r.git("config", "branch.main.mergeOptions", "--squash")
	if e := r.Apply(t.Context(), p); e == nil || r.git("status", "--porcelain") != "" || r.git("rev-parse", "HEAD") != r.base || r.read("code") != "v1" {
		t.Fatalf("checkout changed or options ignored: %v", e)
	}
	r.git("config", "--unset", "branch.main.mergeOptions")
	r.apply(p)
}
