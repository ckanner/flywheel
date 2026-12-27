package project

import (
	"os"
	"testing"
)

func TestStagedPortionCannotLeakAcrossBlocks(t *testing.T) {
	r := newRepo(t)
	ctx := t.Context()
	r.put("code", "v2")
	r.put("next", "other")
	r.git("add", ".")
	from, src := r.git("rev-parse", "HEAD^{tree}"), r.git("write-tree")
	r.git("restore", "--staged", "--worktree", "--source=HEAD", "code", "next")
	p := Portion{From: from, Code: src, Paths: []string{"code"}}
	r.put("independent", "unrelated")
	r.git("add", ".")
	r.git("commit", "-qm", "advance")
	tip := r.git("rev-parse", "HEAD^{tree}")
	tree, e := p.Rebase(ctx, r.Git, tip, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if r.read("code") != "v1" || r.git("write-tree") != tip {
		t.Fatal("changed original checkout or index")
	}
	if e = r.ApplyPortion(ctx, tip, tree); e != nil {
		t.Fatal(e)
	}
	if !r.IsPortion(ctx, tip, tree) || r.read("code") != "v2" || r.read("independent") != "unrelated" || r.git("write-tree") != tip {
		t.Fatal("wrong application")
	}
	if _, e = os.Stat(r.Dir + "/next"); !os.IsNotExist(e) {
		t.Fatal("leaked next block")
	}
	r.put("code", "different")
	r.git("add", ".")
	r.git("commit", "-qm", "conflict")
	if r.IsPortion(ctx, tip, tree) {
		t.Fatal("accepted dirty checkout")
	}
	if _, e = p.Rebase(ctx, r.Git, r.git("rev-parse", "HEAD^{tree}"), t.TempDir()); e == nil {
		t.Fatal("conflict discarded")
	}
	if r.read("code") != "different" || r.git("status", "--porcelain") != "" {
		t.Fatal("conflict touched original")
	}
	p.Paths = []string{"../code"}
	if _, e = p.Rebase(ctx, r.Git, tip, t.TempDir()); e == nil {
		t.Fatal("path escaped")
	}
}
