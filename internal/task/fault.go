//go:build fwtest

package task

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// 避免竞态检测器退出前的一秒等待计入同步钩子的耗时。
const HookEnv = "GORACE=atexit_sleep_ms=0 "

// 只有测试版才有：每个落点之前，记一笔“哪个进程实例、第几步、叫什么”，到了点就强杀。
// 实例是“角色:做什么#第几个”，比如 ctl:merge#2 是第二个按合并的那个 fw ctl。

var mu sync.Mutex
var counts = map[string]int64{}
var since int64 = -1 // 走过 after 那一步以后，又走了几步。-1 是还没走到它
var inst string

// instance 是这个进程的实例名。第一次走到落点时定下来，几个进程一起来也按先后编号。
func instance() string {
	if inst != "" {
		return inst
	}
	key, a := Role, os.Args
	switch Role {
	case "ctl", "hook", "seat", "guard":
		if n := map[string]int{"ctl": 2, "hook": 3, "seat": 3, "guard": 3}[Role]; len(a) > n {
			key += ":" + a[n]
		}
	case "job":
		for _, x := range a {
			if strings.Contains(" check review verify appeal queue ", " "+x+" ") {
				key += ":" + x
				break
			}
		}
		if len(a) > 3 && a[3] == "worker" {
			key = "worker" + strings.TrimPrefix(key, "job")
		}
	}
	f, err := os.OpenFile(Home+"/instances.log", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		inst = key + "#?"
		return inst
	}
	defer f.Close()
	unix.Flock(int(f.Fd()), unix.LOCK_EX)
	b, _ := os.ReadFile(Home + "/instances.log")
	n := 1
	for _, line := range strings.Split(string(b), "\n") {
		if k, _, _ := strings.Cut(line, " "); k == key {
			n++
		}
	}
	fmt.Fprintln(f, key, os.Getpid())
	inst = fmt.Sprintf("%s#%d", key, n)
	return inst
}

func born(pid int) int64 {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k.Proc.P_pid != int32(pid) {
		return 0
	}
	return k.Proc.P_starttime.Nano()
}

// place 是这个落点的位置：动作叫什么、在代码里是从哪几行走到这里的，裁判的再加上最近记下的是哪一种事。
// 光看“第几步”说不清杀的是什么：裁判每遍多看一眼少看一眼，同一个序号上就是另一个动作。
//
// 客户端活过三秒时裁判会记一笔 healthy，落在哪两步之间全看快慢。记它的那几步另做记号，不算路过了什么；
// “最近记下的是哪一种事”也跳过它。
func place(name string) string {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)]) // 跳过 Callers、place、Point
	at, healthy := []string{name}, false
	for {
		f, more := frames.Next()
		if f.Function == "main.main" || strings.HasPrefix(f.Function, "runtime.") || !more {
			break
		}
		at = append(at, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
		healthy = healthy || strings.Contains(source(f.File, f.Line), `j.record("healthy"`)
	}
	if healthy {
		return strings.Join(append(at, "healthy"), "<")
	}
	if Role == "judge" {
		at = append(at, lastEvent())
	}
	return strings.Join(at, "<")
}

func lastEvent() string {
	f, err := os.Open(Dir + "events.jsonl")
	if err != nil {
		return ""
	}
	defer f.Close()
	size, _ := f.Seek(0, 2)
	b := make([]byte, min(size, 1<<16))
	f.ReadAt(b, size-int64(len(b)))
	lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var e struct{ Kind string }
		if json.Unmarshal(lines[i], &e); e.Kind != "healthy" {
			return e.Kind
		}
	}
	return ""
}

var sources = map[string][]string{}

// source 是源文件里的那一行。测试版只在编出它的这台机器上跑，源文件就在旁边。
func source(file string, line int) string {
	if sources[file] == nil {
		b, _ := os.ReadFile(file)
		sources[file] = strings.Split(string(b), "\n")
	}
	if line < 1 || line > len(sources[file]) {
		return ""
	}
	return sources[file][line-1]
}

// Polling 是裁判每一轮都要看一眼的动作：等的时候看多少遍，每次都不一样。记 healthy 的那几步也是，早晚不定。
func Polling(name, at string) bool {
	return name == "git" || name == "rex-ls" || name == "rex-block" || strings.HasSuffix(at, "<healthy")
}

