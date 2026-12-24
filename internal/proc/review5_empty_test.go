package proc

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 原则二其余：什么时候算收空了（第五轮评审 G-F03、G-F20）。

// 期限已经过了才来收：信号照发一次。发过以后要隔着间隔连看三眼都空，才算收空；
// 来不及看完，就照实说没确认，登记留着。三眼挤在同一刻不算数：正在生孩子的那个，三眼都可能看不见。
// 只会冤枉不了人地漏报：机器忙，挤在一起的三眼也可能拖过 20 毫秒，所以收五组。
func TestEmptyIsNotSeenThreeTimesAtOnce(t *testing.T) {
	s5Home(t)
	var all []Record
	for range 5 {
		c := exec.Command("sleep", "60")
		c.SysProcAttr = &unix.SysProcAttr{Setsid: true}
		task.Must(c.Start())
		go c.Wait()
		leader := Lookup(c.Process.Pid)
		t.Cleanup(func() { leader.Kill(true, soon()) })
		all = append(all, leader)
	}
	for time.Since(time.Unix(0, all[4].Born)) < 1100*time.Millisecond {
		time.Sleep(20 * time.Millisecond)
	}
	for _, leader := range all {
		start := time.Now()
		err := leader.Kill(true, start.Add(-time.Second))
		if took := time.Since(start); err == nil && took < 20*time.Millisecond {
			t.Errorf("%v 里就说收空了：发过信号，要隔开至少 10 毫秒连看三眼", took)
		}
		if waitFor(t, func() bool { return !leader.Alive() }); err != nil && !strings.Contains(err.Error(), fmt.Sprint(leader.PID)) {
			t.Errorf("没确认，没说是哪一组：%v", err)
		}
		if err := leader.Kill(true, soon()); err != nil {
			t.Errorf("时间够了再收，还是没确认：%v", err)
		}
	}
}

// 组长不在了，列到组里最后一个人 X；去查它的会话号以前，X 生了孩子、退了，号又给了别的会话里的人。
// 查到的是别人的会话，说明不了这一组已经不是原来那一组：孩子还在，要重列、收掉。
func TestReusedMemberNumberDoesNotEndTheGroup(t *testing.T) {
	s5Home(t)
	fifo, out, out2 := task.Dir+"go", task.Dir+"x", task.Dir+"y"
	task.Must(unix.Mkfifo(fifo, 0o600))
	c := exec.Command("sh", "-c", fmt.Sprintf(`sh -c 'read y < %s; sleep 60 & echo $! > %s' & echo $! > %s; read x; exit 0`, fifo, out2, out))
	c.SysProcAttr = &unix.SysProcAttr{Setsid: true}
	in, err := c.StdinPipe()
	task.Must(err)
	task.Must(c.Start())
	leader := Lookup(c.Process.Pid)
	number := func(path string) int {
		b, _ := os.ReadFile(path)
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}
	waitFor(t, func() bool { return number(out) != 0 })
	x, y := Lookup(number(out)), Record{}
	for time.Since(time.Unix(0, leader.Born)) < 1100*time.Millisecond {
		time.Sleep(20 * time.Millisecond)
	}
	fmt.Fprintln(in)
	c.Wait()
	t.Cleanup(func() {
		x.Kill(false, soon())
		y.Kill(false, soon())
	})
	real := getsid
	t.Cleanup(func() { getsid = real })
	getsid = func(pid int) (int, error) {
		if pid != x.PID {
			return real(pid)
		}
		if y.PID == 0 {
			f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
			task.Must(err)
			fmt.Fprintln(f)
			f.Close()
			for end := time.Now().Add(5 * time.Second); (y.PID == 0 || x.Alive()) && time.Now().Before(end); time.Sleep(time.Millisecond) {
				y = Lookup(number(out2))
			}
		}
		return real(os.Getpid()) // X 的号这时是别人的
	}
	err = leader.Kill(true, soon())
	if leader.Alive() || y.PID == 0 || x.Alive() {
		t.Fatalf("没摆成：组长在=%v，X 在=%v，孩子 %d", leader.Alive(), x.Alive(), y.PID)
	}
	if err != nil || y.Alive() { // 只说一句“没确认”也不行：重列一次就看得见孩子，时间也够
		t.Errorf("X 的号给了别人，它的孩子 %d 还在=%v，收组说的是 %v：该重列、收掉", y.PID, y.Alive(), err)
	}
}
