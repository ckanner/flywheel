package task

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// 第 4 段：读取分三种结果，外面的命令有期限、能取消、输出有上限。

// 只有确认不存在才当没有。坏的、空的、是目录、指向不存在的链接，都要报出路径。
func TestReadDistinguishesMissingAndBroken(t *testing.T) {
	dir := t.TempDir() + "/"
	var v map[string]any
	if Read(dir+"none.json", &v) {
		t.Fatal("不存在的读成了有")
	}
	Must(os.WriteFile(dir+"torn.json", []byte(`{"a":`), 0o600))
	Must(os.WriteFile(dir+"null.json", []byte("null\n"), 0o600))
	Must(os.Mkdir(dir+"dir.json", 0o700))
	Must(os.Symlink(dir+"nowhere", dir+"link.json"))
	for _, name := range []string{"torn", "null", "dir", "link"} {
		path := dir + name + ".json"
		found := true
		err := Try(func() { found = Read(path, &v) })
		if err == nil {
			t.Errorf("%s 读不明，却说成了“有=%v”", name, found)
		} else if !strings.Contains(err.Error(), path) {
			t.Errorf("%s 读不明，没说是哪个文件：%v", name, err)
		}
	}
}

func TestReadFileLimit(t *testing.T) {
	path := t.TempDir() + "/x"
	Must(os.WriteFile(path, []byte("12345"), 0o600))
	if b, err := ReadFile(path, 5); err != nil || string(b) != "12345" {
		t.Fatalf("正好到上限该读得全：%q %v", b, err)
	}
	if b, err := ReadFile(path, 4); err == nil || len(b) != 0 {
		t.Fatalf("超过上限不能给半截：%q %v", b, err)
	}
}

// timed 跑一条命令，要在 within 里回来。
func timed(t *testing.T, within time.Duration, f func() error) error {
	t.Helper()
	start := time.Now()
	err := f()
	if took := time.Since(start); took > within {
		t.Fatalf("%s 才回来，该在 %s 以内：%v", took, within, err)
	}
	return err
}

func TestCommandCancelledAndTimedOut(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if err := timed(t, 2*time.Second, func() error { _, err := Run(ctx, "sleep", []string{"20"}, nil); return err }); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消了，说的是：%v", err)
	}
	if err := timed(t, 2*time.Second, func() error {
		_, err := Sync(context.Background(), 200*time.Millisecond, "sleep", []string{"20"}, nil)
		return err
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("到期了，说的是：%v", err)
	}
}

// 期限写在 ms 里；没写、写错了用默认的。
func TestCommandWaitConfiguration(t *testing.T) {
	defer func(ms int) { Config.MS.Rex = ms }(Config.MS.Rex)
	for ms, want := range map[int]time.Duration{0: 8 * time.Second, -5: 8 * time.Second, 1<<63 - 1: 8 * time.Second, 250: 250 * time.Millisecond} {
		Config.MS.Rex = ms
		if got := RexWait(); got != want {
			t.Errorf("写了 %d，期限成了 %s，该是 %s", ms, got, want)
		}
	}
	if commandWait(0, defaultGitMS) != 30*time.Second {
		t.Error("git 的默认期限变了，docs/files.md 也要跟着改")
	}
}

// 输出超限就算失败，已经有的那些不能当成完整结果。
func TestCommandOutputLimits(t *testing.T) {
	// 两条管道分别刚好写满，仍然要等到最后一个字节。
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	script := "head -c 33554431 /dev/zero && printf Z && head -c 65536 /dev/zero >&2"
	out, err := Run(ctx, "sh", []string{"-c", script}, nil)
	if err != nil || len(out) != 32<<20 || out[len(out)-1] != 'Z' || bytes.Count(out, []byte{0}) != len(out)-1 {
		t.Fatalf("刚好写满：给了 %d 字节，%.160v", len(out), err)
	}
	for _, excess := range []string{"head -c 33554433 /dev/zero", "printf ok && head -c 65537 /dev/zero >&2"} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		b, err := Run(ctx, "sh", []string{"-c", excess}, nil)
		cancel()
		if len(b) != 0 || err == nil || !strings.Contains(err.Error(), "输出超限") || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("只超一字节（%s）：给了 %d 字节，%.160v", excess, len(b), err)
		}
	}
	for _, where := range []string{"", " >&2"} {
		var b []byte
		err := timed(t, 10*time.Second, func() (err error) {
			b, err = Run(context.Background(), "sh", []string{"-c", "yes 0123456789012345678901234567890" + where}, nil)
			return
		})
		if err == nil || !strings.Contains(err.Error(), "超限") || len(b) != 0 {
			t.Errorf("一直往外写（%q）：给了 %d 字节，%v", where, len(b), err)
		}
	}
}

