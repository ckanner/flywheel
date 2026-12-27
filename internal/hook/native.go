package hook

import (
	"os"
	"strings"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

func request(c task.Client, role string, n int, id, note string) seat.Request {
	return seat.Request{Client: c, Tree: task.Config.Tree, Main: task.Config.Main, Home: task.Home,
		User: os.Getenv("HOME"), Dir: clientDir(role, n), Binary: task.Self, Role: role, Session: id, Prompt: note}
}
func native(c task.Client, role string, n int, id, note string) ([]string, []string) {
	req := request(c, role, n, id, note)
	if c.Door == "codex" {
		task.Check(req.CheckHooks())
	}
	cmd, err := req.Start(nil)
	task.Check(err)
	task.Check(req.Prepare(cmd))
	env := append(cmd.Env, "FW_HOME="+task.Home, task.InstanceEnv(), "FW_TASK="+task.ID,
		"FW_LAUNCH="+task.Num(n), "FW_SEAT="+role, "FW_PID="+task.Num(os.Getpid()))
	return cmd.Args, env
}

// Native hooks must be launched by this exact client, not a second client
// started from one of its tools. A detached, re-parented process is not proof.
func fromClient(door string, owner proc.Record) bool {
	if door == "claude" && (os.Getenv("CLAUDE_PID") != task.Num(owner.PID) || os.Getenv("CLAUDE_CODE_ENTRYPOINT") != "cli") {
		return false
	}
	pid := os.Getppid()
	for steps := 0; pid > 1 && steps < 8; steps++ {
		if pid == owner.PID {
			return owner.Alive()
		}
		p, e := unix.SysctlKinfoProc("kern.proc.pid", pid)
		if e != nil || p == nil {
			return false
		}
		name := unix.ByteSliceToString(p.Proc.P_comm[:])
		if strings.Contains(name, "codex") || strings.Contains(name, "claude") || strings.HasPrefix(name, "agy") {
			return false
		}
		pid = int(p.Eproc.Ppid)
	}
	return false
}
