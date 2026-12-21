package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

func number(s string) int { n, _ := strconv.Atoi(s); return n }
func main() {
	defer func() {
		if e := recover(); e != nil {
			msg := fmt.Sprint(e)
			if _, expected := e.(task.Unclear); !expected && len(os.Args) > 1 && os.Args[1] != "ctl" && !strings.HasPrefix(msg, "panic: ") {
				msg = "panic: " + msg
			}
			fmt.Fprintln(os.Stderr, msg)
			os.Exit(1)
		}
	}()
	a := os.Args[1:]
	if len(a) < 2 {
		panic("用法 fw run|ctl|seat|hook|job …")
	}
	role, id := a[0], a[1]
	if role == "ctl" {
		id = a[2]
	} else if role == "hook" {
		id = os.Getenv("FW_TASK")
	}
	task.Init(role, id)
	if (role == "run" || role == "ctl") && os.Getenv("FW_HOST") != "none" && os.Getenv("REX_SERVER") == "" {
		panic("请设置 REX_SERVER")
	}
	if role == "run" || (role == "ctl" && (a[1] == "stop" || a[1] == "state" || a[1] == "resume")) {
		var saved host.Host
		path := task.Dir + "host.json"
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && task.ReadJSON(path, &saved) == nil && saved.Home != "" && !saved.Matches() {
			panic("任务服务不匹配")
		}
	}
	if role == "job" {
		proc.Job(a[2:])
		return
	}
	if role == "ctl" && a[1] == "open" {
		open(a[3])
		return
	}
	switch role {
	case "run":
		proc.Run()
	case "ctl":
		if a[1] != "state" && a[1] != "stop" && a[1] != "resume" {
			task.Must(task.ReadJSON(task.Dir+"spec.json", &task.Config))
		}
		ctl(a[1], a[3:])
	case "judge":
		fd := os.NewFile(3, "run.lock")
		if fd == nil {
			panic("缺少裁判锁")
		}
		defer fd.Close()
		info, e := fd.Stat()
		task.Must(e)
		lock, e := os.Stat(task.Dir + "run.lock")
		task.Must(e)
		if !os.SameFile(info, lock) || unix.Flock(3, unix.LOCK_EX|unix.LOCK_NB) != nil {
			panic("裁判锁无效")
		}
		unix.CloseOnExec(3)
		parent := number(a[2])
		if os.Getppid() != parent {
			return
		}
		status := proc.Judge{Record: proc.Self(), Parent: proc.Lookup(parent), Attempt: a[3], Phase: "读取规格"}
		defer status.Report()
		task.Must(task.ReadJSON(task.Dir+"spec.json", &task.Config))
		if !filepath.IsAbs(task.Config.Tree) || len(task.Config.Dev.Command) == 0 || task.Config.Segments < 1 {
			panic("规格不完整：" + task.Dir + "spec.json")
		}
		status.Phase = "核对 host.json"
		host.Load(false)
		judge(parent, &status)
	default:
		task.Must(task.ReadJSON(task.Dir+"spec.json", &task.Config))
		switch role {
		case "guard":
			proc.Guard(a[2])
		case "hook":
			hook.Hook(a[2])
		case "seat":
			hook.Seat(a[2], number(a[3]), func() *task.State { return replay(false).State })
		default:
			panic("未知命令")
		}
	}
}
func open(path string) {
	b, e := task.ReadFile(path, 16<<20)
	task.Must(e)
	if json.Unmarshal(b, &task.Config) != nil || !filepath.IsAbs(task.Config.Tree) || len(task.Config.Dev.Command) == 0 || task.Config.Segments < 1 {
		panic("规格不完整")
	}
	task.Mk(filepath.Dir(filepath.Clean(task.Dir)))
	end := time.Now().Add(3 * time.Second)
	defer proc.MustLock(task.Home+"/open.lock", end).Close()
	if _, e = os.Lstat(task.Dir + "spec.json"); e == nil {
		panic("任务已经存在")
	} else if !os.IsNotExist(e) {
		task.Check(e)
	}
	task.Mk(task.Dir)
	defer proc.MustLock(task.Dir+"host.lock", end).Close()
	h := host.Load(true)
	task.Put(task.Dir+"spec.json", b, 0600)
	task.Must(h.Open("run", 0))
}
func ctl(op string, args []string) {
	if _, err := os.Stat(task.Dir); err != nil {
		panic(err)
	}
	if op == "state" {
		printState()
		return
	}
	if op == "stop" || op == "resume" {
		var run proc.Record
		if run.Read(task.Dir+"run.json") && run.Alive() {
			await(hook.Post(task.Message{Op: op}))
			return
		}
		// 离线叫醒也用任务的 Rex 期限，但规格损坏不能挡住故障恢复。
		path := task.Dir + "spec.json"
		var spec task.Spec
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && task.ReadJSON(path, &spec) == nil {
			task.Config.MS.Rex = spec.MS.Rex
		}
	}
	h := host.Load(false)
	var failure proc.Failure
	if op != "stop" && op != "resume" && task.Read(task.Dir+"failure.json", &failure) && failure.Held {
		if op == "find" {
			if !h.Wake(true) {
				panic("找回时父进程没有报到：" + failure.String())
			}
			await(hook.Post(task.Message{Op: "find"}))
			if !liveJudge() {
				panic("找回后裁判已退出")
			}
			return
		}
		panic(failure.String() + "，请修复后继续")
	}
	if op == "find" {
		// 交接时 host.json 还可能指向旧格。只认持锁进程自己报的格号。
		var retiring proc.Record
		for end := task.Now() + 3000; h.Mode != "none" && proc.Running(); time.Sleep(20 * time.Millisecond) {
			if task.Now() > end {
				panic("旧裁判未退出")
			}
			var run proc.Record
			if !run.Read(task.Dir+"run.json") || !run.Alive() || run == retiring {
				continue
			}
			if host.Load(false).HasBlock(run.Block) {
				return
			}
			await(hook.Post(task.Message{Op: "retire"}))
			retiring = run
		}
		h.Wake(true)
		return
	}
	await(hook.Post(task.Message{Op: op, Args: args}))
}
func await(path string) {
	for end := task.Now() + 10000; task.Now() < end; time.Sleep(20 * time.Millisecond) {
		var why string
		if task.Read(path, &why) {
			if why != "" {
				fmt.Fprintln(os.Stderr, why)
				os.Exit(4)
			}
			return
		}
		hook.Wake()
	}
	var f proc.Failure
	if task.Read(task.Dir+"failure.json", &f) && f.Recovered == 0 {
		panic("没有收到答复：" + f.String())
	}
	fmt.Fprintln(os.Stderr, "还没收到裁判的答复")
	os.Exit(5)
}
