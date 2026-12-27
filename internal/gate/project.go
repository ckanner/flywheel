package gate

import "slices"

// MapView is rebuilt from the frozen project and current child receipts.
// See project_step in testdata/next_step.py. After a side effect callers
// must take another snapshot before choosing the next action.
type MapView struct {
	Revision, Applied, Audit string
	Paused, Planning         bool
	Parts                    []Piece
}
type Piece struct {
	ID, State                            string
	After                                []string
	Manual, Held, Changed, Due, Notified bool
}

func (m MapView) Step() (string, string) {
	if m.Revision == "" {
		return "map", ""
	}
	if m.Revision != m.Applied {
		return "adopt", ""
	}
	states := make(map[string]string, len(m.Parts))
	for _, p := range m.Parts {
		states[p.ID] = p.State
	}
	ready := func(p Piece, preview bool) bool {
		for _, k := range p.After {
			if states[k] != "done" && !(preview && states[k] == "candidate") {
				return false
			}
		}
		return true
	}
	for _, p := range m.Parts {
		if (p.State == "running" || p.State == "candidate") && !p.Held && (m.Paused || p.Changed || !ready(p, false)) {
			return "hold", p.ID
		}
	}
	if m.Paused {
		return "wait", ""
	}
	for _, p := range m.Parts {
		if p.Manual || p.Changed || !ready(p, false) {
			continue
		}
		switch p.State {
		case "approved":
			return "reserve", p.ID
		case "reserved":
			return "launch", p.ID
		case "running", "candidate":
			if p.Held {
				return "recheck", p.ID
			}
		}
	}
	for _, p := range m.Parts {
		if p.State == "observe" && p.Due && !p.Notified && !p.Manual {
			return "remind", p.ID
		}
	}
	if !m.Planning {
		for _, p := range m.Parts {
			if p.Manual || !ready(p, true) {
				continue
			}
			switch p.State {
			case "done", "observe", "cancelled", "stopped":
				continue
			}
			if p.Changed {
				if ready(p, false) {
					return "revise", p.ID
				}
				continue
			}
			if p.State == "empty" {
				return "plan", p.ID
			}
		}
	}
	all := len(m.Parts) > 0
	for _, p := range m.Parts {
		if p.State == "stopped" || p.State == "cancelled" {
			return "blocked", p.ID
		}
		all = all && p.State == "done"
	}
	if all {
		switch m.Audit {
		case "":
			return "audit", ""
		case "passed":
			return "finish", ""
		case "missing":
			return "repair", ""
		}
	}
	return "wait", ""
}

// Joint binds authorization to this exact hand-off. A missing comparison
// result after the first merge must require another human decision.
type Joint struct{ Candidate, Revision, Next, Agreement string }

func (j Joint) Valid(current Joint) bool {
	return j.Candidate != "" && j.Revision != "" && j.Next != "" && j.Agreement != "" && j == current
}
func (j Joint) Start(current Joint, healthy, changed *bool) bool {
	return j.Valid(current) && healthy != nil && *healthy && changed != nil && !*changed
}

// Resegment runs after ContractChanged. Existing fixes and answers remain
// due. A fresh launch gets the new first segment in the original worktree.
func (s *State) Resegment(n int) {
	if n < 2 {
		return
	}
	s.Segment = 1
	s.Launch++
	s.Todo = append([]Item{{"start", "1"}}, slices.DeleteFunc(s.Todo, func(i Item) bool { return i.Kind == "start" })...)
}
