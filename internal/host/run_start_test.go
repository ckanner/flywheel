package host

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func TestRunDiesWhileWaitingForLock(t *testing.T) {
	if os.Getenv("FW_TEST_WAIT_RUN") == "yes" {
		task.Init("run", "T1")
		proc.Run(task.Generation(os.Args[len(os.Args)-1]))
		return
	}
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"},{"block_id":"editor"}]}'`)
	p := Pane{Gen: "r1", Phase: "ready", Block: "wheel"}
	h.Panes["run"] = p
	h.Save()
	task.Put(p.Receipt(), []byte(`{"block_ids":["wheel"]}`), 0600)
	defer proc.MustLock(task.Dir+"run.lock", time.Time{}).Close()
	task.Config.MS.Run = 200
	child := exec.Command(task.Self, "-test.run=^TestRunDiesWhileWaitingForLock$", string(p.Gen))
	child.Env = append(os.Environ(), "FW_TEST_WAIT_RUN=yes", "REX_BLOCK=wheel")
	task.Must(child.Start())
	defer child.Wait()
	started := proc.Lookup(child.Process.Pid)
	defer func() { started.Kill(false, time.Now().Add(proc.ExitWait)) }()
	var r proc.Record
	for end := time.Now().Add(3 * time.Second); !r.Read(p.Starting()) && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if r.PID != started.PID || r.Born != started.Born || !r.Alive() || proc.Registration().PID != 0 {
		t.Fatalf("等锁时起动登记或父进程登记不对：%+v，%+v", r, proc.Registration())
	}
	if err := task.Try(func() { h.Wake(true) }); err == nil || s4Actions() != "" {
		t.Fatalf("还在等锁就动了格子：%v，%q", err, s4Actions())
	}
	task.Must(r.Kill(false, time.Now().Add(proc.ExitWait)))
	// 模拟的 Rex 只回开窗回执，不会真的启动下一份。
	err := task.Try(func() { h.Wake(true) })
	if err == nil || !strings.Contains(err.Error(), "run.json") || s4Actions() != "block close\nsplit -s\n" {
		t.Fatalf("死在锁前没有换格：%v，%q", err, s4Actions())
	}
}
