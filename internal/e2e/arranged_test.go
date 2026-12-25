package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// 有的落点只在时机碰巧的那一遍才走到。计划照一遍基准排，基准碰巧走了这样一条路，十二遍再来都够不着，
// 计划和杀到的就对不上。对付的办法不是放宽，是把那条路用事件摆出来、单独一个用例在那里杀：
// 整套里够不着的落点，只有落在下面这张名单上的代码位置才许放过，别处一处都不许，哪怕摆出来的用例也在那里杀过。

// unreached 是名单：哪一个动作、经过哪几句、裁判最近记下的是哪种事，和管着它的是哪几条用例。最多两处。
// 同一行代码，头一轮和后面的轮次现场不一样，所以两条都要：放过之前当场把这几条都杀一回，真杀到、都走完，才算有人管。
//
// 名单认的是一句源码，这一句在产品源码里必须正好出现一次（listProblems），每一条也只许管到一处代码（listWidth）：
// 别处又写了同样的一句、或者写成了什么都要经过的总入口，名单就不声不响地变宽了。
var unreached = []unreachedPlace{
	{"write", "func judge(", `status.Enter("收件")`, "session.step", []string{"TestKillWhileStopHookReadsEnd", "TestKillWhileLaterStopHookReadsEnd"}},
	{"rename", "func judge(", `status.Enter("收件")`, "session.step", []string{"TestKillWhileStopHookReadsEnd", "TestKillWhileLaterStopHookReadsEnd"}},
}

type unreachedPlace struct {
	name, fn, text, last string
	by                   []string
}

const maxUnreached = 2 // 名单最多几处。要加，先问定规矩的人

const listFile = "cmd/fw/judge.go" // 名单上的几句都在这个文件里

// onList 是这个落点在名单上的哪一处；不在是 -1。那一句在源码里不是正好一处，谁都不算在名单上。
func onList(inst, place string) int {
	for i, u := range unreached {
		at := lineOf(listFile, u.fn, u.text)
		if strings.HasPrefix(inst, "judge#") && strings.HasPrefix(place, u.name+"<") && strings.HasSuffix(place, "<"+u.last) &&
			len(at) == 1 && strings.Contains(place, at[0]) {
			return i
		}
	}
	return -1
}

// listProblems 是名单自己哪里不对：多于两处、没写谁管着、那一句在产品源码里不是正好出现一次。
func listProblems(list []unreachedPlace) (bad []string) {
	if len(list) > maxUnreached {
		bad = append(bad, fmt.Sprintf("名单上有 %d 处，最多 %d 处", len(list), maxUnreached))
	}
	for i, u := range list {
		where := []string{}
		for _, top := range []string{"cmd", "internal"} {
			filepath.WalkDir("../../"+top, func(path string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") && !strings.Contains(path, "/internal/e2e/") {
					for range strings.Count(read(path), u.text) {
						where = append(where, strings.TrimPrefix(path, "../../"))
					}
				}
				return nil
			})
		}
		if len(where) != 1 || where[0] != listFile || len(lineOf(listFile, u.fn, u.text)) != 1 {
			bad = append(bad, fmt.Sprintf("名单第 %d 处认的那一句 %s，该在 %s 的 %s 里正好出现一次，现在产品源码里有 %d 处 %v", i+1, u.text, listFile, strings.TrimSuffix(u.fn, "("), len(where), where))
		}
		if len(u.by) == 0 || slices.ContainsFunc(u.by, func(name string) bool {
			return !slices.ContainsFunc(arranged, func(a arrangement) bool { return a.name == name })
		}) {
			bad = append(bad, fmt.Sprintf("名单第 %d 处没写清是哪几条摆出来的用例管着：%q", i+1, u.by))
		}
	}
	return bad
}

// listWidth 是名单上的哪一条管到了不止一处代码。拿没断过的那一遍真走过的落点去数。
func listWidth(insts map[string][]point) (bad []string) {
	codes := map[int]map[string]bool{}
	for inst, steps := range insts {
		for _, p := range steps {
			if i := onList(inst, p.place); i >= 0 {
				if codes[i] == nil {
					codes[i] = map[string]bool{}
				}
				codes[i][codeOf(inst, p.place)] = true
			}
		}
	}
	for i := range unreached {
		if n := len(codes[i]); n > 1 {
			bad = append(bad, fmt.Sprintf("名单第 %d 处管到了 %d 处代码，只许一处：%v", i+1, n, slices.Sorted(maps.Keys(codes[i]))))
		}
	}
	return bad
}

