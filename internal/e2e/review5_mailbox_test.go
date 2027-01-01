package e2e

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 信箱是谁的（第五轮 W01–W07、X01–X11）。规矩只有几条：
// 登记只有它的主人自己、`find`、人明说“放开”能改，别的命令一个字都不动；
// 登记指的那一件不在那儿了，新来的也不接，说清看到了什么、怎么办；
// 放开是人的一步：整个信箱原样挪到一边，什么都不删，登记在册的客户端还活着就不放。

// r5Owner 是工作树的信箱登记里写的：哪一件、它的任务目录。
func (l *lab) r5Owner() (raw, id, place string) {
	l.Helper()
	raw = read(l.mail() + "mailbox.json")
	var one string
	l.ok(json.Unmarshal([]byte(raw), &one))
	id, place, _ = strings.Cut(one, " ")
	if id == "" || place == "" {
		l.fail("没摆成：信箱登记该写着编号和目录：%s", raw)
	}
	return
}

// r5Box 是信箱里现在的登记（哪一件的、哪个客户端的）、信、回执、问题、申诉，路径从 l.mail() 算起。
func (l *lab) r5Box() map[string]string {
	l.Helper()
	all := map[string]string{}
	for path, text := range l.r5Kept() {
		name, ok := strings.CutPrefix(l.tree+"/"+path, l.mail())
		first, _, _ := strings.Cut(name, "/")
		if ok && slices.Contains([]string{"mailbox.json", "dev.json", "plan.json", "inbox", "done", "question.json", "dispute.json"}, first) {
			all[name] = text
		}
	}
	return all
}

// r5Kept 是工作树里除了 .git 以外的每一个文件。
func (l *lab) r5Kept() map[string]string {
	l.Helper()
	all := map[string]string{}
	l.ok(filepath.WalkDir(l.tree, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // 客户端、裁判正在写的临时文件
		}
		if err == nil && d.Name() == ".git" {
			return fs.SkipDir
		}
		if err == nil && d.Type().IsRegular() {
			all[strings.TrimPrefix(path, l.tree+"/")] = read(path)
		}
		return err
	}))
	return all
}

// r5Same 信箱里一样没多、一样没少、一字没动。
func (l *lab) r5Same(what string, box map[string]string) {
	l.Helper()
	if now := l.r5Box(); !maps.Equal(now, box) {
		l.fail("%s，动了别人的信箱：\n原来 %q\n现在 %q", what, box, now)
	}
}

// r5Still 原来在信箱里的每一份，挪到哪儿都行，要一字不差地还在这棵工作树里。
func (l *lab) r5Still(what string, box map[string]string) {
	l.Helper()
	kept := l.r5Kept()
	for name, text := range box {
		found := false
		for path, now := range kept {
			found = found || strings.HasSuffix(path, name) && now == text
		}
		if !found {
			l.fail("%s，原来的 %s（%q）没了：%v", what, name, text, slices.Sorted(maps.Keys(kept)))
		}
	}
}

// r5Says 现状里现在说的话。以前每个请求判成什么（Decisions）也在里面，那是旧账，不算现在说的。
func (l *lab) r5Says() string {
	l.Helper()
	_, all := l.ctl("state")
	var s map[string]json.RawMessage
	if err := json.Unmarshal([]byte(all), &s); err != nil {
		l.fail("现状读不懂：%v：%s", err, all)
	}
	delete(s, "Decisions")
	b, err := json.Marshal(s)
	l.ok(err)
	return string(b)
}

// r5Open 开一件，不管退出码是几：信箱是别人的，开出来停着。
func (l *lab) r5Open(task string) {
	l.Helper()
	l.task = task
	l.writeSpec(l.dir + "/spec.json")
	l.ctl("open", l.dir+"/spec.json")
}

// r5Refused 信箱不是它的：停在信箱上，说清登记给谁、在哪儿。按继续不算成（退出 4），说的是同一回事；谁的东西都没动。
func (l *lab) r5Refused(box map[string]string, want ...string) string {
	l.Helper()
	l.until("停在信箱上", func(s status) bool {
		return s.NeedsYou && s.Gate.Paused && slices.Contains(s.Held, "mailbox")
	})
	all := l.r5Says()
	code, out := l.ctl("resume")
	if code != 4 {
		l.fail("信箱不是它的，按继续退出 %d，该是 4：%s", code, out)
	}
	for _, w := range want {
		if !strings.Contains(all, w) {
			l.fail("现状没说 %q：%s", w, all)
		}
		if !strings.Contains(out, w) {
			l.fail("按继续的答复没说 %q：%s", w, out)
		}
	}
	l.r5Same("按了继续", box)
	return all
}

