package e2e

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 第二轮返工：给整组进程发强杀的那一刻，组里要是有人正在起子进程，新生的那个收不到（macOS 就是这样）。
// 真的测试程序一直在起子进程。所以趁检查、客户端正忙着起子进程的时候结束它们，各种结束的办法各来几百次，
// 每次都在外面按组看一眼：组里要没人。一次都不许漏。

// busyTimes 是每种办法来几次。FW_BUSY 可以改。
func busyTimes() int {
	if n, err := strconv.Atoi(os.Getenv("FW_BUSY")); err == nil && n > 0 {
		return n
	}
	return 300
}

// tally 把几块场地的次数合起来算，全跑完再说漏了几次，不在第一次就停。
type tally struct {
	sync.Mutex
	times, leaks int
	examples     []string
}

// empty 等原来那一组空掉；三秒还有人，记成漏了一次，收掉，接着来。
// 给了 trail，漏的时候把它说的也记下来（比如那件检查的登记、组长和 worker 自己的输出），好查是谁没收。
func (c *tally) empty(g entry, trail ...func() string) {
	var left []int
	start := time.Now()
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if left = remains(g); len(left) == 0 || time.Now().After(end) {
			break
		}
	}
	// 核对和收场分开：先记下这一次漏没漏，再收。收的时候还杀到了人，就是刚才那一眼漏看了的，也算漏
	late, seen := 0, time.Now()
	var who []string
	if len(left) == 0 {
		// 空了就记下来，以后不再按号去找。杀到的那个是谁，杀之前记全
		late = clearNoting(g, func(pid int) {
			who = append(who, fmt.Sprintf("%s；测试自己按组核对成空是在结束以后 %v，杀它是在那之后 %v", whoIs(pid, g), seen.Sub(start), time.Since(seen)))
		})
	}
	c.Lock()
	defer c.Unlock()
	c.times++
	if len(left) > 0 || late > 0 {
		if c.leaks++; len(c.examples) < 3 {
			c.examples = append(c.examples, fmt.Sprintf("%s 那一组 %d 里还有 %v（看过以后又冒出来 %d 个：%s）", g.Ev+g.Kind, g.Pgid, left, late, strings.Join(who, "；")))
			for _, f := range trail {
				c.examples = append(c.examples, f())
			}
		}
	}
	if len(left) > 0 {
		clearGroup(g)
	}
}

func (c *tally) report(t *testing.T, want int) {
	t.Helper()
	c.Lock()
	defer c.Unlock()
	t.Logf("结束了 %d 次正忙着起子进程的，%d 次漏了", c.times, c.leaks)
	if c.leaks > 0 {
		t.Errorf("%d 次里有 %d 次，结束以后组里还有活着的：%s", c.times, c.leaks, strings.Join(c.examples, "；"))
	}
	if c.times < want && !t.Failed() {
		t.Errorf("只来了 %d 次，该来 %d 次", c.times, want)
	}
}

// busyGroup 等第 n 个（从 1 数）忙起来的检查或者客户端，返回它那一组。
func (l *lab) busyGroup(kind string, n int) (g entry) {
	l.Helper()
	l.poll(fmt.Sprintf("第 %d 个%s忙起来", n, kind), func() bool {
		log, seen := l.log(), 0
		for _, e := range log {
			if e.Ev != "busy" {
				continue
			}
			for _, o := range log { // 忙的可能是它自己，也可能是它起的后台程序，按组对
				if o.Ev == kind && o.Pgid == e.Pgid && o.Leader == e.Leader {
					if seen++; seen == n {
						g = o
						return true
					}
					break
				}
			}
		}
		return false
	})
	time.Sleep(time.Duration(rand.Intn(20000)) * time.Microsecond) // 不要老赶在同一个时候
	return g
}

func (l *lab) must(args ...string) {
	l.Helper()
	if code, out := l.ctl(args...); code != 0 {
		l.fail("fw ctl %v 退出 %d：%s", args, code, out)
	}
}

// spread 把次数分到几块场地上，一起跑。
func spread(t *testing.T, where string, f func(l *lab, n int, c *tally)) {
	t.Helper()
	const yards = 6
	c, each := new(tally), (busyTimes()+yards-1)/yards
	t.Run("场地", func(t *testing.T) {
		for i := range yards {
			door := []string{"claude", "codex"}[i%2]
			t.Run(fmt.Sprintf("%d-%s", i, door), func(t *testing.T) {
				t.Parallel()
				f(newLab(t, door, where), each, c)
			})
		}
	})
	c.report(t, busyTimes())
}

