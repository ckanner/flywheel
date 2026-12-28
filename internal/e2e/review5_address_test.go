package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 身份那两个提交的评审（AF01–AF06）：用不到 Rex 的命令不被服务地址拦；抄来的命令行不起，也不许一声不响；拒绝的话照着敲要走得通。

// at 在某个终端里敲一条：环境只有 plainEnv 那几样，加上 extra。该马上返回的，跑起来不走也算不过。
func (l *lab) at(extra []string, args ...string) (int, string) {
	l.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, l.fw, args...)
	c.Env, c.Dir, c.WaitDelay = append(l.plainEnv(), extra...), l.dir, time.Second
	out, err := c.CombinedOutput()
	if err != nil && c.ProcessState == nil {
		l.Fatal(err)
	}
	if ctx.Err() != nil {
		l.fail("敲 fw %v，40 秒没返回，在前台跑起来了：%s", args, out)
	}
	return c.ProcessState.ExitCode(), string(out)
}

// spoilHost 改坏 host.json 里的一项，别的不动。
func (l *lab) spoilHost(key string, v any) {
	l.Helper()
	var h map[string]any
	l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/host.json")), &h))
	if _, ok := h[key]; !ok {
		l.fail("没摆成：host.json 里没有 %s", key)
	}
	h[key] = v
	b, err := json.Marshal(h)
	l.ok(err)
	l.write(l.taskDir()+"/host.json.new", string(b))
	l.ok(os.Rename(l.taskDir()+"/host.json.new", l.taskDir()+"/host.json"))
}

// elsewhere 是别的终端里带着的：另一个 Rex 服务。
func (l *lab) elsewhere() string { return "REX_SERVER=unix://" + l.dir + "/另一个.sock" }

// AF01、AG01 stop 的本分是停，release 只动信箱：host.json 坏了、缺了哪一项，终端里写着什么，裁判在不在，都停得掉、放得开。
// 编号认任务自己那一份；host.json 里缺了编号、任务名，当作没有这份记录，不是对不上。
func TestStopAndReleaseAreNotStoppedByTheAddress(t *testing.T) {
	field := func(key string, v any) func(*lab) []string {
		return func(l *lab) []string { l.spoilHost(key, v); return nil }
	}
	for what, spoil := range map[string]func(l *lab) []string{
		"开窗登记没了": field("Panes", nil), "开窗登记不成样子": field("Panes", "x"), "格子位置没了": field("Blocks", nil), "服务是空的": field("Server", ""),
		"数据目录没了": field("Home", nil), "开不开 Rex 没了": field("Mode", ""), "工作树没了": field("Tree", nil), "编号没了": field("Instance", nil), "任务名没了": field("Task", nil),
		"只剩半截": func(l *lab) []string {
			b := read(l.taskDir() + "/host.json")
			l.write(l.taskDir()+"/host.json.new", b[:len(b)/2])
			l.ok(os.Rename(l.taskDir()+"/host.json.new", l.taskDir()+"/host.json"))
			return nil
		},
		"终端里是别的服务，开不开 Rex 也写反了": func(l *lab) []string {
			if l.host == "none" {
				return []string{l.elsewhere(), "FW_HOST=rex"}
			}
			return []string{l.elsewhere(), "FW_HOST=none"}
		},
	} {
		for _, on := range []string{"裁判在", "裁判不在"} {
			for door, where := range map[string]string{"claude": "rex", "codex": "none"} {
				t.Run(what+"/"+on+"/"+where, func(t *testing.T) {
					if where == "rex" && host() != "rex" {
						t.Skip("没有 Rex，没跑")
					}
					t.Parallel()
					l := newLab(t, door, where)
					if where == "rex" {
						l.watchRex()
					}
					client := l.r5One()
					if on == "裁判不在" {
						l.killBoth()
					}
					open := l.r5LockMail()
					extra := spoil(l)
					if code, out := l.at(extra, "ctl", "state", "T1"); code != 0 {
						l.fail("看现状，退出 %d：%s", code, out)
					}
					if on == "裁判在" {
						if code, out := l.at(extra, "ctl", "pause", "T1"); code != 0 {
							l.fail("裁判活着按暂停，退出 %d：%s", code, out)
						}
					}
					code, out := l.at(extra, "ctl", "stop", "T1")
					if code != 0 || !client.gone() {
						l.fail("按停止，退出 %d，客户端没了=%v：%s", code, client.gone(), out)
					}
					left := l.r5Left(out, false)
					if !strings.Contains(l.r5Says(), "没放开") {
						l.fail("没摆成：信箱锁占着，停完却没说没放开：%s", l.state().Line)
					}
					open()
					if code, out := l.at(extra, "ctl", "release", "T1"); code != 0 {
						l.fail("放开信箱用不到 Rex，退出 %d：%s", code, out)
					}
					if len(r5Released(l)) != 1 {
						l.fail("说放开了，信箱没挪走")
					}
					// AH06 停妥了、信箱也放开了，再按一次：还是停成的，剩下的格子还是要说
					code, out = l.at(extra, "ctl", "stop", "T1")
					if code != 0 || len(left) != 0 && !strings.Contains(out, "任务已停止") {
						l.fail("停妥了再按一次，退出 %d：%s", code, out)
					}
					l.r5Left(out, false)
					l.poll("都退了", l.noRun)
				})
			}
		}
	}
}

