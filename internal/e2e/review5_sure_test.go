package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// 第十五轮评审（AL01–AL13）：确认登记的那一件不在干活，才许叫人动它的东西；飞轮自己那一步没做成，先说修什么；
// 停妥是对每一条命令的答复；流水里只有事实，叫人做什么在显示的时候现配。

// l.orders 流水里飞轮自己写下的每一句：不许有命令，不许有“请”。人敲的、客户端写的不算。每块场地收场时都查一遍。
func (l *lab) orders() (bad []string) {
	files, _ := filepath.Glob(l.dir + "/*/tasks/*/events.jsonl")
	for _, file := range files {
		for _, line := range strings.Split(read(file), "\n") {
			var e struct {
				Seq  int
				Kind string
				Data struct {
					ID, Problem, Refusal, BadReceipt string
					Broken, Mail                     json.RawMessage
				}
			}
			if json.Unmarshal([]byte(line), &e) != nil {
				continue
			}
			for _, s := range []string{e.Data.ID, e.Data.Problem, e.Data.Refusal, e.Data.BadReceipt, string(e.Data.Broken), string(e.Data.Mail)} {
				if strings.Contains(s, "fw ctl ") || strings.Contains(s, "请") && !strings.Contains(s, "请求") {
					bad = append(bad, fmt.Sprintf("%s 第 %d 条 %s，记的是叫人做什么：%s", file, e.Seq, e.Kind, s))
				}
			}
		}
	}
	return bad
}

