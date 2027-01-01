// Package leftover 是测试收场的核对：这一次跑测试起过的进程，收场时一个都不许剩。只给测试用。
//
// 认人，不认名字。Run 给这一次开一个独一的根目录，把 TMPDIR 指过去：测试的临时目录、FW_HOME、场地、编出来的程序
// 都在它下面，起的子进程环境里就带着它的名字。收场时，同一个用户的进程里环境带着这个名字的、程序（或者 sh 跑的脚本）就在它下面的，
// 是这一次留下的：报出来、按进程号加出生时间收掉，这一次算失败。只是命令行里提到它的，可能是你开着看流水的窗口：
// 也报、也算失败，但是不动它。没有确认归属的进程不打印参数。
//
// 崩了、超时了走不到收场。根目录里的 owner 记着是谁开的（进程号、出生时间）；下一次起来先看一遍，
// 开的人已经不在了，它留下的进程照样报出来、收掉，目录删掉，这一次也算失败。开的人还在（另一半正在跑）的不碰。
//
// macOS 不让看系统自带程序（/bin、/usr/bin 下面的）的环境，光靠名字认不出它们。所以边跑边记：每 50 毫秒看一眼，自己的后代、
// 自己人当组长的那一组里的，连同出生时间记进根目录的 procs；收场时还在的，不管环境看不看得见，都是留下的。
//
// 还认不出的一种：系统自带的程序，在两眼之间生出来、父亲就没了，又自己另立了一组。父进程是 1、生在这一次里、环境读不出的，
// 收场时单独列一行“认不准”，不动、也不算失败：机器上别人也会起这样的。
package leftover

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// prefix 要短：场地在根目录下面，场地里还要放 Rex 的套接字，整条路径有长度上限（见 e2e 的 startRex）。
const prefix = "fwt"

// roots 记着现在套在哪几次跑里面，外面的在前。测试里又起一次 go test（故意改坏那一组）时，里面那一次的根目录
// 不放在外面那一次的下面（路径会太长），外面的靠这个变量认出里面留下的。
const roots = "LEFTOVER_ROOTS"

// flat 是真正的临时目录：现在的 TMPDIR 要是外面那一次的根目录，就取它的上一层。
func flat(dir string) string {
	if _, err := strconv.ParseUint(strings.TrimPrefix(filepath.Base(dir), prefix), 10, 32); err != nil || !strings.HasPrefix(filepath.Base(dir), prefix) {
		return dir
	}
	if _, err := os.Stat(filepath.Join(dir, "owner")); err != nil {
		return dir
	}
	return filepath.Dir(filepath.Clean(dir))
}

// Proc 是认出来的一个进程。
type Proc struct {
	Pid     int
	Born    int64
	Args    string
	Mention bool // 只是命令行里提到，认不准是不是这一次起的：不收
}

func (p Proc) String() string {
	if p.Mention {
		return fmt.Sprintf("%d（出生 %d；只是命令行里提到，没动它）", p.Pid, p.Born)
	}
	return fmt.Sprintf("%d（出生 %d）%s", p.Pid, p.Born, p.Args)
}

// asFw：单元测试里 task.Self 就是测试程序自己，被当成 fw 起来时走到这里。只认一个入口，别的一样也不做、退 0，
// 免得把整包测试又跑一遍。认的是“放行”：fw query <编号> <命令> <参数…>，管道在 3 号上，读到一个字节就原地换成那条命令，断了就退。
func asFw() {
	if len(os.Args) < 2 || strings.HasPrefix(os.Args[1], "-test.") {
		return
	}
	if len(os.Args) < 4 || os.Args[1] != "query" {
		os.Exit(0)
	}
	gate := os.NewFile(3, "放行")
	if n, _ := gate.Read(make([]byte, 1)); n != 1 {
		os.Exit(1)
	}
	gate.Close()
	path, err := exec.LookPath(os.Args[3])
	if err == nil {
		err = unix.Exec(path, os.Args[3:], os.Environ())
	}
	fmt.Fprintln(os.Stderr, os.Args[3], err)
	os.Exit(127)
}

