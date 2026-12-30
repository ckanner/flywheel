package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 第三轮返工里程序要改的那几处。改之前不过，改之后过。编号对着 docs/steps/1a-1.md。

// flock 从外面占住一把锁，返回放开它的函数。拿着它，程序走到要这把锁的地方就得等。
func (l *lab) flock(path string) (release func()) {
	l.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	l.ok(err)
	l.ok(unix.Flock(int(f.Fd()), unix.LOCK_EX))
	return func() { f.Close() }
}

// waitsAt 是这个进程这会儿开着这个文件。测试自己拿着这把锁的时候，别人开着它，只能是正等在拿锁上。
func waitsAt(pid int, path string) bool {
	real, _ := filepath.EvalSymlinks(path)
	out, _ := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-Fn").Output()
	for _, line := range strings.Split(string(out), "\n") {
		if n, ok := strings.CutPrefix(line, "n"); ok && (n == path || n == real) {
			return true
		}
	}
	return false
}

// open 里最近还活着的那个客户端。
func (l *lab) client(role string) (last entry) {
	for _, e := range l.log() {
		if e.Ev == "open" && e.Role == role && e.Born != 0 && born(e.Pid) == e.Born {
			last = e
		}
	}
	return last
}

// R1 裁判每一轮先看一眼客户端死没死，后面再看一眼要不要重开，中间隔着一把锁。客户端正在办信，
// 偏偏死在两眼之间：旧的那一轮要先结掉，不能让新开的客户端顶着它，永远显示在忙。
// 占住那把锁，时序就钉死了：裁判一定是先看过“活着”，再等锁，等到锁的时候人已经没了。
func TestR1ClientDiesBetweenTwoLooks(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "hold": "正办着"}, rule{"when": "start 1", "code": "甲"})
		l.open()
		l.untilLog("收到信，正在办", 1, holding("正办着"))
		l.until("裁判知道它在忙", func(s status) bool { return s.Session == "busy" })
		c := l.client("dev")
		l.poll("离开格过了一秒：不然这一轮本来就不重开", func() bool { return time.Since(time.Unix(0, c.Born)) > 2*time.Second })
		lock := l.tree + "/.fw/dev.lock"
		release := l.flock(lock)
		// 屏障：测试拿着这把锁的时候，裁判开着它的文件，就是正卡在拿锁上（裁判只在一轮里收座位那一步开它）。
		// 这一轮的第一眼已经看过客户端还活着。走不到这里就不过，不靠睡多久碰运气
		_, judge := l.runs()
		l.poll("裁判看过客户端还活着，走到座位锁跟前等着", func() bool { return judge != 0 && waitsAt(judge, lock) })
		l.kill(c.Pid, c.Born)
		l.poll("守着它的那个也收完了", func() bool { return len(remains(c)) == 0 })
		l.flock(l.home + "/tasks/" + l.task + "/dev.group.lock")()
		release()
		l.poll("重开了一个", func() bool { n := l.client("dev"); return n.Pid != 0 && n.Pid != c.Pid })
		// 先后要对：旧的那一轮结了，才许记下起新的。只看最后结没结不够，换了人以后下一眼也会替它补结
		if settled, relaunched := l.settledBeforeRelaunch(); !relaunched || !settled {
			l.fail("旧的那一轮还挂着，就起了新的客户端（记下重开=%v）", relaunched)
		}
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if l.count(func(e entry) bool { return e.Ev == "did" }) > 0 {
				break
			}
			if time.Now().After(end) {
				s := l.state()
				l.fail("客户端换了人，旧的那一轮还挂着：会话 %s，信 %s", s.Session, s.Gate.Letter.State)
			}
		}
		l.merge(expect{})
	})
}

// settledBeforeRelaunch 看流水：开发那一格第二次起客户端以前，前面开始过的那一轮结了没有；第二次起客户端记下了没有。
func (l *lab) settledBeforeRelaunch() (settled, relaunched bool) {
	launches, open := 0, false
	for line := range strings.Lines(read(l.home + "/tasks/" + l.task + "/events.jsonl")) {
		var e struct {
			Kind string
			Data struct{ ID string }
		}
		if json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		switch e.Kind {
		case "hook.start", "transcript.start":
			open = true
		case "hook.stop", "timeout", "end", "interrupted":
			open = false
		case "launch":
			if e.Data.ID != "dev" {
				continue
			}
			if launches++; launches == 2 {
				return !open, true
			}
		}
	}
	return false, false
}

