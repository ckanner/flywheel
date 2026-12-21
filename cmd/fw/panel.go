package main

import (
	"fmt"
	"maps"
	"slices"

	"github.com/ckanner/flywheel/internal/task"
)

var reasons = map[string]string{
	"startup":  "客户端启动后连续退出",
	"deliver":  "验过了，请确认交付",
	"question": "开发有问题，等你答复",
	"dispute":  "评审和开发意见不一，请裁定",
	"appeal":   "等评审答复申诉",
	"user":     "已暂停，等你继续", "run": "飞轮关了，请找回", "dev": "开发窗格关了，请重开",
	"plan": "规划窗格关了，请重开", "seat": "会话状态不明，请核对", "jobs": "检查跑不通，请查看",
	"nodoor": "信没送到，请帮忙", "noreceipt": "没收到回执，请帮忙", "noprogress": "改了几轮没进展，请定方向",
}

func (j *runner) panel() {
	s, g := j.State, j.Gate
	a := g.Wait
	s.Needs = false
	switch {
	case s.Cleanup:
		s.Line, s.Needs = "进程组未收完，请检查", true
	case s.Stopped:
		s.Line = "已停止"
	case g.Done:
		s.Line = "已合并"
	case s.Mailbox != "":
		s.Line, s.Needs = s.Mailbox, true
	case s.Problem != "":
		s.Line, s.Needs = "工作树一直读不全，请检查", true
	case len(s.Held) > 0:
		s.Line, s.Needs = reasons[s.Held[0]], true
	case g.Quota:
		s.Line = "额度用完了，等恢复"
	case a != nil:
		s.Needs = a.Kind != "appeal"
		s.Line = reasons[a.Kind]
		if a.Kind == "stuck" {
			s.Line = reasons[a.Arg]
		}
	case s.Stage != "":
		s.Line = fmt.Sprintf("第 %d 次交回 · %s", s.Rounds, map[string]string{"check": "检查中", "review": "评审中", "verify": "核对中"}[s.Stage])
	default:
		s.Line = fmt.Sprintf("在写 · 第 %d 次", s.Rounds+1)
	}
}
func (j *runner) draw() {
	g, id := j.Gate, task.ID
	a := g.Wait
	key := fmt.Sprint(j.Line, j.Held, g.Quota, a, g.Rework, j.Problem)
	if key == j.shown || j.Line == "" {
		return
	}
	j.shown = key
	fmt.Println(id, task.Config.Name, "·", j.Line)
	if j.Problem != "" {
		fmt.Println(j.Problem)
	}
	if j.Stopped || g.Done {
		return
	}
	for _, why := range j.Held {
		cmd := "resume " + id
		if why == "run" {
			cmd = "find " + id
		}
		if why == "dev" || why == "plan" {
			cmd = "reopen " + id + " " + why
		}
		if why == "mailbox" {
			fmt.Println("处理后执行 fw ctl", cmd)
		} else {
			fmt.Println(reasons[why], "· fw ctl", cmd)
		}
	}
	if g.Quota {
		fmt.Println("额度恢复后执行 fw ctl quota", id, "back")
	}
	if a == nil || g.Paused || g.Quota {
		return
	}
	page := id + " " + task.Num(a.ID)
	switch a.Kind {
	case "question":
		fmt.Println(j.Question.Question, j.Question.Why, "推荐", j.Question.Recommend)
		for _, o := range j.Question.Options {
			fmt.Println(o.Key, o.Text, o.Effect)
		}
		fmt.Println("fw ctl answer", page, "<选项>")
	case "dispute":
		fmt.Println(a.Arg, j.Texts["review "+a.Arg])
		fmt.Println("听开发 · fw ctl decide", page, "dev")
		fmt.Println("听评审 · fw ctl decide", page, "review")
	case "stuck":
		fmt.Println("接着做 · fw ctl decide", page, "keep [一句话]")
		fmt.Println("换会话 · fw ctl decide", page, "fresh [一句话]")
	case "deliver":
		for _, n := range slices.Sorted(maps.Keys(g.Rework)) {
			if k := g.Rework[n]; k == nil || *k != *a.Key {
				fmt.Println(j.Texts["rework "+n], "· fw ctl ack", page, n)
			}
		}
		fmt.Println("合并 · fw ctl merge", page)
		fmt.Println("返工 · fw ctl rework", page, "<要改什么>")
	}
}
