package main

import (
	"bufio"
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/hook"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// testdata/fuzz.py 的随机客户端拿真的程序再查一遍：查的还是那几件（误放、说不清来由的拦着、攒着办和当场办不一样、最后按的暂停没停住），外加定好的几串，
// 裁判换成管道这一头的。落盘、时钟、检查和评审这些的替身，和 outer_test.go 的对拍用同一套。
// 每样串数：FW_FUZZ，默认三百；验收时每样至少几千，1,500 串以上还有哪一查一串都没查到，就算没过。

// The five CI shards use the same settings to schedule the individual
// subtests without reducing the number of sequences per setting.
//
//go:embed testdata/session_sets.json
var sessionSets []byte

func TestSessionFuzzesTheProgram(t *testing.T) {
	var fuzzFlags []string
	if err := json.Unmarshal(sessionSets, &fuzzFlags); err != nil || len(fuzzFlags) < 13 {
		t.Fatalf("incomplete session matrix: %v", err)
	}
	runs := 300
	if v := os.Getenv("FW_FUZZ"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			t.Fatalf("FW_FUZZ 要正整数，给的是 %q", v)
		}
		runs = n
	}
	bin := outerBuild(t, fuzzReady())
	for _, flags := range fuzzFlags {
		t.Run("设置 "+flags, func(t *testing.T) {
			t.Parallel()
			c := exec.Command(bin, "-test.run=^TestFuzzPart$", "-test.v", "-test.timeout=120m")
			c.Env = append(os.Environ(), fmt.Sprintf("FW_FUZZ_PART=%d %s", runs, flags))
			out, err := c.CombinedOutput()
			said := strings.TrimSpace(string(out))
			if t.Log(said); err != nil || !strings.Contains(said, "--- PASS: TestFuzzPart") || !strings.Contains(said, "不该有的 0 串") {
				t.Errorf("程序和规矩不一样，或者没走完：%v", err)
			}
		})
	}
}

// fuzzSeams 是随机检验要拨得动的三样：往回找一轮最多翻多少字节，醒着才走的那个钟（毫秒），和出生时刻连同开机编号。程序里要各有一行一字不差的原文，全程序只用它。
var fuzzSeams = [][3]string{
	{"../../internal/task/task.go", "func ChatBack() int64 { return 64 << 20 }", `func ChatBack() int64 {
	if n, err := strconv.ParseInt(os.Getenv("FW_OUTER_BACK"), 10, 64); err == nil {
		return n
	}
	return 64 << 20
}`},
	{"../../internal/task/task.go", "func Awake() int64 {", `func Awake() int64 {
	n, _ := strconv.ParseInt(os.Getenv("FW_OUTER_AWAKE"), 10, 64)
	// The model advances simulated uptime explicitly. CI scheduling
	// and process startup must not silently add extra simulated ticks.
	return 100000000 + n
}

func awake() int64 {`},
	{"../../internal/task/task.go", "func Stamp() (int64, string) {", `func Stamp() (int64, string) {
	n, _ := strconv.ParseInt(os.Getenv("FW_OUTER_ZERO"), 10, 64)
	born, boot := stamp()
	return born - n, boot + os.Getenv("FW_OUTER_BOOTS")
}

func stamp() (int64, string) {`},
}

// fuzzBoot 是给 fuzz.py 看的一次开机有多长：它要一个只往大走的数，先比第几次开机，再比那次开机以后走了多久。
const fuzzBoot = 100_000_000_000_000_000

// fuzzReady 是程序里已经有了的那几样。还没有的先不换，碰到的那一串自己会说。
func fuzzReady() (seams [][3]string) {
	for _, s := range fuzzSeams {
		if fuzzHas(s) {
			seams = append(seams, s)
		}
	}
	return seams
}

func fuzzHas(s [3]string) bool {
	b, err := os.ReadFile(s[0])
	task.Must(err)
	return strings.Count(string(b), s[1]) == 1
}

// fuzzLine 是对话记录里一行垫到多长，字节。
const fuzzLine = 512

