package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 落点：fw 每往盘上写一次、每往外做一件事之前，都报一个名字。先走一遍没人捣乱的，数清有几个；
// 再一个一个来：走到第 n 个就强杀自己，看最后的结果和没断过的是不是一样。

type point struct {
	role, inst, pid, name string
	place                 string // 动作名、从哪几行走到这里、裁判最近记下的是哪种事，见 internal/task/fault.go
}

func points(home string) (all []point) {
	for _, line := range strings.Split(read(home+"/writes.log"), "\n") {
		if f := strings.SplitN(line, " ", 5); len(f) == 5 {
			all = append(all, point{f[0], f[1], f[2], f[3], f[4]})
		}
	}
	return all
}

// byInstance 是每个进程实例依次经过的落点。实例是“角色:做什么#第几个”，见 internal/task/fault.go。
func byInstance(all []point) map[string][]point {
	by := map[string][]point{}
	for _, p := range all {
		by[p.inst] = append(by[p.inst], p)
	}
	return by
}

var refs sync.Map // 门、host、哪条路 → 没断过的那一遍

type ref struct {
	once     sync.Once
	all      []point
	happened string // 该发生的事
}

func reference(t *testing.T, door, host string, long bool) *ref {
	t.Helper()
	v, _ := refs.LoadOrStore(fmt.Sprint(door, host, long), new(ref))
	r := v.(*ref)
	r.once.Do(func() {
		l := newLab(t, door, host)
		l.write(l.home+"/writes.log", "")
		l.way(long)
		l.persist(long)
		r.all = points(l.home) // 要在 settled 之前数：它自己还要按一次停止，强杀的那几遍走不到那里
		l.settled()
		l.verify(expect{})
		r.happened = l.happened()
	})
	if len(r.all) == 0 {
		t.Fatal("没断过的那一遍没走完，数不出落点")
	}
	return r
}

// happened 是该发生的事，按种类数：办了哪些事、提了几个问题、申诉了几次、你做了哪些动作。
// 断过再接上，这些一件不能多、一件不能少。重跑的检查、重送的信不算：那是怎么做到的，不是做到了什么。
func (l *lab) happened() string {
	count := map[string]int{}
	for _, e := range l.log() {
		switch e.Ev {
		case "did":
			for _, i := range e.Items {
				kind, id, _ := strings.Cut(i, " ")
				if kind == "answer" || kind == "word" || kind == "rework" { // 编号是现发的
					id = ""
				}
				count["办 "+kind+" "+id]++
			}
		case "asked", "disputed":
			count[e.Ev]++
		case "user":
			count["你 "+strings.Fields(e.What)[0]]++
		}
	}
	var lines []string
	for _, k := range slices.Sorted(maps.Keys(count)) {
		lines = append(lines, fmt.Sprintf("%s×%d", k, count[k]))
	}
	return strings.Join(lines, "，")
}

// arm 上好一次强杀：这种角色的进程走到第 n 个落点。name 非空，只数叫这个名字的。
// who 是 parent，杀的是起它的那个。
func (l *lab) arm(role, name string, n int, who ...string) {
	l.Helper()
	l.write(l.home+"/writes.log", "")
	l.write(l.home+"/kill.json", fmt.Sprintf(`{"role": %q, "name": %q, "n": %d, "who": %q}`, role, name, n, strings.Join(who, "")))
}

// armAfter 同上，从这个进程走过叫 after 的那一步以后数起，杀在之后第 n 步。
func (l *lab) armAfter(role, after string, n int) {
	l.Helper()
	l.write(l.home+"/writes.log", "")
	l.write(l.home+"/kill.json", fmt.Sprintf(`{"role": %q, "after": %q, "n": %d}`, role, after, n))
}

// aim 是瞄准哪一个落点，字段照 internal/task/fault.go。
type aim struct {
	Anchor, Place string
	Times, N      int
	Loose         bool
}

// polling 是早晚、次数都不定的那些，和 fault.go 里的 Polling 一致。
func (p point) polling() bool {
	return p.name == "git" || p.name == "rex-ls" || p.name == "rex-block" || strings.HasSuffix(p.place, "<healthy")
}

