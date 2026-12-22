package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func TestOrphanCleanupHandsOff(t *testing.T) {
	for _, where := range []string{"评审收尾", "停止收组", "停止收座位", "停止放信箱"} {
		t.Run(where, func(t *testing.T) {
			j := s4Judge(t)
			gone := make(chan struct{})
			defer func(old <-chan struct{}) { task.ParentGone = old }(task.ParentGone)
			task.ParentGone = gone
			dir := task.Config.Tree + "/.fw/"
			path := task.Dir + "jobs.lock"
			switch where {
			case "停止收座位":
				path = dir + "dev.lock"
			case "停止放信箱":
				path = dir + "mailbox.lock"
			}
			lock := proc.MustLock(path, time.Time{})
			defer lock.Close()
			// 让后台先留下真实的预登记，清理要等同一把锁。
			if path == task.Dir+"jobs.lock" {
				task.Save(task.Dir+"judge.json", proc.Judge{Record: proc.Self(), Gen: "j1"})
				out := task.Dir + "rounds/1/review-a/out"
				task.Mk(out)
				task.Mk(task.Dir + "rounds/1/review-a/tree")
				j.job = proc.Start("review", []string{"true"}, task.Config.Tree, out, nil, "r1")
			}
			stop := where != "评审收尾"
			request := task.Dir + "in/s.json"
			if stop {
				task.Save(request, task.Message{Op: "stop"})
			}
			timer := time.AfterFunc(50*time.Millisecond, func() { close(gone) })
			defer timer.Stop()
			if stop {
				j.receive(request)
				var why string
				if task.Read(task.ReplyPath(request), &why) {
					t.Fatalf("交接前就答了停止：%q", why)
				}
			} else {
				j.cancel()
			}
			if !task.Orphaned() || j.Cleanup || j.Problem != "" || len(j.Held) != 0 ||
				strings.Contains(string(task.Events(false)), context.Canceled.Error()) {
				t.Fatalf("被打断却记成故障：%s", task.Events(false))
			}
			if stop && (!j.stopping || len(task.Files("in")) != 1) {
				t.Fatal("停止没办完，原件或待办状态丢了")
			}
			if _, err := os.Stat(dir + "mailbox.json"); err != nil {
				t.Fatal("未收完就放了信箱", err)
			}
			if path == task.Dir+"jobs.lock" && len(task.Files("jobs")) != 1 {
				t.Fatal("没拿到锁却删了登记")
			}
			task.Must(lock.Close())
			task.ParentGone = nil
			next := replay(false)
			next.record("restart", facts{})
			next.recoverGroups()
			next.input(task.Files("in"))
			if next.Cleanup || len(task.Files("jobs")) != 0 || next.stopping || next.Gate.Paused != stop {
				t.Fatalf("接手没收完或多留了暂停：%s", task.Events(false))
			}
			if stop {
				var why string
				if !task.Read(task.Dir+"out/s.json", &why) || why != "" {
					t.Fatalf("停止没有补答成功：%q", why)
				}
			}
		})
	}
	t.Run("同时有真错误", func(t *testing.T) {
		j := newJudge(t)
		j.report("jobs", errors.Join(context.Canceled, errors.Join(os.ErrPermission, context.Canceled)))
		if !j.Cleanup || !j.Gate.Paused || j.Problem != os.ErrPermission.Error() {
			t.Fatalf("只该保留真错误：%q", j.Problem)
		}
	})
}
