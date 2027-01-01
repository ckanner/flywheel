// fake 是测试用的假客户端和假检查，不叫任何模型。
//
//	fake client --lab <目录> --door <claude 或 codex> …   后面的参数和 docs/files.md 写的一样
//	fake job <check、review、verify 或 appeal> --lab <目录>
//	fake busy --lab <目录>   上面两种自己起的：一直不停地起子进程
//
// 它只照剧本做事，并把真的发生过什么一行一行记进 <目录>/log.jsonl。核对的人只看这份记录，
// 不看飞轮自己怎么说。
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Rule 是剧本里的一条。When 对得上、Times 没用完（0 是不限次数）的第一条生效。
// 按“信里有什么”“代码是什么”来对，不按第几次，所以中间断过、重来过，结果也一样。
type Rule struct {
	When  string `json:"when"`
	Times int    `json:"times"`
	Hold  string `json:"hold"` // 等 <目录>/go/<名字> 出现才往下走
	// 客户端
	Do     string   `json:"do"`     // done explain table silent question dispute esc quota crash
	Code   string   `json:"code"`   // 把代码改成这样。空的不改
	Issue  string   `json:"issue"`  // 申诉哪一条
	Linger string   `json:"linger"` // 改完代码、还没交回执，停在这里等 <目录>/go/<名字>
	Hooks  []string `json:"hooks"`  // drop-start drop-stop dup-start dup-stop late-stop stop-first slow-start
	Poll   string   `json:"poll"`   // 逐点重试：等裁判真正轮询一次
	Scan   string   `json:"scan"`   // 逐点重试：先让裁判开始查工作树
	Before string   `json:"before"` // 只在 turn-hooks 里用：敲门收到了，记录里还没写开始，停在这里等 <目录>/go/<名字>
	Began  string   `json:"began"`  // 只在 turn-hooks 里用：记录里写了开始，开始的钩子还没叫，停在这里等 <目录>/go/<名字>
	Filed  string   `json:"filed"`  // 回执写好了、记录里也写了结束，停下的钩子还没叫，停在这里等 <目录>/go/<名字>
	// 检查
	Fails   []string          `json:"fails"`
	Open    []string          `json:"open"`
	Proof   string            `json:"proof"`
	Kept    bool              `json:"kept"`
	Garbage string            `json:"garbage"` // 写不合格的结果：half 是半截，empty 是格式对、该有的没有
	Child   bool              `json:"child"`
	Busy    string            `json:"busy"`  // 一直不停地起子进程，真的测试程序就是这样。self 是检查自己起，child 是它留下的后台程序在起
	Noise   int               `json:"noise"` // 往标准输出打这么多字节
	Bulk    int               `json:"bulk"`  // 往结果目录里写这么大一个普通文件
	Texts   map[string]string `json:"texts"` // 检查、评审每一条的说明，没写就是“<编号>的说明”
	// 客户端：这一轮顺手起一个后台的，一直活着（MCP、开着的服务、跑着的测试都是这样）
	Spawn bool     `json:"spawn"`
	Shell []string `json:"shell"` // 客户端里敲的一条命令，起了就不管。它说的话留在 <目录>/shell.out
}

var lab string

// 信、回执、问题、申诉放在工作树的哪儿。
const mail = ".fw/mail/"

func check(err error) {
	if err != nil {
		note("broken", map[string]any{"error": err.Error()})
		fmt.Fprintln(os.Stderr, "fake:", err)
		os.Exit(70)
	}
}

func born(pid int) int64 {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k.Proc.P_pid != int32(pid) {
		return 0
	}
	return k.Proc.P_starttime.Nano()
}

var noteLock sync.Mutex

