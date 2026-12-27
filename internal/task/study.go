package task

// Study is the immutable authority for a read-only investigation. Source is
// a digest of incoming material, never a command or a writable checkout.
type Study struct {
	Fault        bool
	Investigator Client
	Source       string `json:",omitempty"`
}

type ReportLink struct {
	Task, Instance, Paper, Commit string
	Version                       int
	Preliminary, Possible         bool
	Issue                         string `json:",omitempty"`
}

const (
	Collect     = "collect"
	Explore     = "explore"
	Recheck     = "recheck"
	Unreviewed  = "unreviewed"
	Interrupted = "interrupted"
	Settled     = "settled"
)

type Investigation struct {
	Phase, Snapshot, Paper, Judgment string
	Investigator, Reader             string
	Feedback                         string
	Generation, Calls, Missed        int
	Strong                           bool
	Pending                          []string `json:",omitempty"`
	Seen                             []string `json:",omitempty"`
	History                          []string `json:",omitempty"`
}

func (i *Investigation) Active() bool {
	return i != nil && (i.Phase == Collect || i.Phase == Explore || i.Phase == Recheck)
}
func (i *Investigation) Offered() bool {
	return i != nil && i.Paper != "" && (i.Phase == Recheck || i.Phase == Unreviewed || i.Phase == Settled)
}
func (i *Investigation) Stage() string {
	if i == nil || i.Phase == Collect || len(i.Pending) > 0 {
		return "facts"
	}
	if i.Phase == Recheck {
		return "report-review"
	}
	return "report"
}
func (s *State) FinishedStudy() bool {
	return s.Study != nil && s.Study.Phase == Settled && len(s.Study.Pending) == 0
}
