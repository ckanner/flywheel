package proc

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// r5Groups 每个 phase 起一组（一个 sleep 当组长），登记好；在跑的（running）还有一个 worker，自成一组。
// 返回要收掉的每一个；测试收场时按号收掉。
func r5Groups(t *testing.T, phases ...string) (all []Record) {
	t.Helper()
	s5Home(t)
	for i, phase := range phases {
		c, r := ownGroup(t, "sleep 60")
		t.Cleanup(func() { c.Process.Kill(); c.Wait() })
		rec := s5Record("g"+strconv.Itoa(i), r)
		rec.Phase = phase
		all = append(all, r)
		if phase == "running" {
			c, w := ownGroup(t, "sleep 60")
			t.Cleanup(func() { c.Process.Kill(); c.Wait() })
			rec.Worker = w
			all = append(all, w)
		}
		task.Save(rec.path(), rec)
	}
	for _, r := range all { // 开机后头一秒起的组不发信号，等过这一秒
		for time.Since(time.Unix(0, r.Born)) < 1100*time.Millisecond {
			time.Sleep(20 * time.Millisecond)
		}
	}
	return all
}

// 登记写不进去（盘满、没权限），撤放行资格那一步失败：照样要收，后面的登记也照样要收，写盘的错要说出来
// （第五轮中途评审 Q02：原来一写不成就崩，这一组和后面的一个信号都收不到）。
func TestStoppingWriteFailureStillDrains(t *testing.T) {
	groups := r5Groups(t, "leader", "running")
	if err := os.Chmod(task.Dir+"jobs", 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(task.Dir+"jobs", 0o700) })
	var err error
	if crashed := task.Try(func() { err = SweepJobs(soon()) }); crashed != nil {
		t.Errorf("登记写不进去就崩了：%v", crashed)
	}
	for i, r := range groups {
		if r.Alive() {
			t.Errorf("该收的三个里，第 %d 个还活着（报的是 %v）", i+1, err)
		}
	}
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("登记没写成、也没删成，却没说：%v", err)
	}
	task.Must(os.Chmod(task.Dir+"jobs", 0o700))
	if err := SweepJobs(soon()); err != nil || len(task.Files("jobs")) != 0 {
		t.Errorf("能写了再收一次，还是没收干净：%v，登记 %v", err, task.Files("jobs"))
	}
}

// 裁判成了孤儿，登记锁又在别人手里：等锁可以不等，收还是要收；没拿到锁，登记不能撤（第五轮中途评审 Q03）。
func TestOrphanStillSignalsWithoutJobLock(t *testing.T) {
	groups := r5Groups(t, "running")
	lock := MustLock(task.Dir+"jobs.lock", soon())
	gone := make(chan struct{})
	close(gone)
	task.SetParentGone(gone)
	t.Cleanup(func() { task.SetParentGone(nil) })
	err := SweepJobs(soon())
	if groups[0].Alive() || groups[1].Alive() {
		t.Errorf("父的没了、锁在别人手里，也要收：组长在=%v，worker 在=%v（报的是 %v）", groups[0].Alive(), groups[1].Alive(), err)
	}
	if err == nil || len(task.Files("jobs")) != 1 {
		t.Errorf("没拿到锁：该照实报没收完、登记留着；实际报 %v，登记 %d 份", err, len(task.Files("jobs")))
	}
	lock.Close()
}

