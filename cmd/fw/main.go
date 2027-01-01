package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

var startBorn, startBoot = int64(0), ""

func number(s string) int { n, _ := strconv.Atoi(s); return n }

const help = `飞轮 · 在 Rex 中开一件事

用法  fw <命令> [参数]
先设置 FW_HOME、FW_REX 和 REX_SERVER。请在各家官方客户端登录。

  fw connect codex                   在专用目录核对四条钩子
  fw doctor [claude|codex|agy]       检查本机配置，不调用模型
  fw rex install                     预览 Rex 命令面板动作
  fw project --repo .                预览当前仓库的检查配置

  fw start T1 --repo . --request "要做的事"
    --kind build                     做出来，默认等你批准
    --kind investigate               只读调查
    --kind review                    审一下已提交的代码
    --kind decide                    让模型判断种类

  fw alerts status                   查看排障和告警开关（默认关，用 on 开启，off 关闭）
  fw ctl state T1                    看状态
  fw ctl find T1                     找回面板
  fw ctl stop T1                     停止任务

T1 换成新的任务编号。更多选项见 docs/zh-CN/running.md。
`

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "help" || os.Args[1] == "--help" || os.Args[1] == "-h") {
		fmt.Print(help)
		return
	}
	if len(os.Args) >= 4 && os.Args[1] == "query" {
		gate := os.NewFile(3, "放行")
		if n, _ := gate.Read(make([]byte, 1)); n != 1 {
			os.Exit(1)
		}
		gate.Close()
		path, err := exec.LookPath(os.Args[3])
		if err == nil {
			err = unix.Exec(path, os.Args[3:], os.Environ())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(127)
	}
	defer func() {
		if e := recover(); e != nil {
			if exit, ok := e.(hook.Exit); ok {
				fmt.Fprintln(os.Stderr, exit.Reason)
				os.Exit(exit.Code)
			}
			msg := fmt.Sprint(e)
			if _, expected := e.(task.Unclear); !expected && len(os.Args) > 1 && os.Args[1] != "ctl" && !strings.HasPrefix(msg, "panic: ") {
				msg = "panic: " + msg
			}
			fmt.Fprintln(os.Stderr, msg)
			os.Exit(1)
		}
	}()
	startBorn, startBoot = task.Stamp()
	a := os.Args[1:]
	if len(a) > 0 && (a[0] == "inbox" || a[0] == "learn" || a[0] == "map" || a[0] == "capture" || a[0] == "offer" || a[0] == "clean" || a[0] == "show" || a[0] == "clean-pane") {
		if e := archiveAction(a); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) > 0 && a[0] == "view" {
		if len(a) != 4 {
			panic(hook.Exit{Code: 1, Reason: "请从任务面板打开视图"})
		}
		if e := viewTask(a[1], a[2], a[3]); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) > 0 && a[0] == "doctor" {
		if err := doctor(a[1:], os.Stdout); err != nil {
			panic(hook.Exit{Code: 1, Reason: err.Error()})
		}
		return
	}
	if len(a) > 0 && a[0] == "samples" {
		if e := samplesEntry(a[1:], os.Stdin); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) > 0 && a[0] == "design" {
		if e := designEntry(a[1:]); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) > 0 && a[0] == "alerts" {
		if e := alertsEntry(a[1:]); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) > 0 && a[0] == "listen" {
		if e := listen(a[1:]); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) > 0 && a[0] == "oncall" {
		if e := onCallEntry(a[1:]); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) > 0 && a[0] == "issue" {
		if e := issueEntry(a[1:]); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) > 0 && a[0] == "project" {
		if e := projectSetup(a[1:]); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) > 0 && a[0] == "rex" {
		if e := rexEntry(a[1:]); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) > 0 && (a[0] == "start" || a[0] == "prepare" || a[0] == "approve") {
		if e := manual(a); e != nil {
			panic(hook.Exit{Code: 1, Reason: e.Error()})
		}
		return
	}
	if len(a) == 2 && a[0] == "connect" {
		if err := connect(a[1]); err != nil {
			panic(hook.Exit{Code: 1, Reason: err.Error()})
		}
		return
	}
	if len(a) == 2 && a[0] == "hook" && os.Getenv("FW_TASK") == "" {
		return
	}
	if len(a) < 2 {
		panic(hook.Exit{Code: 1, Reason: "用法 fw <命令> [参数]，请用 fw --help 查看"})
	}
	role, id := a[0], a[1]
	var op string
	if role == "--wake" {
		role = "wake"
	} else if role == "ctl" {
		if len(a) < 3 {
			panic("缺少任务编号")
		}
		if a[1] == "open" && len(a) != 4 {
			panic("open 需要一份规格文件")
		}
		if noArgs(a[1]) && len(a) != 3 {
			panic(a[1] + " 不接受额外参数")
		}
		op, id = a[1], a[2]
	} else if role == "hook" {
		id = os.Getenv("FW_TASK")
	}
	task.Init(role, id)
	stopStart := time.Now()
	if role != "ctl" && role != "wake" {
		var deadline time.Time
		if role == "hook" {
			deadline = stopStart.Add(task.HookWait())
		}
		if role == "run" && len(a) == 3 && strings.HasPrefix(a[2], "--stop") {
			deadline = stopStart.Add(stopWait)
		}
		task.RetryReads(deadline)
	}
	if op == "stop" {
		// 收客户端会连同在它那一格敲的 ctl 一起收掉。另起会话，关完格才写终端。
		const child, born = "_FW_STOP_CHILD", "_FW_STOP_START"
		if os.Getenv(child) != "1" {
			c := exec.Command(task.Self, a...)
			c.Env = append(os.Environ(), child+"=1", born+"="+strconv.FormatInt(stopStart.UnixNano(), 10))
			c.SysProcAttr = &unix.SysProcAttr{Setsid: true}
			c.Stdout, c.Stderr = os.Stdout, os.Stderr
			task.Must(c.Start())
			c.Wait()
			os.Exit(c.ProcessState.ExitCode())
		}
		if ns, err := strconv.ParseInt(os.Getenv(born), 10, 64); err == nil {
			stopStart = time.Unix(0, ns)
		}
		task.Must(os.Unsetenv(child))
		task.Must(os.Unsetenv(born))
	}
	if op == "open" {
		open(a[3])
		return
	}
	if !task.Attach() {
		return
	}
	stopRun := role == "run" && len(a) == 3 && strings.HasPrefix(a[2], "--stop")
	var stopped bool
	var stateErr, numberErr error
	if role == "ctl" && op != "state" || role == "run" || role == "seat" {
		stopped, stateErr = proc.ReadStop()
	}
	want := task.Instance()
	if stopRun {
		// 手敲停机命令时，继承的编号可能是所在客户端的另一件事。
		want = strings.TrimPrefix(a[2], "--stop=")
		if want == "" && !stopped {
			task.ExpiredPane()
		}
	}
	// 停妥后仍要用能读到的编号查原件，不再要求找回用的完整登记。
	bind := op
	if stopped {
		bind = "state"
	}
	var bound bool
	var name string
	err := task.Try(func() { bound, name, numberErr = task.BindInstance(bind, want) })
	// 绑定成功以前，环境里的编号可能属于敲命令的那一格。
	if bound {
		task.Config.Tree = task.FixedTree
		if task.Config.Tree == "" {
			task.Config.Tree = task.OptionalSpec().Tree
		}
		if op == "state" {
			task.Config.MS.Run = task.OptionalSpec().MS.Run
			printState()
			return
		}
		err = proc.CheckOriginal()
		if err != nil && (!stopped || errors.Is(err, proc.ErrCopy)) {
			why := err.Error()
			if role == "ctl" && !errors.Is(err, proc.ErrCopy) {
				if op == "release" && proc.InspectMail(op, nil).Me == "合并" {
					op = "stop"
				}
				why += "。请先恢复原位置或任务的 host.json，再执行 " + task.Ctl(op, id, task.Home, a[3:]...)
			}
			panic(hook.Exit{Code: 4, Reason: why})
		}
		if err == nil && name != "" && name != id && !stopped {
			task.Check(fmt.Errorf("目录名是 %s，里面登记的是 %s，请改回原名", id, name))
		}
	} else if err == nil {
		return
	}
	if stopped && (err != nil || op != "stop" && op != "release") {
		msg := proc.Stopped
		if err != nil && role == "ctl" {
			if op == "release" {
				msg += "，" + err.Error() + "。请先恢复原位置或任务的 host.json，再执行 " + task.Ctl(op, id, task.Home)
			} else {
				msg += "，窗格无法核对：" + err.Error()
			}
		}
		if role == "ctl" && op != "stop" {
			panic(hook.Exit{Code: 4, Reason: msg})
		}
		fmt.Fprintln(os.Stderr, msg)
		return
	}
	task.Check(err)
	if !stopRun && op != "stop" {
		if stateErr != nil {
			task.Check(errors.New(proc.UnreadableStop(stateErr)))
		}
		if role == "ctl" && op != "release" && numberErr != nil {
			panic(hook.Exit{Code: 1, Reason: numberErr.Error() + "。请先恢复任务编号文件，再执行 " + task.Ctl(op, id, task.Home, a[3:]...)})
		}
	}
	if role == "run" && (len(a) != 3 || a[2] == "") || role == "seat" && (len(a) != 5 || a[4] == "") {
		panic(hook.Exit{Code: 1, Reason: "请用 " + task.Ctl("find", id, task.Home)})
	}
	switch role {
	case "stage":
		task.Check(stage(a[2:]))
	case "job":
		proc.Job(a[2:])
	case "run":
		var screen proc.Screen
		if !stopRun {
			spec := task.OptionalSpec()
			task.Config.MS.Rex = spec.MS.Rex
			h := host.Load()
			h.CheckBlock(task.Generation(a[2]))
			screen = runScreen(spec, h)
		}
		proc.RunWithScreen(task.Generation(a[2]), screen)
	case "wake":
		hook.RunWake(task.Generation(a[2]), func(born int64, boot string, started int64) string {
			return find(host.Load(), wakeHeld(), born, boot, started)
		})
	case "ctl":
		screen, failure := checkPanelVersion(os.Getenv(panelEnv))
		if failure != nil {
			panic(hook.Exit{Code: 4, Reason: failure.Error()})
		}
		var retryingStop bool
		if op == "find" || op == "resume" {
			var r proc.RunRecord
			_ = task.Try(func() { r = proc.Registration() })
			retryingStop = task.PendingStop() && r.Alive() && !r.StopOnly && r.StopFailed.At != 0
		}
		if op != "stop" && op != "release" && !retryingStop {
			if err := task.Try(host.CheckOpening); err != nil {
				panic(hook.Exit{Code: 4, Reason: err.Error()})
			}
		}
		if retryingStop {
			await(task.Message{Op: op}, nil)
			return
		}
		if op != "pause" && op != "stop" && op != "release" {
			host.Load()
		}
		if op == "release" {
			v, why := releaseMail("release", time.Time{})
			switch v {
			case "放", "空", "归":
				task.Config.Keep = task.OptionalSpec().Keep
				if left := proc.Released(time.Now().Add(time.Second)); left != "" {
					fmt.Fprintln(os.Stderr, left)
				}
				if why != "" {
					fmt.Fprintln(os.Stderr, why)
				}
				var s published
				path := task.Dir + "state.json"
				if task.ReadJSON(path, &s) == nil && s.State != nil && s.StopComplete && s.ReleaseWarning != "" {
					s.ReleaseWarning, s.MailProof = "", nil
					task.Save(path, s)
				}
				return
			case "等":
				panic(hook.Exit{Code: 5, Reason: why})
			default:
				panic(hook.Exit{Code: 4, Reason: why})
			}
		}
		if op == "stop" || op == "resume" {
			end := time.Now().Add(stopWait)
			task.Config.MS = task.OptionalSpec().MS
			var seen []string
			if op == "resume" {
				var st task.State
				if screen != nil {
					seen = screen.HookAsked
				} else if task.ReadJSON(task.Dir+"state.json", &st) == nil {
					seen = st.HookAsked
				}
			}
			if !stopped {
				warning := errors.Join(task.CheckInstance(false), task.Try(func() { proc.Registration() }))
				if warning != nil {
					defer fmt.Fprintln(os.Stderr, warning)
				}
				version := ""
				if op == "resume" {
					version = os.Getenv(panelEnv)
				}
				await(task.Message{Op: op, Args: seen, View: version}, nil)
			}
			if op == "resume" {
				for _, id := range seen {
					fmt.Fprintln(os.Stderr, id)
				}
				reportPending()
				return
			}
			warning, mark := host.CloseStoppedWith(stopStart, end)
			var copies string
			if lock, err := proc.Lock(task.Dir+"run.lock", end); err == nil {
				copies = removeCopies(end, nil)
				var saved published
				if task.ReadJSON(task.Dir+"state.json", &saved) == nil && saved.State != nil && saved.StopComplete {
					task.Config.Keep = task.OptionalSpec().Keep
					if left := leftovers(saved.State, saved.Warning, false); left != "" {
						fmt.Fprintln(os.Stderr, left)
					}
				}
				lock.Close()
			} else {
				copies = leftoverCopies()
			}
			var state task.State
			if task.ReadJSON(task.Dir+"state.json", &state) == nil && state.ReleaseWarning != "" {
				fmt.Fprintln(os.Stderr, mailDisplay(&state, state.ReleaseWarning))
			}
			var writeErr error
			if warning != "" {
				_, writeErr = fmt.Fprintln(os.Stderr, warning)
			}
			if copies != "" {
				fmt.Fprintln(os.Stderr, copies)
			}
			if writeErr == nil {
				mark()
			}
			return
		}
		if op == "find" {
			task.Config.MS = task.OptionalSpec().MS
			hook.Find(startBorn, startBoot)
			return
		}
		ctl(op, a[3:])
	case "judge":
		fd := os.NewFile(3, "run.lock")
		if fd == nil {
			panic("缺少裁判锁")
		}
		defer fd.Close()
		info, e := fd.Stat()
		task.Must(e)
		lock, e := task.Stat(task.Dir + "run.lock")
		task.Must(e)
		if !os.SameFile(info, lock) {
			panic("裁判锁无效")
		}
		unix.CloseOnExec(3)
		unix.CloseOnExec(5)
		parent := number(a[2])
		if os.Getppid() != parent {
			return
		}
		proc.WatchParent()
		r := proc.Registration()
		if r.PID != parent || !r.Gen.Matches(task.Generation(a[4])) || !r.JudgeGen.Matches(task.Generation(a[3])) || !r.Alive() {
			return
		}
		status := proc.Judge{Record: proc.Self(), Parent: r.Record, Gen: r.JudgeGen, RunGen: r.Gen}
		defer status.Listen()()
		defer status.Report()
		status.Enter("读取规格")
		task.LoadSpec()
		if !filepath.IsAbs(task.Config.Tree) || len(task.Config.Dev.Command) == 0 || task.Config.Segments < 1 {
			panic("规格不完整：" + task.Dir + "spec.json")
		}
		status.Enter("核对 host.json")
		status.Stops = task.PendingStops(task.Files("in"))
		if len(status.Stops) == 0 && (r.StopOnly || proc.StopComplete()) {
			return
		}
		if task.FixedTree != "" && len(status.Stops) == 0 {
			host.Load()
		}
		paceReplayStart()
		judge(parent, &status)
	default:
		task.LoadSpec()
		switch role {
		case "guard":
			proc.Guard(a[2])
		case "hook":
			task.RetryReads(stopStart.Add(task.HookWait()))
			if len(a) == 2 {
				hook.Hook("")
			} else {
				hook.Hook(a[2])
			}
		case "seat":
			host.Load().CheckBlock(task.Generation(a[4]))
			hook.Seat(a[2], number(a[3]), task.Generation(a[4]), func() *task.State { return replay(false).State })
		default:
			panic("未知命令")
		}
	}
}
func openError(err error) error {
	if msg := err.Error(); msg == proc.Stopped || msg == "任务正在停止" {
		return err
	}
	return fmt.Errorf("%v。请执行 %s", err, task.Ctl("find", task.ID, task.Home))
}

