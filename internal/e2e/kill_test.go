package e2e

import (
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"regexp"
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

// points 读没人捣乱那一遍的落点。记录有一点不对就不算：少了一行、半行，计划就悄悄变小，后面照样对得平。
// 半行、编号没定下来的、同一个编号是两个进程的，都报错；记录自己出过的错也报。
func points(home string) (all []point, err error) {
	if e := read(home + "/fault-errors"); e != "" {
		return nil, fmt.Errorf("记落点时出过错：%s", e)
	}
	text := read(home + "/writes.log")
	if text != "" && !strings.HasSuffix(text, "\n") {
		return nil, fmt.Errorf("落点记录最后一行没写完：%q", text[strings.LastIndex(text, "\n")+1:])
	}
	pids, last := map[string]string{}, map[string]int{}
	for i, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if text == "" {
			break
		}
		f := strings.SplitN(line, " ", 5)
		if len(f) != 5 || f[4] == "" {
			return nil, fmt.Errorf("落点记录第 %d 行不完整：%q", i+1, line)
		}
		if !instName.MatchString(f[1]) {
			return nil, fmt.Errorf("落点记录第 %d 行的实例号没定下来：%q", i+1, line)
		}
		pid, seq, _ := strings.Cut(f[2], "/")
		if was, ok := pids[f[1]]; ok && was != pid {
			return nil, fmt.Errorf("实例 %s 是两个进程（%s、%s）", f[1], was, pid)
		}
		pids[f[1]] = pid
		if last[f[1]]++; seq != strconv.Itoa(last[f[1]]) { // 整行没了，别处看不出来：计划只是悄悄变小
			return nil, fmt.Errorf("落点记录第 %d 行是实例 %s 的第 %s 步，前面只有 %d 步：少了几行", i+1, f[1], seq, last[f[1]]-1)
		}
		all = append(all, point{f[0], f[1], pid, f[3], f[4]})
	}
	return all, nil
}

// instName 是“角色:做什么#第几个”，编号是数字。
var instName = regexp.MustCompile(`^[\w:-]+#[1-9][0-9]*$`)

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
		var err error
		if r.all, err = points(l.home); err != nil { // 要在 settled 之前数：它自己还要按一次停止，强杀的那几遍走不到那里
			l.fail("没断过的那一遍，落点记录不可信：%v", err)
		}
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
	Loose, Stack  bool
}

// codeOf 是位置里动作和代码行的那一段，和 fault.go 的 Code 一致：裁判的位置最后挂着最近记下的是哪种事，去掉它。
func codeOf(inst, place string) string {
	if !strings.HasPrefix(inst, "judge#") || !strings.Contains(place, "<") {
		return place
	}
	return place[:strings.LastIndex(place, "<")]
}

// polling 是只看不写、早晚和次数都不定的那些，和 fault.go 里的 Polling 一致：列工作树里的文件、列会话、列格子，
// 还有记 healthy 的那几步，和问“在不在”、答话的那几步（probe.go）。写索引、写树、取副本、关格都是真的动作，按原位置杀。
func (p point) probing() bool { return strings.Contains(p.place, "<probe.go:") }

func (p point) polling() bool {
	switch p.name {
	case "git":
		return strings.HasPrefix(p.place, "git<tree.go:33<tree.go:54<")
	case "rex-ls":
		return true
	case "rex-block":
		return strings.HasPrefix(p.place, "rex-block<rex.go:90<rex.go:105<")
	}
	return strings.HasSuffix(p.place, "<healthy") || p.probing()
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
		if !l.noRun() {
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
	var merges []int                           // 每一次按合并的退出码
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
						code, out := l.ctl("merge", id)
						if code == 0 {
							l.fail("返工 %s 办完了还没点头，合并就收下了：%s", rid, out)
						}
						refused[rid] = mergeRefused(code, out)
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
					code, _ := l.ctl("merge", id)
					merges = append(merges, code)
				}
			}
		}
	}
	if !mergeAnswered(merges) { // 记进你的账的，只能是真的按出去、没被明确拒掉的那一下
		l.fail("裁判说做完了，可按合并的那几下（退出码 %v）没有一下成了，也没有半路断掉的", merges)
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
		l.poll("飞轮退了", l.noRun) // 回完话以后还有几步收尾，也在数里
	}
}

// mergeRefused 是这一下合并被挡住，是因为“还没点头”：裁判明确说没收下。
// 退出 4 也可能是交付页这会儿不可用（会话没空闲、窗格不在），那一下什么也没证明。
func mergeRefused(code int, out string) bool {
	return code == 4 && strings.Contains(out, "未收下")
}

