package main

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/task"
)

func publishOp(s string) bool             { return s == "push" || s == "pr" }
func (j *runner) publishing() bool        { return j.Public != nil && j.Public.Pending }
func publicKey(p task.Publication) string { return agreement.Digest(string(task.JSON(p))) }
func publicRef(o flow.Order, tree string) string {
	return "flywheel/" + agreement.Digest(o.Digest() + "\n" + tree)[:20]
}

func (j *runner) publicIntent(d *facts) error {
	m := d.Message
	g := *j.Gate
	t := task.Snapshot{Code: d.Code, Table: d.Table}
	if task.Config.Order == "" || len(m.Args) != 1 || j.Stopped || j.publishing() || j.Stage != "" || j.job != nil || g.Quota || j.Session != "idle" || !g.Merge(number(m.Args[0]), gate.Seen{Code: t.Code, Table: t.Table, Session: j.Session}) {
		return errors.New("当前交付页、版本或返工确认不符")
	}
	o, err := flow.Load(task.Home, task.ID, task.Config)
	if err != nil {
		return err
	}
	if err = validateSpec(); err != nil {
		return err
	}
	page, err := o.Page()
	if err != nil {
		return err
	}
	repo := project.Git{Dir: o.Root}
	ctx := context.Background()
	if err = repo.Verify(ctx, o.Commit, o.Tree); err != nil {
		return err
	}
	if o.Origin == "" || o.Origin != repo.Origin(ctx) {
		return errors.New("批准时的 origin 缺失、已更改或不支持")
	}
	if err = j.integrationProof(t, task.Transfer{Code: t.Code}).FinalProof(task.Dir, t.Code, page); err != nil {
		return err
	}
	if err = flow.CheckOrigin(task.Home, o.FromReport); err != nil {
		return err
	}
	p := task.Publication{Instance: task.Instance(), Order: task.Config.Order, Page: j.Gate.Wait.ID, Request: d.ID, Op: m.Op, Origin: o.Origin, Pending: true}
	if o.FromReport != nil {
		p.Issue = o.FromReport.Issue
	}
	prev := j.Public
	if deliveryPage(j.State) {
		if j.Delivery.Status != task.Reviewed {
			return errors.New("合成版本尚未确认")
		}
		p.Transfer = j.Delivery.Transfer
		if p.NeedsCheck() {
			if err = j.integrationProof(t, p.Transfer).Integrated(task.Dir); err != nil {
				return err
			}
		}
	} else if prev != nil && prev.Order == p.Order && prev.Code == t.Code && prev.Tree == t.Code && prev.Head == o.Commit {
		p.Transfer = prev.Transfer
	} else {
		p.Transfer, err = repo.Side(ctx, o.Commit, t.Code, o.Target, page.Title)
		if err != nil {
			return err
		}
	}
	if p.Branch != o.Target || p.From != o.Commit || p.Code != t.Code {
		return errors.New("推送内容已过期")
	}
	p.Ref = publicRef(o, p.Tree)
	if prev != nil && prev.Order == p.Order && prev.Transfer == p.Transfer && prev.Ref == p.Ref && prev.Origin == p.Origin {
		p.Pushed, p.URL = prev.Pushed, prev.URL
	}
	if m.Op == "pr" && (!p.Pushed || project.GitHub(p.Origin) == "") {
		return errors.New("尚未推送到 GitHub")
	}
	if p.URL != "" {
		return errors.New("已经记录了 PR")
	}
	task.PinTree(p.End)
	if ready, why := j.checkPage(d); !ready || why != "" || d.Code != t.Code || d.Table != t.Table || d.Refusal != "" || task.ControlPending(task.Dir+"in/", false) {
		return errors.New("准备推送时交付页已变化")
	}
	if blocked, _, _ := heldBack(j.State, lastLacks(&j.LastGate, task.Awake(), task.QuietWait().Milliseconds()) != "安静"); blocked {
		return errors.New("会话尚未安静")
	}
	d.Public = &p
	return nil
}