// Run 在测试包的 TestMain 里包住真正跑测试的那一段（通常是 m.Run），返回退出码。
func Run(body func() int) int {
	asFw()
	if err := dropServer(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL", err)
		return 1
	}
	base := flat(os.TempDir())
	code := 0
	if n := Sweep(base, os.Stderr); n > 0 {
		code = 1
	}
	root, err := newRoot(base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL 收场核对：开不了这一次的根目录：", err)
		return 1
	}
	for k, v := range map[string]string{"TMPDIR": root, roots: filepath.Join(os.Getenv(roots), filepath.Base(root))} {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintln(os.Stderr, "FAIL 收场核对：", err)
			return 1
		}
	}
	w := watch(root)
	if c := body(); c != 0 {
		code = c
	}
	// 刚收到信号的还在退：等一会儿，还在的才算
	left := w.left()
	for end := time.Now().Add(5 * time.Second); len(left) > 0 && time.Now().Before(end); left = w.left() {
		time.Sleep(50 * time.Millisecond)
	}
	for _, p := range w.stop() {
		fmt.Fprintf(os.Stderr, "收场核对：认不准是不是这一次起的，没动它：%d（出生 %d）\n", p.pid, p.born)
	}
	if len(left) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL 收场核对：这一次跑完还留着 %d 个进程：\n", len(left))
		for _, p := range left {
			fmt.Fprintln(os.Stderr, "  ", p)
		}
		Kill(left)
		code = 1
	}
	if err := os.RemoveAll(root); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL 收场核对：删不掉这一次的根目录：", err)
		code = 1
	}
	if n := Sweep(base, os.Stderr); n > 0 { // 里面又起的那几次有崩掉的
		code = 1
	}
	return code
}

// 同时启动的另一场测试会扫到新目录。先写完登记，再一次公布，最后才能启动子进程。
func newRoot(base string) (string, error) {
	pid := os.Getpid()
	born := Born(pid)
	if born <= 0 {
		return "", fmt.Errorf("读不到进程 %d 的出生时间", pid)
	}
	root, err := os.MkdirTemp(base, prefix)
	if err != nil {
		return "", err
	}
	tmp := filepath.Join(root, "owner.tmp")
	if err = os.WriteFile(tmp, fmt.Appendf(nil, "%d %d", pid, born), 0o600); err == nil {
		err = os.Rename(tmp, filepath.Join(root, "owner"))
	}
	if err != nil {
		os.RemoveAll(root)
		return "", err
	}
	return root, nil
}

