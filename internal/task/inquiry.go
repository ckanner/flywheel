package task

import (
	"crypto/sha256"
	"fmt"
)

func (q Inquiry) Digest() string { return fmt.Sprintf("%x", sha256.Sum256(JSON(q))) }
func (s *State) Finished() bool {
	return s.FinishedStudy() || s.Report != nil || s.Plan != nil && (s.Plan.Phase == PlanApproved && s.Plan.Signed != "" || s.Plan.Board != nil && s.Plan.Board.Finished) || s.Gate != nil && s.Gate.Done
}

// Inquiry pins an immutable set of inputs. It does not provide a writable
// checkout, a code contract, or permission to publish anything.
type Inquiry struct {
	Study                                           *Study `json:",omitempty"`
	Kind, Request, Ref, Commit, Base, Scope, Author string
	Reviewer                                        Client
}

type Finding struct {
	Severity string `json:"severity"`
	Path     string `json:"path"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Quote    string `json:"quote"`
	Trigger  string `json:"trigger"`
	Impact   string `json:"impact"`
	Fix      string `json:"fix"`
}
type Graded struct {
	Finding
	Advisory string `json:",omitempty"`
}
type Citation struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	Quote string `json:"quote"`
}
type Report struct {
	Checked                                 []Citation `json:",omitempty"`
	Title, Summary, Limit, Commit, Reviewer string
	Rows                                    []Graded
	Skipped                                 []string `json:",omitempty"`
}
