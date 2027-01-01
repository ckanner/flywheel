package host

import (
	"os"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 飞轮那一格的起动记录读不明，按 find：每一条路上都要说清是哪份文件、怎么办，照着做完再按 find，就找得回来。
// 这里真照它说的做：说挪走才挪，说关掉才关，说修权限才修，没说的一样不替它做。
// BG01 回执不明的那一格（还没判读的、判读过的）；BG02 起来过的那一格，进程号那份早就收掉了，光挪走认不出它退没退。
func TestFindWorksAfterDoingWhatItSays(t *testing.T) {
	const gen = task.Generation("1798004384692580000-6cd3770e117029ff")
	dead := proc.Record{PID: 999999, Born: 1, Block: "wheel"}
	for what, c := range map[string]struct {
		phase, receipt string
		half, alive    bool // 半份；不然就是完好、只是没权限读
	}{
		"起来过，记录只有半份":       {phase: "ready", receipt: `{"block_ids":["wheel"]}`, half: true},
		"起来过，记录完好、不让读":     {phase: "ready", receipt: `{"block_ids":["wheel"]}`},
		"起来过，记录完好、不让读，人还在": {phase: "ready", receipt: `{"block_ids":["wheel"]}`, alive: true},
		"回执是空的、没判读，记录只有半份": {phase: "opening", half: true},
		"回执是空的、没判读，记录不让读":  {phase: "opening"},
		"回执不明，记录只有半份":      {phase: "unknown", half: true},
		"回执不明，记录不让读":       {phase: "unknown"},
	} {
		t.Run(what, func(t *testing.T) {
			h := closable(t)
			p := Pane{Gen: gen, Phase: c.phase}
			delete(h.Blocks, "run")
			if c.phase == "ready" {
				h.Blocks["run"], p.Block = "wheel", "wheel"
			}
			h.Panes = map[string]Pane{"run": p}
			h.Save()
			task.Put(gen.Receipt(), []byte(c.receipt), 0o600)
			task.Put(gen.ExecPID(), []byte("999999\n"), 0o600)
			t.Setenv("REX_BLOCK", "wheel")
			if !proc.Starting("run", 0, gen) { // 飞轮真起来过一回：记好自己，收掉进程号那份
				t.Fatal("没摆成：起不来")
			}
			if _, err := os.Stat(gen.ExecPID()); !os.IsNotExist(err) {
				t.Fatalf("没摆成：进程号那份还在：%v", err)
			}
			t.Setenv("REX_BLOCK", "") // 以后都是你在自己的终端里敲
			file, was := gen.Starting(), []byte(`{"pid":7`)
			if !c.half {
				who := dead
				if c.alive {
					who = proc.Self()
					who.Block = "wheel"
				}
				was = task.JSON(who)
			}
			task.Put(file, was, 0o600)
			if !c.half {
				task.Must(os.Chmod(file, 0))
			}
			task.Config.MS.Run = 300
			find := func() string {
				if err := task.Try(func() { Load().Wake(true) }); err != nil {
					return err.Error()
				}
				return ""
			}
			var said string
			for i := range 2 {
				said = find()
				if at := strings.Index(said, "fw ctl find"); !strings.Contains(said, file) || at < 0 {
					t.Errorf("第 %d 次按 find，要说清是 %s、怎么办、再按 find：%q", i+1, file, said)
				}
			}
			if !c.half && (strings.Contains(said, "挪") || strings.Contains(said, "关掉")) {
				t.Errorf("只是没权限读，里面是好的，不该叫人挪走，也不该叫人关格：%q", said)
			}
			if did := s4Actions(); did != "" {
				t.Errorf("还读不明就动了格子：%q", did)
			}
			task.Must(os.Chmod(file, 0o600))
			if now, _ := os.ReadFile(file); string(now) != string(was) {
				t.Errorf("读不明的那份动过了：%q", now)
			}
			if !strings.Contains(said, "权限") && !c.half {
				task.Must(os.Chmod(file, 0))
			}
			if strings.Contains(said, "挪") {
				task.Must(os.Rename(file, task.Home+"/挪走的"))
			}
			if strings.Contains(said, "关掉") {
				rex := os.Getenv("FW_REX")
				b, err := os.ReadFile(rex)
				task.Must(err)
				task.Put(rex, []byte(strings.Replace(string(b), `{"block_id":"wheel"},`, "", 1)), 0o700)
			}
			again := find() // 模拟的 Rex 不会真起飞轮，等不到报到是应该的，看开没开格
			did := s4Actions()
			if opened := strings.Contains(did, "new") || strings.Contains(did, "split"); opened == c.alive {
				t.Errorf("照它说的 %q 做了，再按 find：开了新格是 %v，人还在是 %v；它说 %q，动作 %q", said, opened, c.alive, again, did)
			}
		})
	}
}
