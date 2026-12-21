package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

type RunRecord struct {
	Record
	Attempt string
}

type Failure struct {
	Run, Judge          Record
	Role, Phase, Reason string
	At, Recovered       int64
	Count               int
	Held                bool
	Retry               string
}

func (f Failure) String() string {
	return fmt.Sprintf("%s 在%s时失败（第 %d 次）：%s", f.Role, f.Phase, f.Count, f.Reason)
}

type Judge struct {
	Record
	Parent        Record
	Attempt       string
	Phase, Reason string
}

// 报错本身也可能写不进去。不能让它再把接管收件的父进程带走。
func protect(fn func()) (err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("%v", e)
		}
	}()
	fn()
	return nil
}

func (j *Judge) Report() {
	if e := recover(); e != nil {
		j.Reason = fmt.Sprint(e)
		if err := protect(func() { task.Save(task.Dir+"judge.json", j) }); err != nil {
			j.Reason += "，写裁判登记失败：" + err.Error()
			protect(func() {
				task.Save(task.Dir+"failure.json", Failure{Role: "judge", Judge: j.Record, Run: j.Parent, Phase: j.Phase, Reason: j.Reason, At: task.Now(), Count: 1})
			})
		}
		os.Exit(1)
	}
}

// 子裁判接过收件以后，父进程只能等它退出。启动超时时双方争用的只是交接这一步。
func (j *Judge) TakeInbox() *os.File {
	lock := MustLock(task.Dir+"in.lock", time.Now().Add(time.Second))
	var f Failure
	if err := task.ReadJSON(task.Dir+"failure.json", &f); err != nil && !os.IsNotExist(err) {
		lock.Close()
		panic(err)
	}
	if f.Held {
		lock.Close()
		return nil
	}
	j.Phase = "收件"
	task.Save(task.Dir+"judge.json", j)
	return lock
}

func Recovered() {
	var f Failure
	if task.Read(task.Dir+"failure.json", &f) && f.Recovered == 0 {
		f.Recovered = task.Now()
		task.Save(task.Dir+"failure.json", f)
	}
}

type supervisor struct {
	lock *os.File
	show func(string)
	f    Failure
}

func (s *supervisor) save() {
	if err := protect(func() { task.Save(task.Dir+"failure.json", s.f) }); err != nil {
		s.show(fmt.Sprintf("%s，写故障记录失败：%v\n", s.f, err))
	}
}

func (s *supervisor) fail(role, phase string, err error) {
	f := &s.f
	if f.Role != role || f.Phase != phase || (f.Recovered != 0 && task.Now()-f.Recovered >= 10000) {
		f.Count = 0
	}
	f.Count++
	f.Role, f.Phase, f.Reason = role, phase, err.Error()
	f.At, f.Recovered = task.Now(), 0
	f.Held = f.Count >= 3
	s.save()
	s.show(f.String() + "\n")
}

func (s *supervisor) read(path string, v any) bool {
	err := task.ReadJSON(path, v)
	if err != nil && !os.IsNotExist(err) {
		s.show(err.Error() + "\n")
	}
	return err == nil
}

// 只看任务目录，不碰工作树，也不替裁判判普通请求。写完答复后断线只补删原件。
func (s *supervisor) requests(retry bool, starting int) (start bool) {
	err := protect(func() {
		for _, p := range task.Files("in") {
			var m task.Message
			if !s.read(p, &m) || m.Launch != 0 || !slices.Contains([]string{"stop", "resume", "find"}, m.Op) {
				continue
			}
			name := filepath.Base(p)
			out := task.Dir + "out/" + name
			var reply string
			if err := task.ReadJSON(out, &reply); err == nil {
				task.Remove(p)
				continue
			} else if !os.IsNotExist(err) {
				s.show(err.Error() + "\n")
				continue
			}
			if retry && s.f.Held && name != s.f.Retry {
				var saved Failure
				if err := task.ReadJSON(task.Dir+"failure.json", &saved); err != nil && !os.IsNotExist(err) {
					task.Save(out, "无法重试："+err.Error())
					task.Remove(p)
					continue
				}
				s.f.Retry, s.f.Held, s.f.Count = name, false, 0
				s.save()
				start = true
				return
			}
			if m.Op == "stop" {
				if starting != 0 && !s.f.Held {
					s.fail("judge", "启动", fmt.Errorf("裁判 %d 尚未接管收件", starting))
				}
				s.f.Held, s.f.Retry = true, name
				s.save()
				task.Save(out, "停止未能确认，清理可能未完成："+s.f.String())
				task.Remove(p)
			} else if s.f.Held && m.Op == "resume" {
				task.Save(out, "继续未能确认："+s.f.String())
				task.Remove(p)
			} else if s.f.Held && name == s.f.Retry {
				task.Save(out, "找回失败："+s.f.String())
				task.Remove(p)
			}
		}
	})
	if err != nil {
		s.show(fmt.Sprintf("处理故障期间的请求：%v\n", err))
	}
	return start
}

