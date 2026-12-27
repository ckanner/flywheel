package task

import (
	"path/filepath"

	"github.com/ckanner/flywheel/internal/atlas"
)

const (
	Chatting       = "chat"
	PlanReview     = "review"
	PlanWaiting    = "approve"
	PlanInstalling = "install"
	PlanHeld       = "hold"
	PlanApproved   = "approved"
	PlanManaging   = "map"
)

// PlanState never holds an executable, a mutable path, or the contents of a
// review. Those are loaded from the immutable brief and signed-off report.
type PlanState struct {
	SplitFrom                                                           string       `json:",omitempty"`
	Board                                                               *atlas.Board `json:",omitempty"`
	Signed                                                              string       `json:",omitempty"`
	Change                                                              string       `json:",omitempty"`
	Removed                                                             []string     `json:",omitempty"`
	Phase, Version, Report, Revision, ChoiceID, Problem, Feedback, Turn string
	Round, Calls                                                        int
	Response, Sent, Automatic                                           bool
	Level                                                               string
	Choices                                                             map[string]string `json:",omitempty"`
}
type Build struct {
	Team        *Team   `json:",omitempty"`
	Brief       string  `json:",omitempty"`
	Plan        *Client `json:",omitempty"`
	Order, Name string
	Segments    int
	Dev         Client
}

func (s *State) Planning() bool { return s.Plan != nil && s.Plan.Phase != PlanApproved }
func (c Spec) Version() string {
	if c.Inquiry != nil {
		return c.Inquiry.Digest()
	}
	if c.Order != "" {
		return c.Order
	}
	return c.Brief
}
func (c Spec) PlanTree() string {
	if c.Brief != "" {
		return filepath.Join(filepath.Dir(c.Tree), "plan")
	}
	return c.Tree
}
func (c *Spec) Activate(b *Build) {
	if b != nil {
		if b.Brief != "" && b.Plan != nil {
			c.Brief, c.Plan = b.Brief, *b.Plan
		}
		c.Team = b.Team
		c.Order, c.Name, c.Dev, c.Segments = b.Order, b.Name, b.Dev, b.Segments
	}
}
func (c Spec) Build() Build {
	v := Build{Team: c.Team, Order: c.Order, Name: c.Name, Segments: c.Segments, Dev: c.Dev}
	if c.Brief != "" {
		v.Brief = c.Brief
		v.Plan = &c.Plan
	}
	return v
}
