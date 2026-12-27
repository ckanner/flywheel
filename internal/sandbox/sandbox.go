// Package sandbox makes throwaway copies of a candidate checkout, where the
// engine applies a reviewer's mutation or adds a repro file and runs an
// allowed check (step1b-wiring 5). The copy is cheap where the file system can
// clone (APFS copy-on-write); elsewhere it is a plain recursive copy.
package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Copy copies src to dst, which must not exist, keeping modes and times.
func Copy(src, dst string) error {
	out, err := exec.Command("/bin/cp", CopyFlags, src, dst).CombinedOutput()
	if err != nil {
		return fmt.Errorf("copy %s: %v: %s", src, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// CopyTree makes dst hold what src holds at its top level and below, without
// the top-level entries skip names. dst must not exist.
func CopyTree(src, dst string, skip func(name string) bool) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err := os.Mkdir(dst, 0o755); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	args := []string{CopyFlags}
	for _, entry := range entries {
		if !skip(entry.Name()) {
			args = append(args, filepath.Join(src, entry.Name()))
		}
	}
	if len(args) == 1 {
		return nil
	}
	// dst ends with a separator so that a single file is copied into it.
	out, err := exec.Command("/bin/cp", append(args, dst+string(filepath.Separator))...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("copy %s: %v: %s", src, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Prefix names the temporary directories of one task, so a restart can sweep
// what an interrupted run left behind. The name carries a fixed-length hash of
// the task directory, never the task name: with names, task "foo" would match
// the directories of task "foo-bar", and one task's start would delete the
// copies another task is using.
func Prefix(taskDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(taskDir)))
	return "flywheel-converge-" + hex.EncodeToString(sum[:8]) + "-"
}

// Sweep removes the temporary directories a previous run of the task in
// taskDir left in dir (normally os.TempDir()). It returns how many it removed.
func Sweep(dir, taskDir string) int {
	matches, _ := filepath.Glob(filepath.Join(dir, Prefix(taskDir)+"*"))
	n := 0
	for _, m := range matches {
		if os.RemoveAll(m) == nil {
			n++
		}
	}
	return n
}