// r5Free 照现状里给的那一句放开信箱，再按继续。
func (l *lab) r5Free() {
	l.Helper()
	line := "fw ctl release " + l.task
	if !strings.Contains(l.r5Says(), line) {
		l.fail("没给出放开信箱能照抄的那一句 %q：%s", line, l.state().Line)
	}
	box, own := l.r5Box(), l.tree+"/.fw/使用者自己的.txt"
	l.write(own, "别动")
	cases := read(l.tree + "/.fw/cases.json")
	before := r5Released(l)
	l.must("release")
	added := slices.DeleteFunc(r5Released(l), func(dir string) bool { return slices.Contains(before, dir) })
	if len(added) != 1 {
		l.fail("放开一次，该正好多出一个 .fw/released-…，多出来的是 %v", added)
	}
	for name, text := range box {
		if now := read(added[0] + "/" + name); now != text {
			l.fail("放开以后，%s/%s 是 %q，原来是 %q", added[0], name, now, text)
		}
	}
	if read(own) != "别动" || read(l.tree+"/.fw/cases.json") != cases {
		l.fail("放开信箱，动了使用者自己放在 .fw 里的东西：%v", r5Dirs(l.tree+"/.fw"))
	}
	if _, err := os.Lstat(l.mail() + "mailbox.json"); !os.IsNotExist(err) {
		l.fail("放开了，登记还在（%v）", err)
	}
	l.r5Still("放开信箱", box)
	l.must("resume")
	l.poll("领到以后，停着的话就没有了", func() bool {
		return !slices.Contains(l.state().Held, "mailbox") && !strings.Contains(l.r5Says(), line)
	})
}

// r5Released 是放开过的信箱，一次一个目录。
func r5Released(l *lab) []string {
	all, err := filepath.Glob(l.tree + "/.fw/released-*")
	l.ok(err)
	return all
}

// r5Lost 这一件没停就没有了：目录照 away 的办法弄走，父子自己走。
func (l *lab) r5Lost(away func() error) (client r5Who) {
	l.Helper()
	parent, judge, client := l.r5Old()
	l.poll("目录弄走", func() bool { return away() == nil })
	l.poll("父子自己走了", func() bool { return parent.gone() && judge.gone() })
	return client
}

func (l *lab) r5Remove() error { return os.RemoveAll(l.taskDir()) }

// 登记的那一件没有了，新来的不接：说清登记给谁、在哪儿、怎么办。放开以后走得下去，旧的一样不少。停掉以后不再叫人按继续。
func TestMailboxOfRemovedTaskNeedsAPerson(t *testing.T) {
	empty := func(keep string) func(l *lab) error {
		return func(l *lab) error {
			all, err := os.ReadDir(l.taskDir())
			for _, e := range all {
				if e.Name() != keep {
					err = errors.Join(err, os.RemoveAll(l.taskDir()+"/"+e.Name()))
				}
			}
			return err
		}
	}
	for what, c := range map[string]struct {
		away  func(l *lab) error
		stays bool // 旧客户端还开着
	}{
		"目录删了":        {(*lab).r5Remove, false},
		"目录删了，旧客户端开着": {(*lab).r5Remove, true},
		"目录清空了":       {empty(""), false},
		"目录里只剩现状":     {empty("state.json"), false},
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
				l.open()
				l.untilLog("一在干", 1, holding("一干着"))
				client := l.r5Lost(func() error { return c.away(l) })
				if !c.stays {
					l.kill(client.Pid, client.Born)
				}
				_, id, place := l.r5Owner()
				box := l.r5Box()
				l.r5Open("T2")
				want := []string{id, place}
				if c.stays {
					want = append(want, strconv.Itoa(client.Pid)) // 不等人按了放开才说
				}
				l.r5Refused(box, want...)
				if c.stays {
					if code, out := l.ctl("release"); code == 0 || !strings.Contains(out, strconv.Itoa(client.Pid)) {
						l.fail("旧客户端 %d 还开着，放开信箱退出 %d，没说是谁：%s", client.Pid, code, out)
					}
					if l.r5Same("旧客户端还开着，按了放开", box); client.gone() {
						l.fail("没问过就把别人的客户端收了")
					}
					l.kill(client.Pid, client.Born)
				}
				l.r5Free()
				l.untilWait("deliver")
				l.r5Still("第二件走到底", box)
				l.settled()
			})
		})
	}
}

// 没领到信箱的那一件停得掉，不动别人的登记；停了以后不再叫人按继续。
func TestStoppingARefusedTaskLeavesTheMailbox(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "hold": "一干着"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		client := l.r5Lost(l.r5Remove)
		l.kill(client.Pid, client.Born)
		_, id, place := l.r5Owner()
		box := l.r5Box()
		l.r5Open("T2")
		l.r5Refused(box, id, place)
		l.must("stop")
		l.r5Same("停掉没领到信箱的那一件", box)
		l.poll("都退了", l.noRun)
		if s := l.state(); s.NeedsYou || slices.Contains(s.Held, "mailbox") || strings.Contains(s.Line, "继续") {
			l.fail("已经停了，还叫人去办信箱的事：停着 %v，%q", s.Held, s.Line)
		}
	})
}

