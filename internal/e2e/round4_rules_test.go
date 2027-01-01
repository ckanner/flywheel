package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// 第四轮返工清单第四节的例子（1a、1d、2c、2d、2e、4a、4c、4d、4e）。改之前不过，改之后过。
// 编号对着 design 里的清单和 docs/steps/1a-1.md 的对照表。

// r4Doors 两种敲门各搭一块场地，都在 where 上跑。
func r4Doors(t *testing.T, where string, f func(t *testing.T, l *lab)) {
	t.Helper()
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			f(t, newLab(t, door, where))
		})
	}
}

// r4Built 是按名字编好的测试版程序：在 internal 下某个文件里把一段原文换掉。
// 换不上（原文对不上）就不编，直接报出来，免得悄悄测了没换的程序。
var (
	r4BuildMu sync.Mutex
	r4Built   = make(map[string]*r4Build)
)

type r4Build struct {
	sync.Once
	users int
	fw    string
	err   error
}

// 同一版只给同时要用的测试共用。最后一个测试（含子测试）结束就收掉，
// 不把整场用过的几十份竞态检查版一直留到 TestMain 退出。
func useOverlay(t *testing.T, name string) *r4Build {
	t.Helper()
	r4BuildMu.Lock()
	b := r4Built[name]
	if b == nil {
		b = &r4Build{}
		r4Built[name] = b
	}
	b.users++
	r4BuildMu.Unlock()
	t.Cleanup(func() {
		r4BuildMu.Lock()
		defer r4BuildMu.Unlock()
		b.users--
		if b.users == 0 {
			delete(r4Built, name)
			if b.err == nil && b.fw != "" {
				if err := os.Remove(b.fw); err != nil {
					t.Errorf("收回测试版程序：%v", err)
				}
			}
		}
	})
	return b
}

func r4OverlayFw(t *testing.T, name, file, old, new string, imports ...string) string {
	t.Helper()
	return overlayFw(t, name, []edit{{file, old, new}}, imports...)
}

// edit 是测试版程序里的一处改法：哪个文件，哪一段原文，换成什么。
type edit struct{ file, old, new string }

func overlayFw(t *testing.T, name string, edits []edit, imports ...string) string {
	t.Helper()
	b := useOverlay(t, name)
	b.Do(func() {
		replace := map[string]string{}
		if path := os.Getenv("FW_OVERLAY"); path != "" { // 正在验改坏的那一版：在它的基础上换
			var over struct{ Replace map[string]string }
			if b.err = json.Unmarshal([]byte(read(path)), &over); b.err != nil {
				return
			}
			replace = over.Replace
		}
		dir := filepath.Join(built.dir, name)
		for i, e := range edits {
			abs, _ := filepath.Abs(e.file)
			text := read(abs)
			if over := replace[abs]; over != "" {
				text = read(over)
			}
			if strings.Count(text, e.old) != 1 {
				b.err = fmt.Errorf("%s 里找不到 %q，这一版测试程序的改法对不上原文", e.file, e.old)
				return
			}
			text = strings.Replace(text, e.old, e.new, 1)
			for _, pkg := range imports {
				if !strings.Contains(text, pkg) {
					text = strings.Replace(text, "import (", "import (\n\t"+pkg, 1)
				}
			}
			out := fmt.Sprintf("%s-%d.go", dir, i)
			if b.err = os.WriteFile(out, []byte(text), 0o600); b.err != nil {
				return
			}
			replace[abs] = out
		}
		js, _ := json.Marshal(map[string]any{"Replace": replace})
		if b.err = os.WriteFile(dir+".json", js, 0o600); b.err != nil {
			return
		}
		b.fw = filepath.Join(built.dir, "fw-"+name)
		args := []string{"build"}
		if raceOn {
			args = append(args, "-race")
		}
		if out, err := exec.Command("go", append(args, "-overlay", dir+".json", "-tags", "fwtest", "-o", b.fw, "../../cmd/fw")...).CombinedOutput(); err != nil {
			b.err = fmt.Errorf("%v\n%s", err, out)
		}
	})
	if b.err != nil {
		t.Fatal(b.err)
	}
	return b.fw
}

