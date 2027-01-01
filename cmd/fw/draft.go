package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/channel"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

func checkClients(dev task.Client, others ...task.Client) error {
	for _, c := range append([]task.Client{dev}, others...) {
		if len(c.Command) != 1 {
			return errors.New("客户端程序设置不完整")
		}
		if _, e := exec.LookPath(c.Command[0]); e != nil {
			return e
		}
	}
	if dev.Door == "codex" {
		return (seat.Request{Home: task.Home, Binary: task.Self}).CheckHooks()
	}
	return nil
}
func startConversation(id, dir string, args []string) error {
	f := flag.NewFlagSet("fw start", flag.ContinueOnError)
	root := f.String("repo", ".", "仓库")
	folder := f.String("folder", "", "没有版本库的项目文件夹")
	also := map[string]string{}
	f.Func("also", "总图可用的其他仓库，别名=目录，可重复", func(arg string) error {
		k, v, ok := strings.Cut(arg, "=")
		if !ok || k == "" || v == "" || also[k] != "" {
			return errors.New("仓库须按 别名=目录 指定，不能重复")
		}
		also[k] = v
		return nil
	})
	large := f.Bool("large", false, "按大任务启动规划")
	second := f.String("alternate", "", "另一稿的提供方")
	mode := f.String("kind", "build", "build、investigate、review、decide")
	link := f.String("issue", "", "GitHub issue 链接")
	oncall := f.String("oncall", "", "已处理告警关联的 issue 编号，见 fw oncall")
	incoming := f.String("chat-material", "", "讨论所据的外部消息编号")
	material := f.String("material", "", "接收进程已经保存的材料编号")
	fault := f.Bool("fault", false, "按故障核对结论")
	investigator := f.String("investigator", "", "只读调查客户端")
	ref := f.String("ref", "", "评审的本地分支或完整提交，默认 HEAD")
	base := f.String("base", "", "对照的本地分支或完整提交")
	scope := f.String("path", "", "限制审查的相对路径")
	author := f.String("author", "", "human、claude、codex 或 agy")
	cfg := f.String("project", "", "确认过的项目配置")
	fromReport := f.String("from-report", "", "调查任务号")
	revision := f.String("revision", "", "本次修复依据的完整报告编号")
	art := f.String("design", "", "已导入的稿号")
	planner := f.String("planner", "", "规划客户端")
	dev := f.String("developer", "", "开发客户端")
	auto := f.Bool("unattended", false, "做出来，别停")
	request := f.String("request", "", "交给规划的原话，可从标准输入读取")
	if e := f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 {
		return errors.New("用法 fw start 任务号 --repo 仓库 --project 项目配置 --request 原话 [--unattended]")
	}
	if *fault {
		if _, err := sre.Require(task.Home); err != nil {
			return err
		}
	}
	if *oncall != "" {
		if *link != "" {
			return errors.New("请只选一条值班记录或一个 issue 链接")
		}
		url, err := channel.LocalOnCall().Resolve(*oncall)
		if err != nil {
			return err
		}
		*link = url
	}
	if e := selectRoot(context.Background(), f, root, *folder); e != nil {
		return e
	}
	if *request == "" && *link == "" {
		b, e := io.ReadAll(io.LimitReader(os.Stdin, (64<<10)+1))
		if e != nil {
			return e
		}
		*request = string(b)
	}
	if pasted := pastedIssue(*request); pasted != "" {
		if *link != "" && pasted != pastedIssue(*link) {
			return errors.New("请一次只查一条 issue")
		}
		*link, *request = pasted, ""
	}
	if *link != "" {
		if *mode != "build" && *mode != "decide" && *mode != "choose" && *mode != "investigate" {
			return errors.New("请用弄清楚查 issue")
		}
		*mode = "investigate"
		if *request == "" {
			*request = issueQuestion
		}
	}
	if *incoming != "" && (*mode != "build" || *material != "" || *link != "" || *auto || *revision != "" || *fromReport != "") {
		return errors.New("外来消息只能开始讨论")
	}
	if *material != "" && (*mode != "investigate" || *link != "" || *fromReport != "") {
		return errors.New("渠道材料仅供调查")
	}
	if (*fromReport != "" || *revision != "") && (*mode != "build" || *auto || *fromReport == id) {
		return errors.New("需要单独开启修复讨论并确认原报告")
	}
	if *mode != "build" && *art != "" {
		return errors.New("只有做出来允许绑定稿件")
	}
	if *mode != "build" && *auto {
		return errors.New("免停只能由你直接选择做出来")
	}
	if *mode == "decide" || *mode == "choose" {
		pick, e := chooseKind(id, dir, *request, *mode == "decide")
		if e != nil {
			return e
		}
		*mode = pick
	}
	if *mode != "build" && len(also) > 0 {
		return errors.New("只有总图使用额外仓库")
	}
	if *mode == "investigate" {
		if *dev != "" || *planner != "" || *base != "" || *author != "" {
			return errors.New("调查只读，不指定开发和比较基线")
		}
		in := flow.SearchRequest{Request: *request, Ref: *ref, Scope: *scope, Fault: *fault, Investigator: *investigator}
		if *link != "" {
			m, e := fromIssue(context.Background(), *link)
			if e != nil {
				return e
			}
			in.Initial = &m
		}
		if *material != "" {
			m, e := flow.ReadMaterial(task.Home, id, *material)
			if e != nil || m.Source != "issue" && m.Source != "alert" && m.Source != "lark" {
				return errors.New("渠道材料已失效")
			}
			in.Initial = &m
		}
		return beginStudy(id, dir, *root, in)
	}
	if *fault || *investigator != "" {
		return errors.New("调查参数只用于弄清楚")
	}
	if *mode == "review" {
		if *dev != "" || *planner != "" {
			return errors.New("独立评审按作者另选评审，无需指定规划或开发")
		}
		return beginInquiry(id, dir, *root, flow.ReviewRequest{Request: *request, Ref: *ref, Base: *base, Scope: *scope, Author: *author})
	}
	if *mode != "build" || *ref != "" || *base != "" || *scope != "" || *author != "" {
		return errors.New("未知流程，或给开发指定了评审参数")
	}
	if *cfg == "" {
		var e error
		*cfg, e = flow.DefaultConfig(context.Background(), task.Home, *root)
		if e != nil {
			return e
		}
	}
	host.FromEnv().CheckVersion()
	p := flow.Prepare{Incoming: *incoming, Also: also, Home: task.Home, User: os.Getenv("HOME"), ID: id, Root: *root, ReportTask: *fromReport, ReportRevision: *revision, ProjectPath: *cfg, DesignID: *art, Large: *large, Alternate: *second, CheckPlanner: func(c task.Client) error { return checkClients(c) }}
	s, e := p.Begin(context.Background(), *request, *planner, *dev, *auto)
	if e != nil {
		return e
	}
	file := filepath.Join(dir, s.Brief+".spec.json")
	task.Save(file, s)
	open(file)
	fmt.Println("已开规划会话", id)
	return nil
}

