package proc

import (
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBirthAndLock(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("run", "T1")
	task.Mk(task.Dir)
	me := Self()
	if !me.Alive() || me.PID != os.Getpid() {
		t.Fatal(me)
	}
	me.Born++
	if me.Alive() {
		t.Fatal("误认了同号进程")
	}
	f := Lock(task.Dir+"run.lock", false)
	if !Running() {
		t.Fatal("重复上锁")
	}
	f.Close()
	if Running() {
		t.Fatal("锁未放开")
	}
}

// 用测试程序扮演 run 的子进程，所有强杀都复核它自己写的登记。
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Getenv("FW_PROC_TEST") == "yes" {
		role := os.Args[1]
		task.Init(role, os.Args[2])
		switch role {
		case "run":
			task.Save(task.Dir+"parent", Self())
			Run()
		case "judge":
			unix.CloseOnExec(3)
			task.Save(task.Dir+"child", Self())
			parent, _ := strconv.Atoi(os.Args[3])
			for os.Getppid() == parent {
				if _, err := os.Stat(task.Dir + "quit"); err == nil {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		case "job":
			Job(os.Args[3:])
		}
		return
	}
	os.Exit(m.Run())
}

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	for end := time.Now().Add(12 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatal("进程状态没有按期改变")
}

func TestSupervisor(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_PROC_TEST", "yes")
	task.Init("run", "T1")
	task.Mk(task.Dir)
	c := exec.Command(task.Self, "run", "T1")
	task.Must(c.Start())
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	var parent, child Record
	defer func() {
		if parent.Alive() {
			parent.Kill(false)
		}
		if child.Alive() {
			child.Kill(false)
		}
	}()
	waitFor(t, func() bool {
		return task.Read(task.Dir+"parent", &parent) && task.Read(task.Dir+"child", &child) && child.Alive()
	})
	first := child
	child.Kill(false)
	waitFor(t, func() bool { return task.Read(task.Dir+"child", &child) && child != first && child.Alive() })
	if !Running() {
		t.Fatal("重启后锁丢了")
	}
	parent.Kill(false)
	<-done
	waitFor(t, func() bool { return !child.Alive() && !Running() })
}

func TestJobGroup(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	t.Setenv("FW_PROC_TEST", "yes")
	task.Init("judge", "T1")
	task.Mk(task.Dir)
	env := append(os.Environ(), "FW_OUT="+task.Dir)
	j := Start("check", []string{"sh", "-c", "sleep 90 & echo $! > child; wait"}, task.Dir, task.Dir, env)
	defer j.Stop()
	var child Record
	waitFor(t, func() bool {
		b, _ := os.ReadFile(task.Dir + "child")
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		child = Lookup(pid)
		return child.Alive()
	})
	j.Stop()
	waitFor(t, func() bool { return !child.Alive() })
	if len(task.Files("jobs")) != 0 {
		t.Fatal("登记未清理")
	}
}
