package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

type JobRun struct {
	Kind, Key, Out string
	judgeGen, path string
	cancel         chan time.Time
	done           chan struct{}
	success        bool
	writeFail      bool
	failure        error
	cleanup        atomic.Pointer[error]
}

// 只有后台协程追加错误。Stop 可能在输出落盘前到期，已经查明的原因要立即可读。
func (j *JobRun) noteCleanup(err error) {
	if err == nil {
		return
	}
	if prev := j.cleanup.Load(); prev != nil {
		err = errors.Join(*prev, err)
	}
	j.cleanup.Store(&err)
}

func currentJudgeGen() string {
	var judge Judge
	path := task.Dir + "judge.json"
	task.Check(task.ReadJSON(path, &judge))
	if !judge.Gen.Valid() || judge.Record != Self() {
		task.Check(fmt.Errorf("%s：裁判身份已变", path))
	}
	return string(judge.Gen)
}

// 先留下启动意图，再把等待和收尾交给同一个后台执行者。
func Start(kind string, cmd []string, dir, out string, env []string, key ...string) *JobRun {
	r := JobRecord{Gen: task.Token(), JudgeGen: currentJudgeGen(), Kind: kind, Key: strings.Join(key, "/"), Out: out, Phase: "planned"}
	task.Save(r.path(), r)
	j := &JobRun{
		Kind: kind, Key: r.Key, Out: out, judgeGen: r.JudgeGen, path: r.path(),
		cancel: make(chan time.Time, 1), done: make(chan struct{}),
	}
	wait := task.HookWait()
	go func() {
		defer close(j.done)
		if err := Protect(func() { j.run(r, cmd, dir, env, wait) }); err != nil {
			j.noteCleanup(fmt.Errorf("%s：%w", r.path(), err))
		}
	}()
	return j
}

func (j *JobRun) run(r JobRecord, cmd []string, dir string, env []string, wait time.Duration) {
	input, stop, err := os.Pipe()
	task.Must(err)
	defer input.Close()
	defer stop.Close()
	reader, output, err := os.Pipe()
	task.Must(err)
	defer output.Close()
	save := capture(reader, r.Out+"/command.out")
	end := time.Now().Add(ExitWait)
	var c task.Command
	defer func() {
		input.Close()
		output.Close()
		stop.Close()
		if end.IsZero() {
			end = time.Now().Add(ExitWait)
		}
		ok, reason, phase, _ := cleanJob(r.path(), &r, end, j.noteCleanup)
		j.finishLeader(c, end)
		save()
		j.success = ok && j.failure == nil && j.cleanup.Load() == nil
		// 到这里组已核空，输出也已交清。队列只保留没成功的那几份。
		if j.success && j.Kind == "queue" && filepath.Dir(j.Out) == task.Dir+"queue" && task.ValidInstance(filepath.Base(j.Out)) {
			_ = task.RemoveAll(j.Out)
		}
		if !ok && j.failure == nil && j.cleanup.Load() == nil {
			if phase == "running" {
				if last := LastLine(r.Out + "/worker.out"); last != "" {
					j.failure = fmt.Errorf("%s 登记未写完：%s（输出在 %s/worker.out）", r.Kind, last, r.Out)
				}
			}
			if j.failure == nil {
				why := ""
				if reason != "" {
					why = "（" + reason + "）"
				}
				if r.Kind == "queue" {
					j.failure = fmt.Errorf("queue 排队未成功%s，输出在 %s/command.out", why, r.Out)
				} else {
					j.failure = fmt.Errorf("%s 命令未成功%s，输出在 %s/command.out", r.Kind, why, r.Out)
				}
			}
		}
		if j.failure != nil && strings.Contains(j.failure.Error(), WriteFailPrefix) {
			j.writeFail = true
		}
	}()
	select {
	case end = <-j.cancel:
		return
	default:
	}
	lock, err := Lock(task.Dir+"jobs.lock", end)
	if err != nil {
		j.failure = err
		return
	}
	defer lock.Close()
	got, err := r.current()
	if err != nil {
		j.failure = err
		return
	}
	if got != r {
		j.failure = fmt.Errorf("%s：预登记失效", r.path())
		return
	}
	select {
	case end = <-j.cancel:
		return
	default:
	}
	args := append([]string{r.Gen, r.JudgeGen, r.Kind, r.Key}, cmd...)
	registerBy := time.Now().Add(task.Config.JobWait(JobRegistrationWait))
	c, err = r.spawn(lock, input, output, args, dir, env, (*exec.Cmd).Start)
	output.Close()
	input.Close()
	if err != nil {
		j.failure = err
		return
	}
	end, j.failure = j.wait(&r, &c, stop, registerBy, wait)
}

