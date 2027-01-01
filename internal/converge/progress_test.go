package converge

import (
	"fmt"
	"testing"
)

func ids(prefix string, from, to int) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("%s%d", prefix, i))
	}
	return out
}

func TestEvaluateProgressPatterns(t *testing.T) {
	r1 := Round{N: 1, NewAdmitted: []string{"A", "B"}}
	cases := []struct {
		name      string
		rounds    []Round
		escalated bool
		window    int
		action    string
		pattern   string
	}{
		{"first round only continues", []Round{r1}, false, 3, ActionContinue, ""},
		{"nothing open passes", []Round{r1, {N: 2, OpenBefore: []string{"A", "B"}, Closed: []string{"A", "B"}}}, false, 3, ActionPass, ""},
		{"one closed continues", []Round{r1, {N: 2, OpenBefore: []string{"A", "B"}, Closed: []string{"A"}, StillOpen: []string{"B"}}}, false, 3, ActionContinue, ""},
		{"none closed escalates", []Round{r1, {N: 2, OpenBefore: []string{"A", "B"}, StillOpen: []string{"A", "B"}}}, false, 3, ActionEscalate, PatternNoClose},
		{"none closed after escalation asks", []Round{r1, {N: 2, OpenBefore: []string{"A", "B"}, StillOpen: []string{"A", "B"}}}, true, 3, ActionAskUser, PatternNoClose},
		{"withdrawn is not progress", []Round{r1, {N: 2, OpenBefore: []string{"A", "B"}, Withdrawn: []string{"A"}, StillOpen: []string{"B"}}}, false, 3, ActionEscalate, PatternNoClose},
		{"all withdrawn passes", []Round{r1, {N: 2, OpenBefore: []string{"A", "B"}, Withdrawn: []string{"A", "B"}}}, false, 3, ActionPass, ""},
		{"all withdrawn, new ones continue", []Round{r1, {N: 2, OpenBefore: []string{"A", "B"}, Withdrawn: []string{"A", "B"}, NewAdmitted: []string{"C"}}}, false, 3, ActionContinue, ""},
		{"new findings are not regress", []Round{r1, {N: 2, OpenBefore: []string{"A", "B"}, Closed: []string{"A"}, StillOpen: []string{"B"}, NewAdmitted: []string{"C", "D"}}}, false, 3, ActionContinue, ""},
		{"recurrence escalates", []Round{r1, {N: 2, OpenBefore: []string{"A", "B"}, Closed: []string{"A"}, StillOpen: []string{"B"}}, {N: 3, OpenBefore: []string{"B"}, Closed: []string{"B"}, Recurred: []string{"A"}}}, false, 3, ActionEscalate, PatternRecurrence},
	}
	for _, tc := range cases {
		d := EvaluateProgress(ProgressInput{Rounds: tc.rounds, Escalated: tc.escalated, ExpectedRounds: 3, ChurnWindow: tc.window})
		if d.Action != tc.action || d.Pattern != tc.pattern {
			t.Errorf("%s: %+v", tc.name, d)
		}
		if tc.pattern != "" && d.Reason == "" {
			t.Errorf("%s: no reason", tc.name)
		}
	}
}

// churnRounds: every round from 2 on closes one blocker and admits one new
// blocker; onChanged decides whether the new one is on just-changed code.
func churnRounds(n int, onChanged func(round int) bool) []Round {
	rs := []Round{{N: 1, NewAdmitted: []string{"F1", "F2", "F3"}}}
	for i := 2; i <= n; i++ {
		newID := fmt.Sprintf("F%d", i+2)
		r := Round{N: i, OpenBefore: []string{"x", "y", "z"}, Closed: []string{"x"}, StillOpen: []string{"y", "z"}, NewAdmitted: []string{newID}}
		if onChanged(i) {
			r.NewOnChanged = []string{newID}
		}
		rs = append(rs, r)
	}
	return rs
}

