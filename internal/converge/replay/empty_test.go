package replay

import (
	"io"
	"testing"
)

// The replay entry points take empty or missing input without crashing:
// missing data is an error, an empty set an empty report.
func TestReplayTakesEmptyInput(t *testing.T) {
	if _, err := LoadTask("", "", ""); err == nil {
		t.Error("LoadTask of nothing")
	}
	if _, err := LoadFreetext(""); err == nil {
		t.Error("LoadFreetext of nothing")
	}
	h, err := ReplayHistory(nil, Freetext{})
	if err != nil || h == nil {
		t.Errorf("ReplayHistory of nothing: %v", err)
	}
	h2, err := ReplayH2(nil, Freetext{})
	if err != nil || h2 == nil {
		t.Errorf("ReplayH2 of nothing: %v", err)
	}
	if ps, err := ReplayTrials(TrialConfig{}); err != nil || len(ps) != 0 {
		t.Errorf("ReplayTrials of no run: %v %v", ps, err)
	}
	if _, err := ReplayTrials(TrialConfig{RunDirs: []string{""}}); err == nil {
		t.Error("ReplayTrials of a missing run")
	}
	r := RunScenario(Scenario{})
	if len(r.Steps) != 0 || len(r.Mismatch) != 0 {
		t.Errorf("empty scenario: %+v", r)
	}
	var pr PacketReplay
	_, _, _ = pr.Count("x"), pr.PassLabel(), pr.OverExpected()
	RenderHistory(io.Discard, h)
	RenderH2(io.Discard, h2)
	RenderScenarios(io.Discard, nil)
	RenderTrials(io.Discard, nil)
	if Main(nil, io.Discard, io.Discard) != 1 {
		t.Error("Main without a subcommand")
	}
}
