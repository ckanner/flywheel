package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// 第十三轮评审（AJ01–AJ11）：话里的命令站在哪儿敲都动的是同一件；收证据的只记事实，叫人做什么在出话的那一处现算。

// AJ01 数据目录就是默认的那一个，话里照样写明。人站在设了另一个 FW_HOME 的终端里照抄，动的还是说话的这一件，不是那边同名的。
func TestCommandsAlwaysNameTheirDataDirectory(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.home = l.dir + "/user/.flywheel/rex"
		l.ok(os.MkdirAll(l.home, 0o700))
		mine := l.r5One()
		other := newLab(t, l.door, "none")
		other.home = l.dir + "/别处的 h" // 就是“别的数据目录下”那个终端里写的
		other.ok(os.Mkdir(other.home, 0o700))
		theirs := other.r5One()

		l.place = "别的数据目录下"
		code, said := l.at(nil, "ctl", "release", "T1")
		if code == 0 {
			l.fail("自己还在干，放开退出 0：%s", said)
		}
		l.r5Follows(said, "fw ctl stop T1")
		if !mine.gone() || theirs.gone() {
			l.fail("照抄默认数据目录里那一件的话：该停的停了=%v，另一个目录里同名的那件也停了=%v：%s", mine.gone(), theirs.gone(), said)
		}
		l.poll("都退了", l.noRun)
		other.release("一干着")
		other.untilWait("deliver")
		other.settled()
	})
}

// AJ02 停的时候信箱没放开，整个数据目录后来搬走了：现状里那一条写的是现在的位置，照着敲就成。流水里不留命令。
func TestStoppedThenMovedNamesTheNewPlace(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r5One()
		open := l.r5LockMail()
		l.must("stop")
		l.poll("都退了", l.noRun)
		open()
		if b := read(l.taskDir() + "/events.jsonl"); strings.Contains(b, "fw ctl ") {
			l.fail("命令连同那时候的数据目录记进了流水：%s", b)
		}
		l.ok(os.Rename(l.home, l.home+"-搬了"))
		l.home += "-搬了"
		l.r5Follows(l.r5Says(), "fw ctl release T1")
		if all := l.r5Says(); strings.Contains(all, "没放开") {
			l.fail("放开了，现状还说没放开：%s", all)
		}
		l.r5Next()
	})
}

// 飞轮还在跑的时候整份拷一份：它随时在写，拷到一半临时文件会被换走，cp 就报没这个文件。拷到完整的一份为止。
func (l *lab) r5CopyLive(from, to string) {
	l.Helper()
	l.poll("拷出完整的一份", func() bool {
		return os.RemoveAll(to) == nil && exec.Command("cp", "-Rp", from, to).Run() == nil
	})
}

// AJ03 在同一个数据目录里整份拷了一份：不管原来那件停没停，对拷的这份说它是谁的复制品，一样不动。
// 真的只是改了名（原来的位置没有它了），才叫人改回原名；已经停妥的，说已停止。
func TestCopyBesideTheOriginalIsNamedAsACopy(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		client := l.r5One()
		first := l.taskDir()
		beside := l.home + "/tasks/T1bak"
		copied := func() {
			l.Helper()
			l.r5CopyLive(first, beside)
			before, own := r5Files(l, beside), r5Files(l, first)
			for _, op := range []string{"find", "resume", "pause", "release", "stop"} {
				code, out := l.at(nil, "ctl", op, "T1bak")
				if !strings.Contains(out, "复制品") || !strings.Contains(out, first) || strings.Contains(out, "改回原名") || strings.Contains(out, "panic") {
					l.fail("对拷来的那份按 %s，退出 %d，该说它是 %s 的复制品：%s", op, code, first, out)
				}
			}
			if now := r5Files(l, beside); now != before {
				l.fail("动了拷来的那份：\n原来\n%s现在\n%s", before, now)
			}
			if now := r5Files(l, first); l.noRun() && now != own {
				l.fail("动了原来那件：\n原来\n%s现在\n%s", own, now)
			}
		}
		l.untilLog("在干", 1, holding("一干着"))
		copied()
		if client.gone() {
			l.fail("在复制品里敲，把原来那件的客户端收了")
		}
		renamed := func(want, not string) {
			l.Helper()
			l.poll("清掉拷来的", func() bool { return os.RemoveAll(beside) == nil })
			l.ok(os.Rename(first, beside))
			if code, out := l.at(nil, "ctl", "find", "T1bak"); code == 0 || !strings.Contains(out, want) || strings.Contains(out, not) || strings.Contains(out, "复制品") {
				l.fail("只是改了名，退出 %d，该说%s：%s", code, want, out)
			}
			l.ok(os.Rename(beside, first))
		}
		l.killBoth()
		renamed("改回原名", "任务已停止")
		l.must("stop")
		l.poll("都退了", l.noRun)
		copied()
		renamed("任务已停止", "改回原名") // 停妥了的，先说已停止
		l.r5Next()
	})
}

