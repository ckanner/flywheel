package task

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	defaultPollMS  = 1000
	defaultGraceMS = 60000
	defaultLostMS  = 60000
	defaultHookMS  = 10000
	defaultJudgeMS = 600000
	defaultRunMS   = 5000
	defaultReadyMS = 10000
	defaultWakeMS  = 120000
	defaultSeatMS  = 30000
	defaultGitMS   = 30000
	defaultRexMS   = 8000
	defaultQuietMS = 5000
)

func commandWait(ms, fallback int) time.Duration {
	if ms <= 0 || ms > int((1<<63-1)/time.Millisecond) {
		ms = fallback
	}
	return time.Duration(ms) * time.Millisecond
}

func (s Spec) JobWait(fallback time.Duration) time.Duration {
	return commandWait(s.MS.Job, int(fallback.Milliseconds()))
}

func (s Spec) StartupWait(fallback time.Duration) time.Duration {
	return commandWait(s.MS.Startup, int(fallback.Milliseconds()))
}

func (s Spec) JudgeWait() time.Duration { return commandWait(s.MS.Judge, defaultJudgeMS) }
func RunWait() time.Duration            { return commandWait(Config.MS.Run, defaultRunMS) }
func ReadyWait() time.Duration          { return commandWait(Config.MS.Ready, defaultReadyMS) }
func WakeWait() time.Duration           { return commandWait(Config.MS.Wake, defaultWakeMS) }
func PollWait() time.Duration           { return commandWait(Config.MS.Poll, defaultPollMS) }
func GraceWait() time.Duration          { return commandWait(Config.MS.Grace, defaultGraceMS) }
func LostWait() time.Duration           { return commandWait(Config.MS.Lost, defaultLostMS) }
func HookWait() time.Duration           { return commandWait(Config.MS.Hook, defaultHookMS) }
func SeatWait() time.Duration           { return commandWait(Config.MS.Seat, defaultSeatMS) }
func RexWait() time.Duration            { return commandWait(Config.MS.Rex, defaultRexMS) }
func QuietWait() time.Duration          { return commandWait(Config.MS.Quiet, defaultQuietMS) }

type boundedOutput struct {
	buf    bytes.Buffer
	left   int
	cancel context.CancelFunc
}

func (w *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > w.left {
		w.left = -1
		w.cancel()
		return 0, errors.New("输出超限")
	}
	w.left -= len(p)
	return w.buf.Write(p)
}

var parentGone atomic.Value
var command atomic.Value

func SetParentGone(gone <-chan struct{}) { parentGone.Store(gone) }

func ParentGone() <-chan struct{} {
	gone, _ := parentGone.Load().(<-chan struct{})
	return gone
}

func Orphaned() bool {
	select {
	case <-ParentGone():
		return true
	default:
		return false
	}
}

func WaitingFor() string {
	name, _ := command.Load().(string)
	return name
}

// 只在裁判主循环设置，旁听协程拿走当次扫描的值。
var PausedPoll bool

func ControlPending(inbox string, paused bool) bool {
	files, err := ReadDir(inbox)
	if err != nil {
		return false
	}
	for _, f := range files {
		var m Message
		if !strings.HasSuffix(f.Name(), ".json") || ReadJSON(inbox+f.Name(), &m) != nil || m.Launch != 0 {
			continue
		}
		switch m.Op {
		case "stop", "pause", "resume":
			return true
		case "merge", "ack", "rework", "answer", "decide", "contract", "quota":
			// 暂停时可直接答复。平常交付请求自己也要跑 Git，不能打断自己。
			if paused {
				return true
			}
		}
	}
	return false
}

// 就绪询问由裁判单独答复。这里只中断等待，控制请求仍归主循环处理。
func interrupt(ctx context.Context, cancel context.CancelFunc, inbox string, paused bool, gone <-chan struct{}) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-gone:
			cancel()
			return
		case <-ticker.C:
			if ControlPending(inbox, paused) {
				cancel()
				return
			}
		}
	}
}