// r4Use 换上这一版程序。
func (l *lab) r4Use(fw string) {
	l.Helper()
	next := l.fw + ".next"
	l.ok(copyLabExecutable(fw, next))
	l.ok(os.Rename(next, l.fw))
}

func (l *lab) r4Jobs() int {
	files, _ := filepath.Glob(l.home + "/tasks/" + l.task + "/jobs/*.json")
	return len(files)
}

// r4Timed 叫一次 fw ctl，记下花了多久。
func (l *lab) r4Timed(args ...string) (code int, out string, took time.Duration) {
	start := time.Now()
	code, out = l.ctl(args...)
	return code, strings.TrimSpace(out), time.Since(start)
}

// r4Stuck 等裁判卡住：开了落点记录以后，裁判闲着时每一轮都要看一眼代码（记一行 git），
// 活着却连着一秒半一行都不记，就是停在某个地方等着。开场前要先 r4Steps。
func (l *lab) r4Stuck(what string) {
	l.Helper()
	count := func() int { return strings.Count(read(l.home+"/writes.log"), "\njudge ") }
	last, since := count(), time.Now()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if n := count(); n != last {
			last, since = n, time.Now()
		}
		if _, j := l.runs(); j != 0 && time.Since(since) > 1500*time.Millisecond {
			return
		}
		if time.Now().After(end) {
			l.fail("等不到裁判卡在%s：它一直还在走", what)
		}
	}
}

// r4Steps 打开落点记录：每个 fw 进程每走一步记一行。
func (l *lab) r4Steps() { l.Helper(); l.write(l.home+"/writes.log", "") }

