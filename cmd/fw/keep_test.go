package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// The periodic output sweep and the last sweep on stop share the same
// collector. Neither may remove a working copy via its parent directory.
func TestRetentionCannotBypassCopyDeadline(t *testing.T) {
	newJudge(t)
	task.Config.Keep = 1
	const copyPath = "rounds/1/check-old/tree"
	const kept = "rounds/3/review-latest/out"
	for i, name := range []string{copyPath, "rounds/2/check-done/out", kept} {
		task.Must(os.MkdirAll(task.Dir+name, 0o700))
		at := time.Unix(int64(100+i), 0)
		task.Must(os.Chtimes(task.Dir+filepath.Dir(filepath.Dir(name)), at, at))
	}
	check := func(name string, want bool) {
		t.Helper()
		if _, e := os.Lstat(task.Dir + name); want && e != nil || !want && !os.IsNotExist(e) {
			t.Fatalf("%s present=%v, stat: %v", name, want, e)
		}
	}
	collect := func() {
		t.Helper()
		var c collector
		c.outputs("rounds/")
		if len(c.notes) > 0 {
			t.Fatal(c.notes)
		}
		check(kept, true)
	}
	msg := removeCopies(time.Unix(1, 0), nil)
	if !strings.Contains(msg, copyPath) {
		t.Fatal(msg)
	}
	collect()
	check("rounds/2", false)
	check(copyPath, true)
	if s := leftoverCopies(); !strings.Contains(s, copyPath) {
		t.Fatal(s)
	}
	if s := removeCopies(time.Time{}, nil); s != "" {
		t.Fatal(s)
	}
	collect()
	check("rounds/1", false)
	if s := leftoverCopies(); s != "" {
		t.Fatal(s)
	}
}

func TestUnknownCopyIsReportedAndDoesNotHideOthers(t *testing.T) {
	newJudge(t)
	const blocked = "rounds/1/check-locked"
	const other = "rounds/2/review-next/tree"
	for _, path := range []string{blocked + "/tree", other} {
		task.Must(os.MkdirAll(task.Dir+path, 0o700))
	}
	task.Must(os.Chmod(task.Dir+blocked, 0))
	t.Cleanup(func() { _ = os.Chmod(task.Dir+blocked, 0o700) })
	if s := leftoverCopies(); !strings.Contains(s, blocked) || !strings.Contains(s, other) {
		t.Fatalf("missing pending path: %s", s)
	}
	msg := removeCopies(time.Time{}, nil)
	if !strings.Contains(msg, blocked) || !strings.Contains(msg, "ctl stop") || strings.Contains(msg, other) {
		t.Fatal(msg)
	}
	if _, e := os.Lstat(task.Dir + other); !os.IsNotExist(e) {
		t.Fatalf("second copy: %v", e)
	}
	task.Must(os.Chmod(task.Dir+blocked, 0o700))
	if s := removeCopies(time.Time{}, nil); s != "" {
		t.Fatal(s)
	}
	if _, e := os.Lstat(task.Dir + blocked + "/tree"); !os.IsNotExist(e) {
		t.Fatalf("first copy: %v", e)
	}
}

func TestStopCleansOnlyTheAttachedCopy(t *testing.T) {
	newJudge(t)
	base := task.Dir + "rounds/1/check-1"
	tree := base + "/tree"
	next := base + "/out"
	task.Must(os.MkdirAll(tree+"/nested", 0o700))
	task.Must(os.MkdirAll(next, 0o700))
	task.Must(os.WriteFile(next+"/marker", []byte("saved"), 0o600))
	task.Must(os.Symlink("../../out", tree+"/nested/link"))
	task.Must(os.Symlink(t.TempDir(), tree+"/absolute"))
	task.Must(os.Symlink("absent", tree+"/broken"))
	task.Must(os.Link(next+"/marker", tree+"/nested/hard"))
	task.Must(unix.Mkfifo(tree+"/fifo", 0o600))
	for i := range 143 {
		task.Must(os.WriteFile(tree+"/nested/"+strconv.Itoa(i), nil, 0o600))
	}
	if e := task.RemoveCopy(tree, time.Unix(1, 0)); !errors.Is(e, os.ErrDeadlineExceeded) {
		t.Fatalf("expired stop: %v", e)
	}
	if files, e := os.ReadDir(tree + "/nested"); e != nil || len(files) != 145 {
		t.Fatalf("unexpected early removal: %v, %d", e, len(files))
	}
	end := time.Now().Add(10 * time.Second)
	for _, bad := range []string{task.Dir, next, t.TempDir(), base + "/tree/nested"} {
		if e := task.RemoveCopy(bad, end); e == nil {
			t.Fatalf("accepted invalid target %s", bad)
		}
	}
	task.Must(task.RemoveCopy(tree, end))
	task.Must(task.RemoveCopy(tree, end))
	if _, e := os.Lstat(tree); !os.IsNotExist(e) {
		t.Fatalf("still present: %v", e)
	}
	task.Must(os.Symlink(next, tree))
	if e := task.RemoveCopy(tree, end); e == nil {
		t.Fatal("accepted a linked root")
	}
	if b, e := os.ReadFile(next + "/marker"); e != nil || string(b) != "saved" {
		t.Fatalf("other output %q %v", b, e)
	}
}
