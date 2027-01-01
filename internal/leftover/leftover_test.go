package leftover

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// start 起一个睡着的进程，环境里带着 mark；测试收场时按进程号收掉，不靠被测的那一段。
func start(t *testing.T, mark string) Proc {
	t.Helper()
	return markedSleeper(t, "FW_HOME="+mark+"/h")
}

// Only a non-system binary exposes its environment on every supported Mac.
// Keep the separate system-program test on /bin/sh and /bin/sleep.
func markedSleeper(t *testing.T, mark string) Proc {
	t.Helper()
	c := exec.Command(os.Args[0], "-test.run=^TestSleeps$")
	c.Env = []string{"LEFTOVER_SLEEP=1", mark}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	t.Cleanup(func() { c.Process.Kill(); <-done })
	return Proc{Pid: c.Process.Pid, Born: Born(c.Process.Pid)}
}

func has(ps []Proc, p Proc) bool {
	return slices.ContainsFunc(ps, func(q Proc) bool { return q.Pid == p.Pid && q.Born == p.Born })
}

// 故意留一个不收：带着这一次根目录名字的进程要认得出来，收掉以后就没了。
func TestFindsWhatCarriesTheMark(t *testing.T) {
	mark := filepath.Join(t.TempDir(), fmt.Sprintf("%s%d", prefix, os.Getpid()))
	p := start(t, mark)
	if !has(Find(filepath.Base(mark)), p) {
		t.Fatalf("故意留下的 %d 没认出来", p.Pid)
	}
	other := start(t, filepath.Join(t.TempDir(), "别的"))
	if has(Find(filepath.Base(mark)), other) {
		t.Errorf("不带这个名字的 %d 也算了进来", other.Pid)
	}
	Kill([]Proc{p, {Pid: other.Pid}, {Pid: other.Pid, Born: other.Born + 1}})
	if Born(p.Pid) == p.Born || has(Find(filepath.Base(mark)), p) {
		t.Errorf("收过了还在")
	}
	if Born(other.Pid) != other.Born {
		t.Errorf("没认出来的那个也被收了")
	}
}

// 系统自带的程序，环境里带着名字也看不见。写死这几份，不靠 PATH 里碰巧排在前面的那一份：
// 自己的后代、同一组里父亲已经没了的、另立会话的，都要认得；别人起的不认。
func TestFindsSystemPrograms(t *testing.T) {
	root := filepath.Join(t.TempDir(), prefix+"7777")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	w := watch(root)
	begin := func(script string) {
		c := exec.Command("/bin/sh", "-c", script)
		c.Env, c.SysProcAttr = append(os.Environ(), "FW_HOME="+root), &unix.SysProcAttr{Setsid: true}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		go c.Wait()
	}
	begin("exec /bin/sleep 71")
	begin("/bin/sleep 72 & /bin/sleep .3; exit") // 父亲没了，留在组里
	begin("while :; do /bin/sleep 73; done")
	count := func(ps []Proc) (n int) {
		for _, p := range ps {
			if strings.HasPrefix(p.Args, "/bin/sleep 7") || strings.Contains(p.Args, "do /bin/sleep 73") {
				n++
			}
		}
		return n
	}
	time.Sleep(time.Second)
	left := w.left()
	if count(left) != 4 {
		t.Errorf("留下四个（三个 sleep、一个 sh），认出 %d 个：%v", count(left), left)
	}
	if n := count(booked(root)); n != 4 { // 崩了以后下一次靠它认
		t.Errorf("记在盘上、还在的该有四个，有 %d 个", n)
	}
	// 内核也可能先列出子进程。先收掉 sleep 而留下 sh，会立刻再起一个。
	slices.SortStableFunc(left, func(a, b Proc) int { return cmp.Compare(b.Born, a.Born) })
	Kill(left)
	w.stop()
	if survivors := w.left(); count(survivors) != 0 {
		t.Errorf("收过了还剩 %d 个：%v", count(survivors), survivors)
		Kill(survivors)
	}
}

