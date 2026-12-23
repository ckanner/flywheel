package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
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

// AF01 stop 的本分是停，release 只动信箱：登记坏了一部分、终端里写着别的服务，都不许拦。
func TestStopAndReleaseAreNotStoppedByTheAddress(t *testing.T) {
	for what, spoil := range map[string]func(l *lab) []string{
		"开窗登记没了": func(l *lab) []string { l.spoilHost("Panes", nil); return nil },
		"格子位置没了": func(l *lab) []string { l.spoilHost("Blocks", nil); return nil },
		"服务是空的":  func(l *lab) []string { l.spoilHost("Server", ""); return nil },
		"终端里是别的服务，还写着不要 Rex": func(l *lab) []string {
			return []string{l.elsewhere(), "FW_HOST=none"}
		},
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, host(), func(t *testing.T, l *lab) {
				if l.host != "rex" {
					t.Skip("没有 Rex，没跑")
				}
				l.watchRex()
				client := l.r5One()
				_, judge := l.runs()
				open := l.r5LockMail()
				extra := spoil(l)
				if code, out := l.at(extra, "ctl", "stop", "T1"); code != 0 || !client.gone() {
					l.fail("裁判活着按停止，退出 %d，客户端没了=%v：%s", code, client.gone(), out)
				}
				if s := l.state(); !strings.Contains(l.r5Says(), "没放开") {
					l.fail("没摆成：信箱锁占着，停完却没说没放开：%s（裁判 %d）", s.Line, judge)
				}
				open()
				if code, out := l.at(extra, "ctl", "release", "T1"); code != 0 {
					l.fail("放开信箱用不到 Rex，退出 %d：%s", code, out)
				}
				if len(r5Released(l)) != 1 {
					l.fail("说放开了，信箱没挪走")
				}
				l.poll("都退了", l.noRun)
			})
		})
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
	if got := r5Command.FindAllString(said, -1); !slices.Equal(got, []string{want}) {
		l.fail("该只叫人敲 %q，叫人敲的是 %q：%s", want, got, said)
	}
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
		seat := l.r5Pane("dev")
		l.killBoth()
		for where, extra := range map[string][]string{"普通终端里": nil, "带着飞轮那几样环境，不在格子里": env} {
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

// AF04 同一个套接字换种写法是同一个服务；真不一样的，两边各是什么都写出来，给一条照抄就成的；登记不全是另一回事，不说成服务不对。
func TestTheSameServerWrittenAnotherWay(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		l.watchRex()
		l.r5One()
		sock := strings.TrimPrefix(l.socket(), "unix://")
		link := l.dir + "/换条路"
		l.ok(os.Symlink(l.dir, link))
		l.ok(os.Symlink(sock, l.dir+"/有 空格.sock"))
		l.ok(os.Symlink(sock, l.dir+"/a%20b.sock"))
		for what, s := range map[string]string{"不带前缀": sock, "经过一个链接": "unix://" + link + "/r.sock",
			"空格写成 %20，Rex 在自己的格子里就这么写": "unix://" + l.dir + "/有%20空格.sock", "带前缀，空格原样": "unix://" + l.dir + "/有 空格.sock",
			"没有前缀，名字里真有个 %20": l.dir + "/a%20b.sock", "带前缀，名字里真有个 %20": "unix://" + l.dir + "/a%2520b.sock"} {
			if code, out := l.at([]string{"REX_SERVER=" + s}, "ctl", "find", "T1"); code != 0 {
				l.fail("同一个套接字，%s，退出 %d：%s", what, code, out)
			}
		}
		for _, op := range []string{"find", "resume"} {
			for _, extra := range [][]string{{l.elsewhere()}, {l.elsewhere(), "FW_HOST=none"}, {"FW_HOST=none"}} {
				code, out := l.at(extra, "ctl", op, "T1")
				if code == 0 || strings.Contains(out, "panic") || strings.Contains(out, "登记不全") {
					l.fail("写明 %q，按 %s，退出 %d：%s", extra, op, code, out)
				}
				if len(extra) == 2 || strings.HasPrefix(extra[0], "REX_SERVER") {
					for _, want := range []string{l.socket(), strings.TrimPrefix(l.elsewhere(), "REX_SERVER=")} {
						if !strings.Contains(out, want) {
							l.fail("两边不一样，没写出 %s：%s", want, out)
						}
					}
				}
				// 就在那个终端里照抄
				line := r5Command.FindString(out)
				if !strings.HasSuffix(line, "fw ctl "+op+" T1") || !strings.HasPrefix(line, "env -u ") {
					l.fail("没给能照抄的：%q：%s", line, out)
				}
				if again, err := l.typedAt(extra, line); err != nil {
					l.fail("照抄 %q 走不通（%v）：%s", line, err, again)
				}
			}
		}
		l.killBoth()
		kept := read(l.taskDir() + "/host.json")
		l.spoilHost("Blocks", nil)
		if code, out := l.at(nil, "ctl", "find", "T1"); code == 0 || !strings.Contains(out, "host.json") || strings.Contains(out, "不匹配") || strings.Contains(out, "env -u") {
			l.fail("登记不全，退出 %d，说成了服务不对，或者没说是哪个文件：%s", code, out)
		}
		l.write(l.taskDir()+"/host.json", kept)
		l.must("find")
		l.release("一干着")
		l.untilWait("deliver")
		l.settled()
	})
}

// typedAt 在某个终端里原样敲一行。
func (l *lab) typedAt(extra []string, line string) (string, error) {
	l.Helper()
	bin := l.dir + "/typed"
	l.ok(os.MkdirAll(bin, 0o700))
	if err := os.Symlink(l.fw, bin+"/fw"); err != nil && !os.IsExist(err) {
		l.fail("%v", err)
	}
	c := exec.Command("/bin/sh", "-c", line)
	c.Dir = l.dir
	c.Env = append(slices.DeleteFunc(l.plainEnv(), func(kv string) bool { return strings.HasPrefix(kv, "PATH=") }), append(extra, "PATH="+bin+":"+l.path())...)
	out, err := c.CombinedOutput()
	return string(out), err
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
				says("停了，没放开", stopped)
				l.poll("都退了", l.noRun)
				l.ok(os.Chmod(path, 0o600))
				l.r5Follows(stopped, "fw ctl release T2")
				l.task = "T3"
				l.open()
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}
