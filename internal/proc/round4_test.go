package proc

import (
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// 第四轮 4f：停止时所有清理共用一个期限。前面的组把时间用完，轮到后面的组时期限已过，
// 一次信号都不发就报“清理超时”，报的话里还写着“已发信号，进程未退出”。
// 规则四：期限用完，不等于不用动手，该发的信号至少发一次。
func TestExpiredStopDeadlineStillSignalsOnce(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	c, r := ownGroup(t, "sleep 60")
	defer func() {
		if r.Alive() {
			c.Process.Kill()
		}
		c.Wait()
	}()
	// 开机后头一秒起的组不发信号（防组号复用），等过这一秒，只为它不落在那条边界上。
	for time.Since(time.Unix(0, r.Born)) < 1100*time.Millisecond {
		time.Sleep(20 * time.Millisecond)
	}
	err := r.Kill(true, time.Now().Add(-time.Millisecond)) // 前面的组已经把这一次停止的时间用完了
	// 信号发出去了，组长要一点时间才真的退；sleep 60 自己是不会退的，一秒内没了就说明发过
	for end := time.Now().Add(time.Second); r.Alive() && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	if r.Alive() {
		t.Fatalf("期限已过，组长一秒后还活着（报的是：%v）：一次信号都没发，一个本来一下就能收掉的组留下了", err)
	}
}
