package host

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第 7 段：每开一格先发一个号，回执、启动身份都按这个号放。哪一格归飞轮、能不能关，只认这一代自己的开窗回执。

// 开格的命令还在写回执（拿着锁、只写了一半）：接手的人不认、不另开；写完放锁，认回的就是那一格。
func TestClaimWaitsForPendingReceipt(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"},{"block_id":"opened"}]}'`)
	t.Setenv("REX_BLOCK", "wheel")
	p := Pane{Gen: "d1", Phase: "opening", Launch: 1}
	h.Panes["dev"] = p
	delete(h.Blocks, "dev")
	h.Save()
	task.Put(p.Receipt(), nil, 0o600)
	f := proc.MustLock(p.Receipt(), time.Time{})
	f.WriteString(`{"block_ids":["ope`)
	if err := task.Try(func() { _, err := Claim(); task.Check(err) }); err == nil {
		t.Error("回执还没写完，就认领好了")
	}
	if s4Actions() != "" {
		t.Errorf("回执还没写完，又去动了格子：%s", s4Actions())
	}
	f.WriteString(`ned"]}`)
	f.Close()
	got, err := Claim()
	if err != nil || got.Blocks["dev"] != "opened" || got.Panes["dev"].Block != "opened" || s4Actions() != "" {
		t.Errorf("写完以后认回的是 %+v，%v，动过格子：%q", got, err, s4Actions())
	}
}

// 旧一代的人手里还拿着旧登记，盘上已经换了代：它迟到的回执不能盖掉新的，也不能去关新的那一格。
func TestLateReceiptCannotReplaceCurrentPane(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"},{"block_id":"new"},{"block_id":"late"}]}'`)
	old := Pane{Gen: "d1", Phase: "opening", Launch: 1}
	h.Panes["dev"] = old
	h.Save()
	stale := Load(false)
	h.Panes["dev"] = Pane{Gen: "d2", Phase: "ready", Block: "new", Launch: 1}
	h.Blocks["dev"] = "new"
	h.Save()
	task.Put(old.Receipt(), []byte(`{"block_ids":["late"]}`), 0o600)
	for what, f := range map[string]func(){
		"收回执": func() { task.Check(stale.Reconcile(time.Now().Add(time.Second), "")) },
		"关格":  func() { stale.Close("dev") },
	} {
		if err := task.Try(f); err == nil {
			t.Errorf("旧一代迟到来%s，没被拦住", what)
		}
	}
	if now := Load(false); now.Panes["dev"].Block != "new" || now.Blocks["dev"] != "new" || s4Actions() != "" {
		t.Errorf("旧一代动了新的：%+v，%q", now, s4Actions())
	}
}

// 只知道这一格在哪、没有开窗回执的（你手动跑的、认回来的），一律不关。
func TestManualBlockNeverGrantsOwnership(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"},{"block_id":"editor"}]}'`)
	h.Close("dev")
	h.Panes["dev"] = Pane{Gen: "d1", Phase: "attached", Launch: 1}
	h.Save()
	h.Close("dev")
	if s4Actions() != "" {
		t.Errorf("没有开窗回执，也去关了格子：%s", s4Actions())
	}
}

// 关格的命令还在做，你按暂停打断了等待，马上换一个人来接：等它做完，只关这一次，关完才许开新的。
func TestInterruptedCloseIsNotRepeated(t *testing.T) {
	h := s4Rex(t, `if test -e closed; then echo '{"blocks":[{"block_id":"wheel"}]}'; else echo '{"blocks":[{"block_id":"wheel"},{"block_id":"editor"}]}'; fi`)
	sim := task.Home + "/simulator"
	b, _ := os.ReadFile(sim)
	task.Put(sim, []byte(strings.Replace(string(b), `>> actions;`, `>> actions; if test "$2" = block; then sleep 1.2; touch closed; exit 0; fi;`, 1)), 0o700)
	h.Panes["dev"] = Pane{Gen: "d1", Phase: "ready", Block: "editor", Launch: 1}
	h.Save()
	rex := task.Config.MS.Rex
	defer func() { task.Config.MS.Rex = rex }()
	h.Visible()              // 新脚本头一回跑要慢几百毫秒，先跑热
	task.Config.MS.Rex = 500 // 等半秒就不等了，命令照做
	if err := task.Try(func() { h.Close("dev") }); err == nil {
		t.Fatal("没摆成要验的样子：没等到就该报结果未知")
	}
	task.Config.MS.Rex = rex
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		next := Load(false)
		var failed error
		if err := task.Try(func() { failed = next.Open("dev", 2) }); err == nil && failed == nil {
			break
		}
	}
	lines := strings.Split(strings.TrimSpace(s4Actions()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "block close") || strings.HasPrefix(lines[1], "block") {
		t.Errorf("该是关一次、开一次，实际：%q", lines)
	}
	if _, err := os.Stat(task.Home + "/closed"); err != nil {
		t.Error("旧的还没关完，新的就开了")
	}
}

