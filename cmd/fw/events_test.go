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
	j.input(task.Files("in"), task.Snapshot{Code: "v1"})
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
