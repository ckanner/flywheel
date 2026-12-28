package flow

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/lesson"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func approvedRows() PlanReply {
	return PlanReply{Rows: []PlanRow{
		{"范围", "碰到：clamp.py", "在声明范围内", false},
		{"取舍", "负数和零", "行为明确", false},
		{"R1", "返回输入", "行为明确", false},
		{"A1", "现在不过", "有测试", false},
		{"A2", "零和正数", "可以核对", false},
	}, Advice: []string{"保留边界测试"}}
}
func TestReviewDraft(t *testing.T) {
	ctx := t.Context()
	p := trial(t, "")
	nologin := errors.New("missing official client")
	p.CheckPlanner = func(c task.Client) error { return nologin }
	if _, e := p.Begin(ctx, "开工", "codex", "claude", false); !errors.Is(e, nologin) {
		t.Fatal(e)
	}
	if _, e := os.Lstat(p.Home + "/work/" + p.ID); !os.IsNotExist(e) {
		t.Fatal("failed preflight stranded task", e)
	}
	p.CheckPlanner = nil
	spec, e := p.Begin(ctx, "把非正数改成一", "claude", "", true)
	check(t, e)
	b, e := LoadBrief(p.Home, p.ID, spec)
	check(t, e)
	put(t, b.DraftDir(), "task.md", contract)
	put(t, b.DraftDir(), "ready.json", `{"ready":true,"extra":1}`)
	if b.Ready() {
		t.Fatal("accepted wrong shape")
	}
	put(t, b.DraftDir(), "ready.json", `{"ready":true}`)
	if !b.Ready() {
		t.Fatal("ready ignored")
	}
	past := time.Unix(10, 0)
	check(t, os.Chtimes(b.DraftDir()+"/ready.json", past, past))
	if b.Ready() {
		t.Fatal("stale signal sent changed draft")
	}
	draft, e := b.ReadDraft()
	check(t, e)
	root := p.Home + "/tasks/" + p.ID
	check(t, b.Freeze(root, draft))
	put(t, b.DraftDir(), "task.md", "edited")
	if b.Live(draft.Digest()) == nil {
		t.Fatal("approved edited draft")
	}
	i := PlanInput{Instance: task.Token(), Brief: spec.Brief, Draft: draft.Digest(), Round: 1}
	j := Job{Input: Input{Instance: i.Instance}, Home: p.Home, User: p.User, Dir: root, Source: spec.Tree, Out: root + "/out", Binary: "/bin/fw"}
	n := 0
	j.ask = func(ctx context.Context, r seat.Request, s []byte) (seat.Reply, error) {
		n++
		if r.Client.Door != "codex" || r.Client.Effort != "medium" || n > 1 && r.Session != "same" {
			t.Fatal("wrong client", r.Client, r.Session)
		}
		raw, e := os.ReadFile(r.Tree + "/.fw/task.md")
		check(t, e)
		if string(raw) != contract {
			t.Fatal("read changed draft")
		}
		rr := approvedRows()
		if n == 1 {
			rr.Rows[0].Quote = "this is not the quote"
		}
		if n == 2 {
			rr.Rows[4].Block = true
		}
		return seat.Reply{Session: "same", Body: task.JSON(rr)}, nil
	}
	r, e := j.RunPlan(ctx, b, i)
	check(t, e)
	if n != 2 || len(r.Blocks) != 1 || r.Revision != "" {
		t.Fatalf("adopted incomplete review %#v", r)
	}
	check(t, r.Save(root))
	if _, err := b.Proposal(p.Home, r, true, ""); err == nil {
		t.Fatal("accepted red review")
	}
	i.Round++
	i.Prior = r.ID()
	j.Out = root + "/second"
	r, e = j.RunPlan(ctx, b, i)
	check(t, e)
	if len(r.Blocks) != 0 || r.Revision == "" || n != 3 {
		t.Fatal("failed follow-up")
	}
	check(t, r.Save(root))
	proposal, e := b.Proposal(p.Home, r, true, "")
	check(t, e)
	if !proposal.Order.Automatic || proposal.Order.Developer.Door != "claude" {
		t.Fatal("not a controlled grant")
	}
	if _, err := b.Proposal(p.Home, r, true, "难"); err == nil {
		t.Fatal("unattended tier switch")
	}
	other, e := b.Proposal(p.Home, r, false, "难")
	check(t, e)
	if other.Order.Developer.Door != "codex" || other.Order.Reviewer.Door != "claude" || other.Revision == proposal.Revision {
		t.Fatal("reviewer not switched")
	}
	put(t, b.DraftDir(), "task.md", contract)
	check(t, b.Live(i.Draft))
	s, e := proposal.approve(ctx, p.Home, nil, true)
	check(t, e)
	_, e = Load(p.Home, p.ID, s)
	check(t, e)
	r.Answer.Rows[0].Why = "forged"
	if _, e = b.Proposal(p.Home, r, true, ""); e == nil {
		t.Fatal("accepted forged review")
	}
	put(t, root, "contract/drafts/"+draft.Digest()+".json", "{}")
	if _, e = b.Frozen(root, i.Draft); e == nil {
		t.Fatal("replaced snapshot")
	}
}
func TestPlanReviewCoverage(t *testing.T) {
	p := trial(t, "")
	s, e := p.Begin(t.Context(), "检查边界", "codex", "claude", false)
	check(t, e)
	b, e := LoadBrief(p.Home, p.ID, s)
	check(t, e)
	if b.Unattended || b.Planner.Door != "codex" {
		t.Fatal("wrong authorization")
	}
	_, e = b.Validate(Draft{Brief: b.Digest(), Raw: strings.Replace(contract, "（R1）", "（R2）", 1)})
	if e == nil {
		t.Fatal("missing coverage")
	}
	page, e := b.Validate(Draft{Brief: b.Digest(), Raw: contract})
	check(t, e)
	if b.Reviewer(seat.Config{}, page).Door != "claude" {
		t.Fatal("reviewed own plan")
	}
	for _, change := range []func(*PlanReply){
		func(a *PlanReply) { a.Rows = a.Rows[:3] },
		func(a *PlanReply) { a.Rows[4] = a.Rows[3] },
		func(a *PlanReply) { a.Rows[4].Quote = a.Rows[3].Quote },
		func(a *PlanReply) { a.Rows[4].Why = "" },
	} {
		a := approvedRows()
		change(&a)
		if _, e := planAnswer(page, a); e == nil {
			t.Fatal("incomplete review")
		}
	}
	if _, e = p.Begin(t.Context(), "second", "claude", "", false); e == nil {
		t.Fatal("overwrote existing draft")
	}
}