func note(ev string, more map[string]any) {
	noteLock.Lock()
	defer noteLock.Unlock()
	line := map[string]any{"t": time.Now().UnixNano(), "ev": ev, "pid": os.Getpid(), "born": born(os.Getpid())}
	if role := os.Getenv("FW_SEAT"); role != "" { // 哪一格记的：开发还是规划
		line["role"] = role
	}
	for k, v := range more {
		line[k] = v
	}
	b, _ := json.Marshal(line)
	f, err := os.OpenFile(filepath.Join(lab, "log.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.Write(append(b, '\n')) // 一次写完，几个进程一起写也不会串行
		err = errors.Join(err, f.Close())
	}
	if err != nil { // 流水记不下来，核对就不可信：大声说，以退出码告诉起它的人
		fmt.Fprintln(os.Stderr, "fake: 流水写不进去：", err)
		os.Exit(71)
	}
}

// rule 取剧本里该用的那一条。用过几次记在盘上，换了进程接着数。
func rule(book, text string) Rule {
	var rules []Rule
	if b, err := os.ReadFile(filepath.Join(lab, book+".json")); err == nil {
		check(json.Unmarshal(b, &rules))
	}
	f, err := os.OpenFile(filepath.Join(lab, "used.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	check(err)
	defer f.Close()
	check(unix.Flock(int(f.Fd()), unix.LOCK_EX))
	used := map[string]int{}
	path := filepath.Join(lab, "used.json")
	if b, err := os.ReadFile(path); err == nil {
		check(json.Unmarshal(b, &used))
	}
	for i, r := range rules {
		id := fmt.Sprintf("%s#%d", book, i)
		if strings.Contains(text, r.When) && (r.Times == 0 || used[id] < r.Times) {
			used[id]++
			b, _ := json.Marshal(used)
			put(path, b)
			return r
		}
	}
	return Rule{}
}

func put(path string, b []byte) {
	check(os.MkdirAll(filepath.Dir(path), 0o700))
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	check(os.WriteFile(tmp, b, 0o600))
	check(os.Rename(tmp, path))
}

func hold(name string) {
	if name == "" {
		return
	}
	note("holding", map[string]any{"name": name})
	for {
		if _, err := os.Stat(filepath.Join(lab, "go", name)); err == nil {
			note("released", map[string]any{"name": name})
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// leaked 是不该带进来的环境变量：Rex 的、终端状态的、外面终端里的密钥配置
func leaked() (names []string) {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "REX") || name == "OSC7577_TOKEN" || name == "AWS_PROFILE" {
			names = append(names, name)
		}
	}
	return names
}

// group 是自己在哪个进程组、组长什么时候出生的：测试在外面照这个去看，停掉以后组里还有没有人。
func group() (pgid int, leaderBorn int64) { pgid = syscall.Getpgrp(); return pgid, born(pgid) }

// busy 在后台不停地起子进程，最多同时留 4 个，多了收掉最老的。每个自己也一直在起：真的测试程序就是这样，
// 编译器又起编译器。所以只要漏了一个，它就接着生下去，光收一两遍收不干净。
// 每个自己活二十秒，漏了也不会一直留着。
func busy(ready *os.File) {
	var live []*exec.Cmd
	for n := 0; ; n++ {
		c := exec.Command("/bin/sh", "-c", `end=$((SECONDS+20)); while [ $SECONDS -lt $end ]; do /usr/bin/true & /usr/bin/true; done`)
		if c.Start() != nil {
			time.Sleep(time.Millisecond)
			continue
		}
		if n == 3 {
			pgid, leader := group()
			note("busy", map[string]any{"pgid": pgid, "leader_born": leader})
			if ready != nil {
				ready.Write([]byte{1})
				ready.Close()
			}
		}
		if live = append(live, c); len(live) > 4 {
			live[0].Process.Kill()
			live[0].Wait()
			live = live[1:]
		}
	}
}

// busyChild 起一个后台程序，由它不停地起子进程。等它真忙起来才返回。
func busyChild() {
	self, err := os.Executable()
	check(err)
	ready, w, err := os.Pipe()
	check(err)
	c := exec.Command(self, "busy", "--lab", lab)
	c.ExtraFiles = []*os.File{w}
	check(c.Start())
	w.Close()
	note("child", map[string]any{"pid": c.Process.Pid, "born": born(c.Process.Pid)})
	ready.Read(make([]byte, 1))
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func read(path string) string { b, _ := os.ReadFile(path); return string(b) }
func newID() string           { b := make([]byte, 8); rand.Read(b); return hex.EncodeToString(b) }

// alone 抢一把只有自己该拿的锁，抢不到就记下来：同时有两个。
func alone(name, bad string) *os.File {
	f, err := os.OpenFile(filepath.Join(lab, name), os.O_CREATE|os.O_RDWR, 0o600)
	check(err)
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		note(bad, nil)
	}
	return f
}

func main() {
	args := os.Args[1:]
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "fake client|job …")
		os.Exit(64)
	}
	kind := args[0]
	door, rest := "", []string{}
	for i := 1; i < len(args); i++ {
		switch {
		case args[i] == "--lab" && i+1 < len(args):
			lab, i = args[i+1], i+1
		case args[i] == "--door" && i+1 < len(args):
			door, i = args[i+1], i+1
		default:
			rest = append(rest, args[i])
		}
	}
	if kind == "busy" { // 从第 3 号文件告诉起它的人：忙起来了
		signal.Ignore(syscall.SIGHUP, syscall.SIGTERM) // 不理挂断：关掉窗格也带不走它
		unix.CloseOnExec(3)
		busy(os.NewFile(3, "ready"))
	}
	if kind == "job" {
		job(rest[0])
		return
	}
	client(door, rest)
}

// ---- 检查、评审、核对证据、问申诉 ----

// Give a particular turn or worker one opportunity to run past a real
// judge poll. Only the external script waits. Its content stays unchanged.
func waitForPoll(kind string) {
	if _, err := os.Stat(filepath.Join(lab, "observe.json")); err != nil {
		return
	}
	path := rule("observe", kind).Poll
	if path == "" {
		return
	}
	check(os.WriteFile(path, nil, 0600))
	defer os.Remove(path)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), "killed")); !os.IsNotExist(err) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	note("poll-timeout", nil)
}

