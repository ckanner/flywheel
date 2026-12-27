package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/lesson"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

// Only adopted failures or accepted human corrections count. Replaying
// these facts never invokes a client or modifies the advice store.
func rememberCorrection(u *task.Usage, e event) {
	d := e.Data
	if d.Refusal != "" {
		return
	}
	if c := d.Certificate; c != nil && d.Result != nil && e.Kind == c.Stage+".result" {
		switch c.Stage {
		case "check":
			for _, x := range d.Result.Fails {
				u.Corrections = u.Corrections.Add(e.Seq, "check", x.ID, x.Text)
			}
		case "review":
			for _, x := range d.Result.Open {
				u.Corrections = u.Corrections.Add(e.Seq, "review", x.ID, x.Text)
			}
		}
	}
	if m := d.Message; m != nil && len(m.Args) == 2 && e.Kind == "ctl."+m.Op && slices.Contains([]string{"rework", "revise", "amend"}, m.Op) {
		u.Corrections = u.Corrections.Add(e.Seq, m.Op, m.Args[0], m.Args[1])
	}
}

func lessonSource(o flow.Order, s *task.State, instance string) (lesson.Source, error) {
	var src lesson.Source
	if s == nil || s.Gate == nil || !s.Gate.Done || s.Delivery == nil || s.Delivery.Status != task.Applied || s.Delivery.End == "" || !task.ValidInstance(instance) || s.Usage == nil {
		return src, errors.New("请先完成本地交付")
	}
	facts := slices.Clone(s.Usage.Corrections)
	for _, r := range s.Rulings {
		if r.Side == "dev" && !r.Withdrawn {
			facts = slices.DeleteFunc(facts, func(f lesson.Fact) bool { return f.Kind == "review" && f.Ref == r.Issue })
		}
	}
	return lesson.Source{Scope: lesson.Scope(o.Root, o.Origin), Task: o.Task, Instance: instance, Order: o.Digest(), End: s.Delivery.End, Facts: facts}, nil
}

type lessonResult struct {
	Note string `json:"note,omitempty"`
	lesson.View
}

func learn(ctx context.Context, spec task.Spec, s *task.State, args []string) (lessonResult, error) {
	var v lessonResult
	o, e := flow.Load(task.Home, task.ID, spec)
	if e != nil {
		return v, e
	}
	src, e := lessonSource(o, s, task.Instance())
	if e != nil {
		return v, e
	}
	if len(src.Facts) == 0 {
		if len(args) > 1 {
			return v, errOldPanel
		}
		v.Note = "全程没有待提炼的返修或纠正"
		return v, nil
	}
	store := lesson.Store{Home: task.Home, Scope: src.Scope}
	v.View, e = store.Inspect(src)
	if e != nil {
		return v, e
	}
	if len(args) == 0 {
		if v.Key == "" {
			v.Note = "可以从本次返修提炼经验，尚未调用模型"
		}
		return v, nil
	}
	if len(args) == 2 {
		if !task.Current() {
			return v, errOldPanel
		}
		v.View, e = store.Choose(src, args[1], args[0])
		return v, e
	}
	if len(args) != 1 || args[0] != "propose" {
		return v, errors.New("请用 propose 提炼，accept、reject 或 forget 后跟条目编号")
	}
	if v.Key != "" {
		return v, nil
	}
	cfg, e := seat.LoadConfig(task.Home)
	if e != nil {
		return v, e
	}
	r, e := cfg.Reflect(ctx, task.Home, os.Getenv("HOME"), src.Prompt())
	if e != nil {
		return v, e
	}
	a, e := seat.DecodeAnswer[lesson.Answer](r.Body)
	if e != nil {
		return v, e
	}
	if !task.Current() {
		return v, errOldPanel
	}
	p, e := readPublished()
	if e != nil {
		return v, e
	}
	now, e := lessonSource(o, p.State, task.Instance())
	if e != nil || now.Key() != src.Key() {
		return v, errOldPanel
	}
	v.View, e = store.Save(lesson.Batch{Source: src, Model: cfg.Select("agy", "gemini-helium-medium", "").Model, Items: a.Items})
	return v, e
}

func (v *livePage) lessons(s *task.State, o flow.Order) {
	src, e := lessonSource(o, s, task.Instance())
	if e != nil || len(src.Facts) == 0 {
		return
	}
	store := lesson.Store{Home: task.Home, Scope: src.Scope}
	w, e := store.Inspect(src)
	if e != nil {
		v.Page.Hint = "经验记录无法核对"
		return
	}
	v.mailVersion = v.Version
	v.Version = agreement.Digest(string(task.JSON([]any{v.Version, src.Key(), w})))
	if w.Key == "" {
		v.button("i", "提炼经验", "learn", "propose")
		v.Confirm["i"] = "只把本次返修和纠正交给 Gemini 提炼？建议要逐条确认。"
		return
	}
	if len(w.Items) == 0 {
		v.Page.Sections = append(v.Page.Sections, textSection("经验", "没有可复用的建议"))
		return
	}
	ready := false
	for i, x := range w.Items {
		a := x.Suggestion
		state := map[string]string{"pending": "待确认", "accepted": "已采用", "rejected": "不采用", "forgotten": "已停用"}[x.State]
		v.Page.Sections = append(v.Page.Sections, textSection(fmt.Sprintf("经验 %d · %s", i+1, state), strings.Join([]string{a.When, a.Practice, fmt.Sprintf("事件 %d · %s", a.Event, a.Quote)}, "\n")))
		if ready || x.State != "pending" {
			continue
		}
		ready = true
		v.button("y", fmt.Sprintf("采用第 %d 条", i+1), "learn", "accept", x.ID)
		v.Confirm["y"] = "只在这个项目以后的规划里参考这条建议？"
		v.button("n", fmt.Sprintf("跳过第 %d 条", i+1), "learn", "reject", x.ID)
		v.Confirm["n"] = "这条不采用？"
	}
}