// X01 登记的那一件整个搬到了现在这个数据目录、还没 find：登记的地方和实际在的地方都要说，照着做走得通。
func TestMailboxSaysWhereTheTaskIsNow(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		first := l.home
		client := l.r5Lost(func() error { return os.Rename(first, first+"-搬了") })
		l.kill(client.Pid, client.Born)
		_, id, place := l.r5Owner()
		box := l.r5Box()
		l.home = first + "-搬了"
		l.r5Open("T2")
		l.r5Refused(box, id, place, l.home+"/tasks/T1")
		l.task = "T1"
		l.must("find")
		l.must("stop")
		l.task = "T2"
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	})
}

// 搬了家，只有 find 能把登记改过来：按继续、裁判自己起来都不改；没 find 就停，收自己的客户端，登记不放，说清楚。
func TestMovedTaskMustBeFoundFirst(t *testing.T) {
	for what, stop := range map[string]bool{"按继续": false, "按停止": true} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
				l.open()
				l.untilLog("一在干", 1, holding("一干着"))
				first := l.home
				client := l.r5Lost(func() error { return os.Rename(first, first+"-搬了") })
				_, id, place := l.r5Owner()
				box := l.r5Box()
				l.home = first + "-搬了"
				if stop {
					_, out := l.ctl("stop")
					l.r5Same("搬了家没 find 就停", box)
					if !client.gone() || !strings.Contains(out, place) {
						l.fail("停一件搬了家的：自己的客户端没了=%v，没说登记还在 %s 名下、没放手：%s", client.gone(), place, out)
					}
					l.r5Open("T2")
					l.r5Refused(box, id, place)
					l.r5Free()
				} else {
					code, out := l.ctl("resume")
					if l.r5Same("搬了家没 find 就按继续", box); code == 0 || !strings.Contains(out, "find") {
						l.fail("搬了家没 find 就按继续，退出 %d，没叫人先 find：%s", code, out)
					}
					if !client.gone() {
						l.kill(client.Pid, client.Born)
					}
					l.must("find")
					l.must("resume")
					if _, now, where := l.r5Owner(); now != id || where != l.taskDir() {
						l.fail("find 以后登记写的是 %s %s，该是 %s %s", now, where, id, l.taskDir())
					}
				}
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}

// 盘没挂上的那一件，信箱被人放开、给了第二件；它回来就是一件来问信箱的事，没有特例：拒绝、说清在谁手里，放不开，抢不走。
// 第二件停了，或者没有了、人又放开一次，它就走得下去。
func TestFormerOwnerIsLikeAnyoneElse(t *testing.T) {
	for what, removed := range map[string]bool{"第二件停了": false, "第二件的目录没有了": true} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "times": 1, "code": "乙", "hold": "二干着"}, rule{"when": "start 1", "code": "丙"})
				l.open()
				l.untilLog("一在干", 1, holding("一干着"))
				first := l.home
				client := l.r5Lost(func() error { return os.Rename(first, first+"-没挂上") })
				l.kill(client.Pid, client.Born)
				_, id, place := l.r5Owner()
				l.home = first + "-另一个"
				l.ok(os.Mkdir(l.home, 0o700))
				firsts := l.r5Box()
				l.r5Open("T2")
				l.r5Refused(firsts, id, place)
				l.r5Free()
				l.untilLog("二在干", 1, holding("二干着"))
				_, id, place = l.r5Owner()
				if place != l.taskDir() {
					l.fail("没摆成：信箱该归第二件 %s，写的是 %s", l.taskDir(), place)
				}
				other := l.home
				if removed {
					client = l.r5Lost(l.r5Remove)
					l.kill(client.Pid, client.Born)
				}
				box := l.r5Box()

				l.ok(os.Rename(first+"-没挂上", first))
				l.home, l.task = first, "T1"
				l.ctl("find")
				l.r5Refused(box, id, place)
				if removed {
					l.r5Free()
				} else {
					if code, out := l.ctl("release"); code == 0 || !strings.Contains(out, place) {
						l.fail("第二件还在 %s 干着，信箱却放得开（退出 %d：%s）", place, code, out)
					}
					l.r5Same("第二件还在，按了放开", box)
					l.home, l.task = other, "T2"
					l.must("stop")
					l.home, l.task = first, "T1"
					l.must("resume")
				}
				l.untilWait("deliver")
				l.r5Still("第一件走到底", firsts)
				l.settled()
			})
		})
	}
}

// 登记读不出、缺一半：没有凭据说它是谁的，停下说是哪个文件。出路也是放开。
func TestUnreadableRegistration(t *testing.T) {
	for what, text := range map[string]string{"写了一半": `"17979`, "空的": "", "没写目录": `"1797966512729609000-82830179f255fe7c"`, "目录不是全的": `"1797966512729609000-82830179f255fe7c tasks/T1"`} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "乙"})
				file := l.mail() + "mailbox.json"
				l.ok(os.MkdirAll(l.mail()+"inbox", 0o700))
				l.write(l.mail()+"inbox/1.md", "不知道谁的信")
				l.write(file, text)
				box := l.r5Box()
				l.r5Open("T1")
				l.r5Refused(box, file)
				l.r5Free()
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}