// 命令可能在两眼之间已经跑完。组长退出也可能是正常收组，只按最后的登记判断。
func (r JobRecord) startupFailure() error {
	got, err := r.current()
	if err != nil {
		return err
	}
	switch got.Phase {
	case "leader", "ready":
		if last := LastLine(r.Out + "/job.out"); last != "" {
			return fmt.Errorf("%s 组长在启动完成前退出：%s（输出在 %s/job.out）", r.Kind, last, r.Out)
		}
		return fmt.Errorf("%s 组长在启动完成前退出，输出在 %s/job.out", r.Kind, r.Out)
	case "worker":
		if last := LastLine(r.Out + "/worker.out"); last != "" {
			return fmt.Errorf("%s worker 未登记为运行中：%s（输出在 %s/worker.out）", r.Kind, last, r.Out)
		}
		return fmt.Errorf("%s worker 未登记为运行中，输出在 %s/worker.out", r.Kind, r.Out)
	}
	return nil
}

// 登记期限只管到启动完成。确认进入 running 后，仅排队命令保留执行期限。
func (j *JobRun) wait(r *JobRecord, c *task.Command, stop *os.File, end time.Time, wait time.Duration) (time.Time, error) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	released := false
	for {
		select {
		case cancel := <-j.cancel:
			return cancel, nil
		case <-c.Done:
			c.Done = nil // already reaped, even if registration failed
			return time.Time{}, r.startupFailure()
		case <-ticker.C:
		}
		got, err := r.current()
		if err != nil {
			return time.Time{}, err
		}
		*r = got
		switch r.Phase {
		case "running", "success", "failed":
			ticker.Stop()
			var timeout <-chan time.Time
			if r.Kind == "queue" {
				timer := time.NewTimer(wait)
				defer timer.Stop()
				timeout = timer.C
			}
			select {
			case cancel := <-j.cancel:
				return cancel, nil
			case <-c.Done:
				c.Done = nil
				return time.Time{}, nil
			case <-timeout:
				return time.Time{}, fmt.Errorf("queue 排队超时（%s），输出在 %s/command.out", wait, r.Out)
			}
		}
		if !time.Now().Before(end) {
			if f, err := Lock(task.Dir+"jobs.lock", time.Time{}); err == nil {
				f.Close()
			} else if errors.Is(err, unix.EWOULDBLOCK) {
				return time.Time{}, fmt.Errorf("%s %s：等待锁 %sjobs.lock 超时（%s）", r.Kind, r.path(), task.Dir, r.Phase)
			}
			return time.Time{}, fmt.Errorf("%s %s：等待组长 %d 或 worker 登记超时（%s）", r.Kind, r.path(), c.PID, r.Phase)
		}
		if r.Phase == "ready" && !released {
			task.Point("release")
			if _, err := stop.Write([]byte{1}); err != nil {
				return time.Time{}, err
			}
			released = true
		}
	}
}

func (j *JobRun) Matches(key ...string) bool {
	return j.Key == strings.Join(key, "/")
}

func (j *JobRun) Done() bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}

func (j *JobRun) WriteFailed() bool {
	return j.writeFail
}

func (j *JobRun) Result() (bool, error) {
	if !j.Done() {
		return false, errors.New("任务还没有结束")
	}
	if j.judgeGen != currentJudgeGen() {
		task.Check(fmt.Errorf("%sjudge.json：执行结果属于旧裁判", task.Dir))
	}
	return j.success, j.failure
}

// PendingCleanup means Stop reached its deadline before the worker
// published a cleanup error. It grants no access to the command result.
type PendingCleanup struct {
	timeout error
	job     *JobRun
}

func (p *PendingCleanup) Error() string { return p.timeout.Error() }
func (p *PendingCleanup) Unwrap() error { return p.timeout }

// Poll returns the first available cleanup report without waiting. Read
// done first so observing completion also observes the final error store.
func (p *PendingCleanup) Poll() (bool, error) {
	done := p.job.Done()
	if cause := p.job.cleanup.Load(); cause != nil {
		return true, *cause
	}
	return done, nil
}

func (j *JobRun) Stop(end time.Time) error {
	var timeout error
	if !j.Done() {
		task.Point("cancel")
		// 清组用完期限也要留出回传具体错误和收尾输出的时间。
		reserve := min(150*time.Millisecond, max(0, time.Until(end)/5))
		select {
		case j.cancel <- end.Add(-reserve):
		default:
		}
		select {
		case <-j.done:
		case <-time.After(time.Until(end)):
			timeout = fmt.Errorf("%s：等待 %s 组长、worker 和输出收尾超时：%w", j.path, j.Kind, os.ErrDeadlineExceeded)
		}
	}
	if err := j.cleanup.Load(); err != nil {
		if timeout == nil {
			return *err
		}
		return errors.Join(*err, timeout)
	}
	if timeout != nil {
		return &PendingCleanup{timeout: timeout, job: j}
	}
	return nil
}

// Only a timeout, cancellation or startup error can leave the command
// outstanding. Once wait has observed Wait's result, a second select after
// group cleanup could choose an expired timer over an already closed channel.
func (j *JobRun) finishLeader(c task.Command, end time.Time) {
	if c.Done == nil {
		return
	}
	select {
	case <-c.Done:
	case <-time.After(time.Until(end)):
		j.noteCleanup(fmt.Errorf("等待 %s 组长 %d 退出超时", j.Kind, c.PID))
	}
}
