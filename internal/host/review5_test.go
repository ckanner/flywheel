package host

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则六：开关格，已经发出去没确认的，不当成没发；凭据留到办完。

// 开格要分两步记：编号发了、命令还没交给 Rex；命令已经交出去了。头一种死在半路，一定没开过，下一个来的照样自动开，
// 不许请人动手；后一种见下一条。两种留下的都是空回执、锁放了，只看回执分不出来（第五轮评审 G-F06，交叉审 AU06）。
// 今天就过，防退步：把空回执一律当成“可能开了”，这条就红。
func TestOpenThatNeverReachedRexIsRetried(t *testing.T) {
	for _, next := range []string{"开格", "先对账再开格"} {
		t.Run(next, func(t *testing.T) {
			h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"}]}'`)
			delete(h.Blocks, "dev")
			h.Save()
			dead := fmt.Errorf("开格的死在这里")
			err := task.Try(func() { h.OpenWith("dev", 1, func(task.Generation) { task.Check(dead) }) })
			p := Load().Panes["dev"]
			if b, e := os.ReadFile(p.Receipt()); err == nil || !strings.Contains(err.Error(), dead.Error()) || p.Phase != "opening" || e != nil || len(b) != 0 || s4Actions() != "" {
				t.Fatalf("没摆成要验的样子：%v，登记 %+v，回执 %q %v，动作 %q", err, p, b, e, s4Actions())
			}
			err = task.Try(func() {
				h := Load()
				if next == "先对账再开格" { // 裁判平常每一眼先对账
					task.Check(h.Reconcile(time.Now().Add(2*time.Second), ""))
				}
				task.Check(h.Open("dev", 1))
			})
			if n := strings.Count(s4Actions(), "\n"); err != nil || n != 1 || Load().Panes["dev"].Phase != "ready" {
				t.Errorf("命令根本没交给 Rex，该自己接着开一格，不用请人：开了 %d 次，%v，登记 %+v", n, err, Load().Panes["dev"])
			}
		})
	}
}

// r5Wait 从两秒起，忙得还没轮到动格子就到期了，换一倍的期限再来：到期的那一刻，命令一定已经交给 Rex 了。
func r5Wait(t *testing.T, do func() error) (first error) {
	t.Helper()
	rex := task.Config.MS.Rex
	defer func() { task.Config.MS.Rex = rex }()
	for task.Config.MS.Rex = 2000; task.Config.MS.Rex <= 64000; task.Config.MS.Rex *= 2 {
		if first = do(); s4Actions() != "" {
			return first
		}
	}
	t.Fatalf("没摆成要验的样子：期限放到一分钟，还没轮到动格子：%v", first)
	return nil
}

