package proc

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

type Record struct {
	PID   int    `json:"pid"`
	Born  int64  `json:"born"`
	Block string `json:"block"`
}

func Lookup(pid int) Record {
	if pid <= 0 {
		return Record{}
	}
	k, e := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if e == unix.EIO || e == unix.ESRCH {
		return Record{}
	}
	task.Must(e)
	if int(k.Proc.P_pid) != pid || k.Proc.P_stat == 5 {
		return Record{}
	}
	return Record{PID: pid, Born: k.Proc.P_starttime.Nano()}
}
func Self() Record {
	r := Lookup(os.Getpid())
	if r.Born == 0 {
		panic("无法核对进程")
	}
	r.Block = os.Getenv("REX_BLOCK")
	return r
}
func (r Record) Alive() bool { return r.Born != 0 && Lookup(r.PID).Born == r.Born }
func (r Record) Terminate() {
	task.Point("term")
	if r.Alive() {
		unix.Kill(r.PID, unix.SIGTERM)
		for end := task.Now() + 3000; r.Alive() && task.Now() < end; {
			time.Sleep(30 * time.Millisecond)
		}
		r.Kill(false)
	}
}
func (r Record) Kill(group bool) {
	pid := r.PID
	if group {
		pid = -pid
	}
	task.Point("kill")
	if r.Alive() {
		if e := unix.Kill(pid, unix.SIGKILL); e != nil && e != unix.ESRCH {
			// 组长可能已经在自行退出。复核后仍是同一进程才报告错误。
			time.Sleep(50 * time.Millisecond)
			if r.Alive() {
				task.Must(e)
			}
		}
		for r.Alive() {
			time.Sleep(10 * time.Millisecond)
		}
	}
}
func Lock(path string, wait bool) *os.File {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		task.Point("lock")
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	task.Must(e)
	how := unix.LOCK_EX
	if !wait {
		how |= unix.LOCK_NB
	}
	if e = unix.Flock(int(f.Fd()), how); e == unix.EWOULDBLOCK {
		f.Close()
		return nil
	}
	task.Must(e)
	return f
}
func Running() bool {
	f := Lock(task.Dir+"run.lock", false)
	if f == nil {
		return true
	}
	f.Close()
	return false
}
func Sweep() {
	for _, p := range task.Files("jobs") {
		var r Record
		if !task.Read(p, &r) {
			panic("无法读取进程登记")
		}
		// 裁判消失时管道也会断，先让组长自行收尾。
		for until := task.Now() + 1500; r.Alive() && task.Now() < until; {
			time.Sleep(10 * time.Millisecond)
		}
		r.Kill(true)
		task.Remove(p)
	}
}
func Run() {
	// 终端消失时交还锁。撤销期内的关格没有挂断信号。
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		<-hup
		os.Exit(0)
	}()
	lock := Lock(task.Dir+"run.lock", false)
	// 恢复的窗格可能先于旧裁判清理完毕。手动运行的第二份仍直接退出。
	for end := task.Now() + 7000; lock == nil && os.Getenv("REX_BLOCK") != "" && task.Now() < end; {
		time.Sleep(80 * time.Millisecond)
		lock = Lock(task.Dir+"run.lock", false)
	}
	if lock == nil {
		return
	}
	defer lock.Close()
	task.Save(task.Dir+"run.json", Self())
	delay := time.Second
	for {
		Sweep()
		c := exec.Command(task.Self, "judge", task.ID, task.Num(os.Getpid()))
		c.ExtraFiles = []*os.File{lock}
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		task.Point("judge")
		start := time.Now()
		err := c.Run()
		Sweep()
		if _, e := os.Stat(task.Dir); err == nil || os.IsNotExist(e) {
			return
		}
		if time.Since(start) > 10*time.Second {
			delay = time.Second
		}
		fmt.Fprintf(os.Stderr, "裁判意外退出，%d 秒后重试\n", delay/time.Second)
		time.Sleep(delay)
		delay = min(30*time.Second, delay*2)
	}
}

