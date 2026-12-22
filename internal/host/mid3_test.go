package host

import (
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第三次中途评审（2026-12-21）查出来的。

// P04 不开 Rex 时也一样：这一代起动的 fw run 还活着、只是报到慢，叫醒只说没确认，不发新号、不再起一份。
func TestLocalRunStillStartingIsNotReplaced(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "none")
	task.Init("ctl", "T1")
	self := task.Self
	t.Cleanup(func() { task.Self = self })
	task.Self = "/usr/bin/true" // 真起的话只起这个
	h := Load(true)
	h.Panes["run"] = Pane{Gen: "r1", Phase: "local"}
	h.Save()
	task.Save(task.Generation("r1").Starting(), proc.Self()) // 起动的那个还活着
	task.Config.MS.Run = 300
	for _, force := range []bool{false, true} {
		err := task.Try(func() { Load(false).Wake(force) })
		if now := Load(false).Panes["run"].Gen; now != "r1" {
			t.Fatalf("找回=%v：起动的那个还活着，又发了新号 %s 起了一份（%v）", force, now, err)
		}
		if err == nil || !strings.Contains(err.Error(), "run.json") {
			t.Errorf("找回=%v：该说没确认报到，说的是 %v", force, err)
		}
	}
}

// P06 开格那一行 sh 刚建好进程号文件、还没写进去就被杀了：空文件不能让以后每次找回都报读不明。
// 那一格已经没了，就当“起过、已经没了”，换一格。
func TestEmptyExecPIDDoesNotBlockForever(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"editor"}]}'`) // 飞轮那一格 wheel 已经不在
	h.Panes["run"] = Pane{Gen: "r1", Phase: "ready", Block: "wheel"}
	h.Save()
	task.Put(task.Generation("r1").ExecPID(), nil, 0o600) // 空的
	task.Config.MS.Run = 300
	err := task.Try(func() { Load(false).Wake(true) })
	if err != nil && strings.Contains(err.Error(), "起动进程号不完整") {
		t.Fatalf("格子早没了，一个空的进程号文件让找回每次都卡住：%v", err)
	}
	if !strings.Contains(s4Actions(), "window new") && !strings.Contains(s4Actions(), "split") {
		t.Errorf("没有另开一格：%q（%v）", s4Actions(), err)
	}
}

// P07 开着 Rex、开格没拿到格号（回执是空的）就换下来的那一代：没有起动凭据、回执的锁也没人拿着，就能收掉，不永远留着。
func TestRetiredPaneWithoutBlockIsCollected(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"}]}'`)
	g := task.Generation("r0")
	task.Put(g.Receipt(), nil, 0o600)
	h.Retired = map[task.Generation]string{g: ""}
	h.Save()
	for range 3 {
		h = Load(false)
		h.Collect(false)
		h.Save()
	}
	if _, err := os.Stat(g.PaneDir()); err == nil {
		t.Errorf("没拿到格号的旧一代，收了三眼还留着")
	}
	if _, ok := Load(false).Retired[g]; ok {
		t.Errorf("没拿到格号的旧一代还记在待收的单子上")
	}
}
