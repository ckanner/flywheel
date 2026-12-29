// Package e2e 把真的 fw、假客户端和真的 Rex 放在一起，按剧本捣乱。
//
// 核对只看两样：假客户端和假检查自己记下的“真的发生过什么”（log.jsonl），和进程表。
// 飞轮自己怎么说，只用来等时机，不用来证明它对。
//
//	FW_E2E_HOST=none   不开 Rex，快一些。默认用真的 Rex，开的是每个测试自己的私有服务
//	FW_HEARTBEAT=文件  看着机器的那个脚本每隔几秒碰一下它；停了一分钟，或者拿走了，就不再搭新场地（heartbeat）
//	FW_KILL_ALL=1      每一个落点都杀一次（默认隔几个杀一个）
package e2e

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/leftover"
	"golang.org/x/sys/unix"
)

// rexApp 是场地用的那份 Rex，服务和命令行都用它。外面设了 FW_REX 就用那一份：在哪个版本上跑，要能选。
var rexApp = cmp.Or(os.Getenv("FW_REX"), "/Applications/Rex.app/Contents/Helpers/Rex Server.rex/Contents/MacOS/rex")

// rexVersion 是那一份现在的版本和接口版次。只问命令行自己，不连任何服务。
func rexVersion() string {
	c := exec.Command(rexApp, "--autostart=false", "version")
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.TempDir(), "TMPDIR=" + os.TempDir(), "REX_SERVER=unix://" + os.TempDir() + "/没有这个服务.sock"}
	out, err := c.Output()
	var said []string
	for line := range strings.Lines(string(out)) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "rex ") || strings.HasPrefix(line, "api:") {
			said = append(said, line)
		}
	}
	if err != nil || len(said) != 2 {
		return fmt.Sprintf("问不出版本（%v）：%q", err, out)
	}
	return strings.Join(said, "，")
}

var built struct {
	dir, fw, fake string
	err           error
}

func TestMain(m *testing.M) {
	// 带进来的 REX_SERVER 指着使用者正在用的那个，不跑；别的一律不沿用。
	// 收场核对：这一次起过的进程，跑完一个都不许剩（见 internal/leftover）。场地、编出来的程序都在这一次的根目录下
	os.Exit(leftover.Run(func() int { return runLabs(m) }))
}

func runLabs(m *testing.M) int {
	dir, err := os.MkdirTemp("", "fwlab-bin")
	if err == nil {
		built.dir, built.fw, built.fake = dir, filepath.Join(dir, "fw"), filepath.Join(dir, "fake")
		args := []string{"build"}
		if raceOn {
			args = append(args, "-race")
		}
		fw := []string{"-tags", "fwtest", "-o", built.fw, "../../cmd/fw"}
		if o := os.Getenv("FW_OVERLAY"); o != "" { // 改坏程序的那一轮，见 mutants_test.go
			fw = append([]string{"-overlay", o}, fw...)
		}
		for _, b := range [][]string{fw, {"-o", built.fake, "./fake"}} {
			if out, e := exec.Command("go", append(slices.Clone(args), b...)...).CombinedOutput(); e != nil {
				err = errors.Join(err, fmt.Errorf("%v\n%s", e, out))
			}
		}
	}
	built.err = err
	// 应用会自己更新。跑到一半换了版本，前半的服务和后半的命令行就对不上，这一遍不算数
	version := ""
	if host() == "rex" {
		version = rexVersion()
		fmt.Printf("Rex 版本：%s（%s）\n", version, rexApp)
	}
	code := m.Run()
	if host() == "rex" {
		if now := rexVersion(); now != version {
			fmt.Printf("FAIL：跑到一半 Rex 换了版本，这一遍不算数：开始是 %s，现在是 %s\n", version, now)
			code = 1
		}
	}
	time.Sleep(200 * time.Millisecond)
	for _, l := range labs { // 整轮跑完再总查一遍：一个不留
		if !l.scanned {
			fmt.Println("FAIL：有一块场地没扫过崩溃和竞态报告就收掉了：", l.Name())
			code = 1
		}
		left := groupsLeft(l.gone)
		for _, p := range l.procs() {
			left = append(left, p.Args)
		}
		if len(left) > 0 {
			fmt.Println("FAIL：测试跑完了还留着", left)
			code = 1
		}
	}
	os.RemoveAll(dir)
	return code
}

type rule = map[string]any

var labs []*lab // 这一轮搭过的所有场地
var labsLock sync.Mutex

type entry struct {
	T        int64             `json:"t"`
	Ev       string            `json:"ev"`
	Pid      int               `json:"pid"`
	Born     int64             `json:"born"`
	Letter   string            `json:"letter"`
	Status   string            `json:"status"`
	Items    []string          `json:"items"`
	Do       string            `json:"do"`
	Code     string            `json:"code"`
	Cases    string            `json:"cases"`
	Kind     string            `json:"kind"`
	Tree     string            `json:"tree"`
	Segment  string            `json:"segment"`
	Issue    string            `json:"issue"`
	Contract any               `json:"contract"`
	Fails    []string          `json:"fails"`
	Open     []string          `json:"open"`
	Garbage  string            `json:"garbage"`
	Resumed  bool              `json:"resumed"`
	Words    string            `json:"words"`
	Leaked   []string          `json:"leaked"`
	Text     string            `json:"text"`
	Name     string            `json:"name"`
	Error    string            `json:"error"`
	Stderr   string            `json:"stderr"`
	Launch   string            `json:"launch"`
	Receipt  bool              `json:"receipt"`
	What     string            `json:"what"`
	Args     []string          `json:"args"` // 你做的那个动作，参数原样
	Of       int               `json:"of"`   // 退了的是哪一个挂着等的钩子
	Size     int64             `json:"size"`
	Ms       int               `json:"ms"`
	Pairs    [][2]string       `json:"pairs"` // 信里每一项和它的说明，照先后，同种同号的也各算一条
	Texts    map[string]string `json:"texts"`
	Role     string            `json:"role"`
	History  bool              `json:"history"`
	Session  string            `json:"session"`
	Out      string            `json:"out"`
	Kept     bool              `json:"kept"`
	Pgid     int               `json:"pgid"`        // 检查、客户端各自的进程组
	Leader   int64             `json:"leader_born"` // 那个组的组长什么时候出生的
}

type status struct {
	Seq      int               `json:"seq"`
	Gate     gate.State        `json:"gate"`
	Held     []string          `json:"held"`
	Session  string            `json:"session"`
	Texts    map[string]string `json:"texts"`
	Line     string            `json:"line"`
	NeedsYou bool              `json:"needs_you"`
	Unread   []string
	Seats    map[string]struct{ Phase string }
	Failure  struct { // 就是 failure.json
		Count, Total int
		Held         bool
	} `json:"failure"`
}

func (s status) wait() string {
	if s.Gate.Wait == nil {
		return ""
	}
	return s.Gate.Wait.Kind
}

type lab struct {
	place string // 照话敲命令的人站在哪儿，见 r5Places
	*testing.T
	dir, home, tree, dev, fw, task, host, door string
	spec                                       map[string]any
	stucks                                     map[string]bool // 等的时候见过哪几种“卡住”
	noDoorAt                                   int64           // 头一次看到“没门可敲”是什么时候
	mu                                         sync.Mutex
	server                                     *exec.Cmd
	dead                                       bool
	gone                                       []entry // 收场时的流水：场地删了以后，总查还要按组再看一遍
	planned                                    string  // 这个测试自己安排的崩法：它的第一句话。只放过它
	plannedTimes                               int     // 安排了几次，0 当 1
	knockOn                                    string  // 安排的那一下顺带引出的报错（第一句话），出不出都行，不算次数
	rexBin                                     string  // 让 fw 用这一份 rex，空的就用场地那一份
	scanned                                    bool    // 收掉之前扫过崩溃和竞态报告
	blinds                                     int     // 用过几条“这一眼读不了”的规则，见 review5_unread_test.go
}

// heartbeat：长的那几样有个脚本在旁边看着内存。它说停，或者它自己没了，就不再搭新场地，已经搭好的照常走完、收干净。
// 合盖睡一觉醒来，它还没来得及碰，等它半分钟。
func heartbeat(t *testing.T) {
	t.Helper()
	path := os.Getenv("FW_HEARTBEAT")
	for end := time.Now().Add(30 * time.Second); path != ""; time.Sleep(time.Second) {
		i, err := os.Stat(path)
		if err == nil && time.Since(i.ModTime()) < time.Minute {
			return
		}
		if os.IsNotExist(err) || time.Now().After(end) {
			t.Fatal("这一趟被叫停了：看着机器的脚本不让再搭新场地")
		}
	}
}

