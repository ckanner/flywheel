package main

import (
	"os"
	"os/exec"
	"strconv"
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
	if out := runOuterSeed(t, bin, 19693); !strings.Contains(out, "单独问了 1 回") {
		t.Fatalf("late page mismatch\n%s", out)
	}
}

// A broken request can prevent a replacement client from starting. The
// restart cases cover both persistent requests and a withdrawn temporary file.
func TestOuterClientLossAndDeliveryRestart(t *testing.T) {
	bin := outerBuild(t, fuzzReady())
	for _, seed := range []int{53, 802, 1326, 1717, 1833, 1897, 1983} {
		t.Run(strconv.Itoa(seed), func(t *testing.T) { runOuterSeed(t, bin, seed) })
	}
}

func runOuterSeed(t *testing.T, bin string, seed int) string {
	t.Helper()
	start := strconv.Itoa(seed)
	cmd := exec.Command(bin, "-test.run=^TestOuterPart$", "-test.v", "-test.timeout=2m")
	cmd.Env = append(os.Environ(), "FW_OUTER_PART="+start+" 1")
	out, e := cmd.CombinedOutput()
	if e != nil || !strings.Contains(string(out), "--- PASS: TestOuterPart ") || !strings.Contains(string(out), "种子 "+start+" 起 1 串") {
		t.Fatalf("seed %d: %v\n%s", seed, e, out)
	}
	return string(out)
}
