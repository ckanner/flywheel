package flow

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func splitContract() string {
	return strings.NewReplacer("大小：小", "大小：大 需要独立交接\n不出另一稿：外部接口已定", "## 不做", "- R2 添加常量代表最小值\n## 不做").Replace(contract) + `- A3 [评审] 常量已经在模块里定义（R2）
## 分段
- S1 限幅（R1）
- S2 常量（R2）
`
}

func TestWholeInventoryAndQuotes(t *testing.T) {
	p, e := agreement.Parse(splitContract())
	check(t, e)
	if !whole(p, 3) || whole(p, 2) || len(inventory(p)) != 5 || lastSegment(2) != 3 || lastSegment(1) != 1 {
		t.Fatal(p)
	}
	dir := t.TempDir()
	put(t, dir, "clamp.py", good+"\n")
	var rows []Fulfillment
	for _, id := range inventory(p) {
		rows = append(rows, Fulfillment{id, "done", quote{"clamp.py", 1, 1, good}, "已核对"})
	}
	check(t, coverage(p, rows, dir))
	if coverage(p, rows[1:], dir) == nil {
		t.Fatal("lost row")
	}
	for _, change := range []func(*Fulfillment){
		func(x *Fulfillment) { x.Evidence.Start = 0 },
		func(x *Fulfillment) { x.Evidence.Quote = broken },
		func(x *Fulfillment) { x.ID = rows[1].ID },
		func(x *Fulfillment) { x.State = "seems-ok" },
		func(x *Fulfillment) { x.Evidence.Path = "../test" },
		func(x *Fulfillment) { x.Reason = " " },
	} {
		q := slices.Clone(rows)
		change(&q[0])
		if coverage(p, q, dir) == nil {
			t.Fatal(q[0])
		}
	}
}

func TestTwoSegmentsFailOverallThenPass(t *testing.T) {
	o, j := fixture(t)
	o.Raw = splitContract()
	p, e := agreement.Parse(o.Raw)
	check(t, e)
	s := evidence.Suite{Lab: evidence.Lab{Home: j.Home, Dir: j.User, User: j.User}, Page: p, Project: o.Project, Original: o.Root}
	o.Before, e = s.Baseline(t.Context(), o.Base)
	check(t, e)
	j.Order, e = Seal(j.Home, o)
	check(t, e)
	j.Spec, e = o.Spec()
	check(t, e)
	put(t, o.Tree, ".fw/task.md", o.Raw)
	put(t, o.Tree, "clamp.py", good+"\n")
	var sessions []string
	run := func(seg, n int, missing bool) Record {
		t.Helper()
		loadCandidate(t, &j, n, "check")
		j.Key[0] = task.Num(seg)
		if r := do(t, j); len(r.Failures()) != 0 || len(r.Checks.Cases) != 1 {
			t.Fatalf("checks for segment %d: %+v", seg, r)
		}
		loadCandidate(t, &j, n, "review")
		j.Key[0] = task.Num(seg)
		j.ask = func(_ context.Context, r seat.Request, schema []byte) (seat.Reply, error) {
			if r.Role != "review" {
				t.Fatal(r.Role)
			}
			sess := "independent-" + task.Num(seg)
			if n <= 3 && r.Session != "" || n > 3 && r.Session != sess {
				t.Fatal("wrong conversation", n, r.Session)
			}
			sessions = append(sessions, sess)
			m := cleanAnswer()
			if seg > 1 {
				m.Matrix = append(m.Matrix, Verdict{"A3", "已看常量", "clamp.py 2"})
				if seg == 2 {
					m.Matrix = slices.Delete(m.Matrix, 1, 2)
				}
			}
			var response any = m
			if seg == 3 {
				if !strings.Contains(string(schema), `"coverage"`) {
					t.Fatal("missing independent inventory")
				}
				w := wholeAnswer{Matrix: m.Matrix, Carried: m.Carried, Findings: m.Findings}
				for _, id := range inventory(p) {
					row := Fulfillment{id, "done", quote{"clamp.py", 1, 1, good}, "限幅实现"}
					if id == "R2" || id == "A3" {
						row.Evidence = quote{"clamp.py", 2, 2, "MINIMUM = 1"}
						row.Reason = "常量"
						if missing && id == "R2" {
							row.State, row.Reason = "partial", "未导出常量"
						}
					}
					w.Coverage = append(w.Coverage, row)
				}
				response = w
			}
			v := respond(response)
			v.Session = sess
			return v, nil
		}
		x := do(t, j)
		check(t, x.CheckOperations(o, j.Spec, j.Input))
		return x
	}
	run(1, 1, false)
	if j.FinalProof(j.Dir, j.Key[2], p) == nil {
		t.Fatal("premature first segment")
	}
	put(t, o.Tree, "clamp.py", good+"\nMINIMUM = 1\n")
	run(2, 2, false)
	if j.FinalProof(j.Dir, j.Key[2], p) == nil {
		t.Fatal("missing overall review")
	}
	r := run(3, 3, true)
	if f := r.Failures(); len(f) != 1 || f[0].ID != "whole.R2" || j.FinalProof(j.Dir, j.Key[2], p) == nil {
		t.Fatal("partial implementation accepted", f)
	}
	put(t, o.Tree, "clamp.py", good+"\nMINIMUM = 1\n__all__ = ['limit','MINIMUM']\n")
	r = run(3, 4, false)
	if len(r.Failures()) > 0 || !slices.Equal(sessions, []string{"independent-1", "independent-2", "independent-3", "independent-3"}) {
		t.Fatal(sessions)
	}
	check(t, j.FinalProof(j.Dir, j.Key[2], p))
	r.Coverage = nil
	if r.CheckOperations(o, j.Spec, j.Input) == nil {
		t.Fatal("discarded coverage accepted")
	}
	// The overall and the intermediate stages are both required for delivery.
	c := j.Reports["1/1/review"]
	check(t, os.WriteFile(filepath.Join(j.Dir, c.Dir, "receipt.json"), []byte("{}"), 0600))
	if j.FinalProof(j.Dir, j.Key[2], p) == nil {
		t.Fatal("prior receipt changed")
	}
}
