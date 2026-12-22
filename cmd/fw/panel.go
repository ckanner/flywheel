package main

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/task"
)

var reasons = map[string]string{
	"read":     "持续读取失败，请检查",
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
	case s.StopComplete:
		s.Line = "已停止"
	case s.Stopped:
		s.Line = "正在停止"
	case g.Done:
		s.Line = "已合并"
	case s.Mailbox != "":
		s.Line, s.Needs = s.Mailbox, true
	case s.Problem != "":
		s.Line, s.Needs = reasons["read"], true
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
	key := fmt.Sprint(j.Line, j.Held, g.Quota, a, g.Rework, j.Problem, j.Warning)
	if key == j.shown || j.Line == "" || j.display == nil {
		return
	}
	j.shown = key
	var screen strings.Builder
	defer func() { j.display(screen.String()) }()
	line := func(args ...any) { fmt.Fprintln(&screen, args...) }
	line(id, task.Config.Name, "·", j.Line)
	if j.Warning != "" {
		line(j.Warning)
	}
	if j.Problem != "" {
		line(j.Problem)
	}
	if j.StopComplete && j.ReleaseWarning != "" {
		line(j.ReleaseWarning)
	}
	if j.Stopped || g.Done {
		return
	}
	for _, why := range j.Held {
		if why == "user" && os.Getenv("FW_HOST") == "none" {
			line(reasons[why])
			continue
		}
		if why == "read" && j.hookHold {
			line("请去开发那格说一句话，等这一轮结束，或关掉再重开开发格")
			continue
		}
		cmd := "resume " + id
		if why == "run" || (why == "read" && j.badReceipt != "") {
			cmd = "find " + id
		}
		if why == "dev" || why == "plan" {
			cmd = "reopen " + id + " " + why
		}
		if why == "mailbox" {
			line("处理后执行 fw ctl", cmd)
		} else {
			line(reasons[why], "· fw ctl", cmd)
		}
	}
	if g.Quota {
		line("额度恢复后执行 fw ctl quota", id, "back")
	}
	if a == nil || g.Paused || g.Quota {
		return
	}
	page := id + " " + task.Num(a.ID)
	switch a.Kind {
	case "question":
		line(j.Question.Question, j.Question.Why, "推荐", j.Question.Recommend)
		for _, o := range j.Question.Options {
			line(o.Key, o.Text, o.Effect)
		}
		line("fw ctl answer", page, "<选项>")
	case "dispute":
		line(a.Arg, j.Texts["review "+a.Arg])
		line("听开发 · fw ctl decide", page, "dev")
		line("听评审 · fw ctl decide", page, "review")
	case "stuck":
		line("接着做 · fw ctl decide", page, "keep [一句话]")
		line("换会话 · fw ctl decide", page, "fresh [一句话]")
	case "deliver":
		for _, n := range slices.Sorted(maps.Keys(g.Rework)) {
			if k := g.Rework[n]; k == nil || *k != *a.Key {
				line(j.Texts["rework "+n], "· fw ctl ack", page, n)
			}
		}
		line("合并 · fw ctl merge", page)
		line("返工 · fw ctl rework", page, "<要改什么>")
	}
}
