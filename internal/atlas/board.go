package atlas

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/gate"
)

// Only identifiers, observations and user decisions go in the event log.
// Never trust a child's path, proposed command, or statement of success.
type Board struct {
	Problem      string `json:",omitempty"`
	Revision     string
	Number       int
	Parts        []Part
	Operation    *Operation `json:",omitempty"`
	Ask, Ticket  string     `json:",omitempty"`
	Audit, Proof string     `json:",omitempty"`
	Missing      []string   `json:",omitempty"`
	Finished     bool       `json:",omitempty"`
}

// Carry identifies a sealed snapshot left by the previous owner of
// this block. All content is reopened from the original repository.
type Carry struct {
	Revision, Task, Instance, Order, Code string
	Pending                               []string `json:",omitempty"`
}

type Part struct {
	Carry            *Carry `json:",omitempty"`
	Original         string `json:",omitempty"`
	ID, Stamp, State string
	Attempt          int
	// Slot is the future child number used in the preflight only. Task is
	// reserved durably in a separate event before the first attempt to open.
	Slot, Task, Instance, Order           string            `json:",omitempty"`
	Review, Proposal, Draft, Basis, Needs string            `json:",omitempty"`
	Round                                 int               `json:",omitempty"`
	Choices                               map[string]string `json:",omitempty"`
	Approval                              *gate.Joint       `json:",omitempty"`
	Candidate, View, Tree, End            string            `json:",omitempty"`
	Page                                  int               `json:",omitempty"`
	Due                                   int64             `json:",omitempty"`
	Manual, Held, Changed, Notified       bool              `json:",omitempty"`
	Message, Prior                        string            `json:",omitempty"`
}
type Operation struct {
	Kind, ID string
	Next     string      `json:",omitempty"`
	Joint    *gate.Joint `json:",omitempty"`
}

func (b *Board) Key() string {
	if b == nil {
		return ""
	}
	return fingerprint(b)
}
func (b *Board) Active() string {
	if b == nil {
		return ""
	}
	return b.Revision
}
func (b *Board) Clone() *Board {
	x := *b
	x.Parts = slices.Clone(b.Parts)
	for i := range x.Parts {
		x.Parts[i].Choices = maps.Clone(x.Parts[i].Choices)
	}
	return &x
}
func (b *Board) Part(id string) *Part {
	if b != nil {
		for i := range b.Parts {
			if b.Parts[i].ID == id {
				return &b.Parts[i]
			}
		}
	}
	return nil
}
func (p *Part) live() bool { return p.State == "running" || p.State == "candidate" }
func (p *Part) slot(instance string) {
	p.Slot = "C" + fingerprint([]any{instance, p.ID, p.Stamp, p.Attempt})[:20]
}
func (p *Part) Reset(instance string) {
	instance += "/" + p.Slot
	*p = Part{ID: p.ID, Stamp: p.Stamp, State: "empty", Attempt: p.Attempt + 1, Prior: p.Prior}
	p.slot(instance)
}

// Start a new review for the same block, retaining the old task and
// its pinned bytes. The new child is reserved only after fresh approval.
func (p *Part) Continue(instance string, c *Carry) {
	p.Prior = p.Task
	p.Reset(instance)
	p.Carry = c
}
func (p *Part) decisionClear() {
	p.Approval, p.Choices, p.Proposal, p.Draft, p.Review, p.Needs, p.Round = nil, nil, "", "", "", "", 0
}
func (b *Board) Adopt(instance, revision string, m Map, page agreement.Page) (*Board, error) {
	next := &Board{Revision: revision, Number: 1}
	if b != nil {
		if b.Operation != nil || b.Finished || b.Revision == revision {
			return nil, errors.New("当前总图正在处理或已经结束")
		}
		next.Number = b.Number + 1
		for _, old := range b.Parts {
			if _, ok := m.Find(old.ID); !ok && old.Task != "" && old.State != "done" && old.State != "cancelled" {
				return nil, fmt.Errorf("请先处理仍有任务的 %s", old.ID)
			}
		}
		for _, id := range b.Missing {
			// A reported gap needs an explicit new owner, not a new label on
			// the same old completion receipt.
			if !slices.ContainsFunc(m.Blocks, func(x Block) bool { return b.Part(x.ID) == nil && slices.Contains(x.Requirements, id) }) && !slices.Contains(m.Excluded, id) {
				return nil, fmt.Errorf("漏做的 %s 要交给新块", id)
			}
		}
	}
	for _, x := range m.Blocks {
		stamp := m.Stamp(x, page)
		p := Part{ID: x.ID, Stamp: stamp, State: "empty", Attempt: 1}
		p.slot(instance + revision)
		if old := b.Part(x.ID); old != nil {
			p = *old
			p.Approval = nil
			if p.State == "reserved" {
				return nil, errors.New("请等已登记的任务完成接手")
			}
			if p.State == "approved" {
				p.State = "waiting"
			}
			if p.Stamp != stamp {
				p.Stamp = stamp
				switch {
				case p.State == "cancelled":
					// A rewrite must not silently restore a cancelled block.
				case p.live() || p.State == "stopped":
					p.Changed = true
				case p.State == "done" || p.State == "observe":
					p.Prior = p.Task
					p.Reset(instance)
				default:
					p.Reset(instance)
				}
			}
			if old.Carry != nil && old.Task == "" {
				p.Carry = old.Carry
			}
			if p.State == "waiting" || p.State == "reading" || p.State == "empty" || p.State == "fault" {
				p.decisionClear()
				p.State, p.Message, p.Basis = "empty", "", ""
			}
		}
		next.Parts = append(next.Parts, p)
	}
	return next, nil
}

