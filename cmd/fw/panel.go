package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

var reasons = map[string]string{
	"origin":   "原报告已变化或无法核对，修复暂停。请核对调查结论",
	"read":     "持续读取失败，请检查",
	"startup":  "客户端启动后连续退出",
	"deliver":  "验过了，请确认交付",
	"question": "开发有问题，等你答复",
	"dispute":  "评审和开发意见不一，请裁定",
	"appeal":   "等评审答复申诉",
	"user":     "已暂停，等你继续", "run": "飞轮关了，请找回", "dev": "开发窗格关了，请重开",
	"plan": "规划窗格关了，请重开", "seat": "会话状态不明，请核对", "jobs": "检查跑不通，请查看", "hook": "需要看一眼开发那一格",
	"nodoor": "信没送到，请帮忙", "noreceipt": "没收到回执，请帮忙", "noprogress": "改了几轮没进展，请定方向",
}

const noDoorHelp = "未关闭开发会话。选接着做后，在开发那格说一句话，等本轮结束后重新送信。也可以选择换会话。"

func shortCode(code string) string { return code[:min(12, len(code))] }

func finalizing(s *task.State) bool {
	g := s.Gate
	return g.Last != nil && g.Last.Stage == "pass" && g.Check == nil && g.Wait == nil && s.Session == "idle" && len(g.Todo) == 0 &&
		(g.Letter == nil || g.Letter.State == "done") && s.Stage == "" && !s.Stopped && !g.Done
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
	case s.Plan != nil && s.Plan.Signed != "":
		s.Line = "已签收设计稿 · " + s.Plan.Signed
	case s.Report != nil:
		s.Line = s.Report.Title + " · " + s.Report.Summary
	case g.Done:
		s.Line = "已合并 " + shortCode(s.Delivered)
		if s.Delivery != nil && s.Delivery.Folder != "" {
			s.Line = "已交付到文件夹 " + shortCode(s.Delivered)
		}
	case s.Mailbox != "":
		s.Line, s.Needs = s.Mailbox, true
	case s.Service != nil:
		s.Line, s.Needs = providerText(s.Service), s.Service.Delay() == 0
	case s.Problem != "":
		if s.JobWarning != "" && slices.Contains(s.Held, "jobs") {
			s.Line, s.Needs = s.JobWarning, true
			if !strings.Contains(s.JobWarning, proc.WriteFailPrefix) {
				s.Line = "检查未能完成：" + s.JobWarning
			}
		} else {
			s.Line, s.Needs = reasons["read"], true
		}
	case len(s.Held) > 0:
		s.Line, s.Needs = reasons[s.Held[0]], true
		if s.Held[0] == "hook" {
			s.Line = hookAskText(s)
		} else if s.Held[0] == "startup" && s.StartupLine != "" {
			s.Line = s.StartupLine
		}
	case g.Quota:
		s.Line = "额度用完了，等恢复"
	case task.Config.Inquiry != nil && task.Config.Inquiry.Study != nil:
		s.Line, s.Needs = statusStudy(s)
	case task.Config.Inquiry != nil:
		s.Line = "正在独立审查"
	case j.Planning():
		s.Line = "正在聊约定"
		switch s.Plan.Phase {
		case task.PlanManaging:
			s.Line, s.Needs = boardLine(s.Plan.Board)
		case task.PlanReview:
			s.Line = "正在评审约定"
		case task.PlanWaiting:
			s.Line, s.Needs = "请批准约定", true
		case task.PlanInstalling:
			s.Line = "已批准，准备开工"
		case task.PlanHeld:
			s.Line, s.Needs = s.Plan.Problem, true
		default:
			if s.Plan.Problem != "" {
				s.Line = s.Plan.Problem
			}
		}
	case a != nil:
		s.Needs = a.Kind != "appeal"
		s.Line = reasons[a.Kind]
		if a.Kind == "deliver" && a.Key != nil {
			s.Line += " " + shortCode(a.Key.Code)
		}
		if a.Kind == "stuck" {
			s.Line = reasons[a.Arg]
		}
	case finalizing(s):
		s.Line = "正在复核交付版本"
	case s.Stage != "":
		s.Line = fmt.Sprintf("第 %d 次交回 · %s", s.Rounds, map[string]string{"check": "检查中", "review": "评审中", "verify": "核对中"}[s.Stage])
	default:
		s.Line = fmt.Sprintf("在写 · 第 %d 次", s.Rounds+1)
	}
}
func (j *runner) draw() {
	g, id, home := j.Gate, task.ID, task.Home
	a := g.Wait
	rex := j.h != nil && j.h.Mode != "none"
	key := fmt.Sprint(rex, j.Line, j.Held, g.Quota, a, g.Rework, j.Problem, j.Warning, j.Unread, j.Session)
	if key == j.shown || j.Line == "" || j.display == nil {
		return
	}
	j.shown = key
	var screen strings.Builder
	defer func() { j.display(screen.String()) }()
	line := func(args ...any) { fmt.Fprintln(&screen, args...) }
	line(id, task.Config.Name, "·", mailDisplay(j.State, j.Line))
	if j.Warning != "" {
		line(j.Warning)
	}
	if j.Problem != "" {
		line(j.Problem)
	}
	if j.StopComplete && j.ReleaseWarning != "" {
		line(mailDisplay(j.State, j.ReleaseWarning))
	}
	if j.Stopped || g.Done {
		return
	}
	for _, why := range j.Held {
		if why == "user" && !rex {
			line(reasons[why])
			continue
		}
		if why == "hook" {
			line(hookAskText(j.State), "·", task.Ctl("resume", id, home))
			continue
		}
		if why == "startup" && j.StartupLine != "" {
			line(j.StartupLine)
			continue
		}
		cmd := task.Ctl("resume", id, home)
		switch {
		case why == "run" || why == "read" && j.badReceipt != "" || slices.Contains(j.WriteHeld, why):
			cmd = task.Ctl("find", id, home)
		case why == "dev" || why == "plan":
			cmd = task.Ctl("reopen", id, home, why)
		case why == "mailbox":
			continue // 信箱的原因里已写明下一步，有时只能等另一件停下。
		}
		line(reasons[why], "·", cmd)
	}
	if g.Quota {
		line("额度恢复后执行", task.Ctl("quota", id, home, "back"))
	}
	if a == nil || g.Paused || g.Quota {
		return
	}
	page := task.Num(a.ID)
	switch a.Kind {
	case "question":
		line(j.Question.Question, j.Question.Why, "推荐", j.Question.Recommend)
		for _, o := range j.Question.Options {
			line(o.Key, o.Text, o.Effect)
		}
		line(task.Ctl("answer", id, home, page), "<选项>")
	case "dispute":
		line(a.Arg, j.Texts["review "+a.Arg])
		line("听开发 ·", task.Ctl("decide", id, home, page, "dev"))
		line("听评审 ·", task.Ctl("decide", id, home, page, "review"))
	case "stuck":
		if a.Arg == "nodoor" {
			line(noDoorHelp)
		}
		line("接着做 ·", task.Ctl("decide", id, home, page, "keep"), "[一句话]")
		line("换会话 ·", task.Ctl("decide", id, home, page, "fresh"), "[一句话]")
	case "deliver":
		for _, f := range j.Unread {
			if f == "question.json" {
				line("开发另写了一道题，还没读")
			} else if f == "dispute.json" {
				line("开发另写了一条申诉，还没读")
			}
		}
		ready := true
		for _, n := range slices.Sorted(maps.Keys(g.Rework)) {
			if k := g.Rework[n]; k == nil || *k != *a.Key {
				ready = false
				line(j.Texts["rework "+n], "·", task.Ctl("ack", id, home, page, n))
			}
		}
		if ready {
			line("合并 ·", task.Ctl("merge", id, home, page))
		}
		line("返工 ·", task.Ctl("rework", id, home, page), "<要改什么>")
	}
}
