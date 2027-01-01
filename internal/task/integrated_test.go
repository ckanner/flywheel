package task

import (
	"os"
	"strings"
	"testing"
)

func TestIntegratedSnapshotUsesMergedObjects(t *testing.T) {
	run := configRepo(t)
	Put(Config.Tree+"/extra", []byte("upstream"), 0700)
	Must(os.Symlink("extra", Config.Tree+"/link"))
	run("add", "extra", "link")
	run("rm", "-q", "plain")
	snap := Snapshot{Code: strings.TrimSpace(git("", "", "write-tree")), Table: "{}"}
	run("reset", "--hard", "HEAD")
	out := t.TempDir() + "/out"
	Must(snap.FreezeIntegrated(out))
	if b, err := os.ReadFile(out + "/link"); err != nil || string(b) != "upstream" {
		t.Fatal(string(b), err)
	}
	if _, err := os.Stat(out + "/plain"); !os.IsNotExist(err) {
		t.Fatal("upstream deletion missing", err)
	}
	Put(Config.Tree+"/.git/info/attributes", []byte("extra filter=change\n"), 0600)
	run("config", "filter.change.smudge", "sed s/upstream/changed/")
	if err := snap.FreezeIntegrated(t.TempDir() + "/out"); err == nil || !strings.Contains(err.Error(), "字节") {
		t.Fatal("smudge accepted", err)
	}
	Put(Config.Tree+"/.fw/extra", []byte("other"), 0600)
	run("add", "-f", ".fw/extra")
	snap.Code = strings.TrimSpace(git("", "", "write-tree"))
	if err := snap.FreezeIntegrated(t.TempDir() + "/out"); err == nil || !strings.Contains(err.Error(), ".fw") {
		t.Fatal("reserved path accepted", err)
	}
}