// AJ04 占着信箱的是正在干活的别人：不管从哪个出口说，都不提它的客户端，更不叫人关。
// 这里走“重看”那条路：自己的编号文件读不出来，裁判又重起了，隔一秒看一回，看三回才停。
func TestNeverPointsAtTheOwnersClient(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		client := l.r5One()
		l.r5Open("T2")
		l.r5Refused(l.r5Box())
		number := l.taskDir() + "/mailbox.json"
		l.Cleanup(func() { os.Chmod(number, 0o600) })
		l.ok(os.Chmod(number, 0))
		l.s3KillJudge()
		look := func() string {
			said := l.r5Says() + read(l.taskDir()+"/run.out")
			if strings.Contains(said, strconv.Itoa(client.Pid)) || strings.Contains(said, "还在向") {
				l.fail("T1 正在干活，T2 却提起它的客户端 %d：%s", client.Pid, said)
			}
			return said
		}
		l.poll("看了三回，停下来说编号文件读不出", func() bool {
			return strings.Contains(look(), "连续 3 次")
		})
		l.ok(os.Chmod(number, 0o600))
		said := l.r5Says()
		if client.gone() {
			l.fail("T1 的客户端没了")
		}
		l.r5Other(l.home, "T1", func() { l.must("stop") })
		l.r5Follow(said)
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	})
}

// AJ07 停在信箱上，话的最后一步都是一条照抄就成的命令：先照话里说的修好，再敲它，接着干到交付。
func TestMailboxTroubleEndsWithACommand(t *testing.T) {
	type trouble struct {
		breaks, fix func(l *lab)
		says        string
	}
	mode := func(path string) trouble {
		return trouble{func(l *lab) {
			l.Cleanup(func() { os.Chmod(l.tree+path, 0o700) })
			l.ok(os.Chmod(l.tree+path, 0))
		}, func(l *lab) { l.ok(os.Chmod(l.tree+path, 0o700)) }, path}
	}
	for what, c := range map[string]trouble{
		"编号文件没了": {func(l *lab) { l.ok(os.Rename(l.taskDir()+"/mailbox.json", l.dir+"/挪走的编号")) },
			func(l *lab) { l.ok(os.Rename(l.dir+"/挪走的编号", l.taskDir()+"/mailbox.json")) }, "tasks/T1/mailbox.json"},
		"规格换了工作树": {func(l *lab) {
			l.write(l.dir+"/好的规格", read(l.taskDir()+"/spec.json"))
			l.write(l.dir+"/别的规格", strings.Replace(read(l.taskDir()+"/spec.json"), l.tree+`"`, l.dir+`/别的树"`, 1))
			l.ok(os.Rename(l.dir+"/别的规格", l.taskDir()+"/spec.json")) // 一下换好：直接写，裁判会碰巧读到半份
		}, func(l *lab) { l.ok(os.Rename(l.dir+"/好的规格", l.taskDir()+"/spec.json")) }, "规格里的工作树"},
		"信箱登记不让读": mode("/.fw/mail/mailbox.json"),
		"信箱锁打不开":  mode("/.fw/mailbox.lock"),
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				if what == "编号文件没了" && l.door == "codex" {
					// 第二次开始未配对，才能验证丢了停止时必须找人确认。
					l.book("turn-hooks", rule{"when": "-", "times": 1, "hooks": []string{"dup-start"}})
				}
				l.r5One()
				c.breaks(l)
				l.release("一干着")
				l.until("停在信箱上", func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, "mailbox") })
				said := l.r5Says()
				if !strings.Contains(said, c.says) {
					l.fail("没说清是哪儿的毛病，该有 %q：%s", c.says, said)
				}
				page := read(l.taskDir() + "/run.out")
				if !strings.Contains(page[strings.LastIndex(page, c.says):], "fw ctl resume T1") {
					l.fail("面板上没给出下一步：%s", page)
				}
				c.fix(l)
				l.r5Follows(said, "fw ctl resume T1")
				if what == "编号文件没了" && l.door == "codex" {
					// 停下的钩子跑起来时看见编号没了，认不出这件事，没投成；Codex 只有结尾行说不准，摆页以前再请你看一眼（docs/files.md“最后一道关”）
					l.until("请你看一眼开发那一格", func(s status) bool { return slices.Equal(s.Held, []string{"hook"}) })
					l.must("resume")
				}
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}

