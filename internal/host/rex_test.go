package host

import (
	"github.com/ckanner/flywheel/internal/task"
	"testing"
)

func TestHostMismatch(t *testing.T) {
	t.Setenv("FW_HOST", "none")
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("REX_SERVER", "")
	task.Init("ctl", "T1")
	Load(true)
	if Load(false).Mode != "none" {
		t.Fatal("没有记住界面")
	}
	t.Setenv("FW_HOST", "rex")
	defer func() {
		if recover() == nil {
			t.Fatal("接受了另一个界面")
		}
	}()
	Load(false)
}