// arranged 是摆出来的那几条路：名字、怎么摆、摆好以后要在哪几个落点上杀。
var arranged = []arrangement{
	{"TestKillWhileRecordingHealthy", healthyFirst, healthyTargets, span{}},
	{"TestKillWhileStopHookReadsEnd", endInHook, endInHookTargets, span{Until: "review.result"}},
	{"TestKillWhileTurnStartsDuringScan", startInScan, startInScanTargets, span{}},
	{"TestKillWhileLaterStopHookReadsEnd", endInLaterHook, endInLaterHookTargets, span{Since: "review.result"}},
}

type arrangement struct {
	name    string
	setup   func(l *lab)
	targets func(all []point) []target
	in      span // 要杀在头一轮，还是评审退回以后；空的都行
}

// target 是计划杀的一个落点：哪个进程实例的第几个（从 1 数）。
type target struct {
	inst string
	n    int
}

var arrangedRefs sync.Map // 门、host、哪条路 → 摆好以后没断过的那一遍

// 摆的时候要赶在裁判两眼之间，偶尔赶不上，走的就是平常那条路：换一块场地再摆，最多六遍，每一遍都照样核对到底。
func arrangedReference(t *testing.T, door, host, name string, setup func(l *lab), targets func(all []point) []target) *ref {
	t.Helper()
	v, _ := arrangedRefs.LoadOrStore(fmt.Sprint(door, host, name), new(ref))
	r := v.(*ref)
	r.once.Do(func() {
		for try := 1; try <= 6; try++ {
			l := newLab(t, door, host)
			l.write(l.home+"/writes.log", "")
			setup(l)
			l.persist(false)
			var err error
			if r.all, err = points(l.home); err != nil {
				l.fail("摆好以后没断过的那一遍，落点记录不可信：%v", err)
			}
			l.settled()
			l.verify(expect{})
			r.happened = l.happened()
			if len(targets(r.all)) > 0 {
				return
			}
			t.Logf("%s：第 %d 遍没摆成，没走到要杀的那几步", door, try)
		}
	})
	if len(r.all) == 0 {
		t.Fatal("摆好以后没断过的那一遍没走完，数不出落点")
	}
	return r
}

var spares sync.Map // 门、host、名单上哪一处 → 管着它的那几条当场杀过没有

type spare struct {
	once sync.Once
	ok   bool
}

// sparedBy 是凭什么放过这个落点：在名单上，管着它的那几条用例又当场都在这一处真杀到、走完了。不能放过就是空。
func sparedBy(t *testing.T, door, inst, place string) string {
	t.Helper()
	i := onList(inst, place)
	if i < 0 {
		return ""
	}
	v, _ := spares.LoadOrStore(fmt.Sprint(door, host(), i), new(spare))
	s := v.(*spare)
	s.once.Do(func() { // 哪一条杀不到、走不完，这里就失败了，ok 还是假
		for _, name := range unreached[i].by {
			if !killedAt(t, door, name, func(inst, place string) bool { return onList(inst, place) == i }) {
				return
			}
		}
		s.ok = true
	})
	if !s.ok {
		return ""
	}
	return strings.Join(unreached[i].by, "、") + " 刚在这一处杀过"
}

// killedAt 让一条摆出来的用例在挑中的那几个落点上各杀一次。一个也没挑中、有一个没杀到，都不算。
func killedAt(t *testing.T, door, name string, pick func(inst, place string) bool) bool {
	t.Helper()
	a := arranged[slices.IndexFunc(arranged, func(a arrangement) bool { return a.name == name })]
	ref := arrangedReference(t, door, host(), a.name, a.setup, a.targets)
	insts, n := byInstance(ref.all), 0
	for _, p := range a.targets(ref.all) {
		if !pick(p.inst, insts[p.inst][p.n-1].place) {
			continue
		}
		if n++; !killArrangedOnce(t, door, a, ref, p) {
			return false
		}
	}
	return n > 0
}

