package flow

import (
	"context"
	"testing"

	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func TestCorrectionsCannotExceedAllowance(t *testing.T) {
	n := 1
	s := run{Job: Job{Input: Input{Allowance: &n}, Out: t.TempDir(), ask: func(context.Context, seat.Request, []byte) (seat.Reply, error) {
		t.Fatal("client called after configured limit")
		return seat.Reply{}, nil
	}}, rec: Record{Calls: []Call{{Session: "1"}}}}
	req := seat.Request{Client: task.Client{Door: "claude"}}
	if _, e := s.call(context.Background(), &req, nil); e == nil || s.rec.Fault == nil || s.rec.Fault.Kind != task.Budget || len(s.rec.Calls) != 1 {
		t.Fatal(e, s.rec.Fault)
	}
}
