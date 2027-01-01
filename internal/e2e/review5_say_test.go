package e2e

import (
	_ "embed"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// 话里叫人敲的命令：每一句，在人可能站的每一个地方，抠出来原样敲。开了任务以后只认记下的，人站在哪儿都一样。

// r5Word 是命令行里的一个词，带特别的字的用引号括好。
const r5Word = `(?:'[^']*'|\\'|[^\s'"\\，。；：、（）“”<>])+`

// r5Command 认得出话里叫人敲的命令：前面一律写明是哪个数据目录。后面跟着的编号、角色、选项也算。
var r5Command = regexp.MustCompile(`FW_HOME=` + r5Word + ` fw ctl [a-z]+ ` + r5Word + `(?: (?:dev|plan|back|review|keep|fresh|[0-9]+)\b)*`)

// r5Places 是人可能站的地方：只有这几样环境。
func (l *lab) r5Places() map[string][]string {
	l.Helper()
	id := func(dir string) string {
		return strings.Fields(strings.Trim(read(dir+"/mailbox.json"), "\"\n") + " 1-没有")[0]
	}
	client := func(task, root string) []string {
		return []string{"FW_HOME=" + l.home, "FW_TASK=" + task, "FW_TASK_ROOT=" + root, "FW_SEAT=dev", "FW_LAUNCH=1", "FW_PID=1", "FW_SEAT_GEN=旧的"}
	}
	return map[string][]string{
		"普通终端":        nil,
		"客户端里":        append(client(l.task, id(l.taskDir())), "FW_HOST="+l.host),
		"别的任务的格子里":    append(client("T9", "1797966512729609000-82830179f255fe7c"), l.elsewhere(), "FW_HOST=rex", "REX_BLOCK=block:00000000-0000-0000-0000-000000000000"),
		"HOME 不一样的终端": {"HOME=" + l.dir + "/别人的家"},
		"别的数据目录下":     {"FW_HOME=" + l.dir + "/别处的 h", l.elsewhere(), "FW_HOST=rex", "FW_REX=/没有这个程序"},
	}
}

// r5Shell 让现状里的命令在 l.place 的环境中原样执行。
func (l *lab) r5Shell() func(string) *exec.Cmd {
	l.Helper()
	bin := l.dir + "/typed"
	l.ok(os.MkdirAll(bin, 0o700))
	if err := os.Symlink(l.fw, bin+"/fw"); err != nil && !os.IsExist(err) {
		l.fail("%v", err)
	}
	place, ok := l.r5Places()[l.place]
	if !ok && l.place != "" {
		l.fail("没有这个地方：%s", l.place)
	}
	return func(line string) *exec.Cmd {
		c := exec.Command("/bin/sh", "-c", line)
		c.Dir = l.dir
		c.Env = append([]string{"PATH=" + bin + ":" + l.path(), "HOME=" + l.dir + "/user", "TMPDIR=" + os.TempDir(), "USER=" + os.Getenv("USER")}, place...)
		return c
	}
}

// r5Follow 站在 l.place 那里，把话里的命令原样敲一遍，每一条都要成，返回敲了哪几条（自己这个数据目录的，不写 FW_HOME 那一段）。
func (l *lab) r5Follow(said string) (typed []string) {
	l.Helper()
	shell := l.r5Shell()
	if all, whole := strings.Count(said, "fw ctl "), len(r5Command.FindAllString(said, -1)); all != whole {
		l.fail("话里有 %d 条命令，写明数据目录的只有 %d 条：%s", all, whole, said)
	}
	for _, line := range r5Command.FindAllString(said, -1) {
		short := line
		if home, rest, ok := strings.Cut(line, " fw ctl "); ok {
			if out, err := exec.Command("/bin/sh", "-c", home+`; printf %s "$FW_HOME"`).Output(); err == nil && string(out) == l.home {
				short = "fw ctl " + rest
			}
		}
		if slices.Contains(typed, short) {
			continue
		}
		typed = append(typed, short)
		c := shell(line)
		if out, err := c.CombinedOutput(); err != nil {
			l.fail("站在%s，照话敲 %q，敲不成（%v）：%s\n那句话是：%s", l.place, line, err, out, said)
		}
	}
	return typed
}

func (l *lab) r5Follows(said string, want ...string) {
	l.Helper()
	if typed := l.r5Follow(said); !slices.Equal(typed, want) {
		l.fail("该叫人敲 %q，叫人敲的是 %q：%s", want, typed, said)
	}
}

// r5Typed 是手敲的一条，环境是 l.place 那几样，数据目录是这一件的。
func (l *lab) r5Typed(args ...string) (int, string) {
	l.Helper()
	extra := slices.DeleteFunc(slices.Clone(l.r5Places()[l.place]), func(kv string) bool { return strings.HasPrefix(kv, "FW_HOME=") })
	return l.at(append(extra, "FW_HOME="+l.home), args...)
}

func (l *lab) r5Other(home, task string, f func()) {
	l.Helper()
	h, was := l.home, l.task
	l.home, l.task = home, task
	f()
	l.home, l.task = h, was
}

// CI runs each place in its own process. Check the whole inventory even
// when -run will select only one column of the matrix.
//
//go:embed testdata/suggestions.json
var suggestionMatrix []byte

// AC02、AC03、AC06、AC08，AG02–AG05 每一句叫人敲命令的话 × 人站的每一个地方，照抄都要成。
// 叫人去动的，只能是说话的这一件自己，或者一件确认已经不在干活的。
func TestEveryCommandWeSuggestWorks(t *testing.T) {
	t.Parallel()
	next := func(l *lab) {
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	}
	// 停的时候放不开信箱：说清修什么，最后都是同一句 release。fix 是照话里说的把它修好。
	stopped := func(breaks, fix func(l *lab), names string) func(l *lab) {
		return func(l *lab) {
			client := l.r5One()
			breaks(l)
			code, out := l.r5Typed("ctl", "stop", "T1")
			if code != 0 || !client.gone() || !strings.Contains(out, names) {
				l.fail("停止，退出 %d，客户端没了=%v，话里该有 %q：%s", code, client.gone(), names, out)
			}
			l.poll("都退了", l.noRun)
			fix(l)
			l.r5Follows(l.r5Says(), "fw ctl release T1")
			if all := l.r5Says(); strings.Contains(all, "没放开") || strings.Contains(all, "fw ctl") {
				l.fail("放开了，现状还说没放开：%s", all)
			}
			l.r5Next()
		}
	}
	mode := func(path string, m os.FileMode) func(l *lab) {
		return func(l *lab) {
			l.Cleanup(func() { os.Chmod(l.tree+path, m|0o700) }) // 中途没过也要删得掉场地
			l.ok(os.Chmod(l.tree+path, m))
		}
	}
	otherTree := func(l *lab) {
		b := read(l.taskDir() + "/spec.json")
		l.write(l.taskDir()+"/spec.json", strings.Replace(b, l.tree+`"`, l.dir+`/别的树"`, 1))
	}
	// 登记坏了就看不出是谁的：停完了的不去放它，也用不着它，不叫人做什么。下一件用这棵树的停在这个信箱上，由人在那一件里确认、放开。
	unowned := func(breaks func(l *lab)) func(l *lab) {
		return func(l *lab) {
			client, file := l.r5One(), l.mail()+"mailbox.json"
			breaks(l)
			check := func(what, said string) {
				if !strings.Contains(said, file) || !strings.Contains(said, "可以不管") || !strings.Contains(said, "下一件") || strings.Contains(said, "fw ctl") || strings.Contains(said, "恢复") {
					l.fail("%s，该说看到了什么、这一件可以不管、下一件会停在这儿，不给命令，也不叫人去恢复登记：%s", what, said)
				}
			}
			code, out := l.r5Typed("ctl", "stop", "T1")
			if code != 0 || !client.gone() {
				l.fail("停止，退出 %d，客户端没了=%v：%s", code, client.gone(), out)
			}
			check("停的答复", out)
			l.poll("都退了", l.noRun)
			box := l.r5Box()
			code, out = l.r5Typed("ctl", "release", "T1")
			if code == 0 {
				l.fail("看不出是谁的，按放开退出 0：%s", out)
			}
			check("按放开", out)
			l.r5Same("停完了的按放开", box)
			if check("现状里", l.r5Says()); l.state().NeedsYou {
				l.fail("可以不管的，却说需要人来：%s", l.r5Says())
			}
			l.r5Open("T3")
			said := l.r5Refused(box, file)
			if ask := strings.Index(said, "确认"); ask < 0 || strings.Index(said, "fw ctl release") < ask {
				l.fail("该先请人确认，再给放开：%s", said)
			}
			l.r5Follows(said, "fw ctl release T3", "fw ctl resume T3")
			l.untilWait("deliver")
			l.settled()
		}
	}
	broken := func(l *lab) { l.write(l.mail()+"mailbox.json", `"17979`) }
	scenes := map[string]func(l *lab){
		"占着的那件正在干": func(l *lab) {
			client := l.r5One()
			l.r5Open("T2")
			said := l.r5Refused(l.r5Box())
			if typed := r5Command.FindAllString(said, -1); len(typed) == 0 || slices.ContainsFunc(typed, func(c string) bool { return !strings.HasSuffix(c, " fw ctl resume T2") }) || !strings.Contains(said, "等它停下") {
				l.fail("T1 正在干活，该说它在用、等它停下再按这一件的继续。叫人敲的是 %q：%s", typed, said)
			}
			if client.gone() {
				l.fail("T1 的客户端没了")
			}
			l.r5Other(l.home, "T1", func() { l.must("stop") })
			l.r5Follows(said, "fw ctl resume T2")
			l.untilWait("deliver")
			l.settled()
		},
		"占着的那件已经合并，在另一个数据目录，还同名": func(l *lab) {
			l.book("turn", rule{"when": "start 1", "code": "乙"})
			l.open()
			l.must("merge", strconv.Itoa(l.untilWait("deliver")))
			l.until("合并了", func(s status) bool { return s.Gate.Done })
			_, _, client := l.r5Old()
			first := l.home
			l.home = l.dir + "/另一个 h"
			l.ok(os.Mkdir(l.home, 0o700))
			l.book("turn", rule{"when": "start 1", "code": "丙"})
			l.r5Open("T1")
			said := l.r5Refused(l.r5Box())
			typed := l.r5Follow(said)
			if len(typed) == 0 || !strings.Contains(typed[0], "FW_HOME=") || !strings.Contains(typed[0], first) || !strings.HasSuffix(typed[0], "fw ctl stop T1") {
				l.fail("占着的在 %s，没写明是那一个数据目录：%q：%s", first, typed, said)
			}
			if !client.gone() || strings.Contains(l.r5Says(), `"Stopped":true`) {
				l.fail("照着敲，停的不是占着的那一件：%s", l.r5Says())
			}
			next(l)
		},
		"占着的那件没了，客户端还开着": func(l *lab) {
			client := l.r5One()
			l.r5Lost(l.r5Remove)
			l.r5Open("T2")
			_, out := l.r5Typed("ctl", "release", "T2")
			l.kill(client.Pid, client.Born)
			l.r5Follows(out, "fw ctl release T2", "fw ctl resume T2")
			next(l)
		},
		"搬了家，没找回就按继续": func(l *lab) {
			first := l.home
			client := l.r5One()
			l.r5Lost(func() error { return os.Rename(first, first+"-搬了") })
			l.home = first + "-搬了"
			_, out := l.r5Typed("ctl", "resume", "T1")
			l.kill(client.Pid, client.Born)
			l.r5Follows(out, "fw ctl find T1")
			next(l)
		},
		"搬了家，没找回就停": func(l *lab) {
			first := l.home
			client := l.r5One()
			l.r5Lost(func() error { return os.Rename(first, first+"-搬了") })
			l.home = first + "-搬了"
			code, out := l.r5Typed("ctl", "stop", "T1")
			if code != 0 || !client.gone() {
				l.fail("停一件搬了家的，退出 %d，客户端没了=%v：%s", code, client.gone(), out)
			}
			_, found := l.r5Typed("ctl", "find", "T1")
			_, resumed := l.r5Typed("ctl", "resume", "T1")
			l.r5Follows(out, "fw ctl release T1")
			l.r5Follow(found + "\n" + resumed + "\n" + l.r5Says())
			l.r5Next()
		},
		"登记坏了，这时停":            unowned(broken),
		"登记坏了，规格里的工作树又改过，这时停": unowned(func(l *lab) { broken(l); otherTree(l) }),
		"登记读不出，这时停":           stopped(mode("/.fw/mail/mailbox.json", 0), mode("/.fw/mail/mailbox.json", 0o600), "mail/mailbox.json"),
		"整个 .fw 不让进，这时停":      stopped(mode("/.fw", 0), mode("/.fw", 0o700), "/.fw"),
		"信箱锁打不开，这时停":          stopped(mode("/.fw/mailbox.lock", 0), mode("/.fw/mailbox.lock", 0o600), "mailbox.lock"),
		"信箱改不了名，这时停":          stopped(mode("/.fw", 0o500), mode("/.fw", 0o700), "/.fw"),
		"客户端登记残缺，这时停": stopped(func(l *lab) { l.write(l.mail()+"dev.json", `{"pid"`) },
			func(l *lab) { l.ok(os.Rename(l.mail()+"dev.json", l.tree+"/.fw/挪走的 dev.json")) }, "mail/dev.json"),
		"编号文件没了，信箱锁又被占着，这时停": func(l *lab) {
			l.r5One()
			l.killBoth()
			l.ok(os.Remove(l.taskDir() + "/mailbox.json"))
			open := l.r5LockMail()
			_, out := l.r5Typed("ctl", "stop", "T1")
			l.poll("都退了", l.noRun)
			open()
			l.r5Follows(out, "fw ctl release T1")
			l.r5Next()
		},
		"host.json 没了，信箱锁又被占着，这时停": func(l *lab) {
			l.r5One()
			l.killBoth()
			l.ok(os.Remove(l.taskDir() + "/host.json"))
			open := l.r5LockMail()
			_, out := l.r5Typed("ctl", "stop", "T1")
			l.poll("都退了", l.noRun)
			open()
			l.r5Follows(out, "fw ctl release T1")
			l.r5Next()
		},
		"信箱锁被占着，规格里的工作树又改过，这时停": func(l *lab) {
			l.r5One()
			otherTree(l)
			open := l.r5LockMail()
			_, out := l.r5Typed("ctl", "stop", "T1")
			l.poll("都退了", l.noRun)
			open()
			l.r5Follows(out, "fw ctl release T1")
			l.r5Next()
		},
		"停时信箱锁忙，后来信箱归了别人": func(l *lab) {
			l.r5One()
			open := l.r5LockMail()
			_, out := l.r5Typed("ctl", "stop", "T1")
			l.poll("都退了", l.noRun)
			if !strings.Contains(l.r5Says(), "没放开") || !strings.Contains(out, "fw ctl release T1") {
				l.fail("没摆成：锁占着，停完却没说没放开：%s", out)
			}
			open()
			l.r5Open("T2")
			l.r5Follow(l.r5Refused(l.r5Box())) // 停完了没放开的，可以叫人放
			l.must("resume")
			l.untilWait("deliver")
			_, _, client := l.r5Old()
			l.r5Other(l.home, "T1", func() {
				if all := l.r5Says(); strings.Contains(all, "没放开") || strings.Contains(all, "fw ctl") {
					l.fail("信箱早归了 T2，T1 的现状还叫人放：%s", all)
				}
				code, said := l.r5Typed("ctl", "release", "T1") // 照停的时候那句话敲
				if code != 0 || !strings.Contains(said, "T2") || len(r5Command.FindAllString(said, -1)) != 0 {
					l.fail("信箱已经归了 T2，再按放开，该说不用再放、退出 0、什么都不叫人敲。退出 %d：%s", code, said)
				}
			})
			if client.gone() || strings.Contains(l.r5Says(), `"Stopped":true`) {
				l.fail("照着 T1 的话敲，把正在干的 T2 停了：%s", l.r5Says())
			}
			l.settled()
		},
		"登记和客户端登记都只剩半份，客户端已经退了": func(l *lab) {
			client := l.r5One()
			l.killBoth()
			l.kill(client.Pid, client.Born)
			broken(l)
			l.write(l.mail()+"dev.json", `{"pid"`)
			_, out := l.r5Typed("ctl", "resume", "T1")
			if !strings.Contains(out, "dev.json") || !strings.Contains(out, "挪到") {
				l.fail("客户端登记也坏了，没说把哪一份挪走：%s", out)
			}
			l.ok(os.Rename(l.mail()+"dev.json", l.tree+"/.fw/挪走的 dev.json"))
			l.r5Follows(out, "fw ctl release T1", "fw ctl resume T1")
			next(l)
		},
		"登记只剩半份，客户端还开着": func(l *lab) {
			client := l.r5One()
			broken(l)
			_, out := l.r5Typed("ctl", "resume", "T1")
			for _, said := range []string{out, l.r5Says()} {
				if strings.Contains(said, "关掉") || !strings.Contains(said, strconv.Itoa(client.Pid)) || !strings.Contains(said, "退了以后") {
					l.fail("不知道信箱是谁的：说出还开着哪个客户端、它没退就放不开，不叫人关它：%s", said)
				}
			}
			box := l.r5Box()
			if code, said := l.r5Typed("ctl", "release", "T1"); code == 0 || client.gone() || !strings.Contains(said, "退了以后") {
				l.fail("客户端开着就按放开，退出 %d，客户端没了=%v：%s", code, client.gone(), said)
			}
			l.r5Same("客户端开着就按放开", box)
			l.kill(client.Pid, client.Born) // 等到它自己退了
			l.r5Follows(out, "fw ctl release T1", "fw ctl resume T1")
			next(l)
		},
		"合并以后搬了家，原位置看不清，按放开": func(l *lab) {
			l.open()
			l.must("merge", strconv.Itoa(l.untilWait("deliver")))
			l.until("合并了", func(s status) bool { return s.Gate.Done })
			first := l.home
			l.r5Lost(func() error { return os.Rename(first, first+"-搬了") })
			l.ok(os.MkdirAll(first+"/tasks", 0o700))
			l.ok(os.Symlink("/没有这里", first+"/tasks/T1"))
			l.home = first + "-搬了"
			_, out := l.r5Typed("ctl", "release", "T1")
			if !strings.Contains(out, "恢复") {
				l.fail("原位置看不清，没说先恢复它：%s", out)
			}
			l.ok(os.Remove(first + "/tasks/T1"))
			l.r5Follows(out, "fw ctl stop T1")
			l.poll("都退了", l.noRun)
		},
		"停了没放开，搬了家，原位置看不清，按放开": func(l *lab) {
			l.r5One()
			mode("/.fw", 0o500)(l)
			l.r5Typed("ctl", "stop", "T1")
			l.poll("都退了", l.noRun)
			mode("/.fw", 0o700)(l)
			first := l.home
			l.ok(os.Rename(first, first+"-搬了"))
			l.ok(os.MkdirAll(first+"/tasks", 0o700))
			l.ok(os.Symlink("/没有这里", first+"/tasks/T1"))
			l.home = first + "-搬了"
			box := l.r5Box()
			code, out := l.r5Typed("ctl", "release", "T1")
			if code == 0 || !strings.Contains(out, "已停止") || !strings.Contains(out, first+"/tasks/T1") || !strings.Contains(out, "恢复") {
				l.fail("该说已停止、看不清的是哪一处、先恢复它，退出 %d：%s", code, out)
			}
			l.r5Same("原位置看不清就按放开", box)
			l.ok(os.Remove(first + "/tasks/T1"))
			l.r5Follows(out, "fw ctl release T1")
			l.r5Next()
		},
		"占着的那件停妥了没放开，现状又没了": func(l *lab) {
			l.r5One()
			mode("/.fw", 0o500)(l)
			l.r5Typed("ctl", "stop", "T1")
			l.poll("都退了", l.noRun)
			mode("/.fw", 0o700)(l)
			l.ok(os.Remove(l.taskDir() + "/state.json"))
			l.r5Open("T2")
			said := l.r5Refused(l.r5Box())
			if strings.Contains(said, "等它停下") {
				l.fail("T1 早停妥了，叫人等它停下，等不到：%s", said)
			}
			l.r5Follows(said, "fw ctl release T2", "fw ctl resume T2")
			l.untilWait("deliver")
			l.settled()
		},
		"自己还在干，按放开": func(l *lab) {
			client := l.r5One()
			code, out := l.r5Typed("ctl", "release", "T1")
			if code == 0 || client.gone() {
				l.fail("自己还在干，放开退出 %d，客户端没了=%v：%s", code, client.gone(), out)
			}
			l.r5Follows(out, "fw ctl stop T1")
			l.r5Next()
		},
		"手敲 run、seat，过期的编号": func(l *lab) {
			l.r5One()
			l.killBoth()
			for _, args := range [][]string{{"run", "T1"}, {"run", "T1", "过期的"}, {"seat", "T1", "dev", "1"}, {"seat", "T1", "dev", "1", "过期的"}} {
				code, out := l.r5Typed(args...)
				if code == 0 {
					l.fail("手敲 %q，退出 0：%s", args, out)
				}
				l.r5Follows(out, "fw ctl find T1")
			}
			l.release("一干着")
			l.untilWait("deliver")
			l.settled()
			for _, args := range [][]string{{"run", "T1"}, {"run", "T1", "过期的"}, {"seat", "T1", "dev", "1"}, {"seat", "T1", "dev", "1", "过期的"}, {"ctl", "find", "T1"}} {
				if _, out := l.r5Typed(args...); !strings.Contains(out, "已停止") || len(r5Command.FindAllString(out, -1)) != 0 {
					l.fail("任务已经停了，敲 %q，该说任务已停止，不叫人敲别的：%s", args, out)
				}
			}
			if !l.noRun() {
				l.fail("停了的又起来了")
			}
		},
		"停机专用的那一条，没有待办的停止": func(l *lab) {
			client := l.r5One()
			id := strings.Fields(strings.Trim(read(l.taskDir()+"/mailbox.json"), "\"\n"))[0]
			for _, dead := range []bool{false, true} {
				if dead {
					l.killBoth()
				}
				before := l.count(ev("open"))
				if _, out := l.r5Typed("run", "T1", "--stop="+id); !strings.Contains(out, "没有待办的停止") || client.gone() || l.count(ev("open")) != before || dead && !l.noRun() {
					l.fail("没有待办的停止，抄停机专用的那一条，该说一声、什么都不做。客户端没了=%v：%s", client.gone(), out)
				} else if dead {
					l.r5Follows(out, "fw ctl stop T1")
				}
			}
			l.r5Next()
		},
		"有返工没点头": func(l *lab) {
			l.book("turn", rule{"when": "start 1", "code": "乙"})
			l.open()
			l.must("rework", strconv.Itoa(l.untilWait("deliver")), "改这个")
			page := func() string { return read(l.taskDir() + "/run.out") }
			l.poll("面板上叫人点头", func() bool { return strings.Contains(page(), "fw ctl ack T1") })
			last := page()
			last = last[strings.LastIndex(last, "fw ctl ack T1"):]
			if strings.Contains(last, "fw ctl merge") {
				l.fail("还差点头，合并按不成，面板上照样摆着：%s", last)
			}
			all := page()
			l.r5Follow(regexp.MustCompile(`FW_HOME=\S+ fw ctl ack T1 \d+ \d+`).FindString(all[max(0, strings.LastIndex(all, "fw ctl ack T1")-300):]))
			l.poll("点完头，面板上摆出合并", func() bool {
				all := page()
				return strings.LastIndex(all, "fw ctl merge T1") > strings.LastIndex(all, "fw ctl ack T1")
			})
			all = page()
			l.r5Follow(regexp.MustCompile(`FW_HOME=\S+ fw ctl merge T1 \d+`).FindString(all[max(0, strings.LastIndex(all, "fw ctl merge T1")-300):]))
			l.until("合并了", func(s status) bool { return s.Gate.Done })
			l.must("stop")
		},
	}
	for i, task := range []string{"out(2)", "a&b", "it's", "$x"} {
		scenes["任务名里有特别的字 "+strconv.Itoa(i)] = func(l *lab) {
			l.task = task
			l.r5One()
			_, out := l.r5Typed("ctl", "release", task)
			if !strings.Contains(out, "fw ctl stop") {
				l.fail("没摆成：%s", out)
			}
			spec := read(l.taskDir() + "/spec.json")
			l.write(l.taskDir()+"/spec.json", "{")
			l.killBoth()
			l.r5Typed("ctl", "quota", task, "back")
			l.poll("起不来，停下来等人", func() bool { return strings.Contains(read(l.taskDir()+"/failure.json"), `"Held":true`) })
			_, held := l.r5Typed("ctl", "quota", task, "back")
			l.write(l.taskDir()+"/spec.json", spec)
			if typed := l.r5Follow(held); len(typed) != 1 || !strings.HasPrefix(typed[0], "fw ctl find ") {
				l.fail("修好以后该叫人找回，叫人敲的是 %q：%s", typed, held)
			}
			l.r5Follow(out) // 停的就是这一件
			l.poll("都退了", l.noRun)
		}
	}
	var matrix struct{ Places, Scenes []string }
	if err := json.Unmarshal(suggestionMatrix, &matrix); err != nil {
		t.Fatal(err)
	}
	if len(matrix.Scenes) < 29 || !slices.Equal(slices.Sorted(maps.Keys(scenes)), matrix.Scenes) {
		t.Fatal("提示命令的场景与验收清单不一致")
	}
	if !slices.Equal(matrix.Places, []string{"普通终端", "客户端里", "别的任务的格子里", "HOME 不一样的终端", "别的数据目录下"}) {
		t.Fatal("提示命令的执行环境与验收清单不一致")
	}
	n := 0
	for name, scene := range scenes {
		for _, place := range matrix.Places {
			door := []string{"claude", "codex"}[n%2]
			n++
			t.Run(name+"/"+place, func(t *testing.T) {
				t.Parallel()
				l := newLab(t, door, "none")
				l.place = place
				scene(l)
			})
		}
	}
}

// AG06 结论不靠锁的，锁忙的时候也先说自己的原因；锁放开以后不变。
func TestLockTimeoutDoesNotHideTheReason(t *testing.T) {
	for what, c := range map[string]struct {
		spoil func(l *lab)
		says  string
	}{
		"编号文件没了": {func(l *lab) { l.ok(os.Rename(l.taskDir()+"/mailbox.json", l.dir+"/挪走的编号")) }, "tasks/T1/mailbox.json"},
		"规格换了工作树": {func(l *lab) {
			l.write(l.taskDir()+"/spec.json", strings.Replace(read(l.taskDir()+"/spec.json"), l.tree+`"`, l.dir+`/别的树"`, 1))
		}, "规格里的工作树"},
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.r5One()
				open := l.r5LockMail()
				c.spoil(l)
				box := func() string {
					var s struct{ Mailbox string }
					_, all := l.ctl("state")
					json.Unmarshal([]byte(all), &s)
					return s.Mailbox
				}
				for _, when := range []string{"锁还占着", "锁放开了"} {
					if when == "锁放开了" {
						open()
					} else {
						l.ctl("resume") // 裁判要到用信箱的时候才看
					}
					l.poll(when+"，说自己的原因", func() bool { return strings.Contains(box(), c.says) })
					if said := box(); strings.Contains(said, "超时") {
						l.fail("%s，真正的原因是 %s，说的却是锁：%s", when, c.says, said)
					}
				}
				l.must("stop")
			})
		})
	}
}
