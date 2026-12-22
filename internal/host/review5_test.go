package host

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则六：开关格，已经发出去没确认的，不当成没发；凭据留到办完。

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
			rex := task.Config.MS.Rex
			defer func() { task.Config.MS.Rex = rex }()
			if waiter == "等待者还在" {
				task.Put(task.Home+"/release", nil, 0o600)
			} else {
				h.Visible() // 新脚本头一回跑要慢，先跑热
				task.Config.MS.Rex = 500
			}
			first := task.Try(func() { task.Check(h.Open("dev", 1)) })
			if first == nil {
				t.Fatal("没摆成要验的样子：没有回执却说开好了")
			}
			task.Config.MS.Rex = rex
			task.Put(task.Home+"/release", nil, 0o600)
			gen := h.Panes["dev"].Gen
			proc.MustLock(gen.Receipt(), time.Now().Add(10*time.Second)).Close() // CLI 没了，锁才放
			if b, err := os.ReadFile(gen.Receipt()); err != nil || len(b) != 0 || strings.Count(s4Actions(), "\n") != 1 {
				t.Fatalf("没摆成要验的样子：回执 %q %v，动作 %q，头一次说 %v", b, err, s4Actions(), first)
			}
			next := task.Try(func() { task.Check(Load(false).Open("dev", 1)) })
			if n := strings.Count(s4Actions(), "\n"); n != 1 {
				t.Fatalf("头一次的结果不明（%v），接手的又开了一格：一共 %d 次，%v；登记里的提醒：%q", first, n, next, Load(false).Notice)
			}
			// 不能就此卡死：人看过了、明确要重开这一格，就照样开得出来
			if err := task.Try(func() {
				h := Load(false)
				task.Check(h.Reconcile(time.Now().Add(2*time.Second), "dev"))
				task.Check(h.Open("dev", 1))
			}); err != nil || strings.Count(s4Actions(), "\n") != 2 {
				t.Errorf("人明确要重开，还是开不出来：%v，动作 %q", err, s4Actions())
			}
		})
	}
}

// 开格的命令一直不退，回执锁就一直在它手里。接手的人要说得出是哪个进程、在做什么，人才知道怎么办（第五轮评审 G-F23）。
func TestHungOpenIsNamedNotKilled(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"}]}'`)
	sim := task.Home + "/simulator"
	b, _ := os.ReadFile(sim)
	task.Put(sim, []byte(strings.Replace(string(b), `>> actions;`,
		`>> actions; echo $$ > cli.tmp; mv cli.tmp cli; while test ! -e release; do sleep 0.05; done; exit 1;`, 1)), 0o700)
	delete(h.Blocks, "dev")
	h.Save()
	rex := task.Config.MS.Rex
	defer func() { task.Config.MS.Rex = rex }()
	h.Visible() // 先跑热
	task.Config.MS.Rex = 1000
	first := task.Try(func() { task.Check(h.Open("dev", 1)) })
	receipt := h.Panes["dev"].Gen.Receipt()
	defer func() { // 放它走，等锁放开才算收干净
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
		t.Fatalf("没摆成要验的样子：开格说 %v，CLI %d", first, pid)
	}
	// 找回、重开、再开各来一次，等的时间都超过一次改格的期限：说得出是哪个进程、在做什么；开关格的命令照旧不杀
	for what, f := range map[string]func(){
		"找回": func() { task.Check(Load(false).Reconcile(time.Now().Add(1500*time.Millisecond), "find")) },
		"重开": func() { task.Check(Load(false).Reconcile(time.Now().Add(1500*time.Millisecond), "dev")) },
		"再开": func() { task.Check(Load(false).Open("dev", 1)) },
	} {
		if err := task.Try(f); err == nil || !strings.Contains(err.Error(), task.Num(pid)) || !strings.Contains(err.Error(), "split") {
			t.Errorf("%s：开格的命令还卡着，该点名是哪个进程（%d）、在做什么（split），说的是：%v", what, pid, err)
		}
		if !cli.Alive() {
			t.Fatalf("%s：开关格的命令不许杀，它却没了", what)
		}
	}
	if n := strings.Count(s4Actions(), "\n"); n != 1 {
		t.Errorf("上一次还没放手就又开了：%d 次", n)
	}
}

// 抢输的那一格在两次列格之间从 other 挪到 s，头一次两边都没看到它。以后看得见了，赢家要收掉它；
// 赢家退了以后，找回也要收得掉它，不能卡在“尚未确认退出”（第五轮评审 G-F32）。
func r5Lost(t *testing.T) (*Host, *proc.Judge, Pane) {
	h := s4Rex(t, `if test "$5" = other; then echo '{"blocks":[]}'
    elif test ! -e listed; then touch listed; echo '{"blocks":[{"block_id":"mine"},{"block_id":"editor"}]}'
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
	h.CloseLost(j) // 正好漏看的那一眼
	if _, err := os.Stat(task.Home + "/listed"); err != nil || s4Actions() != "" || h.Panes["run"].Phase != "closing" {
		t.Fatalf("没摆成要验的样子：%v %q %+v", err, s4Actions(), h.Panes["run"])
	}
	if !h.HasBlock("loser") {
		t.Fatal("没摆成要验的样子：第二眼该看得见它")
	}
	return h, j, p
}

func TestWinnerClosesLoserThatMoved(t *testing.T) {
	h, j, p := r5Lost(t)
	for range 3 {
		h.CloseLost(j)
	}
	if s4Actions() != "block close\n" {
		_, err := os.Stat(p.Gen.Lost())
		t.Errorf("输的那一格又看得见了，看了三眼都没收：动作 %q，登记 %+v，凭据 %v", s4Actions(), h.Panes["run"], err)
	}
}

func TestFindAfterWinnerOfMovedLoserExits(t *testing.T) {
	_, _, _ = r5Lost(t)
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Record{PID: os.Getpid(), Born: 1, Block: "mine"}, Gen: "p1", JudgeGen: "j1"})
	run := task.Config.MS.Run
	defer func() { task.Config.MS.Run = run }()
	task.Config.MS.Run = 300 // 模拟的 Rex 不会真起 fw run
	err := task.Try(func() { Load(false).Wake(true) })
	if s4Actions() == "" {
		t.Errorf("赢家退了，找回既没关旧格也没开新格：%v", err)
	}
}

// 凭据留着，不等于每一眼都把所有会话列一遍：输的那一格要是真的没了，后面的几眼不能每眼都去全量重查；
// 不相干的会话偶尔列不出，也不能算成这件事读不明。
func TestLoserThatIsGoneCostsNoFullListing(t *testing.T) {
	h, j, _ := r5Lost(t)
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
