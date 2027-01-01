// Package report verifies what an investigator can claim. The investigator
// chooses the order of queries and tests, and cannot approve its own findings.
package report

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/task"
)

const (
	Confirmed = "confirmed_cause"
	Possible  = "probable_cause"
	Unknown   = "inconclusive"
	Healthy   = "no_fault"
	Answer    = "answer"
)

// Source is relative to a pinned repository snapshot or @ plus a frozen
// observation ID. The exact lines, including line boundaries, must agree.
type Proof struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
	Quote  string `json:"quote"`
	Shows  string `json:"shows"`
}
type Alternative struct {
	Cause   string `json:"cause"`
	Against string `json:"against"`
	Why     string `json:"why"`
}
type Finding struct {
	Question     string        `json:"question"`
	Conclusion   string        `json:"conclusion"`
	Outcome      string        `json:"outcome"`
	Evidence     []Proof       `json:"evidence"`
	Unknowns     string        `json:"unknowns"`
	Owner        string        `json:"owner"`
	Affected     string        `json:"affected"`
	Cause        string        `json:"cause"`
	Supports     []string      `json:"supports"`
	RuledOut     []Alternative `json:"ruled_out"`
	Missing      string        `json:"missing"`
	BlockedBy    string        `json:"blocked_by"`
	Next         string        `json:"next"`
	Final        string        `json:"final"`
	Process      string        `json:"process"`
	Telemetry    string        `json:"telemetry"`
	NormalSample string        `json:"normal_sample"`
	Mitigation   string        `json:"mitigation"`
	Tried        string        `json:"tried"`
}

type Evidence struct {
	ID, Tool, Query, From, To, At, Text, Problem string
	External                                     bool `json:",omitempty"`
}
type FileReader interface{ ReadFile(string) ([]byte, error) }
type Record struct {
	Question, Commit string
	Fault, Resolved  bool
	Facts            []Evidence
}

