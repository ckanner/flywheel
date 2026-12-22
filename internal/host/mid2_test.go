package host

import (
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// N02 机器忙：飞轮那一格开了、看得见，里面的 fw run 还没写下起动登记。叫醒、找回等不到它报到，只说没确认，
// 不关它、不另开；起动登记写了、那个进程确实死了，才换掉它。
func TestUnconfirmedRunKeepsVisiblePane(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"},{"block_id":"editor"}]}'`)
	h.Panes["run"] = Pane{Gen: "r1", Phase: "ready", Block: "wheel"}
	h.Save()
	task.Config.MS.Run = 300
	for _, force := range []bool{false, true, false} {
		err := task.Try(func() { Load(false).Wake(force) })
		if err == nil || !strings.Contains(err.Error(), "run.json") || s4Actions() != "" || Load(false).Panes["run"].Gen != "r1" {
			t.Fatalf("找回=%v：没起动登记的格子，%v，动过格子：%q", force, err, s4Actions())
		}
	}
	task.Save(Load(false).Panes["run"].Starting(), proc.Record{PID: 1 << 22, Born: 1, Block: "wheel"}) // 起过、已经死了
	task.Try(func() { Load(false).Wake(true) })
	if !strings.HasPrefix(s4Actions(), "block close") {
		t.Errorf("起动的进程确实死了，还是没换：%q", s4Actions())
	}
}
