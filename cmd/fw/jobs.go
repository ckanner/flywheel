package main

import (
	"os"
	"slices"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

type issue struct{ ID, Text string }
type result struct {
	Fails, Open []issue
	Proof       string
	Kept        *bool
}

func (r result) valid(stage string) bool {
	switch stage {
	case "verify":
		return slices.Contains([]string{"成立", "不成立", "核对不了"}, r.Proof)
	case "appeal":
		return r.Kept != nil
	case "check":
		if r.Fails == nil {
			return false
		}
	case "review":
		if r.Open == nil {
			return false
		}
	}
	for _, i := range slices.Concat(r.Fails, r.Open) {
		if i.ID == "" || i.Text == "" {
			return false
		}
	}
	return true
}
func (j *runner) start(t task.Snapshot) {
	s, g, c := j.State, j.Gate, task.Config
	n, cmd := s.Seq, c.Verify
	switch s.Stage {
	case "check":
		n, cmd = g.Check.N, c.Check
	case "review":
		n, cmd = g.Check.N, c.Review
	case "appeal":
		n, cmd = g.Wait.ID, c.Appeal
	}
	dir := task.Dir + "rounds/" + task.Num(n) + "/" + s.Stage + "-" + task.Token()
	tree, out := dir+"/tree", dir+"/out"
	t.Freeze(tree)
	task.Mk(out)
	env := append(os.Environ(), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_SEGMENT="+task.Num(g.Segment), "FW_CONTRACT="+task.Num(g.Contract), "FW_TREE="+t.Code, "FW_CASES="+tree+"/.fw/cases.json", "FW_OUT="+out)
	if s.Stage == "verify" || s.Stage == "appeal" {
		env = append(env, "FW_ISSUE="+s.Dispute.Issue, "FW_EVIDENCE="+s.Dispute.Evidence)
	}
	j.job = proc.Start(s.Stage, cmd, tree, out, env)
}
func (j *runner) cancel() {
	if j.job != nil {
		j.job.Stop()
		j.job = nil
	}
}
func (j *runner) finish(w gate.Seen) {
	s, g := j.State, j.Gate
	out := j.job.Out
	j.cancel()
	var r result
	_, err := os.Stat(out + "/ok")
	if err != nil || !task.Read(out+"/result.json", &r) || !r.valid(s.Stage) {
		if s.Stage == "verify" {
			s.Proof = "核对不了"
			s.Stage = ""
			return
		}
		s.Failures++
		if s.Failures >= 2 {
			s.Hold("jobs", true)
		}
		return
	}
	s.Failures = 0
	ids := func(list []issue) []string {
		var v []string
		for _, i := range list {
			v = append(v, i.ID)
			s.Texts[i.ID] = i.Text
		}
		return v
	}
	switch s.Stage {
	case "verify":
		s.Proof = r.Proof
	case "appeal":
		g.AppealReply(g.Wait.ID, *r.Kept, w)
	case "check":
		if len(r.Fails) == 0 {
			s.Stage = "review"
			return
		}
		g.CheckDone(g.Check.N, "checks", ids(r.Fails), nil)
	case "review":
		stage := "pass"
		if len(r.Open) > 0 {
			stage = "review"
		}
		g.CheckDone(g.Check.N, stage, nil, ids(r.Open))
	}
	s.Stage = ""
}
func (j *runner) active(w gate.Seen) bool {
	g := j.Gate
	switch j.Stage {
	case "check", "review":
		return g.Check != nil && g.Check.Key == (gate.Key{Segment: g.Segment, Code: w.Code, Table: w.Table, Contract: g.Contract})
	case "appeal":
		return g.Wait != nil && g.Wait.Kind == "appeal"
	case "verify":
		return j.Dispute.Contract == g.Contract && !j.Used[j.Dispute.ID] && g.Wait == nil
	}
	return false
}