// 检查正忙着起子进程，用五种办法结束它；第六种“停止”在下一个测试。怎么收的和 Rex 无关，不开 Rex 跑，快一些。
func TestBusyCheck(t *testing.T) {
	book := func(l *lab) { l.book("check", rule{"when": "", "busy": "self", "hold": "一直不放"}) }
	t.Run("正常跑完", func(t *testing.T) { // 留下一个还在不停起子进程的后台程序
		spread(t, "none", func(l *lab, n int, c *tally) {
			l.book("check", rule{"when": "", "busy": "child"})
			l.open()
			for i := range n {
				g := l.busyGroup("job", i+1)
				l.poll("查完、摆出交付页", func() bool { s, ok := l.tryState(); return ok && s.wait() == "deliver" })
				c.empty(g)
				l.write(l.tree+"/code.txt", fmt.Sprintf("你改的第 %d 回", i+1))
			}
			l.settled()
		})
	})
	t.Run("暂停", func(t *testing.T) {
		spread(t, "none", func(l *lab, n int, c *tally) {
			book(l)
			l.open()
			for i := range n {
				g := l.busyGroup("job", i+1)
				l.must("pause")
				c.empty(g)
				l.must("resume")
			}
			l.settled()
		})
	})
	t.Run("改代码", func(t *testing.T) {
		spread(t, "none", func(l *lab, n int, c *tally) {
			book(l)
			l.open()
			g := l.busyGroup("job", 1)
			for i := range n {
				l.write(l.tree+"/code.txt", fmt.Sprintf("你改的第 %d 回", i+1))
				next := l.busyGroup("job", i+2) // 新的起来了，旧的就早该收干净了
				c.empty(g)
				g = next
			}
			l.settled()
		})
	})
	t.Run("额度用完", func(t *testing.T) {
		spread(t, "none", func(l *lab, n int, c *tally) {
			book(l)
			l.open()
			for i := range n {
				g := l.busyGroup("job", i+1)
				l.must("quota", "out")
				c.empty(g)
				l.must("quota", "back")
			}
			l.settled()
		})
	})
	t.Run("杀裁判", func(t *testing.T) {
		spread(t, "none", func(l *lab, n int, c *tally) {
			book(l)
			l.open()
			for i := range n {
				g := l.busyGroup("job", i+1)
				parent, judge := l.runs()
				pb := born(parent)
				if parent == 0 || judge == 0 {
					l.fail("父子没有都在：%d %d", parent, judge)
				}
				l.kill(judge, born(judge))
				c.empty(g) // 父的还在：它该来收
				// 裁判老死，父的会越等越久才重开。连父的一起换掉，每次都从头来
				l.kill(parent, pb)
				l.poll("裁判也没了", l.noRun)
				l.must("find")
			}
			l.settled()
		})
	})
}

// 裁判父子都没了，也没人去叫：Rex 被强杀时就是这样。检查不能没人管地一直跑下去、占着端口。
func TestBusyBothKilled(t *testing.T) {
	spread(t, "none", func(l *lab, n int, c *tally) {
		l.book("check", rule{"when": "", "busy": "self", "hold": "一直不放"})
		l.open()
		for i := range n {
			g := l.busyGroup("job", i+1)
			l.killBoth()
			c.empty(g, func() string { return l.jobTrail(g) })
			l.must("find")
		}
		l.settled()
	})
}

// 停掉整件事：检查和客户端都正忙着起子进程。每次是新的一件事。
// 不开 Rex 跑：停掉的格子都留着给你看，几百件事会把系统的终端用光，还会挤到你正在用的。
func TestBusyStop(t *testing.T) {
	// 除了真实的并发创建，再让一个确实活着的检查组错过前三次信号。
	// 只发一次就返回的改坏版必须在这里撞到仍在运行的组长。
	t.Run("前三次信号没到", func(t *testing.T) {
		r4Doors(t, "none", func(t *testing.T, l *lab) {
			miss := l.useStubborn()
			l.book("check", rule{"when": "", "busy": "self", "hold": "一直不放"})
			l.open()
			g := l.busyGroup("job", 1)
			miss("late", g)
			l.must("stop")
			if n := len(read(l.home + "/missed")); n < 4 || len(remains(g)) != 0 {
				l.fail("漏掉三次信号后，该重试并核空，实际发了 %d 次，组里还剩 %v", n, remains(g))
			}
		})
	})
	spread(t, "none", func(l *lab, n int, c *tally) {
		l.book("check", rule{"when": "", "busy": "self", "hold": "一直不放"})
		dev := l.spec["dev"].(map[string]any)
		dev["command"] = append(dev["command"].([]string), "--busy")
		for i := range n {
			l.task = fmt.Sprintf("T%d", i+1)
			l.open()
			client, check := l.busyGroup("open", i+1), l.busyGroup("job", i+1)
			l.must("stop")
			c.empty(check)
			c.empty(client)
		}
		l.settled()
	})
}