// aimAt 说清第 n 个落点在哪：它前面最近的那个不是“看一眼”的动作是路标（第几次走过它），
// 路标以后第几次到这个位置。
func aimAt(steps []point, n int) (a aim) {
	p := steps[n-1]
	a.Place, a.N = p.place, 1
	i := n - 2
	for ; i >= 0 && steps[i].polling(); i-- {
		if steps[i].place == p.place {
			a.N++
		}
	}
	if i < 0 {
		return a
	}
	a.Anchor = steps[i].place
	for _, q := range steps[:i+1] {
		if q.place == a.Anchor {
			a.Times++
		}
	}
	return a
}

// loose 是同一个位置的第几次，不管前面是哪个路标。事情先后差一点（记录和钩子谁先到），路标就对不上，位置还是那个位置。
func loose(steps []point, n int) aim {
	a := aim{Place: steps[n-1].place, Loose: true}
	for _, q := range steps[:n] {
		if q.place == a.Place {
			a.N++
		}
	}
	return a
}

// armInstance 上好一次强杀：这一个进程实例走到瞄准的那个落点。
func (l *lab) armInstance(inst string, a aim) {
	l.Helper()
	l.write(l.home+"/writes.log", "")
	b, err := json.Marshal(map[string]any{"inst": inst, "aim": a})
	l.ok(err)
	l.write(l.home+"/kill.json", string(b))
}

func (l *lab) killed() bool { _, err := os.Stat(l.home + "/killed"); return err == nil }

// victim 是杀的是谁、杀在哪一步上。
type victim struct {
	Pid               int
	Born              int64
	Inst, Name, Place string
}

func (l *lab) victim() (k victim) {
	json.Unmarshal([]byte(read(l.home+"/killed")), &k)
	return k
}

func (l *lab) wasKilled() {
	l.Helper()
	if !l.killed() {
		l.Fatal("没有杀到，这次不算")
	}
	k := l.victim()
	if k.Pid <= 0 || k.Born == 0 { // 这张记录有就是完整的
		l.fail("杀的是谁没记全：%q", read(l.home+"/killed"))
	}
	l.poll("被杀的那个真的死了", func() bool { return born(k.Pid) != k.Born }) // 在外面确认，不信它自己说的
}

// persist 像一个有耐心的你：动作没成就再按一次，飞轮没了就找回来。直到交付、合并。
// long 是长的那条路：答题、裁定、改约定、返工、点头都要你来。
func (l *lab) persist(long bool) {
	l.Helper()
	spec := l.dir + "/spec.json"
	l.writeSpec(spec)
	l.ctl("open", spec)
	var gone time.Time
	nudge := func() {
		if parent, judge := l.runs(); parent != 0 || judge != 0 {
			gone = time.Time{}
			return
		}
		if gone.IsZero() {
			gone = time.Now()
		}
		if time.Since(gone) < 700*time.Millisecond {
			return
		}
		gone = time.Time{}
		if code, _ := l.ctl("find"); code != 0 {
			l.ctl("open", spec)
		}
	}
	told, acked, refused := map[string]bool{}, map[string]bool{}, map[string]bool{}
	once := func(key string, args ...string) { // 按几次都行，账上只记一件
		l.ctl(args...)
		if !told[key] {
			told[key] = true
			l.user(args...)
		}
	}
	for end := time.Now().Add(90 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		if time.Now().After(end) {
			l.fail("没能自己接上、走到合并")
		}
		nudge()
		s, ok := l.tryState() // 开一件事那一步被杀了，可能还没有现状：接着推，不算失败
		if !ok {
			continue
		}
		if s.Gate.Done {
			break
		}
		id := ""
		if s.Gate.Wait != nil {
			id = strconv.Itoa(s.Gate.Wait.ID)
		}
		switch s.wait() {
		case "question":
			once("answer "+id, "answer", id, "1")
		case "dispute":
			once("decide "+id, "decide", id, "review")
		case "stuck":
			if s.Gate.Wait.Arg != "nodoor" {
				l.fail("卡住了：%s", s.Gate.Wait.Arg)
			}
			// 杀的是挂着等的那个钩子，门就没了：照方案停下来请你说一句话，你说了、让它接着来
			if !told["在 "+id] {
				l.say(rule{"text": "在"})
			}
			once("在 "+id, "decide", id, "keep", "再敲")
		case "deliver":
			// 办过哪几件返工，看假客户端自己的账，不问裁判
			var reworked []string
			changed := false
			for _, e := range l.log() {
				for _, i := range e.Items {
					if rid, ok := strings.CutPrefix(i, "rework "); ok && e.Ev == "did" {
						reworked = append(reworked, rid)
					}
					changed = changed || e.Ev == "did" && strings.HasPrefix(i, "contract ")
				}
			}
			switch {
			case long && !changed:
				once("contract", "contract", strconv.Itoa(s.Gate.Contract+1), "多一条")
			case long && len(reworked) == 0:
				once("rework", "rework", id, "再大一点")
			default:
				for _, rid := range reworked {
					if acked[id+" "+rid] {
						continue
					}
					// 没点头就按合并，要被挡住。按的那一下也可能正好被杀，那就没有答复，再按
					if !refused[rid] {
						switch code, out := l.ctl("merge", id); code {
						case 0:
							l.fail("返工 %s 办完了还没点头，合并就收下了：%s", rid, out)
						case 4:
							refused[rid] = true
						}
					}
					if !refused[rid] {
						break
					}
					if code, _ := l.ctl("ack", id, rid); code == 0 {
						acked[id+" "+rid] = true
						if !told["ack "+rid] {
							told["ack "+rid] = true
							l.user("ack", id, rid)
						}
					}
				}
				if !slices.ContainsFunc(reworked, func(rid string) bool { return !acked[id+" "+rid] }) {
					l.ctl("merge", id)
				}
			}
		}
	}
	l.user("merge")
	for range 2 { // 停了以后又按一次停止：会再叫起一个裁判来回话，那一段也要数进落点、也要杀
		for try := 1; ; try++ { // 每一轮都要真的答复一次“停了”。按的那一下可能正好被杀，再按
			code, out := l.ctl("stop")
			if code == 0 {
				break
			}
			if try == 3 {
				l.fail("按了三次停止都没有收到答复，最后一次退出 %d：%s", code, out)
			}
		}
		l.poll("飞轮退了", func() bool { p, j := l.runs(); return p == 0 && j == 0 }) // 回完话以后还有几步收尾，也在数里
	}
}

