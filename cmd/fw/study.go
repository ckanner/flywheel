package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/channel"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

func beginStudy(id, dir, root string, in flow.SearchRequest) error {
	p := flow.Prepare{Home: task.Home, ID: id, Root: root}
	spec, e := p.Investigate(context.Background(), in)
	if e != nil {
		return e
	}
	if e = checkClients(task.Client{Command: spec.Dev.Command}); e != nil {
		return e
	}
	path := filepath.Join(dir, spec.Version()+".spec.json")
	task.Save(path, spec)
	open(path)
	fmt.Println("已开只读调查", id, spec.Inquiry.Commit)
	return nil
}
func studyStage(kind, key, out string) error {
	var in flow.StudyInput
	if err := task.ReadJSON(out+"/input.json", &in); err != nil {
		return err
	}
	if in.Key() != key || in.Prior.Stage() != kind || task.Instance() != in.Instance || in.Spec != task.Config.Version() {
		return errors.New("调查请求已过期")
	}
	j := flow.StudyJob{InspectJob: flow.InspectJob{Spec: task.Config, Home: task.Home, ID: task.ID, User: os.Getenv("HOME"), Binary: task.Self, Out: out}, Dir: task.Dir}
	if e := channel.Enrich(&j); e != nil {
		return e
	}
	res, e := j.Research(context.Background(), in)
	if e != nil {
		res.Problem = limitedNote(e.Error())
	}
	if e = proc.InJob(kind, out, key); e != nil {
		return e
	}
	task.Save(out+"/report.json", res)
	return nil
}
func limitedNote(s string) string {
	v := []rune(s)
	return string(v[:min(len(v), 4096)])
}
func (j *runner) pollStudy() {
	s := j.State
	q := task.Config.Inquiry
	if s.Study == nil {
		p := flow.StartStudy(*q)
		j.record("study.result", facts{Study: &p})
		return
	}
	p := s.Study
	if !p.Active() || s.Gate.Paused || s.Gate.Quota || s.Mailbox != "" || len(s.Held) > 0 {
		if j.job != nil {
			j.cancel()
		}
		return
	}
	stage := p.Stage()
	in := flow.StudyInput{Instance: task.Instance(), Spec: q.Digest(), Retry: j.retryKind(stage), Prior: *p}
	key := in.Key()
	if j.job == nil {
		path := filepath.Join(task.Dir, "rounds", task.Num(p.Generation+1), stage+"-"+task.Token())
		tree, out := path+"/tree", path+"/out"
		task.Mk(tree)
		task.Mk(out)
		task.Save(out+"/input.json", in)
		env := append(hook.CleanEnv(true), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_OUT="+out)
		j.job = proc.Start(stage, []string{task.Self, "stage", task.ID, stage, key}, tree, out, j.callEnv(env), key)
		return
	}
	if j.job.Kind != stage || j.job.Key != key {
		j.cancel()
		return
	}
	if !j.job.Done() {
		return
	}
	var v flow.StudyResult
	ok, e := j.job.Result()
	if e == nil && ok {
		e = task.ReadJSON(j.job.Out+"/report.json", &v)
	}
	j.cancel()
	next, err := v.Adopt(task.Dir, in, *q)
	if !ok || e != nil || err != nil {
		next = *p
		next.Phase, next.Feedback = task.Interrupted, "本次调查没有可确认的回执，现场和会话已保留"
		if stage == "report-review" {
			next.Phase = task.Unreviewed
		}
		v.Sample, v.Attempted = nil, 0
	}
	if next.Phase == task.Unreviewed {
		if v.Sample != nil && v.Sample.Fault != nil {
			next.Feedback = "复核客户端暂不可用，结论还没复核"
			v.Sample.Fault = nil
		}
	}
	j.record(stage+".result", facts{Study: &next, Sample: v.Sample, Attempted: v.Attempted})
}
func studyKey(p *task.Investigation) string { return agreement.Digest(string(task.JSON(p))) }
func studyOp(op string) bool                { return op == "follow" || op == "study-input" || op == "retry-study" }
func (j *runner) studyControl(m task.Message) (*task.Investigation, error) {
	q, p := task.Config.Inquiry, j.Study
	if q == nil || q.Study == nil || p == nil || j.Stopped {
		return nil, errors.New("没有可以继续的调查")
	}
	// Reject before acknowledging a restart or storing an additional input.
	// Replay consumes the recorded decision, independent of today's switch.
	if q.Study.Fault {
		if _, err := sre.Require(task.Home); err != nil {
			return nil, err
		}
	}
	next := *p
	switch m.Op {
	case "retry-study":
		if len(m.Args) != 2 || studyKey(p) != m.Args[0] || !slices.Contains([]string{"resume", "fresh"}, m.Args[1]) || p.Phase != task.Interrupted && p.Phase != task.Unreviewed {
			return nil, errOldPanel
		}
		next.Phase = task.Explore
		if p.Phase == task.Unreviewed {
			next.Phase = task.Recheck
		}
		if p.Snapshot == "" {
			next.Phase = task.Collect
		}
		if m.Args[1] == "fresh" {
			if next.Phase == task.Recheck {
				next.Reader = ""
			} else {
				next.Investigator = ""
			}
		}
		next.Missed, next.Feedback = 0, ""
		return &next, nil
	case "follow", "study-input":
		if len(m.Args) != 1 || len(p.Pending) > 64 {
			return nil, errOldPanel
		}
		id := m.Args[0]
		if m.Op == "follow" {
			if strings.TrimSpace(id) == "" || len(id) > 16<<10 {
				return nil, errors.New("补充问题过长或为空")
			}
			var e error
			id, e = flow.SaveMaterial(task.Home, task.ID, flow.Material{Source: "user", Identity: task.Instance(), Event: task.Token(), Text: id})
			if e != nil {
				return nil, e
			}
		}
		mat, e := flow.ReadMaterial(task.Home, task.ID, id)
		if e != nil {
			return nil, e
		}
		if mat.Source == "user" {
			if mat.Identity != task.Instance() || m.Op != "follow" {
				return nil, errOldPanel
			}
		} else {
			first, e := flow.ReadMaterial(task.Home, task.ID, q.Study.Source)
			if e != nil || first.Identity != mat.Identity || first.Source != mat.Source && !(first.Source == "alert" && mat.Source == "thread") {
				return nil, errors.New("补充材料的来源与调查不符")
			}
		}
		if slices.Contains(p.Seen, id) || slices.Contains(p.Pending, id) {
			return &next, nil
		}
		next.Pending = append(slices.Clone(p.Pending), id)
		next.Phase, next.Missed, next.Feedback = task.Collect, 0, "收到新材料，请核实并复查原来的结论"
		return &next, nil
	}
	return nil, errOldPanel
}
func statusStudy(s *task.State) (string, bool) {
	p := s.Study
	if p == nil {
		return "正在准备现场", false
	}
	switch p.Phase {
	case task.Recheck:
		return fmt.Sprintf("第 %d 版 · 初步结论，正在独立复核", p.Generation), false
	case task.Unreviewed:
		return fmt.Sprintf("第 %d 版 · 初步结论，未复核", p.Generation), true
	case task.Interrupted:
		return "调查中断 · 没有形成结论", true
	case task.Settled:
		return fmt.Sprintf("第 %d 版 · 定稿", p.Generation), false
	case task.Explore:
		if p.Judgment != "" {
			return "复核发现证据不足，正在继续查", false
		}
		if p.Strong {
			return "已升档，正在继续查", false
		}
		if p.Missed > 0 {
			return fmt.Sprintf("催交报告 · %d / 2", p.Missed), false
		}
		return "正在调查", false
	}
	return "正在准备现场", false
}
