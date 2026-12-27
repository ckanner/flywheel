package pathpattern

import (
	"os"
	"testing"

	"github.com/ckanner/flywheel/internal/leftover"
)

// 收场核对：这一次起过的进程，跑完一个都不许剩（见 internal/leftover）。
func TestMain(m *testing.M) { os.Exit(leftover.Run(m.Run)) }
