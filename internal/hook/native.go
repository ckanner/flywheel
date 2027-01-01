package hook

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

func request(c task.Client, role string, n int, id, note string) seat.Request {
	tree := task.Config.Tree
	if role == "plan" {
		tree = task.Config.PlanTree()
	}
	return seat.Request{Client: c, Tree: tree, Main: task.Config.Main, Home: task.Home,
		User: os.Getenv("HOME"), Dir: clientDir(role, n), Binary: task.Self, Role: role, Session: id, Prompt: note}
}

var sessionUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// SessionStart and UserPromptSubmit can both precede Claude's first disk
// write. Only reclaim that same issued UUID when no transcript has ever
// been observed and no completed work could disappear on restart.
func unwritten(s *task.State) bool {
	if s == nil || s.ObservedChat || s.Gate == nil || s.Gate.Launch != 1 || s.Rounds != 0 || s.Usage == nil || s.Usage.Turns > 1 || len(s.Chats) != 1 || !sessionUUID.MatchString(s.Thread) || filepath.Base(s.Transcript) != s.Thread+".jsonl" || !filepath.IsAbs(s.Transcript) {
		return false
	}
	cur, ok := s.Chats[s.Transcript]
	if !ok || cur.Path != s.Transcript || cur.Offset != 0 || cur.Line != 0 || cur.Partial || cur.Digest != "" || cur.ResetGen != "" || cur.NativeTurn != "" {
		return false
	}
	_, err := os.Lstat(s.Transcript)
	return os.IsNotExist(err)
}

func native(c task.Client, role string, n int, id, note string, s *task.State) ([]string, []string) {
	req := request(c, role, n, id, note)
	req.Unwritten = c.Door == "claude" && role == "dev" && s.Thread == id && unwritten(s)
	if a := task.Config.Dev.Agent; role == "dev" && a != nil {
		task.Check(a.Check(req.Tree))
		if *a != task.AgentImage(a.Original, a.Mode, seat.AgyHooks(task.Self)) {
			task.Check(fmt.Errorf("已登记的钩子程序路径已变化"))
		}
	}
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