// 组长已经不在，列到组里最后一个人以后，它生了孩子、自己退了：孩子不在那份名单上。
// drain 查不到那个人的会话号，要重列，不能算成空（第五轮评审 G-F20 说的那条路，程序这一侧）。
func TestDrainRelistsWhenMemberExitsAfterFork(t *testing.T) {
	s5Home(t)
	fifo, out, out2 := task.Dir+"go", task.Dir+"x", task.Dir+"y"
	task.Must(unix.Mkfifo(fifo, 0o600))
	script := fmt.Sprintf(`sh -c 'read y < %s; sleep 60 & echo $! > %s' & echo $! > %s; read x; exit 0`, fifo, out2, out)
	c := exec.Command("sh", "-c", script)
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
		for _, r := range []Record{x, y} {
			r.Kill(false, soon())
		}
	})
	if leader.Alive() || !x.Alive() {
		t.Fatalf("没摆成：组长在=%v，X 在=%v", leader.Alive(), x.Alive())
	}
	real := getsid
	t.Cleanup(func() { getsid = real })
	var asked []int
	getsid = func(pid int) (int, error) {
		asked = append(asked, pid)
		if pid == x.PID && y.PID == 0 { // 列完了、正要查它：这时它生了孩子、退了
			f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
			task.Must(err)
			fmt.Fprintln(f)
			f.Close()
			for end := time.Now().Add(5 * time.Second); (y.PID == 0 || x.Alive()) && time.Now().Before(end); time.Sleep(time.Millisecond) {
				y = Lookup(number(out2))
			}
		}
		return real(pid)
	}
	err = leader.Kill(true, soon())
	if y.PID == 0 || x.Alive() || !slices.Contains(asked, x.PID) {
		t.Fatalf("没摆成：X 该退了（在=%v），孩子该有（%d）", x.Alive(), y.PID)
	}
	if err != nil || y.Alive() {
		t.Errorf("名单上的人退了，它的孩子 %d 还在=%v，收组却说 %v", y.PID, y.Alive(), err)
	}
}

// 见 review5_slow_test.go：停点只在测试版里有，这里带上标签跑它；再把给整组发信号那一下换成头三次不真发，
// 像组里正好有人在起子进程、没赶上。只发一次就收得干净的话，期限早就过了也看不出来。
func TestSlowResultWriteKeepsDrainBudget(t *testing.T) {
	const old, late = "err = unix.Kill(-r.PID, unix.SIGKILL)", "err = lateKill(-r.PID)"
	path, err := filepath.Abs("proc.go")
	task.Must(err)
	b, err := os.ReadFile(path)
	task.Must(err)
	if strings.Count(string(b), old) != 1 {
		t.Fatalf("proc.go 里找不到唯一的一处 %q：程序改了，这里要跟着改", old)
	}
	dir := t.TempDir()
	task.Must(os.WriteFile(dir+"/proc.go", []byte(strings.Replace(string(b), old, late, 1)+`
func lateKill(group int) error {
	f, err := os.OpenFile(task.Home+"/missed", os.O_CREATE|os.O_APPEND|os.O_RDWR, 0600)
	task.Must(err)
	defer f.Close()
	n, _ := f.Seek(0, 2)
	f.Write([]byte("x"))
	if n < 3 {
		return nil
	}
	return unix.Kill(group, unix.SIGKILL)
}
`), 0o600))
	task.Must(os.WriteFile(dir+"/overlay.json", task.JSON(map[string]any{"Replace": map[string]string{path: dir + "/proc.go"}}), 0o600))
	out, err := exec.Command("go", "test", "-tags", "fwtest", "-overlay", dir+"/overlay.json", "-count=1", "-v", "-run", "^TestTaggedSlowResultWrite$", ".").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestTaggedSlowResultWrite") {
		t.Errorf("%v\n%s", err, out)
	}
}

// 登记被人删了，可那一组、worker 都已经收干净：停止就是办成了，不能答“没停成”叫人再按一次；
// 结果不采信（第五轮分段评审 S07）。
func TestStopWithoutRecordIsDoneOnceEmpty(t *testing.T) {
	env := s5Home(t)
	j := Start("check", []string{"sleep", "60"}, task.Dir, task.Dir, env, "K1")
	var path string
	var r JobRecord
	waitFor(t, func() bool {
		if files := task.Files("jobs"); len(files) == 1 {
			path, r = s5One(t)
		}
		return r.Phase == "running"
	})
	for time.Since(time.Unix(0, r.Leader.Born)) < 1100*time.Millisecond { // 头一秒起的组不发信号
		time.Sleep(20 * time.Millisecond)
	}
	task.Must(os.Remove(path))
	err := j.Stop(time.Now().Add(2 * ExitWait))
	if r.Leader.Alive() || r.Worker.Alive() {
		t.Fatalf("登记没了，就没收：组长在=%v，worker 在=%v（%v）", r.Leader.Alive(), r.Worker.Alive(), err)
	}
	if err != nil {
		t.Errorf("人都收干净了，停止还说没停成：%v", err)
	}
	waitFor(t, j.Done)
	if ok, _ := j.Result(); ok {
		t.Error("登记都没了，结果还被采信")
	}
}
