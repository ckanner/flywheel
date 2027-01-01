package flow

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/converge"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/task"
)

type Answer struct {
	Number         int
	Question, Text string
}

// Clarify records an answer as a new runtime revision. It grants no new
// scope, commands or permissions. The old task.md remains byte-identical.
func Clarify(home, id string, spec task.Spec, version int, a Answer) (task.Build, error) {
	var empty task.Build
	o, err := Load(home, id, spec)
	if err != nil {
		return empty, err
	}
	if o.Version != version || a.Number <= 0 || strings.TrimSpace(a.Question) == "" || strings.TrimSpace(a.Text) == "" || len(a.Text) > 64<<10 {
		return empty, errors.New("答复和约定版本不符")
	}
	o.Parent, o.Version, o.Automatic, o.Changes = spec.Order, version+1, false, nil
	o.Answers = append(o.Answers, a)
	d, e := Seal(home, o)
	if e != nil {
		return empty, e
	}
	spec.Order = d
	return spec.Build(), nil
}

func ancestor(home string, o Order) (Order, error) {
	var prior Order
	if !hashID(o.Parent) {
		return prior, errors.New("缺少前版编号")
	}
	raw, e := evidence.Read(filepath.Join(home, "orders"), o.Parent+".json", task.JSONLimit)
	if e != nil {
		return prior, e
	}
	if e = task.DecodeInput(raw, &prior); e != nil || prior.Digest() != o.Parent || prior.Task != o.Task || prior.Version != o.Version-1 || prior.Root != o.Root || prior.Tree != o.Tree || prior.Commit != o.Commit || prior.Base != o.Base || prior.Target != o.Target || digest(prior.Project) != digest(o.Project) {
		return Order{}, errors.New("前版身份或基线不符")
	}
	old, e := prior.Page()
	if e != nil {
		return prior, e
	}
	if len(o.Changes) == 0 {
		if prior.Raw != o.Raw || len(o.Answers) != len(prior.Answers)+1 || !slices.Equal(prior.Answers, o.Answers[:len(prior.Answers)]) {
			return prior, errors.New("答复不能改动约定")
		}
	} else {
		next, e := o.Page()
		if e != nil {
			return prior, e
		}
		if e = agreement.ConfirmChanges(old, next, o.Changes); e != nil {
			return prior, e
		}
	}
	return prior, nil
}

type Pending struct {
	// Dropped is subtracted only at the new approval, never during editing.
	Dropped []string
	Revisit []converge.Finding
}

func adjust(book *evidence.Book, pending *Pending, o Order) {
	if len(o.Changes) == 0 {
		return
	}
	delta := agreement.ChangeIndex(o.Changes)
	for _, v := range book.Ledger.Open() {
		basis := &v.Finding.Basis
		c, matched := delta[basis.CriterionID]
		if !matched {
			continue
		}
		switch c.How {
		case agreement.Rename, agreement.Keep:
			basis.CriterionID = c.To
		case agreement.Delete, agreement.Rewrite:
			pending.Dropped = append(pending.Dropped, v.ID)
			if c.How == agreement.Rewrite {
				f := v.Finding
				f.Basis.CriterionID = c.To
				f.Repro, f.Mutation = nil, nil
				pending.Revisit = append(pending.Revisit, f)
			}
			delete(book.Regressions, v.ID)
			v.Status = converge.EntryWithdrawn
		}
	}
}

// Inherit only open obligations. A previous success, progress score,
// reviewer ruling or delivery page is never evidence for this version.
// Traverse versions without a review as well (e.g. several clarifications).
func (i Input) Inherit(home, dir string, o Order, segment int) (Record, Pending, error) {
	var pending Pending
	var prior Record
	var changes []Order
	base := o
	for base.Version > 1 {
		changes = append(changes, base)
		prev, err := ancestor(home, base)
		if err != nil {
			return prior, pending, err
		}
		base = prev
		key := task.Num(segment) + "/" + task.Num(base.Version) + "/"
		c, ok := i.Reports[key+"review"]
		if !ok {
			continue
		}
		if c.Order != base.Digest() || c.Instance != i.Instance || c.Stage != "review" && c.Stage != "appeal" || !strings.HasPrefix(c.Key, key) {
			return prior, pending, errors.New("前版意见收据身份不符")
		}
		prior, err = Restore(dir, c)
		if err != nil {
			return prior, pending, err
		}
		if prior.Book == nil || prior.Book.Ledger == nil || prior.Book.Segment != segment || prior.Book.Page != agreement.Digest(base.Raw) {
			return Record{}, pending, fmt.Errorf("无法核对第 %d 版的旧意见", base.Version)
		}
		for _, v := range slices.Backward(changes) {
			adjust(prior.Book, &pending, v)
		}
		next := (evidence.Suite{Page: agreement.Page{Hash: agreement.Digest(o.Raw)}, Segment: segment}).NewBook()
		next.Candidate = prior.Book.Candidate
		for _, entry := range prior.Book.Ledger.Open() {
			next.Ledger.Entries = append(next.Ledger.Entries, entry)
			if reg, ok := prior.Book.Regressions[entry.ID]; ok {
				next.Regressions[entry.ID] = reg
			}
		}
		return Record{Book: &next, Calls: prior.Calls}, pending, nil
	}
	return prior, pending, nil
}
