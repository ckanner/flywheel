package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

// A dedicated empty directory prevents the trust dialog from including project hooks.
func connect(door string) {
	task.Init("connect", "connect")
	if door != "codex" {
		panic("用法 fw connect codex")
	}
	home := seat.CodexHome(task.Home)
	root := filepath.Join(task.Home, "connect")
	task.Must(os.MkdirAll(root, 0700))
	r := seat.Request{Client: task.Client{Door: "codex", Native: true, Command: []string{"codex"}}, Tree: root, Dir: root, Binary: task.Self, Home: task.Home, User: os.Getenv("HOME")}
	task.Must(r.InstallHooks())
	c, e := r.Start(nil)
	task.Must(e)
	// The client remembers consent in the active profile. Trust in config.toml
	// is inherited by the per-session profiles. A trust granted in -p is not.
	c.Args = c.Args[:2]
	task.Must(r.Bootstrap())
	task.Must(os.Chdir(root))
	exe, e := exec.LookPath(c.Args[0])
	task.Must(e)
	fmt.Fprintf(os.Stderr, "专用目录 %s。只确认命令 %s hook codex 的四个钩子。若未显示，输入 /hooks。完成后退出。\n", home, task.ShellArg(task.Self))
	task.Must(syscall.Exec(exe, c.Args, c.Env))
}