// killArrangedOnce 杀摆出来的一个落点。要杀在同一处代码、同一种局面（裁判最近记下的是哪种事）上，摆的是头一轮还是后面的轮次，
// 就要杀在那里。没杀到、杀偏了，都换一块场地再来。
func killArrangedOnce(t *testing.T, door string, a arrangement, ref *ref, p target) bool {
	t.Helper()
	var in *lab
	setup := func(l *lab) { in = l; a.setup(l) }
	steps := byInstance(ref.all)[p.inst]
	for range 3 {
		how, _ := killOne(t, door, steps, p.inst, p.n, setup, false, "乙", ref.happened, true, a.in)
		if how == "" {
			return false
		}
		if why := missedTheSpot(how, p.inst, steps[p.n-1].place, in.victim()); why != "" {
			t.Logf("%s，再来", why)
			continue
		}
		if later := killedAfterReview(in); a.in.Since != "" && !later || a.in.Until != "" && later {
			in.fail("只在 %+v 这一段里数的，却杀在了别的那一轮", a.in)
		}
		return true
	}
	return false
}

// missedTheSpot 是这一杀为什么不算杀在要的那一处；算就是空。凭强杀自己留下的那张记录看，不凭瞄的是哪儿：
// 同一行代码，裁判刚记完“开始”和刚记完“停下”是两种局面，杀在前一种上，后一种照样没人验过。
func missedTheSpot(how, inst, place string, k victim) string {
	switch {
	case how == "first":
		return fmt.Sprintf("只是这一处代码头一次走到就杀（%s），不算", k.Place)
	case k.Inst != inst || k.Place != place:
		return fmt.Sprintf("要杀的是 %s 的 %s，杀在了 %s 的 %s，不算", inst, place, k.Inst, k.Place)
	}
	return ""
}

// killedAfterReview：裁判被杀的时候，头一轮评审的结果记下了没有。比的是那一笔的时刻和强杀记录写下的时刻。
func killedAfterReview(l *lab) bool {
	i, err := os.Stat(l.home + "/killed")
	l.ok(err)
	for _, line := range strings.Split(read(l.home+"/tasks/"+l.task+"/events.jsonl"), "\n") {
		var e struct {
			Kind string
			At   int64
		}
		if json.Unmarshal([]byte(line), &e) == nil && e.Kind == "review.result" {
			return e.At < i.ModTime().UnixMilli()
		}
	}
	return false
}

// healthyFirst 摆出来：客户端活过了启动期、裁判还没记它就绪，裁判下一眼看客户端时才记“就绪”。
// 头一封信先不干，等事件里有了“就绪”才干；其余和 oneReturn 一样。
func healthyFirst(l *lab) {
	l.book("turn", rule{"when": "start 1", "code": "甲", "hold": "就绪以后"}, rule{"when": "fix 意见1", "code": "乙"})
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
	events, gate := l.home+"/tasks/"+l.task+"/events.jsonl", l.dev+"/go/就绪以后"
	stop := make(chan struct{})
	l.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			if strings.Contains(read(events), `"kind":"healthy"`) {
				os.MkdirAll(filepath.Dir(gate), 0o700)
				os.WriteFile(gate, nil, 0o600)
				return
			}
		}
	}()
}

// healthyTargets 是裁判记“就绪”以后、记下一件事以前的那些落点，每一处代码只留头一次。
func healthyTargets(all []point) (out []target) {
	insts := byInstance(all)
	seen := map[string]bool{}
	for _, inst := range slices.Sorted(maps.Keys(insts)) {
		if !strings.HasPrefix(inst, "judge#") {
			continue
		}
		for n, p := range insts[inst] {
			key := codeOf(inst, p.place)
			if strings.HasSuffix(p.place, "<healthy") && !p.probing() && !seen[key] {
				seen[key] = true
				out = append(out, target{inst, n + 1})
			}
		}
	}
	return out
}

// 交回前连跑五遍的第五遍：基准那一遍碰巧在这条路上，十二遍都没够着。这里摆出来，在记“就绪”的每一处代码上各杀一次。
func TestKillWhileRecordingHealthy(t *testing.T) { killArranged(t, 0) }