// 命令说成功了，却什么都没回：格子可能已经开了。自动的怎么来都不再开；人明说找回，才留底、核对、再开。
func TestSuccessfulEmptyReceiptRequiresRecovery(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"}]}'`)
	sim := task.Home + "/simulator"
	b, _ := os.ReadFile(sim)
	task.Put(sim, []byte(strings.Replace(string(b), `>> actions;`, `>> actions; test -e silent && exit 0;`, 1)), 0o700)
	task.Put(task.Home+"/silent", nil, 0o600)
	delete(h.Blocks, "dev")
	h.Save()
	for range 3 {
		if err := task.Try(func() { task.Check(Load(false).Open("dev", 1)) }); err == nil {
			t.Fatal("没有回执，却说开好了")
		}
	}
	if n := strings.Count(s4Actions(), "\n"); n != 1 {
		t.Errorf("没有回执，自动又开了：一共 %d 次", n)
	}
	task.Remove(task.Home + "/silent")
	again := Load(false)
	if err := again.Reconcile(time.Now().Add(time.Second), "find"); err != nil {
		t.Fatal(err)
	}
	if err := again.Open("dev", 1); err != nil || Load(false).Blocks["dev"] != "new" {
		t.Errorf("明说找回以后还是开不出来：%v %+v", err, Load(false).Blocks)
	}
}

// 登记着“正在开”，回执文件却不见了：不等于没开过。报出是哪个文件，不补一个空的接着开。
func TestMissingReceiptIsNotEmpty(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"}]}'`)
	p := Pane{Gen: "d1", Phase: "opening", Launch: 1}
	h.Panes["dev"] = p
	h.Save()
	err := task.Try(func() { task.Check(h.Open("dev", 1)) })
	if err == nil || !strings.Contains(err.Error(), p.Receipt()) || s4Actions() != "" {
		t.Errorf("回执不见了，说的是 %v，动过格子：%q", err, s4Actions())
	}
}

// 分格开不成、改开标签：是另一次，另发一个号，另用一份回执。
func TestFallbackUsesFreshGeneration(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"}]}'`)
	sim := task.Home + "/simulator"
	b, _ := os.ReadFile(sim)
	task.Put(sim, []byte(strings.Replace(string(b), `echo "$2 $3" >> actions;`,
		`echo "$2 $3" >> actions; for a in "$@"; do case "$a" in FW_PANE_GEN=*) echo "$a" >> gens;; esac; done; test "$2" = split && exit 1;`, 1)), 0o700)
	delete(h.Blocks, "dev")
	h.Save()
	if err := h.Open("dev", 1); err != nil {
		t.Fatal(err)
	}
	g, _ := os.ReadFile(task.Home + "/gens")
	gens := strings.Fields(string(g))
	if len(gens) != 2 || gens[0] == gens[1] || !strings.HasSuffix(gens[1], "="+string(h.Panes["dev"].Gen)) {
		t.Errorf("两次开格用的号：%v，现在认的是 %s", gens, h.Panes["dev"].Gen)
	}
}

// 迟到的旧座位：盘上已经换了代，它一醒来就该自己退，不登记、不碰新一代。
func TestStalePaneCannotRegister(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[]}'`)
	h.Panes["dev"] = Pane{Gen: "d2", Phase: "ready", Block: "editor", Launch: 2}
	h.Save()
	for name, c := range map[string]struct {
		gen    string
		launch int
		want   bool
	}{"旧一代": {"d1", 2, false}, "启动编号不对": {"d2", 1, false}, "正是这一代": {"d2", 2, true}} {
		t.Setenv("FW_PANE_GEN", c.gen)
		if got := proc.Starting("dev", c.launch); got != c.want {
			t.Errorf("%s：让不让登记，说的是 %v", name, got)
		}
	}
	if _, err := os.Stat(task.Generation("d1").Starting()); err == nil {
		t.Error("旧一代还是留下了启动身份")
	}
}
