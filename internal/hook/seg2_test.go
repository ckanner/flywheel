package hook

import (
	"os"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第 2 段：敲门要拿等待钩子的锁。别人拿着不放时，敲门要在期限里回来、说清等的是哪把锁，
// 不能把裁判挂在那里；也不能写下 .wake、不能误删还在等的钩子。
func TestKnockReportsWaitLockTimeout(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir + "wait")
	me := proc.Self()
	me.SeatGen = "dev1"
	path := task.Dir + "wait/x.json"
	task.Save(path, waiter{me, me.PID})
	held := proc.MustLock(task.Dir+"wait.lock", time.Time{})
	defer held.Close()
	s := task.New()
	s.Gate.Step(gate.Seen{Session: "idle"})
	type answer struct {
		ok  bool
		err error
	}
	got := make(chan answer, 1)
	go func() { ok, err := Knock(s, me); got <- answer{ok, err} }()
	var a answer
	select {
	case a = <-got:
	case <-time.After(4 * time.Second):
		t.Fatal("等待钩子的锁被别人拿着，敲门四秒都没回来：裁判会挂在这里")
	}
	if a.ok || a.err == nil {
		t.Fatalf("拿不到锁，该报错、不算敲到，实际敲到 %v，错误 %v", a.ok, a.err)
	}
	if _, err := os.Stat(path + ".wake"); err == nil {
		t.Fatal("拿不到锁也写了 .wake")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("拿不到锁，却把还在等的钩子删了")
	}
}
