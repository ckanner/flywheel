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
