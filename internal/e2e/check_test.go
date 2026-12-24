package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 这里验的是核对自己：摆一个明明不对的样子，看它响不响；摆一个和我们无关的，看它会不会误伤。

// 崩溃和竞态报告，哪块场地都要扫，哪怕它只停了一下、没有走到交付。只放过安排好的那一次。
func TestCrashScanCatches(t *testing.T) {
	l := newLab(t, "claude", "none")
	out := l.home + "/tasks/T1/rounds/1/check-1/out"
	l.ok(os.MkdirAll(out, 0o700))
	race, trace := "==================\nWARNING: DATA RACE\nWrite at 0x00c0\n", "\n\ngoroutine 1 [running]:\nmain.main()\n\t/x.go:1 +0x1\nexit status 2\n"
	for _, c := range []struct {
		what, text, planned string
		bad                 int
	}{
		{"没事", "一切正常\n", "", 0},
		{"干活的报了竞态", race, "", 1},
		{"崩了", "panic: 没想到" + trace, "", 1},
		{"安排好的那一次", "panic: 故意崩一次 x" + trace, "panic: 故意崩一次 x", 0},
		{"安排好的那一次，前头还有竞态", race + "panic: 故意崩一次 x" + trace, "panic: 故意崩一次 x", 1},
		{"安排好的那一次，后头又有竞态", "panic: 故意崩一次 x" + trace + "\n" + race, "panic: 故意崩一次 x", 1},
		{"安排了一次，崩了两次", "panic: 故意崩一次 x" + trace + "\npanic: 故意崩一次 x" + trace, "panic: 故意崩一次 x", 1},
		// 同一个文件接着往下写，栈和下一份报告之间可能没有空行：放过的只能是那一份栈，不能把后面的一起吃掉
		{"安排好的那一次，紧跟着竞态", "panic: 故意崩一次 x" + trace + race, "panic: 故意崩一次 x", 1},
		{"安排好的那一次，紧跟着另一种崩", "panic: 故意崩一次 x" + trace + "fatal error: concurrent map writes (x)\n", "panic: 故意崩一次 x", 1},
		{"安排了一次，紧跟着又崩一次", "panic: 故意崩一次 x" + trace + "panic: 故意崩一次 x" + trace, "panic: 故意崩一次 x", 1},
	} {
		l.planned = c.planned
		l.write(out+"/worker.out", c.text)
		if got := l.crashedFiles(); len(got) != c.bad {
			t.Errorf("%s：该报 %d 处，报了 %q", c.what, c.bad, got)
		}
	}
	l.planned = ""
	l.write(out+"/worker.out", "读不了的")
	l.ok(os.Chmod(out+"/worker.out", 0))
	if len(l.crashedFiles()) == 0 {
		t.Error("读不了的文件，当成没事了")
	}
	l.ok(os.RemoveAll(l.home + "/tasks"))
}

// 没门可敲时放宽，要凭杀掉的就是这一次丢的那扇门。
func TestDoorKilledIsTheLostDoor(t *testing.T) {
	k := victim{Pid: 11, Born: 111}
	at := func(n int64, e entry) entry { e.T = n; return e }
	lost := []entry{at(1, entry{Ev: "open", Pid: 5}), at(2, entry{Ev: "waiter", Pid: 11, Born: 111}), at(3, entry{Ev: "waiter-exit", Of: 11})}
	if !doorWasKilled(lost, k, 10) {
		t.Error("杀的就是最后那扇门，没算成门被杀了")
	}
	// 先杀早的那个，后来另一扇门挂上、照常接了信：这时报没门是裁判错了，不能放宽
	later := append(slices.Clone(lost), at(4, entry{Ev: "waiter", Pid: 12, Born: 122}), at(5, entry{Ev: "waiter-exit", Of: 12}), at(6, entry{Ev: "knocked"}))
	if doorWasKilled(later, k, 10) {
		t.Error("杀的是早先那扇门，后来另一扇门接过信，还是放宽了")
	}
	// 杀的是上一个客户端的门
	if doorWasKilled(append(slices.Clone(lost), at(4, entry{Ev: "open", Pid: 6})), k, 10) {
		t.Error("杀的是上一个客户端的门，也放宽了")
	}
}