func submitPlan(p *task.PlanState, version string) {
	*p = task.PlanState{Board: p.Board, Version: version, Round: p.Round + 1, Calls: p.Calls, Phase: task.PlanReview, Report: p.Report, Turn: p.Turn}
}
func planningOp(op string) bool {
	return isMapControl(op) || slices.Contains([]string{"submit", "revise", "approve", "baseline", "tier", "exclude"}, op)
}
func (j *runner) planControl(m task.Message) (*task.PlanState, error) {
	if !j.Planning() || j.Stopped || j.Gate.Done || j.Gate.Paused || j.Gate.Quota || len(m.Args) == 0 {
		return nil, errors.New("当前没有可处理的规划页")
	}
	p := *j.Plan
	if p.Phase == task.PlanInstalling || p.Phase == task.PlanReview {
		return nil, errors.New("正在处理这一版，请等待回执")
	}
	b, e := brief()
	if e != nil {
		return nil, e
	}
	args := m.Args
	if p.Phase == task.PlanManaging || isMapControl(m.Op) {
		return j.mapControl(b, p, m)
	}
	if m.Op == "submit" {
		if len(args) != 1 || p.Turn != "" {
			return nil, errors.New("规划会话正在处理这一轮")
		}
		d, e := b.ReadDraft()
		if e != nil {
			return nil, e
		}
		if d.Digest() != args[0] {
			return nil, errOldPanel
		}
		if e = b.Freeze(task.Dir, d); e != nil {
			return nil, e
		}
		var code string
		if b.Amendment != "" && d.Map != nil {
			if e = task.Try(func() { code = j.readContent().Code; j.pin(code) }); e != nil {
				return nil, e
			}
			if p.SplitFrom != "" && p.Board != nil && code != p.SplitFrom {
				return nil, errors.New("原来的改动已变化，先核对移交")
			}
		}
		submitPlan(&p, d.Digest())
		p.SplitFrom = code
		return &p, nil
	}
	if args[0] != p.Report || p.Report == "" {
		return nil, errOldPanel
	}
	if m.Op == "revise" && len(args) == 2 && strings.TrimSpace(args[1]) != "" && len(args[1]) <= 16<<10 {
		p.Phase, p.Feedback, p.Response, p.Sent, p.Problem = task.Chatting, args[1], true, false, "已请规划补充"
		return &p, nil
	}
	if p.Phase != task.PlanWaiting {
		return nil, errOldPanel
	}
	if e = b.Live(p.Version); e != nil {
		return nil, e
	}
	r, e := flow.ReadPlanReport(task.Dir, p.Report)
	if e != nil {
		return nil, e
	}
	if r.Input.Instance != task.Instance() || r.Input.Draft != p.Version || r.Revision != p.Revision {
		return nil, errOldPanel
	}
	if m.Op == "tier" && len(args) == 2 {
		p.Level = args[1]
	}
	v, e := b.Proposal(task.Home, r, false, p.Level)
	if e != nil {
		return nil, e
	}
	o := v.Order
	if m.Op != "tier" && p.ChoiceID != v.Revision {
		return nil, errors.New("客户端配置已变更")
	}
	p.ChoiceID = v.Revision
	switch m.Op {
	case "exclude":
		if len(args) != 3 || args[2] != "不做" || o.Map == nil || !slices.Contains(o.Map.Excluded, args[1]) {
			return nil, errOldPanel
		}
		p.Choices = maps.Clone(p.Choices)
		if p.Choices == nil {
			p.Choices = map[string]string{}
		}
		p.Choices[args[1]] = args[2]
	case "tier":
		if len(args) != 2 {
			return nil, errOldPanel
		}
	case "baseline":
		if len(args) != 3 || !slices.ContainsFunc(o.Before.Questions, func(x evidence.Failure) bool { return x.ID == args[1] }) {
			return nil, errOldPanel
		}
		page, e := agreement.Parse(o.Raw)
		if e != nil {
			return nil, e
		}
		if args[2] != evidence.Fix && (args[2] != evidence.Leave || !slices.ContainsFunc(page.Criteria, func(a agreement.Criterion) bool { return a.ID == args[1] && o.Before.CanLeave(a) })) {
			return nil, errors.New("本次验收必须修复")
		}
		p.Choices = maps.Clone(p.Choices)
		if p.Choices == nil {
			p.Choices = map[string]string{}
		}
		p.Choices[args[1]] = args[2]
	case "approve":
		if len(args) != 1 || p.Turn != "" {
			return nil, errors.New("本轮规划还没结束")
		}
		o.Decisions = p.Choices
		if _, e = o.Page(); e != nil {
			return nil, e
		}
		if o.Map != nil {
			if o.SplitFrom != "" {
				var code string
				if e = task.Try(func() { code = j.readContent().Code }); e != nil {
					return nil, e
				}
				if code != o.SplitFrom {
					return nil, errors.New("原候选已改变，请重新核对每块归属")
				}
			}
			if o.Parent != p.Board.Active() {
				return nil, errOldPanel
			}
			page, err := o.Page()
			if err != nil {
				return nil, err
			}
			if _, err = p.Board.Adopt(task.Instance(), o.Digest(), o.Map.Map, page); err != nil {
				return nil, err
			}
		}
		if o.Map == nil && o.SignedID() == "" {
			if e = checkClients(o.Developer, o.Reviewer); e != nil {
				return nil, e
			}
		}
		p.Phase, p.Automatic = task.PlanInstalling, false
	default:
		return nil, errOldPanel
	}
	p.Problem = ""
	return &p, nil
}

