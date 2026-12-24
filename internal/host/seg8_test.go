package host

import (
	"os"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第 8 段：找回开的那一格抢输了，里面只剩一句话。赢的裁判核实以后收掉它；有一样对不上就不动。
func TestWinnerClosesOnlyConfirmedLoser(t *testing.T) {
	dead := proc.Record{PID: os.Getpid(), Born: 1, Block: "loser"}
	for what, c := range map[string]struct {
		change func(l *proc.LostRun, p *Pane, r *proc.RunRecord)
		closed bool
	}{
		"都对得上":         {func(*proc.LostRun, *Pane, *proc.RunRecord) {}, true},
		"输给的是上一代，它没了":  {func(l *proc.LostRun, _ *Pane, _ *proc.RunRecord) { l.Winner = "p0" }, true}, // run.lock 只有一个人拿得到：在场的换了一代，上一代就没了
		"赢家的代号不成样子":    {func(l *proc.LostRun, _ *Pane, _ *proc.RunRecord) { l.Winner = "" }, false},
		"凭据里是另一格":      {func(l *proc.LostRun, _ *Pane, _ *proc.RunRecord) { l.Block = "yours" }, false},
		"输的那个还活着":      {func(l *proc.LostRun, _ *Pane, _ *proc.RunRecord) { l.Record = proc.Self(); l.Block = "loser" }, false},
		"没有开窗回执":       {func(_ *proc.LostRun, p *Pane, _ *proc.RunRecord) { p.Phase, p.Block = "attached", "" }, false},
		"自己就在这一格":      {func(_ *proc.LostRun, _ *Pane, r *proc.RunRecord) { r.Record.Block = "loser" }, false},
		"自己已经不是在场的那一代": {func(_ *proc.LostRun, _ *Pane, r *proc.RunRecord) { r.JudgeGen = "j2" }, false},
	} {
		h := s4Rex(t, `echo '{"blocks":[{"block_id":"mine"},{"block_id":"loser"},{"block_id":"editor"}]}'`)
		me := proc.Self()
		me.Block = "mine"
		j := proc.Judge{Record: me, Parent: me, RunGen: "p1", Gen: "j1"}
		lost, p := proc.LostRun{Record: dead, Winner: "p1"}, Pane{Gen: "r1", Phase: "ready", Block: "loser"}
		r := proc.RunRecord{Record: me, Gen: "p1", JudgeGen: "j1"}
		c.change(&lost, &p, &r)
		j.Parent = r.Record
		task.Save(task.Dir+"run.json", r)
		h.Blocks["run"], h.Panes["run"] = "mine", p
		h.Save()
		if p.Phase == "ready" {
			task.Put(p.Receipt(), []byte(`{"block_ids":["loser"]}`), 0o600)
		}
		task.Save(p.Gen.Lost(), lost)
		h.CloseLost(&j)
		if closed := s4Actions() == "block close\n"; closed != c.closed || !closed && s4Actions() != "" {
			t.Errorf("%s：该不该关：%v，动过的格子：%q", what, c.closed, s4Actions())
		}
		if now := Load(); now.Blocks["run"] != "mine" {
			t.Errorf("%s：赢的那一格的位置丢了：%+v", what, now.Blocks)
		}
		h.CloseLost(&j)
		if c.closed && s4Actions() != "block close\n" {
			t.Errorf("%s：又关了一次：%q", what, s4Actions())
		}
	}
}