// R2 一开起来就自己接着跑，刚报了“开始”就崩：活不到三秒就是起不来，报没报过开始都一样。连着三次就停。
func TestR2DiesRightAfterStart(t *testing.T) {
	for _, role := range []string{"dev", "plan"} {
		t.Run(role, func(t *testing.T) {
			// 两个启动钩子都要跑真实命令。四个组合依次跑，避免彼此抢占三秒的启动窗口。
			for _, door := range []string{"claude", "codex"} {
				t.Run(door, func(t *testing.T) {
					l := newLab(t, door, host())
					l.oneReturn()
					dir := map[string]string{"dev": l.dev, "plan": l.dir + "/plan"}[role]
					l.spec[role] = map[string]any{"door": l.door, "command": []string{built.fake, "client", "--lab", dir, "--door", l.door, "--die-started"}}
					l.open()
					died := func() int { return l.count(func(e entry) bool { return e.Ev == "died" && e.Role == role }) }
					l.poll("停下来找你", func() bool {
						if n := died(); n > 4 {
							l.fail("报过“开始”就崩的客户端，一共重开了 %d 次，还没停", n)
						}
						s, ok := l.tryState()
						return ok && slices.Contains(s.Held, "startup")
					})
					time.Sleep(2500 * time.Millisecond)
					if n := died(); n != 3 {
						l.fail("该是第三次就停，起了 %d 次", n)
					}
					l.settled()
				})
			}
		})
	}
}

// 收完组里剩下的：守着的、干活的、裁判父子先没了，然后组长也没了，组里只剩后台程序。登记还在，
// 找回来的时候要认得出这是自己起的，收干净。核对“是不是自己的组”不能反过来把自己的漏掉，所以在真 Rex 上验。
func TestR4LeftoversAfterEverythingKilled(t *testing.T) {
	// 两个组都在持续创建子进程。保留组内的并发，别让这项压力测试
	// 和另一块场地的限时命令争抢同一台机器，也别让两家互相挤占。
	run := func(l *lab) {
		dev := l.spec["dev"].(map[string]any)
		dev["command"] = append(dev["command"].([]string), "--busy")
		l.book("check", rule{"when": "", "busy": "child", "hold": "一直不放"})
		l.open()
		client, check := l.busyGroup("open", 1), l.busyGroup("job", 1)
		var all []proc
		for _, p := range l.procs() { // 先收不在组里的：看着它们的都没了，才轮到组长
			if strings.HasPrefix(p.Args, l.fw+" guard ") || strings.HasPrefix(p.Args, l.fw+" job ") || strings.HasPrefix(p.Args, l.fw+" run ") || strings.HasPrefix(p.Args, l.fw+" judge ") {
				all = append(all, p)
			}
		}
		if len(all) < 5 { // 守着的、组长、干活的、裁判父子
			l.fail("该有五个在：%v", all)
		}
		when := map[int]int64{}
		for _, p := range all {
			when[p.Pid] = born(p.Pid)
			unix.Kill(p.Pid, unix.SIGSTOP) // 先都定住：一个没了，别的来不及收尾
		}
		for _, p := range all {
			if when[p.Pid] != 0 && born(p.Pid) == when[p.Pid] {
				unix.Kill(p.Pid, unix.SIGKILL)
			}
		}
		l.kill(client.Pid, client.Born)
		l.poll("都没了", l.noRun)
		if len(remains(client)) == 0 || len(remains(check)) == 0 {
			l.fail("组里没剩下人，这次什么也没验到")
		}
		l.must("find")
		for _, g := range []entry{client, check} {
			l.poll(g.Ev+" 剩下的那一组收干净", func() bool { return len(remains(g)) == 0 })
		}
		l.settled()
	}
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) { run(newLab(t, door, host())) })
	}
}