// AF06 pause 也用不到终端里写的那些：裁判不在，照这件事自己的登记叫醒。
func TestPauseWakesByItsOwnRecord(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		l.watchRex()
		l.r5One()
		l.killBoth()
		if code, out := l.at([]string{l.elsewhere(), "FW_HOST=none"}, "ctl", "pause", "T1"); code != 0 {
			l.fail("按暂停，退出 %d：%s", code, out)
		}
		l.until("停在你按的暂停上", func(s status) bool { return slices.Contains(s.Held, "user") })
		l.must("resume")
		l.release("一干着")
		l.untilWait("deliver")
		l.settled()
	})
}

// stale 敲一条带着身份、可是不该起的：退出码不是 0，说清该用哪一条，什么都不写，也没起来。
func (l *lab) stale(where, want string, extra []string, args ...string) {
	l.Helper()
	before := r5Files(l, l.taskDir())
	code, said := l.at(extra, args...)
	if code == 0 || strings.Contains(said, "panic") || !strings.Contains(said, want) {
		l.fail("%s敲 fw %v，退出 %d，该说 %q：%q", where, args, code, want, said)
	}
	l.r5Command1(said, "fw ctl find T1")
	if after := r5Files(l, l.taskDir()); after != before {
		l.fail("%s敲 fw %v，写了东西：\n原来\n%s现在\n%s", where, args, before, after)
	}
	if !l.noRun() {
		l.fail("%s敲 fw %v，起来了", where, args)
	}
}

func (l *lab) r5Command1(said, want string) {
	l.Helper()
	if got := r5Command.FindAllString(said, -1); len(got) != 1 || !strings.HasPrefix(got[0], "FW_HOME=") || !strings.HasSuffix(got[0], " "+want) {
		l.fail("该只叫人敲 %q，前面写明数据目录，叫人敲的是 %q：%s", want, got, said)
	}
}

// 客户端的守护不跟着裁判走。等它原子换好登记，再逐个文件比较旧命令前后。
func (l *lab) r5GuardPublished() {
	l.Helper()
	l.poll("守护记完了已经起稳", func() bool {
		return strings.Contains(read(l.taskDir()+"/seats/dev-1.json"), `"Healthy":true`)
	})
}