// 量 Rex 1.0.1 基准的那一遍（codex，judge#1 第 129 步）：记录里的“结束”和停下的钩子一起到了，裁判先收信，
// “结束”就是在收停下的钩子时读到、记下的，不是平常那一眼。和 Rex 无关，只看谁先到。
func TestKillWhileStopHookReadsEnd(t *testing.T) { killArranged(t, 1) }

// 量预览版基准的那一遍（codex，judge#1 第 695 步）：裁判一眼里读两遍记录，扫代码以前一遍、以后一遍。
// 正扫着，新的一轮开始了，开始的钩子还没到：“开始”是第二遍读到、记下的。同样只看谁先到。
func TestKillWhileTurnStartsDuringScan(t *testing.T) { killArranged(t, 2) }

// 长路强杀 claude 那一遍没够着的四个落点都在后面的轮次里：评审退回以后那一轮，停下的钩子也落在两眼之间。
// 现在就是绿的，防退步：改坏表里挑落点不分轮次，要它红。
func TestKillWhileLaterStopHookReadsEnd(t *testing.T) { killArranged(t, 3) }

func killArranged(t *testing.T, which int) {
	t.Parallel()
	a := arranged[which]
	if a.name != t.Name() {
		t.Fatalf("名字对不上：表里是 %s", a.name) // 放过的时候点的是这个名字
	}
	for _, door := range []string{"claude", "codex"} {
		ref := arrangedReference(t, door, host(), a.name, a.setup, a.targets)
		targets := a.targets(ref.all)
		if len(targets) == 0 {
			t.Fatalf("%s：摆好了，要杀的那几步一步也没走到：摆法失效了", door)
		}
		insts := byInstance(ref.all)
		t.Run(door, func(t *testing.T) {
			for _, p := range targets {
				steps := insts[p.inst]
				t.Run(fmt.Sprintf("%s-%d-%s", p.inst, p.n, strings.ReplaceAll(steps[p.n-1].name, "/", "_")), func(t *testing.T) {
					t.Parallel()
					if !killArrangedOnce(t, door, a, ref, p) {
						t.Errorf("摆好了，还是没在要的那一轮杀到 %s 的第 %d 个落点（%s）", p.inst, p.n, steps[p.n-1].place)
					}
				})
			}
		})
	}
}

// endInHook 摆在头一轮，endInLaterHook 摆在评审退回以后那一轮。
func endInHook(l *lab)      { stopBetweenLooks(l, 1) }
func endInLaterHook(l *lab) { stopBetweenLooks(l, 2) }

const betweenLooks = 4000 // 毫秒。停住裁判的那一会儿要短过它：机器忙的时候一两秒是常事

// stopBetweenLooks 摆出来：这一轮干完活，回执和“结束”先不写；把裁判停住，再放它写完、去投停下的信；
// 信到了收件夹，再让裁判接着走：它醒来先收信，收信时才读到“结束”。
func stopBetweenLooks(l *lab, turn int) {
	rules := []rule{{"when": "start 1", "code": "甲"}, {"when": "fix 意见1", "code": "乙"}}
	rules[turn-1]["linger"] = "裁判停住以后"
	l.book("turn", rules...)
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
	// 裁判多半睡着，停住的就是两眼之间。醒来还没到下一眼，才走得到名单上那两处：隔得长一些，停住的那一会儿用不完
	l.spec["ms"] = map[string]int{"poll": betweenLooks, "grace": 500, "lost": 700, "hook": 5000}
	dir, gate := l.home+"/tasks/"+l.task, l.dev+"/go/裁判停住以后"
	stop := make(chan struct{})
	l.Cleanup(func() { close(stop) })
	until := func(f func() bool) bool {
		for !f() {
			select {
			case <-stop:
				return false
			case <-time.After(5 * time.Millisecond):
			}
		}
		return true
	}
	go func() { // 不在测试的协程里：不许调会让测试失败的那些
		release := func() { os.MkdirAll(filepath.Dir(gate), 0o700); os.WriteFile(gate, nil, 0o600) }
		if !until(func() bool {
			return strings.Contains(read(l.dev+"/log.jsonl"), "裁判停住以后") && strings.Count(read(dir+"/events.jsonl"), `"kind":"hook.start"`) >= turn
		}) {
			return
		}
		defer release()
		// 刚记下“开始”的那一眼还没看完：这时停住它，它醒来先读记录，不是先收信。等流水静下来再停。
		size, since := 0, time.Now()
		if !until(func() bool {
			if n := len(read(dir + "/events.jsonl")); n != size {
				size, since = n, time.Now()
			}
			return time.Since(since) >= 250*time.Millisecond
		}) {
			return
		}
		var judge struct {
			Pid  int   `json:"pid"`
			Born int64 `json:"born"`
		}
		json.Unmarshal([]byte(read(dir+"/judge.json")), &judge)
		if judge.Pid <= 0 || judge.Born == 0 || born(judge.Pid) != judge.Born {
			return
		}
		unix.Kill(judge.Pid, unix.SIGSTOP)
		defer func() {
			if born(judge.Pid) == judge.Born {
				unix.Kill(judge.Pid, unix.SIGCONT)
			}
		}()
		release()
		end := time.Now().Add(10 * time.Second)
		until(func() bool {
			mail, _ := filepath.Glob(dir + "/in/*.json")
			return time.Now().After(end) || slices.ContainsFunc(mail, func(p string) bool { return strings.Contains(read(p), `"Op":"stop"`) })
		})
	}()
}