func open(path string) {
	create(path)
	var a proc.Answer
	if err := proc.Protect(func() { a = proc.WaitReady(nil) }); err != nil {
		task.Check(openError(err))
	}
	if note := readyNote(a); note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
}

// 发布任务和放开信箱都不能用先查后改代替独占改名。
func renameExclusive(from, to string) error {
	task.Point("exclusive")
	err := unix.RenamexNp(from, to, unix.RENAME_EXCL)
	if err == nil {
		return nil
	}
	switch err {
	case unix.ENOTSUP, unix.EOPNOTSUPP, unix.ENOSYS:
		return fmt.Errorf("%s 所在的盘不支持不覆盖的改名，无法将 %s 改为 %s，需要支持独占改名的盘（如 APFS）：%w", filepath.Dir(to), from, to, err)
	case unix.EINVAL:
		return fmt.Errorf("%s 改为 %s 的参数无效或盘不支持独占改名（APFS 支持独占改名）：%w", from, to, err)
	case unix.EEXIST:
		return fmt.Errorf("%s 已存在，不能把 %s 改成这个名字：%w", to, from, err)
	}
	return &os.LinkError{Op: "独占改名", Old: from, New: to, Err: err}
}

func create(path string) {
	h := host.FromEnv()
	b, e := task.ReadFile(path, 16<<20)
	task.Must(e)
	task.Must(task.DecodeInput(b, &task.Config))
	if task.Config.Team != nil {
		task.Check(errors.New("不能在开工时预设换家记录"))
	}
	if task.Config.Brief != "" && task.Config.Order != "" {
		task.Check(errors.New("规划不能指定已经批准的版本"))
	}
	task.Check(validateSpec())
	if task.Config.Keep < 0 {
		panic("keep 不能为负数")
	}
	if task.Config.Reopen < 0 {
		panic("reopen 不能为负数")
	}
	h.CheckVersion()
	if !filepath.IsAbs(task.Config.Tree) || len(task.Config.Dev.Command) == 0 || task.Config.Segments < 1 {
		panic("规格不完整")
	}
	task.Mk(filepath.Dir(filepath.Clean(task.Dir)))
	end := time.Now().Add(3 * time.Second)
	defer proc.MustLock(task.Home+"/open.lock", end).Close()
	// 只发布备齐了编号、规格和空流水的新目录。中途退出不会留下半件同名任务。
	final := task.Dir
	if err := task.CheckTaskDir(); !os.IsNotExist(err) {
		task.Check(err)
		panic("任务目录已存在：" + final)
	}
	task.Dir = task.Home + "/.opening-" + task.Token() + "/"
	task.Mk(task.Dir)
	task.Attach()
	defer proc.MustLock(task.Dir+"host.lock", end).Close()
	h.Register()
	task.BindInstance("open", "")
	task.Put(task.Dir+"spec.json", b, 0600)
	if task.Config.Order != "" {
		o, err := flow.Load(task.Home, task.ID, task.Config)
		task.Check(err)
		dir := task.Dir + "contract/" + task.Num(o.Version) + "/"
		task.Mk(dir)
		task.Put(dir+"task.md", []byte(o.Raw), 0600)
		task.Save(dir+"approved.json", o)
	}
	if err := renameExclusive(filepath.Clean(task.Dir), filepath.Clean(final)); err != nil {
		if task.Current() {
			err = errors.Join(err, os.RemoveAll(task.Dir))
		}
		task.Check(err)
	}
	task.Dir = final
	if err := proc.Protect(func() {
		task.Must(h.Open("run", 0))
		proc.RequireParent()
	}); err != nil {
		task.Check(openError(err))
	}
}
func wakeHeld() bool {
	var failure proc.Failure
	return (task.Read(task.Dir+"failure.json", &failure) && failure.Held) || proc.Registration().Held.At != 0
}

