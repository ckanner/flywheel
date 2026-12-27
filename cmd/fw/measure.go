package main

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/gate"
)

// Retain only the numeric facts needed on replay. Raw measurements and the
// individual test results belong to the matching receipt, outside the event.
func readings(due []agreement.Criterion, project agreement.Project, before evidence.Before, checks evidence.Checks) ([]gate.Reading, error) {
	if len(checks.Items) == 0 && len(checks.Fails) == 1 && checks.Fails[0].ID == "scope" {
		// The preflight refused to run unapproved changes.
		return nil, nil
	}
	var out []gate.Reading
	for _, a := range due {
		if a.Kind != agreement.Check || a.Expect != agreement.Metric {
			continue
		}
		command, _ := project.Lookup(a.Text)
		t := command.Metric
		start := before.Observed[a.ID]
		m, ok := checks.Items[a.ID]
		if !ok || t == nil || !start.Complete(t.Samples) || m.OK && !m.Complete(t.Samples) {
			return nil, fmt.Errorf("%s 的测量次数、均值或波动与收据不符", a.ID)
		}
		has := func(id string) bool {
			return slices.ContainsFunc(checks.Fails, func(f evidence.Failure) bool { return f.ID == id })
		}
		if has(a.ID) != (!m.OK || !t.Meets(m.Mean)) {
			return nil, fmt.Errorf("%s 的判定与实测不符", a.ID)
		}
		if !m.OK {
			continue
		} // a broken command is an ordinary check failure
		if !reflect.DeepEqual(start.Grade, m.Grade) || (t.Suite != "") != (m.Grade != nil) || m.Grade != nil && m.Grade.ID != t.Suite {
			return nil, fmt.Errorf("%s 的题集与开工前不一致", a.ID)
		}
		for _, id := range m.Missed {
			if m.Grade == nil || !slices.Contains(m.Grade.Required, id) || !has(a.ID+"#"+id) {
				return nil, fmt.Errorf("%s 遗漏了红线 %s", a.ID, id)
			}
		}
		r := gate.Reading{ID: a.ID, Baseline: start.Mean, Score: m.Mean, Noise: start.Spread, Below: !t.Meets(m.Mean), Missed: m.Missed}
		if t.Relation == "<=" {
			r.Baseline, r.Score = -r.Baseline, -r.Score
		}
		out = append(out, r)
	}
	return out, nil
}

func checkIdentity(i issue, readings []gate.Reading) string {
	for _, r := range readings {
		if i.ID == r.ID && r.Below {
			return "metric"
		}
	}
	return i.Text
}
