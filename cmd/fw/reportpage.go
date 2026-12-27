package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/task"
)

func showStudyReport(p *panel.Page, dir string, u *task.Investigation) error {
	x, e := flow.LoadPaper(dir, u.Paper)
	if e != nil {
		return e
	}
	r, e := flow.LoadScene(dir, x.Snapshot)
	if e != nil {
		return e
	}
	v := x.Answer
	title := fmt.Sprintf("第 %d 版 · %s", x.Version, v.Label())
	if u.Phase == task.Settled {
		title += " · 定稿"
	} else if u.Offered() {
		title += " · 初步，未复核"
	} else {
		title += " · 旧结论，已失效"
	}
	p.Sections = append(p.Sections, textSection(title, v.Conclusion))
	if r.Fault {
		p.Sections = append(p.Sections, textSection("影响和原因", strings.Join([]string{"归属　" + v.Owner, "影响　" + v.Affected, v.Cause,
			"最终　" + v.Final + "　过程　" + v.Process + "　监控　" + v.Telemetry, r.Recovery(v)}, "\n")))
	}
	for _, q := range v.Evidence {
		label := fmt.Sprintf("%s　%s　%d–%d", q.ID, q.Source, q.Start, q.End)
		p.Sections = append(p.Sections, panel.Section{Title: label, RightSide: true, Rows: []panel.Row{{Text: q.Shows, Note: q.Quote}}})
	}
	for _, alt := range v.RuledOut {
		p.Sections = append(p.Sections, textSection("排除　"+alt.Cause, alt.Against+" "+alt.Why))
	}
	p.Sections = append(p.Sections, textSection("未知和下一步", strings.Join([]string{v.Unknowns, v.Missing, v.BlockedBy, v.Next, v.Tried}, "\n")))
	if v.Mitigation != "" {
		p.Sections = append(p.Sections, textSection("止血建议 · 未执行", v.Mitigation))
	}
	if u.Judgment != "" {
		review, e := flow.LoadJudgment(dir, u.Judgment)
		if e != nil {
			return e
		}
		if review.Paper != x.ID() {
			return errors.New("复核与报告版本不同")
		}
		note := textSection("独立复核 · "+review.Reader, review.Review.Reason)
		for _, f := range review.Review.Evidence {
			note.Rows = append(note.Rows, panel.Row{Text: f.ID, Note: f.Reason})
		}
		p.Sections = append(p.Sections, note)
	}
	return nil
}
func describeStudy(s published, spec task.Spec) livePage {
	v := livePage{bindings: map[string][]string{}}
	v.Inputs = map[string]string{}
	v.Confirm = map[string]string{"x": "停止这次调查？", "c": "带着本版报告开始规划修复？"}
	v.Version = pageVersion(task.Instance(), spec.Version(), s.State)
	p, q, u := &v.Page, spec.Inquiry, s.Study
	p.ID, p.Title, p.Tag, p.Status, p.Detail = task.ID, spec.Name, "弄清楚", s.Line, "只读 · "+shortCode(q.Commit)
	p.State = panel.Working
	p.Now = []panel.Row{{Text: q.Request}}
	state, k := "working", ""
	if u != nil {
		if u.Paper != "" {
			p.Full = true
			if e := showStudyReport(p, task.Dir, u); e != nil {
				v.fault(e.Error())
				return v
			}
		}
		if u.Feedback != "" {
			p.Sections = append(p.Sections, textSection("待核实", u.Feedback))
		}
		if u.Snapshot != "" {
			v.button("e", "证据", "drawer", "e")
		}
	}
	switch {
	case s.Stopped:
		state, p.State = "idle", panel.Paused
	case s.Service != nil:
		state, k = v.showFailure(s.Service)
	case s.Gate.Quota:
		state, k, p.State = "blocked", "auth", panel.Quota
		v.button("p", "额度已恢复", "quota", "back")
	case s.Gate.Paused || len(s.Held) > 0:
		state, k, p.State = "blocked", "question", panel.Paused
		v.button("p", "继续", "resume")
	case u != nil && (u.Phase == task.Interrupted || u.Phase == task.Unreviewed):
		state, k, p.State = "blocked", "question", panel.Returned
		id := studyKey(u)
		v.button("r", "接着查", "retry-study", id, "resume")
		v.button("n", "重开", "retry-study", id, "fresh")
	case s.FinishedStudy():
		state, p.State = "done", panel.Delivered
	default:
		v.button("p", "暂停", "pause")
		v.more("f", "换一种", "pick")
	}
	if !s.Stopped {
		if u.Offered() && s.Service == nil && !s.Gate.Paused && len(s.Held) == 0 {
			v.button("c", "接着修", "repair", u.Paper)
		}
		if u != nil {
			v.button("i", "补充", "follow")
			v.Inputs["i"] = "补充要查的问题"
		}
		v.button("l", "日志", "drawer", "l")
		v.button("z", "放大", "zoom")
		v.button("x", "停止", "stop")
	}
	v.Status = host.ProgramStatus(state, k, p.Status, -1)
	return v
}
func (d *dashboard) repair(ctx context.Context, p published, key string) (string, error) {
	if p.Stopped || !p.Study.Offered() || key != p.Study.Paper {
		return "", errOldPanel
	}
	next := "F" + task.Token()[:16]
	if err := host.Load().Picker(ctx, d.spec.Main, "start", next, "--repo", d.spec.Main, "--from-report", task.ID, "--revision", key, "--request", "按本版调查结论规划修复"); err != nil {
		return "", err
	}
	return "已开规划 " + next, nil
}