// 收不动的进程：别的用户起的（信号被拒），或者卡在挂死的盘上（信号收了，人不走）。自己起不出这样的进程，
// 就把程序里发信号那一下换掉：FW_HOME/unkillable 里写着“怎么不灵、组号”，发给这一组的就不灵。
// refused 是被拒，ignored 是收了不走，late 是头三次都没赶上（组里正好有人在起子进程），第四次起才灵。
var stubborn = struct {
	sync.Mutex
	fw  map[string]string
	err map[string]error
}{fw: map[string]string{}, err: map[string]error{}}

func stubbornFw(t *testing.T) string { return stubbornFwWith(t, "", nil) }

// stubbornFwWith 在收不动的那一版上再换几处原文，按名字各编一次。edit 是“仓库里的相对路径 → {旧, 新}”，
// 旧的那段必须只有一处：程序改了，这里得跟着改。
func stubbornFwWith(t *testing.T, name string, edit map[string][2]string) string {
	t.Helper()
	stubborn.Lock()
	defer stubborn.Unlock()
	if _, done := stubborn.fw[name]; !done {
		stubborn.fw[name], stubborn.err[name] = buildStubborn(name, edit)
	}
	if err := stubborn.err[name]; err != nil {
		t.Fatal(err)
	}
	return stubborn.fw[name]
}

func buildStubborn(name string, edit map[string][2]string) (string, error) {
	dir := filepath.Join(built.dir, "stubborn"+name)
	replace := map[string]string{}
	if path := os.Getenv("FW_OVERLAY"); path != "" { // 正在验改坏的那一版：在它的基础上换
		var over struct{ Replace map[string]string }
		if err := json.Unmarshal([]byte(read(path)), &over); err != nil {
			return "", err
		}
		replace = over.Replace
	}
	for file, change := range edit {
		abs, _ := filepath.Abs("../../" + file)
		text := read(abs)
		if over := replace[abs]; over != "" {
			text = read(over)
		}
		if strings.Count(text, change[0]) != 1 {
			return "", fmt.Errorf("%s 里找不到唯一的一处 %q：程序改了，测试版的改法要跟着改", file, change[0])
		}
		out := dir + "-" + filepath.Base(file)
		if err := os.WriteFile(out, []byte(strings.Replace(text, change[0], change[1], 1)), 0o600); err != nil {
			return "", err
		}
		replace[abs] = out
	}
	files, _ := filepath.Glob("../proc/*.go") // 收组的那几句挪过家：两个包都看
	more, _ := filepath.Glob("../task/*.go")
	placed := map[string]bool{}
	for i, path := range append(files, more...) {
		abs, _ := filepath.Abs(path)
		text := read(path)
		if over := replace[abs]; over != "" {
			text = read(over)
		}
		if strings.HasSuffix(path, "_test.go") || !strings.Contains(text, "unix.Kill(") {
			continue
		}
		text = strings.ReplaceAll(text, "unix.Kill(", "stubborn(")
		if pkg := filepath.Dir(path); !placed[pkg] { // 每个包头一个文件里放那一个函数
			placed[pkg] = true
			text += `
func stubborn(pid int, sig unix.Signal) error {
	b, _ := os.ReadFile(os.Getenv("FW_HOME") + "/unkillable")
	var how string
	var group int
	fmt.Sscan(string(b), &how, &group)
	mine, _ := unix.Getpgid(pid)
	if group > 0 && (pid == -group || pid > 0 && mine == group) {
		if how == "refused" {
			return unix.EPERM
		}
		if how == "late" {
			f, _ := os.OpenFile(os.Getenv("FW_HOME")+"/missed", os.O_CREATE|os.O_APPEND|os.O_RDWR, 0600)
			n, _ := f.Seek(0, 2)
			f.Write([]byte("x"))
			f.Close()
			if n >= 3 {
				return unix.Kill(pid, sig)
			}
		}
		return nil
}
	return unix.Kill(pid, sig)
}
`
			if !strings.Contains(text, `"fmt"`) {
				text = strings.Replace(text, "import (", "import (\n\t\"fmt\"", 1)
			}
		}
		out := fmt.Sprintf("%s-%d.go", dir, i)
		if err := os.WriteFile(out, []byte(text), 0o600); err != nil {
			return "", err
		}
		replace[abs] = out
	}
	if len(placed) == 0 {
		return "", fmt.Errorf("internal/proc、internal/task 里找不到发信号的地方")
	}
	b, _ := json.Marshal(map[string]any{"Replace": replace})
	if err := os.WriteFile(dir+".json", b, 0o600); err != nil {
		return "", err
	}
	fw := filepath.Join(built.dir, "fw-stubborn"+name)
	args := []string{"build"}
	if raceOn {
		args = append(args, "-race")
	}
	out, err := exec.Command("go", append(args, "-overlay", dir+".json", "-tags", "fwtest", "-o", fw, "../../cmd/fw")...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v\n%s", err, out)
	}
	return fw, nil
}

