package flow

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func TestClarificationCarriesObligationsWithoutReusingPass(t *testing.T) {
	o, j := fixture(t)
	put(t, o.Tree, "clamp.py", broken+"\n")
	loadCandidate(t, &j, 1, "check")
	do(t, j)
	j.ask = func(_ context.Context, r seat.Request, _ []byte) (seat.Reply, error) {
		return respond(failAnswer()), nil
	}
	loadCandidate(t, &j, 1, "review")
	first := do(t, j)
	if len(first.Failures()) != 1 {
		t.Fatal(first)
	}
	for n := 1; n <= 2; n++ {
		a := Answer{Number: n, Question: "保留当前输出吗", Text: "保留"}
		b, e := Clarify(j.Home, o.Task, j.Spec, n, a)
		check(t, e)
		j.Spec.Activate(&b)
		j.Order = b.Order
		if _, e := Clarify(j.Home, o.Task, j.Spec, n, a); e == nil {
			t.Fatal("stale answer")
		}
	}
	updated, err := Load(j.Home, o.Task, j.Spec)
	check(t, err)
	prev, p, e := j.Inherit(j.Home, j.Dir, updated, 1)
	check(t, e)
	if len(prev.Failures()) != 1 || len(p.Dropped) != 0 || prev.Book.Ledger.Passed() || prev.Book.Ledger.ReviewCount() != 0 || len(prev.Book.Regressions) != 1 {
		t.Fatalf("%+v %+v", prev, p)
	}
	// Exercise every transition with the same, verified receipt.
	for _, c := range []agreement.Change{{From: "A2", How: agreement.Rename, To: "A7"}, {From: "A2", How: agreement.Delete}, {From: "A2", How: agreement.Rewrite, To: "A2"}} {
		v, pend, e := j.Inherit(j.Home, j.Dir, updated, 1)
		check(t, e)
		adjust(v.Book, &pend, Order{Changes: []agreement.Change{c}})
		if c.How == agreement.Rename {
			if v.Book.Ledger.Open()[0].Finding.Basis.CriterionID != "A7" || len(pend.Dropped) != 0 || len(v.Book.Regressions) != 1 {
				t.Fatal(v, pend)
			}
		} else if len(pend.Dropped) != 1 || pend.Dropped[0] != "F1" || len(v.Book.Regressions) != 0 || len(v.Book.Ledger.Open()) > 0 || (c.How == agreement.Rewrite) != (len(pend.Revisit) == 1) || len(pend.Revisit) == 1 && pend.Revisit[0].Repro != nil {
			t.Fatal(v, pend)
		}
	}
	j.ask = func(_ context.Context, r seat.Request, _ []byte) (seat.Reply, error) {
		data, err := os.ReadFile(r.Tree + "/.fw/review.json")
		check(t, err)
		if r.Session != "review-thread" || !strings.Contains(string(data), "保留当前输出吗") {
			t.Fatal("lost answer or thread")
		}
		a := cleanAnswer()
		a.Carried = []carried{{ID: "F1", Status: "resolved", Reason: "max", Evidence: []quote{{"clamp.py", 1, 1, good}}}}
		return respond(a), nil
	}
	put(t, o.Tree, "clamp.py", good+"\n")
	put(t, o.Tree, "test_zero.py", zeroTest)
	loadCandidate(t, &j, 2, "review")
	j.Key[1] = "3"
	if r, e := j.Run(t.Context()); e != nil || r.Hold == "" {
		t.Fatal("used earlier checks", r, e)
	}
	for _, kind := range []string{"check", "review"} {
		loadCandidate(t, &j, 3, kind)
		j.Key[1] = "3"
		r := do(t, j)
		if len(r.Failures()) > 0 {
			t.Fatal(r.Failures())
		}
	}
	put(t, j.Home, "orders/"+updated.Parent+".json", "{}")
	if _, _, e := j.Inherit(j.Home, j.Dir, updated, 1); e == nil {
		t.Fatal("broken approval chain")
	}
}

func TestAmendHandwrittenPreservesDevelopment(t *testing.T) {
	p := trial(t, "")
	ctx := t.Context()
	v, err := p.Prepare(ctx)
	check(t, err)
	spec, err := v.Approve(ctx, p.Home, nil)
	check(t, err)
	put(t, spec.Tree, "clamp.py", "work in progress")
	b, err := Amend(ctx, p.Home, p.ID, spec, "补充正数")
	check(t, err)
	put(t, b.DraftDir(), "task.md", strings.Replace(contract, "零和正数符合约定", "零和正数符合约定，包括九", 1))
	put(t, b.DraftDir(), "changes.json", "[]")
	d, err := b.ReadDraft()
	check(t, err)
	dir := p.Home + "/tasks/" + p.ID
	if err = b.Freeze(dir, d); err == nil {
		t.Fatal("incomplete change table")
	}
	put(t, b.DraftDir(), "changes.json", `[{"from":"N1","how":"没变","to":"N1"},{"from":"A1","how":"没变","to":"A1"},{"from":"R1","how":"没变","to":"R1"},{"from":"A1.1","how":"没变","to":"A1.1"},{"from":"A2","how":"改写","to":"A2"}]`)
	d, err = b.ReadDraft()
	check(t, err)
	check(t, b.Freeze(dir, d))
	i := PlanInput{Brief: b.Digest(), Instance: task.Token(), Round: 1, Draft: d.Digest()}
	j := Job{Input: Input{Instance: i.Instance}, Dir: dir, Home: p.Home, User: p.User, Out: dir + "/out", Binary: "/bin/fw", Source: b.PlanTree()}
	j.ask = func(_ context.Context, r seat.Request, _ []byte) (seat.Reply, error) {
		return respond(approvedRows()), nil
	}
	r, err := j.RunPlan(ctx, b, i)
	check(t, err)
	check(t, r.Save(dir))
	if _, e := b.Proposal(p.Home, r, true, ""); e == nil {
		t.Fatal("auto-approved a revision")
	}
	proposal, err := b.Proposal(p.Home, r, false, "")
	check(t, err)
	g := Grant{Instance: i.Instance, Brief: b.Digest(), Report: r.ID(), Version: d.Digest(), Revision: r.Revision, ChoiceID: proposal.Revision}
	put(t, spec.Tree, ".fw/task.md", "third version")
	if _, e := b.Install(ctx, p.Home, dir, g); e == nil {
		t.Fatal("lost concurrent change")
	}
	put(t, spec.Tree, ".fw/task.md", contract)
	b1, err := b.Install(ctx, p.Home, dir, g)
	check(t, err)
	b2, err := b.Install(ctx, p.Home, dir, g)
	check(t, err)
	if b1.Order != b2.Order || b1.Order == spec.Order {
		t.Fatal("install not idempotent")
	}
	spec.Activate(&b1)
	o, e := Load(p.Home, p.ID, spec)
	check(t, e)
	if o.Version != 2 || o.Raw != d.Raw || o.Parent != v.Revision || o.Automatic {
		t.Fatal("bad approval")
	}
	for path, want := range map[string]string{"clamp.py": "work in progress", ".fw/task.md": d.Raw} {
		raw, e := os.ReadFile(o.Tree + "/" + path)
		check(t, e)
		if string(raw) != want {
			t.Fatal("wrong files after approval", path)
		}
	}
}
