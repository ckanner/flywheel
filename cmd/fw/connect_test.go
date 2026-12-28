package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func TestConnectUsesTheConfiguredCodex(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("FW_HOME", filepath.Join(root, "store"))
	t.Setenv("PATH", root)
	task.Init("connect", "connect")
	task.Must(os.Mkdir(task.Home, 0700))
	custom := filepath.Join(root, "client path")
	onPath := filepath.Join(root, "codex")
	for _, name := range []string{custom, onPath} {
		task.Must(os.WriteFile(name, []byte("#!/bin/sh\nprintf '%s\\n' \"$0\" \"$@\" \"$CODEX_HOME\"\n"), 0700))
	}
	work := filepath.Join(task.Home, "connect")
	cfg := filepath.Join(task.Home, "config.toml")
	set := func(name string) {
		task.Must(os.WriteFile(cfg, []byte("[clients.codex]\nprogram = "+strconv.Quote(name)+"\n"), 0600))
	}
	for _, bad := range []string{"codex", custom + "-missing"} {
		set(bad)
		if _, err := connectCodex(work); err == nil {
			t.Fatal("used PATH despite bad override")
		}
		for _, p := range []string{work, seat.CodexHome(task.Home)} {
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				t.Fatalf("unexpected setup %s: %v", p, err)
			}
		}
	}
	for _, program := range []string{custom, onPath} {
		if program == custom {
			set(program)
		} else {
			task.Must(os.Remove(cfg))
		}
		c, err := connectCodex(work)
		task.Must(err)
		if !slices.Equal(c.Args, []string{program, "--no-daemon"}) {
			t.Fatalf("wrong arguments: %q", c.Args)
		}
		cmd := exec.Command(c.Args[0], c.Args[1:]...)
		cmd.Env, cmd.Dir = c.Env, work
		b, err := cmd.Output()
		task.Must(err)
		if string(b) != strings.Join([]string{program, "--no-daemon", seat.CodexHome(task.Home), ""}, "\n") {
			t.Fatalf("wrong trust profile: %s", b)
		}
	}
}
