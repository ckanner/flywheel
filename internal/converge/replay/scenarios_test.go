package replay

import (
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/converge"
)

// Each constructed sequence is judged where the plan says it should be
// (plan.md 15 hypothesis 3, comparison.md part four).
func TestConstructedScenarios(t *testing.T) {
	want := map[string][]string{
		"1":   {"continue", "escalate:no-close", "ask-user:no-close"},
		"2":   {"continue", "continue", "escalate:recurrence", "ask-user:recurrence"},
		"3":   {"continue", "continue", "continue", "escalate:churn", "ask-user:churn"},
		"3'":  {"continue", "continue", "continue", "continue", "continue"},
		"3''": {"continue", "continue", "continue", "escalate:churn", "ask-user:churn"},
		"4a":  {"continue", "continue", "continue", "continue", "continue", "continue", "pass"},
		"4b":  {"continue", "continue", "continue", "escalate:churn"},
		"4c":  {"continue", "continue", "continue", "pass"},
	}
	var rs []ScenarioResult
	for _, s := range Scenarios() {
		r := RunScenario(s)
		rs = append(rs, r)
		key := strings.Fields(s.Name)[0]
		var got []string
		for _, st := range r.Steps {
			x := st.Decision.Action
			if st.Decision.Pattern != "" {
				x += ":" + st.Decision.Pattern
			}
			got = append(got, x)
		}
		if strings.Join(got, " ") != strings.Join(want[key], " ") || len(r.Mismatch) != 0 {
			t.Errorf("%s: %v %v", s.Name, got, r.Mismatch)
		}
		if key == "4a" {
			for i, st := range r.Steps {
				if st.Decision.OverExpected != (i >= 3) {
					t.Errorf("4a round %d flag %v", i+1, st.Decision.OverExpected)
				}
			}
		}
		if key == "3''" {
			// Round 3 admits E on changed lines and E2 by its repro on untouched ones.
			r3 := r.Steps[2].Round
			if strings.Join(r3.NewAdmitted, ",") != "E,E2" || strings.Join(r3.NewOnChanged, ",") != "E" {
				t.Errorf("3'' round 3: %+v", r3)
			}
		}
		if key == "4c" {
			if len(r.Downgrade[1]) != 6 || len(r.Downgrade[2]) != 4 || r.Downgrade[1][0].Reason != converge.ReasonNoRepro {
				t.Errorf("4c downgrades: %+v", r.Downgrade)
			}
		}
	}
	var sb strings.Builder
	RenderScenarios(&sb, rs)
	if !strings.Contains(sb.String(), "### 4c") || !strings.Contains(sb.String(), "N1:no-repro") || strings.Contains(sb.String(), "不一致") {
		t.Errorf("render:\n%s", sb.String())
	}
}

func TestScenarioMismatchAndReturn(t *testing.T) {
	sc := Scenario{Name: "x", Steps: []step{
		{fresh: []fresh{{id: "A"}, {id: "B"}}, note: "two"},
		{closes: []string{"A"}, note: "B unreported: the receipt goes back"},
		{closes: []string{"A", "B"}, note: "A is not open any more, B closes"},
	}, Expected: []string{"pass"}}
	r := RunScenario(sc)
	if len(r.Mismatch) != 2 || !strings.Contains(r.Mismatch[0], "continue, expected pass") || !strings.Contains(r.Mismatch[1], "returned") {
		t.Errorf("mismatch: %v", r.Mismatch)
	}
	var sb strings.Builder
	RenderScenarios(&sb, []ScenarioResult{r})
	if !strings.Contains(sb.String(), "**不一致**") {
		t.Error("render shows the mismatch")
	}
	if _, err := (scenarioRepo{}).ReadFile("x"); err == nil {
		t.Error("scenarioRepo miss")
	}
}
