package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

// A dedicated empty directory prevents the trust dialog from including project hooks.
func connect(door string) error {
	if door != "codex" {
		return errors.New("用法 fw connect codex")
	}
	task.Init("connect", "connect")
	root := filepath.Join(task.Home, "connect")
	c, err := connectCodex(root)
	if err != nil {
		return err
	}
	if err := os.Chdir(root); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "专用目录 %s。只确认命令 %s hook codex 的四个钩子。若未显示，输入 /hooks。完成后退出。\n", seat.CodexHome(task.Home), task.ShellArg(task.Self))
	return syscall.Exec(c.Args[0], c.Args, c.Env)
}

func connectCodex(root string) (seat.Command, error) {
	cfg, err := seat.LoadConfig(task.Home)
	if err != nil {
		return seat.Command{}, err
	}
	r := seat.Request{Client: cfg.Select("codex", "", ""), Tree: root, Dir: root, Binary: task.Self, Home: task.Home, User: os.Getenv("HOME")}
	c, err := r.Start(nil)
	if err != nil {
		return seat.Command{}, err
	}
	// Resolve in the caller's PATH before changing directories or creating
	// any files. Never fall back to a different program on a config error.
	exe, err := exec.LookPath(c.Args[0])
	if err != nil {
		return seat.Command{}, err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return seat.Command{}, err
	}
	if err := r.InstallHooks(); err != nil {
		return seat.Command{}, err
	}
	if err := r.Bootstrap(); err != nil {
		return seat.Command{}, err
	}
	// Consent in config.toml is inherited by per-session profiles. A trust
	// granted in -p is not. Use the same path and --no-daemon without -p.
	c.Args = []string{exe, "--no-daemon"}
	return c, nil
}
