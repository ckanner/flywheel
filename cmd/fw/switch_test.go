package main

import (
	"testing"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func TestSwitchWriterWaitsForQuiescence(t *testing.T) {
	j := newJudge(t)
	cfg := seat.Config{}
	w, r, _ := cfg.Pair("默认", "claude")
	task.Config.Dev = w
	task.Config.Order = "v1"
	initial := task.Config
	b := task.Blocked{Stage: "dev", Count: 1, Failure: task.Failure{Door: "claude", Kind: task.Quota}}
	j.record("provider.block", facts{Block: &b})
	next, e := flow.Rotate(task.Config, cfg, b, w, r, "默认")
	if e != nil {
		t.Fatal(e)
	}
	j.record("ctl.switch", facts{Build: &next, Message: &task.Message{Op: "switch"}, ID: "x"})
	if task.Config.Writer().Door != "claude" || j.Reopen != "dev" || j.Rotation == nil || j.Service != nil {
		t.Fatal(j.Reopen, j.Rotation, j.Service, j.Decisions)
	}
	task.Config = initial
	j = replay(false)
	if j.Rotation == nil || task.Config.Writer().Door != "claude" {
		t.Fatal("installed new client before prior group reaped")
	}
	j.record("reopened", facts{ID: "dev"})
	if !j.NewThread || j.Reopen != "" || task.Config.Writer().Door != "codex" || task.Config.CodeReader(r).Door != "agy" {
		t.Fatal(j.CurrentBuild, j.NewThread, j.Reopen)
	}
	task.Config = initial
	j = replay(false)
	if j.Rotation != nil || j.CurrentBuild == nil || task.Config.Writer().Door != "codex" || j.Service != nil {
		t.Fatal("replay lost assignment")
	}
}
