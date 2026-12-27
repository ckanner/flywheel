package atlas

import (
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
)

func example() (Map, agreement.Page) {
	page := agreement.Page{Output: "总图", Design: "不用", Requirements: []agreement.Item{{ID: "R1"}, {ID: "R2"}, {ID: "R3"}}}
	m := Map{Goal: "交付", Why: "分仓", Interfaces: []string{"协议"}, Blocks: []Block{
		{ID: "B1", Title: "接口", Repo: "main", Requirements: []string{"R1"}, Completion: "merge"},
		{ID: "B2", Title: "对接", Repo: "web", Requirements: []string{"R2"}, After: []string{"B1"}, Completion: "observe", What: "响应", Days: 2},
		{ID: "B3", Title: "文档", Repo: "main", Requirements: []string{"R3"}, Completion: "design"},
	}}
	return m, page
}
func TestGraphOwnsEachRequirement(t *testing.T) {
	known := func(k string) bool { return k == "main" || k == "web" }
	m, p := example()
	if err := m.Validate(p, known); err != nil {
		t.Fatal(err)
	}
	for n, breakIt := range []func(*Map){
		func(m *Map) { m.Blocks[2].After = []string{"B2"}; m.Blocks[1].After = []string{"B3"} },
		func(m *Map) { m.Blocks[1].Repo = "../private" },
		func(m *Map) { m.Blocks[0].Repo = "secret" },
		func(m *Map) { m.Blocks[0].Requirements = []string{"R2"} },
		func(m *Map) { m.Blocks[0].After = []string{"B3"} },
		func(m *Map) { m.Blocks[1].After = []string{"B9"} },
		func(m *Map) { m.Blocks[1].After = []string{"B1", "B1"} },
		func(m *Map) { m.Blocks[1].What = "" },
		func(m *Map) { m.Blocks[2].ID = "B2" },
		func(m *Map) { m.Excluded = []string{"R2"} },
		func(m *Map) { m.Blocks = m.Blocks[:2] },
	} {
		x, _ := example()
		breakIt(&x)
		if x.Validate(p, known) == nil {
			t.Fatalf("accepted broken map %d", n)
		}
	}
	m.Blocks = m.Blocks[:2]
	m.Excluded = []string{"R3"}
	if m.Validate(p, known) != nil || m.Confirm(nil) == nil || m.Confirm(map[string]string{"R2": "不做"}) == nil || m.Confirm(map[string]string{"R3": "不做"}) != nil {
		t.Fatal("exclusion authority")
	}
	first := m.Blocks[0]
	q := agreement.Page{Belongs: "P 第 1 块", Output: "代码", Requirements: p.Requirements[:1]}
	if first.Check("P", q) != nil || first.Check("X", q) == nil {
		t.Fatal("parent identity")
	}
	q.Requirements = p.Requirements[1:2]
	if first.Check("P", q) == nil {
		t.Fatal("scope moved")
	}
}