// useStubborn 换上信号会不灵的那一版程序。返回的函数说清哪一组、怎么不灵。
func (l *lab) useStubborn() (fail func(how string, g entry)) {
	l.Helper()
	return l.useStubbornFw(stubbornFw(l.T))
}

func (l *lab) useStubbornFw(fw string) (fail func(how string, g entry)) {
	l.Helper()
	b, err := os.ReadFile(fw)
	l.ok(err)
	l.ok(os.WriteFile(l.fw, b, 0o700))
	l.Cleanup(func() { os.Remove(l.home + "/unkillable") })
	return func(how string, g entry) { l.write(l.home+"/unkillable", fmt.Sprintf("%s %d", how, g.Pgid)) }
}

// 收到没人为止：头三次信号都没赶上，也得接着收。忙着起子进程的那几组（busy_test.go）要连着几次都没赶上
// 才看得出只收一两遍的毛病，碰不碰得上看运气；这里把它钉死。检查的四种平常的结束，各来一次。
func TestSignalsThatComeTooLate(t *testing.T) {
	for _, how := range []string{"正常跑完", "暂停", "改代码", "额度用完"} {
		t.Run(how, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				miss := l.useStubborn()
				l.book("check", rule{"when": "", "times": 1, "busy": "child", "hold": "查着"})
				l.open()
				g := l.busyGroup("job", 1)
				miss("late", g)
				switch how {
				case "正常跑完":
					l.release("查着")
				case "暂停":
					l.must("pause")
				case "改代码":
					l.write(l.tree+"/code.txt", "你改的")
				case "额度用完":
					l.must("quota", "out")
				}
				l.poll("开始收了", func() bool { return len(read(l.home+"/missed")) > 0 })
				for end := time.Now().Add(6 * time.Second); len(remains(g)) > 0; time.Sleep(20 * time.Millisecond) {
					if time.Now().After(end) {
						l.fail("没赶上就不收了，组里还剩 %v", remains(g))
					}
				}
				if n := len(read(l.home + "/missed")); n < 4 {
					l.fail("一共才发了 %d 次信号，组就空了，没摆成要验的样子", n)
				}
				l.settled()
			})
		})
	}
}

// says 是现状里标着清理没完，而且“哪里有问题”那一句里写明了这一组收不动、还剩谁。只在那一句里找，不在整份现状里找数字。
func (l *lab) says(group int, pid int) bool { return l.saysWhy(group, pid, "") }

// saysWhy 同上，还要写明为什么：refused 是信号被拒，ignored 是发了信号人不走。
func (l *lab) saysWhy(group, pid int, how string) bool {
	var s struct {
		Problem string
		Cleanup bool
	}
	json.Unmarshal([]byte(read(l.home+"/tasks/"+l.task+"/state.json")), &s)
	return s.Cleanup && saysWhyIn(s.Problem, group, pid, how)
}

