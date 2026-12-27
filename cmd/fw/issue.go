package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/flow"
	ghissue "github.com/ckanner/flywheel/internal/issue"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/task"
)

const issueQuestion = "弄清这条 issue 说的是什么，涉及哪里，影响多大，建议如何处理。核实讨论和关联的合并请求。"

func issueMaterial(x ghissue.Snapshot) (flow.Material, error) {
	text, e := x.Data()
	return flow.Material{Source: "issue", Identity: x.URL, Event: x.Digest(), Text: text}, e
}

func fromIssue(ctx context.Context, link string) (flow.Material, error) {
	r, e := ghissue.Parse(link)
	if e != nil {
		return flow.Material{}, e
	}
	x, e := ghissue.Fetch(ctx, ghissue.CLI, r)
	if e != nil {
		return flow.Material{}, e
	}
	return issueMaterial(x)
}

// A pasted issue is always a request for an investigation. No classifier
// reads it first, and even the unattended button cannot grant it authority.
func pastedIssue(text string) string {
	if r, e := ghissue.Parse(text); e == nil {
		return r.URL()
	}
	return ""
}

func issueSource(s task.Spec) (flow.Material, error) {
	q := s.Inquiry
	if q == nil || q.Study == nil || q.Study.Source == "" {
		return flow.Material{}, errors.New("不是 issue 调查")
	}
	m, e := flow.ReadMaterial(task.Home, task.ID, q.Study.Source)
	if e != nil || m.Source != "issue" {
		return flow.Material{}, errors.New("找不到 issue 来源")
	}
	return m, nil
}
func currentIssue(s task.Spec, p *task.State) (flow.Material, error) {
	first, e := issueSource(s)
	if e != nil {
		return first, e
	}
	if p.Study == nil {
		return first, errOldPanel
	}
	for i := len(p.Study.Seen) - 1; i >= 0; i-- {
		m, e := flow.ReadMaterial(task.Home, task.ID, p.Study.Seen[i])
		if e != nil {
			return first, e
		}
		if m.Source == "issue" && m.Identity == first.Identity {
			return m, nil
		}
	}
	return first, nil
}

func samePaper(p *task.State, s task.Spec, instance, paper string) bool {
	return p != nil && !p.Stopped && p.Study.Offered() && p.Study.Paper == paper && instance == task.Instance() && s.Inquiry != nil && s.Inquiry.Study != nil
}
func issuePreview(ctx context.Context, s task.Spec, p *task.State, action, text string) (ghissue.Preview, error) {
	var v ghissue.Preview
	if p == nil || !p.Study.Offered() || p.Stopped {
		return v, errOldPanel
	}
	m, e := currentIssue(s, p)
	if e != nil {
		return v, e
	}
	r, e := ghissue.Parse(m.Identity)
	if e != nil {
		return v, e
	}
	x, e := ghissue.Fetch(ctx, ghissue.CLI, r)
	if e != nil {
		return v, e
	}
	if m.Event != x.Digest() {
		return v, fmt.Errorf("讨论有更新。先运行 fw issue %s refresh", task.ID)
	}
	return ghissue.Plan(x, task.Instance(), p.Study.Paper, action, text)
}
func confirmIssue(ctx context.Context, s task.Spec, v ghissue.Preview, key string) (ghissue.Receipt, error) {
	return ghissue.Send(ctx, ghissue.CLI, filepath.Join(task.Dir, "outgoing", "github"), v, key, func() bool {
		p, e := readPublished()
		if e != nil || !samePaper(p.State, s, v.Instance, v.Paper) || task.CheckInstance(false) != nil {
			return false
		}
		m, e := currentIssue(s, p.State)
		return e == nil && v.URL == m.Identity && m.Event == v.Revision
	})
}