// AJ11 开的时候写的 FW_HOST、FW_REX 不漏进客户端：客户端里再敲 open，照它自己那时候写的办。
func TestOpeningSettingsDoNotReachTheClient(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		out := l.dir + "/客户端的环境"
		l.book("turn", rule{"when": "start 1", "code": "乙", "shell": []string{"/bin/sh", "-c", "env > '" + out + ".new'; mv '" + out + ".new' '" + out + "'"}})
		l.writeSpec(l.dir + "/spec.json")
		where := []string{"FW_REX=/写在终端里的"}
		if l.host == "rex" {
			l.watchRex()
			where = []string{"FW_REX=" + l.rexBin, "REX_SERVER=" + l.socket(), "FW_HOST=rex"}
		} else {
			where = append(where, "FW_HOST=none")
		}
		if code, said := l.at(where, "ctl", "open", "T1", l.dir+"/spec.json"); code != 0 {
			l.fail("开不了，退出 %d：%s", code, said)
		}
		l.untilWait("deliver")
		l.poll("客户端写下了自己的环境", func() bool { return read(out) != "" })
		for _, line := range strings.Split(read(out), "\n") {
			if k, _, _ := strings.Cut(line, "="); k == "FW_HOST" || k == "FW_REX" {
				l.fail("客户端里还有 %s", line)
			}
		}
		l.settled()
	})
}

