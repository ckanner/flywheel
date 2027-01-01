package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 第 5 段：检查、评审、排队敲门一套后台执行。起之前先落盘，组长和 worker 都登记，都退了才删登记。

// s5Judge 让测试自己当在场的裁判：起检查、收结果都要核对是哪一代裁判。
func s5Judge() { task.Save(task.Dir+"judge.json", Judge{Record: Self(), Gen: "J1"}) }

// s5Record 是一份只有组长的登记，文件名要和编号一样。
func s5Record(gen string, leader Record) JobRecord {
	return JobRecord{Gen: gen, JudgeGen: "J1", Kind: "check", Key: "K1", Out: task.Dir, Phase: "leader", Leader: leader}
}

func s5Home(t *testing.T) []string {
	t.Helper()
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_PROC_TEST", "yes")
	task.Init("judge", "T1")
	task.Mk(task.Dir + "jobs")
	s5Judge()
	return append(os.Environ(), "FW_OUT="+task.Dir)
}

func s5One(t *testing.T) (path string, r JobRecord) {
	t.Helper()
	files := task.Files("jobs")
	if len(files) != 1 {
		t.Fatalf("登记有 %d 份", len(files))
	}
	task.Must(task.ReadJSON(files[0], &r))
	return files[0], r
}

// 起之前先落盘：起组长要先拿交接的锁，锁在别人手里，这时登记已经在了，一个进程都没有。
// 停得掉、说得清；锁放开以后收干净，命令一次都没跑过。
func TestJobPlannedBeforeSpawn(t *testing.T) {
	env := s5Home(t)
	lock := MustLock(task.Dir+"jobs.lock", soon())
	j := Start("check", []string{"touch", task.Dir + "ran"}, task.Dir, task.Dir, env, "K1")
	_, r := s5One(t)
	if r.Phase != "planned" || r.Leader.PID != 0 || r.JudgeGen != "J1" || r.Key != "K1" {
		t.Fatalf("起之前没先把这一次写清楚：%+v", r)
	}
	start := time.Now()
	err := j.Stop(time.Now().Add(500 * time.Millisecond))
	if err == nil || time.Since(start) > 900*time.Millisecond {
		t.Errorf("没收完，%s 后说的是 %v", time.Since(start), err)
	}
	s5One(t) // 没确认收完，登记要留着
	lock.Close()
	waitFor(t, j.Done)
	if err := SweepJobs(soon()); err != nil || len(task.Files("jobs")) != 0 {
		t.Errorf("锁放开以后没收干净：%v，登记 %v", err, task.Files("jobs"))
	}
	if _, err := os.Stat(task.Dir + "ran"); err == nil {
		t.Error("停掉了，命令还是跑了")
	}
}

// 组长起来以后一直不来确认：到期算这一次没起成，说得清卡在哪；收掉它，不放行命令。
func TestJobRegistrationTimeout(t *testing.T) {
	env := s5Home(t)
	self := task.Self
	defer func() { task.Self = self }()
	task.Self = task.Home + "/hang"
	task.Put(task.Self, []byte("#!/bin/sh\nexec sleep 60\n"), 0o700)
	wait := JobRegistrationWait
	defer func() { JobRegistrationWait = wait }()
	JobRegistrationWait = 750 * time.Millisecond
	j := Start("check", []string{"touch", task.Dir + "ran"}, task.Dir, task.Dir, env, "K1")
	var r JobRecord
	waitFor(t, func() bool {
		files := task.Files("jobs")
		return len(files) == 1 && task.ReadJSON(files[0], &r) == nil && r.Leader.Alive()
	})
	waitFor(t, j.Done)
	ok, err := j.Result()
	if ok || err == nil || !strings.Contains(err.Error(), "登记超时") {
		t.Errorf("组长不来确认，结果是 %v %v", ok, err)
	}
	if r.Leader.Alive() || len(task.Files("jobs")) != 0 {
		t.Errorf("没收干净：组长还在 %v，登记 %v", r.Leader.Alive(), task.Files("jobs"))
	}
	if _, err := os.Stat(task.Dir + "ran"); err == nil {
		t.Error("没确认过，命令却跑了")
	}
}

