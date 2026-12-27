package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/exercise"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/task"
)

func (v *livePage) offerPreview(o flow.Order, preparing bool) {
	if preparing && o.Design == nil {
		return
	}
	text := "在浏览器打开本次稿件或操作记录？"
	a := o.Project.App
	if !preparing && o.SignedID() == "" && a.Start != "" && a.Isolated && a.Interface(false) != "cli" {
		text = "从已验副本启动应用并打开预览？ " + a.Start
	}
	v.more("v", "看稿件或应用", "drawer", "v")
	v.Confirm["v"] = text
}

// A human preview can use only the tree covered by the displayed receipts.
// Once integration succeeded, a preview of the original candidate would be
// misleading even if its worktree happened to be completely clean.
func previewProof(dir, instance string, s *task.State, c task.Spec, p agreement.Page) (flow.Input, error) {
	g := s.Gate
	var in flow.Input
	if g == nil || s.Stopped || g.Paused || g.Quota || len(s.Held) > 0 || s.Stage != "" {
		return in, errOldPanel
	}
	in = flow.Input{Stage: "review", Reports: s.Reports, Instance: instance, Order: c.Order}
	prefix := task.Num(g.Segment) + "/" + task.Num(g.Contract) + "/"
	cert := s.Reports[prefix+"review"]
	in.Key = strings.Split(cert.Key, "/")
	if !in.Valid() || !strings.HasPrefix(cert.Key, prefix) {
		return in, errOldPanel
	}
	code := in.Key[2]
	if g.Done {
		if s.Delivery == nil || s.Delivery.Status != task.Applied || s.Delivery.Code != code {
			return in, errOldPanel
		}
	} else {
		w := g.Wait
		if w == nil || w.Kind != "deliver" || w.Key == nil || w.Key.Code != code || in.Key[3] != agreement.Digest(w.Key.Table) {
			return in, errOldPanel
		}
	}
	if e := in.FinalProof(dir, code, p); e != nil {
		return in, e
	}
	if d := s.Delivery; d != nil && (g.Done || deliveryPage(s) && d.Status == task.Reviewed) && d.NeedsCheck() {
		in.Stage = "integrate"
		in.Transfer = &d.Transfer
		in.Key[2], in.Key[4] = d.Tree, d.Head
		if e := in.Integrated(dir); e != nil {
			return in, e
		}
	}
	return in, nil
}

func previewImages(v *exercise.Preview, in flow.Input) error {
	cert := in.Reports[in.Slot(in.Stage)]
	record, e := flow.Restore(task.Dir, cert)
	if e != nil {
		return e
	}
	if r := record.Trial; r != nil {
		files, e := r.Evidence(filepath.Join(task.Dir, cert.Dir, "proof"))
		if e != nil {
			return e
		}
		for _, obs := range r.Observations {
			caption := obs.ID + " · " + obs.Action + " · " + obs.Seen
			if r.Visual() {
				v.Pictures = append(v.Pictures, exercise.Picture{Caption: caption, Data: files[obs.Artifact]})
			} else {
				v.Checks = append(v.Checks, caption)
			}
		}
	}
	return nil
}

func previewTask(c task.Spec, s *task.State, version string, openBrowser bool) error {
	if version == "" || s.Stopped || s.Gate == nil || s.Gate.Paused || s.Gate.Quota || len(s.Held) > 0 || s.Service != nil || c.Inquiry != nil {
		return errOldPanel
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	var o flow.Order
	var err error
	preparing := s.Planning()
	if preparing {
		if s.Plan.Phase != task.PlanWaiting {
			return errOldPanel
		}
		o, err = flow.Proposed(task.Home, task.ID, s.Plan.ChoiceID)
	} else {
		o, err = flow.Load(task.Home, task.ID, c)
	}
	if err != nil {
		return err
	}
	p, err := agreement.Parse(o.Raw)
	if err != nil {
		return err
	}
	view := exercise.Preview{Title: p.Title}
	if o.Design != nil {
		if err = o.Design.Bundle.Preview(task.Home, &view); err != nil {
			return err
		}
		view.Code = o.Design.Bundle.ID()
	}
	var lab *exercise.Lab
	if preparing || o.SignedID() != "" {
		// At approval only allow the signed assets. Never launch project
		// commands before the approved task has completed its checks.
		if o.Design == nil {
			return errors.New("没有可预览的设计稿")
		}
	} else {
		in, e := previewProof(task.Dir, task.Instance(), s, c, p)
		if e != nil {
			return e
		}
		view.Code = in.Key[2]
		for _, a := range p.Criteria {
			if a.Kind == agreement.Human {
				view.Checks = append(view.Checks, a.ID+" · "+a.Text)
			}
		}
		if err = previewImages(&view, in); err != nil {
			return err
		}
		app := o.Project.App
		if app.Start != "" {
			view.Command = app.Start
			if !app.Isolated {
				view.Checks = append(view.Checks, "未确认隔离，不启动应用。")
			} else {
				dir, e := os.MkdirTemp("", "fw-preview-")
				if e != nil {
					return e
				}
				defer os.RemoveAll(dir)
				source := filepath.Join(dir, "checked")
				if e = (project.Git{Dir: o.Root}).Export(ctx, view.Code, source); e != nil {
					return e
				}
				view.Directory = source
				if app.Interface(false) != "cli" {
					lab = &exercise.Lab{Lab: evidence.Lab{Dir: dir, Home: task.Home, User: os.Getenv("HOME"), Hidden: []string{o.Root + "/.git", o.Tree + "/.git"}}, App: app, Source: source, Out: filepath.Join(dir, "out")}
				}
			}
		} else {
			view.Directory = o.Tree
		}
	}
	if _, e := checkPanelVersion(version); e != nil {
		return e
	}
	monitor, finished := context.WithCancel(ctx)
	defer finished()
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-monitor.Done():
				return
			case <-tick.C:
				if _, e := checkPanelVersion(version); e != nil {
					cancel()
					return
				}
			}
		}
	}()
	return view.Show(ctx, lab, func(link string) error {
		if _, e := checkPanelVersion(version); e != nil {
			return e
		}
		fmt.Println(link)
		fmt.Println("只在本机预览，20 分钟后关闭。按回车结束。")
		if openBrowser {
			openCtx, end := context.WithTimeout(ctx, 5*time.Second)
			defer end()
			if exec.CommandContext(openCtx, "/usr/bin/open", link).Run() != nil {
				fmt.Println("请在浏览器打开上面的本机地址")
			}
		}
		go func() { _, _ = bufio.NewReader(os.Stdin).ReadString('\n'); cancel() }()
		return nil
	})
}