func ctl(op string, args []string) string {
	if !task.Current() {
		panic("原任务目录已不存在或已换：" + task.Dir)
	}
	var failure proc.Failure
	held := task.Read(task.Dir+"failure.json", &failure) && failure.Held
	if op == "find" {
		return find(host.Load(), held || proc.Registration().Held.At != 0, startBorn, startBoot, task.Now())
	}
	if held {
		panic(failure.String())
	}
	await(task.Message{Op: op, Args: args, View: os.Getenv(panelEnv)}, nil)
	reportPending()
	return ""
}

func reportPending() {
	// 暂停或用完额度可以已经生效，而这次取消的检查还没有收干净。
	var state task.State
	if err := task.ReadJSON(task.Dir+"state.json", &state); err == nil {
		if state.Cleanup {
			fmt.Fprintln(os.Stderr, "请求已收下，进程仍未收完："+state.Problem)
		}
		if state.Mailbox != "" {
			fmt.Fprintln(os.Stderr, "请求已收下，信箱仍不可用："+mailDisplay(&state, state.Mailbox))
		}
	} else if !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, "请求已收下，读取现状失败：", err)
	}
}

func readyNote(a proc.Answer) string {
	if a.Waiting {
		return "裁判已接管收件，" + a.Phase
	}
	if a.Phase != "" {
		return "裁判已接管收件，任务暂停：" + a.Phase
	}
	return ""
}