// r4Idle 开一件事，等开发办完第一封信、这一轮的停下的钩子也到了，裁判闲下来。
func (l *lab) r4Idle() {
	l.Helper()
	l.open()
	l.untilLog("开发办完第一封信", 1, ev("did"))
	l.poll("这一轮停下的钩子到了", func() bool {
		return strings.Contains(read(l.home+"/tasks/"+l.task+"/events.jsonl"), `"kind":"hook.stop"`)
	})
	l.poll("裁判父子都在", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
}

// 1a 客户端在对话记录里写下“开始”就崩，裁判那时正等着座位锁、还不知道这一轮；重开以后才从对话记录读到它。
// 这一轮是上一个客户端的，跟着它一起结掉：新客户端活着，也不能让会话一直显示在忙、交付页一直摆不出来。
func TestStartWrittenByDeadClientEnds(t *testing.T) {
	// Closed is deliberately omitted from the compact public projection.
	// Observe the actual ledger in this build only, without changing transitions.
	fw := r4OverlayFw(t, "observe-closed", "../../cmd/fw/visible.go", "v := visibleState(j.State)", "v := visibleState(j.State)\n\tv.Closed = j.Closed")
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(fw)
		l.oneReturn()
		l.open()
		l.untilWait("deliver")
		c := l.client("dev")
		l.poll("活过两秒：不然这一轮本来就不重开", func() bool { return time.Since(time.Unix(0, c.Born)) > 2*time.Second })
		l.r4Steps()
		release := l.flock(l.tree + "/.fw/dev.lock")
		l.r4Stuck("座位锁上")
		files, _ := filepath.Glob(l.dev + "/transcript-*.jsonl")
		if len(files) != 1 {
			l.fail("对话记录该有一份：%v", files)
		}
		f, err := os.OpenFile(files[0], os.O_APPEND|os.O_WRONLY, 0o600)
		l.ok(err)
		_, err = f.Write([]byte(`{"type":"start","turn":"stale-1","prompt":"你帮我看看"}` + "\n"))
		l.ok(err)
		l.ok(f.Close())
		before := strings.Count(read(l.home+"/tasks/"+l.task+"/events.jsonl"), `"kind":"launch"`)
		l.kill(c.Pid, c.Born)
		l.poll("守着它的那个也收完了", func() bool { return len(remains(c)) == 0 })
		l.flock(l.home + "/tasks/" + l.task + "/dev.group.lock")()
		release()
		l.poll("重开了一个", func() bool { n := l.client("dev"); return n.Pid != 0 && n.Pid != c.Pid })
		n := l.client("dev")
		launches := func() int {
			return strings.Count(read(l.home+"/tasks/"+l.task+"/events.jsonl"), `"kind":"launch"`)
		}
		l.poll("裁判记下了这次重开", func() bool { return launches() > before })
		var calm time.Time // 从什么时候起一直是空闲、摆着交付页
		for end := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			s, ok := l.tryState()
			if !ok || s.Session != "idle" || s.wait() != "deliver" {
				calm = time.Time{}
			} else if calm.IsZero() {
				calm = time.Now()
			}
			if !calm.IsZero() && time.Since(calm) > 3*time.Second {
				break
			}
			if time.Now().After(end) {
				code, out := l.ctl("merge", "1")
				l.fail("新客户端 %d 活着，旧客户端写下“开始”就死了的那一轮还挂在它头上：会话 %s，等 %s；按合并退出 %d %s",
					n.Pid, s.Session, s.wait(), code, strings.TrimSpace(out))
			}
		}
		// 不只看最后空闲：这一轮真的读到了，记在死了的那一代名下，结掉了
		var gens []string
		starts, seq := 0, 0
		for _, line := range strings.Split(read(l.home+"/tasks/"+l.task+"/events.jsonl"), "\n") {
			var e struct {
				Kind string
				Seq  int
				Data struct {
					ID, Gen string
					Session struct {
						Event struct{ Turn string }
						Obs   struct{ Gen string }
					}
				}
			}
			if json.Unmarshal([]byte(line), &e) != nil {
				continue
			}
			switch {
			case e.Kind == "launch" && e.Data.ID == "dev":
				gens = append(gens, e.Data.Gen)
			case e.Kind == "transcript.start" && e.Data.Session.Event.Turn == "stale-1":
				if starts++; len(gens) != 1 || e.Data.Session.Obs.Gen != gens[0] {
					l.fail("旧客户端写的那一轮记在 %q 名下，那时开过的几代是 %v", e.Data.Session.Obs.Gen, gens)
				}
				seq = e.Seq
			}
		}
		var now struct {
			Turn   string
			Closed map[string]bool
		}
		l.ok(json.Unmarshal([]byte(read(l.home+"/tasks/"+l.task+"/state.json")), &now))
		ended := 0
		for key := range now.Closed {
			if strings.Contains(key, `"stale-1"`) && strings.Contains(key, gens[0]) {
				ended++
			}
		}
		if starts != 1 || ended != 1 || now.Turn != "" {
			l.fail("旧客户端写的那一轮该读到一次、结掉：读到 %d 次（第 %d 条），记着结了的 %d 份，现在这一轮 %q", starts, seq, ended, now.Turn)
		}
		l.merge(expect{})
	})
}

