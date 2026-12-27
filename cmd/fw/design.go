package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/ckanner/flywheel/internal/design"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/task"
)

func designEntry(a []string) error {
	if len(a) == 3 && a[0] == "bind" {
		return archiveAction([]string{"attach-design", a[1], a[2]})
	}
	task.Init("ctl", "design")
	var b design.Bundle
	var e error
	switch {
	case len(a) == 2 && a[0] == "show":
		b, e = design.Load(task.Home, a[1])
	case len(a) >= 2 && a[0] == "import" && (len(a) == 2 || len(a) == 3 && a[2] == "--keep-style"):
		b, e = design.Import(task.Home, a[1], len(a) == 3)
	default:
		return errors.New("用法 fw design import 目录 [--keep-style]、fw design show 稿号 或 fw design bind 任务号 稿号")
	}
	if e != nil {
		return e
	}
	fmt.Println(string(task.JSON(map[string]any{"id": b.ID(), "manifest": b.Manifest, "missing": b.Missing(), "keepStyle": b.KeepStyle, "assets": b.Root(task.Home), "reviewer": b.Reviewer()})))
	return nil
}
func bindArt(id string) error {
	p, e := readPublished()
	if e != nil {
		return e
	}
	if !p.Planning() || p.Stopped || p.Plan.Phase != task.Chatting && p.Plan.Phase != task.PlanHeld {
		return errors.New("只能在讨论草稿时绑定设计稿")
	}
	spec := task.OptionalSpec()
	spec.Activate(p.CurrentBuild)
	b, e := flow.LoadBrief(task.Home, task.ID, spec)
	if e != nil {
		return e
	}
	if e = b.BindDesign(task.Home, id); e != nil {
		return e
	}
	fmt.Println("已绑定。在规划会话说明要使用 .fw/design-" + id + "/design.json")
	return nil
}
func designSections(p *panel.Page, x *design.Signed) {
	if x == nil {
		return
	}
	m := x.Bundle.Manifest
	info := panel.Section{Title: "设计稿 · " + m.Source}
	info.Rows = append(info.Rows, panel.Row{Text: x.Bundle.ID(), Note: "核对原件用 fw design show " + x.Bundle.ID()}, panel.Row{Text: m.Audience, Note: m.Goal})
	if m.Entry != "" {
		info.Rows = append(info.Rows, panel.Row{Text: "原型入口　" + m.Entry, Note: "请先核对来源和原件"})
	}
	if m.Rules != "" {
		info.Rows = append(info.Rows, panel.Row{Text: m.Rules, Note: "样板页 " + strings.Join(m.Samples, "、")})
	}
	if v := x.Bundle.Missing(); len(v) > 0 {
		info.Rows = append(info.Rows, panel.Row{Text: "沿用现有样式　" + strings.Join(v, "、")})
	}
	for _, s := range x.Captions() {
		info.Rows = append(info.Rows, panel.Row{Text: s})
	}
	for _, a := range x.Choice.Compare {
		info.Rows = append(info.Rows, panel.Row{Text: a.Step + " 对照 " + a.Page + " " + a.State, Note: x.Reference(a.Step)})
	}
	notes := panel.Section{Title: "独立审稿 · " + x.Sheet.Reviewer, RightSide: true}
	for _, n := range x.Sheet.Critique.Pages {
		notes.Rows = append(notes.Rows, panel.Row{Text: n.ID + " 交互　" + n.Interaction}, panel.Row{Text: "文案　" + n.Copy, Note: "接口　" + n.API})
	}
	issues := x.Sheet.Issues()
	for _, d := range x.Choice.Responses {
		notes.Rows = append(notes.Rows, panel.Row{Text: d.Issue + " " + issues[d.Issue], Note: d.Decision + " · " + d.Reason})
	}
	p.Sections = append(p.Sections, info, notes)
}