// 干到一半，登记变成了别人的：下一次要收回执、写信之前就看得出，马上停下，不收也不写；改回来、按继续，那份回执照样收下。
func TestRegistrationChangedWhileWorking(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "一干着"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		mine, id := read(l.mail()+"mailbox.json"), "1797966512729609000-82830179f255fe7c"
		l.write(l.dir+"/别人的登记", `"`+id+` `+l.dir+`/没有的/tasks/T9"`) // 裁判正看着：整份换上去，别让它读到写了一半的
		l.ok(os.Rename(l.dir+"/别人的登记", l.mail()+"mailbox.json"))
		l.release("一干着")
		l.poll("回执落了盘", func() bool { return read(l.mail()+"done/1.json") != "" })
		box, since := l.r5Box(), time.Now()
		l.until("停在信箱上", func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, "mailbox") })
		if took := time.Since(since); took > 4*time.Second {
			l.fail("登记换了人，过了 %v 才停下来", took)
		}
		l.r5Refused(box, id, l.dir+"/没有的/tasks/T9")
		if n := l.count(func(e entry) bool { return e.Ev == "job" }); n != 0 {
			l.fail("登记已经是别人的，还收了里面的回执，查了 %d 次", n)
		}
		l.write(l.mail()+"mailbox.json", mine)
		l.must("resume")
		l.merge(expect{})
	})
}

// 两件都等着同一个信箱，放开以后一起按继续：正好一件领到，另一件说清在谁手里。
func TestTwoWaitForOneMailbox(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		client := l.r5Lost(l.r5Remove)
		l.kill(client.Pid, client.Born)
		_, id, place := l.r5Owner()
		box := l.r5Box()
		for _, name := range []string{"T2", "T3"} {
			l.r5Open(name)
			l.r5Refused(box, id, place)
		}
		l.must("release")
		done := make(chan struct{})
		for _, name := range []string{"T2", "T3"} {
			go func() {
				c := exec.Command(l.fw, "ctl", "resume", name)
				c.Env, c.Dir = l.env(), l.dir
				c.Run()
				done <- struct{}{}
			}()
		}
		<-done
		<-done
		_, _, place = l.r5Owner()
		winner := filepath.Base(place)
		loser := map[string]string{"T2": "T3", "T3": "T2"}[winner]
		l.task = winner
		l.untilWait("deliver")
		_, id, place = l.r5Owner()
		l.task = loser
		l.r5Refused(l.r5Box(), id, place)
		l.must("stop")
		l.task = winner
		l.settled()
	})
}

// 放开两回：每一回的信、回执、问题、申诉都还在，后一回盖不掉前一回（W02）。
func TestEveryReleaseKeepsEverything(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "code": "甲", "hold": "一干着"}, rule{"when": "start 1", "times": 1, "code": "乙", "hold": "二干着"}, rule{"when": "start 1", "code": "丙"})
		lose := func(who string) map[string]string {
			client := l.r5Lost(l.r5Remove)
			l.kill(client.Pid, client.Born)
			l.ok(os.MkdirAll(l.mail()+"done", 0o700))
			l.write(l.mail()+"done/9.json", who+"留下的回执")
			l.write(l.mail()+"question.json", who+"留下的问题")
			l.write(l.mail()+"dispute.json", who+"留下的申诉")
			return l.r5Box()
		}
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		one := lose("一")
		l.r5Open("T2")
		l.r5Refused(one)
		l.r5Free()
		l.untilLog("二在干", 1, holding("二干着"))
		two := lose("二")
		l.r5Open("T3")
		l.r5Refused(two)
		l.r5Free()
		l.untilWait("deliver")
		l.r5Still("放开两回以后", one)
		l.r5Still("放开两回以后", two)
		l.settled()
	})
}

// 好好停掉的，信箱自己就放开了：下一件直接开得了，上一件的信不算它的，也没删。
func TestStoppedTaskFreesItsMailbox(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		letter := map[string]string{"1.md": read(l.mail() + "inbox/1.md")}
		l.must("stop")
		if _, err := os.Lstat(l.mail() + "mailbox.json"); !os.IsNotExist(err) {
			l.fail("停掉了，登记还在（%v）", err)
		}
		l.task = "T2"
		l.open()
		l.untilWait("deliver")
		l.r5Still("第二件走到底", letter)
		l.settled()
	})
}

// 停止的本分是停：信箱放不开，照样停掉、收干净，说清没放开、是哪一处；登记和信原样留着。
func TestStopDoesNotDependOnRelease(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "hold": "一干着"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		_, _, client := l.r5Old()
		box, dir := l.r5Box(), l.tree+"/.fw"
		l.write(dir+"/plan.lock", "") // 收座位要这把锁。先建好，拦住的就只有改名和删除
		l.Cleanup(func() { unix.Chflags(dir, 0) })
		l.ok(unix.Chflags(dir, unix.UF_IMMUTABLE))
		code, out := l.ctl("stop")
		if code != 0 || !client.gone() {
			l.fail("信箱放不开，停止也跟着失败了：退出 %d，客户端没了=%v：%s", code, client.gone(), out)
		}
		l.poll("都退了", l.noRun)
		if !strings.Contains(out, dir) {
			l.fail("停是停了，没说信箱没放开、是哪一处：%s", out)
		}
		l.r5Same("停了、没放开", box)
		l.ok(unix.Chflags(dir, 0))
	})
}