func (j *runner) planEvent(d facts) {
	if d.Plan == nil || !j.Planning() {
		task.Check(errors.New("规划事件顺序不符"))
	}
	p := *d.Plan
	if p.Phase == task.PlanManaging {
		if p.Board == nil || p.Board.Revision == "" || j.Plan.Board.Active() != p.Board.Active() && j.Plan.Phase != task.PlanInstalling {
			task.Check(errors.New("缺少总图批准记录"))
		}
		if j.Plan.Board.Key() != p.Board.Key() {
			j.MarkProgress("map:" + p.Board.Key())
		}
	}
	if p.Phase == task.PlanApproved {
		if d.Build == nil || d.Build.Order == "" || j.Plan.Phase != task.PlanInstalling {
			task.Check(errors.New("缺少批准"))
		}
		c := *d.Build
		if p.Change != "" {
			j.changedPlan(p)
			j.Gate.Resegment(c.Segments)
		}
		j.CurrentBuild = &c
		task.Config.Activate(j.CurrentBuild)
		j.Gate.Segments = c.Segments
		if c.Segments == 1 {
			j.Gate.Segments = 0
		}
		j.MarkProgress("approved:" + c.Order)
	}
	j.Plan = &p
}
func (j *runner) planTurn(m task.Message) {
	if !j.Planning() {
		return
	}
	p := j.Plan
	switch m.PlanEvent {
	case "start":
		p.Turn = m.Turn
		if p.Sent {
			p.Response = false
		}
	case "stop":
		if p.Turn == m.Turn || p.Turn == "" {
			p.Turn = ""
			if m.Error == "quota" {
				p.Phase, p.Problem = task.PlanHeld, "规划客户端登录或额度不可用"
			}
		}
	case "session":
		p.Turn = ""
		if p.Response {
			p.Sent = false
		}
	}
}

