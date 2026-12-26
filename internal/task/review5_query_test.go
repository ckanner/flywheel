package task

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 只读命令（git、只读的 Rex 查询）：不再等它了，不管为什么，要把它连同它起的后代一起收掉，有期限（第五轮评审 X02、G-F24）。

// queryScript 起一个后代：它自己不理会好言相劝的信号，准备好了才报号；报了号，命令再照 then 收场。
func queryScript(t *testing.T, then string) (args []string, child func() int) {
	t.Helper()
	pid := filepath.Join(t.TempDir(), "pid")
	args = []string{"-c", fmt.Sprintf(`sh -c 'trap "" TERM INT HUP; echo $$ > %[1]s.new; mv %[1]s.new %[1]s; exec sleep 60' >/dev/null 2>&1 </dev/null & while ! test -s %[1]s; do sleep 0.01; done; %[2]s`, pid, then)}
	child = func() int {
		b, _ := os.ReadFile(pid)
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}
	t.Cleanup(func() {
		if n := child(); n > 1 && asleep(n) {
			unix.Kill(n, unix.SIGKILL)
		}
	})
	return args, child
}

// asleep 看这个号现在还是不是那个 sleep 60：别人用了同一个号，不算。
func asleep(pid int) bool { return strings.HasSuffix(running(pid), "sleep 60") }

// running 是这个号现在在跑的命令行；没了、只剩等人收尸的空壳，是空的。直接问系统：ps 要提权，有的沙箱里起不来。
func running(pid int) string {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k == nil || int(k.Proc.P_pid) != pid || k.Proc.P_stat == 5 {
		return ""
	}
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(raw) < 4 {
		return ""
	}
	n := int(binary.NativeEndian.Uint32(raw)) // 参数个数，可执行文件，补齐的空，各个参数，后面是环境
	_, rest, _ := strings.Cut(string(raw[4:]), "\x00")
	args := strings.Split(strings.TrimLeft(rest, "\x00"), "\x00")
	return strings.Join(args[:min(n, len(args))], " ")
}

// cue 是一到场面摆好就到期的期限：不拿毫秒去赌脚本起得有多快。
type cue struct {
	context.Context
	done chan struct{}
}

func (c cue) Done() <-chan struct{} { return c.done }
func (c cue) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestQueryLeavesNobodyBehind(t *testing.T) {
	for what, c := range map[string]struct {
		then  string
		fails string
		is    error // 上面那一层靠它认出是取消还是到期，话怎么说都行
	}{
		"正常退出":   {then: "echo 好"},
		"自己退出 3": {then: "echo 坏了 >&2; exit 3", fails: "坏了"},
		"取消":     {then: "exec sleep 50", is: context.Canceled},
		"期限到了":   {then: "exec sleep 50", is: context.DeadlineExceeded},
		"输出超限":   {then: "yes 01234567890123456789012345678901234567890123456789", fails: "超限"},
		"不理会信号":  {then: `trap "" TERM INT HUP; exec sleep 50`, is: context.Canceled},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			args, child := queryScript(t, c.then)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			over := cancel
			if c.is == context.DeadlineExceeded {
				late := cue{context.Background(), make(chan struct{})}
				ctx, over = late, sync.OnceFunc(func() { close(late.done) })
				defer over()
			}
			if c.is != nil {
				go func() {
					for child() == 0 && ctx.Err() == nil {
						time.Sleep(5 * time.Millisecond)
					}
					over()
				}()
			}
			start := time.Now()
			_, err := Run(ctx, "sh", args, nil)
			took := time.Since(start)
			if child() == 0 {
				t.Fatal("没摆成：后代没起来")
			}
			if (err == nil) != (c.fails == "" && c.is == nil) || err != nil && !strings.Contains(err.Error(), c.fails) || c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("该说 %q %v，说的是 %v", c.fails, c.is, err)
			}
			if asleep(child()) {
				t.Errorf("不再等它了（%v，用了 %v），它起的 %d 还在", err, took.Round(time.Millisecond), child())
			}
			if took > 10*time.Second {
				t.Errorf("收后代没有期限：用了 %v", took)
			}
		})
	}
}

