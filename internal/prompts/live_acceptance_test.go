package prompts

import (
	"testing"

	"github.com/ckanner/flywheel/internal/contract"
	"github.com/ckanner/flywheel/internal/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildAndParseLiveAcceptancePromptAndReport(t *testing.T) {
	spec := &contract.Spec{
		Title: "Tetris",
		Goal:  "Playable Tetris with persistent Ghost toggle",
		Milestones: []contract.Milestone{
			{ID: "M-01", Title: "Core"},
			{ID: "M-02", Title: "Polish"},
		},
		Requirements: []contract.Requirement{
			{ID: "R-01", Title: "Ghost toggle", Milestone: "M-01"},
			{ID: "R-02", Title: "Responsive layout", Milestone: "M-02"},
		},
	}
	emptyPrompt := BuildLiveAcceptancePrompt(LiveAcceptanceArgs{
		Spec:        spec,
		Scope:       "M-01",
		AppURL:      "http://127.0.0.1:4123/",
		ArtifactDir: "docs/t/reports/live-acceptance/M-01-r1",
		Viewports:   []string{"1280x800", "840x848"},
	})
	assert.Contains(t, emptyPrompt, "ZERO CODE MUTATION")
	assert.Contains(t, emptyPrompt, "NEVER pass `visible`")
	assert.Contains(t, emptyPrompt, "canvas.getContext")
	assert.Contains(t, emptyPrompt, "GUI resource has unconfirmed cleanup")
	assert.Contains(t, emptyPrompt, "http://127.0.0.1:4123/")
	assert.Contains(t, emptyPrompt, "[]")

	richPrompt := BuildLiveAcceptancePrompt(LiveAcceptanceArgs{
		Spec:        spec,
		Scope:       "FINAL",
		AppURL:      "http://127.0.0.1:4123/",
		ArtifactDir: "docs/t/reports/live-acceptance/FINAL-r2",
		Viewports:   []string{"1280x800", "375x667"},
		Journeys:    []contract.LiveJourney{{ID: "J-01", Requirements: []string{"R-01"}, Goal: "Toggle ghost and reload"}},
		PriorFindings: []RemediationFinding{
			{ID: "L4-01", Severity: "major", Target: "840x848", Evidence: "clipped", Fix: "wrap"},
		},
	})
	assert.Contains(t, richPrompt, "Prior open findings")
	assert.Contains(t, richPrompt, "J-01")

	_, err := ParseLiveAcceptanceReport("   ")
	require.ErrorContains(t, err, "empty")
	_, err = ParseLiveAcceptanceReport("no json here")
	require.ErrorContains(t, err, "no live acceptance JSON")
	_, err = ParseLiveAcceptanceReport(`{"pass":true,"summary":""}`)
	require.Error(t, err)

	rep, err := ParseLiveAcceptanceReport("Captured 2 viewports.\n```json\n{\"pass\":false,\"summary\":\"clipping at 840px\",\"journeys\":[{\"id\":\"J-01\",\"pass\":false,\"evidence\":[\"clipped\"]}],\"screenshots\":[{\"path\":\"docs/t/reports/live-acceptance/FINAL-r2/shot.png\",\"viewport\":\"840x848\"}],\"findings\":[{\"id\":\"L4-01\",\"severity\":\"major\",\"evidence\":\"clipped\"}]}\n```")
	require.NoError(t, err)
	require.False(t, rep.Pass)
	require.Equal(t, "clipping at 840px", rep.Summary)
	require.Len(t, rep.Journeys, 1)
	require.Len(t, rep.Screenshots, 1)
	require.Len(t, rep.Findings, 1)

	// Verify SystemFinal + LiveAcceptance + PriorFindings + SystemJourneys in BuildJudgePrompt
	st := &state.State{Packets: map[string]*state.PacketState{
		"M01-T01": {Evidence: state.Evidence{L1: map[string]any{"pass": true}, Review: map[string]any{"verdict": "pass"}}},
	}}
	pkts := []*contract.Packet{{PacketID: "M01-T01", Requirements: []string{"R-01"}}}
	jp := BuildJudgePrompt(spec, contract.Milestone{ID: "FINAL", Title: "System Final"}, pkts, st, map[string]any{"L3": map[string]any{"pass": true}}, JudgeOptions{
		SystemFinal:    true,
		LiveAcceptance: map[string]any{"pass": true, "visual-delivery": "attached"},
		PriorFindings:  []RemediationFinding{{ID: "F-01", Severity: "blocker", Evidence: "missing R-02"}},
		SystemJourneys: []contract.LiveJourney{{ID: "SJ-01", Goal: "Full playthrough"}},
	})
	assert.Contains(t, jp, "SYSTEM FINAL ACCEPTANCE")
	assert.Contains(t, jp, "R-01 [M-01]")
	assert.Contains(t, jp, "R-02 [M-02]")
	assert.Contains(t, jp, "L4 Live Acceptance evidence")
	assert.Contains(t, jp, "Prior open remediation findings")
	assert.Contains(t, jp, "System end-to-end journeys")
}