// fuzzAsk 是 fuzz.py 问的一句。
type fuzzAsk struct {
	Do, Begin, Op, Kind, What, How, SID string
	No                                  *int
	Now, Fail, Away                     bool
	X                                   json.RawMessage
	Seen                                []string
	Lines                               [][]json.RawMessage
	Born                                int64
	K                                   struct {
		SID, Path, ID, Lack, Src string
		Seat                     []int // 说话的客户端是第几代、哪个启动号
		Born, Length             int64
		Alive, Quota             bool
		Knock                    []int
	}
}

type fuzzJudge struct {
	*outerWorld
	zero    int64 // fuzz.py 自己排的次序从 zero 数起
	away    bool
	letters map[int]gate.Letter
	gens    []task.Generation
	sids    map[string]bool
	pressed int
	asks    int
	holds   []string // 你按过的“先停下”
}

// The pipe process is reused, but different sequences share no boot
// history. Reset both the sender and the task.Stamp overlay before the
// first event so late messages still retain their boot within a sequence.
func resetFuzzClock() {
	stampLast, stampZero, stampBoots = 0, 0, 0
	task.Must(os.Unsetenv("FW_OUTER_ZERO"))
	task.Must(os.Unsetenv("FW_OUTER_BOOTS"))
}

func fuzzNew(t *testing.T, begin string) *fuzzJudge {
	resetFuzzClock()
	os.Unsetenv("FW_OUTER_BACK") // 上一串改过的上限、拨过的钟都不留给这一串
	os.Unsetenv("FW_OUTER_AWAKE")
	j := outerJudge(t)
	o := &outerWorld{j: j, next: "s1", proofs: map[string]string{}, slow: map[string]bool{}, ready: map[string]*result{}, rids: map[int]string{}, started: map[string]bool{}}
	outer = o
	o.pass(0)
	f := &fuzzJudge{outerWorld: o, letters: map[int]gate.Letter{}, sids: map[string]bool{"s1": true}}
	f.look()
	if f.see(); begin != "new" { // page 摆着交付页；fail 没过一次、又在查，再没过就换启动号
		f.first(1)
		if f.check(begin == "fail"); begin == "fail" {
			f.first(2)
		} else {
			for range 5 {
				if f.checking() {
					f.check(false)
				}
			}
			f.pass(task.QuietWait().Milliseconds()) // 早就安静满了，和 fuzz.py 的 calm 一样
			f.look()
		}
	}
	f.zero = f.now()
	return f
}

// first 是开头好好的一轮：开始、写完、停下，信办完。
func (f *fuzzJudge) first(n int) {
	l := *f.j.Gate.Letter
	f.hook("start", n, "s1", "s1", nil, "", hook.Note(&l), "", f.now(), f.size("s1"), true, false, "")
	f.receive()
	f.outerWorld.line("start", n, map[string]string{"prompt": hook.Note(&l)})
	f.code++
	f.receipt()
	f.hook("stop", n, "s1", "s1", nil, "", "", "", f.now(), f.size("s1"), true, false, "")
	f.receive()
	f.outerWorld.line("end", n, map[string]string{"how": "done"})
	f.look()
	f.see()
}

func (f *fuzzJudge) check(fail bool) {
	fails := []issue{}
	if fail {
		fails = append(fails, issue{"k1", "没过"})
	}
	if f.ready["check"] = &(result{Fails: fails}); !fail {
		f.ready["review"] = &result{Open: []issue{}}
	}
	f.look()
}

func (f *fuzzJudge) size(sid string) int64 {
	if i, err := os.Stat(chatFile(sid)); err == nil {
		return i.Size()
	}
	return 0
}

// chatFile 是一份对话记录在盘上的名字。撤回过一轮的，fuzz.py 给会话号后面加一撇。
func chatFile(path string) string { return task.Dir + "chat-" + path }

