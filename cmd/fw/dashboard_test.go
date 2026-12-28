package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/task"
	"github.com/ckanner/flywheel/internal/terminal"
)

func TestDashboardVersionAndVisibleChoices(t *testing.T) {
	s := task.New()
	s.Gate.Wait = &gate.Wait{Kind: "question", ID: 3}
	s.Question = task.Request{Question: "选哪一个？", Recommend: "keep"}
	s.Question.Options = append(s.Question.Options, struct{ Key, Kind, Text, Effect string }{"keep", "ok", "保留", "不丢数据"})
	o := flow.Order{Target: "main"}
	p := agreement.Page{Title: "补上说明", Size: "小", Criteria: []agreement.Criterion{{ID: "A1", Kind: agreement.Human, Text: "核对"}}}
	view := func() livePage {
		return describePage(published{State: s}, task.Spec{Order: "order"}, o, p, "T1", "task-1")
	}
	a := view()
	cmd := func(v livePage, k, text string, want ...string) {
		t.Helper()
		b, e := v.command(terminal.Intent{Version: v.Version, Key: k, Text: text})
		if len(want) == 0 && e == nil || !reflect.DeepEqual(b, want) {
			t.Errorf("%q: %v %v", k, b, e)
		}
	}
	if !strings.Contains(a.Status, "state=blocked") || !a.Page.Choices[0].Selected {
		t.Fatal(a)
	}
	cmd(a, "1", "", "answer", "3", "keep")
	cmd(a, "0", "补充", "answer", "3", "补充")
	cmd(a, "0", "")
	cmd(a, "1", "extra")
	s.Seq++
	s.Line = "刷新"
	if a.Version != view().Version {
		t.Fatal("diagnostic refresh discarded a valid choice")
	}
	s.HookAsked = []string{"seen"}
	b := view()
	if _, e := b.command(terminal.Intent{Version: a.Version, Key: "1"}); e == nil {
		t.Fatal("stale command")
	}
	if pageVersion("task-2", "order", s) == b.Version || pageVersion("task-1", "other", s) == b.Version {
		t.Fatal("identity mismatch")
	}
	s.Gate.Wait = &gate.Wait{Kind: "deliver", ID: 6, Key: &gate.Key{Code: "a"}}
	s.Gate.Rework = map[string]*gate.Key{"rw": nil}
	c := view()
	cmd(c, "m", "")
	cmd(c, "1", "", "ack", "6", "rw")
	cmd(c, "2", "有遗漏", "rework", "6", "有遗漏")
	s.Gate.Rework["rw"] = &gate.Key{Code: "a"}
	d := view()
	if len(d.Page.Choices) != 0 || d.Page.Checks[0].State == panel.Verified || d.Version == c.Version || !strings.Contains(d.Status, "kind=permission") {
		t.Fatal(d)
	}
	s.Gate.Wait.Key = &gate.Key{Code: "b"}
	if x := view(); x.Version == d.Version || !strings.Contains(x.Page.Detail, "上一版点过") {
		t.Fatal(x)
	}
	s.Gate.Paused = true
	cmd(view(), "p", "", "resume")
	cmd(view(), "1", "")
	s.Gate.Paused = false
	s.Gate.Done = true
	if !strings.Contains(view().Status, "state=done") {
		t.Fatal("missing done")
	}
}
func TestDashboardCountsVerifiedRounds(t *testing.T) {
	old := task.Config
	t.Cleanup(func() { task.Config = old })
	task.Config.Order = "approved"
	j := runner{State: task.New()}
	j.Thread = "t1"
	j.Rounds = 1
	eventAt := func(at int64, kind string, d facts) {
		d.Runtime = &task.Runtime{Boot: "boot-one", ActiveMS: at * 1000}
		j.track(event{At: (100 - at) * 1000, Kind: kind, Data: d})
	}
	eventAt(1, "restart", facts{})
	ev := &sessionStepData{Event: sessionEvent{Kind: "hook", Op: "start", SID: "t1", Turn: "n"}}
	eventAt(2, "hook.start", facts{Session: ev})
	ev.Event = sessionEvent{Kind: "line", LineKind: "start", Turn: "n"}
	eventAt(3, "transcript.start", facts{Session: ev})
	eventAt(4, "gate.check", facts{})
	eventAt(6, "review.result", facts{Certificate: &task.Certificate{Stage: "review", Calls: 2}, Result: &result{}})
	j.Gate.Todo = nil
	j.Gate.Last = &gate.Result{Stage: "pass"}
	j.panel()
	if !strings.Contains(j.Line, "复核") {
		t.Fatal(j.Line)
	}
	j.Gate.Wait = &gate.Wait{Kind: "deliver", ID: 6, Key: &gate.Key{}}
	eventAt(7, "gate.deliver", facts{})
	v := panel.Page{}
	paintUsage(&v, j.State, task.Runtime{Boot: "boot-one", ActiveMS: 12000})
	if v.Work != 6*time.Second || v.Idle != 5*time.Second || v.Calls != 3 || j.Usage.FirstReview != "通过" || len(v.History) != 1 || v.History[0].Duration != 2*time.Second {
		t.Fatal(v, j.Usage)
	}
}

