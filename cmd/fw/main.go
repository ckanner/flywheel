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
		status := proc.Judge{Record: proc.Self(), Parent: proc.Lookup(parent), Attempt: a[3]}
		defer status.Report()
		status.Enter("读取规格")
		task.Must(task.ReadJSON(task.Dir+"spec.json", &task.Config))
		if !filepath.IsAbs(task.Config.Tree) || len(task.Config.Dev.Command) == 0 || task.Config.Segments < 1 {
			panic("规格不完整：" + task.Dir + "spec.json")
		}
		status.Enter("核对 host.json")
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
		err := run.Load(task.Dir + "run.json")
		if err != nil && !os.IsNotExist(err) {
			fmt.Fprintln(os.Stderr, err)
		}
		if err != nil || !run.Alive() {
			task.Config.MS.Rex = task.OptionalSpec().MS.Rex
		}
		await(hook.Post(task.Message{Op: op}))
		return
	}
	h := host.Load(false)
	var failure proc.Failure
	if task.Read(task.Dir+"failure.json", &failure) && failure.Held {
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
		panic(failure.String() + "，修复后执行 fw ctl find " + task.ID)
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
			current := host.Load(false)
			if current.HasBlock(run.Block) {
				if len(current.Pending) > 0 {
					await(hook.Post(task.Message{Op: "find"}))
				}
				return
			}
			await(hook.Post(task.Message{Op: "retire"}))
			retiring = run
		}
		if h.Wake(true) && len(h.Pending) > 0 {
			// 回执在外面修好后，还要让重放出来的裁判撤销这一次暂停。
			await(hook.Post(task.Message{Op: "find"}))
		}
		return
	}
	await(hook.Post(task.Message{Op: op, Args: args}))
}
func await(path string) {
	// 离线叫醒可能要等 Rex。等待答复的十秒包括这段时间。
	var waking chan error
	var issue error
	var next int64
	for end := task.Now() + 10000; task.Now() < end; time.Sleep(20 * time.Millisecond) {
		var why string
		if task.Read(path, &why) {
			if why != "" {
				fmt.Fprintln(os.Stderr, why)
				os.Exit(4)
			}
			return
		}
		if waking == nil && task.Now() >= next && !proc.Running() {
			waking = make(chan error, 1)
			go func(done chan error) {
				defer func() {
					if e := recover(); e != nil {
						done <- fmt.Errorf("叫醒失败：%v", e)
					}
				}()
				hook.Wake()
				done <- nil
			}(waking)
		}
		select {
		case issue = <-waking:
			waking, next = nil, task.Now()+1000
		default:
		}
	}
	if issue != nil {
		fmt.Fprintln(os.Stderr, issue)
	}
	var run proc.RunRecord
	var j proc.Judge
	if task.ReadJSON(task.Dir+"run.json", &run) == nil && run.Alive() {
		if task.ReadJSON(task.Dir+"judge.json", &j) == nil && j.Attempt == run.Attempt && j.Alive() {
			fmt.Fprintf(os.Stderr, "尚未收到答复，裁判在%s，已等待 %s\n", j.Phase, time.Since(time.UnixMilli(j.Since)).Round(time.Millisecond))
			os.Exit(5)
		}
		if run.Since > 0 {
			fmt.Fprintf(os.Stderr, "尚未收到答复，启动裁判已有 %s\n", time.Since(time.UnixMilli(run.Since)).Round(time.Millisecond))
		}
	}
	var f proc.Failure
	if task.Read(task.Dir+"failure.json", &f) && f.Recovered == 0 {
		panic("没有收到答复：" + f.String())
	}
	fmt.Fprintln(os.Stderr, "还没收到裁判的答复")
	os.Exit(5)
}
