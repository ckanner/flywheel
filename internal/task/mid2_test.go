package task

import (
	"testing"
	"time"
)

// N03 规格里写了 0 或负数，就用默认值，不能当成“马上到期”。
func TestNonpositiveWaitsUseDefaults(t *testing.T) {
	for _, v := range []int{0, -1} {
		Config.MS.Poll, Config.MS.Grace, Config.MS.Lost, Config.MS.Hook, Config.MS.Run = v, v, v, v, v
		got := []time.Duration{PollWait(), GraceWait(), LostWait(), HookWait(), RunWait()}
		want := []time.Duration{time.Second, time.Minute, time.Minute, 10 * time.Second, 5 * time.Second}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("写 %d：第 %d 项得到 %v，该是 %v", v, i, got[i], want[i])
			}
		}
	}
	Config.MS.Hook = 1500
	if HookWait() != 1500*time.Millisecond {
		t.Errorf("正数没照写的来：%v", HookWait())
	}
}
