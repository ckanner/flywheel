package task

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 只读命令（git、只读的 Rex 查询）：不再等它了，不管为什么，要把它连同它起的后代一起收掉，有期限（第五轮评审 X02、G-F24）。

// queryScript 起一个后代，记下它的号，再照 then 收场。
func queryScript(t *testing.T, then string) (args []string, child func() int) {
	t.Helper()
	pid := filepath.Join(t.TempDir(), "pid")
	args = []string{"-c", fmt.Sprintf(`sleep 60 >/dev/null 2>&1 </dev/null & echo $! > %s.new; mv %s.new %s; %s`, pid, pid, pid, then)}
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
func asleep(pid int) bool {
	out, _ := exec.Command("ps", "-o", "stat=,args=", "-p", strconv.Itoa(pid)).Output()
	return strings.Contains(string(out), "sleep 60") && !strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

func TestQueryLeavesNobodyBehind(t *testing.T) {
	for what, c := range map[string]struct {
		then   string
		wait   time.Duration // 0 是不设期限
		cancel bool
		fails  string
		is     error // 上面那一层靠它认出是取消还是到期，话怎么说都行
	}{
		"正常退出":   {then: "echo 好"},
		"自己退出 3": {then: "echo 坏了 >&2; exit 3", fails: "坏了"},
		"取消":     {then: "exec sleep 50", cancel: true, is: context.Canceled},
		"期限到了":   {then: "exec sleep 50", wait: 700 * time.Millisecond, is: context.DeadlineExceeded},
		"输出超限":   {then: "yes 01234567890123456789012345678901234567890123456789", fails: "超限"},
		"不理会信号":  {then: `trap "" TERM INT HUP; exec sleep 50`, cancel: true, is: context.Canceled},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			args, child := queryScript(t, c.then)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if c.wait != 0 {
				ctx, cancel = context.WithTimeout(ctx, c.wait)
				defer cancel()
			}
			if c.cancel {
				go func() {
					for child() == 0 {
						time.Sleep(5 * time.Millisecond)
					}
					cancel()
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

// 命令自己已经失败退出了，这时又来了取消：失败的原因不能被“取消”盖掉，两样都要说得出。
func TestQueryKeepsWhyItFailedWhenCancelledToo(t *testing.T) {
	dir := t.TempDir() // 报错里没有它：不会凭路径里的数字蒙对
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 后代握着标准错误不放：命令退出以后，Run 还在等，取消就在这时到
	script := fmt.Sprintf(`(sleep 60 </dev/null & echo $! > %[1]s/pid); echo $$ > %[1]s/me; echo 索引坏了 >&2; exit 3`, dir)
	t.Cleanup(func() {
		b, _ := os.ReadFile(dir + "/pid")
		if n, _ := strconv.Atoi(strings.TrimSpace(string(b))); n > 1 && asleep(n) {
			unix.Kill(n, unix.SIGKILL)
		}
	})
	go func() {
		for {
			b, _ := os.ReadFile(dir + "/me")
			if n, _ := strconv.Atoi(strings.TrimSpace(string(b))); n > 1 {
				if out, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(n)).Output(); len(out) == 0 || strings.HasPrefix(string(out), "Z") {
					cancel()
					return
				}
			}
			time.Sleep(time.Millisecond)
		}
	}()
	_, err := Run(ctx, "sh", []string{"-c", script}, nil)
	var exit *exec.ExitError
	if err == nil || !(errors.As(err, &exit) && exit.ExitCode() == 3 || strings.Contains(err.Error(), "3")) || !strings.Contains(err.Error(), "索引坏了") {
		t.Errorf("命令自己先退出 3 了，说的是 %v", err)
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
			if !asleep(n) {
				t.Errorf("%d 早就另起会话走开了，还是被收了", n)
			}
			if what == "正常退出" && err != nil || what == "取消" && !errors.Is(err, context.Canceled) || took > 10*time.Second {
				t.Errorf("走开的那一个不归它管，用了 %v，说的却是 %v", took, err)
			}
		})
	}
}

// 收不动：有期限，说得出是哪一组。信号由系统的沙箱拦，程序怎么发都一样发不出去。
func TestQuerySaysWhichGroupWillNotDie(t *testing.T) {
	for what, then := range map[string]string{"命令好好退了": "echo 好", "取消，命令自己也收不动": "exec sleep 50"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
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
					if out, _ := exec.Command("ps", "-o", "args=", "-p", strconv.Itoa(n)).Output(); strings.TrimSpace(string(out)) == "sleep 50" {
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
			out := string(b)
			if ctx.Err() != nil {
				t.Fatalf("收不动就一直等，没有期限：六十秒了还没回来\n%s", out)
			}
			// 退出号不看：里面收不动的那一个，本来就要留下来给外面收
			if !strings.Contains(out, "拦住了") || !strings.Contains(out, "\n说完了") {
				t.Fatalf("没摆成（不算程序不对）：%v\n%s", err, out)
			}
			_, said, _ := strings.Cut(out, "说的是：")
			said, _, _ = strings.Cut(said, "\n说完了")
			if group := strconv.Itoa(number("group")); !strings.Contains(said, group) {
				t.Errorf("组 %s 收不动，没说是哪一组：%q", group, said)
			}
		})
	}
}

// 上面那条在沙箱里跑的一半。
func TestInsideTheSandbox(t *testing.T) {
	dir := os.Getenv("FW_TEST_DEAF")
	if dir == "" {
		t.Skip("由 TestQuerySaysWhichGroupWillNotDie 叫起来")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	then := os.Getenv("FW_TEST_THEN")
	go func() {
		for strings.HasPrefix(then, "exec") {
			if b, _ := os.ReadFile(dir + "/kid"); len(b) != 0 {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	_, err := Run(ctx, "sh", []string{"-c", fmt.Sprintf(`echo $$ > %[1]s/group; sleep 60 </dev/null >/dev/null 2>&1 & echo $! > %[1]s/kid; %[2]s`, dir, then)}, nil)
	b, _ := os.ReadFile(dir + "/kid")
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if e := unix.Kill(n, 0); n > 1 && e == unix.EPERM {
		fmt.Println("拦住了")
	}
	fmt.Printf("说的是：%v\n说完了\n", err)
}