// AL01 占着信箱的 T1 正在干活，只是这一眼认不出它：目录一时读不了、信箱登记只剩半份、登记没了。
// 登记指得出是 T1 的：不提它的客户端，不叫人放它的信箱；先弄到看得清，再敲 T2 自己的继续。
// 登记指不出是谁的，只能人定：说出还开着哪个客户端、向哪儿报信，不叫关；先确认没有哪一件还在用，再给放开。
// 哪一种都没动 T1 的东西，恢复以后它接着干。
func TestOwnerThatCannotBeSeenIsLeftAlone(t *testing.T) {
	for what, c := range map[string]func(l *lab, owner, box string) (undo func()){
		"目录一时读不了": func(l *lab, owner, _ string) func() {
			l.Cleanup(func() { os.Chmod(owner, 0o700) })
			l.ok(os.Chmod(owner, 0))
			return func() { l.ok(os.Chmod(owner, 0o700)) }
		},
		"信箱登记只剩半份": func(l *lab, _, box string) func() {
			good := read(box)
			l.write(box, good[:len(good)/2])
			return func() { l.write(box, good) }
		},
		"信箱登记没了": func(l *lab, _, box string) func() {
			good := read(box)
			l.ok(os.Remove(box))
			return func() { l.write(box, good) }
		},
	} {
		t.Run(what, func(t *testing.T) {
			unknown := what != "目录一时读不了"
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				client := l.r5One()
				owner := l.taskDir()
				l.r5Open("T2")
				l.r5Refused(l.r5Box())
				undo := c(l, owner, l.mail()+"mailbox.json")
				box := l.r5Box()
				var last string
				for _, op := range []string{"resume", "find", "release"} {
					code, out := l.r5Typed("ctl", op, "T2")
					if code == 0 && op != "find" {
						l.fail("认不出信箱是谁的，按 %s 退出 0：%s", op, out)
					}
					for i, said := range []string{out, l.r5Says()} {
						pid, let := strings.Contains(said, strconv.Itoa(client.Pid)), strings.Index(said, "fw ctl release")
						if strings.Contains(said, "关掉") || !unknown && (pid || strings.Contains(said, "报信") || let >= 0) {
							l.fail("按 %s 以后，T1 可能还在干，却叫人动它的东西：%s", op, said)
						}
						if ask := strings.Index(said, "确认"); unknown && (i == 1 || op != "find") && (!pid || !strings.Contains(said, l.home) || ask < 0 || let < ask) {
							l.fail("按 %s 以后，不知道是谁的，该说出进程 %d 在向哪儿报信，先请人确认，再给放开：%s", op, client.Pid, said)
						}
					}
					if op == "resume" {
						if last = out; !strings.Contains(out, "请先") {
							l.fail("没说先做什么：%s", out)
						}
					}
					l.r5Same("按 "+op, box)
				}
				if client.gone() {
					l.fail("T1 的客户端没了")
				}
				undo()
				l.r5Other(l.home, "T1", func() {
					l.release("一干着")
					l.until("T1 接着干，或者停在信箱上等人按继续", func(s status) bool { return s.wait() == "deliver" || slices.Contains(s.Held, "mailbox") })
					if l.state().wait() != "deliver" {
						l.must("resume")
						l.untilWait("deliver")
					}
					l.must("stop")
				})
				if want := []string{"fw ctl resume T2"}; !unknown {
					l.r5Follows(last, want...)
				} else { // T1 停下时放开了，再放一次也成
					l.r5Follows(last, append([]string{"fw ctl release T2"}, want...)...)
				}
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}

// 登记写着 T1，T1 正干着，客户端恰好在两次启动之间，它的目录这时看不清。没有客户端开着，不等于它不在干：
// T2 按放开，不管 T2 停了没有，都放不掉。停了的说信箱归谁、不用再放，退出 0；没停的先把 T1 弄到看得清，再继续。
// 登记坏了、没了的，停了的 T2 也不动，退出不是 0：那可能正是 T1 的。恢复以后 T1 接着干，信箱里一样没少。
func TestReleaseNeverMovesWhatMayBeInUse(t *testing.T) {
	type scene struct {
		breaks func(l *lab, owner string) (undo func())
		named  bool // 登记说得出是哪一件
	}
	for what, c := range map[string]scene{
		"目录一时读不了": {func(l *lab, owner string) func() {
			l.Cleanup(func() { os.Chmod(owner, 0o700) })
			l.ok(os.Chmod(owner, 0))
			return func() { l.ok(os.Chmod(owner, 0o700)) }
		}, true},
		"目录是链接": {func(l *lab, owner string) func() {
			l.ok(os.Rename(owner, owner+"-挪"))
			l.ok(os.Symlink(owner+"-挪", owner))
			return func() { l.ok(os.Remove(owner)); l.ok(os.Rename(owner+"-挪", owner)) }
		}, true},
		"目录暂时不在": {func(l *lab, owner string) func() {
			l.ok(os.Rename(owner, l.dir+"/挪走的"))
			return func() { l.ok(os.Rename(l.dir+"/挪走的", owner)) }
		}, true},
		"登记只剩半份": {func(l *lab, _ string) func() {
			good := read(l.mail() + "mailbox.json")
			l.write(l.mail()+"mailbox.json", good[:len(good)/2])
			return func() { l.write(l.mail()+"mailbox.json", good) }
		}, false},
		"登记没了": {func(l *lab, _ string) func() {
			good := read(l.mail() + "mailbox.json")
			l.ok(os.Remove(l.mail() + "mailbox.json"))
			return func() { l.write(l.mail()+"mailbox.json", good) }
		}, false},
	} {
		for _, stopped := range []bool{true, false} {
			if !stopped && (!c.named || what == "目录暂时不在") {
				continue // 没停的：确认没了的、指不出是谁的，由人确认以后放得掉，别处测
			}
			t.Run(fmt.Sprintf("%s，T2 停了=%v", what, stopped), func(t *testing.T) {
				r4Doors(t, "none", func(t *testing.T, l *lab) {
					client := l.r5One()
					owner := l.taskDir()
					l.killBoth()
					l.kill(client.Pid, client.Born)
					l.r5Open("T2")
					l.r5Refused(l.r5Box())
					if stopped {
						l.must("stop")
						l.poll("T2 都退了", l.noRun)
					}
					whose := read(l.mail() + "mailbox.json")
					undo := c.breaks(l, owner)
					box := l.r5Box()
					code, out := l.r5Typed("ctl", "release", "T2")
					l.r5Same("按了放开", box)
					switch {
					case strings.Contains(out, "关掉") || strings.Contains(out, "报信"):
						l.fail("提起了别人的客户端：%s", out)
					case stopped && c.named:
						if code != 0 || !strings.Contains(out, owner) || !strings.Contains(out, "不用再放") || strings.Contains(out, "fw ctl") {
							l.fail("停了的，信箱登记给别人，该说归谁、不用再放、退出 0，得到 %d：%s", code, out)
						}
					case stopped:
						if code == 0 || !strings.Contains(out, "/.fw/mail/") || !strings.Contains(out, "可以不管") || strings.Contains(out, "fw ctl") {
							l.fail("停了的，看不出信箱是谁的，该说看到了什么、可以不管、退出不是 0，得到 %d：%s", code, out)
						}
					default:
						if code == 0 || !strings.Contains(out, owner) || !strings.Contains(out, "请先") || strings.Contains(out, "fw ctl release") {
							l.fail("还看不清 T1 在不在干，该先叫人弄清、不放，得到 %d：%s", code, out)
						}
					}
					undo()
					l.r5Other(l.home, "T1", func() {
						l.must("find")
						l.untilWait("deliver")
						if now := read(l.mail() + "mailbox.json"); now != whose {
							l.fail("T1 接着干到交付，信箱登记却从 %s 成了 %s", whose, now)
						}
						l.must("stop")
					})
					if !stopped {
						l.r5Follows(out, "fw ctl resume T2")
						l.untilWait("deliver")
					}
					l.settled()
				})
			})
		}
	}
}

// AL02 飞轮自己那一步没做成：先说清哪个路径、先修什么，再给命令。登记本来就没建，不说成“缺少登记”。照话修好、照抄，就接着干。
func TestFailedActionSaysWhatToFix(t *testing.T) {
	shut := func(path string) func(l *lab) func() {
		return func(l *lab) func() {
			l.ok(os.MkdirAll(l.tree+path, 0o700))
			l.Cleanup(func() { os.Chmod(l.tree+path, 0o700) })
			l.ok(os.Chmod(l.tree+path, 0o500))
			return func() { l.ok(os.Chmod(l.tree+path, 0o700)) }
		}
	}
	for what, c := range map[string]struct {
		breaks func(l *lab) func()
		says   string // 点名的路径
		system bool   // 是系统不让，不是内容不对
	}{
		".gitignore 不是飞轮的": {func(l *lab) func() {
			l.ok(os.MkdirAll(l.tree+"/.fw", 0o700))
			l.write(l.tree+"/.fw/.gitignore", "别人的\n")
			return func() { l.ok(os.Remove(l.tree + "/.fw/.gitignore")) }
		}, "/.fw/.gitignore", false},
		"锁文件是个目录": {func(l *lab) func() {
			l.ok(os.MkdirAll(l.tree+"/.fw/mailbox.lock", 0o700))
			return func() { l.ok(os.Remove(l.tree + "/.fw/mailbox.lock")) }
		}, "/.fw/mailbox.lock", false},
		"信箱写不进":  {shut("/.fw/mail"), "/.fw/mail", true},
		"工作树写不进": {shut(""), "/.fw", true},
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "乙"})
				fix := c.breaks(l)
				l.r5Open("T1")
				l.until("停在信箱上", func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, "mailbox") })
				check := func(where, said string) {
					first, cmd := strings.Index(said, "请先"), strings.Index(said, "FW_HOME=")
					if !strings.Contains(said, l.tree+c.says) || first < 0 || cmd < first || strings.Contains(said, "缺少登记") || c.system && !strings.Contains(said, "权限") {
						l.fail("%s，该点名 %s、先说修什么再给命令，不怪到登记头上：%s", where, l.tree+c.says, said)
					}
				}
				check("现状里", l.state().Line)
				code, out := l.ctl("resume")
				if code != 4 {
					l.fail("还没修，按继续退出 %d：%s", code, out)
				}
				check("按继续", out)
				fix()
				l.r5Follows(out, "fw ctl resume T1")
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
	t.Run("停的时候改不了名", func(t *testing.T) {
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			l.r5One()
			fix := shut("/.fw")(l)
			l.must("stop")
			l.poll("都退了", l.noRun)
			for where, said := range map[string]string{"现状里": l.r5Says(), "再按放开": func() string { _, out := l.ctl("release"); return out }()} {
				if !strings.Contains(said, l.tree+"/.fw") || !strings.Contains(said, "请先") || strings.Contains(said, "缺少登记") {
					l.fail("%s，没说先修什么：%s", where, said)
				}
			}
			fix()
			l.r5Follows(l.r5Says(), "fw ctl release T1")
			l.r5Next()
		})
	})
}