// 1d “活过启动期”从客户端真正起来算，不从 fw seat 出生算。座位进程等锁、重放、等旧组收完花掉三秒，
// 客户端一起来就崩，也是起不来：不能算健康、把计数清零。测试版让座位在起客户端之前慢 3.5 秒。
func TestStartupCountsFromClientNotSeat(t *testing.T) {
	fw := r4OverlayFw(t, "r4-seat-slow", "../hook/seat.go", "\tuntilExec := proc.GuardClient(role)\n",
		"\tif _, e := os.Stat(task.Home + \"/r4-seat-slow\"); e == nil {\n\t\ttime.Sleep(3500 * time.Millisecond)\n\t}\n\tuntilExec := proc.GuardClient(role)\n", `"time"`)
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(fw)
		l.oneReturn()
		dev := l.spec["dev"].(map[string]any)
		dev["command"] = append(dev["command"].([]string), "--die")
		l.write(l.home+"/r4-seat-slow", "")
		l.open()
		died := func() int { return l.count(func(e entry) bool { return e.Ev == "died" && e.Role == "dev" }) }
		healthy := func() int {
			return strings.Count(read(l.home+"/tasks/"+l.task+"/events.jsonl"), `"kind":"healthy"`)
		}
		l.poll("停下来找你", func() bool {
			if n := died(); n > 4 {
				l.fail("客户端一起来就崩，可座位先等了三秒多，每次都被算成活过了启动期（记了 %d 次 healthy），重开了 %d 次还没停", healthy(), n)
			}
			s, ok := l.tryState()
			return ok && slices.Contains(s.Held, "startup")
		})
		if n := died(); n != 3 {
			l.fail("该是第三次就停，起了 %d 次", n)
		}
		if n := healthy(); n > 0 {
			l.fail("一起来就崩的客户端被记成活过了启动期 %d 次", n)
		}
		l.ok(os.Remove(l.home + "/r4-seat-slow"))
		l.settled()
	})
}

// 2c 父的没了，裁判正卡在一轮里的长等待上（这里是有人拿着座位锁），一直拿着继承来的 run.lock。
// 它得尽早发现父的没了、放手，不然谁也起不来新的。开不开 Rex 都一样。
// 平常等两秒自己也会到期，那样看不出是不是因为父的没了才放手：这里把这一处的期限放长到一分钟，等进去的那一刻留个记号。
func TestOrphanJudgeLetsGoWhileWaiting(t *testing.T) {
	t.Parallel()
	const line = "\tlockEnd := time.Now().Add(min(2*time.Second, time.Until(end)))\n"
	fw := r4OverlayFw(t, "r4-lock-long", "../../cmd/fw/judge.go", line, line+
		"\tif _, e := os.Stat(task.Home + \"/r4-lock-long\"); e == nil && role == \"dev\" {\n\t\tlockEnd = time.Now().Add(time.Minute)\n\t\tos.WriteFile(task.Home+\"/r4-lock-in\", nil, 0600)\n\t}\n")
	for _, where := range bothHosts() {
		t.Run(where, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "codex", where)
			l.r4Use(fw)
			l.r4Idle()
			release := l.flock(l.tree + "/.fw/dev.lock")
			l.write(l.home+"/r4-lock-long", "")
			l.poll("裁判等在座位锁上", func() bool { _, err := os.Stat(l.home + "/r4-lock-in"); return err == nil })
			parent, judge := l.runs()
			jb := born(judge) // 杀父的之前记：开着 Rex 时终端一断，裁判当场就跟着退了，之后再记就是 0
			if jb == 0 {
				l.fail("没摆成要验的样子：裁判 %d 已经不在", judge)
			}
			l.kill(parent, born(parent))
			// 不看父的，要等满一分钟才到期。半分钟分得清，机器再忙也不冤枉它
			for end := time.Now().Add(30 * time.Second); born(judge) == jb; time.Sleep(50 * time.Millisecond) {
				if time.Now().After(end) {
					release()
					l.fail("父的没了半分钟，裁判 %d 还卡在等座位锁上，一直拿着 run.lock：这期间谁叫醒的新 fw run 都拿不到锁", judge)
				}
			}
			l.ok(os.Remove(l.home + "/r4-lock-long"))
			release()
			l.poll("裁判父子都没了", l.noRun)
			l.must("find")
			l.poll("裁判又起来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
			l.settled()
		})
	}
}

