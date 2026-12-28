package main

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/task"
)

func (d *dashboard) view(p published) livePage {
	spec := d.spec
	spec.Activate(p.CurrentBuild)
	if spec.Inquiry != nil && spec.Inquiry.Study != nil {
		v := describeStudy(p, spec)
		d.issueButtons(&v, p)
		return v
	}
	if spec.Inquiry != nil {
		return describeInquiry(p, spec)
	}
	if p.Planning() {
		b, e := flow.LoadBrief(task.Home, task.ID, spec)
		task.Check(e)
		return describePlan(p, spec, b, task.ID, task.Instance())
	}
	o, e := flow.Load(task.Home, task.ID, spec)
	task.Check(e)
	page, e := o.Page()
	task.Check(e)
	v := describePage(p, spec, o, page, task.ID, task.Instance())
	if p.Gate.Done && !p.Stopped && p.Usage != nil && len(p.Usage.Corrections) > 0 {
		v.lessons(p.State, o)
	}
	d.showNotes(&v, o, p.State)
	if o.Examiners != nil && (p.Stage == "review" || p.Stage == "integrate") {
		if _, e := flow.LiveWindow(task.Dir, task.Instance()); e == nil {
			v.Page.Status = "等 Codex 桌面端实际操作"
			v.Page.Detail = "在另一个终端取本次入口　FW_HOME=" + task.ShellArg(task.Home) + " fw capture " + task.ShellArg(task.ID)
			v.Status = host.ProgramStatus("blocked", "question", v.Page.Status, -1)
		}
	}
	return v
}
func (v *livePage) selectValue(key, label, value string, options []string, args ...string) {
	if v.Options == nil {
		v.Options = map[string][]string{}
	}
	v.Options[key] = options
	note := "按 " + key + " 选择"
	if i := slices.Index(options, value); i > 0 {
		v.Options[key] = slices.Concat(options[i:], options[:i])
	}
	v.Page.Choices = append(v.Page.Choices, panel.Row{Key: key, Text: label, Right: value, Note: note})
	v.bindings[key] = args
}

func describePlan(s published, spec task.Spec, b flow.Brief, id, instance string) livePage {
	v := livePage{bindings: map[string][]string{}}
	v.Version = pageVersion(instance, spec.Version(), s.State)
	v.Inputs = map[string]string{}
	v.Confirm = map[string]string{"x": "停止任务并关闭相关会话？", "a": "批准这一版约定并开始开发？"}
	p, q := &v.Page, s.Plan
	if spec.Team != nil && spec.Team.Plan != nil {
		p.Sections = append(p.Sections, assignmentRow(*spec.Team.Plan))
	}
	p.ID, p.Title, p.Tag, p.Step, p.Status = id, spec.Name, "聊约定", 1, s.Line
	p.Detail, p.State = cmp.Or(q.Problem, "正在查看项目，随时可以补充需求"), panel.Talking
	p.Hint = cmp.Or(s.Warning, s.PlanWarning)
	state, kind := "working", ""
	if s.Stopped {
		p.State = panel.Paused
		v.Status = host.ProgramStatus("idle", "", s.Line, -1)
		return v
	}
	switch {
	case s.Service != nil:
		state, kind = v.showFailure(s.Service, spec.Limits)
	case s.Gate.Paused || len(s.Held) > 0 || s.Problem != "" || s.Mailbox != "":
		state, kind, p.State = "blocked", "question", panel.Paused
		if slices.Contains(s.Held, "plan") {
			v.button("o", "重开规划", "reopen", "plan")
		}
		v.button("p", "继续", "resume")
	case s.Gate.Quota:
		state, kind, p.State = "blocked", "auth", panel.Quota
		v.button("p", "额度已恢复", "quota", "back")
	case q.Phase == task.PlanReview || q.Phase == task.PlanInstalling:
		p.Step, p.State = 2, panel.Working
		p.Detail = fmt.Sprintf("第 %d 次送审 · %s", q.Round, shortCode(q.Version))
		v.button("p", "暂停", "pause")
	case q.Phase == task.PlanManaging:
		state, kind = v.board(s, id, instance)
		if q.Board.Finished {
			v.Status = host.ProgramStatus(state, kind, p.Status, -1)
			return v
		}
	case q.Phase == task.PlanWaiting:
		state, kind, p.Step, p.State, p.Full = "blocked", "permission", 2, panel.Waiting, true
		r, e := flow.ReadPlanReport(task.Dir, q.Report)
		task.Check(e)
		o, e := flow.Proposed(task.Home, id, q.ChoiceID)
		task.Check(e)
		page, e := agreement.Parse(o.Raw)
		task.Check(e)
		if spec.Team != nil && spec.Team.Code != nil {
			o.Developer, o.Reviewer = spec.Writer(), spec.CodeReader(o.Reviewer)
		}
		approvalPage(&v, q, o, page, r)
		v.offerPreview(o, true)
		v.button("r", "退回补充", "revise", q.Report)
		v.Inputs["r"] = "哪里需要补充"
		v.more("p", "暂停", "pause")
	default:
		if q.Version != "" {
			v.button("s", "送审", "submit", q.Version)
			switch {
			case q.Turn != "":
				p.Actions[0].Disabled = "规划会话还在工作"
			case q.Problem != "":
				p.State = panel.Returned
			default:
				p.Detail = "已写好草稿，继续聊或按 s 送审"
			}
			if d, e := b.ReadDraft(); e == nil && d.Digest() == q.Version {
				p.Sections = append(p.Sections, textSection("草稿", d.Raw))
			}
		}
		if q.Phase == task.PlanHeld {
			p.State, state = panel.Broken, "error"
			p.Detail = q.Problem
			if q.Version != "" {
				p.Actions[0].Text = "重新送审"
			}
		}
		if q.Feedback != "" {
			p.Sections = append(p.Sections, textSection("待补充", q.Feedback))
		}
		v.button("p", "暂停", "pause")
	}
	v.button("z", "放大", "zoom")
	v.button("?", "更多")
	viewKeys(&v, false)
	if !s.Gate.Paused && s.Service == nil && b.Previous == "" && !s.Stopped && q.Phase != task.PlanInstalling {
		v.more("f", "换一种", "pick")
	}
	v.more("y", "跳到规划会话", "chat")
	v.more("x", "停止", "stop")
	v.Status = host.ProgramStatus(state, kind, p.Status, -1)
	return v
}