// 没有登记，却留着信和回执：放手断在半路，或者有人手动动过。说不清是谁的，不当成空信箱接着用，也不动它们。
func TestLettersWithoutRegistration(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		client := l.r5Lost(l.r5Remove)
		l.kill(client.Pid, client.Born)
		l.ok(os.Remove(l.mail() + "mailbox.json"))
		box := l.r5Box()
		l.r5Open("T2")
		l.r5Refused(box, l.tree+"/.fw")
		l.r5Free()
		l.untilWait("deliver")
		l.r5Still("第二件走到底", box)
		l.settled()
	})
}

// 放不开：说清是哪一处、为什么，信箱原样不动；毛病去掉再放一次就成。
func TestReleaseThatFailsIsSaid(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		client := l.r5Lost(l.r5Remove)
		l.kill(client.Pid, client.Born)
		box := l.r5Box()
		l.r5Open("T2")
		l.r5Refused(box)
		dir := l.tree + "/.fw"
		l.Cleanup(func() { unix.Chflags(dir, 0) })
		l.ok(unix.Chflags(dir, unix.UF_IMMUTABLE)) // 有这个记号的目录，它自己和里面的东西都改不了名
		if code, out := l.ctl("release"); code == 0 || !strings.Contains(out, dir) {
			l.fail("%s 改不了名，退出 %d，没说是它：%s", dir, code, out)
		}
		l.r5Same("没放开", box)
		l.ok(unix.Chflags(dir, 0))
		l.r5Free()
		l.untilWait("deliver")
		l.settled()
	})
}

// 已经合并、还没停的那一件：信箱还是它的，它自己不用再领、不停在信箱上；别人来要，说清它已合并、停掉它就行。
func TestMergedTaskHoldsItsMailboxUntilStopped(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "code": "甲"}, rule{"when": "start 1", "code": "乙"})
		l.open()
		page := l.untilWait("deliver")
		l.must("merge", strconv.Itoa(page))
		l.until("合并了", func(s status) bool { return s.Gate.Done })
		_, id, place := l.r5Owner()
		box := l.r5Box()
		l.r5Open("T2")
		if all := l.r5Refused(box, id, place); !strings.Contains(all, "合并") {
			l.fail("没说那一件已经合并、停掉它就行：%s", l.state().Line)
		}
		l.task = "T1"
		l.killJudge()
		if s := l.state(); slices.Contains(s.Held, "mailbox") {
			l.fail("已经合并的，还停在信箱上：%q", s.Line)
		}
		l.must("stop")
		l.task = "T2"
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	})
}

// X03 一件事不能中途换工作树。规格里的 tree 被改了：停下说清两棵是哪两棵，不许裁判用一棵、座位用另一棵。改回来就走得下去。
func TestWorkTreeIsFixed(t *testing.T) {
	for what, change := range map[string]func(l *lab, edit func()){
		"换了裁判": func(l *lab, edit func()) { edit(); l.s3KillJudge() },
		"裁判没换，重开一次客户端": func(l *lab, edit func()) {
			edit()
			c := l.client("dev")
			l.kill(c.Pid, c.Born)
			l.ctl("reopen", "dev")
		},
	} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "times": 1, "code": "乙", "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
				l.open()
				l.untilLog("一在干", 1, holding("一干着"))
				other, path := l.tree+"-另一棵", l.taskDir()+"/spec.json"
				if out, err := exec.Command("cp", "-Rp", l.tree, other).CombinedOutput(); err != nil {
					l.fail("拷不出来：%v\n%s", err, out)
				}
				l.ok(os.RemoveAll(other + "/.fw"))
				spec := read(path)
				edited := strings.Replace(spec, strconv.Quote(l.tree), strconv.Quote(other), 1)
				if edited == spec {
					l.fail("没摆成：规格里找不到 %s", l.tree)
				}
				put := func(text string) { // 整份换上去：就地写，会被读到写了一半的
					l.write(l.dir+"/换上去的规格", text)
					l.ok(os.Rename(l.dir+"/换上去的规格", path))
				}
				change(l, func() { put(edited) })
				l.poll("停下来，两棵树都说到", func() bool {
					if _, err := os.Lstat(other + "/.fw"); err == nil {
						l.fail("有人已经用上另一棵了：%s/.fw", other)
					}
					_, all := l.ctl("state")
					return l.state().NeedsYou && strings.Contains(all, other) && strings.Contains(strings.ReplaceAll(all, other, ""), l.tree)
				})
				put(spec)
				l.release("一干着")
				l.ctl("find")
				l.must("resume")
				l.untilWait("deliver")
				if _, err := os.Lstat(other + "/.fw"); !os.IsNotExist(err) {
					l.fail("有人用过另一棵：%s/.fw（%v）", other, err)
				}
				l.settled()
			})
		})
	}
}

