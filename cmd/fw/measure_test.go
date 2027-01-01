package main

import (
	"encoding/json"
	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
	"reflect"
	"testing"
)

func TestProgressReadsSignedMeasurements(t *testing.T) {
	due := []agreement.Criterion{{Kind: agreement.Review}, {ID: "A1", Kind: agreement.Check, Expect: agreement.Metric, Text: "timer"}}
	p := agreement.Project{Check: map[string]agreement.Command{"timer": {Run: "timer", Metric: &agreement.Target{Samples: 2, Threshold: 2, Relation: "<="}}}}
	m := evidence.Measurement{OK: true, Mean: 9, Spread: 2, Samples: []float64{8, 10}}
	b := evidence.Before{Observed: map[string]evidence.Measurement{"A1": m}}
	m.Samples, m.Mean, m.Spread = []float64{8, 7}, 7.5, 1
	c := evidence.Checks{Items: map[string]evidence.Measurement{"A1": m}, Fails: []evidence.Failure{{ID: "A1", Text: "均值 7.5"}}}
	measurements, e := readings(due, p, b, c)
	if e != nil || !reflect.DeepEqual(measurements, []gate.Reading{{ID: "A1", Baseline: -9, Noise: 2, Score: -7.5, Below: true}}) {
		t.Fatal(e, measurements)
	}
	d := facts{Measurements: measurements, Result: &result{Fails: []issue{{ID: "A1", Text: "均值 7.5"}, {ID: "A2", Text: "no such symbol a"}}}}
	var replay facts
	if e = json.Unmarshal(task.JSON(d), &replay); e != nil {
		t.Fatal(e)
	}
	for _, f := range []facts{d, replay} {
		j := runner{State: task.New()}
		j.Stage = "check"
		j.Gate.Check = &gate.Check{N: 4}
		j.finish(f.Result, f.Measurements, gate.Seen{}, task.Moment{})
		if j.Texts["check A1"] != "均值 7.5" || !reflect.DeepEqual(j.Gate.Last.Fails, []string{"A1\x00metric", "A2\x00no such symbol a"}) || !reflect.DeepEqual(j.Gate.Readings, measurements) {
			t.Fatal(j.Gate.Last, j.Texts)
		}
	}
	m.Mean = 1
	c.Items["A1"] = m
	if _, e = readings(due, p, b, c); e == nil {
		t.Fatal("forged mean")
	}
	m.Mean = 7.5
	c.Items["A1"] = m
	c.Fails = nil
	if _, e = readings(due, p, b, c); e == nil {
		t.Fatal("false pass")
	}
	m.Missed = []string{"C1"}
	c.Fails = []evidence.Failure{{ID: "A1"}}
	c.Items["A1"] = m
	if _, e = readings(due, p, b, c); e == nil {
		t.Fatal("hidden red line")
	}
	p.Check["timer"].Metric.Suite = agreement.Digest("suite")
	p.Check["timer"].Metric.Relation = ">="
	p.Check["timer"].Metric.Threshold = 10
	m.Grade = &evidence.Grade{ID: p.Check["timer"].Metric.Suite, Count: 10, Required: []string{"C1"}, Visible: []string{"C2"}}
	base := b.Observed["A1"]
	base.Grade = m.Grade
	b.Observed["A1"] = base
	c.Items["A1"] = m
	if _, e = readings(due, p, b, c); e == nil {
		t.Fatal("red line omitted")
	}
	c.Fails = append(c.Fails, evidence.Failure{ID: "A1#C1"})
	if _, e = readings(due, p, b, c); e != nil {
		t.Fatal(e)
	}
	c.Items["A1"] = evidence.Measurement{Exit: 1}
	if got, e := readings(due, p, b, c); e != nil || got != nil {
		t.Fatal("failed command", got, e)
	}
}