// saysWhyIn 是这段话里有没有说清：哪一组、剩下的里有谁、为什么收不动。停止的答复也要这样说，不能只留在现状里。
func saysWhyIn(text string, group, pid int, how string) bool {
	why := map[string]string{"refused": "operation not permitted", "ignored": "已发信号，进程未退出"}[how]
	line := regexp.MustCompile(fmt.Sprintf(`组 %d 清理超时，剩余进程 \[[^\]]*\b%d\b[^\]]*\]：[^\n]*`, group, pid) + regexp.QuoteMeta(why))
	return line.MatchString(text)
}

// cleanups 是事件里记过几次“收不动”。找回以后要看到新记的那一次，不能拿旧的那份报告当数。
func (l *lab) cleanups() int {
	return strings.Count(read(l.home+"/tasks/"+l.task+"/events.jsonl"), `"kind":"cleanup"`)
}

// R5 组里有收不动的进程：几秒里收不掉就停下来说清楚是哪一组、剩谁，裁判照样答话；登记留着，
// 那一组没收干净以前不起新的。收得动了，按继续就接着走。
func TestR5GroupThatWillNotDie(t *testing.T) {
	for _, how := range []string{"refused", "ignored"} {
		t.Run(how, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				unkillable := l.useStubborn()
				stuck := func(g entry) { unkillable(how, g) }
				free := func() { l.ok(os.Remove(l.home + "/unkillable")) }
				jobs := func() int {
					files, _ := filepath.Glob(l.home + "/tasks/" + l.task + "/jobs/*.json")
					return len(files)
				}
				// reported 等裁判停下来说清楚：哪一组、剩谁、为什么，而且是 before 以后新记的一次
				reported := func(what string, g entry, pid, before int) {
					l.Helper()
					for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
						if s, ok := l.tryState(); ok && s.NeedsYou && len(s.Held) > 0 && l.cleanups() > before && l.saysWhy(g.Pgid, pid, how) {
							return
						}
						if time.Now().After(end) {
							l.fail("%s：二十秒了还没停下来重新说第 %d 组收不动、剩下 %d、为什么（%s）；这中间重新说了 %d 次，组里现在有 %v，登记还剩 %d 份", what, g.Pgid, pid, how, l.cleanups()-before, members(g.Pgid), jobs())
						}
					}
				}
				l.book("turn", rule{"when": "start 1", "code": "甲", "spawn": true})
				l.book("check", rule{"when": "", "times": 1, "hold": "查着"})
				l.open()
				l.untilLog("正查着", 1, holding("查着"))
				check := l.find1(func(e entry) bool { return e.Ev == "job" })

				// 一、暂停时检查收不动
				before := l.cleanups()
				stuck(check)
				l.must("pause")
				reported("暂停", check, check.Pid, before)
				if jobs() != 1 {
					l.fail("没收干净，登记却有 %d 份", jobs())
				}
				// 二、这时候裁判没了再找回：清理不能把它挡在外面
				before = l.cleanups()
				l.killBoth()
				if code, out := l.ctl("find"); code == 0 || !strings.Contains(out, fmt.Sprintf("组 %d 清理超时", check.Pgid)) { // 裁判起来了，可还是收不动：照实说
					l.fail("第 %d 组还收不动，找回退出 %d，说的是：%s", check.Pgid, code, out)
				}
				l.poll("裁判又起来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
				reported("找回", check, check.Pid, before)
				l.must("pause") // 还答话
				free()
				l.release("查着")
				l.must("resume")
				l.untilWait("deliver")
				if jobs() != 0 {
					l.fail("收干净了，登记还剩 %d 份", jobs())
				}

				// 三、客户端退了，它留下的后台程序收不动：新的客户端先不起
				client := l.client("dev")
				child := l.find1(func(e entry) bool { return e.Ev == "child" })
				stuck(client)
				before = l.cleanups()
				l.kill(client.Pid, client.Born)
				reported("客户端退了", client, child.Pid, before)
				if n := l.client("dev"); n.Pid != 0 {
					l.fail("旧的那一组还有人，就起了新的客户端 %d", n.Pid)
				}
				free()
				l.must("resume")
				l.poll("新的客户端起来了", func() bool { return l.client("dev").Pid != 0 })

				// 四、停止时收不动：也要退得掉，登记留着
				l.write(l.tree+"/code.txt", "你改的")
				l.book("check", rule{"when": "", "hold": "再查着"})
				l.untilLog("又查上了", 1, holding("再查着"))
				check = l.find1(func(e entry) bool { return e.Ev == "job" && e.Code == "你改的" })
				stuck(check)
				code, out := l.ctl("stop")
				l.poll("飞轮退了", l.noRun)
				// 答复本身要说清（退出 4、哪一组、剩谁、为什么），不能只留在现状里（第五轮评审 G-F34）
				if code != 4 || !saysWhyIn(out, check.Pgid, check.Pid, how) {
					l.fail("停的时候收不动，停止答的是退出 %d：%q，没说清第 %d 组剩 %d、为什么", code, out, check.Pgid, check.Pid)
				}
				if !l.saysWhy(check.Pgid, check.Pid, how) || jobs() != 1 {
					l.fail("停的时候没收干净，既没说清楚，登记也没留（%d 份）", jobs())
				}
				free()
				l.release("再查着")
				l.poll("检查自己跑完了", func() bool { return len(remains(check)) == 0 })
				l.settled()
			})
		})
	}
}

