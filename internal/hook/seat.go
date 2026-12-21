package hook

import (
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

func key(role string, n int) string  { return role + "-" + task.Num(n) }
func Path(role string, n int) string { return task.Dir + "seats/" + key(role, n) + ".json" }
func settings(door string) any {
	hooks := map[string]any{}
	base := task.HookEnv + "exec '" + strings.ReplaceAll(task.Self, "'", "'\\''") + "' hook " + door + " "
	for ev, kind := range map[string]string{"SessionStart": "session", "UserPromptSubmit": "start", "Stop": "stop", "StopFailure": "stop"} {
		list := []any{map[string]any{"type": "command", "command": base + kind}}
		if door == "claude" && kind != "stop" {
			list = append(list, map[string]any{"type": "command", "command": base + "wait", "asyncRewake": true, "timeout": 604800})
		}
		hooks[ev] = []any{map[string]any{"hooks": list}}
	}
	return map[string]any{"hooks": hooks}
}
func CleanEnv() []string {
	var clean []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if slices.Contains([]string{"FW_TASK", "FW_PID", "FW_HOME", "FW_SEAT", "FW_LAUNCH", "FW_PANE_GEN"}, k) {
			continue
		}
		if strings.HasPrefix(k, "FW_") || slices.Contains([]string{"HOME", "PATH", "TERM", "LANG", "USER", "SHELL", "TMPDIR"}, k) {
			clean = append(clean, kv)
		}
	}
	return clean
}
func env(role string, n int) []string {
	return append(CleanEnv(), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_LAUNCH="+task.Num(n), "FW_SEAT="+role, "FW_PID="+task.Num(os.Getpid()), "CODEX_HOME="+task.Dir+key(role, n))
}
func Seat(role string, n int, load func() *task.State) {
	if role != "dev" && role != "plan" {
		return
	}
	// 还没拿到座位锁就退出，也能让裁判分清早退和仍在启动。
	if !proc.Starting(role, n) {
		return
	}
	task.Must(os.Chdir(task.Config.Tree))
	task.Mk(".fw")
	defer proc.MustLock(".fw/"+role+".lock", time.Now().Add(3*time.Second)).Close()
	s := load()
	if !task.CurrentPane(role, n) || s.Stopped || s.Gate.Done || !s.LaunchOpen || s.Gate.Paused {
		return
	}
	client, id := task.Config.Dev, s.Thread
	if role == "plan" && n == 1 {
		client, id = task.Config.Plan, s.PlanThread
	} else if role != "dev" || n != s.Gate.Launch {
		return
	}
	var old proc.Record
	owner := ".fw/" + role + ".json"
	if old.Read(owner) && old.Alive() {
		return
	}
	path := Path(role, n)
	if old.Read(path) && old.Alive() {
		return
	}
	if len(client.Command) == 0 {
		return
	}
	args := slices.Clone(client.Command)
	file := task.Dir + key(role, n) + "/hooks.json"
	task.Save(file, settings(client.Door))
	if client.Door == "claude" {
		if id == "" {
			b := make([]byte, 16)
			rand.Read(b)
			b[6] = b[6]&15 | 64
			b[8] = b[8]&63 | 128
			args = append(args, "--session-id", fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]))
		} else {
			args = append(args, "--resume", id)
		}
		args = append(args, "--settings", file)
	} else if id != "" {
		args = append(args, "resume", id)
	}
	if role == "dev" && Pending(s) {
		args = append(args, Note(s.Gate.Letter))
	}
	r := proc.Self()
	task.Save(owner, r)
	task.Save(path, r)
	exe, e := exec.LookPath(args[0])
	task.Must(e)
	proc.GuardClient(role)
	task.Point("client")
	task.Must(syscall.Exec(exe, args, env(role, n)))
}