// mergeAnswered 是按合并的那几下里有没有一下可能真的成了：答复成功的，或者半路断掉、没收到答复的
// （按的那一下被杀了、裁判没来得及回话）。全是明确被拒的、一下都没按的，就不能凭裁判说做完了替你记一笔合并。
func mergeAnswered(codes []int) bool {
	return slices.ContainsFunc(codes, func(c int) bool { return c != 4 })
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
		var plan, probes []target
		seen, left := map[string]int{}, 0
		short := map[string]bool{} // 短的那条路上问过、答过的每一处代码
		if long {
			for inst, steps := range byInstance(reference(t, door, host(), false).all) {
				for _, p := range steps {
					if p.probing() {
						short[strings.SplitN(inst, "#", 2)[0]+" "+codeOf(inst, p.place)] = true
					}
				}
			}
		}
		for _, inst := range slices.Sorted(maps.Keys(insts)) {
			for n, p := range insts[inst] {
				// 问在不在、答话的次数跟着测试自己看现状的次数变，每遍都不一样：每种进程的每一处代码只留头一次，单独排，都杀。
				// 长的那条路只排短的那条没走过的：短的已经一处一处杀过了。
				if p.probing() {
					key := strings.SplitN(inst, "#", 2)[0] + " " + codeOf(inst, p.place)
					if seen[key]++; seen[key] == 1 && !short[key] {
						probes = append(probes, target{inst, n + 1})
					} else {
						left++
					}
					continue
				}
				plan = append(plan, target{inst, n + 1})
			}
		}
		whole := len(probes) + (len(plan)+step-1)/step // 该杀几次，排之前就定了
		t.Run(door, func(t *testing.T) {
			var mu sync.Mutex
			planned, exact, earlier, loosened, first := 0, 0, 0, 0, 0
			var missed, spared []string
			t.Cleanup(func() {
				slices.Sort(missed)
				slices.Sort(spared)
				t.Logf("%s：%d 个进程实例、%d 个落点，计划杀 %d 次（每 %d 个杀一个，另加问在不在的 %d 次，同一处再来的 %d 次不排）。每次都核对过是同一个实例、同一个动作、同一处代码：杀在原位置 %d 次；同一段等待里取了靠前的一眼 %d 次；不看前一步是什么、按这个位置第几次 %d 次；这一处代码头一次走到就杀（不看裁判最近记的是哪种事）%d 次；没走到 %d 个：%s；没走到、但有专门摆出来的用例在这一处代码杀过、放过的 %d 个（最多 %d 个）：%s",
					door, len(insts), len(plan)+len(probes)+left, planned, step, len(probes), left, exact, earlier, loosened, first, len(missed), strings.Join(missed, "、"), len(spared), maxSpared, strings.Join(spared, "、"))
				if pick := flag.Lookup("test.run").Value.String(); planned != whole && strings.Count(pick, "/") < 2 && !t.Failed() {
					t.Errorf("该杀 %d 次，真去杀的只有 %d 次", whole, planned)
				}
				if planned != exact+earlier+loosened+first+len(missed)+len(spared) && !t.Failed() {
					t.Errorf("对不上：计划 %d，原位置 %d，靠前 %d，放宽 %d，头一次 %d，没走到 %d，放过 %d", planned, exact, earlier, loosened, first, len(missed), len(spared))
				}
				if len(spared) > maxSpared && !t.Failed() {
					t.Errorf("放过了 %d 个落点，多于 %d 个：摆出来的用例不能替计划兜这么多", len(spared), maxSpared)
				}
				if len(missed) > 0 && !t.Failed() {
					t.Errorf("有 %d 个落点十二遍都没走到，计划和杀到的对不上", len(missed))
				}
			})
			var picked []target
			for i := 0; i < len(plan); i += step {
				picked = append(picked, plan[i])
			}
			for _, p := range append(picked, probes...) {
				steps := insts[p.inst]
				name := steps[p.n-1].name
				t.Run(fmt.Sprintf("%s-%d-%s", p.inst, p.n, strings.ReplaceAll(name, "/", "_")), func(t *testing.T) {
					mu.Lock()
					planned++ // 真跑到这一项才算进计划：用 -run 只挑几项时，汇总照样对得上
					mu.Unlock()
					t.Parallel()
					how := killOne(t, door, steps, p.inst, p.n, func(l *lab) { l.way(long) }, long, final, ref.happened)
					what, by := fmt.Sprintf("%s 第 %d 步 %s", p.inst, p.n, steps[p.n-1].place), "" // 不从计划里减：按实例列出来，写进汇总
					if how == "" {
						t.Logf("十二遍都没走到 %s 的第 %d 个落点（%s）", p.inst, p.n, name)
						by = arrangedFor(t, door, p.inst, steps[p.n-1].place)
					}
					mu.Lock()
					defer mu.Unlock()
					switch how {
					case "first":
						first++
					case "loosened":
						loosened++
					case "earlier":
						earlier++
					case "exact":
						exact++
					default:
						if by != "" { // 这一处代码有专门摆出来的用例在那里杀过：放过，照样列出来，有上限
							spared = append(spared, what+"（"+by+"）")
						} else {
							missed = append(missed, what)
						}
					}
				})
			}
		})
	}
}