// W01 整个 FW_HOME 拷了一份放在别处：任务名、编号都一样，可是原件还在原处。对复制品按什么都不许碰原件的客户端和信箱。
func TestWholeCopyOfHomeIsNotTheTask(t *testing.T) {
	for what, running := range map[string]bool{"原件换过父进程，照常在跑": true, "原件的飞轮没在跑": false} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
				l.open()
				l.untilLog("在干", 1, holding("干着"))
				_, _, client := l.r5Old()
				first := l.home
				l.r5CopyLive(first, first+"-备份")
				l.killBoth()
				if running {
					l.must("find")
				}
				box := l.r5Box()
				l.home = first + "-备份"
				for _, op := range []string{"stop", "find", "resume", "release"} {
					code, out := l.ctl(op)
					if l.r5Same("对备份按 "+op, box); client.gone() {
						l.fail("对备份按 %s（退出 %d：%s），收了原件的客户端", op, code, out)
					}
					if code == 0 || !strings.Contains(out, "复制品") || !strings.Contains(out, first+"/tasks/T1") {
						l.fail("对备份按 %s，退出 %d，没说清它是复制品、原件在 %s：%s", op, code, first+"/tasks/T1", out)
					}
				}
				// 备份自己的编号文件没了，停止改凭另一份办：照样先认出是复制品，再谈停
				l.ok(os.Remove(l.taskDir() + "/mailbox.json"))
				if code, out := l.ctl("stop"); code == 0 || !strings.Contains(out, "复制品") || client.gone() {
					l.fail("备份缺了编号文件，按 stop 退出 %d，原件的客户端没了=%v：%s", code, client.gone(), out)
				}
				l.r5Same("备份缺了编号文件，按 stop", box)
				if code, out := l.ctl("state"); code != 0 {
					l.fail("备份的现状该看得到：%d %s", code, out)
				}
				l.home = first
				if !running {
					l.must("find")
				}
				l.release("干着")
				l.merge(expect{})
			})
		})
	}
}

// W03 同一个 FW_HOME 换一种写法（经过链接，或者写真路径），不是搬家，正在干活的客户端不用关。
func TestSameHomeWrittenAnotherWay(t *testing.T) {
	for what, linkFirst := range map[string]bool{"先走链接再走真路径": true, "先走真路径再走链接": false} {
		t.Run(what, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "code": "乙", "hold": "干着"})
				then, now := l.home+"-链接", l.home
				l.ok(os.Symlink(now, then))
				if !linkFirst {
					then, now = now, then
				}
				l.home = then
				l.open()
				l.untilLog("在干", 1, holding("干着"))
				_, _, client := l.r5Old()
				l.killBoth()
				l.home = now
				l.must("find")
				l.must("resume")
				if s := l.state(); s.NeedsYou || client.gone() {
					l.fail("只是换了一种写法，停下来说 %q，客户端没了=%v", s.Line, client.gone())
				}
				l.release("干着")
				l.untilWait("deliver")
				if opened := l.count(ev("open")); opened != 1 {
					l.fail("客户端开了 %d 次，它一直好好的", opened)
				}
				l.settled()
			})
		})
	}
}

// 数据目录所在的盘办不了“不覆盖的改名”：说一句看得懂的话，不开，也不退回会覆盖的改法。
func TestOpenOnDiskWithoutExclusiveRename(t *testing.T) {
	const call = "unix.RenamexNp("
	var file string
	for _, dir := range []string{"cmd/fw", "internal/task"} {
		all, _ := filepath.Glob("../../" + dir + "/*.go")
		for _, path := range all {
			if !strings.HasSuffix(path, "_test.go") && strings.Contains(read(path), call) {
				if file != "" {
					t.Fatalf("%s 有两处：%s、%s，这条测试要跟着改", call, file, path)
				}
				file = dir + "/" + filepath.Base(path)
			}
		}
	}
	if file == "" {
		t.Fatalf("找不到 %s：开任务换成了会覆盖的改名？", call)
	}
	fw := w4Fw(t, "盘不支持不覆盖的改名", file, call, "func(string, string, uint32) error { return unix.ENOTSUP }(")
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		normal := l.fw
		l.fw = fw
		l.writeSpec(l.dir + "/spec.json")
		code, out := l.ctl("open", l.dir+"/spec.json")
		if code == 0 || !strings.Contains(out, l.home) || !strings.Contains(out, "盘") || !strings.Contains(out, "不支持") {
			l.fail("盘不支持，退出 %d，没说清是哪个目录所在的盘、怎么办：%s", code, out)
		}
		if _, err := os.Lstat(l.taskDir()); !os.IsNotExist(err) {
			l.fail("没开成，%s 却在了（%v）", l.taskDir(), err)
		}
		if left := l.procs(); len(left) > 0 {
			l.fail("没开成，却留下进程：%v", left)
		}
		if left, _ := filepath.Glob(l.home + "/.opening-*"); len(left) > 0 {
			l.fail("没开成，开到一半的目录留着没收：%v", left)
		}
		l.fw = normal
		l.book("turn", rule{"when": "start 1", "code": "乙"})
		l.open()
		l.untilWait("deliver")
		l.settled()
	})
}

