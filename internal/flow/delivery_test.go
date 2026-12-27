package flow

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func TestIntegrationResumesAndBindsTheReviewedInputs(t *testing.T) {
	o, j := fixture(t)
	put(t, o.Tree, "clamp.py", good+"\n")
	loadCandidate(t, &j, 1, "check")
	do(t, j)
	reviews := 0
	j.ask = func(_ context.Context, q seat.Request, _ []byte) (seat.Reply, error) {
		reviews++
		if reviews > 1 {
			b, e := os.ReadFile(q.Tree + "/.fw/review.json")
			if e != nil || q.Session != "review-thread" || !strings.Contains(string(b), "upstream") || !strings.Contains(string(b), "integration") {
				t.Fatal("wrong review", e, q.Session, string(b))
			}
		}
		return respond(cleanAnswer()), nil
	}
	loadCandidate(t, &j, 1, "review")
	do(t, j)
	code := j.Key[2]
	check(t, j.DeliveryProof(j.Dir, code))
	if j.DeliveryProof(j.Dir, o.Base) == nil {
		t.Fatal("another candidate reused the same proof")
	}
	integrate := func() {
		loadCandidate(t, &j, reviews+2, "integrate")
		j.Transfer = &task.Transfer{Branch: o.Target, From: o.Commit, Head: o.Commit, Code: code, Tree: j.Key[2]}
		j.Key[4] = o.Commit
	}
	put(t, o.Tree, "upstream", "unrelated")
	integrate()
	if j.Integrated(j.Dir) == nil {
		t.Fatal("accepted without recomputing")
	}
	r := do(t, j)
	if reviews != 2 || len(r.Calls) != 1 || r.Checks == nil || !accepted(r, j.Key[2]) {
		t.Fatal(r)
	}
	check(t, j.Integrated(j.Dir))
	put(t, o.Tree, "clamp.py", "def limit(n): return n\n")
	integrate()
	if j.Integrated(j.Dir) == nil {
		t.Fatal("stale integration proof")
	}
	r, e := j.Run(t.Context())
	if e != nil || r.Hold == "" || r.Checks == nil || len(r.Checks.Fails) == 0 || reviews != 2 {
		t.Fatalf("merged regression was not stopped before review %+v %v", r, e)
	}
}
