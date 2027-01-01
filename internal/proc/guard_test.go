package proc

import (
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestStartupProofIsBoundToOneSeat(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	leader := Record{PID: 12, Born: 500, Block: "block", SeatGen: "first"}
	if GuardHealthy("dev", leader) {
		t.Fatal("no proof")
	}
	// A live guard started before the upgrade may still carry the bit.
	path := task.Dir + "dev-guard.json"
	task.Save(path, guardState{guardRecord: guardRecord{Leader: leader}, Healthy: true})
	if !GuardHealthy("dev", leader) {
		t.Fatal("lost live guard proof")
	}
	task.Remove(path)
	if GuardHealthy("dev", leader) {
		t.Fatal("cleanup left a live guard")
	}
	task.Save(proofPath("dev"), startupProof{Leader: leader})
	if !GuardHealthy("dev", leader) || GuardHealthy("plan", leader) {
		t.Fatal("wrong role")
	}
	for _, edit := range []func(*Record){
		func(r *Record) { r.PID++ }, func(r *Record) { r.Born++ }, func(r *Record) { r.Block = "new" }, func(r *Record) { r.SeatGen = "next" },
	} {
		other := leader
		edit(&other)
		if GuardHealthy("dev", other) {
			t.Fatalf("accepted %v", other)
		}
	}
	for _, invalid := range []Record{
		{}, {PID: 12, Born: 500}, {PID: 12, SeatGen: "first"}, {PID: 1, Born: 500, SeatGen: "first"},
	} {
		task.Save(proofPath("dev"), startupProof{Leader: invalid})
		if GuardHealthy("dev", invalid) {
			t.Fatalf("incomplete seat %+v", invalid)
		}
	}
}
