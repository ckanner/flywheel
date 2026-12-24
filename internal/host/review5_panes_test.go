package host

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 原则六剩下的三样：开格、收格做到一半人没了，留下的东西有人接着收（R01–R03）。

func r5Kept(path string) bool { _, err := os.Lstat(path); return err == nil }

// 空回执已经建了，host.json 还没存就死了：哪儿都没记着这个号，命令也没发出去。以后有人收，不会每死一次多一个目录。
// 别人起到一半的那一代，登记的进程还活着，不许当成没主的收掉。
func TestPaneIssuedButNeverSavedIsCollected(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"editor"}]}'`)
	left, busy, odd, now := Pane{Gen: "1000-dead"}, Pane{Gen: "1001-busy"}, Pane{Gen: "1002-odd"}, Pane{Gen: "1003-now", Phase: "opening"}
	strange := Pane{Gen: "1004-strange"}
	for _, p := range []Pane{left, busy, odd, now, strange} {
		task.Put(p.Receipt(), nil, 0o600)
	}
	note := strange.Gen.PaneDir() + "/别人放的.txt"
	task.Put(note, []byte("别删"), 0o600)
	task.Save(busy.Starting(), proc.Self())
	task.Put(odd.Starting(), []byte(`{"pid":`), 0o600) // 认不出是谁的
	h.Panes["dev"] = now                               // 登记着的、正在开的
	delete(h.Blocks, "dev")
	h.Save()
	lock := proc.MustLock(task.Dir+"host.lock", time.Now().Add(time.Second))
	task.Try(func() { Load().Collect(false) })
	if !r5Kept(left.Receipt()) {
		t.Error("有人拿着登记锁，这个目录可能正是他刚建的、还没来得及记，却被收了")
	}
	lock.Close()
	for range 3 {
		Load().Collect(false)
	}
	if r5Kept(left.Gen.PaneDir()) {
		t.Errorf("没主的那一代一直留着：%s", left.Gen.PaneDir())
	}
	if !r5Kept(busy.Starting()) {
		t.Error("登记的进程还活着，它那一代却被收了")
	}
	if !r5Kept(odd.Starting()) {
		t.Error("登记读不懂，说不清是谁的，却被收了")
	}
	if b, _ := os.ReadFile(note); string(b) != "别删" {
		t.Error("目录里有认不出的文件，不是飞轮放的，却被收了")
	}
	if !r5Kept(now.Receipt()) {
		t.Error("host.json 里登记着的这一代，却被收了")
	}
	if s4Actions() != "" {
		t.Errorf("收目录不该动格子：%q", s4Actions())
	}
}

// 坏回执已经备份、host.json 也记了“说不清”，删原件之前死了。以后换了一代，坏的原件照样有人删，备份留着给人看。
func TestBadReceiptLeftBehindIsCollected(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"mine"}]}'`)
	old, now := Pane{Gen: "1000-old", Phase: "unknown"}, Pane{Gen: "1001-now", Phase: "ready", Block: "mine"}
	bare := Pane{Gen: "0999-bare", Phase: "unknown"} // 坏了，还没备份就死了：内容不许丢
	task.Put(bare.Receipt(), []byte(`{"block_ids":["ed`), 0o600)
	other := Pane{Gen: "0998-other", Phase: "unknown"} // 备份的是另一份内容，等于没备份
	task.Put(other.Receipt(), []byte(`{"block_ids":["later`), 0o600)
	task.Put(other.Receipt()+".bad", []byte(`{"block_ids":["earl`), 0o600)
	for _, path := range []string{old.Receipt(), old.Receipt() + ".bad"} {
		task.Put(path, []byte(`{"block_ids":`), 0o600)
	}
	task.Put(now.Receipt(), []byte(`{"block_ids":["mine"]}`), 0o600)
	h.Blocks["dev"], h.Panes["dev"] = "mine", now
	h.Retired = map[task.Generation]string{old.Gen: "", bare.Gen: "", other.Gen: ""}
	h.Save()
	for range 3 {
		Load().Collect(false)
	}
	if r5Kept(old.Receipt()) {
		t.Errorf("坏回执早备份过了，原件一直没人删，整代都收不掉：%s", old.Receipt())
	}
	if !r5Kept(old.Receipt() + ".bad") {
		t.Error("备份是给人看的，不该删")
	}
	for what, c := range map[string]struct {
		p    Pane
		want string
	}{
		"还没备份就删了":         {bare, `{"block_ids":["ed`},
		"备份的是另一份，原件也删了":   {other, `{"block_ids":["later`},
		"已经备份的那一份给改了、盖掉了": {other, `{"block_ids":["earl`},
	} { // 换个名字留着也行，只要内容还在
		files, _ := os.ReadDir(c.p.Gen.PaneDir())
		if !slices.ContainsFunc(files, func(f os.DirEntry) bool {
			b, _ := os.ReadFile(c.p.Gen.PaneDir() + "/" + f.Name())
			return string(b) == c.want
		}) {
			t.Errorf("坏回执%s，没有东西给人看", what)
		}
	}
}

// 输的那一格等赢家来关，赢家还没关就死了，又换了一代接手。run.lock 只有一个人拿得到：登记着、还活着的已经是另一代，
// 当初的赢家就一定没了。接手的这一代核对过输家也没了、凭据里就是这一格、自己不在这一格，就替它关掉。
func TestNextWinnerClosesTheLoser(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"mine"},{"block_id":"loser"},{"block_id":"editor"}]}'`)
	me := proc.Self()
	me.Block = "mine"
	j := proc.Judge{Record: me, Parent: me, RunGen: "p2", Gen: "j2"}
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: me, Gen: "p2", JudgeGen: "j2"})
	p := Pane{Gen: "r1", Phase: "ready", Block: "loser"}
	h.Blocks["run"], h.Panes["run"] = "mine", p
	h.Save()
	task.Put(p.Receipt(), []byte(`{"block_ids":["loser"]}`), 0o600)
	task.Save(p.Gen.Lost(), proc.LostRun{Record: proc.Record{PID: os.Getpid(), Born: 1, Block: "loser"}, Winner: "p1"})
	for range 3 {
		h.CloseLost(&j)
	}
	if s4Actions() != "block close\n" {
		t.Errorf("赢家换了一代，输的那一格就再也没人关：动过的格子 %q", s4Actions())
	}
}