func (f *fuzzJudge) hook(op string, no int, sid, path string, seat []int, lack, prompt, src string, born, length int64, alive, quota bool, id string) {
	me := proc.Self()
	m := task.Message{Op: op, Launch: f.j.Gate.Launch, SeatGen: f.j.Seats["dev"].Gen, PID: me.PID, Session: sid, Path: chatFile(path), Prompt: prompt,
		HookPID: 99999999, HookBorn: me.Born + born%fuzzBoot - f.zero%fuzzBoot}
	if len(seat) == 2 {
		m.SeatGen, m.Launch = f.gens[seat[0]-1], seat[1]
	}
	if no > 0 {
		m.Turn = fmt.Sprint(no)
	}
	if op == "start" && alive {
		m.HookPID = me.PID
	}
	if quota {
		m.Error = "quota"
	}
	if m = outerLack(m, lack); lack == "session" {
		m.Session = ""
	} else if lack == "path" {
		m.Path = ""
	}
	all := fields(m, map[string]any{})
	at, boot := stampOf(born)
	all["Born"], all["Boot"], all["ChatSize"] = at, boot, length
	if lack == "size" || lack == "path" {
		delete(all, "ChatSize")
	}
	if key := map[string]string{"born": "Born", "boot": "Boot"}[lack]; key != "" {
		delete(all, key)
	}
	if op == "session" {
		all["source"] = src
	}
	if id == "" {
		id = "own" + task.Num(no) + op
	}
	// 重投模拟的是没删掉、又读到的同一份原件。还没收时，不能用
	// 已退出的副本改写原件的进程号。收走后再出现，仍交给裁判去重。
	in := task.Dir + "in/" + id + ".json"
	if _, err := os.Stat(in); !os.IsNotExist(err) {
		task.Must(err)
		return
	}
	task.Save(in, all) // 不走 saveIn：它会把故意少写的那一样补上
}

func (f *fuzzJudge) checking() bool { return f.j.Stage == "check" || f.j.Stage == "review" }

func (f *fuzzJudge) pass(ms int64) { f.awakePass(ms) }

// 模型的 changed 是看满三次的观察。换会话时才发现的旧记录变化也需要走完三眼，
// 各隔一秒。直接对拍第一眼会把尚未得出结论的警告和模型第三眼的停混为一谈。
func (f *fuzzJudge) look() bool {
	settled := f.outerWorld.look()
	for i := 1; i < readLimit && !f.j.Stuck && f.j.issues["对话记录"].lastChange != 0; i++ {
		f.pass(1100)
		settled = f.outerWorld.look() && settled
	}
	return settled
}

func (f *fuzzJudge) glance() {
	if !f.away {
		f.look()
	}
}

// said 是这一下的答复：收下没有。还没答的，是 nil。
func (f *fuzzJudge) said(name string) any {
	var why string
	if !task.Read(task.Dir+"out/"+name, &why) {
		return nil
	}
	return why == ""
}

// press 是你按的一下。裁判不在就先放着。
func (f *fuzzJudge) press(op string, born int64, a ...string) any {
	f.pressed++
	name := fmt.Sprintf("p%06d.json", f.pressed)
	at, boot := stampOf(born)
	all := map[string]any{"Op": op, "Args": a, "Born": at, "Boot": boot}
	saveIn(task.Dir+"in/"+name, all)
	if !f.away {
		f.receive()
	}
	return f.said(name)
}

// number 给攒着没办的约定编号：你按的时候看得见前面几份，号照按下的先后，不照放进收件夹的先后。
func (f *fuzzJudge) number() {
	type waiting struct {
		path string
		all  map[string]any
		born int64
	}
	var list []waiting
	for _, path := range task.Files("in") {
		var m task.Message
		w := waiting{path: path, all: map[string]any{}}
		if task.Read(path, &m) && m.Op == "contract" && task.Read(path, &w.all) {
			w.born = m.Born
			list = append(list, w)
		}
	}
	slices.SortFunc(list, func(a, b waiting) int { return cmp.Compare(a.born, b.born) })
	for i, w := range list {
		w.all["Args"] = []string{task.Num(f.j.Gate.Contract + 1 + i), "新约定"}
		task.Save(w.path, w.all)
	}
}

// now 是 fuzz.py 看见的钟，stampOf 把它拆回那时的钟和那次开机的编号。
func (f *fuzzJudge) now() int64 {
	tick := stampNow()
	boots := int64(stampBoots)
	if tick <= 0 || tick >= fuzzBoot || boots < 0 || boots > (math.MaxInt64-tick)/fuzzBoot {
		panic("模拟开机编号和时间超出了随机客户端的时间戳范围")
	}
	return boots*fuzzBoot + tick
}

func stampOf(at int64) (int64, string) {
	was := stampBoots
	defer func() { stampBoots = was }()
	stampBoots = int(at / fuzzBoot)
	return at % fuzzBoot, stampBoot()
}