func TestJointReplayAndReservation(t *testing.T) {
	m, page := example()
	b, err := (*Board)(nil).Adopt("instance", "map1", m, page)
	if err != nil {
		t.Fatal(err)
	}
	move := func(action, id string) {
		t.Helper()
		a, x := b.Step(m, false, 9)
		if a != action || x != id {
			t.Fatalf("want %s %s got %s %s", action, id, a, x)
		}
	}
	move("plan", "B1")
	p := b.Part("B1")
	p.State, p.Proposal, p.Basis = "approved", "rev1", b.Basis(m.Blocks[0])
	move("reserve", "B1")
	if err := b.Reserve(m, "B1"); err != nil {
		t.Fatal(err)
	}
	save := b.Clone()
	for range 3 {
		move("launch", "B1")
		if b.Reserve(m, "B1") == nil || p.Task == "" || p.Task != save.Part("B1").Task {
			t.Fatal("duplicate reservation")
		}
	}
	p.State = "running"
	move("plan", "B3")
	p.State, p.Candidate = "candidate", "tree1"
	move("plan", "B2")
	q := b.Part("B2")
	q.State, q.Proposal, q.Basis = "waiting", "version1", b.Basis(m.Blocks[1])
	permit, err := b.Joint(m, "B1", "B2")
	if err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	if !permit.Start(permit, &yes, &no) || permit.Start(permit, nil, &no) || permit.Start(permit, &yes, nil) || permit.Start(permit, &no, &no) || permit.Start(permit, &yes, &yes) {
		t.Fatal("conditional approval")
	}
	for n := range 4 {
		v := permit
		items := []*string{&v.Revision, &v.Candidate, &v.Next, &v.Agreement}
		*items[n] = "new"
		if permit.Valid(v) {
			t.Fatal("stale approval", n)
		}
	}
	q.State, q.Approval = "approved", &permit
	if b.Reserve(m, "B2") == nil {
		t.Fatal("started before delivery")
	}
	after := b.Clone()
	p.State = "running"
	b.Refresh(m, "instance")
	if q.State != "empty" || q.Approval != nil || q.Slot == permit.Next {
		t.Fatal("rework kept preview")
	}
	b = after
	b.Part("B1").State = "done"
	b.Refresh(m, "instance")
	move("reserve", "B2")
	if err := b.Reserve(m, "B2"); err != nil || b.Part("B2").Task != permit.Next {
		t.Fatal("approved different child", err)
	}
}
func TestMapRevisionsHoldOnlyAffectedChildren(t *testing.T) {
	m, page := example()
	b, _ := (*Board)(nil).Adopt("instance", "m1", m, page)
	p, q, x := b.Part("B1"), b.Part("B2"), b.Part("B3")
	p.State, p.Task, p.Candidate = "done", "t1", "c1"
	q.State, q.Task, q.Basis = "running", "t2", b.Basis(m.Blocks[1])
	x.State, x.Task = "running", "t3"
	m.Blocks[1].After = []string{"B1", "B3"}
	v, e := b.Adopt("instance", "m2", m, page)
	if e != nil {
		t.Fatal(e)
	}
	if a, id := v.Step(m, false, 0); a != "hold" || id != "B2" || !v.Part(id).Changed || v.Part("B3").Changed || q.Changed {
		t.Fatal("wrong hold", a, id)
	}
	v.Part("B2").Held = true
	v.Part("B3").State = "done"
	if a, id := v.Step(m, false, 0); a != "revise" || id != "B2" {
		t.Fatal(a, id)
	}
	v.Part("B2").Changed = false
	v.Part("B2").Manual = true
	if a, _ := v.Step(m, false, 0); a != "wait" {
		t.Fatal("released manual hold")
	}
	v.Part("B2").Manual = false
	if a, _ := v.Step(m, false, 0); a != "recheck" {
		t.Fatal("missed invalidated dependency")
	}
	v.Part("B2").State = "observe"
	if v.Part("B2").ObservationDue(1) {
		t.Fatal("observation without a date")
	}
	v.Part("B2").Due = 86400000
	if v.Part("B2").ObservationDue(86399999) || !v.Part("B2").ObservationDue(86400000) || v.Part("B2").ObservationDue(1) {
		t.Fatal("observation must follow the persisted deadline, including clock corrections")
	}
	if a, _ := v.Step(m, false, 1); a != "wait" {
		t.Fatal("early reminder")
	}
	if a, _ := v.Step(m, false, 86400000); a != "remind" {
		t.Fatal("missed reminder")
	}
	v.Part("B2").Notified = true
	if a, _ := v.Step(m, false, 99999999); a != "wait" {
		t.Fatal("repeated reminder")
	}
	v.Part("B2").State = "done"
	if a, _ := v.Step(m, false, 0); a != "audit" {
		t.Fatal(a)
	}
	v.Missing = []string{"R2"}
	v.Audit = "missing"
	if _, err := v.Adopt("instance", "m3", m, page); err == nil || !strings.Contains(err.Error(), "R2") {
		t.Fatal("old receipt relabelled", err)
	}
	m.Blocks[1].ID = "B4"
	if _, err := v.Adopt("instance", "m3", m, page); err != nil {
		t.Fatal(err)
	}
}

func TestUpstreamChangeInvalidatesOnlyDependentWork(t *testing.T) {
	m, page := example()
	b, e := (*Board)(nil).Adopt("x", "v1", m, page)
	if e != nil {
		t.Fatal(e)
	}
	p, q, r := b.Part("B1"), b.Part("B2"), b.Part("B3")
	p.State, p.Candidate, p.Task = "done", "abc", "One"
	q.State, q.Task, q.Basis = "running", "Two", b.Basis(m.Blocks[1])
	r.State, r.Task = "running", "Three"
	snapshot := b.Clone()
	p.Candidate = "def"
	b.Refresh(m, "x")
	if a, id := b.Step(m, false, 0); a != "hold" || id != "B2" || r.Changed || !q.Changed {
		t.Fatal(a, id, *q, *r)
	}
	parked := &Carry{Task: q.Task, Code: "previous"}
	prev := q.Slot
	q.Continue("x", parked)
	if q.Task != "" || q.Carry != parked || q.Prior != "Two" || q.Slot == prev || q.Changed {
		t.Fatal(*q)
	}
	m.Blocks[1].Title = "另一种对接"
	next, e := b.Adopt("x", "v2", m, page)
	if e != nil || next.Part("B2").Carry != parked {
		t.Fatal(next, e)
	}
	q = snapshot.Part("B2")
	q.State, q.Task = "cancelled", ""
	snapshot.Part("B1").Candidate = "ghi"
	snapshot.Refresh(m, "x")
	next, e = snapshot.Adopt("x", "v3", m, page)
	if e != nil || next.Part("B2").State != "cancelled" {
		t.Fatal("restored without approval", e)
	}
}

func TestIntegrationMustCoverEveryCodeRepository(t *testing.T) {
	m, p := example()
	if id, err := m.Integration(); err != nil || id != "B2" {
		t.Fatal(id, err)
	}
	m.Blocks[2].Completion = "merge"
	if m.Validate(p, nil) == nil {
		t.Fatal("accepted independent code after integration")
	}
	m.Blocks[2].After = []string{"B2"}
	if id, err := m.Integration(); err != nil || id != "B3" {
		t.Fatal(id, err)
	}
	m.Blocks[1].Repo = "main"
	if id, err := m.Integration(); err != nil || id != "" {
		t.Fatal(id, err)
	}
}
