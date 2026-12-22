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

func clientDir(role string, n int) string { return task.PrivateDir(role + "-" + task.Num(n)) }
func Path(role string, n int) string      { return proc.SeatPath(role, n) }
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
		if slices.Contains([]string{"FW_TASK", "FW_PID", "FW_HOME", "FW_SEAT", "FW_LAUNCH", "FW_PANE_GEN", "FW_SEAT_GEN"}, k) {
			continue
		}
		if strings.HasPrefix(k, "FW_") || slices.Contains([]string{"HOME", "PATH", "TERM", "LANG", "USER", "SHELL", "TMPDIR"}, k) {
			clean = append(clean, kv)
		}
	}
	return clean
}
func env(role string, n int) []string {
	return append(CleanEnv(), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_LAUNCH="+task.Num(n), "FW_SEAT="+role, "FW_PID="+task.Num(os.Getpid()), "CODEX_HOME="+clientDir(role, n))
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
	defer proc.MustLock(task.Work(role+".lock"), time.Now().Add(task.SeatWait())).Close()
	gen := task.Generation(os.Getenv("FW_PANE_GEN"))
	current := func(s *task.State) bool {
		if s.Stopped || s.Gate.Done || !s.LaunchOpen || s.Gate.Paused || (role == "dev" && n != s.Gate.Launch) {
			return false
		}
		return gen == "" || (s.Seats[role].Gen.Matches(gen) && s.Seats[role].Phase == "starting" && task.CurrentPane(role, n))
	}
	s := load()
	if !current(s) {
		return
	}
	client := task.Config.Dev
	if role == "plan" && n == 1 {
		client = task.Config.Plan
	} else if role != "dev" || n != s.Gate.Launch {
		return
	}
	var old proc.Record
	owner := task.Mail(role + ".json")
	if old.Read(owner) && old.Alive() {
		return
	}
	path := Path(role, n)
	prior := proc.ClientAt(role, n)
	if prior.Alive() || gen.Matches(prior.SeatGen) {
		return
	}
	if len(client.Command) == 0 {
		return
	}
	// 旧守护放开组锁以后才可以替换它还会更新的健康登记。
	task.Check(proc.GroupFree(role, true, time.Now().Add(proc.ExitWait)))
	s = load()
	if !current(s) {
		return
	}
	r := proc.Client{Record: proc.Self(), Home: task.Home, Launch: n, Manual: gen == ""}
	// 旧组已收完，新客户端还没写过。手动接手时裁判可能不在，未消费的分界也要交给下一任。
	if role == "dev" && s.Transcript != "" && prior.SeatGen != "" {
		path := s.Transcript
		offset := s.Chats[path].Offset
		for _, cut := range prior.Cuts(s.Chats[path]) {
			if cut.Path == path && cut.Offset > offset {
				r.History = append(r.History, cut)
				offset = cut.Offset
			}
		}
		if size := task.ChatSize(path); size > offset {
			r.History = append(r.History, task.Cursor{Path: path, Gen: prior.SeatGen, Offset: size})
		}
	}
	for i := range r.History {
		r.History[i].Path = task.StoreChatPath(r.History[i].Path)
	}
	register := func(id task.Generation) {
		r.SeatGen = id
		lock, err := proc.UseMail()
		task.Check(err)
		defer lock.Close()
		task.Save(path, r)
		task.Save(owner, r)
	}
	if r.Manual {
		gen.Next(nil, register)
	} else {
		register(gen)
	}
	task.Must(os.Setenv("FW_SEAT_GEN", string(r.SeatGen)))
	exe, e := exec.LookPath(client.Command[0])
	task.Must(e)
	untilExec := proc.GuardClient(role)
	defer untilExec.Close()
	s = load()
	if !current(s) {
		return
	}
	id := s.Thread
	if role == "plan" {
		id = s.PlanThread
	}
	args := slices.Clone(client.Command)
	file := clientDir(role, n) + "/hooks.json"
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
	task.Point("client")
	if !task.Current() {
		return
	}
	lock, err := proc.UseMail()
	task.Check(err)
	defer lock.Close()
	task.Must(syscall.Exec(exe, args, append(env(role, n), "FW_SEAT_GEN="+string(r.SeatGen))))
}