// AL04 停妥压过后面的一切，对每一条命令的答复都算数：编号文件、host.json、规格后来坏了、没了，照样答“任务已停止”。
func TestStoppedAnswersEveryCommand(t *testing.T) {
	for _, file := range []string{"mailbox.json", "host.json", "spec.json"} {
		for _, how := range []string{"没了", "只剩半份"} {
			t.Run(file+how, func(t *testing.T) {
				r4Doors(t, "none", func(t *testing.T, l *lab) {
					l.r5One()
					l.must("stop")
					l.poll("都退了", l.noRun)
					path := l.taskDir() + "/" + file
					if b := read(path); how == "没了" {
						l.ok(os.Remove(path))
					} else {
						l.write(path, b[:len(b)/2])
					}
					before := read(l.taskDir() + "/events.jsonl")
					for _, args := range [][]string{{"pause"}, {"find"}, {"resume"}, {"reopen", "dev"}, {"merge", "1"}, {"rework", "1", "再改"}, {"release"}, {"stop"}, {"state"}} {
						code, out := l.at(nil, append([]string{"ctl", args[0], l.task}, args[1:]...)...)
						switch args[0] {
						case "stop", "state":
							if code != 0 {
								l.fail("停妥了，按 %v 退出 %d：%s", args, code, out)
							}
						case "release":
						default:
							if code != 4 || !strings.Contains(out, "已停止") {
								l.fail("停妥了，按 %v 该答任务已停止、退出 4，得到 %d：%s", args, code, out)
							}
						}
						if strings.Contains(out, "fw ctl resume") || strings.Contains(out, "fw ctl find") {
							l.fail("停妥了，按 %v 还叫人继续、找回：%s", args, out)
						}
					}
					if now := read(l.taskDir() + "/events.jsonl"); now != before {
						l.fail("停妥以后又记了流水：%s", strings.TrimPrefix(now, before))
					}
				})
			})
		}
	}
}