// AF02 飞轮没了，从进程表抄来的命令行带着身份。这件事开在 Rex 里，自己却不在 Rex 的格子里：就是人敲的，不起。照它说的 find 走得通。
func TestCopiedCommandLineDoesNotStart(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		l.watchRex()
		l.r5One()
		args, env := l.sameRun()
		mine := l.ownPane(l.pane("dev").ID)
		seat := l.r5Pane("dev")
		l.killBoth()
		l.r5GuardPublished()
		// 别的服务的格子、同一个服务的另一格也一样：格号和开格的回执对不上
		for where, extra := range map[string][]string{"普通终端里": nil, "带着飞轮那几样环境，不在格子里": env,
			"别的服务的格子里":   append(slices.Clone(env), l.elsewhere(), "REX_BLOCK=block:00000000-0000-0000-0000-000000000000"),
			"同一个服务的另一格里": append(slices.Clone(env), "REX_SERVER="+l.socket(), "REX_BLOCK="+mine)} {
			l.stale(where, "find", extra, args...)
			l.stale(where, "find", extra, "seat", "T1", "dev", "1", seat)
		}
		if code, out := l.at(nil, "ctl", "find", "T1"); code != 0 {
			l.fail("照它说的找回，退出 %d：%s", code, out)
		}
		l.poll("找回来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
		l.release("一干着")
		l.untilWait("deliver")
		if n := l.count(ev("open")); n != 1 {
			l.fail("客户端开了 %d 次，它一直好好的", n)
		}
		for _, b := range l.blocks() {
			if b.ID == mine {
				l.rex("block", "close", "-s", b.Session, mine)
			}
		}
		l.settled()
	})
}

// r5Pane 是 host.json 里记着的、这一格最近一次开格的编号。
func (l *lab) r5Pane(which string) string {
	l.Helper()
	var h struct {
		Panes map[string]struct{ Gen string }
	}
	l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/host.json")), &h))
	if h.Panes[which].Gen == "" {
		l.fail("没摆成：host.json 里没有 %s 那一格的编号", which)
	}
	return h.Panes[which].Gen
}

// AF03 身份乱写、过期、是另一件的：不起，不写，也不许一声不响退出 0。停机专用的那个也认身份。
func TestStaleIdentitySaysSo(t *testing.T) {
	r4Doors(t, host(), func(t *testing.T, l *lab) {
		if l.host == "rex" {
			l.watchRex()
		}
		l.r5One()
		old, oldSeat, id := l.r5Pane("run"), l.r5Pane("dev"), strings.Fields(strings.Trim(read(l.taskDir()+"/mailbox.json"), "\"\n"))[0]
		l.must("stop")
		l.poll("都退了", l.noRun)
		l.ok(os.Rename(l.taskDir(), l.dir+"/以前的 T1")) // 换成同名的新的一件
		l.book("turn", rule{"when": "start 1", "hold": "新的干着"})
		l.open()
		l.untilLog("新的在干", 1, holding("新的干着"))
		l.killBoth()
		l.r5GuardPublished()
		extra := []string{"REX_BLOCK=block:00000000-0000-0000-0000-000000000000"}
		if l.host == "none" {
			extra = []string{"FW_HOST=none"}
		}
		for _, args := range [][]string{
			{"run", "T1", "随便写的"}, {"run", "T1", "--help"}, {"run", "T1", old}, {"seat", "T1", "dev", "1", "随便写的"}, {"seat", "T1", "dev", "1", oldSeat},
			{"run", "T1", "--stop"}, {"run", "T1", "--stop=" + id}, {"run", "T1", "--stop=随便写的"},
		} {
			l.stale("", "过期", extra, args...)
		}
		l.must("find")
		l.must("stop")
		l.poll("都退了", l.noRun)
	})
}

// AF04 不开 Rex 的一件，在 Rex 的终端里照样办：它没有服务可比。
func TestTaskWithoutRexIgnoresTheServer(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		l.killBoth()
		for _, op := range []string{"state", "find", "pause", "resume", "find"} {
			if code, out := l.at([]string{l.elsewhere()}, "ctl", op, "T1"); code != 0 {
				l.fail("在 Rex 的终端里对不开 Rex 的一件按 %s，退出 %d：%s", op, code, out)
			}
		}
		l.release("一干着")
		l.untilWait("deliver")
		if code, out := l.at([]string{l.elsewhere()}, "ctl", "stop", "T1"); code != 0 {
			l.fail("停止，退出 %d：%s", code, out)
		}
		l.poll("都退了", l.noRun)
	})
}