func (r Record) Digest() string { return agreement.Digest(string(task.JSON(r))) }
func (r Record) Fact(id string) (Evidence, bool) {
	for _, f := range r.Facts {
		if id == f.ID {
			return f, true
		}
	}
	return Evidence{}, false
}
func (r Record) observation(f Proof) (Evidence, bool) {
	if strings.HasPrefix(f.Source, "@") {
		return r.Fact(strings.TrimPrefix(f.Source, "@"))
	}
	return Evidence{}, false
}
func text(s string) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) != "" && len(s) <= 16<<10 && !strings.ContainsRune(s, 0)
}
func (r Record) Verify(p Proof, files FileReader) error {
	if !text(p.Source) || p.Start < 1 || p.End < p.Start || p.End-p.Start >= 128 || !text(p.Quote) || !text(p.Shows) {
		return errors.New("证据需要出处、行号、原文和说明")
	}
	var body string
	if strings.HasPrefix(p.Source, "@") {
		f, ok := r.observation(p)
		if !ok || f.Problem != "" {
			return errors.New("引用的现场没有取到")
		}
		body = f.Text
	} else {
		if files == nil || !fs.ValidPath(p.Source) || strings.HasPrefix(p.Source, ".fw/") {
			return errors.New("引用不是当前提交的文件")
		}
		b, e := files.ReadFile(p.Source)
		if e != nil {
			return errors.New("当前版本找不到这个文件")
		}
		body = string(b)
	}
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	if p.End > len(lines) || strings.Join(lines[p.Start-1:p.End], "\n") != p.Quote {
		return errors.New("请逐字引用当前版本指定行的完整原文")
	}
	return nil
}
func (r Record) Validate(x Finding, files FileReader) error {
	if !text(x.Question) || x.Question != r.Question || !text(x.Conclusion) || !text(x.Unknowns) || len(x.Evidence) == 0 || len(x.Evidence) > 80 || len(task.JSON(x)) > 512<<10 {
		return errors.New("问题要与原话相同，写明结论、证据和仍未弄清的地方")
	}
	evidence := map[string]Proof{}
	for i, p := range x.Evidence {
		if p.ID != "E"+task.Num(i+1) {
			return errors.New("证据按 E1、E2 连续编号")
		}
		if err := r.Verify(p, files); err != nil {
			return fmt.Errorf("%s %w", p.ID, err)
		}
		evidence[p.ID] = p
	}
	if !r.Fault {
		if x.Outcome != Answer {
			return errors.New("一般调查只交 answer")
		}
		return nil
	}
	if !text(x.Owner) || !text(x.Affected) || !slices.Contains([]string{"success", "failure", "unknown"}, x.Final) ||
		!slices.Contains([]string{"normal", "failed", "slow", "retry", "fallback", "unknown"}, x.Process) ||
		!slices.Contains([]string{"normal", "abnormal", "missing", "unknown"}, x.Telemetry) {
		return errors.New("故障要分别说明归属、影响、最终结果、过程和监控状态")
	}
	if x.NormalSample != "" || x.Telemetry == "normal" {
		f, ok := r.observation(evidence[x.NormalSample])
		if !ok || x.Telemetry != "normal" || !f.includesSample(evidence[x.NormalSample].Quote) {
			return errors.New("正常监控须指向实际时间窗内取到的正常样本，不能只引用恢复通知")
		}
	}
	if slices.ContainsFunc(r.Facts, func(f Evidence) bool { return f.Tool == "experiment" && f.Problem == "" }) && !text(x.Tried) {
		return errors.New("请记录副本试验的操作和所见")
	}
	var support []Proof
	for _, k := range x.Supports {
		v, ok := evidence[k]
		if !ok {
			return errors.New("支持原因的证据编号无效")
		}
		if f, ok := r.observation(v); ok && f.External {
			return errors.New("外部说法需要独立查证")
		}
		for _, prior := range support {
			if prior.Quote == v.Quote || prior.Source == v.Source && prior.Start <= v.End && v.Start <= prior.End {
				return errors.New("同一条证据不能重复计算")
			}
		}
		support = append(support, v)
	}
	for _, alt := range x.RuledOut {
		p, ok := evidence[alt.Against]
		if !ok || !text(alt.Cause) || strings.TrimSpace(alt.Cause) == strings.TrimSpace(x.Cause) || !text(alt.Why) {
			return errors.New("排除其他可能要注明证据编号和理由")
		}
		if f, ok := r.observation(p); ok && f.External {
			return errors.New("不能仅凭外部说法排除另一种可能")
		}
	}
	switch x.Outcome {
	case Confirmed:
		if !text(x.Cause) || len(support) < 2 || len(x.RuledOut) == 0 || x.Missing != "" || x.BlockedBy != "" {
			return errors.New("确认原因须有两条不同证据、排除其他可能且因果链没有缺口")
		}
	case Possible:
		if !text(x.Cause) || len(support) < 1 || !text(x.Missing) || !text(x.BlockedBy) || !text(x.Next) {
			return errors.New("可能原因要有支持证据，写明缺什么、为何拿不到和如何补齐")
		}
	case Unknown:
		if !text(x.BlockedBy) || !text(x.Next) {
			return errors.New("查不清时注明卡点和继续的条件")
		}
	case Healthy:
		if !text(x.Cause) || len(support) < 1 || x.Final != "success" || x.Process != "normal" || x.Telemetry != "normal" || x.BlockedBy != "" || x.Missing != "" {
			return errors.New("重试、兜底、失败、变慢或看不到正常数据时不能报没有故障")
		}
	default:
		return errors.New("故障结论不在四种允许的类型中")
	}
	return nil
}
func (r Record) Recovery(x Finding) string {
	if !r.Fault {
		return ""
	}
	if x.Telemetry == "normal" && x.NormalSample != "" {
		return "有正常监控样本"
	}
	if r.Resolved {
		return "收到恢复通知，尚未证实恢复"
	}
	return "尚未证实恢复"
}

// A successful final outcome is compatible with a degraded process.
// Keep the three observations independent on the panel and on the alert.
func (x Finding) StatusLine() string {
	final := map[string]string{"success": "最终成功", "failure": "最终失败"}
	process := map[string]string{"normal": "过程正常", "failed": "过程中出现失败", "slow": "过程中出现延迟", "retry": "过程中发生重试", "fallback": "过程中启用兜底"}
	telemetry := map[string]string{"normal": "监控数据正常", "abnormal": "监控数据异常", "missing": "缺少监控数据"}
	return strings.Join([]string{cmp.Or(final[x.Final], "最终结果未知"), cmp.Or(process[x.Process], "过程未知"), cmp.Or(telemetry[x.Telemetry], "监控状况未知")}, "，")
}

func (x Finding) Label() string {
	return map[string]string{Answer: "调查结论", Confirmed: "确认原因", Possible: "可能的原因", Unknown: "查不清", Healthy: "没有故障"}[x.Outcome]
}

type Check struct {
	ID     string `json:"id"`
	Valid  bool   `json:"valid"`
	Reason string `json:"reason"`
}
type Review struct {
	Supported bool    `json:"supported"`
	Reason    string  `json:"reason"`
	Evidence  []Check `json:"evidence"`
}

func (x Finding) Check(v Review) error {
	if !text(v.Reason) || len(v.Evidence) != len(x.Evidence) {
		return errors.New("复核要逐条覆盖证据和总的推断")
	}
	for i, check := range v.Evidence {
		if check.ID != x.Evidence[i].ID || !text(check.Reason) || !check.Valid && v.Supported {
			return errors.New("复核证据的编号、理由或总判断不一致")
		}
	}
	return nil
}