// 每块场地要有自己的可执行文件，既能从进程表认出来，也能单独改写。
// 卷支持时共享未改动的数据块。不能用硬链接，其他测试可能正用着原件。
func copyLabExecutable(src, dst string) error {
	if err := unix.Clonefile(src, dst, 0); err == nil {
		return os.Chmod(dst, 0o700)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// newLab 搭一块自己的场地：自己的数据目录、工作树、Rex 服务。
func newLab(t *testing.T, door, host string) *lab {
	t.Helper()
	// 少数恢复用例默认只开管道。真实窗格的专项复验显式选择同一剧本，不替换源码。
	if os.Getenv("FW_E2E_HOST") == "rex" && os.Getenv("FW_TEST_FORCE_REX") == "1" {
		host = "rex"
	}
	if built.err != nil {
		t.Fatal(built.err)
	}
	if host == "rex" && os.Getenv("FW_E2E_HOST") == "none" {
		t.Skip("外面写明了不开 Rex，没跑") // 写死要 Rex 的那些也得听它的
	}
	if _, err := os.Stat(rexApp); host == "rex" && err != nil {
		t.Skip("这台机器没有 Rex，没跑")
	}
	heartbeat(t)
	dir, err := os.MkdirTemp("", "fwlab")
	if err != nil {
		t.Fatal(err)
	}
	dir, _ = filepath.EvalSymlinks(dir)
	l := &lab{T: t, dir: dir, home: dir + "/h", tree: dir + "/tree", dev: dir + "/dev", fw: dir + "/fw", task: "T1", host: host, door: door, stucks: map[string]bool{}}
	labsLock.Lock()
	labs = append(labs, l)
	labsLock.Unlock()
	t.Cleanup(l.clean)
	for _, d := range []string{l.home, l.tree, l.dev + "/go", dir + "/plan/go", dir + "/user"} {
		l.ok(os.MkdirAll(d, 0o700))
	}
	l.ok(copyLabExecutable(built.fw, l.fw))
	l.write(l.tree+"/code.txt", "开工")
	l.write(l.tree+"/.gitignore", "skip.txt\n")
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "start"}} {
		c := exec.Command("git", a...)
		c.Dir = l.tree
		out, err := c.CombinedOutput()
		if err != nil {
			l.Fatalf("git %v: %v\n%s", a, err, out)
		}
	}
	fake := func(dir string) map[string]any {
		return map[string]any{"door": door, "command": []string{built.fake, "client", "--lab", dir, "--door", door}}
	}
	job := func(kind string) []string { return []string{built.fake, "job", kind, "--lab", l.dev} }
	l.spec = map[string]any{"name": "导出账单", "tree": l.tree, "segments": 1, "dev": fake(l.dev),
		"check": job("check"), "review": job("review"), "verify": job("verify"), "appeal": job("appeal"),
		"ms": map[string]int{"poll": 50, "grace": 500, "lost": 700, "hook": 5000}}
	if host == "rex" {
		l.write(dir+"/init.lua", l.trustRule())
		l.startRex()
	}
	return l
}

// trustRule 是“重启以后把飞轮那一格重新跑起来”的那条规则，照 docs/files.md 里写的抄：叫人这么配的，和这里真的重启验过的，是同一条。
// run 的命令行变了、规则没跟着变，Test27RestartRex 就过不了。
func (l *lab) trustRule() string {
	l.Helper()
	b, err := os.ReadFile("../../docs/files.md")
	l.ok(err)
	const path = "<fw 的全路径>"
	for line := range strings.Lines(string(b)) {
		if strings.HasPrefix(line, "rex.set('resume.trust.fw'") && strings.Contains(line, path) {
			return strings.Replace(line, path, l.fw, 1)
		}
	}
	l.Fatal("docs/files.md 里没有 resume.trust 那条规则")
	return ""
}

func (l *lab) ok(err error) {
	l.Helper()
	if err != nil {
		l.Fatal(err)
	}
}

func (l *lab) write(path, text string) { l.Helper(); l.ok(os.WriteFile(path, []byte(text), 0o600)) }

// book 写剧本。which 是 turn、knock、turn-hooks、check、review、verify、appeal。
func (l *lab) book(which string, rules ...rule) {
	l.Helper()
	b, err := json.Marshal(rules)
	l.ok(err)
	l.ok(os.WriteFile(l.dev+"/"+which+".json.new", b, 0o600))
	l.ok(os.Rename(l.dev+"/"+which+".json.new", l.dev+"/"+which+".json"))
}

func (l *lab) release(name string) { l.Helper(); l.write(l.dev+"/go/"+name, "") }

// editTable 是你自己改了测试对应表，记进流水。
func (l *lab) editTable(cases string) {
	l.Helper()
	l.ok(os.MkdirAll(l.tree+"/.fw", 0o700))
	l.write(l.tree+"/.fw/cases.json", cases)
	b, _ := json.Marshal(map[string]any{"t": time.Now().UnixNano(), "ev": "edit", "cases": cases, "role": "you"})
	f, err := os.OpenFile(l.dev+"/log.jsonl", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	l.ok(err)
	_, err = f.Write(append(b, '\n'))
	l.ok(errors.Join(err, f.Close()))
}

// say 是你在开发那一格说一句话。code 非空，是你让它顺手改成这样。
func (l *lab) say(more rule) {
	l.Helper()
	b, _ := json.Marshal(more)
	l.ok(os.MkdirAll(l.dev+"/say", 0o700))
	name := fmt.Sprintf("%s/say/%d", l.dev, time.Now().UnixNano())
	l.write(name, string(b))
	l.ok(os.Rename(name, name+".json"))
}

// ---- Rex ----

// socketFile 是场地自己那个 Rex 的套接字。名字里故意带一个空格，和使用者那个默认的一样。
func (l *lab) socketFile() string { return l.dir + "/r s.sock" }

// socket 照 Rex 在自己格子里写 REX_SERVER 的样子写：网址，空格是 %20。
func (l *lab) socket() string { return "unix://" + strings.ReplaceAll(l.socketFile(), " ", "%20") }

func (l *lab) startRex() {
	l.Helper()
	if len(l.dir) > 90 {
		l.Fatalf("套接字路径太长：%s", l.dir)
	}
	l.ok(leftover.CheckServer(l.socket()))
	out, err := os.OpenFile(l.dir+"/server.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	l.ok(err)
	defer out.Close()
	c := exec.Command(rexApp, "server", "run", "--listen", l.socket(), "--state-dir", l.dir+"/state")
	c.Env = []string{"PATH=" + l.path(), "HOME=" + l.dir + "/user", "TMPDIR=" + os.TempDir(), "USER=" + os.Getenv("USER"), "SHELL=/bin/zsh", "REX_CONFIG=" + l.dir + "/init.lua"}
	c.Stdout, c.Stderr = out, out
	c.SysProcAttr = &unix.SysProcAttr{Setsid: true}
	l.ok(c.Start())
	l.server = c
	for range 100 {
		if _, err := l.tryRex("ls", "--json"); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	l.Fatal("私有的 Rex 服务没起来")
}

func (l *lab) stopRex(hard bool) {
	l.Helper()
	if hard {
		l.server.Process.Kill()
	} else if _, err := l.tryRex("server", "stop"); err != nil {
		l.Fatal(err)
	}
	l.server.Wait()
}

// rexEnv 除了地址，HOME 也要和起服务时一样：停服务时它去 HOME 里找登记。
func (l *lab) rexEnv() []string {
	return append(slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "REX") || strings.HasPrefix(s, "HOME=") }),
		"REX_SERVER="+l.socket(), "HOME="+l.dir+"/user")
}

func (l *lab) tryRex(args ...string) ([]byte, error) {
	c := exec.Command(rexApp, append([]string{"--autostart=false"}, args...)...)
	c.Env = l.rexEnv()
	var errs bytes.Buffer
	c.Stderr = &errs
	out, err := c.Output()
	if err != nil {
		err = fmt.Errorf("rex %v: %w %s", args, err, errs.String())
	}
	return out, err
}

func (l *lab) rex(args ...string) []byte {
	l.Helper()
	out, err := l.tryRex(args...)
	l.ok(err)
	return out
}

type block struct {
	ID      string `json:"block_id"`
	Window  string `json:"window_id"`
	Session string
	Args    string // 里面正在跑的
	Pid     int
}