// 登记的那一件还在，编号文件只剩一份：还是它的，放不开；说清缺哪一份。它照样停得掉，停了信箱就空出来。
func TestOwnerWithOneIdentityFileIsStillThere(t *testing.T) {
	for _, file := range []string{"mailbox.json", "host.json"} {
		t.Run(file, func(t *testing.T) {
			r4Doors(t, "none", func(t *testing.T, l *lab) {
				l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
				l.open()
				l.untilLog("一在干", 1, holding("一干着"))
				_, _, client := l.r5Old()
				lost := l.taskDir() + "/" + file
				l.killBoth()
				l.ok(os.Remove(lost))
				_, id, place := l.r5Owner()
				box := l.r5Box()
				l.r5Open("T2")
				if said := l.r5Refused(box, id, place, file, "它在用"); strings.Contains(said, "ctl stop T1") { // 那一件正在干活，不许叫人停它
					l.fail("叫人去停正在干活的第一件：%s", said)
				}
				if code, out := l.ctl("release"); code == 0 || !strings.Contains(out, place) {
					l.fail("第一件还在，信箱却放得开（退出 %d：%s）", code, out)
				}
				if l.r5Same("第一件还在，按了放开", box); client.gone() {
					l.fail("把第一件的客户端收了")
				}
				l.task = "T1"
				if file == "mailbox.json" {
					if code, out := l.ctl("find"); code == 0 || !strings.Contains(out, lost) {
						l.fail("自己的编号文件没了，按 find 退出 %d，没说是哪个文件：%s", code, out)
					}
				}
				l.must("stop")
				if !client.gone() {
					l.fail("停掉了，客户端还在")
				}
				l.task = "T2"
				l.must("resume")
				l.untilWait("deliver")
				l.settled()
			})
		})
	}
}

// 原任务没了，它的客户端登记也读不出：不知道客户端退了没有，不放。说清是哪个文件；人核实以后把它挪到信箱外面，再放得开。
func TestUnreadableClientIsNotReleased(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		client := l.r5Lost(l.r5Remove)
		file := l.mail() + "dev.json"
		l.write(file, `{"pid": 1`)
		_, id, place := l.r5Owner()
		box := l.r5Box()
		l.r5Open("T2")
		l.r5Refused(box, id, place)
		if code, out := l.ctl("release"); code == 0 || !strings.Contains(out, file) || !strings.Contains(out, "挪") {
			l.fail("客户端登记读不出，放开信箱退出 %d，没说清是哪个文件、怎么办：%s", code, out)
		}
		if l.r5Same("客户端登记读不出，按了放开", box); client.gone() {
			l.fail("没问过就把别人的客户端收了")
		}
		l.kill(client.Pid, client.Born)
		l.ok(os.Rename(file, l.dir+"/坏了的客户端登记.json"))
		l.r5Free()
		l.untilWait("deliver")
		l.settled()
	})
}

// 登记写的那个任务目录换成了链接：说的是“链接，不支持”，不是笼统一句核对不了。
func TestOwnerBehindALinkIsSaid(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		_, _, client := l.r5Old()
		_, id, place := l.r5Owner()
		l.killBoth()
		away := l.dir + "/挪走的T1"
		l.ok(os.Rename(place, away))
		l.ok(os.Symlink(away, place))
		box := l.r5Box()
		l.r5Open("T2")
		l.r5Refused(box, id, place, "链接", "不支持")
		l.ok(os.Remove(place)) // 摘掉的只是链接
		l.ok(os.Rename(away, place))
		l.task = "T1"
		if client.gone() {
			l.fail("把第一件的客户端收了")
		}
		l.must("stop")
		l.task = "T2"
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	})
}

// 已经合并的那一件，信箱早归了别人：它不去领、不停在信箱上，停得掉，也不碰别人的。
func TestMergedTaskDoesNotNeedAMailbox(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "code": "甲"}, rule{"when": "start 1", "code": "乙", "hold": "二干着"})
		l.open()
		page := l.untilWait("deliver")
		l.must("merge", strconv.Itoa(page))
		l.until("合并了", func(s status) bool { return s.Gate.Done })
		first := l.taskDir()
		client := l.r5Lost(func() error { return os.Rename(first, l.dir+"/挪走的T1") })
		l.kill(client.Pid, client.Born)
		l.r5Open("T2")
		l.r5Refused(l.r5Box())
		l.r5Free()
		l.untilLog("二在干", 1, holding("二干着"))
		box := l.r5Box()
		l.ok(os.Rename(l.dir+"/挪走的T1", first))
		l.task = "T1"
		l.must("find")
		if s := l.state(); !s.Gate.Done || slices.Contains(s.Held, "mailbox") {
			l.fail("已经合并的，找回来停在 %v：%q", s.Held, s.Line)
		}
		l.must("stop")
		l.r5Same("停掉已经合并的那一件", box)
		l.task = "T2"
		l.release("二干着")
		l.untilWait("deliver")
		l.settled()
	})
}