// 收的期限从“不再等它”那一刻数起，不从起命令那一刻：跑得比期限还久的，收干净了就是收干净了，不能说没收完。
// 我们自己杀的那一下（signal: killed）也不是原因，别说给人听。
func TestLongQueryIsCollectedInItsOwnTime(t *testing.T) {
	for what, then := range map[string]string{"自己失败": "sleep 3.3; echo 坏了 >&2; exit 3", "取消": "exec sleep 50"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			args, child := queryScript(t, then)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if what == "取消" {
				time.AfterFunc(3300*time.Millisecond, cancel)
			}
			_, err := Run(ctx, "sh", args, nil)
			if child() == 0 || err == nil {
				t.Fatalf("没摆成：后代 %d，说的是 %v", child(), err)
			}
			if asleep(child()) || strings.Contains(err.Error(), "清理") || strings.Contains(err.Error(), "超时") {
				t.Errorf("后代还在=%v，说的是 %q：跑了三秒多，收的期限该从这时候数起", asleep(child()), err)
			}
			if strings.Contains(err.Error(), "signal: killed") {
				t.Errorf("我们自己杀的，不是它坏的原因：%q", err)
			}
		})
	}
}

// 命令自己已经失败退出了，这时又来了取消：失败的原因不能被“取消”盖掉，两样都要说得出。
// 说不出取消，你按的暂停就会被记成一次出错。取消一定落在它退出以后、Run 回来以前：后代收不动，又握着标准错误，Run 正等着。
func TestQueryKeepsWhyItFailedWhenCancelledToo(t *testing.T) {
	t.Parallel()
	said, _, out := inSandbox(t, "echo 索引坏了 >&2; exit 3")
	if !strings.Contains(out, "取消赶上了：true") {
		t.Fatalf("没摆成（不算程序不对）：命令退出以后 Run 当场就回来了，取消没赶上\n%s", out)
	}
	if !strings.Contains(said, "索引坏了") || !regexp.MustCompile(`\b3\b`).MatchString(said) {
		t.Errorf("命令自己先退出 3 了，说的是 %q", said)
	}
	if !strings.Contains(out, "认得出取消：true") {
		t.Errorf("取消也到了，上面那一层却认不出来（errors.Is）：%q", said)
	}
}

// 自己另起会话走开的后代（像 git 的 fsmonitor 守护）不在这一组里：不收，也不去找。
// 取消的那一格，它的父进程还是那条命令，顺着父子关系找的话一定找得到它。
func TestQueryLeavesTheOneThatWalkedAway(t *testing.T) {
	for _, what := range []string{"正常退出", "取消"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			path := t.TempDir() + "/away"
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			away := func() int {
				b, _ := os.ReadFile(path)
				n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
				return n
			}
			t.Cleanup(func() {
				if n := away(); n > 1 && asleep(n) {
					unix.Kill(n, unix.SIGKILL)
				}
			})
			script := fmt.Sprintf(`/usr/bin/perl -MPOSIX -e 'POSIX::setsid() > 0 or die; open F, ">", "%[1]s.new"; print F $$; close F; rename "%[1]s.new", "%[1]s"; exec "/bin/sleep", "60"' </dev/null >/dev/null 2>&1 &
while ! test -s %[1]s; do sleep 0.01; done; `, path)
			if what == "取消" {
				script += "exec sleep 50"
				go func() {
					for away() == 0 && ctx.Err() == nil {
						time.Sleep(5 * time.Millisecond)
					}
					cancel()
				}()
			}
			start := time.Now()
			_, err := Run(ctx, "sh", []string{"-c", script}, nil)
			took, n := time.Since(start), away()
			if n == 0 {
				t.Fatalf("没摆成：后代没走开（%v）", err)
			}
			if sid, e := unix.Getsid(n); e != nil && asleep(n) || e == nil && sid != n {
				t.Fatalf("没摆成：%d 该自己一个会话，实际是 %d（%v）", n, sid, e)
			}
			// 它先报号、再换成 sleep：换好以前不能凭“不是 sleep”就说它没了。等它换好，或者真没了
			for end := time.Now().Add(10 * time.Second); !asleep(n) && unix.Kill(n, 0) == nil && time.Now().Before(end); {
				time.Sleep(5 * time.Millisecond)
			}
			if !asleep(n) {
				t.Errorf("%d 早就另起会话走开了，还是被收了", n)
			}
			if what == "正常退出" && err != nil || what == "取消" && !errors.Is(err, context.Canceled) || took > 10*time.Second {
				t.Errorf("走开的那一个不归它管，用了 %v，说的却是 %v", took, err)
			}
		})
	}
}

