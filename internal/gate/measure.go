package gate

import "slices"

// Reading uses the same scale as the check. Lower-is-better readings and
// baselines are both negated before entering the gate. Missed contains
// stable case IDs, never examples or expected answers.
type Reading struct {
	ID                     string
	Baseline, Score, Noise float64
	Below                  bool
	Missed                 []string `json:",omitempty"`
}

type Meter struct {
	Anchor       float64
	Active, Seen []string
}

// Only a result adopted for the current check may affect progress. A
// late result is harmless even if the same tree has been checked again.
func (s *State) Measured(n int, fails []string, readings []Reading) {
	if s.Check == nil || s.Check.N != n {
		return
	}
	s.CheckDone(n, "checks", fails, nil)
	s.Readings = slices.Clone(readings)
}

func (s *State) measure(prior []string) (better, back bool) {
	if len(s.Readings) > 0 && s.Meters == nil {
		s.Meters = map[string]Meter{}
	}
	for _, r := range s.Readings {
		m, ok := s.Meters[r.ID]
		if !ok {
			m.Anchor = r.Baseline
		}
		for _, id := range r.Missed {
			if slices.Contains(m.Seen, id) && !slices.Contains(m.Active, id) {
				back = true
			}
		}
		if r.Score > m.Anchor+r.Noise {
			m.Anchor = r.Score
			if r.Below && slices.Contains(prior, r.ID+"\x00metric") {
				better = true
			}
		}
		m.Active = slices.Clone(r.Missed)
		m.Seen = union(m.Seen, r.Missed)
		s.Meters[r.ID] = m
	}
	return better, back
}

func (s *State) cleared() {
	for id, m := range s.Meters {
		m.Active = nil
		s.Meters[id] = m
	}
}
