package task

import "testing"

func TestTemporaryOwnerNeedsBirthAndNonce(t *testing.T) {
	me := SelfRecord()
	for _, name := range []string{"state.json." + ownedToken() + ".tmp", ownedToken() + ".json"} {
		if r := FileOwner(name); r.PID != me.PID || r.Born != me.Born || !r.Alive() {
			t.Fatalf("不能核对写入者 %v", r)
		}
	}
	for _, name := range []string{"笔记.tmp", "x.44.101.tmp", "1000-00000000000000ff.1.10.json", "1000-00000000000000ff.9.0.tmp", "1000-00000000000000ff.9.5.txt"} {
		if FileOwner(name).PID != 0 {
			t.Errorf("认领了不属于自己的文件 %s", name)
		}
	}
}