// inSandbox 在系统的沙箱里跑一次 Run：不许给别人发信号，程序怎么发都一样发不出去。命令起一个后代，再照 then 收场。
func inSandbox(t *testing.T, then string) (said, group, out string) {
	t.Helper()
	dir := t.TempDir()
	number := func(name string) int {
		b, _ := os.ReadFile(dir + "/" + name)
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}
	t.Cleanup(func() {
		if n := number("kid"); n > 1 && asleep(n) {
			unix.Kill(n, unix.SIGKILL)
		}
		if n := number("group"); n > 1 {
			if running(n) == "sleep 50" {
				unix.Kill(n, unix.SIGKILL)
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)(deny signal)(allow signal (target self))", os.Args[0], "-test.run=^TestInsideTheSandbox$", "-test.v")
	c.Env = append(os.Environ(), "FW_TEST_DEAF="+dir, "FW_TEST_THEN="+then)
	c.WaitDelay = time.Second
	b, err := c.CombinedOutput()
	out = string(b)
	if ctx.Err() != nil {
		t.Fatalf("收不动就一直等，没有期限：六十秒了还没回来\n%s", out)
	}
	// 退出号不看：里面收不动的那一个，本来就要留下来给外面收
	if !strings.Contains(out, "拦住了") || !strings.Contains(out, "\n说完了") {
		t.Fatalf("没摆成（不算程序不对）：%v\n%s", err, out)
	}
	_, said, _ = strings.Cut(out, "说的是：")
	said, _, _ = strings.Cut(said, "\n说完了")
	return said, strconv.Itoa(number("group")), out
}

// 收不动：有期限，说得出是哪一组。
func TestQuerySaysWhichGroupWillNotDie(t *testing.T) {
	for what, then := range map[string]string{"命令好好退了": "echo 好", "取消，命令自己也收不动": "exec sleep 50"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			if said, group, _ := inSandbox(t, then); !strings.Contains(said, group) {
				t.Errorf("组 %s 收不动，没说是哪一组：%q", group, said)
			}
		})
	}
}

// 上面几条在沙箱里跑的一半。
func TestInsideTheSandbox(t *testing.T) {
	dir := os.Getenv("FW_TEST_DEAF")
	if dir == "" {
		t.Skip("由 inSandbox 叫起来")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	then := os.Getenv("FW_TEST_THEN")
	number := func(name string) int {
		b, _ := os.ReadFile(dir + "/" + name)
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}
	gone := func(pid int) bool { // 退了：没了，或者只剩等人收尸的空壳
		k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
		return err != nil || k == nil || int(k.Proc.P_pid) != pid || k.Proc.P_stat == 5
	}
	go func() {
		for ctx.Err() == nil {
			group := number("group")
			if number("kid") != 0 && (strings.HasPrefix(then, "exec") || strings.Contains(then, "exit") && group != 0 && gone(group)) {
				cancel()
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	kid := "sleep 60 </dev/null >/dev/null"
	if !strings.Contains(then, "exit") { // 命令先失败的那一格，后代握着标准错误不放：Run 不会当场就回来
		kid += " 2>&1"
	}
	_, err := Run(ctx, "sh", []string{"-c", fmt.Sprintf(`echo $$ > %[1]s/group; %[3]s & echo $! > %[1]s/kid; %[2]s`, dir, then, kid)}, nil)
	caught := ctx.Err() != nil
	n := number("kid")
	if e := unix.Kill(n, 0); n > 1 && e == unix.EPERM {
		fmt.Println("拦住了")
	}
	fmt.Printf("说的是：%v\n说完了\n取消赶上了：%v\n认得出取消：%v\n", err, caught, errors.Is(err, context.Canceled))
}
