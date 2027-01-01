package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

func TestPaletteRetriesOnlyReplacedState(t *testing.T) {
	for _, tc := range []struct {
		file string
		err  error
		data string
		try  int
		want bool
	}{
		{"state.json", nil, `"one"`, 1, true},
		{"state.json", evidence.ErrReplaced, "", 2, true},
		{"state.json", fmt.Errorf("state.json %w", evidence.ErrReplaced), "", 3, true},
		{"state.json", evidence.ErrReplaced, "", 3, false},
		{"spec.json", evidence.ErrReplaced, "", 1, false},
		{"mailbox.json", evidence.ErrReplaced, "", 1, false},
		{"state.json", os.ErrNotExist, "", 1, false},
		{"state.json", os.ErrPermission, "", 1, false},
		{"state.json", errors.New(evidence.ErrReplaced.Error()), "", 1, false},
		{"state.json", nil, `{"unfinished":`, 1, false},
	} {
		calls := 0
		read := func(dir, file string, limit int64) ([]byte, error) {
			if dir != "dir" || file != tc.file || limit != task.JSONLimit {
				t.Fatalf("changed bounds for %s", tc.file)
			}
			calls++
			if tc.err == nil {
				return []byte(tc.data), nil
			}
			if calls < tc.try || !tc.want {
				return nil, tc.err
			}
			return []byte(`"new"`), nil
		}
		var got string
		err := readPaletteFile("dir", tc.file, &got, read)
		want := ""
		if tc.want {
			want = "new"
			if tc.err == nil {
				want = "one"
			}
		}
		if (err == nil) != tc.want || got != want || calls != tc.try || !tc.want && tc.err != nil && !errors.Is(err, tc.err) {
			t.Errorf("%+v: read %d times, result %q, error %v", tc, calls, got, err)
		}
	}
}

func TestPaletteUsesSameDecisionAndChangesKeys(t *testing.T) {
	s := &task.State{Gate: gate.New(0), Needs: true, Line: "待处理"}
	spec := task.Spec{Order: "accepted", Name: "work"}
	item := func(lost bool) *paletteItem { return paletteRow("task", "inst", "waiting", spec, s, lost) }
	s.Gate.Wait = &gate.Wait{Kind: "question", ID: 4}
	s.Question = task.Request{Question: "选哪项", Why: "取舍", Recommend: "a"}
	s.Question.Options = append(s.Question.Options, struct{ Key, Kind, Text, Effect string }{"a", "ok", "保留", "照常"})
	row := item(false)
	if row.Question != "选哪项" || row.Status != "取舍" || len(row.Actions) != 3 {
		t.Fatal(row)
	}
	a := row.Actions[0]
	if a.Badge != "推荐" || a.Note != "照常" || !slices.Equal(a.args, []string{"answer", "4", "a"}) || row.Actions[1].Prompt == "" {
		t.Fatal(a)
	}
	if a.Key == item(true).Actions[0].Key {
		t.Fatal("lost panel key changed meaning")
	}
	s.Gate.Wait.ID++
	if item(false).Version == row.Version || item(false).Actions[0].Key == a.Key {
		t.Fatal("stale question")
	}
	s.Plan = &task.PlanState{Phase: task.Chatting}
	if x := item(false); len(x.Actions) != 1 || x.Actions[0].args[0] != "find" {
		t.Fatal("stale choices during revision")
	}
	s.Gate.Done = true
	if item(false) != nil {
		t.Fatal("finished task")
	}
}
func TestPaletteLocalPathsOnly(t *testing.T) {
	if v, e := projectPath("file:///tmp/my%20folder"); e != nil || v != "/tmp/my folder" {
		t.Fatal(v, e)
	}
	for _, s := range []string{"file://other.example/var", "file://u@localhost/x", "../dir", "file:/x#f"} {
		if _, e := projectPath(s); e == nil {
			t.Fatal(s)
		}
	}
}

