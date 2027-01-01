package hook

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

type Exit struct {
	Code   int
	Reason string
}

func (e Exit) Error() string { return e.Reason }

type wake struct {
	Gen         task.Generation
	Find        bool
	FindStarted int64 `json:",omitempty"`
	Phase       string
	Born        int64  `json:",omitempty"`
	Boot        string `json:",omitempty"`
	Exit
}

func readWake() wake {
	var w wake
	task.Read(task.Dir+"wake.json", &w)
	return w
}

func ownsWake(lock *os.File) bool {
	if !task.Current() {
		return false
	}
	info, err := lock.Stat()
	task.Must(err)
	current, err := task.Stat(task.Dir + "wake.lock")
	if os.IsNotExist(err) {
		return false
	}
	task.Must(err)
	return os.SameFile(info, current)
}

func (w *wake) finish(lock *os.File, phase string, result Exit) {
	w.Phase, w.Exit = phase, result
	committed := task.SaveIf(task.Dir+"wake.json", w, func() bool {
		if !ownsWake(lock) {
			return false
		}
		var old wake
		return task.ReadJSON(task.Dir+"wake.json", &old) == nil && w.Gen.Matches(old.Gen) && old.Phase == "starting"
	})
	if committed {
		return
	}
	// 子进程可能已经交回结论，随后才以非零状态退出。
	var saved wake
	err := task.ReadJSON(task.Dir+"wake.json", &saved)
	if err == nil && w.Gen.Matches(saved.Gen) {
		switch saved.Phase {
		case "ready", "failed", "held", "closed":
			*w = saved
			return
		}
	}
	why := "叫醒登记或锁已变，未提交结果"
	if !task.Current() {
		why = "原任务目录已不存在或已换：" + task.Dir
	}
	if err != nil && !os.IsNotExist(err) {
		why += "：" + err.Error()
	}
	if result.Reason != "" {
		why = result.Reason + "，" + why
	}
	w.Phase, w.Exit = "failed", Exit{1, why}
	if task.Role == "wake" {
		// 不能覆盖接手者的登记，仍可通过继承的输出文件留下这次失败的原因。
		fmt.Fprintln(os.Stderr, why)
	}
}

func wakeCrash(reason string) Exit {
	return Exit{1, reason + "，进程输出见 " + task.Dir + "wake.out"}
}

// 锁随子进程走，投信者退出也不会放开。自动叫醒只搭已有的这一趟，
// 明确的找回还要办退场和重试，必须等上一趟交还现场。
func startWake(w wake, previous task.Generation) wake {
	find := w.Find
	var end time.Time
	if find {
		end = time.Now().Add(task.WakeWait())
	}
	lock, err := proc.Lock(task.Dir+"wake.lock", end)
	if !find && errors.Is(err, unix.EWOULDBLOCK) {
		// 持锁人可能还没发布新代号，不能拿上一趟的结论答这次投递。
		if w := readWake(); previous.Matches(w.Gen) || (w.Phase == "starting" && !w.Find) {
			return w
		}
		return wake{}
	}
	task.Check(err)
	defer lock.Close()
	if previous != "" {
		// 拿得到锁，上一趟已经结束。只有它本人留下的结论才算，不能一直等死掉的进程。
		if old := readWake(); previous.Matches(old.Gen) {
			if old.Phase == "starting" {
				old.finish(lock, "failed", wakeCrash("叫醒进程已退出，未确认结果"))
			}
			return old
		}
	}
	if !find && proc.Registration().Alive() {
		return wake{}
	}
	w.Gen.Next(nil, func(gen task.Generation) {
		w.Gen = gen
		w.Phase = "starting"
		if !task.SaveIf(task.Dir+"wake.json", w, func() bool { return ownsWake(lock) }) {
			task.Check(errors.New("叫醒锁已变，未能登记"))
		}
	})
	log, err := proc.WakeLog()
	if err != nil {
		w.finish(lock, "failed", Exit{1, err.Error()})
		return w
	}
	defer log.Close()
	task.Point("wake")
	cmd, err := task.Launch(context.Background(), task.Self, []string{"--wake", task.ID, string(w.Gen)}, func(c *exec.Cmd) {
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		c.ExtraFiles = []*os.File{lock}
		c.Stdout, c.Stderr = log, log
	}, (*exec.Cmd).Start)
	if err != nil {
		w.finish(lock, "failed", Exit{1, err.Error()})
		return w
	}
	if !find {
		return w
	}
	select {
	case err := <-cmd.Done:
		if err != nil {
			w.finish(lock, "failed", wakeCrash("找回进程退出："+err.Error()))
			return w
		}
	case <-time.After(task.WakeWait()):
		why := fmt.Sprintf("等待找回超过 %s，尚未确认结果", task.WakeWait())
		if phase := proc.OldJudgePhase(); phase != "" {
			why += "（旧裁判最后停在：" + phase + "）"
		}
		task.Check(errors.New(why))
	}
	result := readWake()
	if !w.Gen.Matches(result.Gen) || (result.Phase != "ready" && result.Phase != "failed") || (result.Phase == "failed" && result.Code == 0) {
		if !task.Current() {
			task.Check(fmt.Errorf("原任务目录已不存在或已换：%s", task.Dir))
		}
		task.Check(wakeCrash("未收到本次找回结果"))
	}
	return result
}