// 收到“停了”的那一刻，检查和客户端就该都没了，信箱也放手了：同一个工作树马上能开下一件事。
// 先答复、后收拾，接着开的那一件就会撞上还没放手的信箱。
func TestStopAnswersWhenDone(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.book("check", rule{"when": "", "hold": "一直不放"})
		for i := range 5 {
			l.task = fmt.Sprintf("T%d", i+1)
			l.open()
			l.untilLog("查着", i+1, holding("一直不放"))
			l.must("stop")
			if left := l.client("dev"); left.Pid != 0 {
				l.fail("说停了，客户端 %d 还活着", left.Pid)
			}
			if left := groupsLeft(l.log()); len(left) > 0 {
				l.fail("说停了，还剩：%v", left)
			}
		}
		l.settled()
	})
}

// 客户端留着一个不停起子进程的后台程序（MCP、跑着的测试），自己突然没了。
func TestBusyClientKilled(t *testing.T) {
	spread(t, host(), func(l *lab, n int, c *tally) {
		dev := l.spec["dev"].(map[string]any)
		dev["command"] = append(dev["command"].([]string), "--busy")
		l.open()
		for i := range n {
			g := l.busyGroup("open", i+1)
			l.kill(g.Pid, g.Born)
			c.empty(g)
			l.must("resume") // 这里杀得太勤，不让“起不来”的计数拦着
		}
		l.settled()
	})
}

// 健康的客户端被重开几次，中间没有新的一轮（停在交付页等人的那几天就是这样），不算起不来。
// 活过三秒的就算健康。真的一起来就退，由 TestP02ClientDiesAtStart 管。
func TestHealthyClientReopened(t *testing.T) {
	for _, role := range []string{"dev", "plan"} {
		t.Run(role, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				l.spec["plan"] = map[string]any{"door": l.door, "command": []string{built.fake, "client", "--lab", l.dir + "/plan", "--door", l.door}}
				l.oneReturn()
				l.open()
				l.untilWait("deliver")
				current := func() (last entry) {
					for _, e := range l.log() {
						if e.Ev == "open" && e.Role == role && born(e.Pid) == e.Born {
							last = e
						}
					}
					return last
				}
				// 等它开着；等的时候一旦被停下来，当场说清停成了什么
				opened := func(what string) (c entry) {
					l.poll(what, func() bool {
						if s, ok := l.tryState(); ok && len(s.Held) > 0 {
							l.fail("健康的客户端重开了几次，被停成了 %v：%s", s.Held, s.Line)
						}
						c = current()
						return c.Pid != 0
					})
					return c
				}
				for i := range 4 {
					c := opened(fmt.Sprintf("%s 那一格第 %d 次开着", role, i+1))
					// 从客户端接手算，进程出生后还要等锁、重放、起守护。
					l.poll("它好好活过了三秒", func() bool { return time.Since(time.Unix(0, c.T)) > 3500*time.Millisecond })
					l.kill(c.Pid, c.Born)
				}
				opened(role + " 那一格第 4 次重开")
				l.merge(expect{})
			})
		})
	}
}