// 旧版直接写 owner。空文件、半行、查不到进程，都不能单独证明开场的人已经退出。
func deadOwner(root string) (int, bool) {
	path := filepath.Join(root, "owner")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64 {
		return 0, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var pid int32
	var born int64
	if _, err := fmt.Sscan(string(b), &pid, &born); err != nil || pid <= 1 || born <= 0 || string(b) != fmt.Sprintf("%d %d", pid, born) {
		return 0, false
	}
	now := Born(int(pid))
	if now == 0 {
		// 查询失败和进程已退出都返回零。零号信号只查是否存在。
		return int(pid), unix.Kill(int(pid), 0) == unix.ESRCH
	}
	// 如果现在的进程在写登记时就活着，较短的时间戳也可能只是没写完。
	return int(pid), now > born && now > info.ModTime().UnixNano()
}

// Sweep 看 base 下以前开的根目录：开的人已经不在了，它留下的进程报出来、收掉，目录删掉。返回收掉了几个进程。
func Sweep(base string, out *os.File) int {
	entries, _ := os.ReadDir(base)
	n := 0
	for _, e := range entries {
		name := e.Name()
		if _, err := strconv.ParseUint(strings.TrimPrefix(name, prefix), 10, 32); !e.IsDir() || !strings.HasPrefix(name, prefix) || err != nil {
			continue // 不是 Run 开的
		}
		pid, gone := deadOwner(filepath.Join(base, name))
		if !gone {
			continue
		}
		left := merge(Find(name), booked(filepath.Join(base, name)))
		if len(left) > 0 {
			fmt.Fprintf(out, "FAIL 收场核对：以前有一次（进程 %d）没走到收场，留下 %d 个进程：\n", pid, len(left))
			for _, p := range left {
				fmt.Fprintln(out, "  ", p)
			}
			Kill(left)
			n += len(left)
		}
		os.RemoveAll(filepath.Join(base, name))
	}
	return n
}

type id struct {
	pid  int
	born int64
}

// watcher 边跑边记这一次起过的进程。
type watcher struct {
	root  string
	since int64
	mu    sync.Mutex
	seen  map[id]bool
	led   map[int]int64 // 自己人当过组长、还没空过的组
	book  *os.File
	done  chan struct{}
}

func watch(root string) *watcher {
	w := &watcher{root: root, since: time.Now().UnixNano(), seen: map[id]bool{}, led: map[int]int64{}, done: make(chan struct{})}
	w.book, _ = os.OpenFile(filepath.Join(root, "procs"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	go func() {
		for {
			select {
			case <-w.done:
				return
			case <-time.After(50 * time.Millisecond):
				w.look()
			}
		}
	}()
	return w
}

// look 认一遍，返回还在的。组里要有一个早就认得的还在，组号才没空过、没给别人；组长没了、认得的也都没了，就不认了。
func (w *watcher) look() (alive []unix.KinfoProc) {
	w.mu.Lock()
	defer w.mu.Unlock()
	all, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil // 列不出：Find 那一边会说
	}
	at := func(k unix.KinfoProc) id { return id{int(k.Proc.P_pid), k.Proc.P_starttime.Nano()} }
	mine, live := map[int]bool{os.Getpid(): true}, map[int]bool{}
	for _, k := range all {
		if p := at(k); w.seen[p] {
			mine[p.pid], live[int(k.Eproc.Pgid)] = true, true
		} else if w.led[p.pid] != 0 {
			delete(w.led, p.pid) // 号给了别人
		}
	}
	for more := true; more; {
		more = false
		for _, k := range all {
			p, group := at(k), int(k.Eproc.Pgid)
			if mine[p.pid] && (p.pid == os.Getpid() || w.seen[p]) || !mine[int(k.Eproc.Ppid)] && !(w.led[group] != 0 && live[group]) {
				continue
			}
			more, mine[p.pid], w.seen[p] = true, true, true
			if group == p.pid {
				w.led[group], live[group] = p.born, true
			}
			fmt.Fprintln(w.book, p.pid, p.born)
		}
	}
	return slices.DeleteFunc(all, func(k unix.KinfoProc) bool { return !w.seen[at(k)] || k.Proc.P_stat == 5 })
}

func (w *watcher) left() (out []Proc) {
	for _, k := range w.look() {
		out = append(out, named(int(k.Proc.P_pid), k.Proc.P_starttime.Nano()))
	}
	return merge(Find(filepath.Base(w.root)), out)
}

// stop 不再记，返回认不准的那几个。
func (w *watcher) stop() (doubt []id) {
	close(w.done)
	w.look()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.book.Close()
	all, _ := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	for _, k := range all {
		p := id{int(k.Proc.P_pid), k.Proc.P_starttime.Nano()}
		if k.Eproc.Ppid != 1 || p.born < w.since || w.seen[p] || k.Proc.P_stat == 5 {
			continue
		}
		raw, err := unix.SysctlRaw("kern.procargs2", p.pid)
		if exe, _, env := split(raw); err != nil && Born(p.pid) == p.born || err == nil && strings.Trim(env, "\x00") == "" && (strings.HasPrefix(exe, "/bin/") || strings.HasPrefix(exe, "/usr/bin/")) {
			doubt = append(doubt, p)
		}
	}
	return doubt
}

// booked 是那一次记在 procs 里、现在还在的。
func booked(root string) (out []Proc) {
	b, _ := os.ReadFile(filepath.Join(root, "procs"))
	for l := range strings.Lines(string(b)) {
		var p id
		if n, _ := fmt.Sscan(l, &p.pid, &p.born); n == 2 && p.pid != os.Getpid() && Born(p.pid) == p.born {
			out = append(out, named(p.pid, p.born))
		}
	}
	return out
}

func named(pid int, born int64) Proc {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return Proc{Pid: pid, Born: born, Args: "读不出命令行：" + err.Error()}
	}
	_, argv, _ := split(raw)
	return Proc{Pid: pid, Born: born, Args: short(argv)}
}

func short(argv []string) string {
	show := strings.Join(argv, " ")
	if len(show) > 300 {
		show = show[:300] + "…"
	}
	return show
}

// merge 是两份并起来。只是提到的，另一份认得，就算认得。
func merge(a, b []Proc) []Proc {
	for _, p := range b {
		if i := slices.IndexFunc(a, func(q Proc) bool { return q.Pid == p.Pid && q.Born == p.Born }); i < 0 {
			a = append(a, p)
		} else if a[i].Mention {
			a[i] = p
		}
	}
	return a
}

// Find 是同一个用户的进程里，命令行或环境带着 mark 的（不含自己、不含已经退了等着收的）。
func Find(mark string) (out []Proc) {
	all, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return []Proc{{Pid: -1, Args: "列不出进程：" + err.Error()}} // 列不出不等于没有
	}
	for _, k := range all {
		pid := int(k.Proc.P_pid)
		if pid == os.Getpid() || k.Proc.P_stat == 5 {
			continue
		}
		raw, err := unix.SysctlRaw("kern.procargs2", pid)
		if err != nil {
			continue
		}
		// 名字后面跟着 / 或者参数、环境变量的结尾：fwt12 不能把 fwt1234 下面的算进来
		has := func(b string) bool {
			return strings.Contains(b+"\x00", mark+"/") || strings.Contains(b+"\x00", mark+"\x00")
		}
		exe, argv, env := split(raw)
		if line := strings.Join(argv, "\x00"); has(exe) || has(env) || has(line) {
			// 系统自带的 sh 不让看环境。它跑的脚本就在这个目录下面的，也是这一次起的
			script := strings.HasPrefix(exe, "/bin/") && strings.HasSuffix(exe, "sh") && len(argv) > 1 && strings.HasPrefix(argv[1], "/") && has(argv[1])
			p := Proc{Pid: pid, Born: k.Proc.P_starttime.Nano(), Mention: !has(exe) && !has(env) && !script}
			if !p.Mention {
				p.Args = short(argv)
			}
			out = append(out, p)
		}
	}
	return out
}