func supervise(lock *os.File) {
	s := supervisor{lock: lock, show: Display(os.Stderr)}
	if err := task.ReadJSON(task.Dir+"failure.json", &s.f); err != nil && !os.IsNotExist(err) {
		s.f = Failure{Held: true, At: task.Now(), Role: "run", Phase: "读取故障记录", Reason: err.Error(), Count: 1}
	}
	if s.f.Held {
		if err := protect(func() { task.Save(task.Dir+"run.json", Self()) }); err != nil {
			s.show(err.Error() + "\n")
		}
	}
	for {
		if s.f.Held {
			s.show(s.f.String() + "，已暂停重启。修复后执行 fw ctl resume " + task.ID + "\n")
			for !s.requests(true, 0) {
				if _, err := os.Stat(task.Dir); os.IsNotExist(err) {
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		if s.run() {
			return
		}
		if _, err := os.Stat(task.Dir); os.IsNotExist(err) {
			return
		}
		s.requests(false, 0)
		if err := protect(func() {
			jobs, seats := Sweep(time.Now().Add(ExitWait))
			task.Must(errors.Join(jobs, seats))
		}); err != nil && err.Error() != s.f.Reason {
			s.f.Reason += fmt.Sprintf("，重启前清理失败：%v", err)
			s.save()
			s.show(s.f.String() + "\n")
		}
		end := time.Now().Add(time.Duration(s.f.Count) * time.Second)
		for !s.f.Held && time.Now().Before(end) {
			s.requests(false, 0)
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func (s *supervisor) run() bool {
	attempt := task.Token()
	cmd := exec.Command(task.Self, "judge", task.ID, task.Num(os.Getpid()), attempt)
	cmd.ExtraFiles = []*os.File{s.lock}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	phase := "登记父进程"
	if err := protect(func() {
		s.f.Run = Self()
		s.f.Judge = Record{}
		task.Save(task.Dir+"run.json", RunRecord{s.f.Run, attempt})
		phase = "启动裁判"
		task.Point("judge")
		task.Must(cmd.Start())
	}); err != nil {
		s.fail("run", phase, err)
		return false
	}
	if err := protect(func() { s.f.Judge = Lookup(cmd.Process.Pid) }); err != nil {
		s.show(fmt.Sprintf("无法核对裁判 %d：%v\n", cmd.Process.Pid, err))
	}
	err := s.wait(cmd, attempt)
	if err == nil {
		return !s.f.Held
	}
	var j Judge
	phase = "运行裁判"
	if s.read(task.Dir+"judge.json", &j) && j.Attempt == attempt && j.PID == cmd.Process.Pid {
		s.f.Judge = j.Record
		if j.Reason != "" {
			phase, err = j.Phase, errors.New(j.Reason)
		}
	}
	var last Failure
	if s.read(task.Dir+"failure.json", &last) {
		if last.At == s.f.At {
			s.f.Recovered = last.Recovered
		} else if last.Judge.PID == cmd.Process.Pid && last.Judge == s.f.Judge {
			phase, err = last.Phase, errors.New(last.Reason)
		}
	}
	s.fail("judge", phase, err)
	return false
}

func (s *supervisor) wait(cmd *exec.Cmd, attempt string) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-timer.C:
			var j Judge
			if s.read(task.Dir+"judge.json", &j) && j.Attempt == attempt {
				return <-done
			}
			lock, err := Lock(task.Dir+"in.lock", time.Time{})
			if err == nil {
				s.requests(false, cmd.Process.Pid)
				lock.Close()
			}
			timer.Reset(200 * time.Millisecond)
		}
	}
}
