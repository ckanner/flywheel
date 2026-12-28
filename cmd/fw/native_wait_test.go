package main

import (
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

func TestGeminiRestartWaitsForDeliverableLetter(t *testing.T) {
	s := task.New()
	g := s.Gate
	waits := func() bool { return deferGeminiStart(s, "agy", "dev", false) }
	if !waits() || deferGeminiStart(s, "agy", "dev", true) || deferGeminiStart(s, "agy", "plan", false) || deferGeminiStart(s, "codex", "dev", false) || deferGeminiStart(s, "claude", "dev", false) {
		t.Fatal("wrong restart scope")
	}
	g.Letter = &gate.Letter{State: "knocked", Launch: g.Launch - 1}
	if !waits() {
		t.Fatal("letter for another launch")
	}
	g.Letter.Launch = g.Launch
	if waits() {
		t.Fatal("missed the prompt at launch")
	}
	g.Letter.State = "received"
	if !waits() {
		t.Fatal("cannot wake from an old letter")
	}
}
func TestLiveClientWithoutHookOffersSafeRecovery(t *testing.T) {
	s := task.New()
	w := &gate.Wait{Kind: "stuck", Arg: "nodoor", ID: 37}
	s.Gate.Wait = w
	view := func() livePage {
		return describePage(published{State: s}, task.Spec{Order: "order"}, flow.Order{Target: "main"}, agreement.Page{Title: "检查"}, "T1", "task-1")
	}
	p := view()
	if p.Page.Detail != noDoorHelp || len(p.Page.Choices) < 2 {
		t.Fatal(p.Page.Detail)
	}
	w.Arg = "noprogress"
	if view().Page.Detail == noDoorHelp {
		t.Fatal("displayed hook steps for a different decision")
	}
}
