package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func newJudge(t *testing.T) *runner {
	t.Helper()
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	task.Config.Tree = t.TempDir()
	return &runner{State: task.New()}
}
func TestReplayInputsOnly(t *testing.T) {
	j := newJudge(t)
	j.record("restart", facts{})
	d := facts{Code: "first"}
	j.record("step", d)
	n := j.Gate.Letter.ID
	j.record("opening", facts{})
	j.record("step", facts{Code: "next", Receipt: n})
	j.record("check.result", facts{Result: &result{Fails: []issue{{"x", "检查失败"}}}})
	j.record("step", facts{Code: "next"})
	j.record("step", facts{Code: "next"})
	j.record("ctl.pause", facts{ID: "a", Message: &task.Message{Op: "pause"}})
	want := task.JSON(j.State)
	if len(j.Mail) != 2 || j.Texts["x"] == "" || !j.Gate.Paused {
		t.Fatal(string(want))
	}
	log := task.Events(false)
	for raw := range bytes.Lines(log) {
		var fields map[string]any
		if json.Unmarshal(raw, &fields) != nil || len(fields) != 4 || fields["kind"] == nil || fields["at"] == nil || fields["data"] == nil || bytes.Contains(raw, []byte(`"gate":`)) {
			t.Fatal(string(raw))
		}
	}
	task.Remove(task.Dir + "state.json")
	task.Put(task.Dir+"events.jsonl", append(log, []byte(`{"seq":`)...), 0600)
	path := task.Config.Tree + "/.fw/inbox/" + task.Num(n) + ".md"
	task.Remove(path)
	got := replay(true)
	if !bytes.Equal(want, task.JSON(got.State)) || !bytes.Equal(task.Events(false), log) {
		t.Fatal("重放与实时状态不一致")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("回放写了信箱")
	}
	got.record("ctl.resume", facts{ID: "b", Message: &task.Message{Op: "resume"}})
	if replay(false).Gate.Paused {
		t.Fatal("修复半行后没接着走")
	}
}
func TestTransientReadError(t *testing.T) {
	j := newJudge(t)
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	path := task.Config.Tree + "/.fw/cases.json"
	task.Put(path, []byte("{"), 0600)
	if j.snapshot().Code != "" || j.Gate.Paused {
		t.Fatal("读到半行就停了")
	}
	task.Put(path, []byte("{}"), 0600)
	if j.snapshot().Code == "" || j.failed != 0 {
		t.Fatal("文件恢复后没有自行继续")
	}
	task.Put(path, []byte("{"), 0600)
	j.failed = task.Now() - 11000
	if j.snapshot().Code != "" || !j.Gate.Paused || j.Problem == "" {
		t.Fatal("持续读不全却没停")
	}
}

func TestJudgeIgnoresMailboxAndConsumesHook(t *testing.T) {
	j := newJudge(t)
	t.Setenv("FW_HOST", "none")
	t.Setenv("REX_SERVER", "")
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	host.Load(true)
	judge(-1)
	task.Put(task.Config.Tree+"/.fw/done/1.json", []byte("{}"), 0600)
	c := exec.Command("git", "-C", task.Config.Tree, "-c", "core.hooksPath=/dev/null", "status", "--porcelain", "--untracked-files=all")
	out, err := c.Output()
	task.Must(err)
	if len(out) != 0 {
		t.Fatal(string(out))
	}
	task.Save(hook.Path("dev", 1), proc.Self())
	m := task.Message{Op: "session", Launch: 1, PID: os.Getpid(), Session: "abc"}
	task.Save(task.Dir+"in/hook.json", m)
	j.input(task.Files("in"))
	if j.Thread != "abc" || len(task.Files("in")) != 0 || len(task.Files("out")) != 0 {
		t.Fatal("钩子没处理完或留下了答复")
	}
}

func TestPanel(t *testing.T) {
	j := newJudge(t)
	for _, why := range []string{"nodoor", "noreceipt", "noprogress", "user", "dev", "plan", "run", "seat", "jobs"} {
		if strings.HasPrefix(why, "no") {
			j.Gate.Wait = &gate.Wait{Kind: "stuck", Arg: why}
		} else {
			j.Held = []string{why}
		}
		j.panel()
		if !j.Needs || j.Line == "" || strings.Contains(j.Line, why) || len([]rune(j.Line)) > 20 {
			t.Errorf("%s 得到 %q", why, j.Line)
		}
	}
}

