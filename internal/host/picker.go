package host

import (
	"context"
	"errors"
	"github.com/ckanner/flywheel/internal/task"
	"path/filepath"
)

// This is only the pre-task selection. It cannot run a client in the repo
// or change a task. After selection the normal supervised open owns the task.
func (h *Host) Picker(ctx context.Context, root string, argv ...string) error {
	if h.Mode != "rex" || h.Server == "" || !filepath.IsAbs(root) {
		return errors.New("请选择 Rex 终端和项目目录")
	}
	h.CheckVersion()
	cmd := []string{"new", "飞轮 · 选择", "--shell=none", "-c", root, "--env", "FW_HOME=" + task.Home, "--env", "REX_SERVER=" + h.Server}
	if h.Rex != "" {
		cmd = append(cmd, "--env", "FW_REX="+h.Rex)
	}
	cmd = append(cmd, "--json", "--", task.Self)
	_, e := h.rex(ctx, "", nil, append(cmd, argv...)...)
	return e
}
