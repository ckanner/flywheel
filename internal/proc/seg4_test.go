package proc

import (
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

// 一份登记坏了，不能连累别的：坏的留着、报出是哪一份，能收的那一组照样收掉。
func TestSweepContinuesPastBadRecord(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	task.Mk(task.Dir + "jobs")
	bad, good := task.Dir+"jobs/a.json", task.Dir+"jobs/b.json"
	task.Put(bad, []byte("{"), 0o600)
	c, r := ownGroup(t, "sleep 60")
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }() // 只等一次：两处一起 Wait 是数据竞争
	defer func() { c.Process.Kill(); <-done }()
	task.Save(good, s5Record("b", r))
	err := SweepJobs(soon())
	if err == nil || !strings.Contains(err.Error(), bad) {
		t.Errorf("坏登记没报出来：%v", err)
	}
	if r.Alive() {
		t.Error("前面那份坏了，后面能收的一组也没收")
	}
	if _, e := os.Stat(bad); e != nil {
		t.Error("坏登记该留着：", e)
	}
	if _, e := os.Stat(good); !os.IsNotExist(e) {
		t.Error("收干净的那份登记还在")
	}
}
