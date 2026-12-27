package flow

import (
	"errors"
	"fmt"
	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/task"
	"os"
)

func ImportSet(home string, data []byte) (evidence.Grade, error) {
	var zero evidence.Grade
	set, e := evidence.ParseSet(data)
	if e != nil {
		return zero, e
	}
	if e = os.MkdirAll(home, 0700); e != nil {
		return zero, e
	}
	dir, e := evidence.SampleDir(home, true)
	if e != nil {
		return zero, e
	}
	g := set.Grade()
	if e = writeOnce(dir, g.ID+".json", task.JSON(set)); e != nil {
		return zero, e
	}
	return g, nil
}

type measureNote struct {
	Goal         agreement.Target
	Mean, Spread float64
	Public       []evidence.Sample `json:",omitempty"`
	Required     []string          `json:",omitempty"`
	Total        int               `json:",omitempty"`
}

func (o Order) numbers(home string, page agreement.Page) (map[string]measureNote, error) {
	notes := map[string]measureNote{}
	for _, a := range page.Criteria {
		if a.Kind != agreement.Check || a.Expect != agreement.Metric {
			continue
		}
		c, _ := o.Project.Lookup(a.Text)
		t, m := c.Metric, o.Before.Observed[a.ID]
		if t == nil || !m.Complete(t.Samples) || (t.Suite != "") != (m.Grade != nil) {
			return nil, fmt.Errorf("%s 没有可比的开工前测量", a.ID)
		}
		note := measureNote{Goal: *t, Mean: m.Mean, Spread: m.Spread}
		if g := m.Grade; g != nil {
			if g.ID != t.Suite || g.Count < 2 || len(g.Visible) == 0 || len(g.Visible) >= g.Count || t.Threshold > float64(g.Count) {
				return nil, errors.New("题集与开工前结果不符")
			}
			if home != "" {
				set, e := evidence.LoadSet(home, g.ID)
				if e != nil {
					return nil, e
				}
				if digest(set.Grade()) != digest(*g) {
					return nil, errors.New("题集与批准范围不符")
				}
				note.Public = set.Public().Cases
			}
			note.Required, note.Total = g.Required, g.Count
		}
		notes[a.ID] = note
	}
	return notes, nil
}

func (o Order) attachNumbers(home, parent string) error {
	if o.Map != nil {
		return nil
	}
	if !hasMetric(o.Project) {
		return nil
	}
	p, e := agreement.Parse(o.Raw)
	if e != nil {
		return e
	}
	notes, e := o.numbers(home, p)
	if e != nil || len(notes) == 0 {
		return e
	}
	return writeOnce(parent, "metrics-"+task.Num(o.Version)+".json", task.JSON(notes))
}

func hasMetric(p agreement.Project) bool {
	for _, c := range p.Check {
		if c.Metric != nil {
			return true
		}
	}
	return false
}