func TestLateKnockWhileWriting(t *testing.T) {
	j := newJudge(t)
	task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
	path := task.Config.Tree + "/code"
	task.Put(path, []byte("before"), 0600)
	start := j.snapshot()
	d := facts{Code: start.Code, Table: start.Table}
	j.record("restart", facts{})
	j.record("step", d)
	letter := j.Gate.Letter.ID
	old := hook.Note(j.Gate.Letter)
	d.Lost = true
	j.record("step", d)
	if old == hook.Note(j.Gate.Letter) {
		t.Fatal("没有重敲")
	}
	d.Lost = false
	d.Message = &task.Message{Op: "start", Launch: 1, PID: os.Getpid(), Turn: "late", Prompt: old}
	j.record("hook.start", d)
	task.Put(path, []byte("half"), 0600)
	task.Put(task.Config.Tree+"/.fw/cases.json", []byte("{"), 0600)
	j = replay(true)
	j.h = &host.Host{Mode: "none"}
	task.Save(hook.Path("dev", 1), proc.Self())
	j.tick()
	if j.failed != 0 || j.view != start || j.Gate.Letter.State != "knocked" {
		t.Fatalf("忙时读了半截代码或作废信件 %+v", j.Gate.Letter)
	}
	task.Put(path, []byte("after"), 0600)
	task.Put(task.Config.Tree+"/.fw/cases.json", []byte("{}"), 0600)
	task.Save(task.Config.Tree+"/.fw/done/"+task.Num(letter)+".json", map[string]any{"letter": letter, "how": "changed"})
	task.Save(task.Dir+"in/stop.json", task.Message{Op: "stop", Launch: 1, PID: os.Getpid(), Turn: "late"})
	j.input(task.Files("in"))
	after := j.snapshot()
	if after.Code == start.Code || j.record("step", j.observe(after)) != "check" || j.Gate.Letter.ID != letter || j.Gate.Letter.State != "done" {
		t.Fatal("停下后没有一起收代码、表和回执")
	}
}

func TestTranscriptBeforeHook(t *testing.T) {
	for _, first := range []string{"start", "stop", "end"} {
		t.Run(first, func(t *testing.T) {
			j := newJudge(t)
			task.Must(exec.Command("git", "init", "-q", task.Config.Tree).Run())
			j.record("restart", facts{})
			snap := j.snapshot()
			j.record("step", facts{Code: snap.Code, Table: snap.Table})
			me := proc.Self()
			task.Save(hook.Path("dev", 1), me)
			m := task.Message{Op: "session", PID: me.PID, Launch: 1, HookPID: me.PID, HookBorn: me.Born, Session: "s", Path: task.Dir + "chat"}
			post := func(op string) {
				m.Op = op
				task.Save(task.Dir+"in/hook.json", m)
				j.input(task.Files("in"))
			}
			post("session")
			m.Turn, m.Prompt = "turn", hook.Note(j.Gate.Letter)
			line := task.JSON(map[string]string{"type": "start", "turn": m.Turn, "prompt": m.Prompt})
			task.Put(m.Path, append(line, '\n'), 0600)
			task.Put(task.Config.Tree+"/code", []byte("changed"), 0600)
			j.h = &host.Host{Mode: "none"}
			j.tick()
			j = replay(true)
			if j.Session != "busy" || j.Turns[m.Turn] || j.view != snap || j.Gate.Letter.State != "knocked" {
				t.Fatal("记录抢先验信或没有挡住下一次敲门")
			}
			switch first {
			case "start":
				post("start")
				if j.Gate.Letter.State != "void" || !strings.Contains(j.Mail[j.Gate.Letter.ID], "作废") {
					t.Fatal("放行前没有作废旧信")
				}
				return
			case "end":
				task.Put(m.Path, append(line, []byte("\n{\"type\":\"end\",\"turn\":\"turn\"}\n")...), 0600)
				j.transcript(j.view)
				if j.Session != "grace" || j.Gate.Letter.State != "received" {
					t.Fatal("没有从结束记录补上接信")
				}
			case "stop":
				m.HookBorn++
				post("start")
				m.HookBorn = me.Born
			}
			post("stop")
			post("start")
			if j.Session != "idle" || j.Gate.Letter.Tries != 1 || j.Gate.Letter.State != "new" {
				t.Fatalf("记录补报或迟到钩子计数错误 %+v", j.Gate.Letter)
			}
		})
	}
}
