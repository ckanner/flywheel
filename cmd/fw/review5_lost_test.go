package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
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
	var err error
	func() {
		defer func() { // 正式的路上这是写不成，不是读不明：裁判整个退掉，Try 不接
			if e := recover(); e != nil {
				err = fmt.Errorf("%v", e)
			}
		}()
		j.record("ctl.pause", facts{ID: "p", Message: &task.Message{Op: "pause"}})
	}()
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

// U04：对话记录放在任务目录里（codex 的就是），搬了 FW_HOME 还是那一份：接着上次读到的地方读，不从头再来。
// 从头再来，旧的那一轮会记到新客户端头上，没收到回执的次数多算一次。
func TestMovedHomeKeepsTranscriptPlace(t *testing.T) {
	j := t3Page(t)
	t3Chat(j, `{"type":"start","turn":"t1","prompt":"你帮我看看"}`)
	j.transcript(j.view)
	t3Chat(j, `{"type":"end","turn":"t1","how":"done"}`)
	j.transcript(j.view)
	starts := func() (n int) {
		for line := range strings.Lines(string(task.Events(false))) {
			var e event
			if json.Unmarshal([]byte(line), &e) == nil && e.Kind == "transcript.start" {
				n++
			}
		}
		return n
	}
	if starts() != 1 {
		t.Fatalf("没摆成要验的样子：该读到一轮，读到 %d 轮", starts())
	}
	moved := t.TempDir() + "/搬了"
	task.Must(os.Rename(task.Home, moved))
	t.Setenv("FW_HOME", moved)
	task.Init("judge", "T1")
	attach()
	j = replay(true)
	// 换一代客户端：座位照现状里那份对话记录，记下上一代写到哪里
	info, err := os.Stat(task.Dir + "chat")
	task.Must(err)
	me := proc.Self()
	me.SeatGen = "dev2"
	j.record("launch", facts{ID: "dev", Gen: me.SeatGen})
	task.Save(hook.Path("dev", 1), proc.Client{Record: me, Launch: 1,
		History: []task.Cursor{{Path: j.Transcript, Gen: s10Gen, Offset: info.Size()}}})
	j.Transcript = task.Dir + "chat" // 新开的客户端报来的是新的地方
	j.transcript(task.Snapshot{})
	if n := starts(); n != 1 {
		t.Errorf("搬了家，读过的那一轮又读了一遍：%d 轮", n)
	}
	t3Chat(j, `{"type":"start","turn":"t2","prompt":"接着说"}`)
	j.transcript(task.Snapshot{})
	if n := starts(); n != 2 || j.Turn != "t2" {
		t.Errorf("搬了家以后新写的一轮没接上：%d 轮，正在的是 %q", n, j.Turn)
	}
}