// 裁判不在的时候，客户端活过了三秒才退：守着它的那个留了凭据，裁判回来要认，前面攒的两次就清掉了。
// 认不得，就会把它当成第三次起不来，停下来叫人。
func TestHealthyWhileJudgeAway(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		l.poll("头一个活过了三秒", func() bool {
			c := l.client("dev")
			return c.T != 0 && time.Since(time.Unix(0, c.T)) > 3500*time.Millisecond
		})
		last := 0
		next := func() (c entry) {
			l.poll("又开着了", func() bool {
				if s, ok := l.tryState(); ok && len(s.Held) > 0 {
					l.fail("被停成了 %v：%s", s.Held, s.Line)
				}
				c = l.client("dev")
				return c.Pid != 0 && c.Pid != last
			})
			last = c.Pid
			return c
		}
		early := func() {
			c := next()
			if l.kill(c.Pid, c.Born); time.Since(time.Unix(0, c.Born)) > 2500*time.Millisecond {
				l.fail("没赶在三秒里杀掉，这次不算")
			}
		}
		c := next()
		l.kill(c.Pid, c.Born) // 活过三秒的，不算
		early()
		early()
		c = next()
		steady := l.s5Events("healthy")
		l.killBoth()
		// 三秒从客户端接手算起，看它自己记下的那一刻，不看进程出生：机器忙时两头差得远。
		// 守护记完就杀；还没记，最多再等 1.2 秒（守护晚 0.7 秒才开始数的，也量过）照杀：一直不记的、把三秒数长了的，都得看得出来。
		l.poll("它活过了三秒", func() bool {
			if !l.noRun() { // 刚开的客户端报到，会把父子又叫起来
				l.crash()
			}
			lived := time.Since(time.Unix(0, c.T))
			return lived > 4200*time.Millisecond || lived > 3*time.Second && strings.Contains(read(l.taskDir()+"/seats/dev-1.json"), `"Healthy":true`)
		})
		if !l.noRun() || l.s5Events("healthy") != steady {
			l.unset("父子又被叫起来了，没赶在它没了以前不在")
		}
		l.kill(c.Pid, c.Born)
		l.must("find")
		early()
		early()
		next()
		l.merge(expect{})
	})
}

// 父子都没了，会话里的钩子去叫醒裁判，替它办事的那个叫醒进程被杀。这不是你关的那一格，下一次有动静还得叫得起来，
// 不该非要你去找回；也不能多留下一格。三个时候各杀一次：旧格已经注销、新格还没开；新格开出来了、
// 还没来得及改登记；登记写好了、还没换上去。
func TestKilledWhileWaking(t *testing.T) {
	for _, when := range []string{"开格之前", "开了还没登记", "登记还没换上去"} {
		t.Run(when, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				if l.host != "rex" {
					t.Skip("只有 Rex 里才有格子，没跑")
				}
				l.oneReturn()
				l.open()
				l.untilWait("deliver")
				l.killBoth()
				switch when {
				case "开格之前":
					l.arm("wake", "rex-split", 1)
				case "开了还没登记":
					l.armAfter("wake", "rex-split", 1)
				case "登记还没换上去":
					l.armAfter("wake", "rex-split", 2)
				}
				l.say(rule{"text": "在吗"})
				l.poll("叫醒的那个被杀了", l.killed)
				l.wasKilled()
				if want := map[string]string{"开格之前": "rex-split", "开了还没登记": "write", "登记还没换上去": "rename"}[when]; l.victim().Name != want {
					l.fail("该杀在 %s，杀在了 %s", want, l.victim().Place)
				}
				l.say(rule{"text": "还在吗"})
				l.poll("裁判又起来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
				l.poll("裁判看到这句话聊完了", func() bool { // 还没聊完就按合并，本来就该退回来
					events := read(l.home + "/tasks/" + l.task + "/events.jsonl")
					i := strings.LastIndex(events, "还在吗") // 停下的钩子来得太晚，裁判等够了就自己结掉，也算聊完
					return i >= 0 && (strings.Contains(events[i:], `"kind":"hook.stop"`) || strings.Contains(events[i:], `"kind":"timeout"`))
				})
				l.onePane()
				l.merge(expect{hookDies: true}) // 合并完就停了，那两格该关掉
				l.noPane()
			})
		})
	}
}

