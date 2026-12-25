package e2e

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 核对孤儿全靠列进程。沙箱里起不来 ps，改成直接问系统，列出来的要一样：前后两次 ps 都在的（提了权的除外，见 everyone），
// 一个不少，父进程和命令行也一样；反过来也不许多。
func TestEveryoneAgreesWithPs(t *testing.T) {
	c := exec.Command("/bin/sh", "-c", "read x", "带 空格", "a  b", "", "x=1")
	hold, _ := c.StdinPipe() // 不给它输入，它就一直等着，也不起别的
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { hold.Close(); c.Wait() }()
	for argsOnce, ok := "", false; !strings.Contains(argsOnce, "带 空格") || !ok; argsOnce, ok = argsOf(c.Process.Pid) {
		time.Sleep(10 * time.Millisecond)
	}
	ps := func() map[int]proc {
		out, err := exec.Command("ps", "-U", strconv.Itoa(os.Getuid()), "-ww", "-o", "pid=,ppid=,command=").Output()
		if err != nil {
			t.Skipf("起不来 ps，没跑：%v", err)
		}
		all := map[int]proc{}
		for _, line := range strings.Split(string(out), "\n") {
			if f := strings.Fields(line); len(f) > 2 && f[2] != "<defunct>" {
				pid, _ := strconv.Atoi(f[0])
				parent, _ := strconv.Atoi(f[1])
				all[pid] = proc{pid, parent, strings.Join(f[2:], " ")}
			}
		}
		return all
	}
	// 有的程序一边干活一边改自己的进程名（postgres 就是），两次 ps 之间变过去又变回来，看着就像对不上：连着五回都不对的才算。
	var mine map[int]proc
	var same int
	var wrong, still map[int]string
	for round := range 5 {
		before := ps()
		mine, wrong = map[int]proc{}, map[int]string{}
		for _, p := range everyone() {
			p.Args = strings.Join(strings.Fields(p.Args), " ")
			mine[p.Pid] = p
		}
		after := ps()
		same = 0
		for pid, p := range before {
			if after[pid] != p {
				continue // 中间没了，或者换了程序
			}
			if k, err := unix.SysctlKinfoProc("kern.proc.pid", pid); err != nil || int(k.Eproc.Ucred.Uid) != os.Getuid() {
				continue
			}
			q, ok := mine[pid]
			if plain := !strings.ContainsFunc(q.Args, func(r rune) bool { return r < ' ' || r > '~' }) && !strings.ContainsAny(p.Args, `\`); !ok || q.Parent != p.Parent || plain && q.Args != p.Args { // ps 会把中文改写，那几个只比号
				wrong[pid] = fmt.Sprintf("ps 列的是 %d %d，我列的是 %v %d %d（命令行一样 %v）", pid, p.Parent, ok, q.Pid, q.Parent, q.Args == p.Args)
			}
			same++
		}
		for pid := range mine {
			k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
			if _, a := before[pid]; !a && after[pid].Pid == 0 && err == nil && int(k.Eproc.Pcred.P_ruid) == os.Getuid() { // 登录窗口真正的主人是系统，ps 归给了系统
				wrong[pid] = fmt.Sprintf("我列出来的 %d，ps 前后都没有", pid)
			}
		}
		if round == 0 {
			still = wrong
		}
		maps.DeleteFunc(still, func(pid int, _ string) bool { return wrong[pid] == "" })
		if len(still) == 0 {
			break
		}
	}
	for _, why := range still {
		t.Error(why)
	}
	if got := mine[c.Process.Pid]; same < 20 || got.Args != "/bin/sh -c read x 带 空格 a b x=1" || got.Parent != os.Getpid() {
		t.Errorf("没摆成：只对上 %d 个；自己起的那个是 %+v", same, got)
	}
	t.Logf("对上 %d 个", same)
}