func (l *lab) blocks() []block { l.Helper(); return l.listBlocks(l.ok) }

func (l *lab) listBlocks(ok func(error)) []block {
	l.Helper()
	var ss struct {
		Sessions []struct {
			ID string `json:"session_id"`
		} `json:"sessions"`
	}
	raw, err := l.tryRex("ls", "--json")
	ok(err)
	ok(json.Unmarshal(raw, &ss))
	var all []block
	for _, s := range ss.Sessions {
		var bs struct{ Blocks []block }
		raw, err := l.tryRex("block", "ls", "-s", s.ID, "--json")
		ok(err)
		ok(json.Unmarshal(raw, &bs))
		for _, b := range bs.Blocks {
			var p struct {
				Child, Foreground struct{ Pid int }
			}
			if out, err := l.tryRex("block", "call", "-b", b.ID, "process"); err == nil {
				json.Unmarshal(out, &p)
			}
			b.Session = s.ID
			b.Pid = p.Foreground.Pid
			if b.Pid == 0 {
				b.Pid = p.Child.Pid
			}
			if b.Pid != 0 {
				out, _ := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(b.Pid)).Output()
				b.Args = strings.TrimSpace(string(out))
			}
			all = append(all, b)
		}
	}
	return all
}

// pane 找一格：run 是飞轮那一格，dev、plan 是两个会话。
func (l *lab) pane(which string) *block {
	l.Helper()
	want := map[string]string{"run": " run " + l.task, "dev": "client --lab " + l.dev + " ", "plan": "client --lab " + l.dir + "/plan "}[which]
	for _, b := range l.blocks() {
		if strings.Contains(b.Args, want) {
			return &b
		}
	}
	return nil
}

// closePane 像你在 Rex 里点关闭那样关一格：可以撤销。返回的函数是按下撤销。
// 能撤销多久写在 undoable_for_secs 里：不认得的参数它不报错、当场就关，名字写错了是看不出来的。
func (l *lab) closePane(which string) (undo func()) { l.Helper(); return l.closeFor(which, 60) }

// closeFor 的 secs 是能撤销几秒：0 是当场就没了，你在应用里可以把撤销设成关。
func (l *lab) closeFor(which string, secs int) (undo func()) {
	l.Helper()
	b := l.pane(which)
	if b == nil {
		l.Fatalf("找不到 %s 那一格", which)
	}
	script := l.dir + "/close.lua"
	l.write(script, `local a = rex.args
rex.call("session.attach", {session_id=a.s})
rex.call("block.close", {session_id=a.s, block_id=a.b, undoable_for_secs=tonumber(a.secs)})
print("closed")
for i=1,600 do
  local f = io and io.open and io.open(a.undo)
  if f then f:close() rex.call("client.undo_close", {}) print("undone") return end
  rex.sleep(0.1)
end
`)
	flag := fmt.Sprintf("%s/undo-%s", l.dir, which)
	os.Remove(flag)
	c := exec.Command(rexApp, "--autostart=false", "do", script, "s="+b.Session, "b="+b.ID, "undo="+flag, fmt.Sprint("secs=", secs))
	c.Env = l.rexEnv()
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	l.ok(c.Start())
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	l.Cleanup(func() { c.Process.Kill() })
	l.poll("这一格关掉", func() bool {
		return !slices.ContainsFunc(l.blocks(), func(x block) bool { return x.ID == b.ID })
	})
	return func() {
		l.Helper()
		l.write(flag, "")
		select {
		case err := <-done:
			if err != nil {
				l.Fatalf("撤销没成：%v %s", err, out.String())
			}
		case <-time.After(10 * time.Second):
			l.Fatalf("撤销没成：%s", out.String())
		}
	}
}

// ---- fw ----

// path 是这块场地的 PATH：自己的 bin 排在最前，平时没有这个目录；要让某个命令在某一刻停一下，就往里放一个替身。
func (l *lab) path() string { return l.dir + "/bin:" + os.Getenv("PATH") }

func (l *lab) env() []string {
	env := slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "REX") || strings.HasPrefix(s, "FW_") })
	env = append(env, "FW_HOME="+l.home, "AWS_PROFILE=不该漏进去", "PATH="+l.path())
	if l.host == "rex" {
		return append(env, "REX_SERVER="+l.socket(), "FW_REX="+cmp.Or(l.rexBin, rexApp))
	}
	return append(env, "FW_HOST=none")
}

// mail 是信、回执、问题、申诉、登记放在哪儿。锁、对应表、.gitignore 和使用者自己的东西在外面一层。
func (l *lab) mail() string { return l.tree + "/.fw/mail/" }

func (l *lab) ctl(args ...string) (int, string) {
	l.Helper()
	ctx := l.Context() // 放在后台等的，测试没过先走了，它也跟着退，不留在外面
	if ctx.Err() != nil {
		ctx = context.Background() // 收场时叫的
	}
	c := exec.CommandContext(ctx, l.fw, append([]string{"ctl", args[0], l.task}, args[1:]...)...)
	c.Env = l.env()
	c.Dir = l.dir
	out, err := c.CombinedOutput()
	if err != nil && c.ProcessState == nil {
		l.Fatal(err)
	}
	return c.ProcessState.ExitCode(), string(out)
}

// do 做一个动作，要收下。收下了记一笔，最后对账。
func (l *lab) do(args ...string) {
	l.Helper()
	if code, out := l.ctl(args...); code != 0 {
		l.fail("fw ctl %v 退出 %d：%s", args, code, out)
	}
	l.user(args...)
}