// 落点记录有一点不对就不能拿来排计划：半行、编号没定下来、同一个编号两个进程、记的时候出过错。
func TestPointsRejectBadRecord(t *testing.T) {
	good := "judge judge#1 10/1 write write<task.go:80<idle\nctl ctl:merge#1 11/1 rename rename<task.go:82\n"
	for _, c := range []struct{ what, log, errs string }{
		{"半行", good + "judge judge#1 10/2 wri", ""},
		{"缺一段", good + "judge judge#1 10/2 write\n", ""},
		{"编号没定下来", good + "ctl ctl:stop#? 12/1 write write<task.go:80\n", ""},
		{"同一个编号两个进程", good + "ctl ctl:merge#1 13/2 write write<task.go:80\n", ""},
		{"中间少了一整行", good + "judge judge#1 10/3 write write<task.go:80<idle\n", ""},
		{"头一行没了", good + "ctl ctl:stop#1 12/2 write write<task.go:80\n", ""},
		{"记的时候出过错", good, "12 ctl 写落点记录 short write\n"},
	} {
		home := t.TempDir()
		os.WriteFile(home+"/writes.log", []byte(c.log), 0o600)
		if c.errs != "" {
			os.WriteFile(home+"/fault-errors", []byte(c.errs), 0o600)
		}
		if all, err := points(home); err == nil {
			t.Errorf("%s：没报错，读出 %d 个落点", c.what, len(all))
		}
	}
	home := t.TempDir()
	os.WriteFile(home+"/writes.log", []byte(good), 0o600)
	if all, err := points(home); err != nil || len(all) != 2 {
		t.Errorf("好好的记录读成了 %d 个、%v", len(all), err)
	}
}

// 按合并的账：被挡住要是因为没点头才算挡住；记一笔你合并过，要有一下真的按出去了。
func TestMergeBookkeeping(t *testing.T) {
	if mergeRefused(4, "交付页暂不可用，请等会话空闲并确认窗格已打开") {
		t.Error("交付页暂不可用的那一下，被当成了“没点头被挡住”")
	}
	if !mergeRefused(4, "未收下，请核对当前状态、编号和版本") {
		t.Error("明确没收下的那一下，没当成挡住")
	}
	for _, c := range []struct {
		codes []int
		want  bool
	}{{nil, false}, {[]int{4, 4}, false}, {[]int{4, 0}, true}, {[]int{-1}, true}, {[]int{5}, true}} {
		if got := mergeAnswered(c.codes); got != c.want {
			t.Errorf("按合并的退出码 %v：该是 %v，算成了 %v", c.codes, c.want, got)
		}
	}
}

// 规划那一格改了候选，开发后来又盖掉：最后的代码看不出来，也要响。
func TestPlanEditIsCaught(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		plan := l.dir + "/plan"
		l.spec["plan"] = map[string]any{"door": l.door, "command": []string{built.fake, "client", "--lab", plan, "--door", l.door}}
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		l.ok(os.MkdirAll(plan+"/say", 0o700))
		l.write(plan+"/say/1.json", `{"text": "改一下", "code": "规划改的"}`)
		l.untilLog("规划改了", 1, func(e entry) bool { return e.Ev == "edit" && e.Code == "规划改的" })
		l.say(rule{"text": "盖掉它", "code": "开发改的"})
		l.untilLog("开发盖掉了", 1, func(e entry) bool { return e.Ev == "edit" && e.Code == "开发改的" })
		l.settled()
		if got := l.audit(expect{}); !slices.Contains(got, "规划那一格改了候选") {
			l.fail("规划改了候选，没有核对出来：%q", got)
		}
	})
}

