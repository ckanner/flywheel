package hook

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 叫醒的结论没提交成（登记换了代、锁换了、已经有结论）：盘上那一份一个字都不许动；
// 手里已经知道的原因也不能丢，报给人的要么是盘上同一代的结论，要么带着原来的原因（第五轮分段评审 S03、S06）。
func TestUncommittedWakeKeepsWhatIsKnown(t *testing.T) {
	const child, parent = "host.json：任务登记不全", "找回进程退出：exit status 2"
	for what, c := range map[string]struct {
		disk    wake
		newLock bool
		says    string
	}{
		"同一代已经有结论":  {wake{Gen: "1-a", Phase: "failed", Exit: Exit{1, child}}, false, child},
		"登记已经是别的一代": {wake{Gen: "2-b", Phase: "starting"}, false, parent},
		"锁换了一把":     {wake{Gen: "1-a", Phase: "starting"}, true, parent},
	} {
		t.Run(what, func(t *testing.T) {
			s9Home(t, `echo '{"blocks":[]}'`)
			lock := proc.MustLock(task.Dir+"wake.lock", time.Time{})
			defer lock.Close()
			task.Save(task.Dir+"wake.json", c.disk)
			before, err := os.ReadFile(task.Dir + "wake.json")
			task.Must(err)
			if c.newLock {
				task.Must(os.Remove(task.Dir + "wake.lock"))
				proc.MustLock(task.Dir+"wake.lock", time.Time{}).Close()
			}
			mine := wake{Gen: "1-a", Phase: "starting"}
			mine.finish(lock, "failed", Exit{1, parent})
			if after, err := os.ReadFile(task.Dir + "wake.json"); err != nil || string(after) != string(before) {
				t.Errorf("不归它写的那一份被改了：原来 %s，现在 %s（%v）", before, after, err)
			}
			if mine.Phase != "failed" || !strings.Contains(mine.Reason, c.says) {
				t.Errorf("报给人的是 %+v，已经知道的原因（%s）没了", mine, c.says)
			}
		})
	}
}
