package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reflect"
)

func TestCopyAndSweep(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a", "f.txt"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	dst := filepath.Join(tmp, Prefix("/repo/docs/task")+"1")
	if err := Copy(src, dst); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dst, "a", "f.txt"))
	if err := err; err != nil {
		t.Fatal(err)
	}
	if got, want := string(b), "x"; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
	info, err := os.Stat(filepath.Join(dst, "a", "f.txt"))
	if err := err; err != nil {
		t.Fatal(err)
	}
	if got, want := info.Mode().Perm(), os.FileMode(0o640); !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
	if err := Copy(filepath.Join(src, "missing"), filepath.Join(tmp, "y")); err == nil || !strings.Contains(err.Error(), "copy ") {
		t.Errorf("expected %q, got %v", "copy ", err)
	}

	other := filepath.Join(tmp, Prefix("/repo/docs/other")+"1")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := Sweep(tmp, "/repo/docs/task"), 1; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Error("dst", err)
	}
	if info, err := os.Stat(other); err != nil || info.IsDir() != true {
		t.Error("other, \"another task's directory stays\"", err)
	}
	if Sweep(tmp, "/repo/docs/task") != 0 {
		t.Error("Sweep(tmp, \"/repo/docs/task\")", Sweep(tmp, "/repo/docs/task"))
	}
}

// Two tasks whose names are prefixes of each other never sweep each other's
// copies: the name carries a hash of the task directory, not the task name.
func TestSweepNeverTouchesATaskWithAPrefixedName(t *testing.T) {
	tmp := t.TempDir()
	foo, fooBar := filepath.Join("/repo", "docs", "foo"), filepath.Join("/repo", "docs", "foo-bar")
	if len(Prefix(foo)) != len(Prefix(fooBar)) {
		t.Error("Prefix(foo), len(Prefix(fooBar)), \"fixed length: no prefix can extend another\"", Prefix(foo))
	}
	if strings.HasPrefix(Prefix(fooBar), Prefix(foo)) {
		t.Error("strings.HasPrefix(Prefix(fooBar), Prefix(foo))", strings.HasPrefix(Prefix(fooBar), Prefix(foo)))
	}
	if got, want := Prefix(foo+"/"), Prefix(foo); !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
	mine, theirs := filepath.Join(tmp, Prefix(foo)+"1"), filepath.Join(tmp, Prefix(fooBar)+"1")
	if err := os.Mkdir(mine, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(theirs, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, want := Sweep(tmp, foo), 1; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
	if _, err := os.Stat(mine); !os.IsNotExist(err) {
		t.Error("mine", err)
	}
	if info, err := os.Stat(theirs); err != nil || info.IsDir() != true {
		t.Error("theirs, \"foo-bar's copy in use stays\"", err)
	}
	if got, want := Sweep(tmp, fooBar), 1; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
	if _, err := os.Stat(theirs); !os.IsNotExist(err) {
		t.Error("theirs", err)
	}
}

func TestCopyTreeLeavesOutTheSkippedEntries(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "a", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a", ".git", "f"), []byte("nested"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, ".git"), []byte("pointer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	noGit := func(name string) bool { return name == ".git" }
	dst := filepath.Join(t.TempDir(), "x", "copy")
	if err := CopyTree(src, dst, noGit); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".git")); !os.IsNotExist(err) {
		t.Error("filepath.Join(dst, \".git\")", err)
	}
	if info, err := os.Stat(filepath.Join(dst, "a", ".git", "f")); err != nil || info.IsDir() != false {
		t.Error("filepath.Join(dst, \"a\", \".git\", \"f\"), \"only the top level is skipped\"", err)
	}
	target, err := os.Readlink(filepath.Join(dst, "link"))
	if err := err; err != nil {
		t.Fatal(err)
	}
	if got, want := target, "a"; !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}

	if err := CopyTree(src, dst, noGit); err == nil || !strings.Contains(err.Error(), "copy ") {
		t.Errorf("expected %q, got %v", "copy ", err)
	}
	if err := CopyTree(filepath.Join(src, "missing"), filepath.Join(dst, "y"), noGit); err == nil || !strings.Contains(err.Error(), "copy ") {
		t.Errorf("expected %q, got %v", "copy ", err)
	}
	if err := CopyTree(src, filepath.Join(src, ".git", "below", "y"), noGit); err == nil || !strings.Contains(err.Error(), "copy ") {
		t.Errorf("expected %q, got %v", "copy ", err)
	}
	empty := filepath.Join(t.TempDir(), "empty")
	if err := CopyTree(t.TempDir(), empty, noGit); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(empty); err != nil || info.IsDir() != true {
		t.Error("empty", err)
	}
	locked := t.TempDir()
	if err := os.WriteFile(filepath.Join(locked, "f"), nil, 0o000); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if err := CopyTree(locked, filepath.Join(t.TempDir(), "z"), noGit); err == nil || !strings.Contains(err.Error(), "copy ") {
			t.Errorf("expected %q, got %v", "copy ", err)
		}
	}
}
