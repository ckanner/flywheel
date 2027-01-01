package main

import (
	"os"
	"testing"

	"github.com/ckanner/flywheel/internal/leftover"
)

// TestMain keeps the host's environment, its API keys above all, out of the
// tests.
func TestMain(m *testing.M) {
	os.Exit(leftover.Run(func() int {
		path, tmp := os.Getenv("PATH"), os.TempDir()
		os.Clearenv()
		os.Setenv("PATH", path)
		os.Setenv("TMPDIR", tmp)
		home, err := os.MkdirTemp(tmp, "fw-replay-")
		if err != nil {
			panic(err)
		}
		os.Setenv("HOME", home)
		code := m.Run()
		os.RemoveAll(home)
		return code
	}))
}

func TestMainExitCode(t *testing.T) {
	origExit, origArgs := exit, os.Args
	t.Cleanup(func() { exit, os.Args = origExit, origArgs })
	got := -1
	exit = func(code int) { got = code }
	os.Args = []string{"converge-replay"}
	main()
	if got != 1 {
		t.Errorf("no subcommand: exit %d", got)
	}
}
