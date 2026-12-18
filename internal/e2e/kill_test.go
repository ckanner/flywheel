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
}

func points(home string) (all []point) {
	for _, line := range strings.Split(read(home+"/writes.log"), "\n") {
		if f := strings.SplitN(line, " ", 4); len(f) == 4 {
			all = append(all, point{f[0], f[1], f[2], f[3]})
		}
	}
	return all
}

// byInstance 是每个进程实例依次经过的落点。实例是“角色:做什么#第几个”，见 internal/task/fault.go。
func byInstance(all []point) map[string][]string {
	by := map[string][]string{}
	for _, p := range all {
		by[p.inst] = append(by[p.inst], p.name)
	}
	return by
}

var refs sync.Map // 门、host、哪条路 → 没断过的那一遍

type ref struct {
	once      sync.Once
	all       []point
	happened  string // 该发生的事
	finalCode string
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
		l.settled()
		l.verify(expect{})
		r.all, r.happened, r.finalCode = points(l.home), l.happened(), read(l.tree+"/code.txt")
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

// armInstance 上好一次强杀：这一个进程实例走到它的第 n 个落点。
func (l *lab) armInstance(inst string, n int) {
	l.Helper()
	l.write(l.home+"/writes.log", "")
	l.write(l.home+"/kill.json", fmt.Sprintf(`{"inst": %q, "n": %d}`, inst, n))
}

func (l *lab) killed() bool { _, err := os.Stat(l.home + "/killed"); return err == nil }

func (l *lab) wasKilled() {
	l.Helper()
	if !l.killed() {
		l.Fatal("没有杀到，这次不算")
	}
	var k struct {
		Pid  int
		Born int64
	}
	if json.Unmarshal([]byte(read(l.home+"/killed")), &k) != nil || k.Pid <= 0 || k.Born == 0 {
		l.Fatalf("记下的目标看不懂：%s", read(l.home+"/killed"))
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
	told := map[string]bool{}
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
			changed := slices.ContainsFunc(slices.Collect(maps.Keys(s.Texts)), func(k string) bool { return strings.HasPrefix(k, "contract ") })
			switch {
			case long && !changed:
				once("contract", "contract", strconv.Itoa(s.Gate.Contract+1), "多一条")
			case long && len(s.Gate.Rework) == 0:
				once("rework", "rework", id, "再大一点")
			default:
				for rid, k := range s.Gate.Rework {
					if k == nil || *k != *s.Gate.Wait.Key {
						l.ctl("ack", id, rid)
					}
				}
				l.ctl("merge", id)
			}
		}
	}
	l.user("merge")
	for range 3 {
		if code, _ := l.ctl("stop"); code == 0 {
			break
		}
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
			planned, done, missed := 0, 0, 0
			t.Cleanup(func() {
				t.Logf("%s：%d 个进程实例、%d 个落点，计划杀 %d 次（每 %d 个杀一个），真的杀到 %d 次，三遍都没走到 %d 个",
					door, len(insts), len(plan), planned, step, done, missed)
				if planned != done+missed && !t.Failed() {
					t.Errorf("对不上：计划 %d，杀到 %d，没走到 %d", planned, done, missed)
				}
			})
			for i := 0; i < len(plan); i += step {
				p := plan[i]
				name := insts[p.inst][p.n-1]
				t.Run(fmt.Sprintf("%s-%d-%s", p.inst, p.n, strings.ReplaceAll(name, "/", "_")), func(t *testing.T) {
					mu.Lock()
					planned++ // 真跑到这一项才算进计划：用 -run 只挑几项时，汇总照样对得上
					mu.Unlock()
					t.Parallel()
					for range 3 { // 时机差一点，实例的编号、走的步数都会差几个；没走到就换一块场地再来
						l := newLab(t, door, host())
						l.way(long)
						l.armInstance(p.inst, p.n)
						l.persist(long)
						l.poll("飞轮退了", func() bool { p, j := l.runs(); return p == 0 && j == 0 }) // 回完话以后还有几步收尾，也在数里
						if !l.killed() {
							continue
						}
						l.wasKilled()
						if l.host == "rex" {
							l.oneSession()
						}
						l.settled()
						x := expect{hookDies: strings.HasPrefix(p.inst, "hook:")}
						if strings.HasPrefix(p.inst, "hook:wait") && l.stucks["nodoor"] {
							x.stuck = []string{"nodoor"} // 门被杀了，照方案停下来过一次
						}
						l.verify(x)
						if got := read(l.tree + "/code.txt"); got != final {
							l.fail("最后的代码是 %q，没断过的是 %q", got, final)
						}
						want, got := ref.happened, l.happened()
						if strings.HasPrefix(p.inst, "hook:wait") { // 门被杀了，多出来的那一句话和“接着来”不算
							got = withoutDoorKnock(got)
						}
						if got != want {
							l.fail("该发生的事对不上：\n断过的：%s\n没断过：%s", got, want)
						}
						mu.Lock()
						done++
						mu.Unlock()
						return
					}
					mu.Lock()
					missed++ // 不从计划里减：单独数出来，写进汇总
					mu.Unlock()
					t.Logf("三遍都没走到 %s 的第 %d 个落点（%s）", p.inst, p.n, name)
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