// 开格的命令在 Rex 那边已经生效，命令行却在写回执之前自己没了（被杀、崩了）。回执是空的、锁放了，
// 没有任何凭据能说“没开过”：自动的那一条路不许再开一格（第五轮评审 G-F06）。
func TestLostReceiptIsNotReopenedOnItsOwn(t *testing.T) {
	for _, waiter := range []string{"等待者还在", "等待者先到期走了"} {
		t.Run(waiter, func(t *testing.T) {
			// 格子 new 真的开出来了，列得到；里面的 sh 还没跑，所以没有起动登记也没有进程号。
			h := s4Rex(t, `if test -e created; then echo '{"blocks":[{"block_id":"wheel"},{"block_id":"new"}]}'; else echo '{"blocks":[{"block_id":"wheel"}]}'; fi`)
			sim := task.Home + "/simulator"
			b, _ := os.ReadFile(sim)
			// 第一次：格子已经开了，等测试放行后被杀，一个字都没写出来。以后的照常。
			task.Put(sim, []byte(strings.Replace(string(b), `>> actions;`,
				`>> actions; if test ! -e created; then touch created; while test ! -e release; do sleep 0.02; done; kill -9 $$; fi;`, 1)), 0o700)
			delete(h.Blocks, "dev")
			h.Save()
			var first error
			if waiter == "等待者还在" {
				task.Put(task.Home+"/release", nil, 0o600)
				first = task.Try(func() { task.Check(h.Open("dev", 1)) })
			} else {
				h.Visible() // 新脚本头一回跑要慢，先跑热
				first = r5Wait(t, func() error { return task.Try(func() { task.Check(Load().Open("dev", 1)) }) })
			}
			if first == nil {
				t.Fatal("没摆成要验的样子：没有回执却说开好了")
			}
			h = Load()
			task.Put(task.Home+"/release", nil, 0o600)
			gen := h.Panes["dev"].Gen
			proc.MustLock(gen.Receipt(), time.Now().Add(10*time.Second)).Close() // CLI 没了，锁才放
			if b, err := os.ReadFile(gen.Receipt()); err != nil || len(b) != 0 || strings.Count(s4Actions(), "\n") != 1 {
				t.Fatalf("没摆成要验的样子：回执 %q %v，动作 %q，头一次说 %v", b, err, s4Actions(), first)
			}
			for n := range 3 { // 不止头一回：接手的、它的下一眼、再换一个接手的，都不开，也都说得出是哪一格
				next := task.Try(func() { task.Check(Load().Open("dev", 1)) })
				if n := strings.Count(s4Actions(), "\n"); n != 1 {
					t.Fatalf("头一次的结果不明（%v），接手的又开了一格：一共 %d 次，%v；登记里的提醒：%q", first, n, next, Load().Notice)
				}
				if next == nil { // 答一声“开好了”，那一格就一直没有，谁也不知道在等人
					t.Fatalf("第 %d 回：没再开是对的，可是答的是开好了", n+1)
				}
				if said := next.Error(); !strings.Contains(said, string(gen)) && !strings.Contains(said, "dev") {
					t.Errorf("第 %d 回：没再开是对的，可是没说明白停在哪一格：%q", n+1, said)
				}
			}
			// 不能就此卡死：人看过了、明确要重开这一格，就照样开得出来。敲 reopen 和敲 find 一样
			retry := map[string]string{"等待者还在": "dev", "等待者先到期走了": "find"}[waiter]
			if err := task.Try(func() {
				h := Load()
				task.Check(h.Reconcile(time.Now().Add(2*time.Second), retry))
				task.Check(h.Open("dev", 1))
			}); err != nil || strings.Count(s4Actions(), "\n") != 2 {
				t.Errorf("人明确要重开（%s），还是开不出来：%v，动作 %q", retry, err, s4Actions())
			}
		})
	}
}

// r5Since 认得出“什么时候起的”：写几点几分，或者写多久以前、已经多久，都算。等了多久是另一回事，不算。
var r5Since = regexp.MustCompile(`\d{1,2}:\d{2}|(已|起|跑)\D{0,8}\d[\d.]*\s*(ms|s|m|h|毫秒|秒|分|小时)|\d[\d.]*\s*(ms|s|m|h|毫秒|秒|分钟|小时)前`)

// r5Doing “在做什么”写 rex 的动作名，写中国话，都行。
var r5Doing = map[string]*regexp.Regexp{
	"split": regexp.MustCompile(`split|开[^，。；]{0,12}格|开窗`),
	"close": regexp.MustCompile(`close|关[^，。；]{0,12}格|关窗`),
}

// 开格、关格的命令一直不退，回执锁就一直在它手里。接手的人要说得出是哪个进程、在做什么、什么时候起的，人才知道怎么办（第五轮评审 G-F23）。
func TestHungOpenIsNamedNotKilled(t *testing.T) {
	for _, doing := range []string{"split", "close"} {
		t.Run(doing, func(t *testing.T) { r5Hung(t, doing) })
	}
}