func TestChurnNeedsConsecutiveRoundsWithOneOnChanged(t *testing.T) {
	always := func(int) bool { return true }
	// Window 3: rounds 2, 3, 4 each add a blocker on changed code → churn at 4.
	for n, want := range map[int]string{2: ActionContinue, 3: ActionContinue, 4: ActionEscalate, 5: ActionEscalate} {
		d := EvaluateProgress(ProgressInput{Rounds: churnRounds(n, always), ChurnWindow: 3})
		if d.Action != want {
			t.Errorf("round %d: %+v", n, d)
		}
	}
	// A round whose new blocker is off the changed code resets the count.
	d := EvaluateProgress(ProgressInput{Rounds: churnRounds(5, func(r int) bool { return r != 3 }), ChurnWindow: 3})
	if d.Action != ActionContinue {
		t.Errorf("reset by an off-change round: %+v", d)
	}
	// A round with one new blocker on the changed code and another admitted
	// by a repro on untouched lines still counts: at least one is enough.
	rs := churnRounds(4, always)
	rs[3].NewAdmitted = append(rs[3].NewAdmitted, "R")
	if d := EvaluateProgress(ProgressInput{Rounds: rs, ChurnWindow: 3}); d.Action != ActionEscalate || d.Pattern != PatternChurn {
		t.Errorf("mixed round: %+v", d)
	}
	// A round whose new blockers are all off the changed code (repro, or a
	// criterion the architect just added) resets it.
	rs = churnRounds(4, always)
	rs[3].NewAdmitted, rs[3].NewOnChanged = []string{"R", "S"}, nil
	if d := EvaluateProgress(ProgressInput{Rounds: rs, ChurnWindow: 3}); d.Action != ActionContinue {
		t.Errorf("round without any on changed code: %+v", d)
	}
	// A round without new blockers resets it too.
	rs = churnRounds(4, always)
	rs[2].NewAdmitted, rs[2].NewOnChanged = nil, nil
	if d := EvaluateProgress(ProgressInput{Rounds: rs, ChurnWindow: 3}); d.Action != ActionContinue {
		t.Errorf("quiet round: %+v", d)
	}
	if d := EvaluateProgress(ProgressInput{Rounds: churnRounds(9, always), ChurnWindow: 0}); d.Action != ActionContinue {
		t.Errorf("window 0 disables churn: %+v", d)
	}
}

// 12, 10, 8 open blockers, only closing (comparison.md part four, plan.md 5.4):
// a lane that keeps closing never stops, however many rounds; only the
// statistics flag turns on after the expected rounds.
func TestTwelveTenEightKeepsGoingAndOnlyFlags(t *testing.T) {
	var rs []Round
	open := ids("F", 1, 12)
	rs = append(rs, Round{N: 1, NewAdmitted: open})
	for n := 2; len(open) > 0; n++ {
		r := Round{N: n, OpenBefore: open, Closed: open[:2], StillOpen: open[2:]}
		rs = append(rs, r)
		open = open[2:]
		d := EvaluateProgress(ProgressInput{Rounds: rs, ExpectedRounds: 3, ChurnWindow: 3})
		want := ActionContinue
		if len(open) == 0 {
			want = ActionPass
		}
		if d.Action != want || d.OverExpected != (n > 3) {
			t.Errorf("round %d: %+v", n, d)
		}
	}
	if len(rs) != 7 {
		t.Errorf("passes in round 7, got %d rounds", len(rs))
	}
}

// No round is not a crash: there is nothing to pass and no pattern, so the
// lane continues to its first review.
func TestEvaluateProgressWithoutRounds(t *testing.T) {
	for _, in := range []ProgressInput{{}, {Rounds: []Round{}, Escalated: true, ExpectedRounds: 1, ChurnWindow: 3}} {
		d := EvaluateProgress(in)
		if d.Action != ActionContinue || d.Pattern != "" || d.Reason != ReasonNoRound || d.OverExpected {
			t.Errorf("%+v: %+v", in, d)
		}
	}
}
