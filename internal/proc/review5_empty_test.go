package proc

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

// 看漏一眼不算空：信号发完那一刻，组里正在生的那一个可能还列不出来，也没赶上信号，过一会儿才列得出。
// 真的进程，真的组：组长收掉以后，同一个会话里的另一个进程加进这一组（和刚生出来的一样，没挨过信号），头一眼、
// 或者头两眼列不到它。列不到的那几眼换在 golang.org/x/sys/unix 副本的 sysctl 里，不碰产品代码；下面自己再编一次来跑。
func TestOneEmptyLookIsNotEmpty(t *testing.T) {
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "golang.org/x/sys").Output()
	task.Must(err)
	tmp := t.TempDir()
	// 依赖的源码只在副本里改：抄一份 unix 包，用另一份 go.mod 指过去
	task.Must(os.CopyFS(tmp+"/sys/unix", os.DirFS(strings.TrimSpace(string(dir))+"/unix")))
	path := tmp + "/sys/unix/zsyscall_darwin_" + runtime.GOARCH + ".go"
	b, err := os.ReadFile(path)
	task.Must(err)
	const head = "func sysctl(mib []_C_int, old *byte, oldlen *uintptr, new *byte, newlen uintptr) (err error) {\n"
	if strings.Count(string(b), head) != 1 {
		t.Fatalf("没摆成（不算程序不对）：%s 里找不到 sysctl", path)
	}
	text := strings.Replace(string(b), head, head+`	if Hide != nil && old == nil && len(mib) == 4 && mib[0] == 1 && mib[1] == 14 && mib[2] == 2 && Hide(int(mib[3])) {
		*oldlen = 0
		return nil
	}
`, 1) + "\n// Hide 说这一眼列不列得到这一组。\nvar Hide func(group int) bool\n"
	task.Must(os.Chmod(path, 0o600))
	task.Must(os.WriteFile(path, []byte(text), 0o600))
	mod, err := os.ReadFile(strings.TrimSpace(string(dir)) + "/go.mod")
	task.Must(err)
	task.Must(os.WriteFile(tmp+"/sys/go.mod", mod, 0o600))
	for _, name := range []string{"go.mod", "go.sum"} {
		b, err := os.ReadFile("../../" + name)
		task.Must(err)
		if name == "go.mod" {
			b = append(b, "\nreplace golang.org/x/sys => "+tmp+"/sys\n"...)
		}
		task.Must(os.WriteFile(tmp+"/"+name, b, 0o600))
	}
	task.Must(os.WriteFile(tmp+"/hide_test.go", []byte("package proc\n\nimport \"golang.org/x/sys/unix\"\n\nfunc init() { unix.Hide = hidden }\n"), 0o600))
	here, err := filepath.Abs("zz_hide_test.go")
	task.Must(err)
	replace := map[string]string{here: tmp + "/hide_test.go"}
	if os.Getenv("FW_OVERLAY") != "" { // 正在验改坏的那一版：在它的基础上换
		var more struct{ Replace map[string]string }
		b, err := os.ReadFile(os.Getenv("FW_OVERLAY"))
		task.Must(err)
		task.Must(json.Unmarshal(b, &more))
		for k, v := range more.Replace {
			replace[k] = v
		}
	}
	task.Must(os.WriteFile(tmp+"/overlay.json", task.JSON(map[string]any{"Replace": replace}), 0o600))
	out, err := exec.Command("go", "test", "-modfile", tmp+"/go.mod", "-overlay", tmp+"/overlay.json", "-count=1", "-v", "-run", "^TestJoinedBetweenLooks$", ".").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestJoinedBetweenLooks") {
		t.Errorf("%v\n%s", err, out)
	}
}

// hidden 由上面编的那一份程序每列一次组问一回。
var hidden = func(group int) bool { return look != nil && look(group) }
var look func(group int) bool

func TestJoinedBetweenLooks(t *testing.T) {
	if flag.Lookup("test.run").Value.String() != "^TestJoinedBetweenLooks$" {
		t.Skip("由 TestOneEmptyLookIsNotEmpty 编出来跑")
	}
	for _, blind := range []int{1, 2} {
		t.Run(fmt.Sprintf("头 %d 眼列不到", blind), func(t *testing.T) {
			s5Home(t)
			fifo, out := task.Dir+"go", task.Dir+"late"
			task.Must(unix.Mkfifo(fifo, 0o600))
			// 后来加进来的那一个：先自己一组，等到叫它，再加进组长那一组
			script := fmt.Sprintf(`/usr/bin/perl -e 'setpgrp(0, 0); open O, ">", "%[1]s"; print O $$; close O; open F, "<", "%[2]s"; my $n = <F>; setpgrp(0, $n); exec "/bin/sleep", "60"' </dev/null >/dev/null 2>&1 & exec sleep 60`, out, fifo)
			c := exec.Command("sh", "-c", script)
			c.SysProcAttr = &unix.SysProcAttr{Setsid: true}
			task.Must(c.Start())
			leader, late := Lookup(c.Process.Pid), Record{}
			t.Cleanup(func() {
				look = nil
				late.Kill(false, soon())
				c.Process.Kill()
				c.Wait() // 组长最后才收尸：它在，这一组就还在，别人才加得进来
			})
			waitFor(t, func() bool {
				b, _ := os.ReadFile(out)
				n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
				late = Lookup(n)
				own, _ := unix.Getpgid(max(n, 1))
				return late.PID != 0 && own == n
			})
			for time.Since(time.Unix(0, leader.Born)) < 1100*time.Millisecond { // 头一秒起的组不发信号
				time.Sleep(20 * time.Millisecond)
			}
			missed := 0
			look = func(group int) bool {
				if group != leader.PID || missed >= blind || leader.Alive() {
					return false
				}
				if missed++; missed == 1 {
					f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
					task.Must(err)
					fmt.Fprintln(f, leader.PID)
					f.Close()
					waitFor(t, func() bool { now, _ := unix.Getpgid(late.PID); return now == leader.PID })
				}
				return true
			}
			err := leader.Kill(true, soon())
			if missed == 0 {
				t.Fatalf("没摆成（不算程序不对）：信号发过以后一眼都没去列这一组（%v）", err)
			}
			if err != nil || late.Alive() {
				t.Errorf("头 %d 眼没列到 %d，它还在=%v，收组说的是 %v：该接着看、收掉", missed, late.PID, late.Alive(), err)
			}
		})
	}
}
