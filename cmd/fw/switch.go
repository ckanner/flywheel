package main

import (
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

type switchOffer struct {
	Summary, Key string
	build        task.Build
}

func assignmentRow(p task.Pair) panel.Section {
	return panel.Section{Title: "分工", Rows: []panel.Row{{Text: "写过 · " + strings.Join(p.Authors, "、"), Note: "当前 " + p.Writer.Door + " · 独立评审 " + p.Reviewer.Door}}}
}
func canSwitch(s *task.State) bool {
	if s.Service == nil || s.Stopped || s.Finished() || s.Cleanup || s.Reopen != "" || s.Rotation != nil || s.Mailbox != "" || !slices.Equal(s.Held, []string{"provider"}) {
		return false
	}
	b := s.Service
	return b.Delay() == 0 && b.Kind != task.Budget && b.Kind != task.Filter && b.Kind != task.Invalid && slices.Contains([]string{"dev", "plan", "draft", "review", "appeal"}, b.Stage)
}
func offer(home, id, inst string, c task.Spec, s *task.State) (switchOffer, error) {
	var none switchOffer
	if !canSwitch(s) || c.Inquiry != nil || !task.ValidInstance(inst) {
		return none, errOldPanel
	}
	c.Activate(s.CurrentBuild)
	cfg, e := seat.LoadConfig(home)
	if e != nil {
		return none, e
	}
	b := *s.Service
	var writer, reader task.Client
	plan := b.Stage == "plan" || b.Stage == "draft"
	level := "默认"
	if plan {
		if !s.Planning() || s.Plan.Phase == task.PlanInstalling {
			return none, errOldPanel
		}
		brief, e := flow.LoadBrief(home, id, c)
		if e != nil {
			return none, e
		}
		writer, reader = brief.Planner, brief.Reviewer(cfg, agreement.Page{})
	} else {
		if c.Order == "" || s.Planning() {
			return none, errOldPanel
		}
		o, e := flow.Load(home, id, c)
		if e != nil {
			return none, e
		}
		page, e := o.Page()
		if e != nil {
			return none, e
		}
		writer, reader, level = o.Developer, o.Reviewer, page.Difficulty
	}
	next, e := flow.Rotate(c, cfg, b, writer, reader, level)
	if e != nil {
		return none, e
	}
	dst := next.Team.Code
	if plan {
		dst = next.Team.Plan
	}
	msg := "写过的有 " + strings.Join(dst.Authors, "、") + "。接下来由 " + dst.Writer.Door + " " + dst.Writer.Model + " 写，" + dst.Reviewer.Door + " " + dst.Reviewer.Model + " 独立评审。"
	if len(dst.Authors) > 1 {
		msg += "只能由第三家审，它不可用时需要等。"
	}
	if dst.Reviewer.Door == "agy" {
		msg += "Gemini 可能漏掉默认评审能发现的问题。也可以等原客户端恢复。"
	}
	if plan {
		msg += "开工前仍需批准。"
	}
	// A probe can refresh the timestamp while a confirmation is open.
	// Bind to the wait itself, its role and the exact proposed assignment.
	if s.Notice == nil {
		return none, errors.New("缺少本次等待记录")
	}
	key := agreement.Digest(string(task.JSON([]any{inst, c.Version(), s.Gate.Launch, s.Notice.Since, s.HeldAt["provider"], b.Door, b.Kind, b.Count, b.Stage, next})))
	return switchOffer{msg, key, next}, nil
}
func (j *runner) prepareSwitch(d *facts) error {
	m := d.Message
	if len(m.Args) != 1 || !canLiftHold(j.State, "provider", keyMoment(*m)) {
		return errOldPanel
	}
	a, e := offer(task.Home, task.ID, task.Instance(), task.Config, j.State)
	if e != nil {
		return e
	}
	if a.Key != m.Args[0] {
		return errOldPanel
	}
	pair := a.build.Team.Code
	if j.Planning() {
		pair = a.build.Team.Plan
	}
	if _, e = exec.LookPath(pair.Reviewer.Command[0]); e != nil {
		return errors.New("唯一可用的独立评审未安装")
	}
	if j.Service.Stage == "dev" || j.Service.Stage == "plan" {
		if e = checkClients(pair.Writer); e != nil {
			return e
		}
	}
	d.Build = &a.build
	return nil
}

func (j *runner) switchProvider(d facts) bool {
	s := j.State
	if d.Build == nil || d.Build.Team == nil || !canSwitch(s) {
		return false
	}
	c := task.Config
	if d.Build.Order != c.Order || d.Build.Brief != c.Brief {
		return false
	}
	c.Activate(d.Build)
	if !c.Independent() {
		return false
	}
	role := s.Service.Stage
	j.recoverService(true)
	b := *d.Build
	if role == "dev" || role == "plan" {
		// Do not expose a new program, parser or thread until the previous
		// client and its entire process group have left their seat.
		s.Rotation = &b
		return true
	}
	s.CurrentBuild = &b
	task.Config.Activate(&b)
	return true
}

func (j *runner) finishSwitch(role string, d facts, w gate.Seen) {
	s := j.State
	if s.Rotation == nil || s.Reopen != role || role == "" {
		return
	}
	if role == "dev" {
		j.runSessionStep(&sessionStepData{Event: sessionEvent{Kind: "leaving"}, Obs: sessionObs{Gen: s.Seats[role].Gen, Launch: s.Gate.Launch, Now: zeroIfNil(d.Moment)}}, d, w)
		s.NewThread = true
		s.HigherLaunch = 0
		s.Thread, s.Transcript = "", ""
	} else {
		s.PlanThread, s.PlanPath = "", ""
		if s.Plan != nil {
			s.Plan.Turn = ""
			s.Plan.Sent = false
		}
	}
	s.CurrentBuild = s.Rotation
	s.Rotation = nil
	task.Config.Activate(s.CurrentBuild)
	s.Seats[role] = &task.SeatStart{}
}

func (v *livePage) switchButton(spec task.Spec, s *task.State) {
	if !canSwitch(s) || spec.Inquiry != nil {
		return
	}
	a, e := offer(task.Home, task.ID, task.Instance(), spec, s)
	if e != nil {
		v.Page.Sections = append(v.Page.Sections, textSection("当前无法换家", e.Error()))
		return
	}
	v.Page.Sections = append(v.Page.Sections, textSection("可以等恢复，也可以换家", a.Summary))
	v.button("w", "换家", "switch", a.Key)
	v.Confirm["w"] = fmt.Sprintf("确认换家？%s", a.Summary)
}