func job(kind string) {
	code, cases := read("code.txt"), read(os.Getenv("FW_CASES"))
	seen := map[string]any{"kind": kind, "code": code, "cases": cases, "tree": os.Getenv("FW_TREE"), "segment": os.Getenv("FW_SEGMENT"),
		"contract": os.Getenv("FW_CONTRACT"), "issue": os.Getenv("FW_ISSUE"), "out": os.Getenv("FW_OUT"), "leaked": leaked()}
	seen["pgid"], seen["leader_born"] = group()
	note("job", seen)
	defer alone("job.lock", "second-job").Close()
	text := code + "|" + cases + "|段" + os.Getenv("FW_SEGMENT") + "|" + os.Getenv("FW_ISSUE")
	waitForPoll(kind)
	r := rule(kind, text)
	if r.Child { // 检查自己又起了一个，收的时候也要收掉
		c := exec.Command("sleep", "600")
		c.Stdout, c.Stderr = os.Stdout, os.Stderr // 真的后台服务会一直拿着检查的输出，不能因此等不到检查结束
		check(c.Start())
		pgid, _ := syscall.Getpgid(c.Process.Pid) // 取证：它该和起它的检查在同一个进程组
		note("child", map[string]any{"pid": c.Process.Pid, "born": born(c.Process.Pid), "pgid": pgid, "parent_pgid": syscall.Getpgrp()})
	}
	switch r.Busy {
	case "self":
		go busy(nil)
	case "child":
		busyChild()
		time.Sleep(time.Duration(time.Now().UnixNano()/1000%10000) * time.Microsecond) // 不要老赶在同一个时候收工
	}
	if r.Noise > 0 { // 真的测试程序话很多，错误通常在最后
		w := bufio.NewWriter(os.Stdout)
		fmt.Fprintln(w, "第一行")
		for line := strings.Repeat("吵", 333) + "\n"; r.Noise > 0; r.Noise -= len(line) {
			w.WriteString(line)
		}
		fmt.Fprintln(w, "最后一行")
		check(w.Flush())
	}
	if r.Bulk > 0 { // 覆盖率、编译产物、录像，检查写出几百兆文件很平常
		path := filepath.Join(os.Getenv("FW_OUT"), "bulk.bin")
		check(os.WriteFile(path, make([]byte, r.Bulk), 0o600))
		info, err := os.Stat(path)
		check(err)
		note("bulk", map[string]any{"size": info.Size()})
	}
	hold(r.Hold)
	if read("code.txt") != code || read(os.Getenv("FW_CASES")) != cases {
		note("broken", map[string]any{"error": "查到一半，副本被改了"})
	}
	list := func(ids []string) []map[string]string {
		out := []map[string]string{}
		for _, id := range ids {
			text := id + "的说明"
			if t, ok := r.Texts[id]; ok {
				text = t
			}
			out = append(out, map[string]string{"id": id, "text": text})
		}
		return out
	}
	var v any
	switch kind {
	case "check":
		v = map[string]any{"fails": list(r.Fails)}
	case "review":
		v = map[string]any{"open": list(r.Open)}
	case "verify":
		if r.Proof == "" {
			r.Proof = "成立"
		}
		v = map[string]any{"proof": r.Proof}
	case "appeal":
		v = map[string]any{"kept": r.Kept}
	}
	b, _ := json.Marshal(v)
	if r.Garbage != "" {
		b = []byte(map[string]string{"half": `{"fails": [`, "empty": `{}`}[r.Garbage])
	}
	put(filepath.Join(os.Getenv("FW_OUT"), "result.json"), b)
	hold(r.Linger) // 结果写好了，人还没走：这时候被停掉，结果就是一份完整的旧结果
	seen["fails"], seen["open"], seen["garbage"], seen["kept"] = r.Fails, r.Open, r.Garbage, r.Kept
	note("result", seen)
}