// 停下的钩子在两眼之间到了，收完还没到下一眼：裁判换到“收件”，写自己的登记。平常那条路是收完就看，走不到这里
// （`b738d758` 上逐点强杀 claude 那一遍，十二遍没够着的就是这两步）。
func endInHookTargets(all []point) []target      { return stopTargets(all, false) }
func endInLaterHookTargets(all []point) []target { return stopTargets(all, true) }

func stopTargets(all []point, later bool) []target {
	seen := false
	all = slices.Clone(all)
	for i, p := range all { // 只要那一轮的：评审的结果记下以前，还是以后。号还得照原来的数，不能把别的拿掉
		if seen = seen || strings.HasSuffix(p.place, "<review.result"); seen != later {
			all[i].place = "不算"
		}
	}
	// 停下的钩子和它带进来的那几行一起记成一笔：记的时候前一笔是这一轮的开始，记完就是 hook.stop。
	record := lineOf("cmd/fw/judge.go", "func (j *runner) receiveHookItem(", "j.record(kind, d)")
	var before, after []point
	for _, p := range all { // 号还得照原来的数，不能把别的拿掉
		b, a := p, p
		if !strings.HasSuffix(p.place, "<hook.start") && !strings.HasSuffix(p.place, "<transcript.start") {
			b.place += "<不算"
		}
		if !strings.HasSuffix(p.place, "<hook.stop") {
			a.place += "<不算"
		}
		before, after = append(before, b), append(after, a)
	}
	out := through(before, record, lineOf("cmd/fw/events.go", "func (j *runner) record(", "task.Append(task.JSON(e))"))
	out = append(out, through(after, record)...)
	// 结了一轮，收完这一批再记一笔“看过一眼”，才回到“收件”。
	rare := through(all, lineOf(listFile, unreached[0].fn, unreached[0].text), []string{"<" + unreached[0].last})
	if len(rare) < len(unreached) { // 名单上的没走全，就是没摆成，再摆一遍
		return nil
	}
	return append(out, rare...)
}