func TestScopeChangingAnswerWaitsForNewApproval(t *testing.T) {
	old := task.Config
	defer func() { task.Config = old }()
	task.Config = task.Spec{Order: "old", Segments: 1}
	j := runner{State: task.New()}
	s := j.State
	g := s.Gate
	s.Question.Question = "增加一种输出吗"
	s.Question.Options = append(s.Question.Options, struct{ Key, Kind, Text, Effect string }{"more", "contract", "增加", "扩大范围"})
	g.Wait = &gate.Wait{ID: 3, Kind: "question"}
	m := task.Message{Op: "answer", Args: []string{"3", "more"}}
	if j.control(&facts{}, m, gate.Seen{}) {
		t.Fatal("accepted answer without amendment")
	}
	b := task.Config.Build()
	b.Brief, b.Plan = "revised", &task.Client{Door: "claude"}
	f := facts{Build: &b, Plan: &task.PlanState{Phase: task.Chatting}}
	if !j.control(&f, m, gate.Seen{}) || !s.Planning() || g.Contract != 1 || task.Config.Order != "old" || len(s.Texts) > 0 {
		t.Fatal("changed approved scope on answer")
	}
	if j.control(&f, m, gate.Seen{}) {
		t.Fatal("reused question")
	}
	g.Open = []string{"keep", "gone"}
	g.Todo = []gate.Item{{Kind: "fix", ID: "gone"}, {Kind: "rework", ID: "keep"}}
	j.Plan.Phase = task.PlanInstalling
	b.Order = "new"
	j.planEvent(facts{Build: &b, Plan: &task.PlanState{Phase: task.PlanApproved, Change: "新范围", Removed: []string{"gone"}}})
	if g.Contract != 2 || g.Wait != nil || task.Config.Order != "new" || s.Planning() || len(g.Todo) != 2 || !slices.Equal(g.Open, []string{"keep"}) {
		t.Fatal(g, s.Plan)
	}
}

func TestPaletteDistinguishesClosedBlocksFromPause(t *testing.T) {
	s := &task.State{Gate: gate.New(0), Needs: true, Line: "等待恢复"}
	spec := task.Spec{Order: "order"}
	row := func(scope string) *paletteItem { return paletteRow("T", "instance", scope, spec, s, false) }
	for _, scope := range []string{"waiting", "pause"} {
		s.Held = []string{"user"}
		paused := row(scope)
		if paused.missing || !slices.Equal(paused.Actions[0].args, []string{"resume"}) {
			t.Fatal(paused)
		}
		s.Held = []string{"dev", "user", "run"}
		lost := row(scope)
		if !lost.missing || lost.Version == paused.Version || len(lost.Actions) != 1 || !slices.Equal(lost.Actions[0].args, []string{"find"}) {
			t.Fatal(lost)
		}
		s.Held = []string{"dev", "plan"}
		reopen := row(scope)
		if reopen.missing || len(reopen.Actions) != 3 {
			t.Fatal(reopen)
		}
		for i, role := range s.Held {
			a := reopen.Actions[i]
			if a.Confirm == "" || !slices.Equal(a.args, []string{"reopen", role}) {
				t.Fatal(a)
			}
		}
		if !slices.Equal(reopen.Actions[2].args, []string{"find"}) {
			t.Fatal(reopen)
		}
	}
}

func TestPaletteBudgetRenewal(t *testing.T) {
	spec := task.Spec{Order: "order", Limits: &task.Limits{Calls: 5, Work: 71}}
	s := &task.State{Gate: gate.New(0), Needs: true, Held: []string{"provider", "user"}}
	s.Gate.Paused = true
	b := &task.Blocked{Failure: task.Failure{Door: "飞轮", Kind: task.Budget, Detail: "调用次数 5"}, Stage: "budget", Count: 1, Start: task.Runtime{Boot: "a", ActiveMS: 42}}
	s.Service = b
	row := func(scope string) *paletteItem { return paletteRow("T", "instance", scope, spec, s, false) }
	for _, scope := range []string{"quota", "pause", "waiting"} {
		r := row(scope)
		if r.Question != providerText(b) || len(r.Actions) != 1 {
			t.Fatal(scope, r)
		}
		a := r.Actions[0]
		if a.Title != "再给同样额度" || !strings.Contains(a.Confirm, "工作时间 71 秒") || !strings.Contains(a.Confirm, "调用次数 5 次") || !slices.Equal(a.args, []string{"resume"}) {
			t.Fatal(scope, a)
		}
		b.Start.ActiveMS++
		if r.Version == row(scope).Version {
			t.Fatal("stale renewal", scope)
		}
	}
	s.Held = append(s.Held, "dev")
	if a := row("waiting").Actions[0]; !slices.Equal(a.args, []string{"reopen", "dev"}) {
		t.Fatal(a)
	}
	s.Held = s.Held[:1]
	for _, kind := range []string{task.Auth, task.Quota} {
		b.Kind = kind
		if a := row("quota").Actions[0]; a.Title != "重新查询" || a.Confirm != "" {
			t.Fatal(a)
		}
	}
	s.Service = nil
	if a := row("pause").Actions[0]; a.Title != "继续" || a.Confirm == "" || strings.Contains(a.Confirm, "调用次数") {
		t.Fatal(a)
	}
}