// ---- 客户端 ----

type say struct {
	Text   string `json:"text"`
	Code   string `json:"code"` // 这一轮顺手把代码改成这样
	Hold   string `json:"hold"`
	Linger string `json:"linger"`
	Esc    bool   `json:"esc"`
	Do     string `json:"do"` // dispute：聊着聊着又交一份申诉
	Issue  string `json:"issue"`
}

type hook struct {
	Command     string `json:"command"`
	AsyncRewake bool   `json:"asyncRewake"`
}

type session struct {
	door, id, transcript string
	hooks                map[string][]struct {
		Hooks []hook `json:"hooks"`
	}
	in       chan say
	contract int // 手上最近一封信写的约定版本
}

func client(door string, args []string) {
	if door == "codex" && len(args) > 0 && args[0] == "queue" {
		queue(args[1:])
		return
	}
	s := &session{door: door, in: make(chan say, 100)}
	var settings, words string
	resumed, die, dieStarted, forks := false, false, false, false
	var dieLate time.Duration
	for i := 0; i < len(args); i++ {
		next := func() string { i++; return args[i] }
		switch {
		case args[i] == "--session-id":
			s.id = next()
		case args[i] == "--resume", door == "codex" && args[i] == "resume" && i == 0:
			s.id, resumed = next(), true
		case args[i] == "--settings":
			settings = next()
		case args[i] == "--die":
			die = true
		case args[i] == "--die-late": // 起来以后过这么久才崩：机器忙时初始化拖得长
			d, err := time.ParseDuration(next())
			check(err)
			dieLate = d
		case args[i] == "--die-started":
			dieStarted = true
		case args[i] == "--busy":
			forks = true
		case strings.HasPrefix(args[i], "-"):
			check(fmt.Errorf("不认识的参数 %s", args[i]))
		default:
			words = args[i]
		}
	}
	if door == "codex" {
		settings = filepath.Join(os.Getenv("CODEX_HOME"), "hooks.json")
		if s.id == "" {
			s.id = "thread-" + newID()
		}
	}
	b, err := os.ReadFile(settings)
	check(err)
	var conf struct{ Hooks json.RawMessage }
	check(json.Unmarshal(b, &conf))
	check(json.Unmarshal(conf.Hooks, &s.hooks))
	s.transcript = filepath.Join(lab, "transcript-"+s.id+".jsonl")
	pgid, leader := group()
	note("open", map[string]any{"pgid": pgid, "leader_born": leader, "session": s.id, "resumed": resumed, "words": words, "leaked": leaked(), "launch": os.Getenv("FW_LAUNCH"), "role": os.Getenv("FW_SEAT"),
		"history": exists(s.transcript)}) // 续开的，原来那个会话的对话记录得在
	if _, err := os.Stat(s.transcript); os.IsNotExist(err) {
		put(s.transcript, nil) // 新开的会话一开始就有它的记录，哪怕一句话还没说
	}
	if dieLate > 0 {
		time.Sleep(dieLate)
		note("died", nil)
		os.Exit(3)
	}
	if die {
		note("died", nil) // 一起来就退：命令写错了、续不上、登录失效都是这样
		os.Exit(3)
	}
	// 同一个工作树，同一种角色，同时只能有一个。锁放在场地上，开发和规划各一把，两边的流水最后合起来核对
	defer alone("../writer-"+os.Getenv("FW_SEAT")+".lock", "second-writer").Close()
	stop := make(chan os.Signal, 4)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	go func() {
		sig := <-stop
		note("exit", map[string]any{"signal": sig.String()})
		os.Exit(0)
	}()
	if forks {
		busyChild()
	}
	s.fire("SessionStart", map[string]any{}, "")
	if dieStarted { // 续开时自己接着跑上次没跑完的那一轮，刚报了“开始”就崩
		s.fire("UserPromptSubmit", map[string]any{"prompt": "接着上次没跑完的"}, newID())
		note("died", nil)
		os.Exit(3)
	}
	if words != "" {
		s.in <- say{Text: words}
	}
	go s.typed()
	go s.mail()
	fmt.Println("假客户端", door, s.id)
	for m := range s.in {
		s.turn(m)
	}
}

