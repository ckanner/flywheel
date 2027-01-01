//go:build fwtest

package task

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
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
	// 编号错了（两个实例叫同一个号），后面按实例排的落点就全乱了：每一步出错都记下来，由测试报
	inst = key + "#?"
	f, err := os.OpenFile(Home+"/instances.log", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		faultError("打开实例表", err)
		return inst
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		faultError("锁实例表", err)
		return inst
	}
	b, err := os.ReadFile(Home + "/instances.log")
	if err != nil {
		faultError("读实例表", err)
		return inst
	}
	n := 1
	for _, line := range strings.Split(string(b), "\n") {
		if k, _, _ := strings.Cut(line, " "); k == key {
			n++
		}
	}
	if _, err := fmt.Fprintln(f, key, os.Getpid()); err != nil {
		faultError("写实例表", err)
		return inst
	}
	inst = fmt.Sprintf("%s#%d", key, n)
	return inst
}

// faultError 记下落点记录自己出的错。记录少一行、半行，计划就悄悄变小，后面的数照样对得平；所以一样都不放过。
func faultError(what string, err error) {
	if f, e := os.OpenFile(Home+"/fault-errors", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600); e == nil {
		fmt.Fprintln(f, os.Getpid(), Role, what, err)
		f.Close()
	}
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
		// 只读枚举与写树共用 Git 入口，按发出枚举的调用标记，不把新增的写入归为轮询。
		if name == "git" && filepath.Base(f.File) == "tree.go" && strings.Contains(source(f.File, f.Line), `"ls-files"`) {
			at = append(at, "ls-files")
		}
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

// Polling 是只看不写、看几遍每次都不一样的动作：列工作树里的文件（ls-files）、列会话、列格子（rex.go:102）。
// 记 healthy 的那几步也是，早晚不定。问“在不在”和答话（probe.go）也是：有人来问才有，次数跟着问的人变。写索引、写树、取一份副本、关格都会改东西，不算“看一眼”。
func Polling(name, at string) bool {
	switch name {
	case "git":
		return strings.Contains(at, "<ls-files<")
	case "rex-ls":
		return true
	case "rex-block":
		return strings.HasPrefix(at, "rex-block<rex.go:90<rex.go:105<")
	}
	return strings.HasSuffix(at, "<healthy") || strings.Contains(at, "<probe.go:")
}

// aim 是按位置瞄准的一次强杀：第 Times 次走过路标 Anchor 以后，第 N 次走到 Place。路标空着，从头数起。
// 走过路标以后先碰上了别的、不是“看一眼”的动作，说明这一遍走的不是那一段，不杀。
type aim struct {
	Anchor, Place string
	Times, N      int64
	Loose         bool   // 不管前面是哪个路标，数这个位置自己的第几次
	Since, Until  string // 裁判最近记下过这种事以后才开始数；记下过以后就不再数。空的不管。同一处代码每一轮都可能碰巧走到，不分开数，杀在哪一轮全凭运气
	Stack         bool   // 和 Loose 一起用：只比动作和代码里的那几行，不比裁判最近记下的是哪种事（它每遍先后会差一点）
}

// Code 是位置里动作和代码行的那一段：裁判的位置最后还挂着最近记下的是哪种事，去掉它。
func Code(at string) string {
	if !strings.Contains(at, "<") {
		return at
	}
	return at[:strings.LastIndex(at, "<")]
}

var passed, steps int64 // 走过路标几次；在路标后面这一段里到过 Place 几次
var inside, over bool   // 正在路标后面这一段里；这一段已经过去了
var begun, ended bool   // 记下过 Since 说的那种事了；记下过 Until 说的那种事了

func (a aim) hit(name, at string) bool {
	begun = begun || a.Since == "" || strings.HasSuffix(at, "<"+a.Since)
	ended = ended || a.Until != "" && strings.HasSuffix(at, "<"+a.Until)
	if !begun || ended {
		return false
	}
	if a.Loose {
		same := at == a.Place
		if a.Stack && Role == "judge" {
			same = Code(at) == Code(a.Place)
		}
		if same {
			steps++
		}
		return same && steps == a.N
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

var logged int // 开着记录时，这个进程记到第几步

// Only on selected replays, let the judge run before another process
// posts its first probe or session notification. No wait in the judge:
// it needs to be free to append events while the sender is descheduled.
func paceFirstPost(me, name, at string) {
	if name != "write" {
		return
	}
	var marker string
	switch {
	case me == "ctl:open#1" && strings.Contains(at, "<probe.go:"):
		marker = "late-probe"
	case me == "hook:session#1":
		marker = "late-session"
	default:
		return
	}
	if _, err := os.Stat(Home + "/" + marker); err != nil {
		return
	}
	for end := time.Now().Add(950 * time.Millisecond); time.Now().Before(end) && !Orphaned(); {
		if _, err := os.Stat(Home + "/killed"); !os.IsNotExist(err) {
			return
		}
		if marker == "late-probe" && lastEvent() != "" {
			return
		}
		time.Sleep(3 * time.Millisecond)
	}
}

func Point(name string) {
	mu.Lock()
	defer mu.Unlock()
	_, logging := os.Stat(Home + "/writes.log")
	if logging != nil && !os.IsNotExist(logging) {
		faultError("看落点记录在不在", logging)
	}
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
	paceFirstPost(me, name, at)
	if logging == nil { // 开着记录，就一行都不许丢：一次写完整的一行，写不成就记下来。每行带着是第几步，少了一行对得出来
		logged++
		if f, e := os.OpenFile(Home+"/writes.log", os.O_WRONLY|os.O_APPEND, 0); e != nil {
			faultError("打开落点记录", e)
		} else {
			if _, e := fmt.Fprintf(f, "%s %s %d/%d %s %s\n", Role, me, os.Getpid(), logged, name, at); e != nil {
				faultError("写落点记录", e)
			}
			if e := f.Close(); e != nil {
				faultError("关落点记录", e)
			}
		}
		// 走到第几步另记一笔，记在那一行后面：光看那一份，末尾几行没了、整个进程的都没了，看不出来
		if f, e := os.OpenFile(Home+"/steps.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600); e != nil {
			faultError("打开步数", e)
		} else {
			if _, e := fmt.Fprintf(f, "%s %d\n", me, logged); e != nil {
				faultError("写步数", e)
			}
			if e := f.Close(); e != nil {
				faultError("关步数", e)
			}
		}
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
	if k.Do == "stop" { // 不杀，停在这一步：测试在外面摆好现场，再叫它接着走（SIGCONT）。只停一次
		b, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "born": born(os.Getpid()), "inst": me, "name": name, "place": at})
		draft := fmt.Sprintf("%s/stopped.%d", Home, os.Getpid())
		if os.WriteFile(draft, b, 0600) == nil && os.Link(draft, Home+"/stopped") == nil {
			os.Remove(draft)
			syscall.Kill(os.Getpid(), syscall.SIGSTOP)
		}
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

// blind 是一条“系统这一眼读不了”：谁（Role，空的不管是谁）、读哪个文件（File，正则）、从哪段程序里走到这里（In，正则，对着函数名，
// 从外往里用空格连着），放过前几眼（Skip），读不了几眼（Times，0 是一直读不了；负的不是读不了，是这几眼每一眼都
// 停住，停到规则换了，或者停够 Wait 毫秒）。
type blind struct {
	Role, File, In string
	Skip, Times    int
	Wait           int
}

// Reading 由测试版在每次打开、列目录、看一眼文件之前叫一次（见 internal/e2e/review5_unread_test.go）。
// 几眼是所有进程一起数的，数在 Home/unreadable.log 里：测试靠它知道哪一眼读不了、隔了多久、是谁。
func Reading(path string) error {
	b, err := os.ReadFile(Home + "/unreadable.json")
	if err != nil {
		return nil
	}
	var rules []blind
	if json.Unmarshal(b, &rules) != nil {
		return nil
	}
	for i, r := range rules {
		if r.Role != "" && r.Role != Role || !regexp.MustCompile(r.File).MatchString(path) || r.In != "" && !regexp.MustCompile(r.In).MatchString(callers()) {
			continue
		}
		if bad := r.look(i, path); bad && r.Times < 0 {
			if r.Wait == 0 {
				r.Wait = 120000
			}
			for end := time.Now().Add(time.Duration(r.Wait) * time.Millisecond); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				if now, _ := os.ReadFile(Home + "/unreadable.json"); !bytes.Equal(now, b) {
					break
				}
			}
		} else if bad {
			return &os.PathError{Op: "open", Path: path, Err: syscall.EIO}
		}
	}
	return nil
}

// look 把这一眼记下，答它读不读得了。记的时候锁着，停着等的时候不能还锁着。
func (r blind) look(i int, path string) (bad bool) {
	f, err := os.OpenFile(Home+"/unreadable.log", os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		faultError("打开读不了的记录", err)
		return false
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		faultError("锁读不了的记录", err)
		return false
	}
	old, _ := os.ReadFile(Home + "/unreadable.log")
	n := 0
	for _, line := range strings.Split(string(old), "\n") {
		if strings.HasPrefix(line, fmt.Sprintf("%d ", i)) {
			n++
		}
	}
	bad = n >= r.Skip && (r.Times == 0 || n < r.Skip+max(r.Times, -r.Times))
	fmt.Fprintf(f, "%d %t %d %s %d %s\n", i, bad && r.Times >= 0, os.Getpid(), Role, time.Now().UnixMilli(), path)
	return bad
}

// callers 是走到这里的函数名，从外往里。
func callers() string {
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)])
	var names []string
	for {
		f, more := frames.Next()
		names = append(names, f.Function[strings.LastIndex(f.Function, "/")+1:])
		if !more {
			break
		}
	}
	slices.Reverse(names)
	return strings.Join(names, " ")
}

// Writing 是写的那一侧：step 是写到哪一步，规则认“/写/<步>/<路径>”。
func Writing(step, path string) error {
	if Reading("/写/"+step+path) != nil {
		return &os.PathError{Op: "write", Path: path, Err: syscall.ENOSPC}
	}
	return nil
}

// A waiting hook notices its leader's exit on a 50ms poll. During an
// interruption trace, allow it to release its registration naturally before
// the guard sweeps the group. The real sweep and group checks still run.
func WaitForHookExit(role string) {
	if role != "dev" {
		return
	}
	if _, e := os.Stat(Home + "/pace-interruptions"); e != nil {
		return
	}
	for end := time.Now().Add(160 * time.Millisecond); time.Now().Before(end) && !Orphaned(); {
		if _, e := os.Stat(Home + "/killed"); !os.IsNotExist(e) {
			return
		}
		entries, e := os.ReadDir(Dir + "wait")
		if e != nil || len(entries) == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