func find(h *host.Host, held bool, born int64, boot string, started int64) string {
	if !held && h.Mode != "none" {
		// 格子恢复时 Blocks 可能还是旧位置。只问父进程自己登记的格号。
		r := proc.Registration()
		if !r.StopOnly && r.Alive() && r.JudgeGen != "" && !h.HasBlock(r.Block) && r == proc.Registration() && r.Alive() {
			if await(task.Message{Op: "retire", Sender: proc.Self(), JudgeGen: r.JudgeGen, Born: born, Boot: boot}, nil) {
				r.WaitExit()
			}
		}
	}
	h.WakeAt(started)
	// 等答复和前后两次等就绪共用一次接手机会。
	tookOver := false
	restart := func() {
		if tookOver {
			task.Check(fmt.Errorf("接手的父进程也已退出，找回未完成"))
		}
		tookOver = true
		h.WakeAt(started)
	}
	current := host.Load()
	parentHeld := false
	if r := proc.Registration(); r.Alive() && !r.HasChild() {
		parentHeld = r.Ask().Held
	}
	retried := held || parentHeld || h.Unsettled() || current.Unsettled() || current.Notice != ""
	if retried {
		await(task.Message{Op: "find", Born: born, Boot: boot}, restart)
	}
	a := proc.WaitReady(restart)
	if !retried {
		if a.NeedsFind() {
			await(task.Message{Op: "find", Born: born, Boot: boot}, restart)
			a = proc.WaitReady(restart)
		} else {
			hook.Post(task.Message{Op: "find", NoteOnly: true, Born: born, Boot: boot})
		}
	}
	if a.Cleanup {
		task.Check(fmt.Errorf("找回未能收完进程：%s", a.Phase))
	}
	return readyNote(a)
}