// 命令行里只是提到这个目录的，可能是你开着看流水的窗口、正在 grep 日志的 shell：报出来，不收。程序本身就在这个目录下面的，环境清空了也认得出来。
func TestMentionIsNotOwnership(t *testing.T) {
	root := filepath.Join(t.TempDir(), prefix+"5555")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(os.Args[0]) // 系统自带的程序拷一份跑不起来，拷测试自己
	if err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "睡着")
	if err := os.WriteFile(inside, b, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(name string, args ...string) Proc {
		c := exec.Command(name, args...)
		c.Env = []string{"PATH=/usr/bin:/bin", "LEFTOVER_SLEEP=1"}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { c.Wait(); close(done) }()
		t.Cleanup(func() { c.Process.Kill(); <-done })
		return Proc{Pid: c.Process.Pid, Born: Born(c.Process.Pid)}
	}
	script := filepath.Join(root, "假的 rex")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nwhile :; do sleep 1; done\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	looker, ours, fake := run("/bin/sh", "-c", "sleep 60; : "+root+"/流水"), run(inside, "-test.run=^TestSleeps$"), run(script)
	time.Sleep(200 * time.Millisecond) // 等它换成要跑的程序
	left := Find(filepath.Base(root))
	if !has(left, looker) || !has(left, ours) || !has(left, fake) {
		t.Fatalf("该三个都报出来（提到的 %d、自己的 %d、脚本 %d）：%v", looker.Pid, ours.Pid, fake.Pid, left)
	}
	for _, p := range left {
		if p.Pid != looker.Pid || p.Born != looker.Born {
			continue
		}
		want := fmt.Sprintf("%d（出生 %d；只是命令行里提到，没动它）", looker.Pid, looker.Born)
		if !p.Mention || p.Args != "" || p.String() != want {
			t.Error("只是提到测试目录时，只能报告身份和原因")
		}
		p.Args = "模拟无关参数"
		if strings.Contains(p.String(), p.Args) {
			t.Error("未确认归属也打印了参数")
		}
		confirmed := Proc{Pid: p.Pid, Born: p.Born, Args: "已登记"}
		if got := merge([]Proc{p}, []Proc{confirmed}); len(got) != 1 || got[0] != confirmed {
			t.Error("登记确认后没有按同一个进程报告")
		}
	}
	Kill(left)
	if Born(looker.Pid) != looker.Born {
		t.Error("命令行里只是提到这个目录的，被收了")
	}
	if Born(ours.Pid) == ours.Born {
		t.Error("程序就在这个目录下面的，没收")
	}
	if Born(fake.Pid) == fake.Born { // sh 是系统自带的，环境看不到，只认得出它跑的是哪个脚本
		t.Error("脚本就在这个目录下面的，没收")
	}
}

// 崩了没走到收场的那一次：开的人不在了，它留下的进程下一次照样报出来、收掉，目录删掉；开的人还在的不碰。
func TestSweepCollectsWhatACrashedRunLeft(t *testing.T) {
	base := t.TempDir()
	c := exec.Command("true")
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	dead, alive := filepath.Join(base, prefix+"1111"), filepath.Join(base, prefix+"2222")
	for d, owner := range map[string]string{dead: fmt.Sprintf("%d 12345", c.Process.Pid), alive: fmt.Sprintf("%d %d", os.Getpid(), Born(os.Getpid()))} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "owner"), []byte(owner), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	orphan, busy := start(t, dead), start(t, alive)
	out, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	if n := Sweep(base, out); n != 1 {
		t.Errorf("崩掉那一次留下 1 个，报了 %d 个", n)
	}
	if Born(orphan.Pid) == orphan.Born {
		t.Error("崩掉那一次留下的没收")
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Error("崩掉那一次的根目录没删")
	}
	if Born(busy.Pid) != busy.Born {
		t.Error("开的人还在，它的进程却被收了")
	}
	if _, err := os.Stat(alive); err != nil {
		t.Error("开的人还在，它的根目录却没了")
	}
	b, _ := os.ReadFile(out.Name())
	if len(b) == 0 {
		t.Error("收了，却没报出来")
	}
}

// 只给测试用：程序（不算测试文件）一处都不许引用它。它不算程序的行数，也不能变成程序的一部分。
func TestProgramDoesNotUseIt(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "../../cmd/fw").CombinedOutput()
	if err != nil {
		t.Fatalf("列不出程序依赖的包：%v\n%s", err, out)
	}
	const me = "github.com/ckanner/flywheel/internal/leftover"
	if !strings.Contains(string(out), "github.com/ckanner/flywheel/cmd/fw") {
		t.Fatalf("没列到程序本身，这份清单不可信：\n%s", out)
	}
	if strings.Contains(string(out), me) {
		t.Errorf("程序引用了只给测试用的 %s", me)
	}
}

