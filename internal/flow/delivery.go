package flow

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// DeliveryProof reopens both adopted receipts even when no additional
// integration job is needed. Index entries and screen summaries alone are
// insufficient. The reviewed candidate, table and check number must agree.
func (i Input) DeliveryProof(dir, code string) error {
	if len(i.Key) != 5 {
		return errors.New("交付缺少完整版本")
	}
	prefix := strings.Join([]string{i.Key[0], i.Key[1], code, i.Key[3], ""}, "/")
	check, ok, err := i.Prior(dir, "check")
	if err != nil {
		return err
	}
	if !ok || !strings.HasPrefix(check.Key, prefix) || check.Checks == nil || check.Checks.Items == nil || len(check.Checks.Fails) != 0 {
		return errors.New("本次交付缺少同一候选和对应表的检查通过记录")
	}
	review, ok, err := i.Prior(dir, "review")
	if err != nil {
		return err
	}
	if !ok || review.Stage != "review" || review.Key != check.Key || !accepted(review, code) {
		return errors.New("本次交付没有同一轮评审的通过证据")
	}
	return nil
}

func accepted(r Record, code string) bool {
	return len(r.gaps()) == 0 && (r.Trial == nil || r.Trial.Candidate == code && len(r.Trial.Failed()) == 0) && r.Book != nil && r.Book.Candidate == code && r.Book.Ledger != nil && r.Book.Ledger.Passed() && r.Review != nil && r.Review.Error == "" && !r.Review.Returned && len(r.Review.Unverifiable) == 0 && len(r.Matrix) > 0 && len(r.Calls) > 0
}

func (i Input) Integrated(dir string) error {
	if !i.Valid() || i.Stage != "integrate" {
		return errors.New("合成版本不完整")
	}
	r, ok, e := i.Prior(dir, "integrate")
	if e != nil {
		return e
	}
	if !ok || !accepted(r, i.Key[2]) {
		return errors.New("还没有合成版本的评审通过记录")
	}
	return r.Valid(i)
}

func (s *run) verifyIntegration(ctx context.Context) error {
	if err := s.FinalProof(s.Dir, s.Transfer.Code, s.suite.Page); err != nil {
		return err
	}
	if s.request(s.Source).Session == "" {
		return errors.New("合成版本需要接着原评审会话复查")
	}
	checked, err := s.suite.Check(ctx)
	s.rec.Checks = &checked
	if err != nil {
		return err
	}
	if len(checked.Fails) != 0 {
		return fmt.Errorf("合成版本检查未通过 %s", checked.Fails[0].Text)
	}
	if err = s.reviewCode(ctx, checked); err != nil {
		return err
	}
	if !accepted(s.rec, s.Transfer.Tree) {
		if fails := s.rec.Failures(); len(fails) > 0 {
			return fmt.Errorf("合成版本评审未通过 %s", fails[0].Text)
		}
		return errors.New("合成版本评审未通过")
	}
	return nil
}
