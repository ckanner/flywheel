package flow

import (
	"slices"
	"testing"

	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func TestProviderRotation(t *testing.T) {
	cfg := seat.Config{}
	w, r, _ := cfg.Pair("默认", "claude")
	for _, role := range []string{"dev", "plan"} {
		c := task.Spec{Dev: w, Plan: w, Brief: "brief", Order: "order"}
		b, e := Rotate(c, cfg, task.Blocked{Stage: role, Failure: task.Failure{Door: "claude"}}, w, r, "默认")
		if e != nil {
			t.Fatal(e)
		}
		c.Activate(&b)
		team := c.Team.Code
		stage := "review"
		if role == "plan" {
			team = c.Team.Plan
			stage = "draft"
		}
		if !c.Independent() || team.Writer.Door != "codex" || team.Reviewer.Door != "agy" || !slices.Equal(team.Authors, []string{"claude", "codex"}) {
			t.Fatal(b)
		}
		if _, e = Rotate(c, cfg, task.Blocked{Stage: stage, Failure: task.Failure{Door: "agy"}}, w, r, "默认"); e == nil {
			t.Fatal("allowed the author to approve the work")
		}
		next, e := Rotate(c, cfg, task.Blocked{Stage: role, Failure: task.Failure{Door: "codex"}}, w, r, "默认")
		if e != nil {
			t.Fatal(e)
		}
		c.Activate(&next)
		if !c.Independent() || c.Writer().Door != "claude" || c.Planner().Door != "claude" || team.Writer.Door != "codex" {
			t.Fatal(c.Build())
		}
		team.Reviewer = w
		c.Activate(&b)
		if c.Independent() {
			t.Fatal("accepted first writer as reviewer")
		}
	}
}
