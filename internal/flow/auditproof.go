package flow

import (
	"errors"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/task"
)

// Only the observations needed to interpret a delivery go to the independent
// reviewer. Keep session identifiers, local roots, logs and the ledger private.
type deliveryEvidence struct {
	Repo, Candidate       string
	Predecessors          map[string]string `json:",omitempty"`
	Peers                 map[string]string `json:",omitempty"`
	Base, Merged, Current string            `json:",omitempty"`
	Checked, Integrated   *examinedTree     `json:",omitempty"`
	Signed                string            `json:",omitempty"`
}
type examinedTree struct {
	Tree       string
	Checks     map[string]exerciseResult
	Operations []operationResult `json:",omitempty"`
}
type exerciseResult struct {
	Command, Expect string
	Before          *reading             `json:",omitempty"`
	Replay          *evidence.Comparison `json:",omitempty"`
	After           reading
	Tests           map[string]caseResult `json:",omitempty"`
	Exempt          bool                  `json:",omitempty"`
}
type caseResult struct {
	Name, File string
	Outcome    evidence.Outcome
}
type reading struct {
	OK     bool
	Exit   int
	Digest string
}
type operationResult struct {
	ID, Mode, Action, Seen, Digest, Verdict string
	Status                                  int
}

func measured(m evidence.Measurement) reading { return reading{m.OK, m.Exit, m.Digest} }

// An abbreviated output must never be presented as the exact output of a run.
func auditText(s string) string {
	s = report.Clean(s)
	if len(s) > 4096 {
		return "（过长，未展示）"
	}
	return s
}

func examined(o Order, key string, c *evidence.Checks, r Record) (*examinedTree, error) {
	page, err := o.Page()
	if err != nil {
		return nil, err
	}
	out := &examinedTree{Tree: key, Checks: map[string]exerciseResult{}}
	for _, a := range page.Criteria {
		if a.Kind != agreement.Check {
			continue
		}
		m, ok := c.Items[a.ID]
		exempt := slices.Contains(c.Exempt, a.ID)
		if !ok || (!m.OK && !exempt) || len(m.Missed) > 0 {
			return nil, errors.New("块的检查结果不完整 " + a.ID)
		}
		x := exerciseResult{Command: auditText(a.Text), Expect: a.Expect, After: measured(m), Exempt: exempt, Tests: map[string]caseResult{}}
		if original, ok := o.Before.Observed[a.ID]; ok {
			b := measured(original)
			x.Before = &b
		}
		old, replayed := c.Replay[a.ID]
		if replayed {
			x.Replay = &evidence.Comparison{Exit: old.Exit, Digest: old.Digest, Outcomes: map[string]evidence.Outcome{}}
		}
		for _, tc := range a.Cases {
			t, ok := c.Cases[tc.ID]
			if !ok || t.Outcome != evidence.Pass {
				return nil, errors.New("块的测试结果不完整 " + tc.ID)
			}
			x.Tests[tc.ID] = caseResult{auditText(t.Name), auditText(t.File), t.Outcome}
			if outcome, ok := old.Outcomes[t.Name]; replayed && ok {
				x.Replay.Outcomes[auditText(t.Name)] = outcome
			}
		}
		out.Checks[a.ID] = x
	}
	if t := r.Trial; t != nil {
		marks := map[string]string{}
		for _, m := range t.Marks {
			marks[m.ID] = m.Conclusion
		}
		for _, x := range t.Observations {
			out.Operations = append(out.Operations, operationResult{x.ID, t.Mode, auditText(x.Action), auditText(x.Seen), x.Digest, marks[x.ID], x.Status})
		}
	}
	return out, nil
}

// Reopen the adopted receipts, including hashes of operation artifacts. The
// approved contract may have changed after the parent launched the child.
func (d *deliveryEvidence) reopen(dir string, p *atlas.Part, spec task.Spec, o Order, s task.State) error {
	g, transfer := s.Gate, s.Delivery
	page, err := o.Page()
	if err != nil {
		return err
	}
	prefix := task.Num(g.Segment) + "/" + task.Num(g.Contract) + "/"
	i := Input{Order: spec.Order, Instance: p.Instance, Stage: "check", Reports: s.Reports, Key: strings.Split(s.Reports[prefix+"check"].Key, "/")}
	if !i.Valid() || !strings.HasPrefix(i.Identity(), prefix) || i.Key[2] != transfer.Code || transfer.Page != p.Page {
		return errors.New("块的检查与合并记录不一致")
	}
	if err = i.FinalProof(dir, transfer.Code, page); err != nil {
		return err
	}
	check, ok, err := i.Prior(dir, "check")
	if err != nil || !ok || check.Valid(i) != nil || check.Checks == nil || len(check.Checks.Fails) != 0 {
		return errors.New("块的检查回执已失效")
	}
	i.Stage = "review"
	r, ok, err := i.Prior(dir, "review")
	if err != nil || !ok || r.CheckOperations(o, spec, i) != nil || !accepted(r, transfer.Code) {
		return errors.New("块的评审或操作回执已失效")
	}
	d.Checked, err = examined(o, i.Key[2], check.Checks, r)
	if err != nil {
		return err
	}
	for _, peer := range o.Peers {
		if d.Peers == nil {
			d.Peers = map[string]string{}
		}
		d.Peers[peer.Alias] = peer.Tree
	}
	if transfer.NeedsCheck() {
		i.Stage, i.Transfer = "integrate", &transfer.Transfer
		i.Key[2], i.Key[4] = transfer.Tree, transfer.Head
		r, ok, err = i.Prior(dir, "integrate")
		if err != nil || !ok || r.CheckOperations(o, spec, i) != nil || !accepted(r, transfer.Tree) {
			return errors.New("块的合成验收回执已失效")
		}
		d.Integrated, err = examined(o, transfer.Tree, r.Checks, r)
	}
	return err
}
