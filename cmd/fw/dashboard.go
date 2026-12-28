package main

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/task"
)

func (v *livePage) button(key, label string, args ...string) {
	v.Page.Actions = append(v.Page.Actions, panel.Button{Key: key, Text: label})
	if len(args) > 0 {
		v.bindings[key] = args
	}
}
func (v *livePage) more(key, label string, args ...string) {
	v.More = append(v.More, panel.Button{Key: key, Text: label})
	v.bindings[key] = args
}
func (v *livePage) choice(key, text, note string, chosen bool, args ...string) {
	r := panel.Row{Key: key, Text: text, Note: note, Selected: chosen}
	if chosen {
		r.Right = "推荐"
	}
	v.Page.Choices = append(v.Page.Choices, r)
	v.bindings[key] = args
}
func (v *livePage) resumeButton(label string, b *task.Blocked, limits *task.Limits) {
	if b != nil && b.Kind == task.Budget {
		label = renewBudgetLabel
		v.Confirm["p"] = budgetPrompt(limits)
	}
	v.button("p", label, "resume")
}

func (v *livePage) fault(why string, b *task.Blocked, limits *task.Limits) {
	v.Page.Status, v.Page.Detail, v.Page.State = "裁判已停，请检查", why, panel.Broken
	v.Page.Choices, v.Page.Actions, v.More, v.Page.Now = nil, nil, nil, nil
	v.bindings = map[string][]string{}
	v.resumeButton("重试", b, limits)
	v.button("x", "停止", "stop")
	v.Status = host.ProgramStatus("error", "", why, -1)
}
func (v *livePage) waitFor(s *task.State, o flow.Order, page agreement.Page) string {
	p, g := &v.Page, s.Gate
	a := g.Wait
	id := strconv.Itoa(a.ID)
	p.State = panel.Waiting
	switch a.Kind {
	case "question":
		q := s.Question
		p.Status, p.Detail = q.Question, q.Why
		for i, option := range q.Options {
			key := strconv.Itoa(i + 1)
			label := option.Text
			if option.Kind == "contract" {
				label += " · 要改约定"
			}
			v.choice(key, label, option.Effect, q.Recommend != "" && q.Recommend == option.Key, "answer", id, option.Key)
		}
		v.Inputs["0"] = "说一句别的"
		v.button("0", "其他", "answer", id)
	case "dispute":
		p.Detail = s.Texts["review "+a.Arg] + "\n" + s.Dispute.Evidence
		v.choice("1", "听开发", "", false, "decide", id, "dev")
		v.choice("2", "听评审", "", false, "decide", id, "review")
	case "stuck":
		if a.Arg == "nodoor" {
			p.Detail = noDoorHelp
		}
		v.choice("1", "接着做", "", false, "decide", id, "keep")
		v.choice("2", "换会话", "带着原来的约定开一份新的", false, "decide", id, "fresh")
		v.choice("3", "先停下", "", false, "pause")
		v.button("0", "补一句", "decide", id, "keep")
		v.Inputs["0"] = "说一句话后继续"
	case "deliver":
		p.Full, p.Step, p.State = true, 4, panel.Verified
		if a.Key == nil {
			v.fault("找不到这次交付的代码", s.Service, nil)
			return ""
		}
		p.Status = "验过了，等你确认交付"
		p.Detail = fmt.Sprintf("第 %d 版约定 · %s → %s", g.Contract, shortCode(a.Key.Code), o.Target)
		var waiting []string
		for _, rid := range slices.Sorted(maps.Keys(g.Rework)) {
			old := g.Rework[rid]
			if old != nil && *old == *a.Key {
				continue
			}
			waiting = append(waiting, rid)
			text := s.Texts["rework "+rid]
			if old != nil {
				text += "（上一版点过）"
			}
			if len(waiting) == 1 {
				p.State, p.Status = panel.Waiting, "返工 "+rid+" 行了吗？"
				p.Detail = text
				v.choice("1", "行了", "只对这次交付有效", false, "ack", id, rid)
				v.choice("2", "还不行", "写下还差什么", false, "rework", id)
				v.Inputs["2"] = "还差什么？"
			}
		}
		if o.Folder != nil {
			v.button("m", "交付到文件夹", "merge", id)
			v.Confirm["m"] = "确认替换 " + o.Folder.Dir + "，在同级目录保留原件？"
			p.Sections = append(p.Sections, textSection("交付到文件夹", o.Folder.Dir+"\n已有编辑会暂停交付。交付后请重新打开编辑器和终端中的目录。"))
			if len(waiting) == 0 {
				p.Detail = fmt.Sprintf("第 %d 版约定 · %s → 文件夹", g.Contract, shortCode(a.Key.Code))
			}
		} else {
			v.button("m", "合并", "merge", id)
			v.Confirm["m"] = "合并到 " + o.Target + "，压成一个提交？"
		}
		if len(waiting) > 0 {
			p.Actions[0].Disabled = "先确认返工 " + strings.Join(waiting, "、")
		} else if s.Session != "idle" {
			p.Actions[0].Disabled = "开发会话还在忙"
		}
		if deliveryPage(s) {
			d := s.Delivery
			p.Detail = fmt.Sprintf("%s → %s · 合成内容 %s", shortCode(d.From), shortCode(d.Head), shortCode(d.Tree))
			switch d.Status {
			case task.Integrating:
				p.State, p.Status = panel.Working, "目标分支有改动，正在重新检查和复查"
				p.Actions[0].Disabled = "复查还未完成"
			case task.Reviewed:
				if len(waiting) == 0 {
					p.Status = "合成版本已验过，请再看这一份"
				}
			case task.Refused:
				p.Status = d.Problem
			}
		}
		if p.Actions[0].Disabled == "" {
			v.publication(s, o)
		}
		v.button("r", "返工", "rework", id)
		v.Inputs["r"] = "说哪里不对"
		human := panel.Section{Title: "要你看", RightSide: true}
		for _, c := range page.Criteria {
			if c.Kind == agreement.Human {
				human.Rows = append(human.Rows, panel.Row{State: panel.Waiting, Text: c.ID + " " + c.Text})
			}
		}
		if len(human.Rows) > 0 {
			p.Sections = append(p.Sections, human)
			start := cmp.Or(o.Project.App.Start, "按条目说明核对")
			p.Sections = append(p.Sections, textSection("v · 打开已验版本", "工作目录 "+o.Tree+"\n启动 "+start+"\n预览使用已验快照，实际目录以预览页为准。"))
			if len(waiting) == 0 {
				if !deliveryPage(s) {
					p.Status = fmt.Sprintf("验过了，看 %d 条就能交付", len(human.Rows))
				} else if s.Delivery.Status == task.Reviewed {
					p.Status = fmt.Sprintf("合成版本已验过，请重看 %d 条再确认", len(human.Rows))
				}
			}
		}
		for _, file := range s.Unread {
			p.Sections = append(p.Sections, panel.Section{Title: "尚未处理", Rows: []panel.Row{{Text: file, State: panel.Waiting}}})
		}
		if len(waiting) == 0 {
			return "permission"
		}
	default:
		p.State = panel.Working
		return ""
	}
	if len(p.Choices) > 0 {
		p.Actions = append([]panel.Button{{Key: "enter", Text: "选定", Primary: true}}, p.Actions...)
	}
	return "question"
}