// 组长一直留在组内。管道关闭或命令结束时，连同命令留下的子进程一起收掉。
func Job(args []string) {
	r := Self()
	if len(args) > 2 && args[0] == "worker" {
		// 组长自身也可能被杀。由同组成员保住组号，直到整组退出。
		var leader Record
		group := unix.Getpgrp()
		if !task.Read(args[1], &leader) || leader.PID != group || os.Getppid() != group || !leader.Alive() {
			return
		}
		finish := func() {
			task.Point("finish")
			if r.Alive() && unix.Getpgrp() == group {
				unix.Kill(-group, unix.SIGKILL)
			}
		}
		go func() { os.Stdin.Read(make([]byte, 1)); finish() }()
		cmd := exec.Command(args[2], args[3:]...)
		task.Point("command")
		if cmd.Run() == nil {
			task.Put(os.Getenv("FW_OUT")+"/ok", nil, 0600)
		}
		finish()
		return
	}
	if unix.Getpgrp() != r.PID || len(args) == 0 {
		panic("检查没有独立进程组")
	}
	task.Save(args[0], r)
	if _, e := os.Stdin.Read(make([]byte, 1)); e != nil || len(args) < 2 {
		return
	}
	go func() { os.Stdin.Read(make([]byte, 1)); r.Kill(true) }()
	read, write, e := os.Pipe()
	task.Must(e)
	defer write.Close()
	c := exec.Command(task.Self, append([]string{"job", task.ID, "worker"}, args...)...)
	c.Stdin = read
	task.Point("worker")
	if c.Start() == nil {
		read.Close()
		c.Wait()
	}
	r.Kill(true)
}

type JobRun struct {
	Out, Kind string
	done      chan struct{}
	pipe      *os.File
}

func Start(kind string, cmd []string, dir, out string, env []string) *JobRun {
	r, w, e := os.Pipe()
	task.Must(e)
	j := &JobRun{out, kind, make(chan struct{}), w}
	path := task.Dir + "jobs/" + task.Token() + ".json"
	c := exec.Command(task.Self, append([]string{"job", task.ID, path}, cmd...)...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Stdin, c.Dir, c.Env = r, dir, env
	task.Point("job")
	task.Must(c.Start())
	r.Close()
	go func() { c.Wait(); close(j.done) }()
	var rec Record
	for !task.Read(path, &rec) {
		if j.Done() {
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	task.Point("release")
	w.Write([]byte{1})
	return j
}
func (j *JobRun) Done() bool {
	select {
	case <-j.done:
		return true
	default:
		return false
	}
}
func (j *JobRun) Stop() {
	j.pipe.Close()
	<-j.done
	Sweep()
}

// 客户端直接占前台。另留一个同组成员，组长退出后由它收掉后台服务。
// 锁随守护进程退出才释放，下一位写入者在那以后才能启动。
func Guard(role string) {
	if role != "dev" && role != "plan" {
		return
	}
	r := Self()
	group := unix.Getpgrp()
	var leader Record
	if !task.Read(".fw/"+role+".json", &leader) || leader.PID != group || os.Getppid() != group || !leader.Alive() {
		return
	}
	signal.Ignore(syscall.SIGHUP, syscall.SIGTERM, syscall.SIGINT)
	path := task.Dir + role + "-guard.json"
	task.Save(path, r)
	if _, err := os.Stdout.Write([]byte{1}); err != nil {
		return
	}
	for leader.Alive() {
		time.Sleep(25 * time.Millisecond)
	}
	var registered Record
	task.Point("kill")
	if task.Read(path, &registered) && registered == r && r.Alive() && unix.Getpgrp() == group {
		unix.Kill(-group, unix.SIGKILL)
	}
}

func GuardClient(role string) {
	if unix.Getpgrp() != os.Getpid() {
		panic("客户端需要独立进程组")
	}
	lock := Lock(task.Dir+role+".group.lock", true)
	defer lock.Close()
	cmd := exec.Command(task.Self, "guard", task.ID, role)
	cmd.ExtraFiles = []*os.File{lock}
	ready, err := cmd.StdoutPipe()
	task.Must(err)
	defer ready.Close()
	task.Point("guard")
	task.Must(cmd.Start())
	_, err = ready.Read(make([]byte, 1))
	task.Must(err)
}