// 只有 open 读环境：连哪个 Rex、用哪个 rex 程序、开不开 Rex，开的时候定下、记进 host.json，地址存成解开以后的路径。
// 以后环境里写什么都不看，也不比：照样办，每一次叫 rex 指的都是记下的那个。登记不全是另一回事，说是哪个文件。
func TestOnlyOpenReadsTheEnvironment(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		calls := l.watchRex()
		l.r5One()
		if s := read(l.taskDir() + "/host.json"); !strings.Contains(s, `"Server":"`+l.socketFile()+`"`) {
			l.fail("开的时候写的是 %s，登记里该存解开以后的路径：%s", l.socket(), s)
		}
		typed := l.dir + "/叫错了"
		wrong := l.dir + "/不该叫的 rex"
		l.write(wrong, "#!/bin/sh\necho \"$@\" >> '"+typed+"'\nexit 9\n")
		l.ok(os.Chmod(wrong, 0o700))
		page := 0
		for i, extra := range [][]string{nil, {l.elsewhere()}, {"FW_HOST=none"}, {l.elsewhere(), "FW_HOST=none", "FW_REX=" + wrong}, {"REX_SERVER=乱写的", "FW_HOST=也是乱写的"}, {"REX_SERVER=", "FW_HOST=", "FW_REX="}} {
			do := func(args ...string) {
				if code, out := l.at(extra, append([]string{"ctl", args[0], "T1"}, args[1:]...)...); code != 0 {
					l.fail("终端里写着 %q，按 %v，退出 %d：%s", extra, args, code, out)
				}
			}
			l.killBoth() // 要叫 rex 才找得回来
			do("find")
			do("state")
			do("pause")
			do("resume")
			switch i {
			case 0:
				l.release("一干着")
				page = l.untilWait("deliver")
			case 1:
				do("rework", strconv.Itoa(page), "再改")
				l.until("返工以后新的一页", func(s status) bool { return s.wait() == "deliver" && s.Gate.Wait.ID != page })
			}
		}
		l.killBoth()
		kept := read(l.taskDir() + "/host.json")
		l.spoilHost("Blocks", nil)
		if code, out := l.at(nil, "ctl", "find", "T1"); code == 0 || !strings.Contains(out, "host.json") {
			l.fail("登记不全，退出 %d，没说是哪个文件：%s", code, out)
		}
		l.write(l.taskDir()+"/host.json", kept)
		if code, out := l.at([]string{l.elsewhere(), "FW_HOST=none"}, "ctl", "stop", "T1"); code != 0 {
			l.fail("停止，退出 %d：%s", code, out)
		}
		l.poll("都退了", l.noRun)
		for _, s := range calls() {
			if s != l.socketFile() {
				l.fail("有一次 rex 指的是 %q，该是记下的 %s", s, l.socketFile())
			}
		}
		if b := read(typed); b != "" {
			l.fail("叫了终端里写的那个 rex：%s", b)
		}
	})
}

