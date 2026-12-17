package main

import (
	"fmt"
	"github.com/ckanner/flywheel/internal/task"
	"maps"
	"slices"
	"strings"
)

func (j *runner) panel() {
	s, g := j.State, j.Gate
	old := j.shown
	s.Needs = false
	switch {
	case s.Stopped:
		s.Line = "已停止"
	case g.Done:
		s.Line = "已合并"
	case len(s.Held) > 0:
		s.Line, s.Needs = "暂停 · "+strings.Join(s.Held, "、"), true
	case g.Quota:
		s.Line = "等额度"
	case g.Wait != nil:
		a := g.Wait
		s.Needs = a.Kind != "appeal"
		switch a.Kind {
		case "deliver":
			s.Line = fmt.Sprintf("验过了 · 交付页 %d", a.ID)
		case "question":
			s.Line = s.Question.Question
		case "stuck":
			s.Line = "需要解围 · " + a.Arg
		case "dispute":
			s.Line = "请裁定 · " + a.Arg
		case "appeal":
			s.Line = "申诉中 · " + a.Arg
		}
	case s.Stage != "":
		s.Line = fmt.Sprintf("第 %d 次交回 · %s", s.Rounds, map[string]string{"check": "检查中", "review": "评审中", "verify": "核对中"}[s.Stage])
	default:
		s.Line = fmt.Sprintf("在写 · 第 %d 次", s.Rounds+1)
	}
	if s.Line != old {
		j.shown = s.Line
		fmt.Println(task.ID, task.Config.Name, "·", s.Line)
		if s.Problem != "" {
			fmt.Println(s.Problem)
		}
		if g.Segments > 0 {
			fmt.Println("段", g.Segment, "/", g.Segments, "· 最后整体检查")
		}
		if a := g.Wait; a != nil {
			fmt.Println("编号", a.ID)
			for _, id := range slices.Sorted(maps.Keys(g.Rework)) {
				k := g.Rework[id]
				status := "待点头"
				if a.Key != nil && k != nil && *a.Key == *k {
					status = "已点头"
				}
				fmt.Println(id, status, s.Texts["rework "+id])
			}
		}
		if a := g.Wait; a != nil && a.Kind == "question" {
			fmt.Println(a.ID, s.Question.Why, "推荐", s.Question.Recommend)
			for _, o := range s.Question.Options {
				fmt.Println(o.Key, o.Text, o.Effect)
			}
		}
	}
}
