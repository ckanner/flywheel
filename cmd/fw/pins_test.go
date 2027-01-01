package main

import (
	"github.com/ckanner/flywheel/internal/task"
	"os/exec"
	"strings"
	"testing"
)

func TestPauseKeepsCurrentPinUntilCandidateChanges(t *testing.T) {
	j := newJudge(t)
	dir := t.TempDir()
	task.Config.Tree = dir
	task.Must(exec.Command("git", "init", "-q", dir).Run())
	task.Put(dir+"/code", []byte("A"), 0600)
	var c task.Cache
	a := c.Tree()
	j.View = &a
	j.pin(a.Code)
	j.Gate.Pause()
	j.sweepPins()
	check := func(want string) {
		t.Helper()
		b, e := exec.Command("git", "-C", dir, "for-each-ref", "--format=%(objectname)", "refs/fw/").Output()
		if e != nil || strings.TrimSpace(string(b)) != want {
			t.Fatal(e, string(b), want, j.content.pinWarning)
		}
	}
	check(a.Code)
	task.Put(dir+"/code", []byte("B"), 0600)
	b := c.Tree()
	if a.Code == b.Code {
		t.Fatal("missing edit")
	}
	j.View = &b
	j.pin(b.Code)
	j.sweepPins()
	check(b.Code)
	j.Stopped = true
	j.sweepPins()
	check("")
}
