//go:build fwtest

package task

import (
	"encoding/json"
	"fmt"
	"os"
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

func Point(name string) {
	mu.Lock()
	defer mu.Unlock()
	_, logging := os.Stat(Home + "/writes.log")
	var k struct {
		Role, Inst, Name, Who, Do, After string
		N                                int64
	}
	armed := Read(Home+"/kill.json", &k)
	if logging != nil && !armed {
		return
	}
	me := instance()
	counts[""]++
	counts[name]++
	if f, e := os.OpenFile(Home+"/writes.log", os.O_WRONLY|os.O_APPEND, 0); e == nil {
		fmt.Fprintln(f, Role, me, os.Getpid(), name)
		f.Close()
	}
	hit := k.Role == Role && k.Inst == "" || k.Inst != "" && k.Inst == me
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
	b, _ := json.Marshal(map[string]any{"pid": target, "born": was, "inst": me, "name": name})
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