// 用哪一份 rex 程序：开的时候写明了才记下；没写就不记，每次用应用里带的那一份，不去 PATH 里找。
// 记下的那一份后来不在了：要用 Rex 的命令拒绝，说清是哪一份；用不着 Rex 的照办。
func TestWhichRexProgramIsUsed(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		recorded := func() string {
			var h struct{ Rex string }
			l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/host.json")), &h))
			return h.Rex
		}
		called, bin := l.dir+"/PATH 里的被叫了", l.dir+"/另有一个 bin"
		l.ok(os.Mkdir(bin, 0o700))
		l.write(bin+"/rex", "#!/bin/sh\necho \"$@\" >> '"+called+"'\nexit 9\n")
		l.ok(os.Chmod(bin+"/rex", 0o700))
		path := "PATH=" + bin + ":" + l.path()
		l.book("turn", rule{"when": "start 1", "code": "乙"})
		l.writeSpec(l.dir + "/spec.json")
		if code, out := l.at([]string{path, "REX_SERVER=" + l.socket()}, "ctl", "open", "T1", l.dir+"/spec.json"); code != 0 {
			l.fail("没写 FW_REX，开不了，退出 %d：%s", code, out)
		}
		l.untilWait("deliver")
		l.killBoth()
		if code, out := l.at([]string{path}, "ctl", "find", "T1"); code != 0 || recorded() != "" {
			l.fail("没写 FW_REX，不该把当时的路径记死：记的是 %q，找回退出 %d：%s", recorded(), code, out)
		}
		if code, out := l.at([]string{path}, "ctl", "stop", "T1"); code != 0 {
			l.fail("停止，退出 %d：%s", code, out)
		}
		l.poll("都退了", l.noRun)
		if b := read(called); b != "" {
			l.fail("去 PATH 里找了 rex：%s", b)
		}

		l.task = "T2"
		l.watchRex()
		l.open()
		l.untilWait("deliver")
		if recorded() != l.rexBin {
			l.fail("写明了 FW_REX=%s，记的是 %q", l.rexBin, recorded())
		}
		l.ok(os.Rename(l.rexBin, l.rexBin+"-挪走了"))
		if code, out := l.at(nil, "ctl", "state", "T2"); code != 0 {
			l.fail("看现状用不着 rex，退出 %d：%s", code, out)
		}
		l.killBoth()
		if code, out := l.at(nil, "ctl", "find", "T2"); code == 0 || !strings.Contains(out, l.rexBin) || strings.Contains(out, "panic") || !l.noRun() {
			l.fail("记下的那一份不在了，按找回，退出 %d，该说清是 %s：%s", code, l.rexBin, out)
		}
		if code, out := l.at(nil, "ctl", "stop", "T2"); code != 0 {
			l.fail("记下的那一份不在了，按停止，退出 %d：%s", code, out)
		}
		l.poll("都退了", l.noRun)
	})
}

// AF05 信箱里登记的客户端，系统不让读：飞轮不知道人还在不在，不放。话里先说修权限，修好以后照着敲就成；没修好以前不许叫人白敲。
func TestUnreadableClientRecordSaysFixItFirst(t *testing.T) {
	for _, file := range []string{"dev.json", "plan.json"} {
		t.Run(file, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				client := l.r5One()
				l.r5Lost(l.r5Remove)
				l.kill(client.Pid, client.Born)
				path := l.mail() + file
				if _, err := os.Stat(path); os.IsNotExist(err) {
					l.write(path, read(l.mail()+"dev.json"))
				}
				l.ok(os.Chmod(path, 0))
				l.r5Open("T2")
				says := func(what, out string) {
					l.Helper()
					fix, cmd := strings.Index(out, "修复权限"), r5Command.FindStringIndex(out)
					if fix < 0 || !strings.Contains(out, file) || cmd != nil && cmd[0] < fix {
						l.fail("%s，没先说修好哪个文件的权限：%s", what, out)
					}
				}
				code, released := l.ctl("release")
				if code == 0 {
					l.fail("不知道客户端还在不在，却放开了：%s", released)
				}
				says("按放开", released)
				code, stopped := l.ctl("stop")
				if code != 0 {
					l.fail("停止，退出 %d：%s", code, stopped)
				}
				// 信箱登记的不是 T2，它停了就用不着：不叫它去放，也不去放
				if strings.Contains(stopped, "fw ctl") {
					l.fail("信箱是别人的，停完了还叫人做什么：%s", stopped)
				}
				l.poll("都退了", l.noRun)
				box := l.r5Box()
				if code, out := l.ctl("release"); code != 0 || !strings.Contains(out, "不用再放开") {
					l.fail("停完了按放开，退出 %d：%s", code, out)
				}
				l.r5Same("停完了的按放开", box)
				l.ok(os.Chmod(path, 0o600))
				box = l.r5Box() // 这才读得到那一份的内容
				l.r5Open("T3")
				l.r5Follows(l.r5Refused(box, "T1"), "fw ctl release T3", "fw ctl resume T3")
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}
