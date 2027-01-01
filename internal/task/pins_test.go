package task

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestAlreadyPinnedCandidateNeedsNoLock(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	Init("judge", "T1")
	root := t.TempDir()
	Config.Tree = root
	Must(exec.Command("git", "init", "-q", root).Run())
	var index Cache
	Put(root+"/a", []byte("first"), 0600)
	first := index.Tree().Code
	PinTree(first)
	name := pinDir() + first
	path := root + "/.git/" + name
	// A process interrupted in update-ref may leave the lock. It belongs to
	// Git and must never be cleaned up by a later Flywheel process.
	Put(path+".lock", []byte("occupied"), 0600)
	if err := Try(func() { PinTree(first) }); err != nil {
		t.Fatalf("cannot reuse a direct pin: %v", err)
	}
	if data, e := os.ReadFile(path + ".lock"); e != nil || string(data) != "occupied" || ownPins()[name] != first {
		t.Fatal("lock or pin changed", e)
	}
	Must(os.Remove(path + ".lock"))
	Put(root+"/a", []byte("second"), 0600)
	second := index.Tree().Code
	git("", "", "update-ref", name, second, first)
	if Try(func() { PinTree(first) }) == nil || strings.TrimSpace(git("", "", "rev-parse", name)) != second {
		t.Fatal("stole a conflicting ref")
	}
	git("", "", "update-ref", "-d", name, second)
	git("", "", "update-ref", "refs/fw/other/source", first)
	git("", "", "symbolic-ref", name, "refs/fw/other/source")
	if Try(func() { PinTree(first) }) == nil || strings.TrimSpace(git("", "", "symbolic-ref", name)) != "refs/fw/other/source" {
		t.Fatal("used a symbolic ref")
	}
}
