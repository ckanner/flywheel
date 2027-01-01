package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/task"
)

// This is only the pre-task selection. It cannot run a client in the repo
// or change a task. After selection the normal supervised open owns the task.
func (h *Host) Picker(ctx context.Context, root string, argv ...string) error {
	if h.Mode != "rex" || h.Server == "" || !filepath.IsAbs(root) {
		return errors.New("请选择 Rex 终端和项目目录")
	}
	h.CheckVersion()
	return h.named(ctx, "飞轮 · 选择", root, argv)
}

// Listener keeps the exact two-argument command used by the Rex recovery rule.
func (h *Host) Listener(ctx context.Context) error {
	if h.Mode != "rex" || h.Server == "" || !filepath.IsAbs(task.Home) {
		return errors.New("请选择 Rex 服务")
	}
	h.CheckVersion()
	return h.named(ctx, "飞轮", task.Home, []string{"listen"})
}

// Rex builds the pane environment from its server. Forward the directory
// used by this caller's ownership check, never the daemon's credentials.
func (h *Host) paneEnv(cmd []string) []string {
	cmd = append(cmd, "--env", "FW_HOME="+task.Home, "--env", "REX_SERVER="+h.Server)
	if root := os.Getenv(sandbox.OnCallDirEnv); root != "" {
		cmd = append(cmd, "--env", sandbox.OnCallDirEnv+"="+root)
	}
	return cmd
}

func (h *Host) named(ctx context.Context, title, root string, argv []string) error {
	cmd := h.paneEnv([]string{"new", title, "--shell=none", "-c", root})
	if h.Rex != "" {
		cmd = append(cmd, "--env", "FW_REX="+h.Rex)
	}
	cmd = append(cmd, "--json", "--", task.Self)
	_, e := h.rex(ctx, "", nil, append(cmd, argv...)...)
	return e
}