func (l *lab) user(args ...string) {
	l.Helper()
	b, _ := json.Marshal(map[string]any{"t": time.Now().UnixNano(), "ev": "user", "what": strings.Join(args, " "), "args": args})
	f, err := os.OpenFile(l.dev+"/log.jsonl", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	l.ok(err)
	_, err = f.Write(append(b, '\n'))
	l.ok(errors.Join(err, f.Close()))
}

// refused 做一个动作，不该收下。
func (l *lab) refused(args ...string) {
	l.Helper()
	if code, out := l.ctl(args...); code != 4 {
		l.fail("fw ctl %v 该说没收下（4），退出的是 %d：%s", args, code, out)
	}
}

func (l *lab) open() {
	l.Helper()
	l.writeSpec(l.dir + "/spec.json")
	if code, out := l.ctl("open", l.dir+"/spec.json"); code != 0 {
		l.fail("开不了：%d %s", code, out)
	}
}

func (l *lab) writeSpec(path string) {
	l.Helper()
	b, err := json.Marshal(l.spec)
	l.ok(err)
	l.write(path, string(b))
}

// state 是飞轮自己说的现状，只拿来等时机。读不到就再读；一直读不到，测试失败，绝不拿零值去比。
func (l *lab) state() status {
	l.Helper()
	for try := 0; ; try++ {
		if s, ok := l.tryState(); ok {
			return s
		}
		if try == 40 {
			l.fail("一直读不到现状")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (l *lab) tryState() (status, bool) {
	var s status
	c := exec.Command(l.fw, "ctl", "state", l.task)
	c.Env = l.env()
	var out, errs bytes.Buffer
	c.Stdout, c.Stderr = &out, &errs
	began := time.Now()
	// 只是看一眼，不该慢。卡到十五秒就让它吐出自己停在哪：吐得出来是 fw 的错；吐不出来是系统还没让它跑起来
	stuck := time.AfterFunc(15*time.Second, func() { quit(c.Process) })
	ok := c.Start() == nil && c.Wait() == nil && json.Unmarshal(out.Bytes(), &s) == nil && s.Gate.Launch > 0
	stuck.Stop()
	if d := time.Since(began); d > 5*time.Second {
		fmt.Printf("慢命令：看一眼现状用了 %v（%s）%s\n", d, l.dir, errs.String())
	}
	if w := s.Gate.Wait; ok && w != nil && w.Kind == "stuck" {
		l.mu.Lock()
		if l.stucks[w.Arg] = true; w.Arg == "nodoor" && l.noDoorAt == 0 {
			l.noDoorAt = time.Now().UnixNano()
		}
		l.mu.Unlock()
	}
	return s, ok
}

// quit 让卡住的 fw 吐出自己停在哪。系统还没让它跑到自己的代码（SIGQUIT 还没人接），什么也吐不出来，
// 只会在使用者的诊断报告里留下一份崩溃：那时直接杀，不留报告。
func quit(p *os.Process) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", p.Pid)
	if err != nil {
		return
	}
	if k.Proc.P_sigcatch&(1<<(unix.SIGQUIT-1)) != 0 {
		p.Signal(unix.SIGQUIT)
	} else {
		p.Kill()
	}
}

func (l *lab) poll(what string, f func() bool) {
	l.Helper()
	// 四十秒，而且至少真的看过二十眼。机器卡住、一条命令就花掉几十秒的时候，不冤枉它
	for end, looks := time.Now().Add(40*time.Second), 0; time.Now().Before(end) || looks < 20; looks++ {
		if f() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	l.fail("等不到：%s", what)
}

func (l *lab) until(what string, f func(s status) bool) status {
	l.Helper()
	var s status
	l.poll(what, func() bool {
		got, ok := l.tryState() // 读不到的这一眼不算，接着等
		s = got
		return ok && f(s)
	})
	return s
}

func (l *lab) untilWait(kind string) int {
	l.Helper()
	return l.until("在等 "+kind, func(s status) bool { return s.wait() == kind }).Gate.Wait.ID
}

// log 是开发那一头、规划那一头记的流水，合在一起按时间排。读不懂的一行都不许跳过。
func (l *lab) log() []entry {
	var all []entry
	for _, path := range []string{l.dev + "/log.jsonl", l.dir + "/plan/log.jsonl"} {
		b, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			panic(fmt.Sprintf("读不了流水 %s：%v", path, err))
		}
		for i, raw := range bytes.Split(b, []byte("\n")) {
			if len(raw) == 0 {
				continue
			}
			var e entry
			if err := json.Unmarshal(raw, &e); err != nil {
				panic(fmt.Sprintf("流水 %s 第 %d 行读不懂：%v：%s", path, i+1, err, raw))
			}
			all = append(all, e)
		}
	}
	slices.SortStableFunc(all, func(a, b entry) int { return int(a.T - b.T) })
	return all
}

func (l *lab) count(f func(e entry) bool) (n int) {
	for _, e := range l.log() {
		if f(e) {
			n++
		}
	}
	return n
}

// untilLog 等记录里出现够 n 条这样的。
func (l *lab) untilLog(what string, n int, f func(e entry) bool) {
	l.Helper()
	l.poll(what, func() bool { return l.count(f) >= n })
}

func ev(name string) func(entry) bool { return func(e entry) bool { return e.Ev == name } }
func holding(name string) func(entry) bool {
	return func(e entry) bool { return e.Ev == "holding" && e.Name == name }
}

func (l *lab) fail(format string, args ...any) {
	l.Helper()
	l.dump()
	l.Fatalf(format, args...)
}

func (l *lab) dump() {
	if l.dead {
		return
	}
	l.dead = true
	var b strings.Builder
	for _, e := range l.log() {
		if e.Ev == "turn-end" || e.Ev == "waiter" {
			continue
		}
		fmt.Fprintf(&b, "  %s %d %s %s%s%s%s%s %v %v%v %s%s%s%s\n", time.Unix(0, e.T).Format("05.000"), e.Pid, e.Ev, e.Kind, e.Status, e.Name, e.Do, e.Letter, e.Items, e.Fails, e.Open, e.Code, e.Text, e.What, e.Words+e.Error+e.Stderr)
	}
	tail := func(path string, n int) string {
		lines := strings.Split(strings.TrimSpace(read(path)), "\n")
		for i := range lines {
			if r := []rune(lines[i]); len(r) > 400 {
				lines[i] = string(r[:400]) + "…"
			}
		}
		return strings.Join(lines[max(0, len(lines)-n):], "\n  ")
	}
	l.Logf("场地 %s（%s，%s）\n真的发生过的：\n%s现状：\n  %s\n事件：\n  %s\n进程：\n  %v", l.dir, l.host, l.door, b.String(),
		tail(l.home+"/tasks/"+l.task+"/state.json", 60), tail(l.home+"/tasks/"+l.task+"/events.jsonl", 40), l.procs())
	if l.host == "rex" {
		if s, err := l.tryRex("ls"); err == nil {
			l.Logf("Rex：%s", s)
			for _, p := range l.blocks() {
				out, _ := l.tryRex("capture", "-b", p.ID, "--trim")
				l.Logf("格子 %s %s\n%s", p.ID, p.Args, out)
			}
		}
	}
}

// ---- 进程 ----

type proc struct {
	Pid, Parent int
	Args        string
}

// procs 是这块场地的所有进程。程序放在场地自己的文件夹里，只会认到自己的。
func (l *lab) procs() (mine []proc) {
	me := fmt.Sprintf("%d ", os.Getpid())
	var all []proc
	for try := 0; ; try++ { // 没列出自己，就是没列成。绝不能当成“没有进程”
		out, err := exec.Command("ps", "-axww", "-o", "pid=,ppid=,command=").Output()
		if errors.Is(err, os.ErrPermission) { // 沙箱里：ps 要提权，根本起不来
			all = everyone()
			break
		}
		lines := strings.Split(string(out), "\n")
		if slices.ContainsFunc(lines, func(s string) bool { return strings.HasPrefix(strings.TrimSpace(s), me) }) {
			for _, line := range lines {
				if f := strings.Fields(line); len(f) > 2 {
					pid, _ := strconv.Atoi(f[0])
					parent, _ := strconv.Atoi(f[1])
					all = append(all, proc{pid, parent, strings.Join(f[2:], " ")})
				}
			}
			break
		}
		if try == 50 {
			panic("列不出进程，没法核对有没有孤儿")
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, p := range all {
		if p.Pid != os.Getpid() && strings.Contains(p.Args, l.dir+"/") && !strings.Contains(p.Args, "server run --listen") && !strings.Contains(p.Args, l.dir+"/close.lua") {
			mine = append(mine, p)
		}
	}
	return mine
}

// everyone 直接问系统，列自己这个用户的所有进程。只在 ps 起不来的时候用：提了权的（Rex 开的 login）它读不到命令行，会漏。
func everyone() (all []proc) {
	for try := 0; ; try++ { // 没列出自己，或者有活着的看不清，就是没列成。绝不能当成“没有进程”
		list, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
		all = nil
		var unclear []int
		for _, k := range list {
			pid := int(k.Proc.P_pid)
			if args, ok := argsOf(pid); ok {
				all = append(all, proc{pid, int(k.Eproc.Ppid), args})
			} else if born(pid) == k.Proc.P_starttime.Nano() {
				unclear = append(unclear, pid)
			}
		}
		if err == nil && len(unclear) == 0 && slices.ContainsFunc(all, func(p proc) bool { return p.Pid == os.Getpid() }) {
			return all
		}
		if try == 50 {
			panic(fmt.Sprintf("列不出进程，没法核对有没有孤儿：%v，看不清的 %v", err, unclear))
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// argsOf 是一个进程的命令行。系统把环境接在参数后面一起给，这里只取参数，环境不看、不留。
func argsOf(pid int) (string, bool) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(b) < 4 {
		return "", false
	}
	n := int(binary.NativeEndian.Uint32(b))
	_, rest, _ := strings.Cut(string(b[4:]), "\x00") // 头一段是程序的路径，后面用零补齐
	args := strings.SplitN(strings.TrimLeft(rest, "\x00"), "\x00", n+1)
	return strings.Join(args[:min(n, len(args))], " "), true
}

// runs 找 fw run 的父子两个。没有就是 0。
func (l *lab) runs() (parent, judge int) {
	all := l.procs()
	for _, p := range all {
		if !strings.HasPrefix(p.Args, l.fw+" run "+l.task) {
			continue
		}
		for _, c := range all {
			if c.Parent == p.Pid && strings.HasPrefix(c.Args, l.fw+" ") && !strings.HasPrefix(c.Args, l.fw+" job") && !strings.HasPrefix(c.Args, l.fw+" seat") {
				return p.Pid, c.Pid
			}
		}
		if !slices.ContainsFunc(all, func(q proc) bool { return q.Pid == p.Parent && strings.HasPrefix(q.Args, l.fw+" ") }) {
			parent = p.Pid
		}
	}
	return parent, 0
}

// noRun 是父子都没了。父的一死就按名找不到它的裁判了，可父的刚起的那个裁判还在、还拿着锁：
// 这时去叫 find，find 看锁有人拿着就不起新的，那个裁判转眼看见父的没了自己退掉，就没人了。所以按名再找一遍。
func (l *lab) noRun() bool {
	if p, j := l.runs(); p != 0 || j != 0 {
		return false
	}
	return !slices.ContainsFunc(l.procs(), func(q proc) bool { return strings.HasPrefix(q.Args, l.fw+" judge "+l.task+" ") })
}

// kill 强杀一个进程：号要是正的、出生时间要对得上，不然不动手，测试失败。
// 号是 0 的信号会发给整组，连测试自己一起杀掉。
func (l *lab) kill(pid int, wasBorn int64) {
	l.Helper()
	if pid <= 0 || wasBorn == 0 || born(pid) != wasBorn {
		l.fail("要杀的进程 %d 对不上（出生时间 %d，现在 %d），不动手", pid, wasBorn, born(pid))
	}
	unix.Kill(pid, unix.SIGKILL)
	l.poll("真的死了", func() bool { return born(pid) != wasBorn })
}

func (l *lab) killJudge() {
	l.Helper()
	_, judge := l.runs()
	if judge == 0 {
		l.fail("找不到裁判")
	}
	l.kill(judge, born(judge))
	// 进程起来了还不算：这时的现状是旧裁判留下的。等新的那一个接过收件、看过一眼，再往下看。
	// 不等流水里的“重起”：现状没变就不记那一条
	l.poll("裁判换了一个", func() bool {
		var now struct {
			Pid       int
			Recovered int64
		}
		json.Unmarshal([]byte(read(l.home+"/tasks/"+l.task+"/judge.json")), &now)
		_, j := l.runs()
		return j != 0 && j != judge && now.Pid == j && now.Recovered != 0
	})
}

// sameRun 是飞轮自己起的那条 fw run：参数、环境照正在跑的那一个抄。演“又来一份”“重启以后照原样带回来”用它。
// 人手敲的不带这些，另见 review5_hand_test.go。
func (l *lab) sameRun() (args, env []string) {
	l.Helper()
	parent, _ := l.runs()
	out, err := exec.Command("ps", "-E", "-ww", "-o", "command=", "-p", strconv.Itoa(parent)).Output()
	l.ok(err)
	inEnv := false
	for _, s := range strings.Fields(strings.TrimPrefix(string(out), l.fw)) {
		k, _, ok := strings.Cut(s, "=")
		inEnv = inEnv || ok
		if !inEnv {
			args = append(args, s)
		} else if ok && strings.HasPrefix(k, "FW_") {
			env = append(env, s)
		}
	}
	if len(args) < 2 || args[0] != "run" || !slices.Contains(env, "FW_HOME="+l.home) {
		l.fail("没摆成：抄不出飞轮自己起的那条命令：%q %q", args, env)
	}
	return
}

// againInPane 在 Rex 里另开一格，跑飞轮自己起的那条 fw run，格号用原来那一格的：像 Rex 重启以后把它带回来。
func (l *lab) againInPane(title string, args, env []string) {
	l.Helper()
	var run struct{ Block string }
	l.ok(json.Unmarshal([]byte(read(l.taskDir()+"/run.json")), &run))
	if run.Block == "" {
		l.fail("没摆成：run.json 里没有原来那一格的格号")
	}
	cmd := []string{"window", "new", title, "-s", l.blocks()[0].Session, "--keep-open", "--shell=none", "--focus=false", "--env", "REX_SERVER=" + l.socket()}
	for _, kv := range env {
		cmd = append(cmd, "--env", kv)
	}
	l.rex(append(append(cmd, "--json", "--", "/usr/bin/env", "REX_BLOCK="+run.Block, l.fw), args...)...)
}

// ownPane 是你自己分出来的一格，不是飞轮开的。
func (l *lab) ownPane(beside string) string {
	l.Helper()
	old := l.blocks()
	l.rex("split", "-s", old[0].Session, "-b", beside, "--shell=none", "--focus=false", "--", "/bin/sleep", "600")
	for _, b := range l.blocks() {
		if !slices.ContainsFunc(old, func(o block) bool { return o.ID == b.ID }) {
			return b.ID
		}
	}
	l.fail("没摆成：自己那一格没开出来")
	return ""
}

// killBoth 父子一起强杀，等于飞轮突然没了。两个信号紧挨着发；先确认都是活的、号对得上。
// 发出去以后有一个已经自己退了不要紧（父的一死，裁判自己会走），要的是两个最后都不在。
func (l *lab) killBoth() {
	l.Helper()
	parent, judge := l.runs()
	pb, jb := born(parent), born(judge)
	if parent <= 0 || judge <= 0 || pb == 0 || jb == 0 {
		l.fail("父子没有都在：%d %d", parent, judge)
	}
	unix.Kill(parent, unix.SIGKILL)
	if born(judge) == jb {
		unix.Kill(judge, unix.SIGKILL)
	}
	l.poll("父子都没了", func() bool { return born(parent) != pb && born(judge) != jb })
}

func (l *lab) clientPid() int {
	l.Helper()
	pid := 0
	for _, e := range l.log() {
		if e.Ev == "open" && born(e.Pid) == e.Born {
			pid = e.Pid
		}
	}
	return pid
}

func born(pid int) int64 {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k.Proc.P_pid != int32(pid) || k.Proc.P_stat == 5 { // 5 是已经死了、还没被收走的
		return 0
	}
	return k.Proc.P_starttime.Nano()
}

// members 是这个组号下面现在活着的进程，不管是谁的。
func members(pgid int) (left []int) {
	var all []unix.KinfoProc
	for try := 0; ; try++ {
		var err error
		if all, err = unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid); err == nil {
			break
		}
		if try == 50 { // 列不出来绝不能当成没有
			panic(fmt.Sprintf("列不出进程组 %d：%v", pgid, err))
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, k := range all {
		if k.Proc.P_stat != 5 {
			left = append(left, int(k.Proc.P_pid))
		}
	}
	return left
}

// inGroup 是原来那个进程组里还活着的进程。没人就是没人，不用管记没记全；有人，就要认得出是不是原来那一组：
//   - 组长还在，出生时间对得上是原来的，对不上是别人的；
//   - 组长不在，看会话号。飞轮起的组都是自己会话的头一个，会话号等于组号；终端里敲的命令不是。
//
// 空只认一种：整组列出来一个人都没有。名单上的人查到一半不在了，名单就过时了（它可能刚生了孩子才退，
// 孩子不在名单上），整组重列；查不到的人重列以后还在，就是认不清。一直在变、列不稳，也算认不清。
//
// sure 是假的，说明剩下的这几个认不清（组长的出生时间当时没记下、会话号查不到、名单列不稳）：算没过，但不许动手。
func inGroup(pgid int, leaderBorn int64) (left []int, sure bool) {
	if pgid <= 1 {
		return nil, true
	}
	var now []int
	for try := 0; try < 20; try++ {
		if now = members(pgid); len(now) == 0 {
			return nil, true
		}
		if b := born(pgid); b != 0 && leaderBorn != 0 {
			if b != leaderBorn {
				return nil, true
			}
			return now, true
		}
		left = nil
		unknown, stale := false, false
		for _, pid := range now {
			sid, err := getsid(pid)
			switch {
			case err == nil && sid == pgid:
				left = append(left, pid)
			case err == nil: // 会话号对不上：别人的
			case !slices.Contains(members(pgid), pid): // 列完以后不在了：名单过时，整组重列
				stale = true
			default: // 人还在，会话号查不到：认不清，不能当成没有
				unknown = true
				left = append(left, pid)
			}
		}
		if !stale {
			return left, leaderBorn != 0 && !unknown
		}
	}
	return now, false // 一直在变，列不稳：认不清
}

// getsid 是查会话号的那一下。核对自己的测试换掉它，摆出“人还在、会话号查不到”的样子。
var getsid = unix.Getsid

// remains 是那一组里还剩谁，认不清的也算。
func remains(g entry) []int { left, _ := inGroup(g.Pgid, g.Leader); return left }

// emptied 是已经看清楚空了的组。空了以后号随时会被别人拿去，再也不许按号去找、去收。
var emptied sync.Map

func (e entry) group() string { return fmt.Sprint(e.Pgid, " ", e.Leader) }

// groups 是这块场地起过的每一个检查组、客户端组、排队敲门的组。
func groups(log []entry) (all []entry) {
	seen := map[string]bool{}
	for _, e := range log {
		if (e.Ev == "job" || e.Ev == "open" || e.Ev == "queue") && e.Pgid > 0 && !seen[e.group()] {
			seen[e.group()] = true
			all = append(all, e)
		}
	}
	return all
}

// groupsLeft 按组核对：没来得及登记的、命令行里不带场地路径的（比如 sleep），只有这样看得见。
func groupsLeft(log []entry) (left []string) {
	for _, g := range groups(log) {
		if _, gone := emptied.Load(g.group()); gone {
			continue
		}
		pids, sure := inGroup(g.Pgid, g.Leader)
		if len(pids) == 0 { // 看清楚空了：号以后随时会被别人拿去，再也不按号去找
			emptied.Store(g.group(), true)
			continue
		}
		what := ""
		if !sure {
			what = "（认不清是不是原来那一组：组长的出生时间没记下，或者剩下的会话号查不到）"
		}
		left = append(left, fmt.Sprintf("%s%s 那一组 %d：%v%s", g.Ev, g.Kind, g.Pgid, pids, what))
	}
	return left
}

// clearGroup 收掉原来那个组里剩下的。只对自己起的、流水里记过组号和组长出生时间的组，一个一个按号加出生时间杀。
// 已经空过的、认不清的，一个也不动。返回动手杀了几个：核对完才收的，杀到一个就是核对时漏看了的。
func clearGroup(g entry) (killed int) { return clearNoting(g, nil) }

// clearNoting 同上；note 不空，每杀一个之前先把它是谁交给 note。
func clearNoting(g entry, note func(pid int)) (killed int) {
	if _, gone := emptied.Load(g.group()); gone {
		return 0
	}
	for quiet, tries := 0, 0; tries < 500; tries++ {
		left, sure := inGroup(g.Pgid, g.Leader)
		if !sure {
			return killed
		}
		if quiet++; len(left) > 0 {
			quiet = 0
		} else if quiet == 3 {
			emptied.Store(g.group(), true)
			return killed
		}
		for _, pid := range left {
			if b := born(pid); b != 0 && slices.Contains(remains(g), pid) && born(pid) == b {
				if note != nil {
					note(pid)
				}
				unix.Kill(pid, unix.SIGKILL)
				killed++
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	return killed
}

// whoIs 把一个进程是谁说全：号、父进程、出生时间、会话号、组号、命令行；组长还在不在、是不是原来那个。
func whoIs(pid int, g entry) string {
	sid, err := getsid(pid)
	out, _ := exec.Command("ps", "-o", "ppid=,pgid=,lstart=,command=", "-p", strconv.Itoa(pid)).Output()
	return fmt.Sprintf("进程 %d：出生 %d，会话号 %d（%v），ps：%s；原来那一组 %d 的组长出生 %d，号 %d 现在的出生 %d",
		pid, born(pid), sid, err, strings.TrimSpace(string(out)), g.Pgid, g.Leader, g.Pgid, born(g.Pgid))
}

// orphans 是起过的、登记在记录里、现在还活着的，加上进程表里还有的。
func (l *lab) orphans() []string {
	var left []string
	for _, e := range l.log() {
		if e.Pid != 0 && e.Born != 0 && born(e.Pid) == e.Born {
			left = append(left, fmt.Sprintf("%s %d", e.Ev, e.Pid))
		}
	}
	for _, p := range l.procs() {
		left = append(left, fmt.Sprintf("%d %s", p.Pid, p.Args))
	}
	return append(left, groupsLeft(l.log())...)
}

func (l *lab) clean() {
	if l.Failed() {
		l.dump()
	}
	defer func() { l.gone = groups(l.gone) }()
	bad := l.crashedPanes() // 服务停了，格子里写过什么就看不到了
	if l.server != nil {
		l.tryRex("server", "stop")
		l.server.Process.Kill()
		l.server.Wait()
	}
	// 没过的测试，只收自己起的、登记过的：假客户端流水里记的，和 fw 自己登记的，号和出生时间都对得上才动手。
	// 别的只是命令行里带着场地的路径，可能是你开着看流水的窗口，只报出来，不动
	for quiet, tries := 0, 0; quiet < 3 && tries < 100; tries++ {
		quiet++
		for pid, b := range l.registered() {
			if born(pid) == b {
				unix.Kill(pid, unix.SIGKILL)
				quiet = 0
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, g := range groups(l.safeLog()) {
		clearGroup(g)
	}
	if left := l.procs(); len(left) > 0 {
		l.Errorf("收完以后还有没登记的进程，没动它们：%v", left)
	}
	bad = append(bad, l.crashedFiles()...) // 进程都没了再扫：收尾时才打出来的也看得到
	l.scanned = true
	if len(bad) > 0 {
		l.dump()
		l.Errorf("程序自己崩过或者抢过：\n  %s", strings.Join(bad, "\n  "))
	}
	if bad := l.orders(); len(bad) > 0 {
		l.Errorf("流水里只记事实，叫人做什么在显示的时候现配：\n  %s", strings.Join(bad, "\n  "))
	}
	l.gone = l.safeLog()
	switch {
	case os.Getenv("FW_KEEP") != "":
	case l.Failed() && os.Getenv("FW_KEEP_FAILED") != "": // 没过的场地留着查：流水、事件、每次检查的结果目录都在
		l.Logf("场地留着：%s", l.dir)
	default:
		os.RemoveAll(l.dir)
	}
}

// registered 是登记过的进程：假客户端流水里记的，和 fw 自己写在数据目录里的。
func (l *lab) registered() map[int]int64 {
	all := map[int]int64{}
	for _, e := range l.safeLog() {
		if e.Pid > 0 && e.Born != 0 {
			all[e.Pid] = e.Born
		}
	}
	filepath.Walk(l.home, func(path string, i os.FileInfo, err error) error {
		if err == nil && strings.HasSuffix(path, ".json") && i.Size() < 1<<16 {
			type who struct {
				Pid  int   `json:"pid"`
				Born int64 `json:"born"`
			}
			var r struct {
				who
				Leader, Worker who // 检查的登记里有两个
			}
			if json.Unmarshal([]byte(read(path)), &r) == nil {
				for _, w := range []who{r.who, r.Leader, r.Worker} {
					if w.Pid > 0 && w.Born != 0 {
						all[w.Pid] = w.Born
					}
				}
			}
		}
		return nil
	})
	return all
}

// safeLog 收尾时用：流水坏了也照样尽量收干净
func (l *lab) safeLog() (all []entry) {
	defer func() { recover() }()
	return l.log()
}

// ---- 核对 ----

type expect struct {
	sessions int      // 新开过几个会话（不算接着原对话重开的）。0 当 1，-1 是几个都行
	stuck    []string // 该碰到的“卡住”
	dropped  []string // 这些意见撤回了、删掉了，不用再办
	hookDies bool     // 杀的就是钩子，客户端看到它失败是应该的，最多一次
	hookSays []string // 放过的那一次，话里要有这几句才算。空的不管说什么
}

// merge 从交付页合并，再停掉这件事，然后六样全核对一遍。
func (l *lab) merge(x expect) {
	l.Helper()
	page := l.untilWait("deliver")
	if l.host == "rex" {
		l.poll("飞轮那一格正好有一个，里面跑着裁判", func() bool {
			n := 0
			for _, b := range l.blocks() {
				if strings.Contains(b.Args, " run "+l.task) {
					n++
				}
			}
			return n == 1
		})
		l.oneSession()
	}
	l.do("merge", strconv.Itoa(page))
	if s := l.state(); !s.Gate.Done {
		l.fail("合并收下了，却没记成已交付：%+v", s)
	}
	l.settled()
	l.verify(x)
}

// oneSession 一件事在 Rex 里只有一个会话：飞轮登记过的格子、还跑着这块场地程序的格子，都在同一个会话里。
// 停掉以后格子里的程序退了，就按 host.json 登记的格子编号认。
func (l *lab) oneSession() {
	l.Helper()
	var h struct{ Blocks map[string]string }
	json.Unmarshal([]byte(read(l.home+"/tasks/"+l.task+"/host.json")), &h)
	ours := map[string]bool{}
	for _, id := range h.Blocks {
		ours[id] = true
	}
	sessions := map[string]bool{}
	for _, b := range l.blocks() {
		if ours[b.ID] || strings.Contains(b.Args, l.dir+"/") {
			sessions[b.Session] = true
		}
	}
	if len(sessions) != 1 {
		l.fail("这件事的格子分在 %d 个会话里：%s", len(sessions), l.rex("ls"))
	}
}

// onePane 数这个私有服务里的每一格，开着没在跑的也算：飞轮一格，开发一格，都在同一个会话里，多一格都不行。
// 不看飞轮自己登记了什么。只给没有你自己的格子、也没有规划的场地用。
func (l *lab) onePane() {
	l.Helper()
	all := l.blocks()
	sessions := map[string]bool{}
	for _, b := range all {
		sessions[b.Session] = true
	}
	if len(all) != 2 || len(sessions) != 1 {
		l.fail("该是一个会话、两格，有 %d 个会话、%d 格：%+v\n%s", len(sessions), len(all), all, l.rex("ls"))
	}
}

// noPane 停完了，这件事的格子一个不留。
func (l *lab) noPane() {
	l.Helper()
	if l.host != "rex" {
		return
	}
	if left := l.blocks(); len(left) != 0 {
		l.fail("停完还留着 %d 格：%+v", len(left), left)
	}
}

// settled 停掉这件事，看有没有留下什么。
func (l *lab) settled() {
	l.Helper()
	if code, out := l.ctl("stop"); code != 0 {
		l.fail("停不掉：%d %s", code, out)
	}
	for end := time.Now().Add(10 * time.Second); len(l.orphans()) > 0 && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	if left := l.orphans(); len(left) > 0 {
		// 取证：留下来的是什么状态、在哪个进程组
		var pids []string
		for _, e := range l.log() {
			if e.Pid != 0 && e.Born != 0 && born(e.Pid) == e.Born {
				pids = append(pids, strconv.Itoa(e.Pid))
			}
		}
		for _, g := range groups(l.log()) {
			for _, pid := range remains(g) {
				pids = append(pids, strconv.Itoa(pid))
			}
		}
		state, _ := exec.Command("ps", "-o", "pid,ppid,pgid,stat,etime,command", "-p", strings.Join(pids, ",")).CombinedOutput()
		l.fail("停掉以后还留着：\n  %s\n%s", strings.Join(left, "\n  "), state)
	}
	copies, _ := filepath.Glob(l.home + "/tasks/" + l.task + "/rounds/*/*/tree")
	if len(copies) > 0 { // 每次检查铺的副本，用完就该删
		l.fail("停掉以后还留着 %d 份检查用的副本", len(copies))
	}
	// 停妥了，检查的登记就该一份不剩：收完才删登记，留着就是没收完（登记里的身份是两层的：组长、worker，见 job.go）
	if jobs, err := filepath.Glob(l.home + "/tasks/" + l.task + "/jobs/*.json"); err != nil || len(jobs) > 0 {
		l.fail("停妥了，检查的登记还留着 %d 份：%v %v", len(jobs), jobs, err)
	}
	seats, err := filepath.Glob(l.home + "/tasks/" + l.task + "/seats/*.json")
	if err != nil {
		l.fail("列不出座位登记：%v", err)
	}
	for _, f := range seats { // 座位的登记留着是对的（换代要用），登记着的进程要不在
		var r struct {
			Pid  int   `json:"pid"`
			Born int64 `json:"born"`
		}
		if err := json.Unmarshal([]byte(read(f)), &r); err != nil || r.Pid == 0 || r.Born == 0 {
			l.fail("座位登记 %s 读不出是谁：%v", f, err)
		} else if born(r.Pid) == r.Born {
			l.fail("登记着的 %s 还活着", f)
		}
	}
}

func (l *lab) verify(x expect) {
	l.Helper()
	for _, what := range l.audit(x) {
		l.dump()
		l.Errorf("%s", what)
	}
}

// audit 把对不上的一条一条列出来，空的是全对。核对自己的测试直接看它。
func (l *lab) audit(x expect) (wrong []string) {
	l.Helper()
	bad := func(format string, args ...any) { wrong = append(wrong, fmt.Sprintf(format, args...)) }
	segments := 1
	if n, ok := l.spec["segments"].(int); ok && n > 1 {
		segments = n
	}
	due := map[string]bool{}                         // 查出来的、还没办的意见
	gone := map[string]bool{}                        // 评审撤回了的：不重新查出来，就不许再派
	opened := map[string]bool{}                      // 最近一次评审还开着的
	again := map[string]bool{}                       // 哪封信里的哪条，办过了也可以再办
	did, items := map[string]int{}, map[string]int{} // 每封信、每件事办了几次
	owed := map[string]int{"start": segments}        // 该办的：开工就有几段，不等它办了才算
	asked := map[string][]string{}                   // 你交代过的每件事的原话，按种类
	got := map[string][]string{}                     // 信里送到、办掉了的原话，按种类
	texts := map[string]map[string]string{}          // 每封信里每件事的原话
	trees, codes := map[string]string{}, map[string]string{}
	var check, review *entry // 最近真的查完的一次
	var edited int64
	code, cases, sessions, fresh := "开工", "", 0, false
	contract, segment := 1, 1        // 照你做过的事自己算：现在是第几版约定、第几段
	round := func(e *entry) string { // 第几次交回：检查、评审在同一个尝试目录下
		_, rest, _ := strings.Cut(e.Out, "/rounds/")
		n, _, _ := strings.Cut(rest, "/")
		return n
	}
	passed := func(where string, seg int) {
		l.Helper()
		if check != nil && review != nil && round(check) != round(review) {
			bad("%s：放行用的检查和评审不是同一次交回的（%s 和 %s）", where, round(check), round(review))
		}
		for name, r := range map[string]*entry{"检查": check, "评审": review} {
			switch {
			case r == nil:
				bad("%s：%s从没查完过", where, name)
			case r.Code != code || canon(r.Cases) != canon(cases):
				bad("%s：%s查的是 %q %q，放行的是 %q %q", where, name, r.Code, r.Cases, code, cases)
			case fmt.Sprint(r.Contract) != strconv.Itoa(contract):
				bad("%s：%s查的是第 %v 版约定，现在是第 %d 版", where, name, r.Contract, contract)
			case r.Segment != strconv.Itoa(seg):
				bad("%s：%s查的是第 %s 段，该是第 %d 段", where, name, r.Segment, seg)
			case len(r.Fails)+len(r.Open) > 0:
				bad("%s：最近一次%s没过", where, name)
			case r.T < edited:
				bad("%s：改完代码以后没有重新%s", where, name)
			}
		}
	}
	for _, e := range l.log() {
		switch e.Ev {
		case "second-writer":
			bad("同时有两个能写的%s会话", e.Role)
		case "second-job":
			bad("同时有两个检查在跑")
		case "broken", "hook-failed":
			if e.Ev == "hook-failed" && x.hookDies && !slices.ContainsFunc(x.hookSays, func(s string) bool { return !strings.Contains(e.Stderr, s) }) {
				x.hookDies = false
				continue
			}
			bad("%s：%s %s", e.Ev, e.Error, e.Stderr)
		case "open":
			if len(e.Leaked) > 0 {
				bad("不该带进会话的环境变量：%v", e.Leaked)
			}
			if e.Resumed && !e.History {
				bad("说是接着原对话，原来的对话记录却不在：%s", e.Session)
			}
			if e.Role == "plan" {
				continue
			}
			fresh = !e.Resumed
			if fresh {
				sessions++
			}
		case "edit":
			if e.Role == "plan" {
				bad("规划那一格改了候选")
			}
			if e.Code != "" && e.Code != code { // 原样又写了一遍不算改
				code, edited = e.Code, e.T
			}
			if e.Cases != "" {
				cases, edited = e.Cases, e.T
				if !strings.HasPrefix(cases, "{") {
					cases = `{"A1.1":"` + e.Cases + `"}`
				}
			}
		case "job":
			if len(e.Leaked) > 0 {
				bad("%s 拿到了不该给它的环境变量：%v", e.Kind, e.Leaked)
			}
			if was, ok := trees[e.Tree]; ok && was != e.Code {
				bad("同一个指纹 %s，两份不同的代码", e.Tree)
			}
			trees[e.Tree] = e.Code
			if was, ok := codes[e.Code]; ok && was != e.Tree {
				bad("同一份代码 %q，两个不同的指纹", e.Code)
			}
			codes[e.Code] = e.Tree
		case "result":
			r := e
			switch {
			case e.Garbage != "":
			case e.Kind == "check":
				check = &r
				for _, p := range e.Fails {
					due[p], gone[p] = true, false
				}
			case e.Kind == "review":
				review = &r
				opened = map[string]bool{}
				for _, p := range e.Open {
					due[p], opened[p], gone[p] = true, true, false
				}
			case e.Kind == "appeal" && !e.Kept: // 评审撤回了：这一条从此不用办
				delete(due, e.Issue)
				delete(opened, e.Issue)
				gone[e.Issue] = true
			}
		case "read":
			texts[e.Letter] = e.Texts
			for _, i := range e.Items {
				// 办过的还可以再办一次，只有两种：换了新会话，没关的全给它；
				// 上次办完代码没变，还是最近查的那一份，那一份还是没过
				_, id, _ := strings.Cut(i, " ")
				for _, r := range []*entry{check, review} {
					if r != nil && r.T > edited && slices.Contains(append(slices.Clone(r.Fails), r.Open...), id) {
						again[e.Letter+" "+id] = true
					}
				}
				if fresh && opened[id] {
					again[e.Letter+" "+id] = true
				}
				if n := strings.TrimPrefix(i, "start "); n != i && n != "1" && e.Status == "有效" && !e.Receipt && items[i] == 0 {
					k, _ := strconv.Atoi(n)
					passed("进第 "+n+" 段", k-1)
				}
			}
		case "did":
			if did[e.Letter]++; did[e.Letter] > 1 {
				bad("第 %s 封信办了 %d 次", e.Letter, did[e.Letter])
			}
			for _, i := range e.Items {
				kind, id, _ := strings.Cut(i, " ")
				if kind != "fix" && kind != "ruled" {
					if items[i]++; items[i] > 1 {
						bad("%s 办了 %d 次", i, items[i])
					}
					items[kind]++
					if kind == "start" {
						segment, _ = strconv.Atoi(id)
					} else {
						got[kind] = append(got[kind], texts[e.Letter][i])
					}
					continue
				}
				if gone[id] {
					bad("第 %s 封信里的 %s 评审已经撤回了，又让办", e.Letter, i)
				}
				if !due[id] && !again[e.Letter+" "+id] {
					bad("第 %s 封信里的 %s 早就办过了，没有再查出来，又让办一次", e.Letter, i)
				}
				delete(due, id)
			}
			fresh = false
		case "user": // 记账的是你真的做了、而且收下了的动作，原话照记
			f := e.Args
			switch f[0] {
			case "answer":
				if f[2] == "2" { // 2 是先停下，不算答了
					continue
				}
				owed["answer"]++
				contract++
				text := f[2]
				if text == "1" {
					text = "删掉" // 选的是第一项，信里写的是那一项的字
				}
				asked["answer"] = append(asked["answer"], text)
			case "contract":
				owed["contract"]++
				contract, _ = strconv.Atoi(f[1])
				asked["contract"] = append(asked["contract"], f[2])
			case "rework":
				owed["rework"]++
				asked["rework"] = append(asked["rework"], f[2])
			case "decide":
				if f[2] == "keep" || f[2] == "fresh" {
					owed["word"]++
					asked["word"] = append(asked["word"], strings.Join(f[3:], ""))
				}
			case "merge":
				last := 1
				if segments > 1 {
					last = segments + 1 // 最后整体再查一遍
				}
				if segment != segments {
					bad("合并时只做到第 %d 段，一共 %d 段", segment, segments)
				}
				passed("合并", last)
			}
		}
	}
	for _, p := range x.dropped {
		delete(due, p)
	}
	for p := range due {
		bad("漏了：%s 查出来了，一直没有送到、办掉", p)
	}
	kinds := map[string]bool{}
	for k := range owed {
		kinds[k] = true
	}
	for k := range items {
		if !strings.Contains(k, " ") {
			kinds[k] = true
		}
	}
	for kind := range kinds {
		if items[kind] != owed[kind] {
			bad("漏了或者多了：%s 该办 %d 件，办了 %d 件", kind, owed[kind], items[kind])
		}
	}
	for kind, want := range asked { // 原话也要对得上，丢了、空了都不行
		have := slices.Clone(got[kind])
		slices.Sort(want)
		slices.Sort(have)
		if !slices.Equal(want, have) {
			bad("%s 你说的是 %q，信里送到的是 %q", kind, want, have)
		}
	}
	if want := max(1, x.sessions); x.sessions >= 0 && sessions != want {
		bad("新开了 %d 个会话，该是 %d 个", sessions, want)
	}
	var stuck []string
	for s := range l.stucks {
		stuck = append(stuck, s)
	}
	slices.Sort(stuck)
	slices.Sort(x.stuck)
	if !slices.Equal(stuck, x.stuck) {
		bad("碰到的卡住是 %v，该是 %v", stuck, x.stuck)
	}
	l.tidy(bad)
	return wrong
}

// tidy 看飞轮有没有动了不该动的：你的暂存区和分支。
func (l *lab) tidy(bad func(string, ...any)) {
	l.Helper()
	for _, a := range [][]string{{"diff", "--cached", "--quiet"}, {"diff", "--quiet", "main", "HEAD"}} {
		c := exec.Command("git", a...)
		c.Dir = l.tree
		if c.Run() != nil {
			bad("动了工作树的暂存区或者分支：git %v", a)
		}
	}
}

var crash = regexp.MustCompile(`(?m)^\s*(WARNING: DATA RACE|panic: .*|fatal error: .*|goroutine \d+ .*)$`)

// stackLine 是 Go 打出来的栈里的一行：函数那一行、前头带制表符的文件那一行、“created by”、省略了几帧，
// 还有 go 命令补的退出码。别的都不是，比如紧跟着的下一份竞态报告、另一句 panic、fatal error。
const stackLine = `(?:[\w./*()\[\]{}\-]+\(.*\)|created by .*|\.\.\.additional frames elided\.\.\.|\t.*|exit status \d+)`

// excuse 把安排好的那一种崩从文字里去掉，返回去掉了几次。去掉的只有那一句和它后面的栈：
// 同一个文件接着往下写时，栈和下一份报告之间可能没有空行，下一份报告不能跟着一起放过。
func (l *lab) excuse(text string) (rest string, times int) {
	if l.planned == "" {
		return text, 0
	}
	scene := func(first string) *regexp.Regexp {
		return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(first) + `.*\n?(?:\s*\[recovered\].*\n?)?(?:\n?goroutine \d+ \[[^\]\n]*\]:\n(?:` + stackLine + `(?:\n|$))*)*`)
	}
	if l.knockOn != "" {
		text = scene(l.knockOn).ReplaceAllString(text, "")
	}
	planned := scene(l.planned)
	return planned.ReplaceAllString(text, ""), len(planned.FindAllString(text, -1))
}

// crashedPanes 是各个格子里看得到的崩溃和竞态报告：裁判的报错打在自己那一格里。
func (l *lab) crashedPanes() (bad []string) {
	if l.server == nil {
		return nil
	}
	defer func() {
		if e := recover(); e != nil {
			bad = append(bad, fmt.Sprint("格子看不全：", e))
		}
	}()
	for _, p := range l.listBlocks(func(err error) {
		if err != nil {
			panic(err)
		}
	}) {
		if out, err := l.tryRex("capture", "-b", p.ID, "--trim"); err != nil {
			bad = append(bad, fmt.Sprint("格子看不到：", err))
		} else if text, _ := l.excuse(string(out)); crash.MatchString(text) {
			m := crash.FindString(text)
			bad = append(bad, "格子里有："+m)
		}
	}
	return bad
}

// crashedFiles 扫这块场地的整个数据目录：裁判、检查的组长、干活的、守着客户端的，输出都在里面。读不了也算不过。
func (l *lab) crashedFiles() (bad []string) {
	excused := 0
	err := filepath.WalkDir(l.home, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(b)
		text, n := l.excuse(text)
		excused += n
		if m := crash.FindString(text); m != "" {
			bad = append(bad, fmt.Sprintf("%s 里有：%s", path, m))
		}
		return nil
	})
	if err != nil {
		bad = append(bad, fmt.Sprint("没扫完：", err))
	}
	if excused > max(1, l.plannedTimes) {
		bad = append(bad, fmt.Sprintf("安排崩 %d 次，崩了 %d 次", max(1, l.plannedTimes), excused))
	}
	return bad
}

func canon(cases string) string {
	var m map[string]any
	json.Unmarshal([]byte(cases), &m)
	b, _ := json.Marshal(m)
	if string(b) == "null" {
		return ""
	}
	return string(b)
}

// doors 两种敲门各跑一遍。
func doors(t *testing.T, f func(t *testing.T, l *lab)) {
	t.Helper()
	t.Parallel()
	for _, door := range []string{"claude", "codex"} {
		t.Run(door, func(t *testing.T) {
			t.Parallel()
			f(t, newLab(t, door, host()))
		})
	}
}