func r5Hung(t *testing.T, doing string) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"},{"block_id":"editor"}]}'`)
	sim := task.Home + "/simulator"
	b, _ := os.ReadFile(sim)
	task.Put(sim, []byte(strings.Replace(string(b), `>> actions;`,
		`>> actions; echo $$ > cli.tmp; mv cli.tmp cli; while test ! -e release; do sleep 0.05; done; exit 1;`, 1)), 0o700)
	start := func() { task.Check(h.Open("dev", 1)) }
	if doing == "close" {
		h.Panes["dev"] = Pane{Gen: "d1", Phase: "ready", Block: "editor", Launch: 1}
		task.Put(h.Panes["dev"].Receipt(), []byte(`{"block_ids":["editor"]}`), 0o600)
		start = func() { h.Close("dev") }
	} else {
		delete(h.Blocks, "dev")
	}
	h.Save()
	h.Visible() // 先跑热
	var receipt string
	first := r5Wait(t, func() error {
		h = Load()
		err := task.Try(start)
		receipt = Load().Panes["dev"].Gen.Receipt()
		return err
	})
	rex := task.Config.MS.Rex
	defer func() { task.Config.MS.Rex = rex }()
	task.Config.MS.Rex = 2000 // 接手的也不必久等
	defer func() {            // 放它走，等锁放开才算收干净
		task.Put(task.Home+"/release", nil, 0o600)
		proc.MustLock(receipt, time.Now().Add(10*time.Second)).Close()
	}()
	var pid int
	for end := time.Now().Add(5 * time.Second); pid == 0 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(task.Home + "/cli")
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	cli := proc.Lookup(pid)
	if first == nil || !cli.Alive() {
		t.Fatalf("没摆成要验的样子：头一回说 %v，CLI %d", first, pid)
	}
	// 接手的各来一次：说得出是哪个进程、在做什么、什么时候起的；开关格的命令照旧不杀
	next := map[string]func(){
		"找回": func() { task.Check(Load().Reconcile(time.Now().Add(1500*time.Millisecond), "find")) },
		"重开": func() { task.Check(Load().Reconcile(time.Now().Add(1500*time.Millisecond), "dev")) },
		"再开": func() { task.Check(Load().Open("dev", 1)) },
	}
	if doing == "close" { // 正在关的，不是等回执：再关、换一格才碰得到它
		next = map[string]func(){"再关": func() { Load().Close("dev") }, "换一格": func() { task.Check(Load().Open("dev", 2)) }}
	}
	for what, f := range next {
		if err := task.Try(f); err == nil || !strings.Contains(err.Error(), task.Num(pid)) || !r5Doing[doing].MatchString(strings.ReplaceAll(err.Error(), receipt, "")) {
			t.Errorf("%s：开关格的命令还卡着，该点名是哪个进程（%d）、在做什么（%s），说的是：%v", what, pid, doing, err)
		} else if said := strings.ReplaceAll(err.Error(), string(Load().Panes["dev"].Gen), ""); !r5Since.MatchString(said) {
			t.Errorf("%s：没说这条命令是什么时候起的：%s", what, said)
		}
		if !cli.Alive() {
			t.Fatalf("%s：开关格的命令不许杀，它却没了", what)
		}
	}
	if n := strings.Count(s4Actions(), "\n"); n != 1 {
		t.Errorf("上一次还没放手就又开了：%d 次", n)
	}
}

// 抢输的那一格正在两个会话之间挪，头几眼两边都没看到它（漏看几眼，由叫的人定）。以后看得见了，赢家要收掉它；
// 赢家退了以后，找回也要收得掉它，不能卡在“尚未确认退出”（第五轮评审 G-F32）。
func r5Lost(t *testing.T, misses int) (*Host, *proc.Judge, Pane) {
	h := s4Rex(t, `if test "$5" = other; then echo '{"blocks":[]}'
    elif test ! -e seen; then touch listed; echo '{"blocks":[{"block_id":"mine"},{"block_id":"editor"}]}'
    else echo '{"blocks":[{"block_id":"mine"},{"block_id":"editor"},{"block_id":"loser"}]}'; fi`)
	sim := task.Home + "/simulator"
	b, _ := os.ReadFile(sim)
	const one = `[{"session_id":"s"}]`
	task.Put(sim, []byte(strings.Replace(string(b), one, `[{"session_id":"s"},{"session_id":"other"}]`, 1)), 0o700)
	me := proc.Self()
	me.Block = "mine"
	j := &proc.Judge{Record: me, Parent: me, RunGen: "p1", Gen: "j1"}
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: me, Gen: "p1", JudgeGen: "j1"})
	p := Pane{Gen: "r1", Phase: "ready", Block: "loser"}
	h.Blocks["run"], h.Panes["run"] = "mine", p
	h.Save()
	task.Put(p.Receipt(), []byte(`{"block_ids":["loser"]}`), 0o600)
	task.Save(p.Gen.Lost(), proc.LostRun{Record: proc.Record{PID: os.Getpid(), Born: 1, Block: "loser"}, Winner: "p1"})
	for range misses { // 正好漏看的那几眼
		h.CloseLost(j)
	}
	_, err := os.Stat(task.Home + "/listed")
	task.Put(task.Home+"/seen", nil, 0o600)
	if err != nil || s4Actions() != "" {
		t.Fatalf("没摆成要验的样子：%v %q %+v", err, s4Actions(), h.Panes["run"])
	}
	if !h.HasBlock("loser") {
		t.Fatal("没摆成要验的样子：第二眼该看得见它")
	}
	return h, j, p
}

