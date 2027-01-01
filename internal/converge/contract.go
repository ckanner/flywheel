package converge

import (
	"path"
	"strings"
)

// Criterion judges (tech-design 3.5).
const (
	JudgeCheck  = "check"
	JudgeReview = "review"
	JudgeUser   = "user"
)

// PacketCriterion is one numbered packet-level acceptance criterion in the
// task contract (plan.md 4 "每个包自己的验收条目", tech-design 3.5).
type PacketCriterion struct {
	ID      string   `json:"id"`
	Judge   string   `json:"judge"`
	Covers  []string `json:"covers"`
	CheckID string   `json:"check-id,omitempty"`
	Cmd     string   `json:"cmd,omitempty"`
	Pass    string   `json:"pass,omitempty"`
	Given   string   `json:"given,omitempty"`
	When    string   `json:"when,omitempty"`
	Then    string   `json:"then,omitempty"`
}

// Packet is one packet of the contract's split.
type Packet struct {
	ID              string            `json:"id"`
	Milestone       string            `json:"milestone,omitempty"`
	Requirements    []string          `json:"requirements"`
	WritePaths      []string          `json:"write-paths,omitempty"`
	DependsOn       []string          `json:"depends-on,omitempty"`
	Criteria        []PacketCriterion `json:"criteria"`
	RetiredCriteria []string          `json:"retired-criteria,omitempty"`
}

// ContractIndex answers the contract questions admission needs (tech-design 4.3).
type ContractIndex interface {
	// HasCriterion reports whether id may be cited as a basis. With a packet
	// scope only that packet's live, non-user criteria count; kind contract
	// additionally accepts the requirement IDs the packet claims. With an
	// empty scope (plan review, milestone acceptance) task-level IDs count.
	HasCriterion(scope, kind, id string) bool
	// Exists reports whether id appears anywhere in the contract.
	Exists(id string) bool
	// IsContractPath reports contract files and protected acceptance scripts.
	IsContractPath(p string) bool
	// Covers reports whether the packet claims req and whether a live
	// criterion of the packet covers it.
	Covers(scope, req string) (claimed, covered bool)
	// IsNonGoal reports a numbered "explicitly not doing" item.
	IsNonGoal(id string) bool
}

// Contract is the in-memory contract index: task-level IDs, packets with their
// criteria, protected paths and non-goals.
type Contract struct {
	TaskIDs       []string `json:"task-ids"`
	Packets       []Packet `json:"packets"`
	ContractPaths []string `json:"contract-paths,omitempty"`
	NonGoals      []string `json:"non-goals,omitempty"`
}

// A nil *Contract is an empty contract: it knows no ID, path or packet. The
// methods check for it because a nil *Contract stored in a ContractIndex is
// not a nil interface.
func (c *Contract) packet(id string) *Packet {
	if c == nil {
		return nil
	}
	for i := range c.Packets {
		if c.Packets[i].ID == id {
			return &c.Packets[i]
		}
	}
	return nil
}

func liveCriterion(p *Packet, id string) *PacketCriterion {
	if contains(p.RetiredCriteria, id) {
		return nil
	}
	for i := range p.Criteria {
		if p.Criteria[i].ID == id {
			return &p.Criteria[i]
		}
	}
	return nil
}

// HasCriterion implements ContractIndex.
func (c *Contract) HasCriterion(scope, kind, id string) bool {
	if c == nil || id == "" {
		return false
	}
	if scope == "" {
		return contains(c.TaskIDs, id)
	}
	p := c.packet(scope)
	if p == nil {
		return false
	}
	if kind == KindContract && contains(p.Requirements, id) {
		return true
	}
	cr := liveCriterion(p, id)
	return cr != nil && cr.Judge != JudgeUser
}

// Exists implements ContractIndex.
func (c *Contract) Exists(id string) bool {
	if c == nil || id == "" {
		return false
	}
	if contains(c.TaskIDs, id) {
		return true
	}
	for _, p := range c.Packets {
		if contains(p.RetiredCriteria, id) {
			return true
		}
		for _, cr := range p.Criteria {
			if cr.ID == id {
				return true
			}
		}
	}
	return false
}

// IsContractPath implements ContractIndex. Entries ending in "/" match the
// whole directory; others match exactly.
func (c *Contract) IsContractPath(p string) bool {
	return c != nil && matchPaths(c.ContractPaths, p)
}

// Covers implements ContractIndex.
func (c *Contract) Covers(scope, req string) (claimed, covered bool) {
	p := c.packet(scope)
	if p == nil || !contains(p.Requirements, req) {
		return false, false
	}
	for _, cr := range p.Criteria {
		if !contains(p.RetiredCriteria, cr.ID) && contains(cr.Covers, req) {
			return true, true
		}
	}
	return true, false
}

// IsNonGoal implements ContractIndex.
func (c *Contract) IsNonGoal(id string) bool { return c != nil && id != "" && contains(c.NonGoals, id) }

// CleanPath normalises a repository-relative path and rejects absolute paths
// and paths that leave the repository.
func CleanPath(p string) (string, bool) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if p == "" || strings.HasPrefix(p, "/") {
		return "", false
	}
	c := path.Clean(p)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return "", false
	}
	return c, true
}

// matchPaths reports whether p is one of the patterns; a pattern ending in "/"
// matches everything under that directory.
func matchPaths(patterns []string, p string) bool {
	c, ok := CleanPath(p)
	if !ok {
		return false
	}
	for _, pat := range patterns {
		if strings.HasSuffix(pat, "/") {
			if strings.HasPrefix(c+"/", pat) {
				return true
			}
			continue
		}
		if q, ok := CleanPath(pat); ok && q == c {
			return true
		}
	}
	return false
}

// Route decides a finding's lane from its target alone (plan.md 5.1 "按每一条
// 意见的目标分两路"): contract-check targets and targets on contract paths go to
// the architect lane, everything else to main (the packet's code lane, or the
// plan / acceptance lane of a non-packet review).
func Route(t Target, c ContractIndex, main string) string {
	if t.Kind == TargetContractCheck || (t.Path != "" && c != nil && c.IsContractPath(t.Path)) {
		return KindContract
	}
	return main
}

// IsTestStrength reports a test-strength finding (plan.md 5.1, tech-design 4.3
// step 4): a target on a check path, or a contract-check naming an existing
// criterion. A test-defect target is never test-strength.
func IsTestStrength(t Target, isCheckPath func(string) bool) bool {
	switch t.Kind {
	case TargetTestDefect:
		return false
	case TargetContractCheck:
		return t.Section != ""
	}
	return t.Path != "" && isCheckPath != nil && isCheckPath(t.Path)
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
