package task

import "slices"

// Keep assignment changes separate from the immutable work agreement.
// Conservatively count every assigned author, even if a crash hid a write.
type Pair struct {
	Authors          []string
	Writer, Reviewer Client
}
type Team struct {
	Code *Pair `json:",omitempty"`
	Plan *Pair `json:",omitempty"`
}

func (c Spec) Writer() Client {
	if c.Team != nil && c.Team.Code != nil {
		return c.Team.Code.Writer
	}
	return c.Dev
}
func (c Spec) Planner() Client {
	if c.Team != nil && c.Team.Plan != nil {
		return c.Team.Plan.Writer
	}
	return c.Plan
}
func (c Spec) CodeReader(original Client) Client {
	if c.Team != nil && c.Team.Code != nil {
		return c.Team.Code.Reviewer
	}
	return original
}
func (c Spec) PlanReader(original Client) Client {
	if c.Team != nil && c.Team.Plan != nil {
		return c.Team.Plan.Reviewer
	}
	return original
}
func (p *Pair) Valid(original Client) bool {
	if p == nil {
		return true
	}
	if !slices.Contains(p.Authors, original.Door) || !slices.Contains(p.Authors, p.Writer.Door) || slices.Contains(p.Authors, p.Reviewer.Door) {
		return false
	}
	for _, v := range []Client{p.Writer, p.Reviewer} {
		if !slices.Contains([]string{"codex", "claude", "agy"}, v.Door) || !v.Native || len(v.Command) != 1 || v.Command[0] == "" || v.Model == "" {
			return false
		}
	}
	return true
}
func (c Spec) Independent() bool {
	return c.Team == nil || c.Team.Code.Valid(c.Dev) && c.Team.Plan.Valid(c.Plan)
}