func planReason(err error) string {
	if errors.Is(err, errOldPanel) {
		return "这一版已经变了"
	}
	why, _, _ := strings.Cut(err.Error(), "，请")
	if strings.Contains(why, "请") {
		return "约定未满足当前步骤的要求"
	}
	return why
}

func selectedAnswer(q task.Request, a string) (how, text string) {
	how, text = "ok", a
	for _, o := range q.Options {
		if o.Key == a {
			how, text = o.Kind, o.Text
		}
	}
	return
}
func (j *runner) prepareAnswer(d *facts) {
	m, g := d.Message, j.Gate
	if len(m.Args) != 2 || j.Stopped || j.Planning() || g.Paused || g.Done || g.Wait == nil || g.Wait.Kind != "question" || g.Wait.ID != number(m.Args[0]) {
		return
	}
	how, text := selectedAnswer(j.Question, m.Args[1])
	if how == "hold" {
		return
	}
	if how == "contract" {
		v := facts{Message: &task.Message{Op: "amend", Args: []string{task.Num(g.Contract), j.Question.Question + " · " + text}}}
		if e := j.prepareAmend(&v); e != nil {
			d.Refusal = planReason(e)
			return
		}
		d.Plan, d.Build = v.Plan, v.Build
		return
	}
	b, e := flow.Clarify(task.Home, task.ID, task.Config, g.Contract, flow.Answer{Number: g.Wait.ID, Question: j.Question.Question, Text: text})
	if e != nil {
		d.Refusal = e.Error()
		return
	}
	d.Build = &b
}