func waiting(ctx context.Context, wait time.Duration, name string) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	if Role == "judge" {
		command.Store(name)
		// 旁听协程可能晚于命令退出，始终听启动它的那一代父进程。
		go interrupt(ctx, cancel, Dir+"in/", PausedPoll, ParentGone())
		return ctx, func() {
			cancel()
			command.Store("")
		}
	}
	return ctx, cancel
}

// 命令可能已经生效，等待者离开后仍要让它写完回执。
func Change(ctx context.Context, wait time.Duration, name string, args []string, setup func(*exec.Cmd), path string) ([]byte, error) {
	if Orphaned() {
		return nil, context.Canceled
	}
	ctx, cancel := waiting(ctx, wait, "Rex")
	defer cancel()
	start := time.Now()
	// 调用者退出也不能断掉 Rex 的标准错误。重试另写一份，保留先前的诊断，每代最多留三份。
	dir := filepath.Dir(path)
	if entries, err := ReadDir(dir); err == nil {
		var old []string
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".stderr") {
				old = append(old, e.Name())
			}
		}
		if len(old) >= 3 {
			slices.Sort(old)
			for _, name := range old[:len(old)-2] {
				Unlink(dir + "/" + name)
			}
		}
	}
	diag, err := OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	defer diag.Close()
	cmd, err := Launch(context.Background(), name, args, func(c *exec.Cmd) {
		setup(c)
		c.Stderr = diag
	}, (*exec.Cmd).Start)
	if err != nil {
		return nil, err
	}
	select {
	case err := <-cmd.Done:
		b := make([]byte, 64<<10)
		n, e := diag.ReadAt(b, 0)
		if n == 0 && e == io.EOF && err == nil {
			Unlink(path)
		}
		if why := strings.TrimSpace(string(b[:n])); err != nil && why != "" {
			err = fmt.Errorf("%w：%s", err, why)
		}
		return nil, err
	case <-ctx.Done():
		return nil, fmt.Errorf("等了 %s，结果未知（输出见 %s）：%w", time.Since(start).Round(time.Millisecond), path, ctx.Err())
	}
}

func Sync(ctx context.Context, wait time.Duration, name string, args []string, setup func(*exec.Cmd)) ([]byte, error) {
	start := time.Now()
	ctx, cancel := waiting(ctx, wait, name)
	defer cancel()
	b, err := Run(ctx, name, args, setup)
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("超时，耗时 %s：%w", time.Since(start).Round(time.Millisecond), err)
	}
	return b, err
}

type Command struct {
	PID  int
	Done <-chan error
}

// 进程只有一个等待者。调用方负责决定期限、输出去向和取消时该收哪一组。
func Launch(ctx context.Context, name string, args []string, setup func(*exec.Cmd), start func(*exec.Cmd) error) (Command, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 150 * time.Millisecond
	setup(cmd)
	if root != nil && !Current() {
		return Command{}, fmt.Errorf("原任务目录已不存在或已换：%s", Dir)
	}
	if err := start(cmd); err != nil {
		return Command{}, err
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
		close(done)
	}()
	return Command{cmd.Process.Pid, done}, nil
}

// 子进程退出后，后代仍可能握着管道的写端。
func Run(ctx context.Context, name string, args []string, setup func(*exec.Cmd)) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out, diag := boundedOutput{left: 32 << 20, cancel: cancel}, boundedOutput{left: 64 << 10, cancel: cancel}
	cmd, err := Launch(ctx, name, args, func(c *exec.Cmd) {
		c.Stdout, c.Stderr = &out, &diag
		if setup != nil {
			setup(c)
		}
	}, (*exec.Cmd).Start)
	if err == nil {
		err = <-cmd.Done
	}
	switch {
	case out.left < 0 || diag.left < 0:
		err = errors.New("命令输出超限")
	case ctx.Err() != nil:
		err = ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("%s：%w %s", name, err, strings.TrimSpace(diag.buf.String()))
	}
	return out.buf.Bytes(), nil
}