// 2d 裁判刚死，父的还在、正等着过一会儿重起它。这时叫 find：退出 0 的那一刻就得有能办事的裁判在跑。
func TestFindWhileParentWaitsToRestart(t *testing.T) {
	t.Parallel()
	for _, where := range bothHosts() {
		t.Run(where, func(t *testing.T) {
			t.Parallel()
			l := newLab(t, "codex", where)
			l.r4Idle()
			parent, judge := l.runs()
			l.kill(judge, born(judge))
			code, out := l.ctl("find")
			if p, j := l.runs(); code == 0 && (p != parent || j == 0) {
				l.fail("find 退出 0，可这时裁判刚死、父的 %d 还在等着重起它，没有能办事的裁判在跑", parent)
			} else if code != 0 && strings.TrimSpace(out) == "" {
				l.fail("find 退出 %d，什么也没说", code)
			}
			l.poll("裁判又起来了", func() bool { p, j := l.runs(); return p != 0 && j != 0 })
			l.settled()
		})
	}
}

// 2e 裁判在场，停在“进程组未收完”上。收得动了，按找回：在场的裁判要再收一次（docs/files.md 是这么写的），
// 不能只说“在跑”就完了。
func TestFindRetriesCleanupWithJudgePresent(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		unkillable := l.useStubborn()
		l.book("check", rule{"when": "", "times": 1, "hold": "查着"})
		l.open()
		l.untilLog("正查着", 1, holding("查着"))
		check := l.find1(func(e entry) bool { return e.Ev == "job" })
		unkillable("refused", check)
		l.must("pause")
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if s, ok := l.tryState(); ok && s.NeedsYou && l.says(check.Pgid, check.Pid) {
				break
			}
			if time.Now().After(end) {
				l.fail("暂停时检查收不动，二十秒还没停下来说")
			}
		}
		parent, judge := l.runs()
		l.ok(os.Remove(l.home + "/unkillable"))
		l.must("find")
		for end := time.Now().Add(6 * time.Second); l.r4Jobs() > 0 || l.says(check.Pgid, check.Pid); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				l.fail("收得动了、按了找回，在场的裁判却没再收一次：登记还有 %d 份，现状还写着第 %d 组收不动", l.r4Jobs(), check.Pgid)
			}
		}
		if p, j := l.runs(); p != parent || j != judge {
			l.fail("这个测试验的是在场的裁判再收，父子却换了：%d %d → %d %d", parent, judge, p, j)
		}
		l.release("查着")
		l.must("resume")
		l.untilWait("deliver")
		l.settled()
	})
}

// 4a 停止时检查那一组收不动：答复不能是“好了”。进程还活着、登记还留着、信箱还占着，就说哪一步没做到，退出非 0。
func TestStopSaysWhenCleanupFails(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		unkillable := l.useStubborn()
		l.book("check", rule{"when": "", "hold": "查着"})
		l.open()
		l.untilLog("正查着", 1, holding("查着"))
		check := l.find1(func(e entry) bool { return e.Ev == "job" })
		unkillable("refused", check)
		code, out, _ := l.r4Timed("stop")
		l.poll("飞轮退了", l.noRun)
		_, err := os.Stat(l.mail() + "mailbox.json")
		owned, jobs, alive := err == nil, l.r4Jobs(), len(remains(check)) > 0
		if !alive || jobs == 0 {
			l.fail("没摆成：收不动的那一组该还活着（%v）、登记该留着（%d 份）", alive, jobs)
		}
		// 收不动是已经核实的失败：答复要是“没做到”（退出 4），说清哪一组、剩谁、为什么（第五轮评审 G-F34）
		if code != 4 || !saysWhyIn(out, check.Pgid, check.Pid, "refused") {
			l.fail("检查那一组收不动，停止答的是退出 %d：%q（信箱还占着=%v）", code, out, owned)
		}
		l.ok(os.Remove(l.home + "/unkillable"))
		l.release("查着")
		l.poll("检查自己跑完了", func() bool { return len(remains(check)) == 0 })
		l.settled()
	})
}