func (v *livePage) work(s *task.State, o flow.Order, page agreement.Page) {
	p := &v.Page
	if s.Stage != "" {
		check, review := panel.Working, panel.Next
		if s.Stage != "check" {
			check, review = panel.Verified, panel.Working
		}
		p.Now = []panel.Row{{Text: "检查", State: check}, {Text: "评审", State: review, Right: o.Reviewer.Door}}
	} else if w := s.Gate.Wait; w == nil && finalizing(s) {
		p.Now = []panel.Row{{Text: "检查", State: panel.Verified}, {Text: "评审", State: panel.Verified}, {Text: "交付前复核", State: panel.Working}}
	} else if w == nil {
		dev := o.Developer
		if s.HigherLaunch > 1 && s.Gate.Launch == s.HigherLaunch {
			dev = dev.Stronger()
		}
		p.Now = []panel.Row{{Text: "开发", Right: dev.Door, Note: dev.Model + " " + dev.Effort, State: panel.Working}}
		if l := s.Gate.Letter; l != nil {
			for _, it := range l.Items {
				if it.Kind == "fix" || it.Kind == "ruled" {
					id, _, isCheck := strings.Cut(it.ID, "\x00")
					key := "review " + id
					if isCheck {
						key = "check " + id
					}
					if len(p.Sections) == 0 {
						p.Sections = append(p.Sections, panel.Section{Title: "正在返修"})
					}
					text, _, _ := strings.Cut(cmp.Or(s.Texts[key], id), "，证据 ")
					text, _, _ = strings.Cut(text, "\n")
					p.Sections[0].Rows = append(p.Sections[0].Rows, panel.Row{Text: id + " " + text, State: panel.Returned})
				}
			}
		}
	}
	due := map[string]bool{}
	for _, c := range page.ForSegment(s.Gate.Segment) {
		due[c.ID] = true
	}
	for _, c := range page.Criteria {
		r := panel.Row{Text: c.ID + " " + c.Text, Right: c.Kind}
		switch {
		case !due[c.ID]:
			r.State = panel.Next
		case c.Kind == agreement.Human:
			r.State = panel.Waiting
		case s.Gate.Done || finalizing(s) || s.Gate.Wait != nil && s.Gate.Wait.Kind == "deliver":
			r.State = panel.Verified
		case s.Stage == "review" && c.Kind == agreement.Check:
			r.State = panel.Verified
		case s.Stage == "check" && c.Kind == agreement.Check || s.Stage == "review" && c.Kind == agreement.Review:
			r.State = panel.Working
		}
		p.Checks = append(p.Checks, r)
	}
}
func describePage(s published, spec task.Spec, o flow.Order, page agreement.Page, id, instance string) livePage {
	v := livePage{bindings: map[string][]string{}}
	v.Version = pageVersion(instance, spec.Order, s.State)
	v.Inputs = map[string]string{}
	v.Confirm = map[string]string{"x": "停止任务并关闭相关会话？"}
	p, g := &v.Page, s.Gate
	if spec.Team != nil && spec.Team.Code != nil {
		p.Sections = append(p.Sections, assignmentRow(*spec.Team.Code))
		o.Developer, o.Reviewer = spec.Writer(), spec.CodeReader(o.Reviewer)
	}
	p.State, p.ID, p.Title, p.Tag, p.Step = panel.Working, id, cmp.Or(spec.Name, page.Title), "做出来 · "+page.Size, 3
	if g.Segments > 1 {
		if g.Segment > g.Segments {
			p.Tag += " · 整体核对"
		} else {
			p.Tag += " · 第 " + task.Num(g.Segment) + "/" + task.Num(g.Segments) + " 段"
		}
	}
	if o.Part != nil {
		p.Tag += " · " + page.Belongs
	}
	p.Status = cmp.Or(s.Line, "正在接手任务")
	p.Hint = cmp.Or(s.Warning, s.HookProblem)
	if key := o.SignedID(); key != "" {
		p.Full, p.Step, p.State, p.Tag = true, 5, panel.Delivered, "已签收"
		p.Status = "设计稿已签收 · 未启动开发"
		p.Detail = "接着做时在 fw start 加 --design " + key
		designSections(p, o.Design)
		v.offerPreview(o, true)
		v.button("z", "放大", "zoom")
		v.button("?", "更多")
		viewKeys(&v, false)
		v.Status = host.ProgramStatus("done", "", p.Status, -1)
		return v
	}
	state, kind := "working", ""
	switch {
	case s.StopComplete:
		p.State, state = panel.Paused, "idle"
	case s.Stopped:
		p.State = panel.Working
	case g.Done:
		p.Step, p.State, state = 5, panel.Delivered, "done"
		if d := s.Delivery; d != nil && d.Status == task.Applied {
			p.Status = "已合并到 " + d.Branch
			p.Detail = shortCode(d.From) + " → " + shortCode(d.End)
			if d.Folder != "" {
				p.Status, p.Detail = "已交付到文件夹", d.Folder
				if d.Backup != "" {
					p.Sections = append(p.Sections, textSection("交付前的原件", d.Backup))
				}
			}
		}
	case s.Service != nil:
		state, kind = v.showFailure(s.Service, spec.Limits)
	case g.Paused || len(s.Held) > 0 || s.Problem != "" || s.Mailbox != "" || s.Cleanup:
		p.State, state, kind = panel.Paused, "blocked", "question"
		p.Detail = cmp.Or(s.Problem, s.JobWarning, s.StartupLine)
		if s.Problem != "" || s.Cleanup || s.Mailbox != "" {
			p.State, state = panel.Broken, "error"
		}
		if len(s.Held) > 1 {
			p.Sections = append(p.Sections, panel.Section{Title: "还在等", Rows: heldRows(s.Held[1:])})
		}
		for _, role := range []string{"dev", "plan"} {
			if slices.Contains(s.Held, role) {
				v.button("o", "重开会话", "reopen", role)
				break
			}
		}
		v.button("p", "继续", "resume")
	case g.Quota:
		p.State = panel.Quota
		v.button("p", "额度已恢复", "quota", "back")
	case s.Stage == "integrate" && deliveryPage(s.State):
		p.Step, p.Status = 4, "正在重新检查和评审合成版本"
		p.Detail = shortCode(s.Delivery.Code) + " → " + shortCode(s.Delivery.Tree)
		v.button("p", "暂停", "pause")
	case g.Wait != nil && g.Wait.Kind != "appeal":
		kind = v.waitFor(s.State, o, page)
		state = "blocked"
		if p.State == panel.Broken {
			return v
		}
	default:
		p.Status += "，不用你管"
		v.button("p", "暂停", "pause")
	}
	if !s.Stopped {
		viewKeys(&v, true)
		if g.Done || g.Wait != nil && g.Wait.Kind == "deliver" && s.Stage == "" && !g.Paused && !g.Quota && len(s.Held) == 0 && s.Service == nil {
			if o.Project.App.Start != "" || o.Design != nil || slices.ContainsFunc(page.Criteria, func(c agreement.Criterion) bool { return c.Kind == agreement.Human }) {
				v.offerPreview(o, false)
			}
		}
		if g.Done {
			v.button("d", "改动")
			v.button("e", "证据")
			if d := s.Delivery; d != nil && d.Status == task.Applied {
				v.button("k", "清理工作树", "drawer", "k")
				v.Confirm["k"] = "停止这件事并清理已交付的工作树？保留记录和证据。"
				p.Hint = "要清理工作树吗？不操作就保留。"
			}
			v.button("?", "更多")
		}
	}
	if !s.Stopped && !g.Done {
		if p.State == panel.Working || p.State == panel.Verified {
			v.work(s.State, o, page)
		}
		v.button("z", "放大", "zoom")
		v.button("?", "更多")
		if !g.Paused && !g.Quota && len(s.Held) == 0 && spec.Order != "" {
			v.more("b", "改约定", "amend", task.Num(g.Contract))
			v.Inputs["b"] = "要改什么"
		}
		v.more("y", "跳到开发会话", "focus")
		v.more("x", "停止", "stop")
	}
	v.Status = host.ProgramStatus(state, kind, p.Status, -1)
	return v
}
func heldRows(reasonsHeld []string) []panel.Row {
	var rows []panel.Row
	for _, key := range reasonsHeld {
		rows = append(rows, panel.Row{Text: cmp.Or(reasons[key], key), State: panel.Paused})
	}
	return rows
}

func (v *livePage) showFailure(b *task.Blocked, limits *task.Limits) (string, string) {
	p := &v.Page
	p.State = panel.Paused
	p.Status = "正在等 " + b.Door
	p.Detail = providerText(b)
	if b.Kind == task.Quota || b.Kind == task.Auth {
		p.State = panel.Quota
		v.button("p", "重新查询", "resume")
		return "blocked", "auth"
	}
	v.resumeButton("继续", b, limits)
	return "blocked", "question"
}
