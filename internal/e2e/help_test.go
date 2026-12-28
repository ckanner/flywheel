package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommandHelpWithoutSetup(t *testing.T) {
	if built.err != nil {
		t.Fatal(built.err)
	}
	dir := t.TempDir()
	run := func(args ...string) (string, error) {
		c := exec.Command(built.fw, args...)
		c.Dir = dir
		c.Env = []string{"HOME=" + dir, "FW_HOME=" + filepath.Join(dir, "new"), "PATH=" + dir}
		out, err := c.CombinedOutput()
		return string(out), err
	}
	first, err := run("--help")
	if err != nil || !strings.Contains(first, "fw start") || !strings.Contains(first, "fw doctor") || !strings.Contains(first, "REX_SERVER") {
		t.Fatalf("help: %s %v", first, err)
	}
	for _, arg := range []string{"help", "-h"} {
		if out, err := run(arg); err != nil || first != out {
			t.Errorf("help %q: %s %v", arg, out, err)
		}
	}
	if out, err := run(); err == nil || !strings.Contains(out, "fw --help") {
		t.Errorf("no command: %s %v", out, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) > 0 {
		t.Errorf("changed home: %v %v", files, err)
	}
}