func (j *runner) startPublic() {
	if j.job != nil || task.Orphaned() {
		return
	}
	p := *j.Public
	dir := task.Dir + "rounds/" + task.Num(p.Page) + "/publish-" + task.Token()
	tree, out := dir+"/tree", dir+"/out"
	task.Mk(tree)
	task.Mk(out)
	task.Save(out+"/input.json", p)
	key := publicKey(p)
	vars := append(hook.CleanEnv(true), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_OUT="+out)
	if v := os.Getenv("SSH_AUTH_SOCK"); v != "" {
		vars = append(vars, "SSH_AUTH_SOCK="+v)
	}
	j.job = proc.Start("publish", []string{task.Self, "stage", task.ID, "publish", key}, tree, out, vars, key)
}

type remoteResult struct{ Key, URL, Problem string }

func publishStage(key, out, tree string) error {
	var p task.Publication
	if err := task.ReadJSON(out+"/input.json", &p); err != nil {
		return err
	}
	if !p.Pending || key != publicKey(p) || p.Order != task.Config.Order || p.Instance != task.Instance() {
		return errors.New("远端请求已过期")
	}
	o, err := flow.Load(task.Home, task.ID, task.Config)
	if err != nil {
		return err
	}
	page, err := o.Page()
	if err != nil {
		return err
	}
	if p.Origin != o.Origin || p.Branch != o.Target || p.Ref != publicRef(o, p.Tree) || p.From != o.Commit {
		return errors.New("远端请求与约定不同")
	}
	cwd, e := os.Stat(".")
	st, s := os.Stat(tree)
	if e != nil || s != nil || !os.SameFile(cwd, st) {
		return errors.New("不在登记的交付副本中")
	}
	if err = proc.InJob("publish", out, key); err != nil {
		return err
	}
	issue := ""
	if o.FromReport != nil {
		issue = o.FromReport.Issue
	}
	if issue != p.Issue {
		return errors.New("问题单引用不符")
	}
	if err = flow.CheckOrigin(task.Home, o.FromReport); err != nil {
		return err
	}
	r := remoteResult{Key: key}
	r.URL, err = (project.Git{Dir: o.Root}).Publish(context.Background(), p, tree, page.Title)
	if err != nil {
		r.Problem = err.Error()
	}
	task.Point("publish-before-receipt")
	if err = proc.InJob("publish", out, key); err != nil {
		return err
	}
	task.Save(out+"/report.json", r)
	return nil
}

// New judges never initiate network traffic during replay. A retry has
// to be confirmed again and looks up the exact remote tip/PR first.
func (j *runner) finishPublic() {
	p := *j.Public
	key := publicKey(p)
	p.Pending = false
	p.Problem = "远端结果待核实，重新确认时会先查远端"
	if job := j.job; job != nil && job.Kind == "publish" {
		ok, e := job.Result()
		var r remoteResult
		if ok && e == nil && job.Key == key && task.ReadJSON(job.Out+"/report.json", &r) == nil && r.Key == key {
			if r.Problem != "" {
				p.Problem = r.Problem
			} else if p.Op == "push" && r.URL == "" {
				p.Pushed, p.Problem = true, ""
			} else if p.Op == "pr" && p.Pushed && project.ValidPull(project.GitHub(p.Origin), r.URL) {
				p.URL, p.Problem = r.URL, ""
			}
		}
		j.cancel()
	}
	j.record("publish.result", facts{ID: key, Public: &p})
}
func (j *runner) adoptPublic(d facts) {
	p := d.Public
	if p == nil || p.Pending || !j.publishing() || publicKey(*j.Public) != d.ID || p.Request != j.Public.Request || p.Transfer != j.Public.Transfer || p.Ref != j.Public.Ref || p.Origin != j.Public.Origin {
		task.Check(errors.New("推送回执与请求不符"))
	}
	j.Public = p
}

func (v *livePage) publication(s *task.State, o flow.Order) {
	w := s.Gate.Wait
	id := task.Num(w.ID)
	p := s.Public
	tree := w.Key.Code
	if deliveryPage(s) {
		tree = s.Delivery.Tree
	}
	if s.Shelved == w.ID {
		v.Page.Status = "已放着，验过的版本还在"
		v.more("h", "回到交付", "unshelve", id)
	} else {
		v.more("h", "先放着", "shelve", id)
	}
	if o.Origin == "" {
		return
	}
	name := publicRef(o, tree)
	var lines []string
	if p != nil && p.Ref == name && p.Tree == tree {
		if p.Pending {
			v.Page.Status = "正在核对远端 " + p.Ref
			v.Page.Actions[0].Disabled = "等远端回执"
			return
		}
		if p.Pushed {
			lines = append(lines, "已推送 "+p.Ref)
		}
		if p.URL != "" {
			lines = append(lines, p.URL)
		}
		if p.Problem != "" {
			lines = append(lines, p.Problem)
		}
		if len(lines) > 0 {
			v.Page.Sections = append(v.Page.Sections, panel.Section{Title: "远端", Rows: []panel.Row{{Text: strings.Join(lines, " · ")}}})
		}
		if p.URL != "" {
			return
		}
		if p.Pushed {
			if slug := project.GitHub(o.Origin); slug != "" {
				v.more("g", "开合并请求", "pr", id)
				v.Confirm["g"] = "在 " + slug + " 开合并请求，" + name + " → " + o.Target + "？"
			}
			return
		}
	}
	v.more("u", "推送", "push", id)
	v.Confirm["u"] = "推送到 " + o.Origin + " 的 " + name + "？"
}
