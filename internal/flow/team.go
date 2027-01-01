package flow

import (
	"errors"
	"slices"

	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

// A rotation grant covers one provider hold. Client executables can only come
// from private preferences and never from a client answer or the control wire.
func Rotate(c task.Spec, cfg seat.Config, b task.Blocked, writer, reader task.Client, level string) (task.Build, error) {
	build := c.Build()
	var team task.Team
	if c.Team != nil {
		team = *c.Team
	}
	plan := b.Stage == "plan" || b.Stage == "draft"
	active := team.Code
	if plan {
		active = team.Plan
	}
	pair := task.Pair{Writer: writer, Reviewer: reader, Authors: []string{writer.Door}}
	if active != nil {
		pair = *active
		pair.Authors = slices.Clone(pair.Authors)
	}
	if !pair.Valid(writer) {
		return build, errors.New("作者与评审的记录不完整")
	}
	changeWriter := b.Stage == "dev" || b.Stage == "plan"
	switch b.Stage {
	case "dev", "plan":
		if pair.Writer.Door != b.Door {
			return build, errors.New("原作者已经换家")
		}
		next := "claude"
		if b.Door == "claude" {
			next = "codex"
		}
		var w task.Client
		if plan {
			w = cfg.Select("claude", "claude-opus-5-5", "high")
			if next == "codex" {
				w = cfg.Select("codex", "gpt-6.3-astra", "high")
			}
			w.QuietPlan = pair.Writer.QuietPlan
		} else {
			var err error
			w, _, err = cfg.Pair(level, next)
			if err != nil {
				return build, err
			}
			w.CaptureHooks = pair.Writer.CaptureHooks
		}
		pair.Writer = w
		if !slices.Contains(pair.Authors, w.Door) {
			pair.Authors = append(pair.Authors, w.Door)
		}
	case "review", "appeal", "draft":
		if pair.Reviewer.Door != b.Door {
			return build, errors.New("评审已经换家")
		}
	default:
		return build, errors.New("当前步骤需要等原客户端恢复")
	}
	if !changeWriter || slices.Contains(pair.Authors, pair.Reviewer.Door) {
		pair.Reviewer = task.Client{}
		for _, v := range []task.Client{cfg.Select("codex", "gpt-6.2-sol", "high"), cfg.Select("claude", "claude-opus-5-5", "high"), cfg.Select("agy", "gemini-4-carbon-high", "")} {
			if v.Door != b.Door && !slices.Contains(pair.Authors, v.Door) {
				pair.Reviewer = v
				break
			}
		}
	}
	if !pair.Valid(writer) {
		return build, errors.New("没有未参与撰写的独立评审，请等原评审恢复")
	}
	if plan {
		team.Plan = &pair
	} else {
		team.Code = &pair
	}
	build.Team = &team
	return build, nil
}
