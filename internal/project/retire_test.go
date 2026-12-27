package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func retirement(t *testing.T) (repoLab, Retirement) {
	t.Helper()
	r := newRepo(t)
	work, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	v := Retirement{Work: work, Instance: "100-1234567890abcdef", Order: strings.Repeat("4", 64), Transfer: r.prepare(), Base: r.git("rev-parse", r.base+"^{tree}"), Planning: true, Bring: []string{"secret"}}
	for _, n := range []string{"tree", "plan"} {
		dir := filepath.Join(work, n)
		if e := r.Checkout(t.Context(), r.base, dir); e != nil {
			t.Fatal(e)
		}
		if e := os.Mkdir(dir+"/.fw", 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(dir+"/.fw/note", []byte("retain"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	r.put("secret", "unchanged")
	for path, text := range map[string]string{"code": "v2", "secret": "unchanged"} {
		if e := os.WriteFile(work+"/tree/"+path, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	r.apply(v.Transfer)
	return r, v
}
func TestRetirementPreservesFilesAndHistory(t *testing.T) {
	r, v := retirement(t)
	ctx := t.Context()
	check := func(key string) {
		t.Helper()
		if e := r.Retire(ctx, v, key); e != nil {
			t.Fatal(e)
		}
	}
	check("")
	if e := r.Retire(ctx, v, "old"); e == nil {
		t.Fatal("old authorization")
	}
	if _, e := os.Stat(v.Work + "/plan/.fw"); e != nil {
		t.Fatal(e)
	}
	// Simulate a crash after the first move and metadata preservation.
	r.git("worktree", "move", v.Work+"/tree", v.Work+"/tree-retiring")
	if e := os.Rename(v.Work+"/tree-retiring/.fw", v.Work+"/tree-metadata"); e != nil {
		t.Fatal(e)
	}
	check(v.Key())
	check(v.Key())
	for _, n := range []string{"plan", "tree"} {
		if _, e := os.Stat(v.Work + "/" + n); !os.IsNotExist(e) {
			t.Fatal(n, e)
		}
		if b, e := os.ReadFile(v.Work + "/" + n + "-metadata/note"); e != nil || string(b) != "retain" {
			t.Fatal(n, string(b), e)
		}
	}
	if strings.Contains(r.git("worktree", "list"), v.Work) || r.read("secret") != "unchanged" || r.read("code") != "v2" {
		t.Fatal("remaining or changed checkout")
	}
	for _, id := range []string{v.Transfer.From, v.Transfer.End, v.Transfer.Code} {
		if r.git("rev-parse", "refs/fw/"+v.Instance+"/"+id) != id {
			t.Fatal(id)
		}
	}
}
func TestRetirementRejectsUnapprovedBytes(t *testing.T) {
	r, v := retirement(t)
	refuse := func() {
		t.Helper()
		if e := r.Retire(t.Context(), v, v.Key()); e == nil {
			t.Fatal("cleaned despite edit")
		}
		for _, n := range []string{"tree", "plan"} {
			if _, e := os.Stat(v.Work + "/" + n + "/.fw/note"); e != nil {
				t.Fatal(e)
			}
		}
	}
	for _, path := range []string{"/tree/new", "/tree/code", "/tree/secret", "/plan/code", "/plan/untracked"} {
		file := v.Work + path
		old, e := os.ReadFile(file)
		if e := os.WriteFile(file, []byte("new work"), 0600); e != nil {
			t.Fatal(e)
		}
		refuse()
		if os.IsNotExist(e) {
			e = os.Remove(file)
		} else if e == nil {
			e = os.WriteFile(file, old, 0600)
		}
		if e != nil {
			t.Fatal(e)
		}
	}
	// A staged version can be different even when the final worktree
	// bytes are exactly the reviewed ones.
	w := Git{Dir: v.Work + "/tree"}
	if _, e := w.Run(t.Context(), "add", "code"); e != nil {
		t.Fatal(e)
	}
	refuse()
}