// startInScan 摆出来：返工那一封敲到了，“开始”先不写。git 换成替身：裁判扫代码、要列文件的时候放行，
// 等“开始”写进记录才真的去列；开始的钩子等裁判记下“开始”才去投信。
func startInScan(l *lab) {
	l.book("turn", rule{"when": "start 1", "code": "甲"}, rule{"when": "fix 意见1", "code": "乙"})
	l.book("review", rule{"when": "甲|", "open": []string{"意见1"}})
	l.book("turn-hooks", rule{"when": "-", "times": 1}, rule{"when": "-", "times": 1, "before": "扫代码时", "began": "记下开始以后"})
	real, err := exec.LookPath("git")
	l.ok(err)
	l.ok(os.MkdirAll(l.dir+"/bin", 0o700))
	l.ok(os.MkdirAll(l.dev+"/go", 0o700))
	l.ok(os.WriteFile(l.dir+"/bin/git", []byte(fmt.Sprintf(`#!/bin/sh
case " $* " in *" ls-files "*)
	if grep -q '"name":"扫代码时"' '%[1]s/log.jsonl' 2>/dev/null && mkdir '%[1]s/scanned' 2>/dev/null; then
		: > '%[1]s/go/扫代码时'
		i=0; until grep -q '"name":"记下开始以后"' '%[1]s/log.jsonl' || [ $i -ge 500 ]; do i=$((i+1)); sleep 0.02; done
	fi;;
esac
exec '%[2]s' "$@"
`, l.dev, real)), 0o700))
	stop := make(chan struct{})
	l.Cleanup(func() { close(stop) })
	events, gate := l.home+"/tasks/"+l.task+"/events.jsonl", l.dev+"/go/记下开始以后"
	go func() {
		for strings.Count(read(events), `"kind":"transcript.start"`)+strings.Count(read(events), `"kind":"hook.start"`) < 2 {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		os.WriteFile(gate, nil, 0o600)
	}()
}

func startInScanTargets(all []point) []target {
	return through(all, lineOf("cmd/fw/judge.go", "func (j *runner) poll(", `if !j.look("对话记录", readChat) || s.Turn != "" {`),
		lineOf("cmd/fw/turn.go", "func (j *runner) applyChatLines(", "j.record(kind, d)"))
}

// lineOf 从现在的源码里找这一句在第几行，位置里就是这样写的；找不到返回空。
func lineOf(file, fn, text string) (out []string) {
	in := false
	for i, line := range strings.Split(read("../../"+file), "\n") {
		in = in && line != "}" || strings.HasPrefix(line, fn)
		if in && strings.TrimSpace(line) == text {
			out = append(out, fmt.Sprintf("<%s:%d<", filepath.Base(file), i+1))
		}
	}
	return out
}

// through 是裁判经过这几句的落点，每一处代码只留头一次。
func through(all []point, frames ...[]string) (out []target) {
	missed := func(place string) bool { // 哪一句都要经过；同样的一句在函数里写了几处，经过哪一处都算
		return slices.ContainsFunc(frames, func(lines []string) bool {
			return !slices.ContainsFunc(lines, func(f string) bool { return strings.Contains(place, f) })
		})
	}
	insts, seen := byInstance(all), map[string]bool{}
	for _, inst := range slices.Sorted(maps.Keys(insts)) {
		for n, p := range insts[inst] {
			key := codeOf(inst, p.place)
			if !strings.HasPrefix(inst, "judge#") || p.probing() || seen[key] || missed(p.place) {
				continue
			}
			seen[key] = true
			out = append(out, target{inst, n + 1})
		}
	}
	return out
}

// 放过的规矩只认名单：最多两处，每一处管着它的用例都真摆得到那里；别的落点，哪怕摆出来的用例也杀过，一处都不能沾光。
// 问的都是没断过的那几遍真走过的落点，一个编出来的位置也没有。
// 现在就是绿的，防退步：改坏表里名单多一处、名单外也放过、名单写成总入口，三样都要它红。
func TestOnlyTheListIsSpared(t *testing.T) {
	t.Parallel()
	if bad := listProblems(unreached); len(bad) > 0 {
		t.Fatal(strings.Join(bad, "；"))
	}
	yes, no, killed, near, listed := 0, 0, 0, 0, map[int]target{}
	place := map[int]string{}
	for _, a := range arranged {
		ref := arrangedReference(t, "claude", host(), a.name, a.setup, a.targets)
		insts, on := byInstance(ref.all), map[int]bool{}
		if wide := listWidth(insts); len(wide) > 0 {
			t.Fatal(strings.Join(wide, "；"))
		}
		codes := map[string]bool{} // 名单上那几处的代码
		for _, p := range a.targets(ref.all) {
			at := insts[p.inst][p.n-1].place
			if i := onList(p.inst, at); i >= 0 {
				on[i], listed[i], place[i], codes[codeOf(p.inst, at)] = true, p, at, true
				continue
			}
			killed++ // 摆出来的用例在这里杀过，可它不在名单上
			if by := sparedBy(t, "claude", p.inst, at); by != "" {
				t.Errorf("%s 不在名单上，只是摆出来的用例（%s）也在这里杀过，就放过了：%s", at, a.name, by)
			}
		}
		for i, u := range unreached {
			if slices.Contains(u.by, a.name) && !on[i] {
				t.Errorf("名单上第 %d 处（%s）说有 %s 管着，它一次也没走到那里", i+1, u.name, a.name)
			}
		}
		for inst, steps := range insts {
			for _, q := range steps {
				if onList(inst, q.place) >= 0 {
					yes++
					continue
				}
				no++
				if codes[codeOf(inst, q.place)] {
					near++ // 同一处代码，裁判最近记下的是别的事
				}
				if sparedBy(t, "claude", inst, q.place) != "" {
					t.Errorf("%s 的 %s 不在名单上，也放过了", inst, q.place)
				}
			}
		}
	}
	if yes == 0 || killed == 0 || near == 0 || no < 100*yes {
		t.Fatalf("没摆成：名单上的 %d 个，不在名单上的 %d 个，其中摆出来杀过的 %d 个、同一处代码别的局面 %d 个", yes, no, killed, near)
	}
	for i, u := range unreached {
		by := sparedBy(t, "claude", listed[i].inst, place[i])
		if slices.ContainsFunc(u.by, func(name string) bool { return !strings.Contains(by, name) }) {
			t.Errorf("%s 在名单上，管着它的用例也走得到，却没放过：%q", place[i], by)
		}
	}
	t.Logf("%d 个落点在名单上，其余 %d 个都不放过：其中 %d 个摆出来的用例也杀过，%d 个是同一处代码、别的局面", yes, no, killed, near)
}

// 当场杀的那一回，算不算数只看杀到了哪儿：同一行代码、别的局面，别的进程，“头一次走到就杀”，都不算。
func TestKillMustHitTheListedSpot(t *testing.T) {
	at := lineOf(listFile, unreached[0].fn, unreached[0].text)
	if len(at) != 1 {
		t.Fatalf("名单上那一句在 %s 里有 %d 处", listFile, len(at))
	}
	spot := func(last string) string { return unreached[0].name + "<task.go:1" + at[0] + last }
	want := spot(unreached[0].last)
	for _, c := range []struct {
		what, how string
		k         victim
		ok        bool
	}{
		{"正杀在那里", "loosened", victim{Inst: "judge#1", Place: want}, true},
		{"同一行代码，刚收完的是开始的钩子", "first", victim{Inst: "judge#1", Place: spot("hook.start")}, false},
		{"同上，没说是头一次", "exact", victim{Inst: "judge#1", Place: spot("hook.start")}, false},
		{"头一次走到就杀，碰巧也是那种局面", "first", victim{Inst: "judge#1", Place: want}, false},
		{"第二个裁判", "exact", victim{Inst: "judge#2", Place: want}, false},
		{"没留下杀的是谁", "exact", victim{}, false},
	} {
		if why := missedTheSpot(c.how, "judge#1", want, c.k); (why == "") != c.ok {
			t.Errorf("%s：算不算该是 %v，说的是 %q", c.what, c.ok, why)
		}
	}
}

// 名单自己不对，一开头就要说：多一处、没写谁管着、那一句源码里没有、有好几处。
func TestListProblemsAreSaid(t *testing.T) {
	good := unreached[0]
	with := func(f func(u *unreachedPlace)) []unreachedPlace { u := good; f(&u); return []unreachedPlace{u} }
	for _, c := range []struct {
		what, say string
		list      []unreachedPlace
	}{
		{"好的", "", []unreachedPlace{good}},
		{"多一处", "最多 2 处", []unreachedPlace{good, good, good}},
		{"没写谁管着", "没写清", with(func(u *unreachedPlace) { u.by = nil })},
		{"管着它的用例没有这个名字", "没写清", with(func(u *unreachedPlace) { u.by = []string{"TestNoSuch"} })},
		{"源码里没有这一句", "有 0 处", with(func(u *unreachedPlace) { u.text = `status.Enter("没有这一句")` })},
		{"源码里不止一句", "正好出现一次", with(func(u *unreachedPlace) { u.text = `status.Enter("轮询")` })},
		{"在别的函数里", "正好出现一次", with(func(u *unreachedPlace) { u.fn = "func (j *runner) poll(" })},
	} {
		if got := strings.Join(listProblems(c.list), "；"); (got == "") != (c.say == "") || !strings.Contains(got, c.say) {
			t.Errorf("%s：该说到 %q，说的是 %q", c.what, c.say, got)
		}
	}
}