// 按组核对：认得出自己的、别人的、认不清的。空过的组再也不碰。
func TestGroupsTellOursFromStrangers(t *testing.T) {
	group := func(ours bool) (g entry, child int) {
		t.Helper()
		out := t.TempDir() + "/child"
		c := exec.Command("sh", "-c", "read x; sleep 60 & echo $! > "+out+"; exit 0")
		c.SysProcAttr = &unix.SysProcAttr{Setsid: ours, Setpgid: !ours} // 终端里敲的命令自成一组，会话还是外面的
		in, err := c.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		g = entry{Ev: "job", Pgid: c.Process.Pid, Leader: born(c.Process.Pid)}
		fmt.Fprintln(in)
		c.Wait() // 组长先退了，组里还剩一个
		child, _ = strconv.Atoi(strings.TrimSpace(read(out)))
		if born(child) == 0 {
			t.Fatal("组里没剩下人，没摆成")
		}
		was := born(child)
		t.Cleanup(func() {
			if born(child) == was {
				unix.Kill(child, unix.SIGKILL)
			}
		})
		return g, child
	}
	alive := func(pid int) bool { return born(pid) != 0 }

	g, child := group(true)
	if left, sure := inGroup(g.Pgid, g.Leader); !sure || !slices.Equal(left, []int{child}) {
		t.Errorf("自己的组，组长先退了，剩下的没认出来：%v %v", left, sure)
	}
	unsure := g
	unsure.Leader = 0 // 记的时候组长已经没了
	if left := groupsLeft([]entry{unsure}); len(left) != 1 || !strings.Contains(left[0], "认不清") {
		t.Errorf("组长的出生时间没记下，就当成空组了：%q", left)
	}
	if clearGroup(unsure); !alive(child) {
		t.Error("认不清的也动手了")
	}
	if clearGroup(g); alive(child) {
		t.Error("自己的组没收掉")
	}

	// 组长先退了，剩下的人还在，可会话号这一下查不到：认不清，不能当成空组，也不许动手
	g, child = group(true)
	getsid = func(int) (int, error) { return 0, unix.EPERM }
	left, sure := inGroup(g.Pgid, g.Leader)
	getsid = unix.Getsid
	if sure || !slices.Contains(left, child) {
		t.Errorf("会话号查不到，算成了 %v（认得清=%v）：剩下的 %d 没算上", left, sure, child)
	}
	getsid = func(int) (int, error) { return 0, unix.EPERM }
	cleared := clearGroup(g)
	getsid = unix.Getsid
	if !alive(child) || cleared != 0 {
		t.Error("会话号查不到也动手了")
	}
	clearGroup(g)

	g, child = group(false)
	g.Leader -= int64(time.Second) // 早一点用过这个号的是我们
	for _, x := range []entry{g, {Ev: "job", Pgid: g.Pgid}} {
		if left := groupsLeft([]entry{x}); len(left) != 0 {
			t.Errorf("别人的组算到自己头上了：%q", left)
		}
		if clearGroup(x); !alive(child) {
			t.Fatal("杀了别人的进程")
		}
	}
	g, child = group(true)
	emptied.Store(g.group(), true) // 早就看清楚空过了，这是后来拿到同一个号的
	if clearGroup(g); !alive(child) || len(groupsLeft([]entry{g})) != 0 {
		t.Error("空过的组，又按号去找了")
	}
}

// 排队敲门的那个命令也在飞轮起的一组里，它的组要记进流水，一起核对。
func TestQueueGroupIsChecked(t *testing.T) {
	l := newLab(t, "codex", "none")
	l.oneReturn()
	l.open()
	l.merge(expect{})
	n := 0
	for _, g := range groups(l.log()) {
		if g.Ev == "queue" && g.Pgid > 0 {
			n++
		}
	}
	if n == 0 {
		l.fail("敲过门，流水里却没有它的组")
	}
}

// 门没被杀，裁判却说没门可敲：不能替它圆过去。只有真杀了等着的钩子、又一个都不剩，才算。
func TestDoorKilledReadsTheLog(t *testing.T) {
	l := newLab(t, "claude", "none")
	l.ok(os.MkdirAll(l.home, 0o700))
	for _, c := range []struct {
		what, log string
		want      bool
	}{
		{"杀的是等着的那个，没有别的了", `{"t":1,"ev":"waiter","pid":11,"born":1}|{"t":2,"ev":"waiter-exit","of":11}`, true},
		{"杀的不是等着的", `{"t":1,"ev":"waiter","pid":12,"born":1}|{"t":2,"ev":"waiter-exit","of":12}`, false},
		{"还有一个等着", `{"t":1,"ev":"waiter","pid":11,"born":1}|{"t":2,"ev":"waiter-exit","of":11}|{"t":3,"ev":"waiter","pid":13,"born":1}`, false},
		{"别的那个是上一个客户端的，早没了", `{"t":1,"ev":"waiter","pid":13,"born":1}|{"t":2,"ev":"open","pid":7}|{"t":3,"ev":"waiter","pid":11,"born":1}|{"t":4,"ev":"waiter-exit","of":11}`, true},
	} {
		l.write(l.home+"/killed", `{"pid": 11, "born": 1}`)
		l.write(l.dev+"/log.jsonl", strings.ReplaceAll(c.log, "|", "\n")+"\n")
		if l.noDoorAt = 10; l.doorKilled() != c.want {
			t.Errorf("%s：该是 %v", c.what, c.want)
		}
	}
	l.ok(os.Remove(filepath.Join(l.dev, "log.jsonl")))
}

