package flow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/seat"
)

func TestMapRevisionExaminesDeliveredFilesAndFencesBranchChanges(t *testing.T) {
	b, m, v, j := mapTrial(t)
	update := func(name, value string) {
		root := b.Sites[name].Root
		put(t, root, "clamp.py", value)
		put(t, root, ".env", "secret")
		git(t, root, "add", "clamp.py", ".env")
		git(t, root, "commit", "-qm", "deliver")
	}
	update("main", good)
	update("web", "def show(): return 1")
	put(t, b.Sites["web"].Root, "clamp.py", "uncommitted local change")
	d, e := b.ReadDraft()
	check(t, e)
	check(t, b.Freeze(j.Dir, d))
	i := PlanInput{Brief: b.Digest(), Draft: d.Digest(), Instance: j.Instance, Replaces: v.Revision, Round: 2}
	ask := j.ask
	j.ask = func(ctx context.Context, req seat.Request, schema []byte) (seat.Reply, error) {
		for _, name := range []string{"main", "web"} {
			dir := filepath.Join(req.Tree, "start", name)
			body, err := os.ReadFile(filepath.Join(dir, "clamp.py"))
			check(t, err)
			if name == "main" && string(body) != good || name == "web" && string(body) != "def show(): return 1" {
				t.Fatal("stale plan or uncommitted files", name)
			}
			if _, err = os.Lstat(filepath.Join(dir, ".env")); !os.IsNotExist(err) {
				t.Fatal("copied a protected file")
			}
		}
		if _, err := os.Lstat(filepath.Join(req.Tree, "clamp.py")); !os.IsNotExist(err) {
			t.Fatal("included original checkout")
		}
		return ask(ctx, req, schema)
	}
	r, e := j.RunPlan(t.Context(), b, i)
	check(t, e)
	check(t, r.Save(j.Dir))
	if len(r.MapSources) != 2 || r.MapSources["main"].StartCommit == m.Commit {
		t.Fatal("review not bound to delivered sources")
	}
	proposal, e := b.Proposal(j.Home, r, false, "")
	check(t, e)
	grant := Grant{Instance: i.Instance, Brief: i.Brief, Version: i.Draft, Revision: r.Revision, ChoiceID: proposal.Revision, Report: r.ID()}
	update("web", "another commit")
	if _, err := b.Install(t.Context(), j.Home, j.Dir, grant); err == nil || !strings.Contains(err.Error(), "分支已变化") {
		t.Fatalf("stale approval: %v", err)
	}
	j.ask = func(ctx context.Context, req seat.Request, schema []byte) (seat.Reply, error) {
		update("main", "changed during review")
		return ask(ctx, req, schema)
	}
	i.Round++
	if r, e = j.RunPlan(t.Context(), b, i); e == nil || !strings.Contains(e.Error(), "分支已变化") || r.Revision != "" {
		t.Fatal(r.Revision, e)
	}
}

func TestMapRevisionKeepsStartAndTargetApart(t *testing.T) {
	b, m, _, _ := mapTrial(t)
	s := b.Sites["main"]
	git(t, s.Root, "branch", "opening")
	put(t, s.Root, "clamp.py", good)
	git(t, s.Root, "commit", "-am", "deliver")
	s.Project.Git.From = "opening"
	b.Sites["main"] = s
	dir := t.TempDir()
	seen, e := b.mapSources(t.Context(), m.Map, dir)
	check(t, e)
	read := func(path string) string {
		p, err := os.ReadFile(filepath.Join(dir, path, "main", "clamp.py"))
		check(t, err)
		return string(p)
	}
	if strings.TrimSpace(read("start")) == good || read("delivered") != good || seen["main"].TargetTree == seen["main"].StartTree {
		t.Fatal("lost branch difference")
	}
	check(t, b.checkMapSources(t.Context(), m.Map, seen))
	delete(b.Sites, "main")
	if _, e = b.mapSources(t.Context(), m.Map, ""); e == nil {
		t.Fatal("unregistered alias")
	}
}