func issueEntry(a []string) error {
	usage := errors.New("用法 fw issue 任务号 reply --text 内容 | close | refresh，回复和关闭需再加 --apply 预览编号")
	if len(a) < 2 {
		return usage
	}
	task.Init("view", a[0])
	if !task.Attach() {
		return errOldPanel
	}
	if ok, _, e := task.BindInstance("state", task.Instance()); !ok || e != nil {
		return errOldPanel
	}
	task.LoadSpec()
	s := task.Config
	f := flag.NewFlagSet("fw issue", flag.ContinueOnError)
	body := f.String("text", "", "回复原文")
	key := f.String("apply", "", "预览编号")
	if f.Parse(a[2:]) != nil || f.NArg() != 0 {
		return usage
	}
	p, e := readPublished()
	if e != nil {
		return e
	}
	ctx := context.Background()
	switch a[1] {
	case "refresh":
		if len(a) != 2 || p.Stopped {
			return usage
		}
		m, e := currentIssue(s, p.State)
		if e != nil {
			return e
		}
		next, e := fromIssue(ctx, m.Identity)
		if e != nil {
			return e
		}
		if m.Event == next.Event {
			fmt.Println("没有新材料")
			return nil
		}
		id, e := flow.SaveMaterial(task.Home, task.ID, next)
		if e != nil {
			return e
		}
		c := exec.CommandContext(ctx, task.Self, "ctl", "study-input", task.ID, id)
		c.Env = append(os.Environ(), panelEnv+"="+pageVersion(task.Instance(), s.Version(), p.State))
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		return c.Run()
	case "reply", "close":
		v, e := issuePreview(ctx, s, p.State, a[1], *body)
		if e != nil {
			return e
		}
		if *key == "" {
			fmt.Printf("%s\n核对后在同一命令末尾加 --apply %s\n", v.Summary(), v.Key())
			return nil
		}
		rec, e := confirmIssue(ctx, s, v, *key)
		if e != nil {
			return e
		}
		fmt.Println("GitHub 已确认", rec.URL)
		return nil
	}
	return usage
}

func (d *dashboard) issueButtons(v *livePage, p published) {
	if p.State == nil || p.Stopped || !p.Study.Offered() {
		return
	}
	m, e := issueSource(d.spec)
	if e != nil {
		return
	}
	v.Page.Sections = append(v.Page.Sections, textSection("原 issue", m.Identity))
	x := d.outbound.Load()
	if x != nil && x.Instance == task.Instance() && x.Paper == p.Study.Paper && x.URL == m.Identity {
		v.Version = agreement.Digest(v.Version + x.Key())
		v.Page.Full = true
		v.Page.Status = "准备发往 GitHub · 尚未发送"
		v.Page.Sections = []panel.Section{textSection("请核对账号、对象和全文", x.Summary())}
		v.Page.Now = []panel.Row{{Text: "取消后可重新编辑"}}
		v.Page.Actions = nil
		v.More = nil
		v.bindings = map[string][]string{}
		v.Confirm = map[string]string{"g": "确认将上面的操作发往 GitHub？"}
		v.Inputs = nil
		v.button("b", "取消", "issue-cancel", x.Key())
		v.button("g", "确认发送", "issue-send", x.Key())
		return
	}
	v.more("y", "回复 issue", "issue-plan", "reply")
	v.Inputs["y"] = "写下要公开回复的原文，下一步预览"
	v.more("o", "关闭 issue", "issue-plan", "close")
}
func (d *dashboard) issueAction(ctx context.Context, p published, args []string) (string, error) {
	if len(args) < 2 {
		return "", errOldPanel
	}
	if args[0] == "issue-plan" {
		body := ""
		if len(args) == 3 {
			body = args[2]
		}
		v, e := issuePreview(ctx, d.spec, p.State, args[1], body)
		if e != nil {
			return "", e
		}
		now, e := readPublished()
		if e != nil || !samePaper(now.State, d.spec, v.Instance, v.Paper) {
			return "", errOldPanel
		}
		d.outbound.Store(&v)
		return "请核对外发内容", nil
	}
	x := d.outbound.Load()
	if x == nil || x.Key() != args[1] || !d.outbound.CompareAndSwap(x, nil) {
		return "", errOldPanel
	}
	if args[0] == "issue-cancel" {
		return "已取消", nil
	}
	if args[0] != "issue-send" {
		return "", errOldPanel
	}
	r, e := confirmIssue(ctx, d.spec, *x, args[1])
	if e != nil {
		return "", e
	}
	return strings.TrimSpace("GitHub 已确认 " + r.URL), nil
}