// 认领要写盘。写不进去：停在信箱上，说清是哪一处、为什么；裁判不崩。毛病去掉，按继续就走。
func TestClaimThatCannotBeWritten(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "code": "乙"})
		dir := l.tree + "/.fw"
		l.ok(os.MkdirAll(dir, 0o700))
		for _, lock := range []string{"mailbox.lock", "dev.lock", "plan.lock"} {
			l.write(dir+"/"+lock, "") // 先建好，拦住的就只有登记
		}
		l.write(dir+"/.gitignore", "*\n")
		l.Cleanup(func() { unix.Chflags(dir, 0) })
		l.ok(unix.Chflags(dir, unix.UF_IMMUTABLE))
		l.r5Open("T1")
		l.until("停在信箱上", func(s status) bool { return s.NeedsYou && slices.Contains(s.Held, "mailbox") })
		_, judge := l.runs()
		since := born(judge)
		if _, all := l.ctl("state"); !strings.Contains(all, dir) || !strings.Contains(all, "not permitted") {
			l.fail("没说清哪一处写不进去、为什么：%s", l.state().Line)
		}
		if code, out := l.ctl("resume"); code != 4 {
			l.fail("还写不进去，按继续退出 %d，该是 4：%s", code, out)
		}
		if _, now := l.runs(); now != judge || born(now) != since {
			l.fail("裁判崩过：原来 %d，现在 %d", judge, now)
		}
		l.ok(unix.Chflags(dir, 0))
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	})
}

// 干到一半登记坏了，这时停：照样停得掉、收干净，说清信箱没放开、是哪个文件；坏的那份原样留着，下一件要人放开才接得了。
func TestStopWithBrokenRegistration(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "times": 1, "hold": "一干着"}, rule{"when": "start 1", "code": "乙"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		_, _, client := l.r5Old()
		file := l.mail() + "mailbox.json"
		l.write(file, `"17979`)
		box := l.r5Box()
		if code, out := l.ctl("stop"); code != 0 || !client.gone() || !strings.Contains(out, file) {
			l.fail("登记坏了，停止退出 %d，客户端没了=%v，没说信箱没放开、是哪个文件：%s", code, client.gone(), out)
		}
		l.poll("都退了", l.noRun)
		l.r5Same("登记坏了，停掉", box)
		l.r5Open("T2")
		l.r5Refused(box, file)
		l.r5Free()
		l.untilWait("deliver")
		l.settled()
	})
}

// 从没领到信箱的那一件，里面别人的客户端登记读不出：不关它的事，停得掉，也不动那一份。
func TestStoppingIgnoresWhatOthersLeft(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "hold": "一干着"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		client := l.r5Lost(l.r5Remove)
		l.write(l.mail()+"dev.json", `{"pid": 1`)
		box := l.r5Box()
		l.r5Open("T2")
		l.r5Refused(box)
		l.must("stop")
		l.poll("都退了", l.noRun)
		if l.r5Same("停掉没领到信箱的那一件", box); client.gone() {
			l.fail("把别人的客户端收了")
		}
		l.kill(client.Pid, client.Born)
	})
}

// 信箱锁一直被别人占着，这时停：任务停得掉、收干净，退出 0，说清信箱没放开、在等哪把锁、之后怎么放。
// 退出 5 是“还没得到决定”，停止已经有决定了。
func TestStopWhileMailboxLockIsHeld(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.book("turn", rule{"when": "start 1", "hold": "一干着"})
		l.open()
		l.untilLog("一在干", 1, holding("一干着"))
		_, _, client := l.r5Old()
		file := l.tree + "/.fw/mailbox.lock"
		lock, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
		l.ok(err)
		defer lock.Close()
		l.poll("占住信箱锁", func() bool { return unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil })
		box := l.r5Box()
		code, out := l.ctl("stop")
		if code != 0 || !client.gone() || !strings.Contains(out, file) || !strings.Contains(out, "fw ctl release T1") {
			l.fail("信箱锁被占着，停止退出 %d，客户端没了=%v：%s", code, client.gone(), out)
		}
		l.poll("都退了", l.noRun)
		l.r5Same("信箱锁被占着，停掉", box)
		if code, out := l.ctl("release"); code != 5 || !strings.Contains(out, file) {
			l.fail("锁还占着，放开退出 %d，该是 5、点名是哪把锁：%s", code, out)
		}
		lock.Close()
		l.must("release")
		if _, err := os.Stat(l.mail() + "mailbox.json"); !os.IsNotExist(err) {
			l.fail("放开以后登记还在：%v", err)
		}
	})
}