// AJ05 回执没了、空了、只有半份：这一代头一回起来时记下的格号还在，照它认。原来那一格被 Rex 带回来，起得来；
// 整行抄到同一个服务的另一格里，不起，不写。
func TestPaneIsKnownWithoutItsReceipt(t *testing.T) {
	for what, spoil := range map[string]func(l *lab, path string){
		"回执没了":   func(l *lab, path string) { l.ok(os.Remove(path)) },
		"回执是空的":  func(l *lab, path string) { l.write(path, "") },
		"回执只有半份": func(l *lab, path string) { b := read(path); l.write(path, b[:len(b)/2]) },
	} {
		t.Run(what, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				if l.host != "rex" {
					t.Skip("没有 Rex，没跑")
				}
				l.r5One()
				args, env := l.sameRun()
				seat := l.r5Pane("dev")
				mine := l.ownPane(l.pane("dev").ID)
				l.killBoth()
				l.r5GuardPublished()
				for _, role := range []string{"run", "dev"} {
					spoil(l, l.taskDir()+"/panes/"+l.r5Pane(role)+"/receipt.json")
				}
				extra := append(slices.Clone(env), "REX_SERVER="+l.socket(), "REX_BLOCK="+mine)
				l.stale("同一个服务的另一格里", "find", extra, args...)
				l.stale("同一个服务的另一格里", "find", extra, "seat", "T1", "dev", "1", seat)
				l.rex("block", "close", "-s", l.blocks()[0].Session, mine)
				l.stopRex(false) // 带回来的起得来。强杀那一半见 Test27RestartRex
				l.poll("都没了", l.noRun)
				l.startRex()
				l.poll("重启以后，飞轮那一格自己起来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
				l.sameFirst("重启带回来", "run")
				l.release("一干着")
				l.must("find")
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}

// AJ05 不许误挡的另两样：找回、重开新开的一代，格号和上一代不一样；开格的命令做成了、一个字没回，回执从来是空的。
func TestNewPaneIsNotMistakenForAStranger(t *testing.T) {
	restartWithoutReceipt(t, "存好再关")
}

func TestNewPaneImmediateShutdown(t *testing.T) {
	restartWithoutReceipt(t, "马上关服")
}

func TestNewPaneNeedsExplicitFind(t *testing.T) {
	restartWithoutReceipt(t, "没有恢复规则")
}

// 三条都先换过开格代号，再让开格成功却没有回执。只有 Rex 存下来的那条
// 恢复命令能让原格自己起来。关服后的快照决定预期，不看等了多久。
func restartWithoutReceipt(t *testing.T, when string) {
	r4Doors(t, host(), func(t *testing.T, l *lab) {
		if l.host != "rex" {
			t.Skip("没有 Rex，没跑")
		}
		if when == "没有恢复规则" {
			l.stopRex(false)
			l.write(l.dir+"/init.lua", "")
			l.startRex()
		}
		l.rexBin = l.dir + "/rex"
		dumb := l.dir + "/哑了"
		l.write(l.rexBin, "#!/bin/sh\ncase \"$2\" in new|split|window) if [ -e '"+dumb+"' ]; then '"+rexApp+"' \"$@\" > /dev/null; exit 0; fi ;; esac\nexec '"+rexApp+"' \"$@\"\n")
		l.ok(os.Chmod(l.rexBin, 0o700))
		l.oneReturn()
		l.open()
		page := l.untilWait("deliver")
		first := l.state().Gate.Wait
		if first == nil || first.ID != page || first.Key == nil || l.count(did("")) != 2 {
			l.fail("没摆成：应当办完两封信，停在有指纹的交付页")
		}
		old := l.r5Pane("run")
		initial := l.pane("run").ID
		l.killBoth()
		l.rex("block", "close", "-s", l.blocks()[0].Session, initial)
		l.must("find")
		if l.r5Pane("run") == old || l.pane("run").ID == initial {
			l.fail("没摆成：找回没有另开一代")
		}
		l.sameFirst("找回新开的一代", "run")
		seat := l.pane("dev").ID
		l.rex("block", "close", "-s", l.blocks()[0].Session, seat)
		l.until("开发那格关了", func(s status) bool { return slices.Contains(s.Held, "dev") })
		l.must("reopen", "dev")
		l.poll("开发那格又开了", func() bool { b := l.pane("dev"); return b != nil && b.ID != seat })
		l.sameFirst("重开新开的一代", "dev")
		// 关掉飞轮那一格再找回，这一回开格的命令不回话
		b := l.pane("run").ID
		l.killBoth()
		l.rex("block", "close", "-s", l.blocks()[0].Session, b)
		l.write(dumb, "")
		l.ctl("find")
		l.poll("没有回执的那一格起来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
		if s := read(l.taskDir() + "/panes/" + l.r5Pane("run") + "/receipt.json"); s != "" {
			l.fail("没摆成：回执不是空的：%s", s)
		}
		l.sameFirst("开格的死在写回执以前", "run")
		l.ok(os.Remove(dumb))
		if when == "存好再关" {
			l.saved()
		}
		l.stopRex(false)
		l.poll("都没了", l.noRun)
		gen := l.r5Pane("run")
		savedBlock, saved := l.resumeRecord(gen)
		l.Logf("%s：这一格的恢复命令保存了=%v", when, saved)
		if when == "存好再关" && !saved || when == "没有恢复规则" && saved {
			l.fail("关服后恢复命令和预期不符")
		}
		l.startRex()
		alive := func() bool { p, j := l.runs(); return p != 0 && j != 0 }
		if saved {
			l.poll("重启带回来，照样起", alive)
			if l.r5Pane("run") != gen {
				l.fail("在原格恢复却换了一代")
			}
			l.sameFirst("重启带回来", "run")
		} else {
			l.poll("没保存命令，原格只带回 shell", func() bool {
				return l.noRun() && slices.ContainsFunc(l.blocks(), func(b block) bool {
					return b.ID == savedBlock && b.Args == "/bin/zsh"
				})
			})
		}
		l.must("find")
		l.poll("找回父子", alive)
		l.sameFirst("找回后", "run")
		l.until("还在那一页", func(s status) bool {
			return s.wait() == "deliver" && s.Gate.Wait.ID == page && s.Gate.Wait.Key != nil && *s.Gate.Wait.Key == *first.Key
		})
		if !saved {
			if slices.Contains(l.state().Held, "dev") {
				l.must("reopen", "dev")
			}
			l.until("接手原来的交付", func(s status) bool { return len(s.Held) == 0 && s.wait() == "deliver" })
			l.merge(expect{})
		} else {
			l.must("stop")
		}
		if n := l.count(did("")); n != 2 {
			l.fail("原来两封信办了 %d 次", n)
		}
		l.poll("都退了", l.noRun)
	})
}

// 只读这个私有服务已关停的快照。看不清记录、命令过时和没有命令要分开。
func (l *lab) resumeRecord(gen string) (string, bool) {
	l.Helper()
	var first struct{ Block string }
	l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/panes/"+gen+"/starting.json")), &first))
	id, ok := strings.CutPrefix(first.Block, "block:")
	if !ok || id == "" || strings.ContainsAny(id, "/[]*?") {
		l.fail("开格登记不完整")
	}
	all, err := filepath.Glob(l.dir + "/state/servers/*/snapshot/blocks/" + id + "/*/state.json")
	l.ok(err)
	if len(all) != 1 {
		l.fail("关服后原格的快照应只有一份，得到 %v", all)
	}
	var s struct {
		Version int
		Resume  json.RawMessage
	}
	l.ok(json.Unmarshal([]byte(read(all[0])), &s))
	if s.Version != 1 {
		l.fail("关服后原格的快照版本不明：%d", s.Version)
	}
	if s.Resume == nil {
		return first.Block, false
	}
	var resume struct{ Command []string }
	l.ok(json.Unmarshal(s.Resume, &resume))
	if !slices.Equal(resume.Command, []string{l.fw, "run", l.task, gen}) {
		l.fail("原格保存的命令与本代不符")
	}
	return first.Block, true
}

// sameFirst 这一代头一回起来时记下的格号，就是它现在真的在的那一格。
func (l *lab) sameFirst(when, role string) {
	l.Helper()
	var first struct{ Block string }
	path := l.taskDir() + "/panes/" + l.r5Pane(role) + "/starting.json"
	l.poll(when+"，记下了格号", func() bool { return json.Unmarshal([]byte(read(path)), &first) == nil && first.Block != "" })
	if b := l.pane(role); b == nil || b.ID != first.Block {
		l.fail("%s，%s 记下的格号是 %s，它在的是 %+v", when, role, first.Block, b)
	}
	l.Logf("%s：%s 记下的和真在的是同一格 %s", when, role, first.Block)
}

// saved 等 Rex 存好盘：两格都记下了重启以后怎么带回来。只看格子列没列出来不够，那以后还要过一会儿。
func (l *lab) saved() {
	l.Helper()
	gen := l.r5Pane("run")
	l.poll("Rex 存好了盘", func() bool {
		all, _ := filepath.Glob(l.dir + "/state/servers/*/snapshot/blocks/*/*/state.json")
		return slices.ContainsFunc(all, func(path string) bool {
			var s struct {
				Resume struct{ Command []string }
			}
			return json.Unmarshal([]byte(read(path)), &s) == nil && slices.Contains(s.Resume.Command, gen)
		})
	})
}
