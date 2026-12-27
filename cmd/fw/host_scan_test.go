package main

import (
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/task"
)

func TestClosedPaneLeavesInboxTime(t *testing.T) {
	j := runner{State: &task.State{Gate: gate.New(1)}, h: &host.Host{Mode: "rex"}}
	test := func(cost, delay, want int64) {
		t.Helper()
		if got := j.afterHostScan(20, 20+cost, 20+cost+delay) - (20 + cost); got != want {
			t.Fatalf("cost=%d delay=%d got=%d want=%d", cost, delay, got, want)
		}
	}
	test(340, 50, 50)
	j.Hold("user", true)
	test(340, 50, 50)
	j.Hold("dev", true)
	test(340, 50, 340)
	test(10, 50, 50)
	test(4000, 50, 1000)
	test(4000, 2000, 2000)
	j.Reopen = "dev"
	test(340, 50, 50)
	j.Reopen = ""
	j.Hold("dev", false)
	j.Hold("plan", true)
	test(340, 50, 340)
	j.h.Mode = "none"
	test(340, 50, 50)
}
