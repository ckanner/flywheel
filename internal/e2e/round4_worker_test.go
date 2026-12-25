package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	w4proc "github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 第四轮：1f、4g/1i、Claude F08。

// w4Built 是换过一处程序原文的测试版 fw，按名字各编一次。
var w4Built = struct {
	sync.Mutex
	fw map[string]string
}{fw: map[string]string{}}

// w4Fw 把 file（仓库里的相对路径）里唯一的一处 old 换成 new，编出一份测试版 fw。
// 外面正在验改坏的那一版（FW_OVERLAY），就在它的基础上换。原文对不上就不过：程序改了，这里得跟着改。
func w4Fw(t *testing.T, name, file, old, new string) string {
	t.Helper()
	w4Built.Lock()
	defer w4Built.Unlock()
	if fw := w4Built.fw[name]; fw != "" {
		return fw
	}
	replace := map[string]string{}
	if path := os.Getenv("FW_OVERLAY"); path != "" {
		var over struct{ Replace map[string]string }
		if err := json.Unmarshal([]byte(read(path)), &over); err != nil {
			t.Fatal(err)
		}
		replace = over.Replace
	}
	abs, _ := filepath.Abs("../../" + file)
	text := read(abs)
	if over := replace[abs]; over != "" {
		text = read(over)
	}
	if strings.Count(text, old) != 1 {
		t.Fatalf("%s 里找不到唯一的一处 %q：程序改了，测试版的改法要跟着改", file, old)
	}
	text = strings.Replace(text, old, new, 1)
	dir := filepath.Join(built.dir, "w4-"+name)
	out := dir + "-" + filepath.Base(file)
	if err := os.WriteFile(out, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	replace[abs] = out
	b, _ := json.Marshal(map[string]any{"Replace": replace})
	if err := os.WriteFile(dir+".json", b, 0o600); err != nil {
		t.Fatal(err)
	}
	fw := filepath.Join(built.dir, "fw-w4-"+name)
	args := []string{"build"}
	if raceOn {
		args = append(args, "-race")
	}
	if b, err := exec.Command("go", append(args, "-overlay", dir+".json", "-tags", "fwtest", "-o", fw, "../../cmd/fw")...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	w4Built.fw[name] = fw
	return fw
}

func (l *lab) w4Use(fw string) {
	l.Helper()
	b, err := os.ReadFile(fw)
	l.ok(err)
	l.ok(os.WriteFile(l.fw, b, 0o700))
}

// w4Workers 是这块场地里还活着的检查的 worker（fw job … worker）。
func (l *lab) w4Workers() (pids []int) {
	for _, p := range l.procs() {
		if strings.Contains(p.Args, " job "+l.task+" worker ") {
			pids = append(pids, p.Pid)
		}
	}
	return pids
}

// 4g、1i：停止时收检查，等的是组长和命令的输出，输出最多再等 100 毫秒。干活的那个 worker 在组外，
// 不在登记里，也不在“退干净了”的确认里。它这时正好卡住（调度慢、盘慢），停止已经答复“好了”，它还活着；
// 醒来以后还会按旧的组号去收一遍。这里让 worker 在收组之前慢 1.5 秒，把它卡住。
// 规则四：答复说的就是结果，“停了”就是进程都收了。规则一：旧一代醒来不许再按旧号动手。
// 慢的那一步进、出各记一笔：只有进，是半路被收掉的；有出，是自己走完的，那停止就得等到它走完才答。
func TestStopWaitsForTheWorker(t *testing.T) {
	t.Parallel()
	l := newLab(t, "codex", "none")
	l.w4Use(w4Fw(t, "worker-slow", "internal/proc/job.go",
		"\t// 醒来后重新核对清理权。接手者要先确认 worker 退出，才能接管组号。\n",
		"\tif _, e := os.Stat(task.Home + \"/w4-worker-slow\"); e == nil {\n\t\tos.WriteFile(task.Home+\"/w4-worker-in\", nil, 0600)\n\t\ttime.Sleep(1500 * time.Millisecond)\n\t\tos.WriteFile(task.Home+\"/w4-worker-out\", nil, 0600)\n\t}\n\t// 醒来后重新核对清理权。接手者要先确认 worker 退出，才能接管组号。\n"))
	l.book("check", rule{"when": "", "hold": "查着"})
	l.open()
	l.untilLog("正查着", 1, holding("查着"))
	l.poll("worker 起来了", func() bool { return len(l.w4Workers()) > 0 })
	workers := l.w4Workers()
	l.write(l.home+"/w4-worker-slow", "")
	l.write(l.home+"/writes.log", "") // 每个落点记一行：看 worker 醒来以后有没有再按旧号收组
	code, out := l.ctl("stop")
	answered, before := time.Now(), len(read(l.home+"/writes.log")) // 答复以前记下的，不算迟到
	left := l.w4Workers()
	// 不管结果怎样，等卡住的 worker 自己醒来走完，场地才收得干净
	l.poll("卡住的 worker 自己走了", func() bool { return len(l.w4Workers()) == 0 })
	if _, err := os.Stat(l.home + "/w4-worker-in"); err != nil { // 收掉它还是等它走完都行，可得真卡住过
		l.fail("没摆成要验的样子：worker 没走到慢的那一步：%v", err)
	}
	how := "半路被收掉"
	out2, err := os.Stat(l.home + "/w4-worker-out")
	if err == nil {
		how = fmt.Sprintf("自己走完（%s）", out2.ModTime().Format("15:04:05.000"))
	}
	var late []string
	for _, line := range strings.Split(read(l.home + "/writes.log")[before:], "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[3] == "kill" {
			for _, w := range workers {
				if strings.HasPrefix(f[2], strconv.Itoa(w)+"/") {
					late = append(late, line)
				}
			}
		}
	}
	if code != 0 {
		l.fail("停止退出 %d：%s", code, out)
	}
	var wrong []string
	if err == nil && out2.ModTime().After(answered) {
		wrong = append(wrong, fmt.Sprintf("停止 %s 就答复了，worker 那时还在慢的那一步里", answered.Format("15:04:05.000")))
	}
	if len(left) > 0 {
		wrong = append(wrong, fmt.Sprintf("停止答复了“好了”（%s），检查的 worker %v 还活着：停止只等组长和输出，不等组外的 worker", answered.Format("15:04:05.000"), left))
	}
	if len(late) > 0 {
		wrong = append(wrong, fmt.Sprintf("停止答复以后，卡住的 worker 醒来又按旧组号收了一遍：%v", late))
	}
	if len(wrong) > 0 {
		l.fail("%s（worker 是%s的）", strings.Join(wrong, "；"), how)
	}
	l.settled()
}

// Claude F08：客户端那一组靠“座位是会话的头一个进程”认是不是自己的：组长不在时看成员的会话号。
// 哪天座位不是会话头（比如外面换了起法，先起一个外壳再起座位），客户端留下的后台进程就会被当成别人的，
// 登记删了、人也不收。所以起客户端之前要核对自己确实是会话的头一个进程，不是就报错，不起。
// 这里让不开 Rex 时起座位只自成一组、不另开会话。
func TestSeatMustLeadItsSession(t *testing.T) {
	t.Parallel()
	l := newLab(t, "codex", "none")
	l.w4Use(w4Fw(t, "no-setsid", "internal/host/open.go",
		"c.Stdout, c.Stderr = log, log\n\t\tc.SysProcAttr = &syscall.SysProcAttr{Setsid: true}\n",
		"c.Stdout, c.Stderr = log, log\n\t\tc.SysProcAttr = &syscall.SysProcAttr{Setsid: true}\n\t\tif _, e := os.Stat(task.Home + \"/w4-no-setsid\"); e == nil && role != \"run\" {\n\t\t\tc.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}\n\t\t}\n"))
	l.write(l.home+"/w4-no-setsid", "")
	l.open()
	var c entry
	refused := ""
	l.poll("客户端起来了，或者座位报错不起，话里说到会话", func() bool {
		if c = l.client("dev"); c.Pid != 0 {
			return true
		}
		for line := range strings.Lines(read(l.home + "/tasks/" + l.task + "/seat-dev.out")) { // 怎么措辞由写的人定，说到是会话的事就行
			if refused == "" && !strings.HasPrefix(line, "\t") && strings.Contains(line, "会话") {
				refused = strings.TrimSpace(line)
			}
		}
		return refused != ""
	})
	if strings.HasPrefix(refused, "panic: ") { // 用崩溃来报也行，只放过这一句
		refused, _, _ = strings.Cut(refused, " [recovered]")
		l.planned, l.plannedTimes = refused, 10
	}
	if c.Pid != 0 {
		sid, _ := unix.Getsid(c.Pid)
		// 它这一组号就是它自己；会话不是它的，守着的那个收不了它，自己收掉
		if born(c.Pid) == c.Born {
			syscall.Kill(-c.Pid, syscall.SIGKILL)
		}
		l.poll("起了的客户端收掉了", func() bool { return len(members(c.Pid)) == 0 })
		l.fail("座位不是会话的头一个进程（客户端 %d 所在的会话是 %d），照样起了客户端：以后它留下的后台进程会被当成别人的", c.Pid, sid)
	}
	l.must("stop") // 停妥以后再数：刚说完那句的时候，它可能还没来得及起
	if n := l.count(ev("open")); n != 0 {
		l.fail("座位说了不起（%s），还是起过 %d 次客户端", refused, n)
	}
}

// w4FindHome 搭一个最小的数据目录：飞轮那一格记在 wheel、开发在 editor，会话 orig；
// 一个活着的 sleep 冒充登记里的 fw run，测试自己拿着 run.lock，等于裁判在跑。
// sim 是冒充 Rex 的脚本：只认 REX_SERVER=private-test。
func w4FindHome(t *testing.T, sim string) (home string, env []string) {
	t.Helper()
	home = t.TempDir()
	dir := home + "/tasks/T1/"
	if err := os.MkdirAll(dir+"in", 0o700); err != nil {
		t.Fatal(err)
	}
	rex := home + "/simulator"
	if err := os.WriteFile(rex, []byte(sim), 0o700); err != nil {
		t.Fatal(err)
	}
	run := exec.Command("sleep", "60")
	run.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { run.Process.Kill(); run.Wait() })
	r := w4proc.Lookup(run.Process.Pid)
	r.Block = "wheel"
	b, _ := json.Marshal(w4proc.RunRecord{Record: r, Gen: "p1", JudgeGen: "j1", Since: task.Now()})
	write := func(name string, b []byte) {
		if err := os.WriteFile(dir+name, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("run.json", b)
	tree, id := home+"/tree", "1797966512729609000-82830179f255fe7c" // 开任务时发的编号
	if err := os.Mkdir(tree, 0o700); err != nil {
		t.Fatal(err)
	}
	write("spec.json", fmt.Appendf(nil, `{"tree": %q}`, tree))
	write("mailbox.json", fmt.Appendf(nil, "%q", id))
	b, _ = json.Marshal(map[string]any{"Home": home, "Task": "T1", "Instance": id, "Tree": tree, "Server": "private-test", "Mode": "rex", "Rex": rex, "Session": "orig",
		"Blocks": map[string]string{"run": "wheel", "dev": "editor"},
		"Panes":  map[string]any{"run": map[string]any{"Gen": "r1", "Phase": "ready", "Block": "wheel"}}})
	write("host.json", b)
	lock, err := os.OpenFile(dir+"run.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	return home, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "FW_HOME=" + home, "FW_HOST=rex", "REX_SERVER=private-test", "FW_REX=" + rex}
}

// w4Find 叫一次 find，等它自己退出（最多 15 秒），或者等它发出退场请求。返回发出的退场请求（没有就是空）。
func w4Find(t *testing.T, home string, env []string) (retire []task.Message, exited bool, out string) {
	t.Helper()
	c := exec.Command(built.fw, "ctl", "find", "T1")
	c.Env = env
	var buf strings.Builder
	c.Stdout, c.Stderr = &buf, &buf
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	defer func() {
		select {
		case <-done:
		default:
			c.Process.Kill()
			<-done
		}
	}()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		files, _ := filepath.Glob(home + "/tasks/T1/in/*.json")
		for _, f := range files {
			var m task.Message
			if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &m) == nil && m.Op == "retire" {
				retire = append(retire, m)
			}
		}
		if len(retire) > 0 {
			return retire, false, buf.String()
		}
		select {
		case <-done:
			return nil, true, buf.String()
		default:
		}
	}
	return nil, false, buf.String()
}

// 1f：find 时列格查不清（另一个会话列不出），把“不知道”当成“飞轮那一格没了”，先请正在干活的裁判退场。
// 再查还是不清，新的又不开，结果谁也没在跑。规则四：查不清不等于没有，确认那一格确实不在之前不许请它退。
func TestFindDoesNotRetireOnUnclearPanes(t *testing.T) {
	t.Parallel()
	home, env := w4FindHome(t, `#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
case "$2 $3" in
  "ls --json") echo '{"sessions":[{"session_id":"orig"},{"session_id":"other"}]}' ;;
  "block ls") if test "$5" = orig; then echo '{"blocks":[{"block_id":"editor"}]}'; else exit 1; fi ;;
  *) exit 1 ;;
esac
`)
	retire, _, out := w4Find(t, home, env)
	if len(retire) > 0 {
		t.Fatalf("另一个会话列不出，飞轮那一格在不在查不清，find 却请正在干活的裁判退场了：%+v（find 输出：%s）", retire, out)
	}
}

// 1f 的后半：飞轮那一格确实没了（所有会话都列清了，哪儿都没有它），find 请裁判退场是对的；
// 可退场请求不说请哪一代退，重放、迟到的时候会把接班的那一个也赶走。规则一：说的话要对得上是哪一代。
func TestRetireNamesWhichJudge(t *testing.T) {
	t.Parallel()
	home, env := w4FindHome(t, `#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
case "$2 $3" in
  "ls --json") echo '{"sessions":[{"session_id":"orig"},{"session_id":"other"}]}' ;;
  "block ls") if test "$5" = orig; then echo '{"blocks":[{"block_id":"editor"}]}'; else echo '{"blocks":[]}'; fi ;;
  *) exit 1 ;;
esac
`)
	retire, exited, out := w4Find(t, home, env)
	if len(retire) == 0 {
		t.Fatalf("飞轮那一格确实没了，find 没请旧裁判退场（自己退出了：%v；输出：%s）", exited, out)
	}
	for _, m := range retire {
		if m.JudgeGen != "j1" {
			t.Fatalf("退场请求是 %+v，没说请的是登记着的那一代裁判（j1）：迟到或重放时会把接班的那一个也赶走", m)
		}
	}
}