// longWay 把会往盘上写东西的事都走一遍。
func (l *lab) longWay() {
	l.book("turn", rule{"when": "contract", "code": "丙"}, rule{"when": "rework", "code": "丁"}, rule{"when": "start 1", "times": 1, "do": "question"},
		rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "times": 1, "do": "dispute", "issue": "意见1"}, rule{"when": "意见1", "code": "乙"})
	l.book("check", rule{"when": "丙|", "times": 1, "child": true})
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
	l.book("appeal", rule{"kept": true})
}

// 每两次写文件之间杀一次。
func TestKillEverywhere(t *testing.T) { killAll(t, false, 9, "乙") }

// 长的那条路也杀一遍：答题、申诉、裁定、改约定、返工、点头，每一步的写盘都在里面。
func TestKillLongWay(t *testing.T) { killAll(t, true, 31, "丁") }

func killAll(t *testing.T, long bool, step int, final string) {
	t.Parallel()
	if os.Getenv("FW_KILL_ALL") != "" {
		step = 1
	}
	if n, err := strconv.Atoi(os.Getenv("FW_KILL_STEP")); err == nil && n > 0 { // 每 n 个落点杀一个
		step = n
	}
	for _, door := range []string{"claude", "codex"} {
		ref := reference(t, door, host(), long)
		insts := byInstance(ref.all)
		type target struct {
			inst string
			n    int
		}
		var plan []target
		for _, inst := range slices.Sorted(maps.Keys(insts)) {
			for n := range insts[inst] {
				plan = append(plan, target{inst, n + 1})
			}
		}
		t.Run(door, func(t *testing.T) {
			var mu sync.Mutex
			planned, done, earlier, loosened := 0, 0, 0, 0
			var missed []string
			t.Cleanup(func() {
				slices.Sort(missed)
				t.Logf("%s：%d 个进程实例、%d 个落点，计划杀 %d 次（每 %d 个杀一个），真的杀到 %d 次，每次都核对过是同一个实例、同一个动作、同一处代码（其中 %d 次取的是同一段等待里靠前的一眼，%d 次不看前一步是什么），没走到 %d 个：%s",
					door, len(insts), len(plan), planned, step, done, earlier, loosened, len(missed), strings.Join(missed, "、"))
				if planned != done+len(missed) && !t.Failed() {
					t.Errorf("对不上：计划 %d，杀到 %d，没走到 %d", planned, done, len(missed))
				}
			})
			for i := 0; i < len(plan); i += step {
				p := plan[i]
				steps := insts[p.inst]
				name := steps[p.n-1].name
				t.Run(fmt.Sprintf("%s-%d-%s", p.inst, p.n, strings.ReplaceAll(name, "/", "_")), func(t *testing.T) {
					mu.Lock()
					planned++ // 真跑到这一项才算进计划：用 -run 只挑几项时，汇总照样对得上
					mu.Unlock()
					t.Parallel()
					for try := range 8 { // 时机差一点，走的就是另一段：没走到就换一块场地再来
						how := aimAt(steps, p.n)
						switch {
						case try >= 6:
							if how = loose(steps, p.n); steps[p.n-1].polling() {
								how.N = 1
							}
						case try >= 3 && steps[p.n-1].polling(): // 这一段等待里看了几眼每遍不一样，够不着就取头一眼
							how.N = 1
						}
						l := newLab(t, door, host())
						l.way(long)
						l.armInstance(p.inst, how)
						l.persist(long)
						if !l.killed() {
							continue
						}
						l.wasKilled()
						if k := l.victim(); k.Inst != p.inst || k.Place != steps[p.n-1].place {
							l.fail("要杀的是 %s 的 %s，杀在了 %s 的 %s", p.inst, steps[p.n-1].place, k.Inst, k.Place)
						}
						if l.host == "rex" {
							l.onePane()
						}
						l.settled()
						x := expect{hookDies: strings.HasPrefix(p.inst, "hook:")}
						got := l.happened()
						if l.stucks["nodoor"] && l.doorKilled() { // 门真的被杀了，照方案停下来请你说过一次话
							x.stuck = []string{"nodoor"}
							got = withoutDoorKnock(got)
						}
						l.verify(x)
						if got := read(l.tree + "/code.txt"); got != final {
							l.fail("最后的代码是 %q，没断过的是 %q", got, final)
						}
						if want := ref.happened; got != want {
							l.fail("该发生的事对不上：\n断过的：%s\n没断过：%s", got, want)
						}
						mu.Lock()
						done++
						switch {
						case how.Loose:
							loosened++
						case how != aimAt(steps, p.n):
							earlier++
						}
						mu.Unlock()
						return
					}
					mu.Lock()
					missed = append(missed, fmt.Sprintf("%s 第 %d 步 %s", p.inst, p.n, steps[p.n-1].place)) // 不从计划里减：按实例列出来，写进汇总
					mu.Unlock()
					t.Logf("八遍都没走到 %s 的第 %d 个落点（%s）", p.inst, p.n, name)
				})
			}
		})
	}
}

