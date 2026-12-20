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
		release := l.flock(l.tree + "/.fw/dev.lock")
		time.Sleep(500 * time.Millisecond) // 五十毫秒看一轮，够它走到这把锁跟前等着
		l.kill(c.Pid, c.Born)
		l.poll("守着它的那个也收完了", func() bool { return len(remains(c)) == 0 })
		l.flock(l.home + "/tasks/" + l.task + "/dev.group.lock")()
		release()
		l.poll("重开了一个", func() bool { n := l.client("dev"); return n.Pid != 0 && n.Pid != c.Pid })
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

// R2 一开起来就自己接着跑，刚报了“开始”就崩：活不到三秒就是起不来，报没报过开始都一样。连着三次就停。
func TestR2DiesRightAfterStart(t *testing.T) {
	for _, role := range []string{"dev", "plan"} {
		t.Run(role, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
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
		})
	}
}

// 收完组里剩下的：守着的、干活的、裁判父子先没了，然后组长也没了，组里只剩后台程序。登记还在，
// 找回来的时候要认得出这是自己起的，收干净。核对“是不是自己的组”不能反过来把自己的漏掉，所以在真 Rex 上验。
func TestR4LeftoversAfterEverythingKilled(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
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
		l.poll("都没了", func() bool { p, j := l.runs(); return p == 0 && j == 0 })
		if len(remains(client)) == 0 || len(remains(check)) == 0 {
			l.fail("组里没剩下人，这次什么也没验到")
		}
		l.must("find")
		for _, g := range []entry{client, check} {
			l.poll(g.Ev+" 剩下的那一组收干净", func() bool { return len(remains(g)) == 0 })
		}
		l.settled()
	})
}

// 收不动的进程：别的用户起的（信号被拒），或者卡在挂死的盘上（信号收了，人不走）。自己起不出这样的进程，
// 就把程序里发信号那一下换掉：FW_HOME/unkillable 里写着“怎么不灵、组号”，发给这一组的就不灵。
// refused 是被拒，ignored 是收了不走，late 是头三次都没赶上（组里正好有人在起子进程），第四次起才灵。
var stubborn struct {
	sync.Once
	fw  string
	err error
}

func stubbornFw(t *testing.T) string {
	t.Helper()
	stubborn.Do(func() {
		dir := filepath.Join(built.dir, "stubborn")
		replace := map[string]string{}
		if path := os.Getenv("FW_OVERLAY"); path != "" { // 正在验改坏的那一版：在它的基础上换
			var over struct{ Replace map[string]string }
			if stubborn.err = json.Unmarshal([]byte(read(path)), &over); stubborn.err != nil {
				return
			}
			replace = over.Replace
		}
		files, _ := filepath.Glob("../proc/*.go")
		changed := 0
		for i, path := range files {
			abs, _ := filepath.Abs(path)
			text := read(path)
			if over := replace[abs]; over != "" {
				text = read(over)
			}
			if strings.HasSuffix(path, "_test.go") || !strings.Contains(text, "unix.Kill(") {
				continue
			}
			changed += strings.Count(text, "unix.Kill(")
			text = strings.ReplaceAll(text, "unix.Kill(", "stubborn(")
			if changed == strings.Count(text, "stubborn(") { // 第一个文件里放那一个函数
				text += `
func stubborn(pid int, sig unix.Signal) error {
	b, _ := os.ReadFile(task.Home + "/unkillable")
	var how string
	var group int
	fmt.Sscan(string(b), &how, &group)
	mine, _ := unix.Getpgid(pid)
	if group > 0 && (pid == -group || pid > 0 && mine == group) {
		if how == "refused" {
			return unix.EPERM
		}
		if how == "late" {
			f, _ := os.OpenFile(task.Home+"/missed", os.O_CREATE|os.O_APPEND|os.O_RDWR, 0600)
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
			if stubborn.err = os.WriteFile(out, []byte(text), 0o600); stubborn.err != nil {
				return
			}
			replace[abs] = out
		}
		if changed == 0 {
			stubborn.err = fmt.Errorf("internal/proc 里找不到发信号的地方")
			return
		}
		b, _ := json.Marshal(map[string]any{"Replace": replace})
		if stubborn.err = os.WriteFile(dir+".json", b, 0o600); stubborn.err != nil {
			return
		}
		stubborn.fw = filepath.Join(built.dir, "fw-stubborn")
		args := []string{"build"}
		if raceOn {
			args = append(args, "-race")
		}
		out, err := exec.Command("go", append(args, "-overlay", dir+".json", "-tags", "fwtest", "-o", stubborn.fw, "../../cmd/fw")...).CombinedOutput()
		if err != nil {
			stubborn.err = fmt.Errorf("%v\n%s", err, out)
		}
	})
	if stubborn.err != nil {
		t.Fatal(stubborn.err)
	}
	return stubborn.fw
}

// useStubborn 换上信号会不灵的那一版程序。返回的函数说清哪一组、怎么不灵。
func (l *lab) useStubborn() (fail func(how string, g entry)) {
	l.Helper()
	b, err := os.ReadFile(stubbornFw(l.T))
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

// says 是现状里有没有写明这一组、还剩谁。
func (l *lab) says(group int, pid int) bool {
	text := read(l.home + "/tasks/" + l.task + "/state.json")
	has := func(n int) bool { return regexp.MustCompile(fmt.Sprintf(`\b%d\b`, n)).MatchString(text) }
	var s struct{ Problem string }
	json.Unmarshal([]byte(text), &s)
	return s.Problem != "" && has(group) && has(pid)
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
				reported := func(what string, g entry, pid int) {
					l.Helper()
					for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
						if s, ok := l.tryState(); ok && s.NeedsYou && len(s.Held) > 0 && l.says(g.Pgid, pid) {
							return
						}
						if time.Now().After(end) {
							l.fail("%s：二十秒了还没停下来说第 %d 组收不动、剩下 %d", what, g.Pgid, pid)
						}
					}
				}
				l.book("turn", rule{"when": "start 1", "code": "甲", "spawn": true})
				l.book("check", rule{"when": "", "times": 1, "hold": "查着"})
				l.open()
				l.untilLog("正查着", 1, holding("查着"))
				check := l.find1(func(e entry) bool { return e.Ev == "job" })

				// 一、暂停时检查收不动
				stuck(check)
				l.must("pause")
				reported("暂停", check, check.Pid)
				if jobs() != 1 {
					l.fail("没收干净，登记却有 %d 份", jobs())
				}
				// 二、这时候裁判没了再找回：清理不能把它挡在外面
				l.killBoth()
				l.must("find")
				l.poll("裁判又起来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
				reported("找回", check, check.Pid)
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
				l.kill(client.Pid, client.Born)
				reported("客户端退了", client, child.Pid)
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
				l.ctl("stop")
				l.poll("飞轮退了", func() bool { p, j := l.runs(); return p == 0 && j == 0 })
				if !l.says(check.Pgid, check.Pid) || jobs() != 1 {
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
				l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "contract", "code": "乙"}, rule{"when": "fix 意见1", "code": "丙"}, rule{"when": "rework", "code": "丁"})
				l.book("review", rule{"when": "乙|", "open": []string{"意见1"}, "texts": map[string]string{"意见1": text}})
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
				for _, e := range l.log() {
					if got, ok := e.Texts["fix 意见1"]; e.Ev == "read" && ok && got != text {
						l.fail("评审写的是 %q，信里送到的是 %q", text, got)
					}
				}
			})
		})
	}
}