// 先直接写，再让 io.Copy 从没有 WriteTo 的管道读。只准多读一个字节，之后不再碰管道。
func TestOutputStopsAtFirstExtraByte(t *testing.T) {
	const limit = 700031
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &boundedOutput{left: limit, cancel: cancel}
	prefix := []byte("prefix")
	if n, err := w.Write(prefix); n != len(prefix) || err != nil {
		t.Fatal(n, err)
	}
	pattern := []byte("a中bc")
	want := bytes.Repeat(pattern, limit/len(pattern)+1)[:limit-len(prefix)]
	pipe := func(r io.Reader) io.Reader { return struct{ io.Reader }{r} }
	n, err := io.Copy(w, iotest.DataErrReader(pipe(bytes.NewReader(want))))
	if err != nil || n != int64(len(want)) || ctx.Err() != nil || !bytes.Equal(w.bytes(), append(prefix, want...)) {
		t.Fatalf("正好到限额：读了 %d，%v，取消状态 %v", n, err, ctx.Err())
	}
	more := strings.NewReader("123456789")
	n, err = io.Copy(w, pipe(more))
	if n != 1 || err == nil || ctx.Err() != context.Canceled || more.Len() != 8 {
		t.Fatalf("超限：多读了 %d，%v，取消状态 %v，剩 %d", n, err, ctx.Err(), more.Len())
	}
	if _, err := io.Copy(w, pipe(more)); err == nil || more.Len() != 8 {
		t.Fatal("超限后仍在读")
	}
}

func TestOutputPreservesReadError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &boundedOutput{left: 4, cancel: cancel}
	r := iotest.DataErrReader(io.MultiReader(strings.NewReader("test"), iotest.ErrReader(io.ErrUnexpectedEOF)))
	if n, err := io.Copy(w, r); n != 4 || !errors.Is(err, io.ErrUnexpectedEOF) || ctx.Err() != nil {
		t.Fatalf("读错不能当成正常结束：%d，%v，取消状态 %v", n, err, ctx.Err())
	}
	if n, err := w.Write([]byte("x")); n != 0 || err == nil || ctx.Err() != context.Canceled {
		t.Fatalf("读到的部分也要扣限额：%d，%v，取消状态 %v", n, err, ctx.Err())
	}
}

// 命令退了，它留下的后台程序还握着输出：不能一直等它。
func TestCommandInheritedPipe(t *testing.T) {
	c := `sleep 20 & echo $! > "$1"; echo done`
	pid := t.TempDir() + "/pid"
	timed(t, 2*time.Second, func() error {
		_, err := Run(context.Background(), "sh", []string{"-c", c, "x", pid}, nil)
		return err
	})
	b, _ := os.ReadFile(pid)
	exec.Command("kill", strings.TrimSpace(string(b))).Run()
}

// 结束一次命令后允许马上切换任务目录。第一份信箱没有控制请求，
// 旁听至少经过一个轮询周期，由调用方结束。第二份必须能打断命令。
// -race 同时核对目录切换和上一次扫描之间的同步。
func TestWaitingFinishesTheLastInboxScan(t *testing.T) {
	before, role, dir, paused := root, Role, Dir, PausedPoll
	defer func() { root, Role, Dir, PausedPoll = before, role, dir, paused }()
	Role, PausedPoll = "judge", false
	first, second := t.TempDir()+"/", t.TempDir()+"/"
	for _, d := range []string{first, second} {
		Must(os.Mkdir(d+"in", 0700))
	}
	Must(os.WriteFile(second+"in/pause.json", JSON(Message{Op: "pause"}), 0600))
	next, err := os.OpenRoot(second)
	Must(err)
	defer next.Close()
	Dir, root = first, nil
	ctx, finish := waiting(context.Background(), 5*time.Second, "first")
	select {
	case <-ctx.Done():
		finish()
		t.Fatal("空信箱打断了命令", ctx.Err())
	case <-time.After(250 * time.Millisecond):
	}
	finish()
	root, Dir = next, second
	if WaitingFor() != "" || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("上一条命令没有结束")
	}
	ctx, finish = waiting(context.Background(), 3*time.Second, "second")
	defer finish()
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("没读到新目录的暂停请求", ctx.Err())
	}
}
