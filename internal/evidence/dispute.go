package evidence

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	cv "github.com/ckanner/flywheel/internal/converge"
)

// A successful exit alone is not a counter-test. A newly executed passing
// case must be attributable to each added file.
func (r Review) Dispute(ctx context.Context, d cv.Dispute) (string, error) {
	if r.Prior.Ledger == nil || r.Prior.Page != r.Page.Hash || r.Prior.Segment != r.Segment {
		return "", errors.New("没有匹配的意见账本")
	}
	e := eval{Review: &r, ctx: ctx}
	c := e.admit()
	c.RunRepro = func(rep cv.Repro) cv.ReproResult {
		base, known := e.clean(rep.Cmd)
		result := cv.ReproResult{Baseline: base}
		if !base.Holds() {
			return result
		}
		actual, ok := e.run(e.Source, rep.Cmd, func(work string) error {
			for _, f := range rep.Files {
				if !e.Project.Test(f.Path) || !agreement.Matches(e.Page.Scope, f.Path) || agreement.Matches(e.Project.Paths.Protected, f.Path) {
					return badPatch
				}
				if err := put(work, f.Path, []byte(f.Content), true); err != nil {
					return err
				}
			}
			return nil
		})
		result.Ran = ok
		result.Failed = !actual.Passed()
		if !ok || result.Failed {
			return result
		}
		for _, f := range rep.Files {
			found := false
			for name, x := range actual.Tests {
				if _, old := known[name]; !old && x.Outcome == Pass && (x.File == f.Path || x.File == "" && strings.Contains(f.Content, strings.SplitN(name, "/", 2)[0])) {
					found = true
					break
				}
			}
			if !found {
				result.Failed = true
				break
			}
		}
		return result
	}
	if !slices.Contains([]string{cv.DisputeNonGoal, cv.DisputeCounterTest}, d.Kind) {
		return "缺少反例或明确不做的编号", nil
	}
	why, u := r.Prior.Ledger.CheckDispute(d, &c)
	if e.fault != nil {
		return "", e.fault
	}
	if u != nil {
		return "", errors.New("反例的对照无法运行")
	}
	return why, nil
}