// aim 是按位置瞄准的一次强杀：第 Times 次走过路标 Anchor 以后，第 N 次走到 Place。路标空着，从头数起。
// 走过路标以后先碰上了别的、不是“看一眼”的动作，说明这一遍走的不是那一段，不杀。
type aim struct {
	Anchor, Place string
	Times, N      int64
	Loose         bool // 不管前面是哪个路标，数这个位置自己的第几次
}

var passed, steps int64 // 走过路标几次；在路标后面这一段里到过 Place 几次
var inside, over bool   // 正在路标后面这一段里；这一段已经过去了

func (a aim) hit(name, at string) bool {
	if a.Loose {
		if at == a.Place {
			steps++
		}
		return at == a.Place && steps == a.N
	}
	if over {
		return false
	}
	if a.Anchor == "" {
		inside = true
	}
	if inside && at == a.Place {
		steps++
		return steps == a.N
	}
	if Polling(name, at) {
		return false
	}
	if inside {
		over = true
		return false
	}
	if at == a.Anchor {
		passed++
		inside = passed == a.Times
	}
	return false
}

func Point(name string) {
	mu.Lock()
	defer mu.Unlock()
	_, logging := os.Stat(Home + "/writes.log")
	var k struct {
		Role, Inst, Name, Who, Do, After string
		N                                int64
		Aim                              *aim
	}
	armed := Read(Home+"/kill.json", &k)
	if logging != nil && !armed {
		return
	}
	me, at := instance(), place(name)
	if f, e := os.OpenFile(Home+"/writes.log", os.O_WRONLY|os.O_APPEND, 0); e == nil {
		fmt.Fprintln(f, Role, me, os.Getpid(), name, at)
		f.Close()
	}
	hit := k.Role == Role && k.Inst == "" || k.Inst != "" && k.Inst == me
	if k.Aim != nil {
		if !hit || !k.Aim.hit(name, at) {
			return
		}
		k.Name, k.N, k.After = "", 1, ""
		counts[""] = 0
	}
	counts[""]++
	counts[name]++
	if k.After != "" && hit { // 不从头数，从 after 那一步之后数：前面走多少步每遍会浮动，后面这一段是定的
		if since < 0 {
			if name == k.After {
				since = 0
			}
			return
		}
		if since++; since != k.N {
			return
		}
		counts[k.Name] = k.N
	}
	if !armed || !hit || (k.Name != "" && k.Name != name) || k.N != counts[k.Name] {
		return
	}
	if k.Do == "panic" { // 不是强杀，是崩一次：看它的报错有没有留下来
		if f, e := os.OpenFile(Home+"/killed", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); e == nil {
			f.Close()
			panic("panic: 故意崩一次 " + me)
		}
		return
	}
	target := os.Getpid()
	if k.Who == "parent" { // 杀的是起它的那个，它自己接着走
		target = os.Getppid()
	}
	// 先写下杀的是谁（号和出生时间），由测试在外面确认它真的死了。只杀一次
	// 先在一边写好，再一下子挂上名字：写到一半自己也可能被别人杀掉，那就当没杀到，不留一张空的
	was := born(target)
	b, _ := json.Marshal(map[string]any{"pid": target, "born": was, "inst": me, "name": name, "place": at})
	draft := fmt.Sprintf("%s/killed.%d", Home, os.Getpid())
	if os.WriteFile(draft, b, 0600) == nil && os.Link(draft, Home+"/killed") == nil {
		os.Remove(draft)
		syscall.Kill(target, syscall.SIGKILL)
		for target != os.Getpid() && born(target) == was { // 杀的是上级：等它真的死了再往下走，不然它还能抢着做完下一步
			time.Sleep(time.Millisecond)
		}
		if target == os.Getpid() {
			// 给自己发了强杀，系统不是当场收走：别的线程还能往下跑一小步，比如真的放行了检查。原地睡着等它。
			// 不能用 select{}：所有协程都停住，Go 会自己报“死锁”退出，那就不是被杀死的了
			for {
				time.Sleep(time.Hour)
			}
		}
	}
}