// 测试里又起一次测试：里面那一次的根目录也直接放在真正的临时目录下，不一层套一层（场地里的套接字路径有上限）；
// 它留下的进程，里外两次都认得出来。
func TestNestedRunStaysFlat(t *testing.T) {
	base := t.TempDir()
	outer := filepath.Join(base, prefix+"3333")
	if err := os.Mkdir(outer, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := flat(outer); got != outer {
		t.Errorf("没有 owner 的目录不是谁的根目录，不该往上走：%s", got)
	}
	if err := os.WriteFile(filepath.Join(outer, "owner"), []byte("1 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := flat(outer); got != base {
		t.Errorf("外面那一次的根目录下面又开一次，该放在 %s，放在了 %s", base, got)
	}
	if got := flat(base); got != base {
		t.Errorf("平常的临时目录变了：%s", got)
	}
	p := markedSleeper(t, roots+"="+prefix+"3333/"+prefix+"4444")
	for _, mark := range []string{prefix + "3333", prefix + "4444"} {
		if !has(Find(mark), p) {
			t.Errorf("里面那一次留下的 %d，按 %s 没认出来", p.Pid, mark)
		}
	}
}

// TestSleeps 供同一个测试程序或其副本等着被收。
func TestSleeps(t *testing.T) {
	if os.Getenv("LEFTOVER_SLEEP") == "" {
		t.Skip("只给进程归属测试的子进程用")
	}
	time.Sleep(time.Minute)
}

// 另一个测试进程刚建好场地，尚未写完登记。下一个 Sweep 可能已经开始。
// 即使用临时目录的旧时间也不能靠猜测把活的子进程当成遗留。
func TestSweepWaitsForCompleteOwnership(t *testing.T) {
	base := t.TempDir()
	root, err := os.MkdirTemp(base, prefix)
	if err != nil {
		t.Fatal(err)
	}
	busy := start(t, root)
	if busy.Born <= 0 || !has(Find(filepath.Base(root)), busy) {
		t.Fatal("没有找到标记过的练习子进程")
	}
	out, err := os.CreateTemp(t.TempDir(), "sweep")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	pid, born := os.Getpid(), Born(os.Getpid())
	if born <= 0 {
		t.Fatal("读不到本次进程的出生时间")
	}
	path := filepath.Join(root, "owner")
	active := fmt.Sprintf("%d %d", pid, born)
	for _, tc := range []struct{ name, record string }{
		{"空登记", ""},
		{"只有进程号", fmt.Sprint(pid)},
		{"出生时间未写完", active[:len(active)-3]},
		{"查不到出生时间", fmt.Sprintf("%d 0", pid)},
		{"编号溢出", "4294967296 1"},
		{"没有进程号", "0 1"},
		{"多余内容", "1 1 extra"},
		{"完整登记", active},
	} {
		if err := os.WriteFile(path, []byte(tc.record), 0o600); err != nil {
			t.Fatal(err)
		}
		if n := Sweep(base, out); n != 0 || Born(busy.Pid) != busy.Born {
			t.Fatalf("%s：另一场的子进程被当成了遗留，收了 %d 个", tc.name, n)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != tc.record {
			t.Fatalf("%s：另一场的登记被改了：%q %v", tc.name, data, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(root, old, old); err != nil {
		t.Fatal(err)
	}
	if Sweep(base, out) != 0 || Born(busy.Pid) != busy.Born {
		t.Error("没有登记时不能只看目录年龄就认领进程")
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("缺少登记的目录被清理：%v", err)
	}
}

func TestOwnerPublication(t *testing.T) {
	base := t.TempDir()
	root, err := newRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "owner" {
		t.Fatalf("登记没有完整公布：%v %v", entries, err)
	}
	pid := os.Getpid()
	born := Born(pid)
	path := filepath.Join(root, "owner")
	if data, err := os.ReadFile(path); err != nil || string(data) != fmt.Sprintf("%d %d", pid, born) {
		t.Fatalf("登记与本次进程不符：%q %v", data, err)
	}
	if _, gone := deadOwner(root); gone {
		t.Fatal("当前场地被当成已经退出")
	}
	// 同一编号的进程生在上一份完整登记之后，原所有者已退出。
	if err := os.WriteFile(path, []byte(fmt.Sprintf("%d %d", pid, born-int64(2*time.Minute))), 0o600); err != nil {
		t.Fatal(err)
	}
	before := time.Unix(0, born).Add(-time.Minute)
	if err := os.Chtimes(path, before, before); err != nil {
		t.Fatal(err)
	}
	if old, gone := deadOwner(root); !gone || old != pid {
		t.Fatal("把复用的进程号认作了原来的进程")
	}
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	if _, gone := deadOwner(root); gone {
		t.Fatal("通过链接认领了另一份登记")
	}
}