// AL05 编号文件没了、坏了走同一条路，先看是不是复制品：是，就说是谁的；真是原件，才叫人恢复编号，再给命令。
func TestCopyWithoutItsNumberIsStillACopy(t *testing.T) {
	for _, how := range []string{"没了", "只剩半份"} {
		t.Run(how, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				client := l.r5One()
				first, beside := l.taskDir(), l.home+"/tasks/T1bak"
				if out, err := exec.Command("cp", "-Rp", first, beside).CombinedOutput(); err != nil {
					l.fail("拷不出来：%v %s", err, out)
				}
				good := read(first + "/mailbox.json")
				spoil := func(dir string) {
					if how == "没了" {
						l.ok(os.Remove(dir + "/mailbox.json"))
					} else {
						l.write(dir+"/mailbox.json", good[:len(good)/2])
					}
				}
				spoil(beside)
				for _, op := range []string{"find", "resume", "pause", "stop", "release"} {
					if code, out := l.at(nil, "ctl", op, "T1bak"); code == 0 || !strings.Contains(out, "复制品") || !strings.Contains(out, first) || strings.Contains(out, "恢复") {
						l.fail("拷来的那份编号%s，按 %s 退出 %d，该说它是 %s 的复制品：%s", how, op, code, first, out)
					}
				}
				if client.gone() {
					l.fail("在复制品里敲，把原件的客户端收了")
				}
				l.killBoth()
				spoil(first)
				for _, op := range []string{"find", "resume"} {
					code, out := l.r5Typed("ctl", op, "T1")
					if code == 0 || !strings.Contains(out, first+"/mailbox.json") || !strings.Contains(out, "恢复") {
						l.fail("编号%s，按 %s 退出 %d，该先叫人恢复它：%s", how, op, code, out)
					}
					if typed := r5Command.FindAllString(out, -1); len(typed) != 1 || !strings.HasSuffix(typed[0], " fw ctl "+op+" T1") {
						l.fail("编号%s，按 %s，最后该给出同一条命令，给的是 %q：%s", how, op, typed, out)
					}
				}
				l.write(first+"/mailbox.json", good)
				l.must("find")
				l.release("一干着")
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}

// AL03 以前的程序在流水、现状里存的是整句。原样显示一遍，不在后面再接一条。
func TestOldSentencesAreShownOnce(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		l.write(l.mail()+"mailbox.json", `"17979`)
		l.must("stop")
		l.poll("都退了", l.noRun)
		const old = "任务已停止，信箱没放开。登记是坏的。处理好以后执行 FW_HOME=/旧的 fw ctl release T1。"
		lines := strings.Split(strings.TrimSpace(read(l.taskDir()+"/events.jsonl")), "\n")
		var e map[string]any
		l.ok(json.Unmarshal([]byte(lines[len(lines)-1]), &e))
		if e["kind"] != "stopped" {
			l.fail("没摆成：最后一条是 %v", e["kind"])
		}
		e["data"] = map[string]any{"Problem": old}
		b, err := json.Marshal(e)
		l.ok(err)
		lines[len(lines)-1] = string(b)
		l.write(l.taskDir()+"/events.jsonl", strings.Join(lines, "\n")+"\n")
		l.ok(os.Remove(l.taskDir() + "/state.json"))
		said := l.r5Says()
		if !strings.Contains(said, old) || strings.Count(said, "fw ctl ") != 1 {
			l.fail("以前记的整句该原样说一遍：%s", said)
		}
		l.oldLog = true
	})
}
