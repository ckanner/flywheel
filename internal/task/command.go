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
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	defaultPollMS   = 1000
	defaultGraceMS  = 60000
	defaultLostMS   = 60000
	defaultHookMS   = 10000
	defaultJudgeMS  = 600000
	defaultRunMS    = 5000
	defaultOrphanMS = 30000
	defaultReadyMS  = 10000
	defaultWakeMS   = 120000
	defaultSeatMS   = 30000
	defaultGitMS    = 30000
	defaultRexMS    = 8000
	defaultQuietMS  = 5000
	defaultReopen   = 5
)

func ReopenLimit() int {
	if Config.Reopen <= 0 {
		return defaultReopen
	}
	return Config.Reopen
}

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
func RefreshWait() time.Duration        { return commandWait(Config.MS.Refresh, 60000) }
func OrphanWait() time.Duration         { return commandWait(Config.MS.Orphan, defaultOrphanMS) }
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
	blocks [][]byte
	left   int
	cancel context.CancelFunc
}

// os/exec 从管道复制时走 ReadFrom。直接 Write 的调用也共用这份限额，
// 但能在写入前判定整次写入超限，拒收这一整段。
func (w *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > w.left {
		return 0, w.overflow()
	}
	n, err := w.ReadFrom(bytes.NewReader(p))
	return int(n), err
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

// 长扫描和外部命令按相同的间隔让出控制权。放下的是整个观察，不能使用已读的一半。
func ScanCheckpoint() func() { return scanCheckpoint(false) }

// 继续本身也可能要核对长记录；不要让信箱里自己的请求打断这一眼。
func ResumeCheckpoint() func() { return scanCheckpoint(true) }

func scanCheckpoint(resuming bool) func() {
	last := time.Now()
	return func() {
		if time.Since(last) < 100*time.Millisecond {
			return
		}
		if Orphaned() || controlPending(context.Background(), Dir+"in/", PausedPoll && !resuming, resuming) {
			Check(context.Canceled)
		}
		last = time.Now()
	}
}

func ControlPending(inbox string, paused bool) bool {
	return controlPending(context.Background(), inbox, paused, false)
}
func controlPending(ctx context.Context, inbox string, paused, resuming bool) bool {
	files, err := ReadDir(inbox)
	if err != nil {
		return false
	}
	for _, f := range files {
		if ctx.Err() != nil {
			return false
		}
		var m Message
		if !strings.HasSuffix(f.Name(), ".json") || ReadJSON(inbox+f.Name(), &m) != nil || m.Launch != 0 {
			continue
		}
		switch m.Op {
		case "stop", "pause":
			return true
		case "resume":
			if !resuming {
				return true
			}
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
			if controlPending(ctx, inbox, paused, false) {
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
		// 在这一代任务中截取信箱和父进程。返回前收完最后一眼，
		// 不能让上一条命令的旁听协程继续读下一件事的目录。
		inbox, paused, gone := Dir+"in/", PausedPoll, ParentGone()
		var watcher sync.WaitGroup
		watcher.Go(func() { interrupt(ctx, cancel, inbox, paused, gone) })
		return ctx, func() {
			cancel()
			watcher.Wait()
			command.Store("")
		}
	}
	if gone := ParentGone(); gone != nil {
		go func() {
			select {
			case <-ctx.Done():
			case <-gone:
				cancel()
			}
		}()
	}
	return ctx, cancel
}

// 命令可能已经生效，等待者离开后仍要让它写完回执。
func Change(ctx context.Context, wait time.Duration, name string, args []string, setup func(*exec.Cmd), path string, gen Generation, action string) ([]byte, error) {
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
	// 先把可能已发出和根本没调用区分开。回执锁从父进程传给命令，中途失联仍可核对。
	marker := gen.RexChange()
	change := PaneChange{Action: action}
	Save(marker, change)
	cmd, err := Launch(context.Background(), name, args, func(c *exec.Cmd) {
		setup(c)
		c.Stderr = diag
	}, (*exec.Cmd).Start)
	if err != nil {
		Remove(marker)
		return nil, err
	}
	change.Record = Lookup(cmd.PID)
	if change.Born != 0 {
		Save(marker, change)
	}
	select {
	case err := <-cmd.Done:
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			Remove(marker)
		}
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
	// The stage already has a registered process group. In particular, do
	// not detach git while it is materializing a historical candidate.
	if Role == "stage" {
		out, diag := boundedOutput{left: 32 << 20, cancel: cancel}, boundedOutput{left: 64 << 10, cancel: cancel}
		c := exec.CommandContext(ctx, name, args...)
		c.Stdout, c.Stderr, c.WaitDelay = &out, &diag, time.Second
		if setup != nil {
			setup(c)
		}
		if err := c.Run(); err != nil {
			return nil, fmt.Errorf("%s %w %s", name, err, string(diag.bytes()))
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return out.bytes(), nil
	}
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

// 子进程退出后，后代仍可能握着管道的写端。不再等它时把同组后代一起收掉。
func Run(ctx context.Context, name string, args []string, setup func(*exec.Cmd)) ([]byte, error) {
	return runGroup(ctx, name, args, setup, nil, nil)
}

// RunForExit is for standalone checks, before a task has a registered
// worker. A command exit code is data. A failed start, interrupted read,
// timeout or failure to drain the command group remains an error.
func RunForExit(ctx context.Context, name string, args []string, setup func(*exec.Cmd)) (int, error) {
	exit := 0
	_, err := runGroup(ctx, name, args, setup, &exit, nil)
	if err != nil {
		return -1, err
	}
	return exit, nil
}

// ServePreview returns only after the process group has an identity. The
// caller closes it exactly once and waits for descendants before cleaning
// the disposable application directory.
func ServePreview(ctx context.Context, name string, args []string, setup func(*exec.Cmd)) (Record, func() error, error) {
	life, cancel := context.WithCancel(ctx)
	started := make(chan Record, 1)
	done := make(chan error, 1)
	go func() {
		defer func() {
			if v := recover(); v != nil {
				done <- fmt.Errorf("无法启动预览 %v", v)
			}
		}()
		_, err := runGroup(life, name, args, setup, nil, started)
		done <- err
	}()
	select {
	case err := <-done:
		cancel()
		if err == nil {
			err = errors.New("应用提前退出")
		}
		return Record{}, nil, err
	case r := <-started:
		return r, func() error { cancel(); return <-done }, nil
	}
}

func runGroup(ctx context.Context, name string, args []string, setup func(*exec.Cmd), status *int, started chan<- Record) ([]byte, error) {
	callerCtx := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out, diag := boundedOutput{left: 32 << 20, cancel: cancel}, boundedOutput{left: 64 << 10, cancel: cancel}
	var leader Record
	var ticket string
	cmd, err := Launch(ctx, name, args, func(c *exec.Cmd) {
		c.Stdout, c.Stderr = &out, &diag
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if setup != nil {
			setup(c)
		}
	}, func(c *exec.Cmd) error {
		path, read, write, err := gateQuery(c)
		if err != nil {
			return err
		}
		if write != nil {
			defer write.Close()
			defer read.Close()
		}
		if err := c.Start(); err != nil {
			return err
		}
		// 此时还没开始 Wait，即便命令已经退出成僵尸，号也一定还是它的。
		var lerr error
		leader, lerr = lookup(c.Process.Pid, true)
		if lerr != nil || leader.Born == 0 {
			killErr := unix.Kill(-c.Process.Pid, unix.SIGKILL)
			if killErr == unix.ESRCH {
				killErr = nil
			}
			if killErr == nil {
				_ = c.Wait()
			} else {
				killErr = fmt.Errorf("组 %d：%w", c.Process.Pid, killErr)
			}
			if lerr == nil {
				lerr = fmt.Errorf("无法核对进程 %d", c.Process.Pid)
			}
			return errors.Join(lerr, killErr)
		}
		if write != nil {
			if err := admitQuery(path, leader, write); err != nil {
				write.Close()
				_ = c.Wait()
				return err
			}
			ticket = path
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s：%w", name, err)
	}
	if started != nil {
		started <- leader
	}
	var drainErr error
	waited := false
	select {
	case err = <-cmd.Done:
		waited = true
		end := time.Now().Add(ExitWait)
		if err != nil || out.left < 0 || diag.left < 0 || ctx.Err() != nil {
			drainErr = leader.drain(end)
		} else if unix.Kill(-leader.PID, 0) != unix.ESRCH {
			// 自己正常退出、没发过信号：对整组问一次，避免漏掉刚生的孩子。
			drainErr = leader.drain(end)
		}
	case <-ctx.Done():
		// 不等 Wait 永远卡住（如发信号被拒），从不再等这一刻起有期限地收组。
		end := time.Now().Add(ExitWait)
		drainErr = leader.drain(end)
		if drainErr == nil {
			select {
			case err = <-cmd.Done:
				waited = true
			case <-time.After(max(0, time.Until(end))):
			}
		} else {
			select {
			case err = <-cmd.Done:
				waited = true
			default:
			}
		}
	}
	if ticket != "" && drainErr == nil && waited {
		if e := Unlink(ticket); e != nil && !os.IsNotExist(e) {
			drainErr = e
		}
	}
	if !waited {
		// Wait 没回来时复制输出的协程可能还在写，不碰缓冲和 left。
		if err = errors.Join(callerCtx.Err(), drainErr); err == nil {
			err = fmt.Errorf("等待组长 %d 退出超时", leader.PID)
		}
		return nil, fmt.Errorf("%s：%w", name, err)
	}
	if status != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() >= 0 {
			*status = exit.ExitCode()
			err = nil
		}
	}
	var parts []error
	if out.left < 0 || diag.left < 0 {
		parts = append(parts, errors.New("命令输出超限"))
	}
	if err != nil {
		var exit *exec.ExitError
		ws, isWait := syscall.WaitStatus(0), false
		if ctx.Err() != nil && errors.As(err, &exit) {
			ws, isWait = exit.Sys().(syscall.WaitStatus)
		}
		// 自己发 SIGKILL 收掉的，不当成命令本身失败的原因。
		if !(isWait && ws.Signaled() && ws.Signal() == unix.SIGKILL) {
			parts = append(parts, err)
		}
	}
	if callerCtx.Err() != nil && !errors.Is(err, callerCtx.Err()) && !(started != nil && callerCtx.Err() == context.Canceled) {
		parts = append(parts, callerCtx.Err())
	}
	if drainErr != nil {
		parts = append(parts, drainErr)
	}
	if err = errors.Join(parts...); err != nil {
		return nil, fmt.Errorf("%s：%w %s", name, err, strings.TrimSpace(string(diag.bytes())))
	}
	return out.bytes(), nil
}

func (w *boundedOutput) overflow() error {
	w.left = -1
	w.cancel()
	return errors.New("输出超限")
}

// 直接读进新块，不反复搬动已有的输出。最后多探一个字节，区分刚好写满和超限。
// 块从 4 KiB 增到 256 KiB，小命令不预留整份上限。
func (w *boundedOutput) ReadFrom(r io.Reader) (int64, error) {
	if w.left < 0 {
		return 0, w.overflow()
	}
	var total int64
	for {
		i := len(w.blocks) - 1
		if i < 0 || len(w.blocks[i]) == cap(w.blocks[i]) {
			i++
			size := min(4096<<min(i, 6), w.left+1)
			w.blocks = append(w.blocks, make([]byte, 0, size))
		}
		b := w.blocks[i]
		n, err := r.Read(b[len(b):cap(b)])
		total += int64(n)
		if n > w.left {
			return total, w.overflow()
		}
		w.blocks[i] = b[:len(b)+n]
		w.left -= n
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return total, err
		}
	}
}

// 只在取结果时合并。超限和超时都不取标准输出。
func (w *boundedOutput) bytes() []byte {
	if len(w.blocks) == 0 || len(w.blocks[0]) == 0 {
		return nil
	}
	if len(w.blocks) == 1 {
		return w.blocks[0]
	}
	return bytes.Join(w.blocks, nil)
}
