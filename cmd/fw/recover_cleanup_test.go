package main

import (
	"slices"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
)

// 进程收尾先发现归属变了，写下暂停。下一任裁判启动时已经收妥，
// find 仍要知道哪一个暂停是这次清理引起的，不能只看还有没有报错。
func TestFindAfterJobSweep(t *testing.T) {
	for _, pre := range []string{"", "user", "jobs"} {
		for _, restart := range []bool{false, true} {
			kind := "原地"
			if restart {
				kind = "换裁判"
			}
			t.Run(kind+"/"+pre, func(t *testing.T) {
				j := newJudge(t)
				var want []string
				if pre != "" {
					j.record("hold", facts{ID: pre})
					want = []string{pre}
				}
				j.record("cleanup", facts{ID: "jobs", Problem: "任务归属已变"})
				if restart {
					j = replay(false)
					j.record("restart", facts{})
					if msg := j.recoverGroups(); msg != "" {
						t.Fatal(msg)
					}
					if !slices.Contains(j.Held, "jobs") || j.Cleanup {
						t.Fatalf("找回以前：%v %t", j.Held, j.Cleanup)
					}
					j = replay(false)
				}
				if restart {
					a := j.readiness(proc.Answer{Ready: true})
					if !a.Ready || a.Cleanup || a.NeedsFind() != (pre != "jobs") {
						t.Fatalf("找回请求选错通路：%+v，原暂停 %q", a, pre)
					}
				}
				j.record("user.retry", facts{ID: "find-after-sweep.json"})
				for i := range 2 {
					msg, done := j.find()
					if !slices.Equal(j.Held, want) || j.Gate.Paused != (pre != "") || j.Cleanup || j.Problem != "" {
						t.Fatalf("第 %d 次找回（%q %t）剩下 %v，暂停 %t，清理 %t，问题 %q；要保留 %v", i+1, msg, done, j.Held, j.Gate.Paused, j.Cleanup, j.Problem, want)
					}
					j = replay(false)
					if j.readiness(proc.Answer{Ready: true}).NeedsFind() {
						t.Fatal("找回完成后还在要求重试清理")
					}
				}
			})
		}
	}
}
