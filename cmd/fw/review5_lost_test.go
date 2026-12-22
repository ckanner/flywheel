package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 目录还在、流水没了（删目录删到一半）：不能从半截重新开一本接着记，那样以后重放不出来，也看不出丢过东西。
// 要报错、说得出是流水没了（第五轮分段评审 S02）。
func TestLostLogIsNotRestarted(t *testing.T) {
	j := s4Judge(t)
	if j.Seq == 0 {
		t.Fatal("没摆成要验的样子：流水里该已经有东西")
	}
	path := task.Dir + "events.jsonl"
	task.Must(os.Remove(path))
	err := task.Try(func() { j.record("ctl.pause", facts{ID: "p", Message: &task.Message{Op: "pause"}}) })
	if b, e := os.ReadFile(path); !os.IsNotExist(e) {
		t.Errorf("流水没了，又从半截开了一本：%s", b)
	}
	if err == nil || !strings.Contains(err.Error(), "events.jsonl") {
		t.Errorf("流水没了，该报错、点名是哪个文件，实际 %v", err)
	}
}

// 排队敲门的命令真的退出 1，原因要从那条命令一路到流水：每一次一条，说得出是排队没成、去哪看
// （第五轮中途评审 Q06、分段评审 S06；TestEveryQueueFailureIsRecorded 只验了后一半，原因是测试自己喂的）。
func TestQueueCommandFailureReachesLog(t *testing.T) {
	j := s4Judge(t)
	fw := filepath.Join(t.TempDir(), "fw")
	if out, err := exec.Command("go", "build", "-o", fw, ".").CombinedOutput(); err != nil {
		t.Fatalf("编不出 fw：%v\n%s", err, out)
	}
	task.Self = fw // 排队命令的组长由 fw 来当
	exe := task.Home + "/client"
	task.Put(exe, []byte("#!/bin/sh\necho 连不上 >&2\nexit 1\n"), 0o700)
	task.Config.Dev = task.Client{Door: "codex", Command: []string{exe}}
	task.Config.MS.Lost = 600000 // 只看每一次怎么记，不等它算成丢信
	t.Cleanup(func() { task.Config.MS.Lost = 0 })
	task.Save(task.Dir+"judge.json", proc.Judge{Record: proc.Self(), Gen: "j1"})
	j.record("step", facts{Code: j.snapshot().Code})
	s10Seat(j, proc.Self())
	j.Thread, j.Session = "s", "idle"
	why := func() (all []string) {
		for line := range strings.Lines(string(task.Events(false))) {
			var e event
			if json.Unmarshal([]byte(line), &e) == nil && e.Kind == "missing" {
				all = append(all, e.Data.Problem)
			}
		}
		return all
	}
	r := j.seat("dev", 1)
	for n := 1; n <= 2; n++ {
		for end := time.Now().Add(20 * time.Second); len(why()) < n; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("排队命令退出 1，二十秒了流水里还只有 %q（现状：%s）", why(), j.warnings())
			}
			if j.job == nil {
				j.knock(r)
			}
			j.poll(nil)
		}
	}
	j.cancel() // 收场：最后那一眼可能又排了一次
	task.Must(proc.SweepJobs(soon()))
	for _, s := range why() {
		if !strings.Contains(s, "queue") || !strings.Contains(s, "command.out") {
			t.Errorf("流水里记的是 %q：该说得出是排队没成、去哪看", s)
		}
	}
}
