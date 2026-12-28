package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"os"
	"path/filepath"
	"strings"
)

func beginInquiry(id, dir, root string, in flow.ReviewRequest) error {
	p := flow.Prepare{Home: task.Home, ID: id, Root: root}
	s, e := p.Inquiry(context.Background(), in)
	if e != nil {
		return e
	}
	if e = checkClients(task.Client{Command: s.Dev.Command}); e != nil {
		return e
	}
	file := filepath.Join(dir, s.Version()+".spec.json")
	task.Save(file, s)
	open(file)
	fmt.Println("已开独立评审", id, s.Inquiry.Commit)
	return nil
}

type inspectionReceipt struct {
	Key, Instance string
	flow.Inspection
}

func inspectStage(key, out string) error {
	q := task.Config.Inquiry
	if q == nil || key != task.Config.Version() {
		return errors.New("审查材料已过期")
	}
	w := flow.InspectJob{Spec: task.Config, Home: task.Home, ID: task.ID, User: os.Getenv("HOME"), Binary: task.Self, Instance: task.Instance(), Out: out}
	res, e := w.Run(context.Background())
	if e != nil {
		res.Problem = e.Error()
	}
	if e = proc.InJob("inspect", out, key); e != nil {
		return e
	}
	task.Save(out+"/report.json", inspectionReceipt{key, task.Instance(), res})
	return nil
}

func (j *runner) pollInspection() {
	s := j.State
	key := task.Config.Version()
	if s.Gate.Paused || s.Gate.Quota || s.Mailbox != "" || len(s.Held) > 0 || j.job != nil && (j.job.Kind != "inspect" || j.job.Key != key) {
		if j.job != nil {
			j.cancel()
		}
		return
	}
	if j.job == nil {
		dir := task.Dir + "rounds/1/inspect-" + task.Token()
		tree, out := dir+"/tree", dir+"/out"
		task.Mk(tree)
		task.Mk(out)
		env := append(hook.CleanEnv(true), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_OUT="+out)
		j.job = proc.Start("inspect", []string{task.Self, "stage", task.ID, "inspect", key}, tree, out, j.callEnv(env), key)
		return
	}
	if !j.job.Done() {
		return
	}
	var v inspectionReceipt
	ok, e := j.job.Result()
	if ok && e == nil {
		e = task.ReadJSON(j.job.Out+"/report.json", &v)
	}
	q := task.Config.Inquiry
	invalid := !ok || e != nil || v.Key != key || v.Instance != task.Instance() || v.Attempted != 1 || v.Sample == nil || v.Sample.Door != q.Reviewer.Door || (v.Report == nil) == (v.Sample.Fault == nil) || v.Report != nil && (v.Report.Commit != q.Commit || v.Report.Reviewer != q.Reviewer.Door || v.Report.Limit != flow.WeakReview || len(v.Report.Checked) == 0)
	j.cancel()
	if invalid {
		msg := "未收到本次独立评审的有效回执"
		if e != nil {
			msg = e.Error()
		} else if v.Key == key && v.Instance == task.Instance() && v.Problem != "" {
			msg = v.Problem
		}
		v.Report = nil
		v.Sample = &task.Sample{Door: q.Reviewer.Door, Fault: &task.Failure{Door: q.Reviewer.Door, Kind: task.Unknown, Detail: msg}}
		v.Attempted = 0
	}
	j.record("inspect.result", facts{Sample: v.Sample, Report: v.Report, Attempted: v.Attempted})
}

func describeInquiry(s published, spec task.Spec) livePage {
	q := spec.Inquiry
	v := livePage{bindings: map[string][]string{}}
	v.Version = pageVersion(task.Instance(), spec.Version(), s.State)
	v.Confirm = map[string]string{"x": "停止独立评审？"}
	p := &v.Page
	p.ID, p.Title, p.Tag, p.Status, p.Detail = task.ID, spec.Name, "审一下", s.Line, flow.WeakReview
	p.Now = []panel.Row{{State: panel.Verified, Text: "版本 " + shortCode(q.Commit), Right: "作者 " + q.Author + " · 评审 " + q.Reviewer.Door, Note: q.Scope}}
	state, k := "working", ""
	p.State = panel.Working
	switch {
	case s.Stopped:
		p.State, state = panel.Paused, "idle"
	case s.Report != nil:
		r := s.Report
		p.Status, p.State, state = r.Title, panel.Delivered, "done"
		p.Sections = append(p.Sections, textSection("结论", r.Summary))
		p.Now = append(p.Now, panel.Row{State: panel.Verified, Text: fmt.Sprintf("核对阅读证据 %d 条", len(r.Checked)), Note: "抽查引文不能证明审遍每一行"})
		if len(r.Skipped) > 0 {
			p.Now = append(p.Now, panel.Row{State: panel.Returned, Text: fmt.Sprintf("跳过 %d 个文件", len(r.Skipped)), Note: strings.Join(r.Skipped, " · ")})
		}
		for _, f := range r.Rows {
			right := f.Severity
			if f.Advisory != "" {
				right = "仅供参考 · " + f.Advisory
			}
			p.Sections = append(p.Sections, panel.Section{Title: fmt.Sprintf("%s · %d–%d", f.Path, f.Start, f.End), Right: right, Rows: []panel.Row{{Text: f.Impact, Note: f.Trigger, Strong: true}, {Text: f.Quote, Note: f.Fix}}})
		}
	case s.Service != nil:
		state, k = v.showFailure(s.Service, spec.Limits)
	case s.Gate.Paused || len(s.Held) > 0:
		state, k, p.State = "blocked", "question", panel.Paused
		v.button("p", "继续", "resume")
	case s.Gate.Quota:
		p.State = panel.Quota
		v.button("p", "额度已恢复", "quota", "back")
	default:
		v.button("p", "暂停", "pause")
	}
	if !s.Stopped {
		if s.Report != nil {
			v.button("e", "证据", "drawer", "e")
		} else if !s.Gate.Paused && s.Service == nil {
			v.button("f", "换一种", "pick")
		}
		v.button("l", "日志", "drawer", "l")
		v.button("z", "放大", "zoom")
		v.button("x", "停止", "stop")
	}
	v.Status = host.ProgramStatus(state, k, p.Status, -1)
	return v
}