// ObservationDue compares a persisted calendar date across restarts. A clock
// correction can move the reminder, but only a person's explicit confirmation
// can close the observation. Never treat a missing date as expired.
func (p Part) ObservationDue(now int64) bool {
	return p.State == "observe" && p.Due > 0 && now >= p.Due
}

func (b *Board) Step(m Map, paused bool, now int64) (string, string) {
	v := gate.MapView{Revision: b.Revision, Applied: b.Revision, Audit: b.Audit, Planning: b.Ask != "", Paused: paused}
	for _, p := range b.Parts {
		x, _ := m.Find(p.ID)
		v.Parts = append(v.Parts, gate.Piece{ID: p.ID, State: p.State, After: x.After, Manual: p.Manual, Held: p.Held, Changed: p.Changed, Due: p.ObservationDue(now), Notified: p.Notified})
	}
	return v.Step()
}

// Basis records exactly the predecessors used while writing a contract.
// A promotion to the same reviewed candidate keeps its identity. Rework,
// a different candidate, or a changed dependency invalidates the preview.
func (b *Board) Basis(x Block) string {
	var keys []string
	for _, id := range x.After {
		p := b.Part(id)
		if p == nil || p.Candidate == "" || p.Changed || p.State != "done" && p.State != "candidate" {
			return ""
		}
		keys = append(keys, id, p.Candidate)
	}
	return fingerprint(keys)
}
func (b *Board) Refresh(m Map, instance string) {
	for i := range b.Parts {
		p := &b.Parts[i]
		if p.Basis == "" || p.State == "cancelled" || p.State == "stopped" || p.State == "reserved" {
			continue
		}
		x, _ := m.Find(p.ID)
		if b.Basis(x) != p.Basis {
			if p.live() {
				p.Changed = true
				continue
			}
			if p.State == "done" || p.State == "observe" {
				p.Prior = p.Task
				p.Carry = nil
			} else if p.Task != "" {
				continue
			}
			if b.Ask == p.ID {
				b.Ask, b.Ticket = "", ""
			}
			carry := p.Carry
			p.Reset(instance)
			p.Carry = carry
			p.Message = "前块已经改变，重看约定"
		}
	}
}
func (b *Board) Joint(m Map, from, to string) (gate.Joint, error) {
	p, q := b.Part(from), b.Part(to)
	x, ok := m.Find(to)
	if !ok || p == nil || q == nil || p.State != "candidate" || p.Manual || p.Held || p.Changed || q.State != "waiting" || q.Manual || q.Changed || q.Basis == "" || q.Basis != b.Basis(x) || !slices.Contains(x.After, from) {
		return gate.Joint{}, errors.New("联合批准已经改变")
	}
	for _, id := range x.After {
		if id != from && b.Part(id).State != "done" {
			return gate.Joint{}, errors.New("还要等其他块")
		}
	}
	j := gate.Joint{Candidate: p.Candidate, Revision: b.Revision, Next: q.Slot, Agreement: q.Proposal}
	if !j.Valid(j) {
		return j, errors.New("缺少当前候选或约定")
	}
	return j, nil
}
func (b *Board) Waiting(x Block) string {
	var ids []string
	for _, id := range x.After {
		if p := b.Part(id); p == nil || p.State != "done" {
			ids = append(ids, id)
		}
	}
	return strings.Join(ids, "、")
}
func (b *Board) Reserve(m Map, id string) error {
	p := b.Part(id)
	x, ok := m.Find(id)
	if !ok || p == nil || p.State != "approved" || p.Slot == "" || p.Task != "" || p.Proposal == "" || p.Manual || p.Changed || b.Waiting(x) != "" || b.Basis(x) == "" || p.Basis != b.Basis(x) {
		return errors.New("开工条件已经变化")
	}
	p.Task, p.State = p.Slot, "reserved"
	return nil
}