// killOne 在一块块新场地上，杀这个进程实例走到的第 n 个落点：时机差一点，走的就是另一段，没走到就换一块场地再来，最多十二遍。
// 杀到了核对结果，返回是按哪种瞄法杀到的；十二遍都没走到返回空。setup 摆好这块场地的剧本。
func killOne(t *testing.T, door string, steps []point, inst string, n int, setup func(l *lab), long bool, final, want string) string {
	t.Helper()
	for try := range 12 { // 时机差一点，走的就是另一段：没走到就换一块场地再来
		how := aimAt(steps, n)
		switch {
		case try >= 8: // 还够不着：这一处代码头一次走到就杀，不看裁判最近记下的是哪种事（那个每遍先后会差一点）
			how = aim{Place: steps[n-1].place, N: 1, Loose: true, Stack: true}
		case try >= 6:
			if how = loose(steps, n); steps[n-1].polling() {
				how.N = 1
			}
		case try >= 3 && steps[n-1].polling(): // 这一段等待里看了几眼每遍不一样，够不着就取头一眼
			how.N = 1
		}
		l := newLab(t, door, host())
		setup(l)
		l.armInstance(inst, how)
		l.persist(long)
		if !l.killed() { // 没杀到也是完整的一遍：结果和残留照样核对，再换一块场地
			l.settled()
			l.noPane()
			l.verify(expect{})
			if got := read(l.tree + "/code.txt"); got != final {
				l.fail("没杀到的这一遍，最后的代码是 %q，该是 %q", got, final)
			}
			if got := l.happened(); got != want {
				l.fail("没杀到的这一遍，该发生的事对不上：\n这一遍：%s\n没断过：%s", got, want)
			}
			continue
		}
		l.wasKilled()
		if k := l.victim(); k.Inst != inst || k.Place != steps[n-1].place && !(how.Stack && codeOf(inst, k.Place) == codeOf(inst, steps[n-1].place)) {
			l.fail("要杀的是 %s 的 %s，杀在了 %s 的 %s", inst, steps[n-1].place, k.Inst, k.Place)
		}
		l.settled()
		l.noPane()
		x := expect{hookDies: strings.HasPrefix(inst, "hook:")}
		got := l.happened()
		if l.stucks["nodoor"] && l.doorKilled() { // 门真的被杀了，照方案停下来请你说过一次话
			x.stuck = []string{"nodoor"}
			got = withoutDoorKnock(got)
		}
		l.verify(x)
		if got := read(l.tree + "/code.txt"); got != final {
			l.fail("最后的代码是 %q，没断过的是 %q", got, final)
		}
		if got != want {
			l.fail("该发生的事对不上：\n断过的：%s\n没断过：%s", got, want)
		}
		switch {
		case try >= 8:
			return "first"
		case how.Loose:
			return "loosened"
		case how != aimAt(steps, n):
			return "earlier"
		}
		return "exact"
	}
	return ""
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

// doorKilled 是凭假客户端的账看：杀的真是这一次丢掉的那扇门。别的落点报没门，是程序错了。
func (l *lab) doorKilled() bool { return doorWasKilled(l.log(), l.victim(), l.noDoorAt) }

// doorWasKilled：被杀的那个挂着等的钩子，是现在这个客户端在“没门可敲”之前挂上的最后一个；
// 它以后没有别的门再挂上、也没有哪一扇门接到过敲门；看到“没门”的时候一个等着的都没有。
// 只证明“曾经杀过一个等着的钩子”不够：先杀了早的那个、后来另一个照常接了信，那时报没门就是裁判错了。
func doorWasKilled(log []entry, k victim, noDoorAt int64) bool {
	waiting := map[int]bool{}
	var last entry   // 现在这个客户端最后挂上的那扇门
	knocked := false // 它挂上以后，有门接到过敲门
	for _, e := range log {
		if e.T > noDoorAt {
			break
		}
		switch e.Ev {
		case "open": // 换了客户端，上一个挂着的都跟着没了，没人替它们记退出
			clear(waiting)
			last, knocked = entry{}, false
		case "waiter":
			waiting[e.Pid] = true
			last, knocked = e, false
		case "waiter-exit":
			delete(waiting, e.Of)
		case "knocked":
			knocked = true
		}
	}
	return last.Pid == k.Pid && last.Born == k.Born && k.Pid != 0 && !knocked && len(waiting) == 0
}
