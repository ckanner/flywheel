package channel

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

// Analysis is deliberately narrower than the original adapter. No mentions,
// automatic issues, arbitrary recipients or routing fields come from a model.
type Analysis struct {
	Version     string     `json:"schemaVersion"`
	Outcome     string     `json:"outcome"`
	Disposition string     `json:"disposition"`
	Summary     string     `json:"summary"`
	Impact      string     `json:"impact"`
	Actions     []string   `json:"recommendedActions"`
	Cause       *Cause     `json:"rootCause,omitempty"`
	Exclusions  []Excluded `json:"ruledOut,omitempty"`
	Missing     []string   `json:"blockedBy,omitempty"`
}
type Cause struct {
	Statement string   `json:"statement"`
	Evidence  []string `json:"evidence"`
}
type Excluded struct {
	Cause    string `json:"cause"`
	Evidence string `json:"evidence"`
}

func (o Observation) Analysis() (Analysis, bool) {
	v := Analysis{Version: "alert-analysis/v2", Disposition: "needs_human_action", Actions: []string{}}
	if o.State == nil || o.State.Study == nil || o.State.Stopped || len(o.State.Study.Pending) > 0 {
		return v, false
	}
	p := o.State.Study
	if p.Phase == task.Interrupted {
		v.Summary = "调查未完成，需要人工查看"
		v.Impact = "还不能判定影响"
		v.Outcome = report.Unknown
		v.Missing = []string{"调查会话中断，尚未提交可核对的报告。请核对已保存现场，接着查或重开。"}
		return v, true
	}
	if !o.State.FinishedStudy() || o.Paper == "" || p.Paper != o.Paper || !o.Scene.Fault {
		return v, false
	}
	x := o.Answer
	v.Outcome = x.Outcome
	one := []rune(strings.Join(strings.Fields(x.Conclusion), " "))
	if len(one) > 120 {
		one = append(one[:119], '…')
	}
	v.Summary = string(one)
	v.Impact = fmt.Sprintf("归属 %s，影响 %s。最终 %s，过程 %s，监控 %s。%s", x.Owner, x.Affected, x.Final, x.Process, x.Telemetry, o.Scene.Recovery(x))
	proof := map[string]string{}
	for _, p := range x.Evidence {
		proof[p.ID] = fmt.Sprintf("%s %s 第 %d–%d 行 %s", p.ID, p.Source, p.Start, p.End, p.Shows)
	}
	if x.Cause != "" && x.Outcome != report.Unknown {
		v.Cause = &Cause{Statement: x.Cause}
		for _, k := range x.Supports {
			if proof[k] == "" {
				return v, false
			}
			v.Cause.Evidence = append(v.Cause.Evidence, proof[k])
		}
	}
	for _, a := range x.RuledOut {
		v.Exclusions = append(v.Exclusions, Excluded{a.Cause, proof[a.Against] + " " + a.Why})
	}
	if x.BlockedBy != "" {
		v.Missing = []string{strings.TrimSpace(strings.Join([]string{x.Missing, x.BlockedBy, x.Next}, " "))}
	}
	if x.Next != "" {
		v.Actions = append(v.Actions, x.Next)
	}
	if x.Mitigation != "" {
		v.Actions = append(v.Actions, "止血建议，尚未执行。"+x.Mitigation)
	}
	return v, v.Summary != "" && report.Clean(string(task.JSON(v))) == string(task.JSON(v))
}

// Re-read the route after reserving its local worker. A worker finishing
// between the scheduler snapshot and reserve must not be started twice.
func (d *Driver) claimWork(ctx context.Context, p pending) error {
	v, e := d.Store.snapshot()
	if e != nil {
		return e
	}
	if x, ok := v.Routes[p.Topic]; ok {
		p.Route = &x
	}
	for _, q := range v.Queue {
		if q.Topic == p.Topic {
			if q.Key != p.Key {
				return nil
			}
			p.Entry = q
			return d.handle(ctx, p)
		}
	}
	if p.Key == "" && p.Route != nil {
		return d.handle(ctx, p)
	}
	return nil
}
func (d *Driver) ready(r Route) bool {
	v, e := d.Store.snapshot()
	if e != nil {
		return false
	}
	saved, ok := v.Routes[r.Topic]
	if !ok || saved.Instance != r.Instance || saved.Lost || saved.Lease != r.Lease {
		return false
	}
	for _, p := range v.Queue {
		if p.Topic == r.Topic {
			return false
		}
	}
	return true
}
func (d *Driver) publish(ctx context.Context, r Route) error {
	if d.Hub == nil || d.Rules.Alerts == nil || !d.Rules.Alerts.Return || !d.Rules.Alerts.Exclusive || r.Repo != d.Rules.Alerts.Repo || r.Lost || !r.Lease.OK {
		return nil
	}
	o, e := d.Tasks.Inspect(ctx, r)
	if e != nil {
		return e
	}
	if o.Instance != r.Instance {
		return errors.New("告警对应的任务实例已经变化")
	}
	a, ok := o.Analysis()
	if !ok || r.Sent == sum(a) {
		return nil
	}
	card, err := d.Hub.Validate(ctx, a)
	if err != nil {
		return err
	}
	wire, err := cardDigest(card.Wire)
	if err != nil {
		return err
	}
	current, e := d.Tasks.Inspect(ctx, r)
	if e != nil {
		return e
	}
	check, ok := current.Analysis()
	if !ok || current.Instance != r.Instance || current.Paper != o.Paper || sum(check) != sum(a) || !d.ready(r) {
		return nil
	}
	r.Pending = &Submission{Paper: o.Paper, Digest: sum(a), Wire: wire, Prior: Conclusion{At: d.now().UnixMilli(), Outcome: a.Outcome, Summary: a.Summary}}
	if e = d.Store.record(Entry{}, &r, ""); e != nil {
		return e
	}
	if !d.ready(r) {
		r.Pending = nil
		return d.Store.record(Entry{}, &r, "")
	}
	if r.Completed {
		e = d.Hub.Update(ctx, r.Lease, r.Worker, card)
	} else if r.Lease.LeaseExpiresAtMS <= d.now().UnixMilli() {
		e = sre.ErrLost
	} else {
		e = d.Hub.Complete(ctx, r.Lease, r.Worker, card)
	}
	if errors.Is(e, sre.ErrLost) {
		r.lost()
	} else if e != nil {
		return e
	} else {
		r.confirm()
	}
	return d.Store.record(Entry{}, &r, "")
}