func (f *fuzzJudge) when(born int64) int64 {
	if born < 1_000_000 { // split 自己排的次序
		return f.zero + born
	}
	return born
}

func (f *fuzzJudge) do(a fuzzAsk) (did any) {
	j, no := f.j, 0
	if a.No != nil {
		no = *a.No
	}
	wait := "0"
	if j.Gate.Wait != nil {
		wait = task.Num(j.Gate.Wait.ID)
	}
	if a.Do == "act" { // 按下的时候眼前是哪一页，不是送到的时候
		wait = task.Num(no)
	}
	switch a.Do {
	case "post":
		prompt := "随便聊聊"
		if len(a.K.Knock) == 2 {
			l := f.letters[a.K.Knock[0]]
			l.Knock = a.K.Knock[1]
			prompt = hook.Note(&l)
		}
		if a.Op != "start" {
			prompt = ""
		}
		path := cmp.Or(a.K.Path, a.K.SID)
		f.sids[path] = true
		f.hook(a.Op, no, a.K.SID, path, a.K.Seat, a.K.Lack, prompt, a.K.Src, f.when(a.K.Born), a.K.Length, a.K.Alive, a.K.Quota, a.K.ID)
		if a.Now {
			f.receive()
			f.look()
		}
	case "line":
		f.sids[a.SID] = true
		w, err := os.OpenFile(chatFile(a.SID), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		task.Must(err)
		_, err = w.WriteString(f.row(a.Kind, no, a.X))
		task.Must(err)
		task.Must(w.Close())
	case "rewrite": // 这份记录整份换了内容，看过三眼，每两眼至少隔一秒
		var all strings.Builder
		for _, l := range a.Lines {
			var kind string
			var n int
			task.Must(json.Unmarshal(l[0], &kind))
			json.Unmarshal(l[1], &n) // 一轮中间的行没有轮号
			all.WriteString(f.row(kind, n, l[2]))
		}
		w, err := os.OpenFile(chatFile(a.SID), os.O_TRUNC|os.O_WRONLY, 0o600)
		task.Must(err)
		_, err = w.WriteString(all.String())
		task.Must(err)
		task.Must(w.Close())
		for range 3 {
			f.glance()
			f.pass(1100)
		}
	case "look":
		f.look()
	case "receive": // 只收，还没看：模型那头刚结过一轮这件事，到看一眼才翻篇
		seq, only := j.Seq, len(task.Files("in")) > 0
		f.receive()
		if only { // 收件夹里只有暂停的那一眼不读记录，下一眼才读
			f.receive()
		}
		if fuzzLooked(seq) {
			f.j.Just = true
		}
	case "tick": // 看一眼，隔一秒（或者不到一秒）再看一眼
		var secs float64
		task.Must(json.Unmarshal(a.X, &secs))
		f.look()
		f.pass(int64(secs*1000) + 100) // 多出来的是走这一步自己花的
		f.look()
	case "passing": // 裁判不在，钟照走
		var secs float64
		task.Must(json.Unmarshal(a.X, &secs))
		f.pass(int64(secs * 1000))
	case "over":
		f.pass(task.GraceWait().Milliseconds() + 1)
		f.look()
	case "code":
		f.code++
	case "receipt":
		f.receipt()
	case "check":
		f.check(a.Fail)
		if a.Now && f.j.Stage == "review" { // 检查过了，评审有意见
			f.ready["review"] = &result{Open: []issue{{"p1", "意见"}}}
			f.look()
		}
	case "act":
		switch a.What {
		case "merge":
			did = f.press("merge", f.when(a.Born), wait)
		case "rework":
			did = f.press("rework", f.when(a.Born), wait, "再改改")
		case "ack":
			for rid := range j.Gate.Rework {
				did = f.press("ack", f.when(a.Born), wait, rid)
			}
		}
		f.glance()
	case "pause":
		f.press("pause", a.Born)
	case "resume":
		f.press("resume", f.when(a.Born), a.Seen...)
	case "human":
		away := f.away
		f.away = true
		switch a.What {
		case "press":
			f.press("resume", f.when(a.Born))
		case "pause":
			f.press("pause", f.when(a.Born))
		case "freed":
			f.press("quota", f.when(a.Born), "back")
		case "out":
			f.press("quota", f.when(a.Born), "out")
		default:
			f.press("contract", f.when(a.Born), "", "新约定")
			f.number()
		}
		f.away = away
	case "question":
		f.asks++
		q := task.Request{ID: "q" + task.Num(f.asks), Contract: j.Gate.Contract, Question: a.What, Options: []struct{ Key, Kind, Text, Effect string }{{Key: "hold", Kind: "hold", Text: "先停下"}}}
		if path := f.box() + "question.json"; a.Fail {
			task.Put(path, []byte(`{"id":"半份`), 0o600)
		} else {
			task.Save(path, q)
		}
	case "mend":
		task.Must(os.RemoveAll(f.box() + "question.json"))
		f.glance()
	case "dispute":
		f.asks++
		d := task.Request{ID: "d" + task.Num(f.asks), Contract: j.Gate.Contract, Issue: append(slices.Clone(j.Gate.Open), "p1")[0], Evidence: "证据" + task.Num(f.asks)}
		f.proofs[d.Evidence], f.slow[d.Evidence] = "成立", false
		task.Save(f.box()+"dispute.json", d)
	case "reply":
		f.ready["appeal"] = &result{Kept: &a.Now}
		f.look()
	case "answer":
		f.press("answer", f.now(), wait, a.How)
		name := fmt.Sprintf("p%06d.json", f.pressed)
		if did = name; a.How == "hold" {
			f.holds = append(f.holds, name)
		}
		f.glance()
	case "limit": // 往回最多翻 no 行。每一行都垫到一样长，折得成字节
		if !fuzzHas(fuzzSeams[0]) {
			panic("程序里还没有往回翻的上限：" + fuzzSeams[0][1])
		}
		var lines float64 // 带半行的，是上限落在一行中间
		task.Must(json.Unmarshal(a.X, &lines))
		task.Must(os.Setenv("FW_OUTER_BACK", strconv.Itoa(int(lines*fuzzLine))))
	case "sleep": // 合着盖子过了一小时，打开看一眼：醒着的钟没走
		if !fuzzHas(fuzzSeams[1]) {
			panic("程序里还没有醒着才走的钟：" + fuzzSeams[1][1])
		}
		f.outerWorld.pass(3_600_000)
		stampLast += 3_600_000_000_000
		f.look()
	case "reborn": // 裁判没了又起来，照流水重放
		f.reborn()
		f.look()
	case "reboot": // 电脑重启：钟从头走，等着的钩子、客户端、裁判都没了，收件夹里的还在
		if !fuzzHas(fuzzSeams[2]) {
			panic("程序里还没有出生时刻和开机编号这一处：" + fuzzSeams[2][1])
		}
		for _, path := range task.Files("in") {
			all := map[string]any{}
			if task.Read(path, &all) && all["HookPID"] != nil {
				all["HookPID"] = 99999999
				task.Save(path, all)
			}
		}
		stampReboot()
		f.reborn()
		f.exited()
	case "unstick":
		f.press("decide", f.now(), wait, a.How)
		f.glance()
	case "money": // 你说额度用完了、恢复了
		f.press("quota", f.when(a.Born), map[bool]string{true: "out", false: "back"}[a.Now])
		f.glance()
	case "exited": // 客户端没了，裁判自己再开一格，接回原来的会话
		f.exited()
	case "next":
		f.next = a.SID
	case "moved":
		f.session = a.SID
	case "gone":
		f.away = a.Away
	case "now":
		did = f.now()
	default:
		panic("不认得 " + a.Do)
	}
	return did
}

// row 是对话记录里的一行，每一行都垫到一样长。
func (f *fuzzJudge) row(kind string, no int, x json.RawMessage) string {
	rest := map[string]string{"prompt": "随便聊聊"}
	var knock []int
	if kind == "end" {
		var how string
		task.Must(json.Unmarshal(x, &how))
		rest = map[string]string{"how": how}
	} else if json.Unmarshal(x, &knock); len(knock) == 2 {
		l := f.letters[knock[0]]
		l.Knock = knock[1]
		rest["prompt"] = hook.Note(&l)
	}
	if rest["type"], rest["turn"] = kind, fmt.Sprint(no); kind == "more" { // 一轮中间的一行，没写是哪一轮的
		rest = map[string]string{"type": "more"}
	}
	text := strings.ReplaceAll(string(task.JSON(rest)), "\n", "")
	rest["pad"] = strings.Repeat("_", max(0, fuzzLine-len(text)-10)) // 10：,"pad":"" 是 9 个字，加上换行
	return strings.ReplaceAll(string(task.JSON(rest)), "\n", "") + "\n"
}

func (f *fuzzJudge) reborn() {
	h := f.j.h
	if f.j = replay(true); f.j != nil {
		f.j.h = h
		f.j.record("restart", facts{})
	}
}

func (f *fuzzJudge) exited() {
	c := proc.ClientAt("dev", f.j.Gate.Launch)
	c.PID, c.Born = 99999999, 1
	task.Save(hook.Path("dev", f.j.Gate.Launch), c)
	f.session = f.j.Thread
	f.look()
}

// see 是裁判现在的样子，fuzz.py 只看这些。
func (f *fuzzJudge) see() map[string]any {
	j := f.j
	g := j.Gate
	j.publish()
	var shown struct {
		HookAsked []string
		Unread    any // 交付页摆着时开发又写了、还没读的：是哪几份
	}
	task.Must(task.ReadJSON(task.Dir+"state.json", &shown))
	if gen := j.Seats["dev"].Gen; !slices.Contains(f.gens, gen) {
		f.gens = append(f.gens, gen)
	}
	v := map[string]any{"launch": g.Launch, "gen": len(f.gens), "done": g.Done, "checking": f.checking(), "asked": slices.Contains(j.Held, "hook"),
		"paused": g.Paused, "quota": g.Quota, "seen": append([]string{}, shown.HookAsked...), "session": j.Session, "sid": j.Thread, "mailed": g.Letter != nil}
	acts, lens, said := len(g.Rework), map[string]int64{}, map[string]any{}
	if g.Done {
		acts++
	}
	for _, k := range g.Rework {
		if k != nil {
			acts++
		}
	}
	for _, name := range f.holds {
		said[name] = f.said(name)
	}
	v["reworks"], v["contract"], v["opens"], v["said"], v["away"], v["shown"] = len(g.Rework), g.Contract, len(g.Open) > 0, said, f.away, ""
	if g.Wait != nil && g.Wait.Kind == "question" {
		v["shown"] = j.Question.Question
	}
	// 同样是读不明停着（read），看点名的是哪一个文件：题和申诉读不懂，还是对话记录变了。别的来由一样都不认，停着就是毛病
	read := slices.Contains(j.Held, "read")
	v["torn"] = read && (strings.Contains(j.Problem, "question.json") || strings.Contains(j.Problem, "dispute.json"))
	v["odd"] = read && strings.Contains(j.Problem, "chat-")
	v["reading"] = strings.TrimPrefix(cmp.Or(j.Transcript, chatFile(j.Thread)), chatFile(""))
	unread, skipped := []string{}, []string{}
	for _, name := range []string{"question", "dispute"} {
		if strings.Contains(fmt.Sprint(shown.Unread), name+".json") {
			unread = append(unread, name)
		}
		if g.Done && fuzzLogged("unread", name+".json") {
			skipped = append(skipped, name)
		}
	}
	state, err := os.ReadFile(task.Dir + "state.json")
	task.Must(err)
	// 认整句：现状里别的话也会叫人“再说一句”
	v["unread"], v["skipped"], v["hint"] = unread, skipped, strings.Contains(string(state), "这一轮停没停已经看不出来")
	for path := range f.sids {
		lens[path] = f.size(path)
	}
	v["acts"], v["lens"], v["wait"], v["turn"], v["knock"] = acts, lens, nil, nil, nil
	if g.Wait != nil {
		v["wait"] = []any{g.Wait.Kind, g.Wait.ID}
	}
	if n, err := strconv.Atoi(j.Turn); err == nil {
		v["turn"] = []any{j.Thread, n}
	}
	letter := []any{}
	if l := g.Letter; l != nil {
		f.letters[l.ID] = *l
		if letter = []any{l.ID, l.State, l.Tries, l.Lost}; l.State == "knocked" {
			v["knock"] = []int{l.ID, l.Knock}
		}
	}
	v["state"] = map[string]any{"会话": j.Thread, "轮": j.Turn, "忙闲": j.Session, "提醒": j.HookProblem, "停着": j.Held, "信": letter, "额度": g.Quota, "约定": g.Contract}
	return v
}

// fuzzLooked 这一号以后，收的时候有没有翻过篇。
func fuzzLooked(seq int) bool {
	for l := range bytes.Lines(task.Events(false)) {
		var e event
		if task.Must(json.Unmarshal(l, &e)); e.Seq > seq && e.Data.Session != nil && e.Data.Session.Event.Kind == "look" {
			return true
		}
	}
	return false
}

// fuzzLogged 流水里有没有记过这一种，说的是这一份。
func fuzzLogged(kind, name string) bool {
	for l := range bytes.Lines(task.Events(false)) {
		var e event
		if task.Must(json.Unmarshal(l, &e)); e.Kind == kind && bytes.Contains(l, []byte(name)) {
			return true
		}
	}
	return false
}

func fuzzTry(fn func()) (why string) {
	defer func() {
		if e := recover(); e != nil {
			why = fmt.Sprint(e)
		}
	}()
	fn()
	return ""
}

// Each pipe request for a new case starts an unrelated task. The 93rd
// simulated reboot used to overflow the timestamp sent to the client.
func checkFuzzClock(t *testing.T) {
	t.Helper()
	for range 93 {
		stampReboot()
	}
	// A prior case can also advance stampLast while the machine sleeps.
	stampLast = stampZero + 3_600_000_000_000
	f := fuzzNew(t, "page")
	before := f.now()
	born, boot := stampOf(before)
	at, live := task.Stamp()
	if before <= 0 || born <= 0 || boot != live || at < born || stampBoots != 0 || stampZero != 0 {
		t.Fatal("上一串的开机次数或钟带进了新任务")
	}
	f.do(fuzzAsk{Do: "pause", Born: before})
	if !f.j.Gate.Paused {
		t.Fatal("新任务没有收下暂停")
	}
	f.do(fuzzAsk{Do: "resume", Born: f.now()})
	if f.j.Gate.Paused {
		t.Fatal("新任务没有收下继续")
	}
	f.do(fuzzAsk{Do: "reboot"})
	after := f.now()
	next, current := stampOf(after)
	old, previous := stampOf(before)
	at, live = task.Stamp()
	if after <= before || next <= 0 || current == previous || previous != boot || old != born || current != live || at < next {
		t.Fatal("同一串重启前后的请求失去了原时间或开机编号")
	}
}

func TestFuzzPart(t *testing.T) {
	runs, flags, ok := strings.Cut(os.Getenv("FW_FUZZ_PART"), " ")
	if !ok {
		t.Skip("由 TestSessionFuzzesTheProgram 来叫")
	}
	if flags == "cases" {
		checkFuzzClock(t)
	}
	c := exec.Command("python3", "-B", "testdata/fuzz.py", "0", runs, flags, "pipe")
	var said strings.Builder
	c.Stderr = &said
	in, err := c.StdinPipe()
	task.Must(err)
	out, err := c.StdoutPipe()
	task.Must(err)
	task.Must(c.Start())
	defer func() { c.Process.Kill(); c.Wait() }()
	var f *fuzzJudge
	for lines := bufio.NewReader(out); ; {
		line, err := lines.ReadBytes('\n')
		if err == io.EOF {
			break
		}
		task.Must(err)
		var a fuzzAsk
		task.Must(json.Unmarshal(line, &a))
		var v map[string]any
		if why := fuzzTry(func() {
			var did any
			if a.Do == "new" {
				f = fuzzNew(t, a.Begin)
			} else {
				did = f.do(a)
			}
			v = f.see()
			v["did"] = did
		}); why != "" { // 裁判不肯读、不肯办，也是毛病
			v = map[string]any{"why": why}
		}
		b, err := json.Marshal(v)
		task.Must(err)
		_, err = in.Write(append(b, '\n'))
		task.Must(err)
	}
	if err := c.Wait(); err != nil {
		t.Errorf("fuzz.py：%v", err)
	}
	t.Log("\n" + said.String())
}