// 按组核对不许把“查不清”判成空（第五轮评审 G-F20）：组长已经不在，列到的最后一个人在列完以后生了孩子、自己退了。
// 那个孩子是列完以后才有的，不在那份名单上；只看名单上的人都不在了，就会判成空组。名单过时了要整组重列。
func TestGroupCheckRelistsWhenAMemberLeaves(t *testing.T) {
	dir := t.TempDir()
	fifo, out, out2 := dir+"/go", dir+"/x", dir+"/y"
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	// 组长起一个 X（同组、同会话）就退：X 等着，有话来了就生一个 sleep，自己退
	script := fmt.Sprintf(`sh -c 'read y < %s; sleep 60 & echo $! > %s' & echo $! > %s; read x; exit 0`, fifo, out2, out)
	c := exec.Command("sh", "-c", script)
	c.SysProcAttr = &unix.SysProcAttr{Setsid: true}
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	g := entry{Ev: "job", Pgid: c.Process.Pid, Leader: born(c.Process.Pid)}
	var x int
	for end := time.Now().Add(10 * time.Second); x == 0 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		x, _ = strconv.Atoi(strings.TrimSpace(read(out)))
	}
	fmt.Fprintln(in)
	c.Wait()
	if x == 0 || born(x) == 0 || !slices.Equal(members(g.Pgid), []int{x}) {
		t.Fatalf("没摆成：组里该只剩 X（%d），现在是 %v", x, members(g.Pgid))
	}
	var y int
	t.Cleanup(func() {
		for _, pid := range []int{x, y} {
			if pid > 0 && born(pid) != 0 {
				unix.Kill(pid, unix.SIGKILL)
			}
		}
	})
	getsid = func(pid int) (int, error) {
		if pid == x && y == 0 { // 列完了，正要查 X：这时它生了孩子、退了
			f, err := os.OpenFile(fifo, os.O_WRONLY, 0)
			if err == nil {
				fmt.Fprintln(f)
				f.Close()
			}
			for end := time.Now().Add(10 * time.Second); (y == 0 || born(x) != 0) && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				y, _ = strconv.Atoi(strings.TrimSpace(read(out2)))
			}
		}
		return unix.Getsid(pid)
	}
	left, sure := inGroup(g.Pgid, g.Leader)
	getsid = unix.Getsid
	if y == 0 || born(y) == 0 || born(x) != 0 {
		t.Fatalf("没摆成：X %d 该退了、它的孩子 %d 该在", x, y)
	}
	if !sure || !slices.Equal(left, []int{y}) {
		t.Errorf("名单上的 X 列完就退了，它的孩子 %d 还在组里，核对说剩 %v（认得清=%v）", y, left, sure)
	}
}

// 卡住的 fw 要能吐出停在哪；还没跑到自己的代码就卡住的，直接杀，不在使用者的诊断报告里留崩溃。
func TestQuitLeavesNoCrashReport(t *testing.T) {
	t.Parallel()
	for what, c := range map[string]struct {
		argv []string
		want unix.Signal
	}{"接了 SIGQUIT 的": {[]string{"/bin/sh", "-c", "trap 'exit 3' QUIT; echo 好了; while :; do sleep 0.05; done"}, 0},
		"没接的": {[]string{"/bin/sh", "-c", "echo 好了; exec /bin/sleep 60"}, unix.SIGKILL}} {
		cmd := exec.Command(c.argv[0], c.argv[1:]...)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		out.Read(make([]byte, 16)) // 等它说好了
		quit(cmd.Process)
		cmd.Wait()
		st := cmd.ProcessState.Sys().(syscall.WaitStatus)
		if c.want == 0 && st.ExitStatus() != 3 || c.want != 0 && st.Signal() != c.want {
			t.Errorf("%s：%v", what, cmd.ProcessState)
		}
	}
}
