package flow

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	cv "github.com/ckanner/flywheel/internal/converge"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

// A single-session task has one review. N independent development sessions
// have N scoped reviews followed by one separate whole-candidate review.
func lastSegment(n int) int {
	if n > 1 {
		return n + 1
	}
	return 1
}
func whole(p agreement.Page, n int) bool { return len(p.Segments) > 1 && n == len(p.Segments)+1 }

type Fulfillment struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Evidence quote  `json:"evidence"`
	Reason   string `json:"reason"`
}
type wholeAnswer struct {
	Matrix   []Verdict     `json:"matrix"`
	Carried  []carried     `json:"carried"`
	Findings []finding     `json:"findings"`
	Coverage []Fulfillment `json:"coverage"`
}

const wholeInstructions = `
这是独立的整体验收。在同一份候选上对照整份约定核对所有段的衔接、遗漏和未实现的入口。无论分段检查是否通过，都要从头核实。coverage 对照 inventory 中每个 R 和 A 编号逐一提交 id、state、evidence、reason。state 必须是 done、partial、missing、stub 之一。只有真正实现才是 done。只写接口或占位、返回固定数据、只留待办都算 stub。evidence 引当前目录内一处最能说明现状的文件和连续完整原文行，最多四十行。缺失也要查看本应接入的位置。reason 说明实际实现状况和还差什么。不能用约定本身或口头承诺作证。`

func inventory(p agreement.Page) []string {
	ids := make([]string, 0, len(p.Requirements)+len(p.Criteria))
	for _, v := range p.Requirements {
		ids = append(ids, v.ID)
	}
	return append(ids, ready(p, 0)...)
}
func coverage(p agreement.Page, rows []Fulfillment, tree string) error {
	ids := inventory(p)
	if len(ids) == 0 || len(rows) != len(ids) {
		return fmt.Errorf("整体核对表需要逐条覆盖 %v", ids)
	}
	seen := map[string]bool{}
	for _, x := range rows {
		e := x.Evidence
		if seen[x.ID] || !slices.Contains(ids, x.ID) || !slices.Contains([]string{"done", "partial", "missing", "stub"}, x.State) || strings.TrimSpace(x.Reason) == "" || len(x.Reason) > 4096 || strings.IndexFunc(x.Reason, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) >= 0 {
			return fmt.Errorf("整体核对 %q 的编号、状态或理由不完整", x.ID)
		}
		seen[x.ID] = true
		if e.Path == "" || strings.HasPrefix(e.Path, ".fw/") || strings.HasPrefix(e.Path, ".git/") || e.Start < 1 || e.End < e.Start || e.End-e.Start >= 40 || len(e.Quote) > 16<<10 || strings.TrimSpace(e.Quote) == "" {
			return fmt.Errorf("请在 %s 引用候选中实际查过的原文", x.ID)
		}
		// Adoption also checks the immutable receipt digest. Only the registered
		// first stage reads the source tree, which is disposable after review.
		if tree != "" {
			b, err := evidence.Read(tree, e.Path, 4<<20)
			lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
			if err != nil || !utf8.Valid(b) || e.End > len(lines) || strings.Join(lines[e.Start-1:e.End], "\n") != e.Quote {
				return fmt.Errorf("%s 在 %s 的第 %d 至 %d 行引文不符", x.ID, e.Path, e.Start, e.End)
			}
		}
	}
	return nil
}
func (s *run) answer(raw []byte) (cv.ReviewReceipt, []Verdict, error) {
	p := s.suite.Page
	if !whole(p, s.suite.Segment) {
		return ReviewAnswer(raw, s.review)
	}
	a, e := seat.DecodeAnswer[wholeAnswer](raw)
	if e == nil {
		e = coverage(p, a.Coverage, s.Source)
	}
	if e != nil {
		return cv.ReviewReceipt{}, nil, e
	}
	rc, e := (reviewAnswer{Matrix: a.Matrix, Carried: a.Carried, Findings: a.Findings}).receipt(s.review)
	if e == nil {
		s.rec.Coverage = a.Coverage
	}
	return rc, a.Matrix, e
}
func (r Record) gaps() []evidence.Failure {
	var out []evidence.Failure
	for _, v := range r.Coverage {
		if v.State != "done" {
			out = append(out, evidence.Failure{ID: "whole." + v.ID, Text: fmt.Sprintf("整体核对 %s 未完成，%s 第 %d 行。%s", v.ID, v.Evidence.Path, v.Evidence.Start, v.Reason)})
		}
	}
	return out
}

// A passed segment is evidence about its own tree only. Never use its
// evidence to discharge an obligation in the independent overall review.
func (i Input) previous(dir string, n int) error {
	for seg := 1; seg < n; seg++ {
		prev := i
		prev.Key = slices.Clone(i.Key)
		prev.Key[0] = task.Num(seg)
		cert, ok := prev.Reports[prev.Slot("review")]
		if !ok {
			return fmt.Errorf("第 %d 段没有通过记录", seg)
		}
		key := strings.Split(cert.Key, "/")
		if len(key) != 5 || key[0] != prev.Key[0] || key[1] != i.Key[1] || !evidence.ObjectID(key[2]) || !hashID(key[3]) || !positive(key[4]) {
			return errors.New("前段的候选代码、对应表或检查编号无效")
		}
		prev.Key = key
		if err := prev.DeliveryProof(dir, key[2]); err != nil {
			return fmt.Errorf("第 %d 段的通过记录失效 %w", seg, err)
		}
	}
	return nil
}

// FinalProof is used at both user-visible delivery boundaries. A valid
// per-segment receipt must never suffice, even with the same candidate.
func (i Input) FinalProof(dir, code string, p agreement.Page) error {
	n := lastSegment(len(p.Segments))
	if len(i.Key) != 5 || i.Key[0] != task.Num(n) {
		return errors.New("分段工作还未完成整体核对")
	}
	if err := i.previous(dir, n); err != nil {
		return err
	}
	if err := i.DeliveryProof(dir, code); err != nil {
		return err
	}
	if n > 1 {
		r, ok, e := i.Prior(dir, "review")
		if e != nil {
			return e
		}
		if !ok || r.Book == nil || r.Book.Segment != n || r.Book.Page != p.Hash {
			return errors.New("整体核对与当前约定不符")
		}
		return coverage(p, r.Coverage, "")
	}
	return nil
}
