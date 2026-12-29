package proc

import (
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

// Expire the inner handover before any outer wake deadline. The test
// process stands in for a live registration that does not answer probes.
func TestWaitExitReportsOnlyMatchingPhase(t *testing.T) {
	s5Home(t)
	before := task.Config.MS.Run
	t.Cleanup(func() { task.Config.MS.Run = before })
	task.Config.MS.Run = 50
	r := RunRecord{Record: Self(), Gen: "R1", JudgeGen: "J1"}
	task.Save(task.Dir+"run.json", r)
	live := Judge{Record: Self(), Parent: r.Record, Gen: r.JudgeGen, RunGen: r.Gen, Phase: "认领信箱"}
	for _, test := range []struct {
		name    string
		change  func(*Judge)
		visible bool
	}{
		{"same", func(*Judge) {}, true},
		{"other run", func(j *Judge) { j.RunGen = "R2" }, false},
		{"other judge", func(j *Judge) { j.Gen = "J2" }, false},
		{"other parent", func(j *Judge) { j.Parent.Born++ }, false},
		{"reused pid", func(j *Judge) { j.Born++ }, false},
		{"empty phase", func(j *Judge) { j.Phase = "" }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			j := live
			test.change(&j)
			task.Save(task.Dir+"judge.json", j)
			err := Protect(r.WaitExit)
			if err == nil || !strings.Contains(err.Error(), "未确认仍在收尾") ||
				strings.Contains(err.Error(), "旧裁判最后停在：") != test.visible ||
				strings.Contains(err.Error(), live.Phase) != test.visible {
				t.Fatalf("unexpected handover message: %v", err)
			}
		})
	}
}
