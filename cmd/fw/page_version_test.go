package main

import (
	"encoding/json"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

func TestPageVersionSurvivesPublication(t *testing.T) {
	s := task.New()
	s.Gate.Wait = &gate.Wait{Kind: "deliver", ID: 10}
	check := func(stage string) string {
		t.Helper()
		var p published
		if err := json.Unmarshal(task.JSON(published{State: s}), &p); err != nil {
			t.Fatal(err)
		}
		live := pageVersion("T1", "order", s)
		if shown := pageVersion("T1", "order", p.State); live == "" || shown != live {
			t.Errorf("%s: published menu %s disagrees with judge %s", stage, shown, live)
		}
		return live
	}
	active := check("delivery")
	holdAt(s, "user", true, task.Moment{Boot: "b", Born: 1})
	paused := check("pause")
	holdAt(s, "user", false, task.Moment{})
	s.Gate.Resume()
	resumed := check("resume")
	holdAt(s, "user", true, task.Moment{Boot: "b", Born: 2})
	again := check("pause again")
	if active == paused || paused == resumed || again == resumed || paused == again {
		t.Fatal("a stale choice can apply to a different hold")
	}
	s.Reports = map[string]task.Certificate{}
	s.HookAsked = []string{}
	s.Unread = []string{}
	if check("empty optional fields") != again {
		t.Error("empty fields changed page version")
	}
	s.HookAsked = []string{"unconfirmed"}
	hook := check("hook")
	s.Unread = []string{"question.json"}
	unread := check("unread")
	s.Reports["new"] = task.Certificate{}
	report := check("report")
	if hook == again || unread == hook || report == unread {
		t.Fatal("ignored new warning, question or report")
	}
}