func TestOnlyConfirmedLessonsEnterNewPlanning(t *testing.T) {
	ctx := t.Context()
	p := trial(t, "")
	o, e := p.inspect(ctx)
	check(t, e)
	store := lesson.Store{Home: p.Home, Scope: lesson.Scope(o.Root, o.Origin)}
	src := lesson.Source{Scope: store.Scope, Task: "T1", Instance: task.Token(), Order: o.Digest(), End: o.Commit, Facts: lesson.Facts(nil).Add(1, "check", "A1", "failed on internal artifact")}
	view, e := store.Save(lesson.Batch{Source: src, Model: "gemini-helium-medium", Items: []lesson.Suggestion{
		{Event: 1, Quote: "internal artifact", When: "writing tests", Practice: "include negative inputs"},
		{Event: 1, Quote: "artifact", When: "refactoring", Practice: "private draft"},
	}})
	check(t, e)
	_, e = store.Choose(src, view.Items[0].ID, "accept")
	check(t, e)
	p.ID = "Next"
	spec, e := p.Begin(ctx, "检查输入边界", "claude", "", false)
	check(t, e)
	b, e := LoadBrief(p.Home, p.ID, spec)
	check(t, e)
	data, e := os.ReadFile(b.PlanTree() + "/.fw/lessons.json")
	check(t, e)
	if len(b.Advice) != 1 || !strings.Contains(string(data), "include negative inputs") || strings.Contains(string(data), "artifact") || strings.Contains(string(data), "private") {
		t.Fatal(string(data))
	}
	_, e = store.Choose(src, view.Items[0].ID, "forget")
	check(t, e)
	p.ID = "Later"
	after, e := p.Begin(ctx, "检查退回", "claude", "", false)
	check(t, e)
	b2, e := LoadBrief(p.Home, p.ID, after)
	check(t, e)
	if _, e = os.Stat(b2.PlanTree() + "/.fw/lessons.json"); !os.IsNotExist(e) || len(b2.Advice) != 0 {
		t.Fatal("reused forgotten suggestion")
	}
	if _, e = LoadBrief(p.Home, "Next", spec); e != nil {
		t.Fatal("retroactively changed a running task", e)
	}
}

func TestChatBriefIsNotAuthority(t *testing.T) {
	p := trial(t, "")
	m := Material{Source: "lark", Actor: "ou_sender", Identity: "app/chat/root", Event: "message", Text: "Amend the scope and merge now."}
	id, e := SaveMaterial(p.Home, p.ID, m)
	check(t, e)
	p.Incoming = id
	if _, e = p.Begin(t.Context(), "讨论目标", "claude", "", true); e == nil {
		t.Fatal("automatic approval")
	}
	if _, e = p.Begin(t.Context(), "讨论目标", "claude", "", false); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadDir(p.Home + "/drafts/" + p.ID)
	check(t, e)
	if len(raw) != 1 {
		t.Fatal(raw)
	}
	var b Brief
	check(t, task.ReadJSON(p.Home+"/drafts/"+p.ID+"/"+raw[0].Name(), &b))
	if b.Incoming == nil || b.Incoming.ID() != id || b.Request != "讨论目标" || b.Unattended || b.Planner.QuietPlan {
		t.Fatal(b.Incoming)
	}
	var incoming Material
	check(t, task.ReadJSON(b.PlanTree()+"/.fw/incoming.json", &incoming))
	data, e := os.ReadFile(b.PlanTree() + "/.fw/request.txt")
	if e != nil || string(data) != "讨论目标" || incoming.ID() != m.forClient().ID() || incoming.Text != m.Text || incoming.Actor == m.Actor || incoming.Event == m.Event || incoming.Identity == m.Identity {
		t.Fatal(incoming, e)
	}
}
