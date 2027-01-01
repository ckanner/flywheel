package host

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第 2 段：裁判认领要拿 host.lock。别人拿着不放时，认领要在期限里回来报错，host.json 原样不动；
// 放了以后再认领就成。
func TestClaimTimesOutWithoutOverwritingHost(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_HOST", "none")
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	FromEnv().Register()
	before, err := os.ReadFile(task.Dir + "host.json")
	task.Must(err)
	held := proc.MustLock(task.Dir+"host.lock", time.Time{})
	type answer struct {
		h   *Host
		err error
	}
	got := make(chan answer, 1)
	go func() { h, err := ClaimFor("", os.Getenv("REX_BLOCK")); got <- answer{h, err} }()
	var a answer
	select {
	case a = <-got:
	case <-time.After(5 * time.Second):
		held.Close()
		t.Fatal("host.lock 被别人拿着，认领五秒都没回来：裁判会挂在这里")
	}
	if a.err == nil {
		t.Fatal("拿不到 host.lock，认领却说成了")
	}
	if after, _ := os.ReadFile(task.Dir + "host.json"); !bytes.Equal(before, after) {
		t.Fatalf("没拿到锁就改了 host.json：\n%s\n变成\n%s", before, after)
	}
	held.Close()
	if _, err := ClaimFor("", os.Getenv("REX_BLOCK")); err != nil {
		t.Fatalf("锁放了，再认领还是不成：%v", err)
	}
}
