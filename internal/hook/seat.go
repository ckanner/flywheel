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
	"github.com/ckanner/flywheel/internal/sandbox"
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

// Only fw itself needs the on-call path to protect that directory inside
// its workers. Keep it out of user commands and client environments.
func CleanEnv(internal bool) []string {
	var clean []string
	for _, kv := range task.ChildEnv(false) {
		k, _, _ := strings.Cut(kv, "=")
		if slices.Contains([]string{"FW_TASK", "FW_PID", "FW_HOME", "FW_SEAT", "FW_LAUNCH", "FW_SEAT_GEN"}, k) {
			continue
		}
		if internal && k == sandbox.OnCallDirEnv || strings.HasPrefix(k, "FW_") || slices.Contains([]string{"HOME", "PATH", "TERM", "LANG", "USER", "SHELL", "TMPDIR"}, k) {
			clean = append(clean, kv)
		}
	}
	// Test builds also instrument the queue and worker processes. The
	// detector's exit delay must not exhaust a real queue deadline.
	if test := strings.TrimSpace(task.HookEnv); test != "" {
		clean = append(clean, test)
	}
	return clean
}
func env(role string, n int) []string {
	return append(CleanEnv(false), "FW_HOME="+task.Home, "FW_TASK="+task.ID, "FW_LAUNCH="+task.Num(n), "FW_SEAT="+role, "FW_PID="+task.Num(os.Getpid()), "CODEX_HOME="+clientDir(role, n))
}
func Seat(role string, n int, gen task.Generation, load func() *task.State) {
	// 还没拿到座位锁就退出，也能让裁判分清早退和仍在启动。
	if (role != "dev" && role != "plan") || !proc.Starting(role, n, gen) {
		task.ExpiredPane()
	}
	defer func() {
		if e := recover(); e != nil {
			msg := fmt.Sprint(e)
			if exit, ok := e.(Exit); ok {
				msg = exit.Reason
			}
			_ = proc.Protect(func() { task.Put(gen.SeatOut(), []byte(msg+"\n"), 0600) })
			panic(e)
		}
	}()
	cwd := task.Config.Tree
	if role == "plan" {
		cwd = task.Config.PlanTree()
	}
	task.Must(os.Chdir(cwd))
	defer proc.MustLock(task.Work(role+".lock"), time.Now().Add(task.SeatWait())).Close()
	current := func(s *task.State) bool {
		if s.Stopped || s.Gate.Done || !s.LaunchOpen || s.Gate.Paused || (role == "dev" && n != s.Gate.Launch) {
			return false
		}
		seat := s.Seats[role]
		return seat != nil && seat.Gen.Matches(gen) && seat.Phase == "starting" && gen.CurrentPane(role, n)
	}
	s := load()
	if !current(s) {
		return
	}
	client := task.Config.Writer()
	if role == "plan" && n == 1 {
		client = task.Config.Planner()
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
	r := proc.Client{Record: proc.Self(), Home: task.Home, Launch: n}
	r.SeatGen = gen
	func() {
		lock, err := proc.UseMail()
		task.Check(err)
		defer lock.Close()
		for _, target := range []string{path, owner} {
			if err := proc.Protect(func() { task.Save(target, r) }); err != nil {
				if proc.MailIO(err) {
					task.Check(fmt.Errorf("%s：%w", proc.WriteFailPrefix, err))
				}
				task.Check(err)
			}
		}
	}()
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
	if s.NewThread {
		id = ""
	}
	if role == "plan" {
		id = s.PlanThread
	}
	args := slices.Clone(client.Command)
	variables := env(role, n)
	note := ""
	if role == "plan" && s.Planning() && id == "" {
		note = "请先读 .fw/instructions.md 和 .fw/request.txt，查看仓库后和用户商量一页约定。"
		if task.Config.Team != nil && task.Config.Team.Plan != nil {
			note += "请先查看已有草稿和反馈，接着未完成的工作。"
		}
	} else if role == "plan" && s.Planning() && s.Plan.Response {
		note = PlanNote(s.Plan)
	} else if role == "dev" && Pending(s) {
		note = Note(s.Gate.Letter)
	}
	if client.Native {
		if role == "dev" && n == s.HigherLaunch {
			client = client.Stronger()
		}
		args, variables = native(client, role, n, id, note, s)
	} else {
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
		if note != "" {
			args = append(args, note)
		}
	}
	task.Point("client")
	if !task.Current() {
		return
	}
	// 等守护和重放期间，git clean 可能连座位登记一起清掉，别的任务也能认领了。
	lock, err := proc.UseMail()
	task.Check(err)
	defer lock.Close()
	task.Must(syscall.Exec(exe, args, append(variables, "FW_SEAT_GEN="+string(r.SeatGen))))
}