// Kill 按进程号加出生时间收掉：号已经换了人的、只是命令行里提到的，不碰。
func Kill(ps []Proc) {
	ps = slices.DeleteFunc(slices.Clone(ps), func(p Proc) bool {
		return p.Mention || p.Pid <= 0 || p.Born <= 0
	})
	// Do not wake a supervising shell by killing its sleep first.
	// The kernel's list can put a newer child before its parent.
	slices.SortStableFunc(ps, func(a, b Proc) int { return cmp.Compare(a.Born, b.Born) })
	for _, p := range ps {
		if Born(p.Pid) == p.Born {
			unix.Kill(p.Pid, unix.SIGKILL)
		}
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		alive := false
		for _, p := range ps {
			alive = alive || Born(p.Pid) == p.Born
		}
		if !alive {
			return
		}
	}
}

// Born 是进程的出生时间；不在了是 0。
func Born(pid int) int64 {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k.Proc.P_pid != int32(pid) || k.Proc.P_stat == 5 {
		return 0
	}
	return k.Proc.P_starttime.Nano()
}

// split 拆开 kern.procargs2：先是参数个数，再是可执行文件路径，再是各个参数，后面是环境，以 NUL 分开。
func split(raw []byte) (exe string, argv []string, env string) {
	if len(raw) < 4 {
		return
	}
	n := int(binary.LittleEndian.Uint32(raw))
	head, rest, _ := bytes.Cut(raw[4:], []byte{0})
	rest = bytes.TrimLeft(rest, "\x00")
	for ; n > 0 && len(rest) > 0; n-- {
		var a []byte
		a, rest, _ = bytes.Cut(rest, []byte{0})
		argv = append(argv, string(a))
	}
	return string(head), argv, string(rest)
}