func TestWinnerClosesLoserThatMoved(t *testing.T) {
	for _, misses := range []int{1, 6} { // 漏看几眼都一样，凭据留到真的关掉
		h, j, p := r5Lost(t, misses)
		for end := time.Now().Add(20 * time.Second); s4Actions() == "" && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			h.CloseLost(j) // 隔多久再查由程序定，只要最后收得掉
		}
		if s4Actions() != "block close\n" {
			_, err := os.Stat(p.Gen.Lost())
			t.Errorf("漏看了 %d 眼，输的那一格又看得见了，一直没收：动作 %q，登记 %+v，凭据 %v", misses, s4Actions(), h.Panes["run"], err)
		}
	}
}

func TestFindAfterWinnerOfMovedLoserExits(t *testing.T) {
	_, _, _ = r5Lost(t, 1)
	sim := task.Home + "/simulator"
	b, _ := os.ReadFile(sim)
	task.Put(sim, []byte(strings.Replace(string(b), `>> actions;`, `>> actions; echo "$*" >> whole;`, 1)), 0o700)
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Record{PID: os.Getpid(), Born: 1, Block: "mine"}, Gen: "p1", JudgeGen: "j1"})
	run := task.Config.MS.Run
	defer func() { task.Config.MS.Run = run }()
	task.Config.MS.Run = 300 // 模拟的 Rex 不会真起 fw run
	err := task.Try(func() { Load().Wake(true) })
	whole, _ := os.ReadFile(task.Home + "/whole")
	closed, opened, _ := strings.Cut(string(whole), "\n")
	if got := s4Actions(); !strings.HasSuffix(closed, " block close loser") || strings.Contains(opened, " close ") || !strings.HasPrefix(got, "block close\n") || strings.Count(got, "\n") != 2 {
		t.Errorf("赢家退了，按找回该先关掉还在的旧格、再开一格新的，动过的格子 %q：%v", got, err)
	}
}

// 凭据留着，不等于每一眼都把所有会话列一遍：输的那一格要是真的没了，后面的几眼不能每眼都去全量重查；
// 不相干的会话偶尔列不出，也不能算成这件事读不明。
func TestLoserThatIsGoneCostsNoFullListing(t *testing.T) {
	h, j, _ := r5Lost(t, 1)
	sim := task.Home + "/simulator"
	b, _ := os.ReadFile(sim)
	s := strings.Replace(string(b), `,{"block_id":"loser"}`, "", 1) // 真的没了
	s = strings.Replace(s, `if test "$5" = other; then echo '{"blocks":[]}'`, `if test "$5" = other; then echo x >> full; exit 1`, 1)
	if s == string(b) || strings.Contains(s, "loser") || !strings.Contains(s, ">> full") {
		t.Fatal("没摆成要验的样子：模拟的 Rex 没改成")
	}
	task.Put(sim, []byte(s), 0o700)
	const looks = 10
	for range looks {
		if err := task.Try(func() { h.CloseLost(j) }); err != nil {
			t.Fatalf("不相干的会话列不出，却报成这件事的错：%v", err)
		}
	}
	full, _ := os.ReadFile(task.Home + "/full")
	if n := strings.Count(string(full), "x"); n > looks/2 {
		t.Errorf("输的那一格早就没了，看了 %d 眼，有 %d 眼把别的会话也列了一遍", looks, n)
	}
}