// 4c 检查的登记读不出：不能让裁判和父的一起来就崩、都退出，投进去的停止就没人答了。
// 读不出照样答话，说清哪份登记、为什么（退出非 0 也行）。裁判起来时先收一遍登记，所以先让飞轮没了，再按停止叫它起来。
func TestUnreadableJobRecordStillAnswers(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Idle()
		l.killBoth()
		l.poll("裁判父子都没了", l.noRun)
		bad := l.home + "/tasks/" + l.task + "/jobs/r4-bad.json"
		l.ok(os.MkdirAll(filepath.Dir(bad), 0o700))
		l.write(bad, "{")
		code, out, took := l.r4Timed("stop")
		runOut := read(l.home + "/tasks/" + l.task + "/run.out")
		if code == 5 {
			l.fail("检查的登记读不出，按停止等了 %v 没有答复（退出 5：%s）；run.out 里崩了 %d 次：%s",
				took.Round(time.Second), out, strings.Count(runOut, "无法读取进程登记"), firstLine(runOut, "panic"))
		}
		// 读不出不等于没有：不能答“停好了”。答“没做到”（退出 4），说清是哪份登记（第五轮评审 G-F34）
		if code != 4 || !strings.Contains(out, "r4-bad.json") {
			l.fail("检查的登记读不出，停止答的是退出 %d：%q，该是退出 4、说清是哪份登记", code, out)
		}
		if n := strings.Count(runOut, "无法读取进程登记"); n > 0 {
			l.fail("登记读不出就崩了 %d 次", n)
		}
		l.ok(os.Remove(bad))
		l.settled()
	})
}

func firstLine(text, with string) string {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, with) {
			return line
		}
	}
	return ""
}

// 4d 平常轮询时有人拿着座位锁不放（守着的、座位进程挂住了）：裁判不能一直等下去，按暂停几秒内就得答话。
func TestPauseAnsweredWhileSeatLockHeld(t *testing.T) {
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Steps()
		l.r4Idle()
		release := l.flock(l.tree + "/.fw/dev.lock")
		l.r4Stuck("座位锁上")
		code, out, took := l.r4Timed("pause")
		release()
		if code != 0 || took > 5*time.Second {
			l.fail("有人拿着座位锁，裁判卡在等锁上：按暂停 %v 才回来，退出 %d（%s）", took.Round(100*time.Millisecond), code, out)
		}
		l.until("停住了", func(s status) bool { return slices.Contains(s.Held, "user") })
		l.must("resume")
		l.settled()
	})
}

// 4e 检查的组长起来了、还没写下登记就挂住：裁判等它写登记不能没有期限，按暂停几秒内就得答话。
// 测试版让组长在写登记之前停着，直到 FW_HOME/r4-job-hang 没了。
func TestPauseAnsweredWhileJobHangsBeforeRecord(t *testing.T) {
	fw := r4OverlayFw(t, "r4-job-hang", "../proc/job.go", "\ttask.Point(\"register\")\n",
		"\tfor end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {\n\t\tif _, e := os.Stat(task.Home + \"/r4-job-hang\"); e != nil {\n\t\t\tbreak\n\t\t}\n\t}\n\ttask.Point(\"register\")\n")
	r4Doors(t, "none", func(t *testing.T, l *lab) {
		l.r4Use(fw)
		l.book("check", rule{"when": "", "times": 1, "hold": "查着"})
		l.write(l.home+"/r4-job-hang", "")
		l.open()
		l.poll("检查的组长起来了、还没写登记", func() bool {
			for _, p := range l.procs() {
				if strings.HasPrefix(p.Args, l.fw+" job "+l.task+" ") && !strings.Contains(p.Args, " worker ") {
					return true
				}
			}
			return false
		})
		code, out, took := l.r4Timed("pause")
		l.ok(os.Remove(l.home + "/r4-job-hang"))
		if code != 0 || took > 5*time.Second {
			l.fail("检查的组长还没写登记就挂住，裁判一直等它：按暂停 %v 才回来，退出 %d（%s）", took.Round(100*time.Millisecond), code, out)
		}
		l.until("停住了", func(s status) bool { return slices.Contains(s.Held, "user") })
		l.release("查着")
		l.must("resume")
		l.settled()
	})
}