// typed 是你在窗格里打的字：按了回车才算一句。没按回车的半句话留在输入框里。
func (s *session) typed() {
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		if in.Text() != "" {
			s.in <- say{Text: in.Text()}
		}
	}
}

// mail 看测试替你说的话（say/），和 codex 排队的敲门（queue/）。
func (s *session) mail() {
	for {
		for _, dir := range []string{"say", "queue-" + s.id} {
			files, _ := filepath.Glob(filepath.Join(lab, dir, "*.json"))
			sort.Strings(files)
			for _, f := range files {
				var m say
				b, err := os.ReadFile(f)
				if err != nil || json.Unmarshal(b, &m) != nil {
					continue
				}
				os.Remove(f)
				if dir == "say" {
					s.in <- m
				} else {
					s.knocked(m.Text)
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// knocked 是一次敲门到了客户端门口。剧本 knock.json 可以让它丢掉，或者晚到。
func (s *session) knocked(text string) {
	r := rule("knock", text)
	note("knocked", map[string]any{"text": text, "do": r.Do, "hold": r.Hold})
	if r.Do == "lose" {
		return
	}
	go func() {
		hold(r.Hold)
		s.in <- say{Text: text}
	}()
}

func queue(args []string) {
	var thread, message string
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "--thread":
			thread = args[i+1]
		case "--message":
			message = args[i+1]
		}
	}
	if thread == "" || message == "" || os.Getenv("CODEX_HOME") == "" {
		check(fmt.Errorf("queue 缺参数：%v", args))
	}
	pgid, leader := group()
	note("queue", map[string]any{"pgid": pgid, "leader_born": leader}) // 它也在飞轮起的一组里，也要收干净
	// 排队的命令自己卡住：消息还没进队列。测试放了 queue-hang 就停在这里，等它拿走
	for {
		if _, err := os.Stat(lab + "/queue-hang"); err != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	b, _ := json.Marshal(say{Text: message})
	put(filepath.Join(lab, "queue-"+thread, fmt.Sprintf("%d.json", time.Now().UnixNano())), b)
}

// fire 叫钩子。平常的等它退出才往下走；挂着等的放到后台，以 2 退出就是被叫醒。
// fireSlowly 叫起钩子，内容先扣着。前面垫的空白比管道装得下的多：写得完，就是它已经起来、在读了，出生的时刻早定了。
// 返回的那个把内容给它，等它办完。挂着等的那种没有先后可摆，到那时再叫。
func (s *session) fireSlowly(event string, more map[string]any, turn string) func() {
	var wait []func()
	for _, group := range s.hooks[event] {
		for _, h := range group.Hooks {
			if h.AsyncRewake {
				wait = append(wait, func() { s.fireOne(h, event, s.body(event, more, turn)) })
				continue
			}
			c := exec.Command("sh", "-c", h.Command)
			in, err := c.StdinPipe()
			check(err)
			check(c.Start())
			_, err = in.Write(bytes.Repeat([]byte(" "), 1<<20))
			check(err)
			wait = append(wait, func() {
				in.Write(s.body(event, more, turn))
				in.Close()
				if err := c.Wait(); err != nil {
					note("hook-failed", map[string]any{"event": event, "error": err.Error()})
				}
			})
		}
	}
	return func() {
		for _, f := range wait {
			f()
		}
	}
}

func (s *session) body(event string, more map[string]any, turn string) []byte {
	body := map[string]any{"hook_event_name": event, "session_id": s.id, "transcript_path": s.transcript, "cwd": func() string { d, _ := os.Getwd(); return d }()}
	if turn != "" {
		body[map[string]string{"claude": "prompt_id", "codex": "turn_id"}[s.door]] = turn
	}
	for k, v := range more {
		body[k] = v
	}
	in, _ := json.Marshal(body)
	return in
}

func (s *session) fire(event string, more map[string]any, turn string) {
	for _, group := range s.hooks[event] {
		for _, h := range group.Hooks {
			s.fireOne(h, event, s.body(event, more, turn))
		}
	}
}

func (s *session) fireOne(h hook, event string, in []byte) {
	c := exec.Command("sh", "-c", h.Command)
	c.Stdin = bytes.NewReader(in)
	var errs bytes.Buffer
	c.Stderr = &errs
	if !h.AsyncRewake {
		start := time.Now()
		if err := c.Run(); err != nil {
			note("hook-failed", map[string]any{"event": event, "error": err.Error(), "stderr": errs.String()})
		}
		if d := time.Since(start); d > 5*time.Second {
			note("hook-slow", map[string]any{"event": event, "ms": d.Milliseconds()})
		}
		return
	}
	if s.door != "claude" {
		note("hook-failed", map[string]any{"event": event, "error": "codex 没有挂着等的钩子"})
		return
	}
	check(c.Start())
	pid := c.Process.Pid
	note("waiter", map[string]any{"pid": pid, "born": born(pid)})
	go func() {
		c.Wait()
		note("waiter-exit", map[string]any{"of": pid, "exit": c.ProcessState.ExitCode(), "stderr": errs.String()})
		if c.ProcessState.ExitCode() == 2 {
			s.knocked(strings.TrimSpace(errs.String()))
		}
	}()
}

func (s *session) record(line map[string]any) {
	b, _ := json.Marshal(line)
	f, err := os.OpenFile(s.transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	check(err)
	f.Write(append(b, '\n'))
	f.Close()
}

var noteLine = regexp.MustCompile(`^\[飞轮 (\S+)-(\d+)-(\w+)\] `)
var itemLine = regexp.MustCompile(`(?m)^- (start|fix|ruled|answer|contract|word|rework) (\S+?)：(.*(?:\n  .*)*)$`)

// Only a replay of a late first line supplies this trace. A missing scan
// must not block the client or count as an interruption.
func waitForScan(path string) {
	for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); {
		for line := range strings.SplitSeq(read(path), "\n") {
			if strings.HasPrefix(line, "judge judge#1 ") && strings.Contains(line, " git git<tree.go:") && strings.HasSuffix(line, "<hook.session") {
				note("saw-scan", nil)
				return
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	note("scan-timeout", nil)
}

func (s *session) turn(m say) {
	id := newID()
	knock := noteLine.FindStringSubmatch(m.Text)
	do := Rule{Do: "chat", Code: m.Code, Hold: m.Hold, Linger: m.Linger, Issue: m.Issue}
	if m.Do != "" {
		do.Do = m.Do
	}
	if m.Esc {
		do.Do = "esc"
	}
	letter, path, text := "", "", ""
	if knock != nil {
		letter = knock[2]
		path = mail + "inbox/" + letter + ".md"
		do = rule("turn-hooks", m.Text) // 钩子怎么捣乱，开始之前就要定
	}
	mess := strings.Join(do.Hooks, " ")
	hold(do.Before)
	if do.Scan != "" {
		waitForScan(do.Scan)
	}
	line := func() {
		s.record(map[string]any{"type": "start", "turn": id, "prompt": m.Text})
		hold(do.Began)
		if knock != nil && s.door == "codex" {
			waitForPoll("submit")
		}
	}
	// 真的 Claude 等开始的钩子退了才写这一行，真的 Codex 先写这一行再叫钩子（都量过，docs/files.md“开始来了，对话记录里还没有”）。
	after := s.door == "claude" && !strings.Contains(mess, "slow-start")
	if !after {
		line()
	}
	if strings.Contains(mess, "slow-start") { // 记录已经写了，钩子过一会儿才叫得起来：机器忙的时候就这样
		time.Sleep(400 * time.Millisecond)
	}
	began := time.Now()
	start := func() { s.fire("UserPromptSubmit", map[string]any{"prompt": m.Text}, id) }
	late := func() {} // 开始的钩子早就起来了，信要等停下的先到了才投
	switch {
	case strings.Contains(mess, "stop-first"):
		late = s.fireSlowly("UserPromptSubmit", map[string]any{"prompt": m.Text}, id)
	case !strings.Contains(mess, "drop-start"):
		start()
	}
	if strings.Contains(mess, "dup-start") {
		start()
	}
	took := time.Since(began).Milliseconds() // 钩子挡了它多久
	if after {
		line()
	}
	note("turn", map[string]any{"turn": id, "text": m.Text, "letter": letter, "ms": took})
	receipt := mail + "done/" + letter + ".json"
	var items []string
	texts := map[string]string{}
	var pairs [][2]string // 每一项和它的说明，照信里的先后，同种同号的两项也各记一条：texts 按项去重，会把它们并成一条
	contract := s.contract
	if knock != nil {
		waitForPoll("turn")
		text = read(path)
		for _, i := range itemLine.FindAllStringSubmatch(text, -1) {
			items = append(items, i[1]+" "+i[2])
			texts[i[1]+" "+i[2]] = strings.ReplaceAll(i[3], "\n  ", "\n") // 占几行的，后面几行前头多加了两格，见 docs/files.md
			pairs = append(pairs, [2]string{i[1] + " " + i[2], texts[i[1]+" "+i[2]]})
		}
		fmt.Sscanf(regexp.MustCompile(`约定：第 (\d+) 版`).FindString(text), "约定：第 %d 版", &contract)
		s.contract = contract
		status := "读不懂"
		for _, w := range []string{"有效", "作废", "已办"} {
			if strings.Contains(text, "\n状态："+w+"\n") {
				status = w
			}
		}
		_, err := os.Stat(receipt)
		seen := map[string]any{"letter": letter, "status": status, "items": items, "texts": texts, "pairs": pairs, "contract": contract, "code": read("code.txt"), "cases": read(".fw/cases.json"), "receipt": err == nil}
		note("read", seen)
		switch {
		case status == "读不懂":
			do = Rule{Do: "nothing"}
		case len(items) == 0 && strings.HasSuffix(text, "\n上一轮的问题或申诉正在处理。这次请结束本轮，不要修改文件，不要写回执。等下一次敲门。\n"):
			do = Rule{Do: "nothing"}
		case status != "有效", err == nil && strings.Contains(text, "已经在了"): // 信里就是这么写的，照它说的做
			do = Rule{Do: "nothing"}
		default:
			do = rule("turn", strings.Join(items, "|"))
			if do.Do == "" {
				do.Do = "done"
				if do.Code == "" {
					do.Code = "第" + letter + "封信改的"
				}
			}
		}
	}
	hold(do.Hold)
	if do.Do == "crash" {
		note("crash", map[string]any{"letter": letter})
		syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	if do.Code != "" {
		check(os.WriteFile("code.txt", []byte(do.Code), 0o600))
		note("edit", map[string]any{"code": do.Code, "by": letter})
	}
	if do.Spawn { // 不理挂断：关掉窗格也带不走它
		c := exec.Command("/bin/sh", "-c", `trap "" HUP; exec sleep 600`)
		check(c.Start())
		note("child", map[string]any{"pid": c.Process.Pid, "born": born(c.Process.Pid)})
	}
	if len(do.Shell) > 0 {
		c := exec.Command(do.Shell[0], do.Shell[1:]...)
		out, err := os.Create(lab + "/shell.out") // 它说了什么，留给测试看
		check(err)
		c.Stdout, c.Stderr = out, out
		check(c.Start())
		out.Close()
		note("shell", map[string]any{"pid": c.Process.Pid, "born": born(c.Process.Pid)})
		go c.Wait()
	}
	if do.Do == "table" {
		put(".fw/cases.json", []byte(`{"A1.1":"`+id+`"}`))
		note("edit", map[string]any{"cases": id, "by": letter})
	}
	hold(do.Linger)
	switch do.Do {
	case "done", "explain", "table":
		note("did", map[string]any{"letter": letter, "items": items, "do": do.Do, "contract": contract})
		how := "changed"
		if do.Do == "explain" {
			how = "explained"
		}
		put(receipt, []byte(`{"letter": `+letter+`, "how": "`+how+`", "note": "照办"}`))
	case "question":
		note("asked", map[string]any{"letter": letter, "contract": contract})
		b, _ := json.Marshal(map[string]any{"id": "q-" + id, "contract": contract, "question": "旧的重复怎么处理？", "why": "约定没写",
			"options": []map[string]string{{"key": "1", "text": "删掉", "effect": "少三条", "kind": "choice"}, {"key": "2", "text": "先停下", "kind": "hold"}}, "recommend": "1"})
		put(mail+"question.json", b)
	case "dispute":
		note("disputed", map[string]any{"letter": letter, "issue": do.Issue, "contract": contract})
		b, _ := json.Marshal(map[string]any{"id": "d-" + id, "contract": contract, "issue": do.Issue, "evidence": "反例"})
		put(mail+"dispute.json", b)
	}
	how := "done"
	if do.Do == "esc" {
		how = "interrupted"
	}
	s.record(map[string]any{"type": "end", "turn": id, "how": how})
	note("turn-end", map[string]any{"turn": id, "letter": letter, "do": do.Do})
	hold(do.Filed)
	end := func() { s.fire("Stop", nil, id) }
	switch {
	case do.Do == "esc":
	case do.Do == "quota":
		s.fire("StopFailure", map[string]any{"error": "quota"}, id)
	case strings.Contains(mess, "late-stop"):
		go func() { hold("late-stop"); end() }()
	case !strings.Contains(mess, "drop-stop"):
		end()
	}
	late()

	if strings.Contains(mess, "dup-stop") {
		end()
	}
}
