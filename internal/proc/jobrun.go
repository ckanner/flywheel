package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

type JobRun struct {
	Kind, Key, Out string
	judgeGen, path string
	cancel         chan time.Time
	done           chan struct{}
	success        bool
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
		ok, err := cleanJob(r.path(), &r, end)
		j.noteCleanup(err)
		if c.Done != nil {
			select {
			case <-c.Done:
			case <-time.After(time.Until(end)):
				j.noteCleanup(fmt.Errorf("等待 %s 组长 %d 退出超时", j.Kind, c.PID))
			}
		}
		save()
		j.success = ok && j.failure == nil && j.cleanup.Load() == nil
		if r.Kind == "queue" && !ok && j.failure == nil && j.cleanup.Load() == nil {
			j.failure = fmt.Errorf("queue 排队未成功，输出在 %s/command.out", r.Out)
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
	got, err := r.currentRetry(end)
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
	end, j.failure = j.wait(&r, c, stop, registerBy, wait)
}

// 命令可能在两眼之间已经跑完。组长退出也可能是正常收组，只按最后的登记判断。
func (r JobRecord) startupFailure() error {
	got, err := r.currentRetry(time.Time{})
	if err != nil {
		return err
	}
	switch got.Phase {
	case "leader", "ready":
		return fmt.Errorf("%s 组长在启动完成前退出，输出在 %s/job.out", r.Kind, r.Out)
	case "worker":
		return fmt.Errorf("%s worker 未登记为运行中，输出在 %s/worker.out", r.Kind, r.Out)
	}
	return nil
}

// 登记期限只管到启动完成。确认进入 running 后，仅排队命令保留执行期限。
func (j *JobRun) wait(r *JobRecord, c task.Command, stop *os.File, end time.Time, wait time.Duration) (time.Time, error) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	released := false
	for {
		select {
		case cancel := <-j.cancel:
			return cancel, nil
		case <-c.Done:
			return time.Time{}, r.startupFailure()
		case <-ticker.C:
		}
		got, err := r.currentRetry(end)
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
				return time.Time{}, nil
			case <-timeout:
				return time.Time{}, fmt.Errorf("queue 排队超时（%s）", wait)
			}
		}
		if !time.Now().Before(end) {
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

func (j *JobRun) Result() (bool, error) {
	if !j.Done() {
		return false, errors.New("任务还没有结束")
	}
	if j.judgeGen != currentJudgeGen() {
		task.Check(fmt.Errorf("%sjudge.json：执行结果属于旧裁判", task.Dir))
	}
	return j.success, j.failure
}

func (j *JobRun) NeedsReclean() bool {
	prev := j.cleanup.Load()
	return j.Done() && prev != nil && task.ReadIO(*prev)
}

func (j *JobRun) Reclean(end time.Time) error {
	if !j.NeedsReclean() {
		return j.Stop(end)
	}
	ok, err := cleanJob(j.path, nil, end)
	if err == nil {
		j.cleanup.Store(nil)
		j.success = ok && j.failure == nil
	}
	return err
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
	return timeout
}
