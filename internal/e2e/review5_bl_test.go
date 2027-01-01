package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// 找回的那封信由叫醒的子进程投。信上写的时刻是你按下去的那一刻，不是子进程等到锁、起来的时候（第五轮评审 BL04）。
func TestFindLetterIsStampedWhenPressed(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.r4Idle()
		dir := l.taskDir()
		l.write(dir+"/failure.json", `{"Held":true,"Role":"judge","Phase":"轮询","Reason":"摆出来的","Count":3,"At":1}`) // 有没办完的，找回才投信
		_, judge := l.runs()
		was := born(judge)
		l.ok(unix.Kill(judge, unix.SIGSTOP)) // 信留在收件夹里，看得到
		defer func() {
			if born(judge) == was {
				unix.Kill(judge, unix.SIGCONT)
			}
		}()
		f, err := os.OpenFile(dir+"/wake.lock", os.O_RDWR|os.O_CREATE, 0o600)
		l.ok(err)
		defer f.Close()
		l.poll("拿到叫醒锁", func() bool { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil })
		c := exec.Command(l.fw, "ctl", "find", l.task)
		c.Env, c.Dir = l.env(), l.dir
		l.ok(c.Start())
		gone := make(chan struct{})
		go func() { c.Wait(); close(gone) }()
		defer func() { <-gone }()
		l.poll("按下去的找回等在叫醒锁上", func() bool {
			out, _ := exec.Command("lsof", "-a", "-p", strconv.Itoa(c.Process.Pid), "-Fn").Output()
			return strings.Contains(string(out), "/wake.lock")
		})
		var at unix.Timespec
		l.ok(unix.ClockGettime(unix.CLOCK_MONOTONIC, &at))
		f.Close() // 从这里起，叫醒的子进程才起得来
		var m struct {
			Op   string
			Born int64
		}
		l.poll("找回的信投进来了", func() bool {
			files, _ := filepath.Glob(dir + "/in/*.json")
			for _, p := range files {
				if json.Unmarshal([]byte(read(p)), &m) == nil && m.Op == "find" {
					return true
				}
			}
			return false
		})
		if m.Born == 0 || m.Born > at.Nano() {
			l.fail("信上写的时刻是 %d，放开叫醒锁是 %d：按下去在那以前，信上却写成以后", m.Born, at.Nano())
		}
		l.ok(unix.Kill(judge, unix.SIGCONT))
		<-gone
		l.ok(os.Remove(dir + "/failure.json"))
		l.merge(expect{})
	})
}
