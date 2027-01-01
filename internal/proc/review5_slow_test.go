//go:build fwtest

package proc

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 写结果花掉的时间不能从收组的三秒里扣：worker 停在写结果那一步超过三秒，放开以后头三次信号当没赶上，
// 仍要自己收干净（第五轮中途评审 Q04；做法是第五轮分段评审给的）。要用测试版的停点，由下面那个不带标签的来叫。
func TestTaggedSlowResultWrite(t *testing.T) {
	env := s5Home(t)
	task.Put(task.Home+"/kill.json", []byte(`{"inst":"worker:check#1","name":"write","n":2,"do":"stop"}`), 0o600)
	j := Start("check", []string{"sh", "-c", "sleep 60 & exit 0"}, task.Dir, task.Dir, env, "K1")
	var v struct {
		Pid  int
		Born int64
	}
	waitFor(t, func() bool {
		b, _ := os.ReadFile(task.Home + "/stopped")
		return json.Unmarshal(b, &v) == nil && v.Pid > 0
	})
	paused := time.Now()
	_, r := s5One(t)
	if r.Worker.PID != v.Pid || r.Phase != "running" {
		t.Fatalf("没停在写结果那一步：%+v %+v", v, r)
	}
	task.Must(os.Remove(task.Home + "/kill.json"))
	waitFor(t, func() bool { return time.Since(paused) > ExitWait+200*time.Millisecond })
	task.Must(unix.Kill(v.Pid, unix.SIGCONT))
	waitFor(t, func() bool { return !r.Worker.Alive() })
	if out, _ := os.ReadFile(task.Dir + "worker.out"); len(out) != 0 {
		t.Fatalf("worker 没收完就走了：%s", out)
	}
	if missed, _ := os.ReadFile(task.Home + "/missed"); len(missed) < 4 {
		t.Fatalf("没摆成：给整组只发了 %d 次信号，该头三次没赶上、第四次才灵", len(missed))
	}
	waitFor(t, j.Done)
}