func TestUsageCountsOnlyKnownAwakeIntervals(t *testing.T) {
	u := task.Usage{Mode: "work"}
	for _, n := range []task.Runtime{{Boot: "A", ActiveMS: 250}, {Boot: "A", ActiveMS: 350}, {Boot: "A", ActiveMS: 300}, {Boot: "B", ActiveMS: 100000}, {Boot: "B", ActiveMS: 100001}} {
		u = u.Measured(n)
	}
	if u.WorkMS != 101 {
		t.Fatalf("clock jump or reboot changed usage %+v", u)
	}
	u.Mode = "done"
	if u.Measured(task.Runtime{Boot: "B", ActiveMS: 105000}).Elapsed != u.Elapsed {
		t.Fatal("task kept running")
	}
}

func TestDashboardShowsOnlyDueChecksAsPassing(t *testing.T) {
	page := agreement.Page{Segments: []agreement.Segment{{ID: "S1", Requirements: []string{"R1"}}, {ID: "S2", Requirements: []string{"R2"}}}, Criteria: []agreement.Criterion{
		{ID: "A1", Kind: agreement.Check, Requirements: []string{"R1"}},
		{ID: "A2", Kind: agreement.Check, Requirements: []string{"R2"}},
		{ID: "A3", Kind: agreement.Review, Requirements: []string{"R1", "R2"}},
	}}
	s := task.New()
	view := func(stage string, segment int) livePage {
		var v livePage
		s.Stage = stage
		s.Gate.Segment = segment
		v.work(s, flow.Order{}, page)
		return v
	}
	first := view("review", 1).Page.Checks
	if first[0].State != panel.Verified || first[1].State != panel.Next || first[2].State != panel.Next {
		t.Fatal(first)
	}
	again := view("check", 2).Page.Checks
	if again[0].State != panel.Working || again[1].State != panel.Working {
		t.Fatal(again)
	}
	for _, i := range []int{2, 3} {
		rows := view("review", i).Page.Checks
		if rows[0].State != panel.Verified || rows[1].State != panel.Verified || rows[2].State != panel.Working {
			t.Fatal(rows)
		}
	}
}

func TestBudgetPromptSurvivesFault(t *testing.T) {
	s := task.New()
	s.Gate.Paused = true
	s.Service = &task.Blocked{Failure: task.Failure{Door: "飞轮", Kind: task.Budget}}
	spec := task.Spec{Order: "order", Limits: &task.Limits{Calls: 7}}
	v := describePage(published{State: s}, spec, flow.Order{}, agreement.Page{}, "T", "instance")
	check := func() {
		t.Helper()
		if c := v.Confirm["p"]; !strings.Contains(c, "工作时间 28800 秒") || !strings.Contains(c, "调用次数 7 次") || !reflect.DeepEqual(v.bindings["p"], []string{"resume"}) {
			t.Fatal(c, v.bindings)
		}
	}
	check()
	v.fault("重启失败", s.Service, spec.Limits)
	check()
	if v.Page.Actions[0].Text != "再给同样额度" {
		t.Fatal(v.Page.Actions)
	}
}
