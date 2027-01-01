package channel

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/issue"
	"github.com/ckanner/flywheel/internal/task"
)

type Rules struct {
	IssueStream        string      `json:"issue_stream,omitempty"`
	IssueStreamWhenOff string      `json:"issue_stream_when_off,omitempty"`
	Lark               *LarkRule   `json:"lark,omitempty"`
	Alerts             *AlertRule  `json:"alerts,omitempty"`
	Issues             []IssueRule `json:"issues,omitempty"`
}
type AlertRule struct {
	Repo      string `json:"repo"`
	Exclusive bool   `json:"exclusive"`
	Return    bool   `json:"return"`
}
type IssueRule struct {
	Slug   string   `json:"slug"`
	Repo   string   `json:"repo"`
	Login  string   `json:"login"`
	Labels []string `json:"labels,omitempty"`
}

// WithoutAlerts must never dial the combined endpoint, even to receive
// only issues. The dedicated reader uses its own URL and credential.
func (v Rules) WithoutAlerts() Rules {
	if v.Alerts != nil {
		v.Alerts = nil
		v.IssueStream = v.IssueStreamWhenOff
	}
	return v
}

func (v Rules) issue(slug string) *IssueRule {
	for i := range v.Issues {
		if strings.EqualFold(v.Issues[i].Slug, slug) {
			return &v.Issues[i]
		}
	}
	return nil
}
func repository(v string) bool {
	return filepath.IsAbs(v) && v != "/" && filepath.Clean(v) == v && !strings.ContainsAny(v, "\n\r\x00")
}
func Load(home string) (Rules, error) {
	var v Rules
	b, e := evidence.Read(home, "channels.json", 64<<10)
	if e != nil {
		return v, e
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if task.DecodeInput(b, &v) != nil || dec.Decode(&v) != nil {
		return v, errors.New("请检查 channels.json 的格式和字段")
	}
	if v.Lark != nil {
		if e = v.Lark.validate(); e != nil {
			return v, e
		}
	}
	if v.IssueStreamWhenOff != "" {
		_, err := (IssueStream{URL: v.IssueStreamWhenOff}).endpoint()
		if v.Alerts == nil || len(v.Issues) == 0 || err != nil {
			return v, errors.New("issue_stream_when_off 仅用于同时配置告警和 issue 时的独立 issue 接收地址")
		}
	}
	if v.IssueStream != "" && (len(v.Issues) == 0 || v.Alerts != nil) {
		return v, errors.New("issue_stream 只适用于单独接收 issue 的中枢连接")
	}
	if v.Lark == nil && v.Alerts == nil && len(v.Issues) == 0 {
		return v, errors.New("没有启用的渠道")
	}
	if a := v.Alerts; a != nil && (!repository(a.Repo) || !a.Exclusive || !a.Return) {
		return v, errors.New("自动接告警要配置项目，确认由飞轮独占接收并允许回写原卡片")
	}
	seen := map[string]bool{}
	for _, r := range v.Issues {
		slug := strings.ToLower(r.Slug)
		ref, e := issue.Parse("https://github.com/" + slug + "/issues/1")
		if !incomingString(r.Login) || e != nil || ref.Slug() != slug || seen[slug] || !repository(r.Repo) {
			return v, errors.New("请核对 issue 对应的仓库、项目和本人账号")
		}
		for _, l := range r.Labels {
			if !incomingString(l) {
				return v, errors.New("标签无效")
			}
		}
		seen[slug] = true
	}
	return v, nil
}
