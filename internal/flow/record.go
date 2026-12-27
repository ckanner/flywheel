package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/converge"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/exercise"
	"github.com/ckanner/flywheel/internal/task"
)

// Keep large receipts out of events. A matching event retains their digest and
// the exact trees needed for subsequent reviews, appeals and delivery.
type Record struct {
	Coverage                    []Fulfillment    `json:",omitempty"`
	Trial                       *exercise.Report `json:",omitempty"`
	Fault                       *task.Failure    `json:",omitempty"`
	Objection                   string           `json:",omitempty"`
	Stage, Order, Instance, Key string
	Hold                        string                 `json:",omitempty"`
	Checks                      *evidence.Checks       `json:",omitempty"`
	Book                        *evidence.Book         `json:",omitempty"`
	Review                      *converge.ReviewResult `json:",omitempty"`
	Matrix                      []Verdict              `json:",omitempty"`
	Calls                       []Call                 `json:",omitempty"`
	Proof, Why                  string                 `json:",omitempty"`
	Kept                        *bool                  `json:",omitempty"`
}
type Call struct {
	Role                         string `json:",omitempty"`
	Session, Door, Model, Effort string
	Usage                        json.RawMessage
	MS                           int64
}
type Verdict struct {
	ID         string `json:"id"`
	Conclusion string `json:"conclusion"`
	Where      string `json:"where"`
}

func Begin(i Input) Record {
	return Record{Stage: i.Stage, Order: i.Order, Instance: i.Instance, Key: i.Identity()}
}
func (r Record) Valid(i Input) error {
	if !i.Valid() || r.Instance != i.Instance || r.Stage != i.Stage || r.Order != i.Order || r.Key != i.Identity() {
		return errors.New("收据与登记的任务、约定、检查号或代码不符")
	}
	if r.Hold != "" {
		return nil
	}
	switch r.Stage {
	case "check":
		if r.Checks != nil && r.Checks.Items != nil && r.Book == nil {
			return nil
		}
	case "integrate":
		if r.Checks == nil || r.Checks.Items == nil || len(r.Checks.Fails) > 0 || r.Book == nil || r.Book.Ledger == nil || !r.Book.Ledger.Passed() {
			break
		}
		fallthrough
	case "review":
		if r.Review != nil && !r.Review.Returned && r.Review.Error == "" && len(r.Review.Unverifiable) == 0 && r.Book != nil && r.Book.Ledger != nil && r.Book.Candidate == i.Key[2] && len(r.Calls) > 0 && len(r.Matrix) > 0 {
			return nil
		}
	case "verify":
		if slices.Contains([]string{"成立", "不成立", "核对不了"}, r.Proof) {
			return nil
		}
	case "appeal":
		if r.Kept != nil && r.Book != nil && r.Book.Ledger != nil && len(r.Calls) > 0 {
			return nil
		}
	}
	return fmt.Errorf("%s 收据缺失或不完整", r.Stage)
}
func (r Record) Save(dir string, i Input) error {
	if err := r.Valid(i); err != nil {
		return err
	}
	return writeOnce(dir, "receipt.json", task.JSON(r))
}
func (r Record) certificate(dir, sha string) task.Certificate {
	cert := task.Certificate{Calls: len(r.Calls), Stage: r.Stage, Order: r.Order, Instance: r.Instance, Key: r.Key, Dir: dir, SHA: sha}
	if r.Book != nil {
		cert.Pins = append(cert.Pins, r.Book.Candidate)
		for _, e := range r.Book.Ledger.Open() {
			if reg, ok := r.Book.Regressions[e.ID]; ok {
				cert.Pins = append(cert.Pins, reg.Tree)
			}
		}
		slices.Sort(cert.Pins)
		cert.Pins = slices.Compact(cert.Pins)
	}
	return cert
}
func read(dir, rel string) (Record, string, error) {
	var r Record
	if !fs.ValidPath(rel) || !strings.HasPrefix(rel, "rounds/") || !strings.HasSuffix(rel, "/out") {
		return r, "", errors.New("收据路径无效")
	}
	raw, err := evidence.Read(dir, rel+"/receipt.json", task.JSONLimit)
	if err != nil {
		return r, "", err
	}
	if err = json.Unmarshal(raw, &r); err != nil {
		return r, "", err
	}
	if r.Trial != nil && r.Hold == "" {
		if err = r.Trial.Validate(filepath.Join(dir, rel, "proof")); err != nil {
			return r, "", err
		}
	}
	return r, agreement.Digest(string(raw)), nil
}
func Inspect(dir, out string, i Input) (Record, task.Certificate, error) {
	var empty task.Certificate
	rel, e := filepath.Rel(dir, out)
	if e != nil {
		return Record{}, empty, e
	}
	r, sha, e := read(dir, rel)
	if e != nil {
		return r, empty, e
	}
	if e = r.Valid(i); e != nil || r.Hold != "" {
		return r, empty, e
	}
	return r, r.certificate(rel, sha), nil
}
func Restore(dir string, c task.Certificate) (Record, error) {
	r, sha, e := read(dir, c.Dir)
	if e != nil {
		return r, e
	}
	if !hashID(sha) || sha != c.SHA || r.Instance != c.Instance || r.Order != c.Order || r.Stage != c.Stage || r.Key != c.Key || r.Hold != "" {
		return Record{}, errors.New("已采用的收据被替换或内容不符")
	}
	return r, nil
}
func (i Input) Prior(dir, stage string) (Record, bool, error) {
	c, ok := i.Reports[i.Slot(stage)]
	if !ok {
		return Record{}, false, nil
	}
	if c.Instance != i.Instance || c.Stage != stage && !(stage == "review" && c.Stage == "appeal") || c.Order != i.Order || !strings.HasPrefix(c.Key, i.Key[0]+"/"+i.Key[1]+"/") {
		return Record{}, false, errors.New("上次结果不属于这段约定")
	}
	r, e := Restore(dir, c)
	return r, true, e
}
func (r Record) Failures() []evidence.Failure {
	out := r.gaps()
	if r.Trial != nil {
		out = append(out, r.Trial.Failed()...)
	}
	if r.Checks != nil {
		out = append(out, r.Checks.Fails...)
	}
	if r.Book != nil {
		for _, e := range r.Book.Ledger.Open() {
			text := e.Finding.Fix + "，证据 " + string(task.JSON(e.Finding.Evidence))
			if e.Latest != nil {
				text += "\n本轮还缺 " + e.Latest.Unresolved + " " + e.Latest.Reason + " " + string(task.JSON(e.Latest.Evidence))
			}
			if e.ReproKept && e.Finding.Repro != nil {
				text += "\n保留下面的回归测试，修好实现后重跑 " + string(task.JSON(e.Finding.Repro))
			}
			if e.Mutation != nil {
				text += "\n测试未能发现这个改动 " + string(task.JSON(e.Mutation))
			}
			out = append(out, evidence.Failure{ID: e.ID, Text: text})
		}
	}
	return out
}
