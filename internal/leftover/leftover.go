// Package leftover 是测试收场的核对：这一次跑测试起过的进程，收场时一个都不许剩。只给测试用。
//
// 认人，不认名字。Run 给这一次开一个独一的根目录，把 TMPDIR 指过去：测试的临时目录、FW_HOME、场地、编出来的程序
// 都在它下面，起的子进程环境里就带着它的名字。收场时，同一个用户的进程里环境带着这个名字的、程序（或者 sh 跑的脚本）就在它下面的，
// 是这一次留下的：报出来、按进程号加出生时间收掉，这一次算失败。只是命令行里提到它的，可能是你开着看流水的窗口：
// 也报、也算失败，但是不动它。
//
// 崩了、超时了走不到收场。根目录里的 owner 记着是谁开的（进程号、出生时间）；下一次起来先看一遍，
// 开的人已经不在了，它留下的进程照样报出来、收掉，目录删掉，这一次也算失败。开的人还在（另一半正在跑）的不碰。
//
// 认不出的：明确清空了环境、命令行和环境里又都不带这个根目录的进程。
package leftover

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
		return fmt.Sprintf("%d（出生 %d；只是命令行里提到，没动它）%s", p.Pid, p.Born, p.Args)
	}
	return fmt.Sprintf("%d（出生 %d）%s", p.Pid, p.Born, p.Args)
}

// Run 在测试包的 TestMain 里包住真正跑测试的那一段（通常是 m.Run），返回退出码。
func Run(body func() int) int {
	if err := dropServer(); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL", err)
		return 1
	}
	base := flat(os.TempDir())
	code := 0
	if n := Sweep(base, os.Stderr); n > 0 {
		code = 1
	}
	root, err := os.MkdirTemp(base, prefix)
	if err == nil {
		err = os.WriteFile(filepath.Join(root, "owner"), fmt.Appendf(nil, "%d %d", os.Getpid(), Born(os.Getpid())), 0o600)
	}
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
	if c := body(); c != 0 {
		code = c
	}
	// 刚收到信号的还在退：等一会儿，还在的才算
	left := Find(filepath.Base(root))
	for end := time.Now().Add(5 * time.Second); len(left) > 0 && time.Now().Before(end); left = Find(filepath.Base(root)) {
		time.Sleep(50 * time.Millisecond)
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

// Sweep 看 base 下以前开的根目录：开的人已经不在了，它留下的进程报出来、收掉，目录删掉。返回收掉了几个进程。
func Sweep(base string, out *os.File) int {
	entries, _ := os.ReadDir(base)
	n := 0
	for _, e := range entries {
		name := e.Name()
		if _, err := strconv.ParseUint(strings.TrimPrefix(name, prefix), 10, 32); !e.IsDir() || !strings.HasPrefix(name, prefix) || err != nil {
			continue // 不是 Run 开的
		}
		var pid int
		var born int64
		b, err := os.ReadFile(filepath.Join(base, name, "owner"))
		if err != nil {
			if info, e := e.Info(); e != nil || time.Since(info.ModTime()) < time.Minute {
				continue // 刚开、还没记下是谁：可能另一边正在起
			}
		} else if _, err := fmt.Sscan(string(b), &pid, &born); err == nil && Born(pid) == born {
			continue // 开的人还在：另一边正在跑
		}
		left := Find(name)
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
			show := strings.Join(argv, " ")
			if len(show) > 300 {
				show = show[:300] + "…"
			}
			// 系统自带的 sh 不让看环境。它跑的脚本就在这个目录下面的，也是这一次起的
			script := strings.HasPrefix(exe, "/bin/") && strings.HasSuffix(exe, "sh") && len(argv) > 1 && strings.HasPrefix(argv[1], "/") && has(argv[1])
			out = append(out, Proc{pid, k.Proc.P_starttime.Nano(), show, !has(exe) && !has(env) && !script})
		}
	}
	return out
}

// Kill 按进程号加出生时间收掉：号已经换了人的、只是命令行里提到的，不碰。
func Kill(ps []Proc) {
	ps = slices.DeleteFunc(slices.Clone(ps), func(p Proc) bool { return p.Mention })
	for _, p := range ps {
		if p.Pid > 0 && Born(p.Pid) == p.Born {
			unix.Kill(p.Pid, unix.SIGKILL)
		}
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		alive := false
		for _, p := range ps {
			alive = alive || p.Pid > 0 && Born(p.Pid) == p.Born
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