const runRestored = "飞轮那一格已经恢复，不再退场"

// 找回时格子又出现了，沿用原来的父子，不等无关的退出。其他拒绝仍原样返回给用户。
func await(m task.Message, restart func()) bool {
	if m.Born == 0 && m.Boot == "" {
		m.Born, m.Boot = startBorn, startBoot
	}
	start := task.Now()
	path := hook.Post(m)
	in := task.Dir + "in/" + filepath.Base(path)
	// 离线叫醒可能要等 Rex。等待答复的十秒包括这段时间。
	delivery := hook.Delivery{Stop: m.Op == "stop"}
	var issue string
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var reply task.ControlReply
		if task.Read(path, &reply) {
			// 答复可能刚写完，裁判还没删原件。先撤原件才能取走答复。
			for _, file := range []string{in, path} {
				task.Point("remove")
				if err := task.Unlink(file); err != nil && !os.IsNotExist(err) {
					fmt.Fprintln(os.Stderr, err)
					break
				}
			}
			if reply.Waiting != "" {
				panic(hook.Exit{Code: 5, Reason: reply.Waiting})
			}
			if m.Op == "retire" && reply.Reason == runRestored {
				return false
			}
			if reply.Reason != "" {
				panic(hook.Exit{Code: 4, Reason: reply.Reason})
			}
			if m.Op == "merge" {
				var state struct {
					Delivered string
					Delivery  *task.Delivery
				}
				if task.ReadJSON(task.Dir+"state.json", &state) == nil && state.Delivered != "" {
					if d := state.Delivery; d != nil && d.Folder != "" {
						fmt.Println("已交付到文件夹", d.Folder, shortCode(state.Delivered))
						if d.Backup != "" {
							fmt.Println("原件", d.Backup)
						}
					} else {
						fmt.Println("已合并", shortCode(state.Delivered))
					}
				}
			}
			return true
		}
		if !time.Now().Before(end) {
			break
		}
		if m.Op != "stop" {
			if why := proc.StopStatus(start); why != "" {
				task.Remove(in)
				panic(hook.Exit{Code: 4, Reason: why})
			}
		} else if done, _ := proc.ReadStop(); done {
			// 还在收尾的裁判会送答复。父登记读不了也不能推翻停妥的事实。
			var r proc.RunRecord
			if task.ReadJSON(task.Dir+"run.json", &r) != nil || !r.Alive() {
				task.Remove(in)
				return true
			}
			continue
		}
		if restart != nil {
			// 找回请求可能已经投给上一任。保留原请求号，不能再给三次机会。
			if proc.Registration().NeedsRestart() {
				restart()
			}
		} else if m.Op != "retire" {
			wait, err := delivery.Check()
			issue = wait
			if wait == hook.PaneClosed {
				issue += "，请执行 " + task.Ctl("find", task.ID, task.Home)
			}
			if err != nil {
				issue = err.Error()
			}
		}
	}
	var detail strings.Builder
	if m.Op == "merge" {
		fmt.Fprintln(&detail, "等待合并答复已满 10 秒。原请求仍可能生效，请先查看面板或执行", task.Ctl("state", task.ID, task.Home))
	}
	if m.Op != "stop" {
		var s published
		if task.ReadJSON(task.Dir+"state.json", &s) == nil {
			for _, line := range strings.Split(s.Warning, "\n") {
				if strings.HasPrefix(line, "正在核对") {
					panic(hook.Exit{Code: 5, Reason: detail.String() + line})
				}
			}
		}
	}
	if m.Op == "stop" {
		var note string
		if err := proc.Protect(func() { note = proc.OrphanNotice() }); err != nil {
			issue = err.Error()
		} else if note != "" {
			issue = note
		}
	}
	if issue != "" {
		fmt.Fprintln(&detail, issue)
	}
	var run proc.RunRecord
	var j proc.Judge
	read := func(name string, v any) bool {
		err := task.ReadJSON(task.Dir+name, v)
		if err != nil && !os.IsNotExist(err) {
			fmt.Fprintln(&detail, err)
		}
		return err == nil
	}
	if read("run.json", &run) && run.Alive() {
		if read("judge.json", &j) && run.Matches(j) && j.Alive() {
			fmt.Fprintf(&detail, "尚未收到答复，裁判在%s，这一步已用 %s", j.Phase, time.Since(time.UnixMilli(j.Since)).Round(time.Millisecond))
			panic(hook.Exit{Code: 5, Reason: detail.String()})
		}
		if run.Since > 0 {
			fmt.Fprintf(&detail, "尚未收到答复，启动裁判已有 %s\n", time.Since(time.UnixMilli(run.Since)).Round(time.Millisecond))
		}
	}
	var f proc.Failure
	if read("failure.json", &f) && f.At != 0 && f.Recovered == 0 {
		fmt.Fprintln(&detail, f.String())
	}
	panic(hook.Exit{Code: 5, Reason: detail.String() + "还没收到裁判的答复"})
}