func (l *lab) way(long bool) {
	if long {
		l.longWay()
	} else {
		l.oneReturn()
	}
}

// withoutDoorKnock 去掉“没门可敲时你说一句、让它接着来”带来的那两样：你多做的一次决定、信里多出的一句话
func withoutDoorKnock(happened string) string {
	var keep []string
	for _, part := range strings.Split(happened, "，") {
		k, n, _ := strings.Cut(part, "×")
		if k == "你 decide" || k == "办 word " {
			count, _ := strconv.Atoi(n)
			if count--; count == 0 {
				continue
			}
			part = fmt.Sprintf("%s×%d", k, count)
		}
		keep = append(keep, part)
	}
	return strings.Join(keep, "，")
}

// doorKilled 是凭假客户端的账看：杀的真是挂着等的钩子，而且看到“没门可敲”的时候，一个等着的都没有。
// 别的落点报没门，是程序错了。
func (l *lab) doorKilled() bool {
	k := l.victim()
	waiting, was := map[int]bool{}, false
	for _, e := range l.log() {
		if e.T > l.noDoorAt {
			break
		}
		switch e.Ev {
		case "open": // 换了客户端，上一个挂着的都跟着没了，没人替它们记退出
			clear(waiting)
		case "waiter":
			waiting[e.Pid] = true
			was = was || e.Pid == k.Pid && e.Born == k.Born
		case "waiter-exit":
			delete(waiting, e.Of)
		}
	}
	return was && len(waiting) == 0
}
