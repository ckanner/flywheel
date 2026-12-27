package gate

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"testing"
)

func TestMeasureLockstep(t *testing.T) {
	b, e := exec.Command("python3", "-B", "testdata/measure_proof.py", "--emit").Output()
	if e != nil {
		t.Fatal(e)
	}
	steps := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	if len(steps) != 3013 {
		t.Fatal("incomplete measurement campaign", len(steps))
	}
	s := New(1)
	for i, line := range steps {
		var prior []string
		var reset string
		var better, back bool
		s.Readings = nil
		row := []any{&s.Readings, &prior, &reset, &better, &back}
		if e = json.Unmarshal(line, &row); e != nil || len(row) != 5 {
			t.Fatal(i, e)
		}
		switch reset {
		case "user":
			samples := s.Readings
			s.reset()
			s.Readings = samples
		case "checked":
			s.cleared()
		}
		a, b := s.measure(prior)
		if a != better || b != back {
			t.Fatalf("step %d: got %v/%v, want %v/%v", i, a, b, better, back)
		}
	}
}

func TestMeasurementAppliesOnceAndRelapseBeatsImprovement(t *testing.T) {
	s := New(1)
	s.Check = &Check{N: 2}
	first := []Reading{{ID: "A1", Baseline: 20, Score: 21, Noise: 2, Below: true, Missed: []string{"r"}}}
	fails := []string{"A1\x00metric", "A1#r\x00required"}
	s.Measured(2, fails, first)
	s.Measured(1, nil, nil)
	if s.Last == nil || s.noBetter(s.Last) || s.Meters["A1"].Anchor != 20 {
		t.Fatal(s)
	}
	s.Check = &Check{N: 3}
	s.Measured(3, fails[:1], []Reading{{ID: "A1", Score: 23, Noise: 2, Below: true}})
	if s.noBetter(s.Last) || s.Meters["A1"].Anchor != 23 {
		t.Fatal(s)
	}
	first[0].Score = 27
	s.Check = &Check{N: 4}
	s.Measured(4, fails, first)
	if !s.noBetter(s.Last) {
		t.Fatal("a recurring required failure escaped")
	}
	s.reset()
	if len(s.Meters)+len(s.Readings) != 0 {
		t.Fatal("intervention did not reset score tracking")
	}
}