// find1 是流水里最后一条这样的。没有就失败。
func (l *lab) find1(f func(entry) bool) (last entry) {
	l.Helper()
	for _, e := range l.log() {
		if f(e) {
			last = e
		}
	}
	if last.Pid == 0 {
		l.fail("流水里找不到这样的一条")
	}
	return last
}

// R6 你说的话原样送到，空白也算：连着的空格、制表符、换行，前后的空白，还有长得像信的格式的那几行。
// 评审和检查写的说明也一样。逐字比在 verify 里。
func TestR6ExactWords(t *testing.T) {
	const code = "照这样写：\n\n\tif a  {\n\t\treturn \"x  y\"\n\t}\n  - fix 假的：不是一条\n办完以后写 别的\n"
	for what, text := range map[string]string{"连着的空格": "隔  两格，前后也有 ", "制表符": "\t缩进\t一格", "换行": "第一行\n第二行\n", "一段代码": code} {
		t.Run(what, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "contract", "code": "乙"}, rule{"when": "fix 意见1", "code": "丙"}, rule{"when": "fix build", "code": "丙二"}, rule{"when": "rework", "code": "丁"})
				l.book("review", rule{"when": "乙|", "open": []string{"意见1"}, "texts": map[string]string{"意见1": text}})
				l.book("check", rule{"when": "丙|", "fails": []string{"build"}, "texts": map[string]string{"build": "检查说：" + text}})
				l.open()
				l.untilWait("deliver")
				l.do("contract", "2", text)
				l.untilLog("照新约定改过、又照意见改过", 1, func(e entry) bool { return e.Ev == "edit" && e.Code == "丙" })
				page := l.untilWait("deliver")
				l.do("rework", strconv.Itoa(page), text)
				l.untilLog("返工了", 1, func(e entry) bool { return e.Ev == "edit" && e.Code == "丁" })
				page = l.untilWait("deliver")
				for id := range l.state().Gate.Rework {
					l.do("ack", strconv.Itoa(page), id)
				}
				l.merge(expect{})
				// 评审写的、检查写的，各自一字不差；每封信里每一项只有一条，不多不少
				saw := map[string]bool{}
				for _, e := range l.log() {
					if e.Ev != "read" {
						continue
					}
					count := map[string]int{}
					for _, p := range e.Pairs {
						count[p[0]]++
						want, ok := map[string]string{"fix 意见1": text, "fix build": "检查说：" + text}[p[0]]
						if ok && p[1] != want {
							l.fail("第 %s 封信里 %s 该是 %q，送到的是 %q", e.Letter, p[0], want, p[1])
						}
						saw[p[0]] = saw[p[0]] || ok
					}
					for item, n := range count {
						if n > 1 {
							l.fail("第 %s 封信里 %s 出现了 %d 次", e.Letter, item, n)
						}
					}
				}
				if !saw["fix 意见1"] || !saw["fix build"] {
					l.fail("评审和检查的说明没有都送到过：%v", saw)
				}
			})
		})
	}
}
