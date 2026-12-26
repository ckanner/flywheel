package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 找回按了两次，两条都还不能答（对话记录这会儿读不了）：每条只管用一次。
// 往后一眼一眼地看，流水里不再添，客户端自己重开的次数也不许又清一遍。
func TestTwoWaitingFindsCountOnceEach(t *testing.T) {
	j := v5Seated(t)
	v5Looks(j, 1)
	at := stampNow()
	time.Sleep(time.Millisecond)
	for _, name := range []string{"a", "b"} {
		task.Save(task.Dir+"in/"+name+".json", bornAt(task.Message{Op: "find"}, at))
	}
	if j.issues == nil {
		j.issues = map[string]observation{}
	}
	look := func() {
		j.issues["对话记录"] = observation{count: 1, since: time.Now(), reason: "测试说读不了"} // 看不清：两条都先放着
		j.input(task.Files("in"))
	}
	look()
	if n := len(task.Files("in")); n != 2 {
		t.Fatalf("没摆成要验的样子：收件夹里还剩 %d 条，%s", n, v5Show(j))
	}
	size := func() int { b, _ := os.ReadFile(task.Dir + "events.jsonl"); return strings.Count(string(b), "\n") }
	before := size()
	j.Seats["dev"].Reopens = 3
	for range 5 {
		look()
	}
	if n := size() - before; n != 0 {
		t.Errorf("没有人再按，又看了 5 眼，流水多了 %d 行", n)
	}
	if n := j.Seats["dev"].Reopens; n != 3 {
		t.Errorf("没有人再按，自己重开过 3 次的，变成了 %d 次", n)
	}
}

// 裁判起得慢，过了十秒才能办事；ms.ready 定的是二十秒：找回得等到那时候，说好了，不能十秒一到就先走（docs/files.md 的 find T1、ready）。
func TestFindWaitsAsLongAsReadySays(t *testing.T) {
	j := newJudge(t)
	t.Setenv("FW_HOST", "none")
	j.h = host.FromEnv()
	j.h.Register()
	j.h.Save()
	defer func(ms int) { task.Config.MS.Ready = ms }(task.Config.MS.Ready)
	task.Config.MS.Ready = 20000
	task.Save(task.Dir+"spec.json", task.Config)
	lock := proc.MustLock(task.Dir+"run.lock", soon())
	defer lock.Close()
	me := proc.Self()
	r := proc.RunRecord{Record: me, Gen: "p1", JudgeGen: "j1", Since: task.Now()}
	judge := proc.Judge{Record: me, Parent: me, RunGen: r.Gen, Gen: r.JudgeGen}
	stop := judge.Listen()
	defer stop()
	judge.Enter("重放 events.jsonl")
	task.Save(task.Dir+"run.json", r)
	start, done, gone := time.Now(), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(gone)
		for {
			select {
			case <-done:
				return
			default:
			}
			ready := time.Since(start) > 11*time.Second
			judge.Answer(proc.Answer{Ready: ready, Phase: "重放 events.jsonl"}, 10*time.Millisecond)
			for _, p := range task.Files("in") {
				if ready {
					task.Reply(p, "")
				}
			}
		}
	}()
	why := func() (why any) {
		defer func() { why = recover() }()
		ctl("find", nil)
		return nil
	}()
	close(done)
	<-gone
	if why != nil {
		t.Errorf("裁判 11 秒后能办事，ms.ready 是 20 秒，找回等了 %s 就走了：%v", time.Since(start).Round(time.Second), why)
	}
}
