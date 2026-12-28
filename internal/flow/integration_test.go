package flow

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/exercise"
)

func TestFinalPartFreezesPeerFromApprovalToMerge(t *testing.T) {
	b, m, v, _ := mapTrial(t)
	root := b.Sites["main"].Root
	x := m.Map.Blocks[1]
	prior := v.Part("B1")
	ctx := t.Context()
	if _, e := b.partners(ctx, m.Map.Map, v, x); e == nil {
		t.Fatal("accepted unfinished block")
	}
	old := git(t, root, "rev-parse", "HEAD")
	put(t, root, "clamp.py", "def limit(n): return max(1,n)\n")
	git(t, root, "commit", "-qam", "backend")
	prior.Tree = git(t, root, "rev-parse", "HEAD^{tree}")
	prior.State = "candidate"
	future := git(t, root, "rev-parse", "HEAD")
	git(t, root, "reset", "--hard", old)
	peers, e := b.partners(ctx, m.Map.Map, v, x)
	check(t, e)
	o := Order{Peers: peers, Root: b.Sites["web"].Root, Part: &atlas.Link{Block: x.ID}}
	if len(peers) != 1 || peers[0].Alias != "main" || peers[0].Tree != prior.Tree {
		t.Fatal(peers)
	}
	if o.CheckPeers(ctx) == nil {
		t.Fatal("predecessor had not landed")
	}
	page := agreement.Page{Output: "代码", Criteria: []agreement.Criterion{{Kind: agreement.Check}}}
	if o.checkPeers(page) == nil {
		t.Fatal("no cross-repository exercise")
	}
	page.Criteria = append(page.Criteria, agreement.Criterion{Kind: agreement.Action})
	check(t, o.checkPeers(page))
	git(t, root, "merge", "--ff-only", future)
	prior.State, prior.End = "done", future
	actual, e := b.partners(ctx, m.Map.Map, v, x)
	check(t, e)
	if len(actual) != 1 || actual[0] != peers[0] {
		t.Fatal(actual)
	}
	before := o.Digest()
	l := exercise.Lab{}
	put(t, root, "clamp.py", "uncommitted change")
	check(t, o.exercisePeers(ctx, &l, filepath.Join(t.TempDir(), "exported")))
	data, e := os.ReadFile(filepath.Join(l.Peers["main"], "clamp.py"))
	check(t, e)
	if string(data) != "def limit(n): return max(1,n)\n" {
		t.Fatal("leaked working tree")
	}
	review := t.TempDir()
	check(t, os.Mkdir(filepath.Join(review, ".fw"), 0700))
	check(t, o.reviewPeers(ctx, review))
	peerCopy := filepath.Join(review, ".fw/peers/main/clamp.py")
	view, err := os.ReadFile(peerCopy)
	check(t, err)
	info, err := os.Stat(peerCopy)
	check(t, err)
	if string(view) != string(data) || info.Mode().Perm()&0222 != 0 {
		t.Fatal("wrong review copy or writable")
	}
	if o.reviewPeers(ctx, review) == nil {
		t.Fatal("reused an existing peer directory")
	}
	git(t, root, "commit", "-qam", "replace interface")
	if o.CheckPeers(ctx) == nil {
		t.Fatal("peer changed after verification")
	}
	o.Peers[0].Tree = git(t, root, "rev-parse", "HEAD^{tree}")
	if before == o.Digest() {
		t.Fatal("approval does not bind peer tree")
	}
	git(t, root, "reset", "--hard", old)
	if _, e = b.partners(ctx, m.Map.Map, v, x); e == nil {
		t.Fatal("missing prior delivery")
	}
}
