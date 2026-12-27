package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// A turn whose start hook comes late and only has a transcript end can
// raise an extra confirmation on the next delivery-page action.
func TestPageAfterLatePriorStart(t *testing.T) {
	sim := exec.Command("python3", "-B", "testdata/model.py", "19693", "1")
	if out, e := sim.CombinedOutput(); e != nil || !strings.Contains(string(out), "不一样的 0 串") || !strings.Contains(string(out), "当场答了继续的 1 次") {
		t.Fatalf("last-turn model %v %s", e, out)
	}
	bin := outerBuild(t, fuzzReady())
	cmd := exec.Command(bin, "-test.run=^TestOuterPart$", "-test.v", "-test.timeout=2m")
	cmd.Env = append(os.Environ(), "FW_OUTER_PART=19693 1")
	out, e := cmd.CombinedOutput()
	if e != nil || !strings.Contains(string(out), "--- PASS: TestOuterPart ") || !strings.Contains(string(out), "19693 起 1 串") || !strings.Contains(string(out), "单独问了 1 回") {
		t.Fatalf("late page mismatch %v\n%s", e, out)
	}
}