func textSection(title, raw string) panel.Section {
	s := panel.Section{Title: title}
	for _, ln := range strings.Split(raw, "\n") {
		if strings.TrimSpace(ln) != "" {
			s.Rows = append(s.Rows, panel.Row{Text: ln})
		}
	}
	return s
}
func approvalPage(v *livePage, q *task.PlanState, o flow.Order, page agreement.Page, r flow.PlanReport) {
	p := &v.Page
	p.Title = page.Title
	p.Tag = "批准 · " + page.Size
	if x := o.Compared; x != nil {
		p.Sections = append(p.Sections, textSection("另一稿 · "+x.Second.Model, x.Second.Option.Approach+"\n"+strings.Join(x.Second.Option.Delivery, "\n")+"\n风险 "+strings.Join(x.Second.Option.Risks, "，")+"\n验收 "+strings.Join(x.Second.Option.Checks, "，")), textSection("取舍 · "+x.Decision.Choice, x.Decision.Tradeoff))
	} else if page.NoSecond != "" {
		p.Sections = append(p.Sections, textSection("不出另一稿", page.NoSecond))
	}
	p.Detail = fmt.Sprintf("第 %d 次送审 · %s · %s → %s", q.Round, shortCode(q.Version), o.Project.Git.From, o.Target)
	measured := panel.Section{Title: "开工前测量"}
	for _, a := range page.Criteria {
		if a.Kind != agreement.Check || a.Expect != agreement.Metric {
			continue
		}
		command, _ := o.Project.Lookup(a.Text)
		t, m := command.Metric, o.Before.Observed[a.ID]
		if t == nil {
			continue
		}
		row := panel.Row{Text: fmt.Sprintf("%s 目标 %s %g · %d 次均值 %g · 波动 %g", a.ID, t.Relation, t.Threshold, t.Samples, m.Mean, m.Spread)}
		if g := m.Grade; g != nil {
			row.Note = fmt.Sprintf("题集 %s · 公开 %d 题，保留 %d 题，红线 %s", shortCode(g.ID), len(g.Visible), g.Count-len(g.Visible), cmp.Or(strings.Join(g.Required, "、"), "无"))
		}
		measured.Rows = append(measured.Rows, row)
	}
	if len(measured.Rows) > 0 {
		p.Sections = append(p.Sections, measured)
	}
	questions := panel.Section{Title: "开工前检查"}
	var missing []string
	for _, f := range o.Before.Questions {
		value := q.Choices[f.ID]
		if value == "" {
			missing = append(missing, f.ID)
		}
		options := []string{evidence.Fix}
		if slices.ContainsFunc(page.Criteria, func(a agreement.Criterion) bool { return a.ID == f.ID && o.Before.CanLeave(a) }) {
			options = append(options, evidence.Leave)
		}
		if len(o.Before.Questions) <= 9 && len(v.Page.Choices) < 9 || value == "" && len(v.Page.Choices) < 9 {
			v.selectValue(strconv.Itoa(len(v.Page.Choices)+1), f.ID+" "+f.Text, cmp.Or(value, "未选"), options, "baseline", q.Report, f.ID)
		}
		questions.Rows = append(questions.Rows, panel.Row{Text: f.ID + " " + f.Text, Note: o.Before.Observed[f.ID].Detail, Right: cmp.Or(value, "未选")})
	}
	if len(questions.Rows) > 0 {
		p.Sections = append(p.Sections, questions)
	}
	if o.Version == 1 && page.Output == "代码" {
		v.selectValue("t", "开发难度", cmp.Or(q.Level, page.Difficulty), []string{"日常", "默认", "难"}, "tier", q.Report)
	} else if o.Version > 1 && o.Map == nil {
		diff := panel.Section{Title: fmt.Sprintf("第 %d 版改动", o.Version)}
		for _, x := range o.Changes {
			diff.Rows = append(diff.Rows, panel.Row{Text: x.From + " " + x.How, Right: x.To})
		}
		p.Sections = append(p.Sections, diff)
	}
	p.Sections = append(p.Sections, textSection("本次约定", o.Raw))
	checks := panel.Section{Title: "约定评审", RightSide: true}
	for _, x := range r.Answer.Rows {
		checks.Rows = append(checks.Rows, panel.Row{Text: x.Item + " " + x.Why, Note: x.Quote, State: panel.Verified})
	}
	for _, x := range r.Answer.Advice {
		checks.Rows = append(checks.Rows, panel.Row{Text: "建议 " + x})
	}
	p.Sections = append(p.Sections, checks)
	if src := o.FromReport; src != nil {
		status := "独立复核通过"
		if src.Preliminary {
			status = "开题时原因还没复核，先确认依据"
		}
		if src.Possible {
			status += " · 可能的原因，必须独立复现"
		}
		p.Sections = append(p.Sections, textSection(fmt.Sprintf("调查 %s · 第 %d 版", src.Task, src.Version), status+"\n"+src.Paper+"\n"+src.Issue))
	}
	designSections(p, o.Design)
	if o.Map != nil {
		m := o.Map
		p.Detail = fmt.Sprintf("总图第 %d 版 · %d 块 · 第一块单独复查起点", o.Version, len(m.Blocks))
		p.Sections = append(p.Sections, textSection("总图 · "+m.Goal, m.Why+"\n接口 "+strings.Join(m.Interfaces, "、")))
		for _, x := range m.Blocks {
			p.Sections = append(p.Sections, textSection(x.ID+" "+x.Title+" · "+x.Repo, strings.Join(x.Requirements, "、")+" · 等 "+cmp.Or(strings.Join(x.After, "、"), "无")+" · "+map[string]string{"merge": "合并", "design": "签收", "observe": fmt.Sprintf("合并后观察 %d 天 %s", x.Days, x.What)}[x.Completion]))
		}
		if o.SplitFrom != "" {
			moved := panel.Section{Title: "已有改动 · " + shortCode(o.SplitFrom)}
			for _, x := range m.Allocations {
				moved.Rows = append(moved.Rows, panel.Row{Text: x.Path, Right: x.Block})
			}
			p.Sections = append(p.Sections, moved)
		}
		if len(r.MapChanges) > 0 {
			p.Sections = append(p.Sections, textSection("本次变更", strings.Join(r.MapChanges, "\n")))
		}
		p.Sections = append(p.Sections, textSection("第一块", m.First))
		for _, id := range m.Excluded {
			p.Sections = append(p.Sections, textSection("提议不做 "+id, cmp.Or(q.Choices[id], "待确认")))
			if q.Choices[id] == "" && len(p.Choices) < 9 {
				v.selectValue(strconv.Itoa(len(p.Choices)+1), id+" 不做", "未选", []string{"不做"}, "exclude", q.Report, id)
			}
		}
		v.Confirm["a"] = "确认各块依赖和分工？"
		label := "批准总图"
		if o.Version == 1 {
			label = "批准总图及首块"
			v.Confirm["a"] = "首块原约定复审通过且基线无待选时，直接开工？"
		}
		v.button("a", label, "approve", q.Report)
		if err := m.Confirm(q.Choices); err != nil {
			p.Actions[0].Disabled = err.Error()
		} else if q.Turn != "" {
			p.Actions[0].Disabled = "规划会话正在工作"
		}
		return
	}
	if page.Output == "设计稿" {
		p.Tag = "签收设计稿"
		p.Detail = "只签收这版稿件，结束后可凭稿号继续做"
		v.button("a", "签收", "approve", q.Report)
		if q.Turn != "" {
			p.Actions[0].Disabled = "规划会话正在工作"
		}
		return
	}
	team := panel.Section{Title: "开工以后", RightSide: true}
	for _, x := range []struct {
		title string
		c     task.Client
	}{{"开发", o.Developer}, {"评审", o.Reviewer}} {
		team.Rows = append(team.Rows, panel.Row{Text: x.title + " · " + x.c.Door, Note: x.c.Model + " " + x.c.Effort})
	}
	next := "没有更高档，停下来等你"
	if !o.Developer.AtTop() && o.Developer.Native {
		next = o.Developer.NextModel + " " + o.Developer.NextEffort + " · 新会话"
	}
	team.Rows = append(team.Rows, panel.Row{Text: "没进展时", Note: next})
	p.Sections = append(p.Sections, team)
	v.button("a", "批准", "approve", q.Report)
	if len(missing) > 0 {
		p.Actions[0].Disabled = "还没选完 " + strings.Join(missing, "、")
	} else if q.Turn != "" {
		p.Actions[0].Disabled = "规划会话还在工作"
	}
	p.Hint = cmp.Or(q.Problem, p.Hint)
}
