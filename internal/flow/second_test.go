package flow

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func TestSecondProposalIsIndependentAndBoundToChoice(t *testing.T) {
	for _, writer := range []string{"agy", "codex"} {
		t.Run(writer, func(t *testing.T) {
			p := trial(t, "")
			p.Large, p.Alternate = true, writer
			spec, e := p.Begin(t.Context(), "只做限幅和常量", "claude", "", false)
			check(t, e)
			b, e := LoadBrief(p.Home, p.ID, spec)
			check(t, e)
			if b.Planner.Model != "claude-fable-5-2" {
				t.Fatal(b.Planner)
			}
			root := p.Home + "/tasks/" + p.ID
			page := strings.Replace(splitContract(), "不出另一稿：外部接口已定\n", "", 1)
			put(t, b.DraftDir(), "task.md", page)
			a, e := b.ReadDraft()
			check(t, e)
			check(t, b.Freeze(root, a))
			i := PlanInput{Instance: task.Token(), Brief: b.Digest(), Round: 1, Draft: a.Digest()}
			j := Job{Input: Input{Instance: i.Instance}, Spec: spec, Home: p.Home, User: p.User, Dir: root, Source: spec.Tree, Out: root + "/out"}
			n := 0
			j.ask = func(_ context.Context, r seat.Request, _ []byte) (seat.Reply, error) {
				n++
				raw, e := os.ReadFile(r.Tree + "/.fw/task.md")
				check(t, e)
				if r.Session != "" {
					t.Fatal("unrelated conversation")
				}
				if n == 1 {
					data, err := os.ReadFile(r.Tree + "/.fw/review.json")
					check(t, err)
					if len(raw) > 0 || strings.Contains(string(data), "S1 限幅") || r.Role != "alternative" || r.Client.Door != writer {
						t.Fatal("primary draft visible to second writer")
					}
					return respond(Option{Approach: "常量先行", Risks: []string{"接口可能变动"}, Delivery: []string{"先定义常量", "再做限幅"}, Checks: []string{"验证零和负数"}}), nil
				}
				if n != 2 || r.Client.Door == writer || r.Client.Door == "claude" || string(raw) != page || r.Role != "review" {
					t.Fatal(n, r.Client, r.Role)
				}
				reply := approvedRows()
				reply.Rows = append(reply.Rows, PlanRow{"R2", "常量", "已包含", false}, PlanRow{"A3", "常量", "可操作", false})
				return seat.Reply{Session: "reader", Body: task.JSON(reply)}, nil
			}
			report, e := j.RunPlan(t.Context(), b, i)
			check(t, e)
			if n != 1 || report.Alternative == nil || len(report.Blocks) != 1 || report.Revision != "" {
				t.Fatal(report)
			}
			check(t, report.Save(root))
			decision := Comparison{report.Alternative.ID(), "原稿", "先做限幅，便于独立验证核心行为"}
			put(t, b.DraftDir(), "comparison.json", string(task.JSON(decision)))
			other, e := b.ReadDraft()
			check(t, e)
			if a.Digest() == other.Digest() {
				t.Fatal("not versioned")
			}
			check(t, b.Freeze(root, other))
			i.Draft, i.Prior, i.Round, j.Out = other.Digest(), report.ID(), 2, root+"/final"
			r, e := j.RunPlan(t.Context(), b, i)
			check(t, e)
			grant, e := b.Proposal(p.Home, r, false, "")
			check(t, e)
			if n != 2 || grant.Order.Compared == nil || grant.Order.Compared.Decision != decision {
				t.Fatal(grant)
			}
			if _, e = b.Proposal(p.Home, r, true, ""); e == nil {
				t.Fatal("unattended large task")
			}
			grant.Order.Compared.Decision.Alternative = "different"
			if _, e = grant.Order.Page(); e == nil {
				t.Fatal("mismatched independent proposal")
			}
			r.Alternative = nil
			if _, e = b.Proposal(p.Home, r, false, ""); e == nil {
				t.Fatal("missing alternative")
			}
		})
	}
}