// worker 醒来时，登记已经不是它那一份了：不许按旧的组号去收，也不许盖掉现在这份。
func TestWorkerDoesNotCleanReplacedJob(t *testing.T) {
	env := s5Home(t)
	script := `sleep 60 & echo $! > child; while test ! -e go; do sleep 0.02; done`
	j := Start("check", []string{"sh", "-c", "cd '" + filepath.Clean(task.Dir) + "' && " + script}, task.Dir, task.Dir, env, "K1")
	var child Record
	waitFor(t, func() bool {
		b, _ := os.ReadFile(task.Dir + "child")
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		child = Lookup(pid)
		return child.Alive()
	})
	var path string
	var r JobRecord
	waitFor(t, func() bool { path, r = s5One(t); return r.Phase == "running" }) // 它自己那一笔写完了再换人，不然是它先开的笔
	defer func() { r.Leader.Kill(true, soon()); r.Worker.Kill(false, soon()) }()
	other := r
	other.Key = "别的一次"
	task.Save(path, other)
	task.Put(task.Dir+"go", nil, 0o600) // 命令走完，worker 去清理
	waitFor(t, func() bool { return !r.Worker.Alive() })
	if !child.Alive() {
		t.Error("登记换了人，worker 还是按旧组号收了一遍")
	}
	if _, now := s5One(t); now != other {
		t.Errorf("worker 盖掉了现在这份登记：%+v", now)
	}
	waitFor(t, j.Done)
	if ok, _ := j.Result(); ok {
		t.Error("归属变了，这一次的结果还当真")
	}
}

// 起这次检查的是上一代裁判：结果不能收。
func TestJobResultOfOldJudgeRefused(t *testing.T) {
	env := s5Home(t)
	j := Start("check", []string{"true"}, task.Dir, task.Dir, env, "K1")
	waitFor(t, j.Done)
	if ok, err := j.Result(); !ok || err != nil {
		t.Fatalf("没摆成要验的样子：%v %v", ok, err)
	}
	task.Save(task.Dir+"judge.json", Judge{Record: Self(), Gen: "J2"})
	if err := task.Try(func() { j.Result() }); err == nil {
		t.Error("裁判换了一代，旧的结果照收")
	}
}

// 命令没有以 0 退出，不管写了什么，都不算跑完了。
func TestJobFailureIsNotSuccess(t *testing.T) {
	env := s5Home(t)
	j := Start("check", []string{"sh", "-c", "exit 3"}, task.Dir, task.Dir, env, "K1")
	waitFor(t, j.Done)
	if ok, _ := j.Result(); ok {
		t.Error("命令退出 3，当成跑完了")
	}
	if err := j.Stop(soon()); err != nil || len(task.Files("jobs")) != 0 {
		t.Errorf("没收干净：%v %v", err, task.Files("jobs"))
	}
}

// 启动方死在“进程起来了、身份还没写进登记”之间：子进程等不到确认，自己放弃，命令不跑。
// 接手的人不用等它：交接的锁没传给子进程，马上拿得到。
func TestJobAbandonedBetweenForkAndRecord(t *testing.T) {
	env := s5Home(t)
	r := s5Record("x", Record{})
	r.Phase = "planned"
	task.Save(r.path(), r)
	lock := MustLock(task.Dir+"jobs.lock", soon())
	ready, release, err := os.Pipe()
	task.Must(err)
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	task.Must(err)
	defer null.Close()
	c := exec.Command(task.Self, "job", "T1", r.Gen, r.JudgeGen, r.Kind, r.Key, "touch", task.Dir+"ran")
	c.Env, c.Stdin = env, null
	c.SysProcAttr = &unix.SysProcAttr{Setsid: true}
	c.ExtraFiles = []*os.File{null, ready}
	task.Must(c.Start())
	lock.Close() // 启动方死了，它手里的都放开
	ready.Close()
	if got, err := Lock(task.Dir+"jobs.lock", time.Time{}); err != nil {
		t.Error("子进程还拿着交接的锁，它一卡住就谁也收不了：", err)
	} else {
		got.Close()
	}
	release.Close()
	c.Wait()
	if err := SweepJobs(soon()); err != nil || len(task.Files("jobs")) != 0 {
		t.Errorf("接手的没收干净：%v", err)
	}
	if _, err := os.Stat(task.Dir + "ran"); err == nil {
		t.Error("没人确认过，命令却跑了")
	}
}

// 机器忙：组长起来就用了三秒多，比收组的期限还久。登记另有期限，这一次照样算数，只跑一次。
func TestSlowJobRegistrationSucceeds(t *testing.T) {
	env := s5Home(t)
	real := task.Self
	defer func() { task.Self = real }()
	task.Self = task.Home + "/slow"
	task.Put(task.Self, []byte("#!/bin/sh\nsleep 3.3\nexec '"+real+"' \"$@\"\n"), 0o700)
	start := time.Now()
	j := Start("check", []string{"sh", "-c", "echo x >> '" + task.Dir + "ran'"}, task.Dir, task.Dir, env, "K1")
	for !j.Done() && time.Since(start) < 20*time.Second {
		time.Sleep(20 * time.Millisecond)
	}
	ok, err := j.Result()
	b, _ := os.ReadFile(task.Dir + "ran")
	if !ok || err != nil || string(b) != "x\n" {
		t.Errorf("起得慢了些，结果 %v %v，跑了 %q", ok, err, b)
	}
	if took := time.Since(start); took < ExitWait {
		t.Fatalf("没摆成要验的样子：只用了 %s", took)
	}

}