// 检查的组长、干活的那个、守着客户端的那个要是崩了，报错要留得下来，不然“没有报竞态”就不包括它们。
// 替钩子去叫醒的那个也一样，见 TestWakeCrashIsKept。让它们各崩一次，在这件事的数据目录里要找得到那句话。每块场地收掉之前都会扫这个目录。
func TestCrashOutputKept(t *testing.T) {
	for _, inst := range []string{"job:check#1", "worker:check#1", "guard:dev#1"} {
		t.Run(inst, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				l.oneReturn()
				l.write(l.home+"/kill.json", fmt.Sprintf(`{"inst": %q, "n": 1, "do": "panic"}`, inst))
				l.planned = "panic: 故意崩一次 " + inst
				if inst == "guard:dev#1" { // 守着的那个在说“就绪”之前崩了，等它的座位照实报一句，也退掉
					l.knockOn = "panic: 等待 dev 守护进程 "
				}
				l.open()
				l.untilWait("deliver") // 崩一次不耽误事：重来就是
				if !l.killed() {
					l.fail("没有崩到")
				}
				// 要在它自己的那一份里，不是随便哪儿有这句话就算
				own := map[string]string{"job:check#1": "/rounds/*/check-*/out/job.out", "worker:check#1": "/rounds/*/check-*/out/worker.out", "guard:dev#1": "/dev-guard-*.out"}[inst]
				files, _ := filepath.Glob(l.home + "/tasks/" + l.task + own)
				kept, seen := false, []string{}
				for _, path := range files {
					b, err := os.ReadFile(path)
					seen = append(seen, fmt.Sprintf("%s %d 字节 %v", path, len(b), err))
					kept = kept || strings.Contains(string(b), "故意崩一次 "+inst)
				}
				if !kept {
					l.fail("%s 崩了，它自己的那份输出里找不到报错；看过的：%s；别处：%q", inst, strings.Join(seen, "；"), l.find("故意崩一次 "+inst))
				}
				l.settled()
			})
		})
	}
}

// 检查命令自己的输出留在 command.out。真的测试程序一次能打几百兆：最多留 1 MiB，
// 留最后那一段（错误通常在最后），开头写明截过。话多不能把检查卡住，命令留下的后台程序还拿着输出也不能。
func TestCommandOutputKept(t *testing.T) {
	for _, c := range []struct {
		what  string
		bytes int
	}{{"话不多", 4000}, {"八兆", 8 << 20}} {
		t.Run(c.what, func(t *testing.T) {
			doors(t, func(t *testing.T, l *lab) {
				l.book("check", rule{"when": "", "noise": c.bytes, "child": true})
				l.open()
				l.untilWait("deliver")
				outs, _ := filepath.Glob(l.home + "/tasks/" + l.task + "/rounds/*/check-*/out/command.out")
				if len(outs) != 1 {
					l.fail("该有一份检查的输出，有 %d 份", len(outs))
				}
				text := read(outs[0])
				if len(text) > 1<<20 {
					l.fail("没有截住：留了 %d 字节", len(text))
				}
				if !strings.HasSuffix(text, "最后一行\n") {
					l.fail("最后一行没留住，结尾是 %q", text[max(0, len(text)-60):])
				}
				cut := c.bytes > 1<<20
				if strings.HasPrefix(text, "[输出已截断") != cut || strings.HasPrefix(text, "第一行\n") == cut {
					l.fail("截没截过写得不对，开头是 %q", text[:min(60, len(text))])
				}
				l.settled()
			})
		})
	}
}

// 上面那个 1 MiB 只管飞轮自己记的输出，检查命令往盘上写多大的文件都不归它管。
func TestCommandWritesBigFiles(t *testing.T) {
	doors(t, func(t *testing.T, l *lab) {
		l.oneReturn()
		l.book("check", rule{"when": "", "bulk": 5 << 19})
		l.open()
		l.untilLog("文件写全了", 1, func(e entry) bool { return e.Ev == "bulk" && e.Size == 5<<19 })
		l.merge(expect{})
	})
}

// find 在数据目录里找一句话，返回在哪个文件。
func (l *lab) find(text string) (where string) {
	filepath.WalkDir(l.home, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.Contains(read(path), text) {
			where = path
		}
		return nil
	})
	return where
}

// jobTrail 是这块场地里组长是 g 的那件检查留下的：登记，组长和 worker 自己的输出。没收干净时看是谁、走到哪一步停下的。
func (l *lab) jobTrail(g entry) string {
	var b strings.Builder
	paths, _ := filepath.Glob(l.home + "/tasks/" + l.task + "/jobs/*.json")
	for _, path := range paths {
		var r struct {
			Phase, Out     string
			Leader, Worker struct{ PID int }
		}
		if json.Unmarshal([]byte(read(path)), &r) != nil || r.Leader.PID != g.Pgid {
			continue
		}
		fmt.Fprintf(&b, "登记 %s：%s；", filepath.Base(path), read(path))
		for _, role := range []string{"job", "worker"} {
			fmt.Fprintf(&b, "%s 的输出：%q；", role, read(r.Out+"/"+role+".out"))
		}
		fmt.Fprintf(&b, "worker %d 现在出生 %d", r.Worker.PID, born(r.Worker.PID))
	}
	if b.Len() == 0 {
		return fmt.Sprintf("组长是 %d 的登记找不到了（%d 份登记）", g.Pgid, len(paths))
	}
	return b.String()
}
