package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/atlas"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/task"
)

func choosePart(o *flow.Order, p *atlas.Part, id, choice string) error {
	page, e := agreement.Parse(o.Raw)
	if e != nil {
		return e
	}
	if !slices.ContainsFunc(o.Before.Questions, func(f evidence.Failure) bool { return f.ID == id }) {
		return errOldPanel
	}
	if choice != evidence.Fix && (choice != evidence.Leave || !slices.ContainsFunc(page.Criteria, func(x agreement.Criterion) bool { return x.ID == id && o.Before.CanLeave(x) })) {
		return errors.New("这一项必须修复")
	}
	if p.Choices == nil {
		p.Choices = map[string]string{}
	}
	p.Choices[id] = choice
	return nil
}
func boardLine(v *atlas.Board) (string, bool) {
	if v == nil {
		return "请核对总图", true
	}
	if v.Finished {
		return "总图已全部交付", false
	}
	if v.Problem != "" {
		return v.Problem, true
	}
	if op := v.Operation; op != nil {
		return strings.TrimSpace(op.ID + " " + map[string]string{"launch": "准备开工", "ask": "核对前块交付", "review": "评审下一块", "ship": "正在合并", "hold": "正在暂停", "recheck": "核对续接", "audit": "正在整体验收", "amend": "退回重审"}[op.Kind]), false
	}
	for _, x := range v.Parts {
		switch {
		case x.State == "observe" && x.Notified:
			return x.ID + " 到期，请确认观察结果", true
		case x.State == "fault" || x.State == "stopped" || x.State == "reserved" && x.Manual:
			return x.ID + " " + x.Message, true
		case x.State == "candidate":
			return x.ID + " 请确认交付", true
		case x.State == "waiting":
			return x.ID + " 请核对约定", true
		case x.State == "cancelled":
			return x.ID + " 已取消，请重排或恢复", true
		}
	}
	if v.Ask != "" {
		return v.Ask + " 正在规划", false
	}
	return fmt.Sprintf("总图第 %d 版 · 跟进各块", v.Number), false
}
func (v *livePage) board(s published, id, instance string) (string, string) {
	b := s.Plan.Board
	o, e := flow.MapOrder(task.Home, id, b.Revision)
	task.Check(e)
	m := o.Map
	p := &v.Page
	p.Tag, p.Full, p.Title, p.Detail, p.Step, p.State = "总图", true, m.Goal, fmt.Sprintf("第 %d 版 · %s", b.Number, m.Why), 3, panel.Working
	p.Status, _ = boardLine(b)
	p.Sections = append(p.Sections, textSection("接口", strings.Join(m.Interfaces, "\n")))
	if o.Parent != "" {
		r, err := flow.ReadPlanReport(task.Dir, s.Plan.Report)
		if err == nil && len(r.MapChanges) > 0 {
			p.Sections = append(p.Sections, textSection("总图变更", strings.Join(r.MapChanges, "\n")))
		}
	}
	state, kind := "working", ""
	canAct := !b.Finished && b.Operation == nil
	key := b.Key()
	if s.Needs {
		state, kind, p.State = "blocked", "permission", panel.Waiting
	}
	if b.Problem != "" {
		p.Hint = b.Problem
		p.State = panel.Broken
		if canAct {
			v.button("t", "重新核对", "retry-map", key)
		}
	}
	parts := panel.Section{Title: "交付与依赖"}
	names := map[string]string{"done": "交了", "observe": "看结果", "candidate": "待交付", "running": "在做", "reserved": "已登记", "approved": "已批", "waiting": "待批", "reading": "评审", "fault": "待修订", "stopped": "停了", "cancelled": "已取消", "empty": "待安排"}
	for _, item := range b.Parts {
		x, _ := m.Find(item.ID)
		note := strings.Join(x.Requirements, "、") + " · " + x.Repo
		if waits := b.Waiting(x); waits != "" {
			note += " · 等 " + waits
		}
		if item.Task != "" {
			note += " · " + item.Task
		}
		if item.Prior != "" {
			note += " · 保留 " + item.Prior
		}
		if item.State == "observe" {
			note += " · " + time.UnixMilli(item.Due).Local().Format("01-02 15:04")
		}
		if item.Message != "" {
			note += " · " + item.Message
		}
		r := panel.Row{Text: x.ID + " " + x.Title, Note: note, Right: names[item.State]}
		if item.State == "done" {
			r.State = panel.Verified
		}
		if item.Manual || item.Held {
			r.Right = "暂停"
		}
		parts.Rows = append(parts.Rows, r)
	}
	for _, x := range m.Excluded {
		parts.Rows = append(parts.Rows, panel.Row{Text: x, Right: "已确认不做"})
	}
	p.Sections = append(p.Sections, parts, textSection("本次目标", o.Raw))
	if b.Proof != "" {
		rows, err := flow.ViewAudit(task.Dir, instance, b.Revision, b.Proof)
		task.Check(err)
		a := panel.Section{Title: "整体验收"}
		for _, r := range rows {
			a.Rows = append(a.Rows, panel.Row{Text: r.ID + " " + r.Reason, Right: r.State, Note: fmt.Sprintf("%s %d–%d", r.Evidence.Path, r.Evidence.Start, r.Evidence.End)})
		}
		p.Sections = append(p.Sections, a)
	}
	if b.Finished {
		p.State, p.Step = panel.Delivered, 5
		v.button("z", "放大", "zoom")
		v.button("?", "更多")
		return "done", ""
	}
	if b.Problem == "" {
		for _, item := range b.Parts {
			x, _ := m.Find(item.ID)
			v.boardActions(b, m.Map, x, item, canAct, key)
		}
	}
	if canAct {
		v.more("n", "修订总图", "replan", key)
		v.Inputs["n"] = "调整目标、次序或归属"
	}
	v.button("p", "暂停", "pause")
	return state, kind
}
func (v *livePage) boardActions(b *atlas.Board, m atlas.Map, x atlas.Block, item atlas.Part, act bool, key string) {
	p := &v.Page
	add := func(short, label, confirm, op string, args ...string) {
		if !act || v.bindings[short] != nil {
			return
		}
		v.button(short, label, append([]string{op, key, x.ID}, args...)...)
		if confirm != "" {
			v.Confirm[short] = confirm
		}
	}
	switch item.State {
	case "candidate":
		current, e := readChild(task.Home, task.ID, task.Instance(), &item)
		if e != nil || current.state == nil || current.view != item.View || current.spec.Order != item.Original {
			p.Hint = "交付页已更新，请等总图接回"
			return
		}
		s := current.state
		page, e := current.order.Page()
		if e != nil || s.Gate.Wait == nil || s.Gate.Wait.Key == nil {
			return
		}
		live := s.Gate.Wait.Key
		p.Sections = append(p.Sections, textSection(fmt.Sprintf("%s 第 %d 版 · 通过检查 %s → %s", x.ID, s.Gate.Contract, shortCode(item.Tree), current.order.Target), current.order.Raw))
		var pending []string
		for _, c := range page.Criteria {
			if c.Kind == agreement.Human {
				pending = append(pending, c.ID+" "+c.Text)
			}
		}
		if len(pending) > 0 {
			p.Sections = append(p.Sections, textSection(x.ID+" 合并前请核对", strings.Join(pending, "\n")))
		}
		if slices.ContainsFunc(slices.Collect(maps.Values(s.Gate.Rework)), func(w *gate.Key) bool { return w == nil || *w != *live }) {
			p.Hint = x.ID + " 请先到子任务确认返工"
			return
		}
		if s.Session != "idle" || len(s.Unread) > 0 || deliveryPage(s) && s.Delivery.Status == task.Integrating || item.Changed || item.Manual || item.Held {
			return
		}
		if x.Completion == "merge" {
			for _, q := range b.Parts {
				if _, err := b.Joint(m, x.ID, q.ID); err == nil && q.Needs == "" {
					next, err := flow.Proposed(task.Home, q.Slot, q.Proposal)
					if err == nil && next.SignedID() == "" {
						if current.order.Folder != nil {
							add("j", "交付 "+x.ID+" 并开 "+q.ID, "确认人工检查项、备份并替换 "+current.order.Folder.Dir+"，有条件批准下一块？", "chain", q.ID)
						} else {
							add("j", "合并 "+x.ID+" 并开 "+q.ID, "确认本块人工检查项，合并并有条件批准下一块？", "chain", q.ID)
						}
						break
					}
				}
			}
		}
		if current.order.Folder != nil {
			add("m", "只交付 "+x.ID, "确认人工检查项、备份并替换 "+current.order.Folder.Dir+"？", "ship")
		} else {
			add("m", "只合并 "+x.ID, "确认人工检查项并合并当前候选？", "ship")
		}
	case "waiting":
		o, e := flow.Proposed(task.Home, item.Slot, item.Proposal)
		if e != nil {
			p.Hint = e.Error()
			return
		}
		p.Sections = append(p.Sections, textSection(x.ID+" 约定 · "+shortCode(item.Proposal), o.Raw))
		designSections(p, o.Design)
		if b.Waiting(x) == "" {
			page, e := agreement.Parse(o.Raw)
			if e != nil {
				return
			}
			for _, q := range o.Before.Questions {
				value := item.Choices[q.ID]
				opts := []string{evidence.Fix}
				if slices.ContainsFunc(page.Criteria, func(a agreement.Criterion) bool { return a.ID == q.ID && o.Before.CanLeave(a) }) {
					opts = append(opts, evidence.Leave)
				}
				if act && value == "" && len(p.Choices) < 9 {
					v.selectValue(task.Num(len(p.Choices)+1), x.ID+" "+q.ID+" "+q.Text, cmp.Or(value, "未选"), opts, "part-fix", key, x.ID, q.ID)
				}
			}
			o.Decisions = item.Choices
			if _, e = o.Page(); e == nil {
				if o.SignedID() != "" {
					add("a", "签收 "+x.ID, "确认签收这份稿件？", "part")
				} else {
					add("a", "开 "+x.ID, "批准这一块并从当前起点检查？", "part")
				}
			}
		}
		add("r", "退回 "+x.ID, "", "part-revise")
		v.Inputs["r"] = "哪里需要改"
	case "observe":
		if item.Notified {
			add("w", "已看 "+x.ID, "确认观察结果符合预期？", "watch")
		}
	case "fault", "reserved":
		if item.State == "fault" || item.Manual {
			add("t", "重试 "+x.ID, "", "retry-part")
		}
	case "stopped", "cancelled":
		add("c", "恢复 "+x.ID, "用新编号恢复，保留原任务记录？", "restore-part")
	}
}