func Find(born int64, boot string) {
	start := task.Now()
	w := startWake(wake{Find: true, Born: born, Boot: boot, FindStarted: start}, "")
	if why := proc.StopStatus(start); why != "" {
		panic(Exit{4, why})
	}
	if w.Code != 0 {
		panic(w.Exit)
	}
	if w.Reason != "" {
		fmt.Fprintln(os.Stderr, w.Reason)
	}
}

func RunWake(gen task.Generation, find func(born int64, boot string, started int64) string) {
	lock := os.NewFile(3, "wake.lock")
	defer lock.Close()
	unix.CloseOnExec(3)
	w := readWake()
	if !ownsWake(lock) || !w.Gen.Matches(gen) || w.Phase != "starting" {
		return
	}
	spec := task.OptionalSpec()
	task.Config.Name, task.Config.MS = spec.Name, spec.MS
	limit := task.WakeWait()
	stop := make(chan struct{})
	task.SetParentGone((<-chan struct{})(stop))
	done := make(chan wake, 1)
	go func(work wake) { done <- work.run(find) }(w)
	select {
	case result := <-done:
		w.finish(lock, result.Phase, result.Exit)
	case <-time.After(limit):
		// 通知只读查询收完组再走；开关格命令不受取消影响，也不陪它等。
		close(stop)
		select {
		case <-done:
		case <-time.After(task.ExitWait):
		}
		why := fmt.Sprintf("叫醒等了 %s，尚未确认结果", limit)
		if phase := proc.OldJudgePhase(); phase != "" {
			why += "（旧裁判最后停在：" + phase + "）"
		}
		w.finish(lock, "failed", Exit{1, why})
	}
}

func (w wake) run(find func(born int64, boot string, started int64) string) (out wake) {
	defer func() {
		if e := recover(); e != nil {
			out.Phase = "failed"
			switch cause := e.(type) {
			case Exit:
				out.Exit = cause
			case task.Unclear:
				out.Exit = Exit{1, cause.Error()}
			default:
				fmt.Fprintf(os.Stderr, "叫醒 %s：%v\n%s", w.Gen, e, debug.Stack())
				out.Exit = wakeCrash(fmt.Sprint(e))
			}
		}
	}()
	out.Phase = "ready"
	if w.Find {
		task.Check(task.CheckInstance(false))
		task.LoadSpec()
		if w.FindStarted == 0 { // Wake registered by an older caller.
			w.FindStarted = task.Now()
		}
		out.Reason = find(w.Born, w.Boot, w.FindStarted)
		return out
	}
	if !(&host.Host{}).Wake(false) {
		out.Phase = "closed"
		return out
	}
	var failure proc.Failure
	if task.Read(task.Dir+"failure.json", &failure) && failure.Held {
		out.Phase, out.Reason = "held", failure.String()
		return out
	}
	proc.WaitReady(nil)
	return out
}

// 等的是原信被处理。父进程登记只能阻止重复启动，不能替收件人答复。
type Delivery struct {
	Stop    bool
	run     <-chan error
	gen     task.Generation
	next    time.Time
	waiting string
	last    error
}

// 上一趟叫醒可能正拿着 wake.lock 等 Rex。停止直接交给专用父进程，
// 它拿到 run.lock 后还会复核原件，不能在停止已经办完时接着干活。
func (d *Delivery) stop() {
	if d.run != nil {
		select {
		case err := <-d.run:
			d.run = nil
			task.Check(err)
		default:
			return
		}
	}
	var r proc.RunRecord
	if task.Try(func() { r = proc.Registration() }) == nil && r.Alive() {
		return
	}
	d.run = host.StartStop()
}

const PaneClosed = "飞轮窗格已关闭"

func (d *Delivery) Check() (string, error) {
	if d.waiting != "" || time.Now().Before(d.next) {
		return d.waiting, d.last
	}
	d.next = time.Now().Add(100 * time.Millisecond)
	err := task.Try(func() {
		if d.Stop {
			d.stop()
			d.last = nil
			return
		}
		if d.gen == "" && proc.Registration().Alive() {
			d.last = nil
			return
		}
		w := startWake(wake{}, d.gen)
		d.gen = w.Gen
		switch w.Phase {
		case "ready":
			d.gen, d.last = "", nil
		case "held":
			d.waiting, d.last = w.Reason, nil
		case "closed":
			d.waiting, d.last = PaneClosed, nil
		case "failed":
			task.Check(w.Exit)
		}
	})
	if err != nil {
		// 只重试叫醒，不重投原信。下一趟有结论前保留最近一次失败的原因。
		d.gen, d.last = "", err
		d.next = time.Now().Add(time.Second)
	}
	return d.waiting, d.last
}
