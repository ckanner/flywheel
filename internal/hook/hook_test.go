package hook

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func TestOnlyLastHookWaits(t *testing.T) {
	if os.Getenv("FW_WAIT_TEST") == "child" {
		task.Init("hook", "T1")
		Hook("wait")
		return
	}
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	me := proc.Self()
	me.SeatGen = "dev1"
	t.Setenv("FW_SEAT_GEN", string(me.SeatGen))
	task.Save(Path("dev", 1), proc.Client{Record: me, Launch: 1, Manual: true})
	start := func() <-chan error {
		c := exec.Command(task.Self, "-test.run=^TestOnlyLastHookWaits$")
		c.Stdin = strings.NewReader("{}")
		c.Env = append(os.Environ(), "FW_WAIT_TEST=child", "FW_PID="+task.Num(me.PID), "FW_LAUNCH=1", "FW_SEAT=dev", "GORACE=atexit_sleep_ms=0")
		task.Must(c.Start())
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		for until := time.Now().Add(3 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
			for _, p := range task.Files("wait") {
				var w waiter
				if task.Read(p, &w) && w.PID == c.Process.Pid {
					t.Cleanup(func() { w.Kill(false, time.Now().Add(3*time.Second)) })
					return done
				}
			}
		}
		t.Fatal("没有登记等待钩子")
		return nil
	}
	old, latest := start(), start()
	select {
	case err := <-old:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("上一轮的钩子一直没退")
	}
	s := task.New()
	s.Gate.Step(gate.Seen{Session: "idle"})
	if ok, err := Knock(s, me); !ok || err != nil {
		t.Fatal("没有找到最新的钩子")
	}
	select {
	case err := <-latest:
		if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 2 {
			t.Fatalf("没有敲到最新的钩子 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("最新的钩子没响应")
	}
}

func TestRewrite(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	s := task.New()
	s.Gate.Step(gate.Seen{Session: "idle"})
	l := s.Gate.Letter
	Mail(s, l)
	if !strings.Contains(s.Mail[l.ID], "- start 1：") {
		t.Fatal(s.Mail)
	}
	l.State = "void"
	Mail(s, l)
	if !strings.Contains(s.Mail[l.ID], "作废") || strings.Contains(s.Mail[l.ID], "要办的") {
		t.Fatal(s.Mail)
	}
}
func TestWhitelist(t *testing.T) {
	t.Setenv("AWS_PROFILE", "secret")
	t.Setenv("OSC7577_TOKEN", "secret")
	t.Setenv("REX_SERVER", "secret")
	for _, kv := range env("dev", 1) {
		if strings.HasSuffix(kv, "=secret") {
			t.Fatal("泄漏环境变量")
		}
	}
}
