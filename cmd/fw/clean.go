package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/ckanner/flywheel/internal/channel"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/task"
	"github.com/ckanner/flywheel/internal/terminal"
)

func checkRetirement(s *task.State) (project.Git, project.Retirement, error) {
	var r project.Retirement
	var g project.Git
	p := s.Delivery
	if s.Gate == nil || !s.Gate.Done || p == nil || p.Status != task.Applied || p.Tree != s.Delivered || s.Cleanup || s.ReleaseWarning != "" || s.Mailbox != "" {
		return g, r, errors.New("没有已确认的本地交付，或信箱没有归还")
	}
	c := task.OptionalSpec()
	c.Activate(s.CurrentBuild)
	o, e := flow.Load(task.Home, task.ID, c)
	if e != nil {
		return g, r, e
	}
	work := filepath.Join(task.Home, "work", task.ID)
	if o.Tree != filepath.Join(work, "tree") || o.Commit != p.From || o.Target != p.Branch || o.Tree != task.FixedTree {
		return g, r, errors.New("交付和工作树身份不符")
	}
	if st, e := os.Lstat(filepath.Dir(work)); e != nil || !st.IsDir() {
		return g, r, errors.New("工作目录有变化")
	}
	r = project.Retirement{Agent: c.Dev.Agent, Work: work, Instance: task.Instance(), Order: c.Order, Transfer: p.Transfer, Base: o.Base, Planning: c.Brief != "", Bring: o.Project.Paths.Bring}
	g = project.Git{Dir: o.Root}
	return g, r, nil
}
func cleanDelivery(ctx context.Context, want, apply string) (string, error) {
	p, e := readPublished()
	if e != nil {
		return "", e
	}
	g, r, e := checkRetirement(p.State)
	if e != nil {
		return "", e
	}
	v := pageVersion(task.Instance(), r.Order, p.State)
	if want != "" {
		if want != v {
			return "", errOldPanel
		}
		apply = r.Key()
	}
	if apply != "" && apply != r.Key() {
		return "", errors.New("清理确认码与交付不同")
	}
	if e = g.Retire(ctx, r, ""); e != nil {
		return "", e
	}
	if apply == "" {
		return fmt.Sprintf("保留交付和元数据，停止会话并清理 %s 中的任务工作树。\n确认后运行 fw clean %s --apply %s", r.Work, task.ShellArg(task.ID), r.Key()), nil
	}
	if !p.StopComplete {
		c := exec.CommandContext(ctx, task.Self, "ctl", "stop", task.ID)
		c.Env = append(os.Environ(), panelEnv+"="+v)
		if b, e := c.CombinedOutput(); e != nil {
			return "", fmt.Errorf("等待任务停止 %w %s", e, b)
		}
	}
	lock, e := proc.Lock(task.Dir+"run.lock", time.Now().Add(proc.ExitWait))
	if e != nil {
		return "", e
	}
	defer lock.Close()
	if e = task.CheckInstance(false); e != nil {
		return "", e
	}
	if !proc.StopComplete() || !task.Current() {
		return "", errors.New("停止尚未确认")
	}
	task.LoadSpec()
	final := replay(false)
	again, receipt, e := checkRetirement(final.State)
	if e != nil {
		return "", e
	}
	if !final.Stopped || !final.StopComplete || again != g || receipt.Key() != apply {
		return "", errors.New("交付记录已变化")
	}
	if e = g.Retire(ctx, r, apply); e != nil {
		return "", e
	}
	return "工作树已清理。保留任务、改动和验收证据。", nil
}
func archiveAction(a []string) error {
	if len(a) < 2 {
		return errors.New("需要任务编号")
	}
	if len(a) == 3 && a[0] == "show" && a[2] == "v" {
		task.Init("preview", a[1])
	} else {
		task.Init("view", a[1])
	}
	if !task.Attach() {
		return errOldPanel
	}
	ok, _, err := task.BindInstance("state", task.Instance())
	if err != nil {
		return err
	}
	if !ok {
		return errOldPanel
	}
	ctx := context.Background()
	switch a[0] {
	case "attach-design":
		if len(a) != 3 {
			return errOldPanel
		}
		return bindArt(a[2])
	case "inbox":
		if len(a) != 2 {
			return errors.New("用法 fw inbox 任务号")
		}
		st, e := channel.Open(task.Home, "lark")
		if e != nil {
			return e
		}
		rows, e := st.Inbox(task.ID, task.Instance())
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(rows)
	case "learn":
		if len(a) > 4 {
			return errors.New("用法 fw learn 任务号 [propose | accept 编号 | reject 编号 | forget 编号]")
		}
		p, e := readPublished()
		if e != nil {
			return e
		}
		spec := task.OptionalSpec()
		spec.Activate(p.CurrentBuild)
		v, e := learn(ctx, spec, p.State, a[2:])
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(v)
	case "map":
		if len(a) != 2 {
			return errors.New("用法 fw map 任务号")
		}
		p, e := readPublished()
		if e != nil {
			return e
		}
		if p.State == nil || p.Plan == nil || p.Plan.Board == nil {
			return errors.New("没有已批准的总图")
		}
		v := p.Plan.Board
		order, e := flow.MapOrder(task.Home, a[1], v.Revision)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"key": v.Key(), "phase": p.Plan.Phase, "map": order.Map.Map, "board": v,
		})
	case "capture":
		if len(a) != 2 {
			return errors.New("用法 fw capture 任务号")
		}
		w, err := flow.LiveWindow(task.Dir, task.Instance())
		if err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, w.Instructions())
		return nil
	case "offer":
		if len(a) != 2 {
			return errors.New("用法 fw offer 任务号")
		}
		p, e := readPublished()
		if e != nil {
			return e
		}
		o, e := offer(task.Home, a[1], task.Instance(), task.OptionalSpec(), p.State)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(o)
	case "show":
		if len(a) != 3 {
			return errors.New("用法 fw show 任务号 d|l|e|v")
		}
		p, e := readPublished()
		if e != nil {
			return e
		}
		c := task.OptionalSpec()
		c.Activate(p.CurrentBuild)
		if a[2] == "v" {
			return previewTask(c, p.State, pageVersion(task.Instance(), c.Version(), p.State), false)
		}
		page, e := drawer(ctx, a[1], c, p.State, a[2])
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(page)
	case "clean":
		var apply string
		if len(a) == 4 && a[2] == "--apply" && a[3] != "" {
			apply = a[3]
		} else if len(a) != 2 {
			return errors.New("用法 fw clean 任务号 [--apply 确认码]")
		}
		note, e := cleanDelivery(ctx, "", apply)
		if e == nil {
			fmt.Println(note)
		}
		return e
	case "clean-pane":
		if len(a) != 3 || a[2] == "" || os.Getenv("REX_BLOCK") == "" {
			return errOldPanel
		}
		note, e := cleanDelivery(ctx, a[2], "")
		page := panel.Page{ID: a[1], Title: "工作树", Status: note, State: panel.Delivered, Actions: []panel.Button{{Key: "q", Text: "关闭"}}}
		if e != nil {
			page.State, page.Status, page.Detail = panel.Broken, "清理未完成", e.Error()
		}
		return terminal.Run(ctx, terminal.Source{CanQuit: true, Read: func(context.Context) (terminal.Screen, error) {
			return terminal.Screen{Page: page, Version: a[2], Reduce: true}, nil
		}, Do: func(_ context.Context, i terminal.Intent) (terminal.Result, error) {
			return terminal.Result{Close: i.Key == "q"}, nil
		}})
	}
	return errors.New("未知操作")
}
