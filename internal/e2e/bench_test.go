package e2e

import (
	"slices"
	"testing"
)

// 场地自己先要靠得住：关一格、撤销，里面的程序没断。不经过 fw。
func TestBenchUndo(t *testing.T) {
	t.Parallel()
	if host() != "rex" {
		t.Skip("要真的 Rex，没跑")
	}
	l := newLab(t, "claude", "rex")
	l.rex("new", "T1", "--window", "A", "-c", l.tree, "--keep-open", "--shell=none", "--json", "--", "/bin/sleep", "300")
	l.rex("split", "-s", "T1", "--split=right", "--keep-open", "--shell=none", "--json", "--", "/bin/sh", "-c", ": run T1; sleep 300; :")
	b := l.pane("run")
	if b == nil {
		t.Fatalf("没有这一格：%+v", l.blocks())
	}
	undo := l.closePane("run")
	if born(b.Pid) == 0 {
		t.Fatal("可以撤销的关，里面的程序不该停")
	}
	undo()
	if after := l.pane("run"); after == nil || after.Pid != b.Pid || !slices.ContainsFunc(l.blocks(), func(x block) bool { return x.ID == b.ID }) {
		t.Fatalf("撤销以后不是原来那一格：%+v，原来 %+v", after, b)
	}
}
