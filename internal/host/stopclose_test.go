package host

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 停妥以后关格：关得掉的都关，关不掉、来不及、连不上的逐个报出格号，一格没关成不耽误别的格；期限到了就回话，发出去的关格命令让它自己做完。
func TestCloseStoppedSaysWhichPanesAreLeft(t *testing.T) {
	const both = `if test -e gone-wheel; then a=; else a='{"block_id":"wheel"}'; fi; if test -e gone-editor; then b=; else b='{"block_id":"editor"}'; fi
	if test -n "$a" && test -n "$b"; then c=,; else c=; fi; echo "{\"blocks\":[$a$c$b]}"`
	for name, c := range map[string]struct {
		blocks, close string
		wait          time.Duration
		left, gone    []string
	}{
		"都关得掉":    {both, `touch "gone-$4"`, 5 * time.Second, nil, []string{"wheel", "editor"}},
		"开发那格关不掉": {both, `test "$4" = editor && { echo 关不掉 >&2; exit 1; }; touch "gone-$4"`, 5 * time.Second, []string{"editor"}, []string{"wheel"}},
		"连不上":     {`echo "no Rex server is running" >&2; exit 4`, `touch "gone-$4"`, 5 * time.Second, []string{"wheel", "editor"}, nil},
		"一格要关三秒":  {both, `sleep 3; touch "gone-$4"`, 1500 * time.Millisecond, []string{"wheel", "editor"}, []string{"editor"}},
		"期限已经用完":  {both, `touch "gone-$4"`, 0, []string{"wheel", "editor"}, nil},
		"格子早就不在了": {`echo '{"blocks":[]}'`, `touch "gone-$4"`, 5 * time.Second, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := s4Rex(t, c.blocks)
			sim := task.Home + "/simulator"
			b, err := os.ReadFile(sim)
			task.Must(err)
			task.Put(sim, []byte(strings.Replace(string(b), "  *) echo", `  "block close") echo "$2 $3" >> actions; `+c.close+" ;;\n  *) echo", 1)), 0o700)
			h.Panes = map[string]Pane{"run": {Gen: "r1", Phase: "ready", Block: "wheel"}, "dev": {Gen: "d1", Phase: "ready", Block: "editor"}}
			h.Save()
			for role, block := range map[string]string{"run": "wheel", "dev": "editor"} {
				task.Put(h.Panes[role].Receipt(), []byte(`{"block_ids":["`+block+`"]}`), 0o600)
			}
			task.Save(h.Panes["run"].Starting(), proc.Record{PID: 999999, Born: 1}) // 起它的那一个早就退了
			start := time.Now()
			said := CloseStopped(start.Add(c.wait))
			if took := time.Since(start); took > c.wait+time.Second {
				t.Errorf("期限 %s，用了 %s 才回话", c.wait, took)
			}
			for _, block := range []string{"wheel", "editor"} {
				want := false
				for _, l := range c.left {
					want = want || l == block
				}
				if strings.Contains(said, block) != want {
					t.Errorf("%s 该不该报：%v。说的是 %q", block, want, said)
				}
			}
			if len(c.left) == 0 && said != "" {
				t.Errorf("都关干净了还说：%q", said)
			}
			for end := time.Now().Add(5 * time.Second); len(c.gone) > 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if _, err := os.Stat(task.Home + "/gone-" + c.gone[len(c.gone)-1]); err == nil {
					break
				}
			}
			for _, block := range c.gone {
				if _, err := os.Stat(task.Home + "/gone-" + block); err != nil {
					t.Errorf("%s 没关掉，或者关到一半被杀了。说的是 %q，做过的：%q", block, said, s4Actions())
				}
			}
			if c.wait == 0 && s4Actions() != "" {
				t.Errorf("期限用完了还去关：%q", s4Actions())
			}
		})
	}
}

// closable 摆一间：飞轮、开发各一格，都列得出、都关得掉；起它们的那一个早就退了。
func closable(t *testing.T) *Host {
	h := s4Rex(t, `echo '{"blocks":[{"block_id":"wheel"},{"block_id":"editor"},{"block_id":"mine"}]}'`)
	sim := task.Home + "/simulator"
	b, err := os.ReadFile(sim)
	task.Must(err)
	task.Put(sim, []byte(strings.Replace(string(b), "  *) echo", `  "block close") echo "$2 $3" >> actions; touch "closed-$4" ;;`+"\n  *) echo", 1)), 0o700)
	h.Panes = map[string]Pane{"run": {Gen: "r1", Phase: "ready", Block: "wheel"}, "dev": {Gen: "d1", Phase: "ready", Block: "editor"}}
	h.Save()
	for role, block := range map[string]string{"run": "wheel", "dev": "editor"} {
		task.Put(h.Panes[role].Receipt(), []byte(`{"block_ids":["`+block+`"]}`), 0o600)
	}
	task.Save(h.Panes["run"].Starting(), proc.Record{PID: 999999, Born: 1})
	return h
}

// 停妥以后什么不许关、剩了什么要说。closed 是关过的格，says 是话里要有的，never 是话里不许有的。
func TestWhatIsLeftAfterStop(t *testing.T) {
	for name, c := range map[string]struct {
		set                 func(h *Host)
		closed, says, never []string
	}{
		"父进程还活着，一格都不关": {func(h *Host) {
			r := proc.Self()
			task.Save(task.Dir+"run.json", proc.RunRecord{Record: r, Gen: "r1"})
		}, nil, []string{"wheel", "editor"}, []string{"Rex 恢复后"}},
		"开发那格刚开，回执写全了": {func(h *Host) {
			h.Panes["dev"] = Pane{Gen: "d1", Phase: "opening"}
			delete(h.Blocks, "dev")
			h.Save()
		}, []string{"wheel", "editor"}, nil, []string{"wheel", "editor", "窗格"}},
		"开发那格刚开，回执是空的": {func(h *Host) {
			h.Panes["dev"] = Pane{Gen: "d1", Phase: "opening"}
			delete(h.Blocks, "dev")
			h.Save()
			task.Put(h.Panes["dev"].Receipt(), nil, 0o600)
		}, []string{"wheel"}, []string{"dev", "格号未确认"}, []string{"wheel", "Rex 恢复后"}},
		"开发那格回执不明": {func(h *Host) {
			h.Panes["dev"] = Pane{Gen: "d1", Phase: "unknown"}
			delete(h.Blocks, "dev")
			h.Save()
		}, []string{"wheel"}, []string{"dev", "格号未确认"}, []string{"wheel", "Rex 恢复后"}},
		"开发那格是接手来的": {func(h *Host) {
			h.Panes["dev"] = Pane{Gen: "d1", Phase: "attached"}
			h.Save()
		}, []string{"wheel"}, []string{"editor", "不是飞轮开的"}, []string{"wheel", "Rex 恢复后"}},
		"飞轮实际在另一格": {func(h *Host) {
			h.Blocks["run"] = "mine"
			h.Save()
		}, []string{"wheel", "editor"}, []string{"mine", "不是飞轮开的"}, []string{"wheel", "editor", "Rex 恢复后"}},
		"格子早关过了": {func(h *Host) {
			h.Panes["dev"] = Pane{Gen: "d1", Phase: "closed"}
			delete(h.Blocks, "dev")
			h.Save()
		}, []string{"wheel"}, nil, []string{"窗格"}},
		"host.json 坏了": {func(h *Host) { task.Put(task.Dir+"host.json", []byte("{"), 0o600) },
			nil, []string{"任务已停止", "窗格", "host.json"}, []string{"Rex 恢复后"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := closable(t)
			c.set(h)
			before, _ := os.ReadFile(task.Dir + "host.json")
			said := CloseStopped(time.Now().Add(2 * time.Second))
			for _, block := range []string{"wheel", "editor", "mine"} {
				want := strings.Contains(strings.Join(c.closed, " "), block)
				if got := closedBlock(block); got != want {
					t.Errorf("%s 关了=%v，该是 %v。说的是 %q", block, got, want, said)
				}
			}
			for _, w := range c.says {
				if !strings.Contains(said, w) {
					t.Errorf("没说 %q：%q", w, said)
				}
			}
			for _, w := range c.never {
				if strings.Contains(said, w) {
					t.Errorf("不该说 %q：%q", w, said)
				}
			}
			if after, _ := os.ReadFile(task.Dir + "host.json"); len(c.closed) == 0 && string(after) != string(before) {
				t.Errorf("一格没关，登记却改了：%s 成了 %s", before, after)
			}
		})
	}
}

func closedBlock(block string) bool {
	_, err := os.Stat(task.Home + "/closed-" + block)
	return err == nil
}

// 开格的拿着 host.lock 改登记，关格的等它放手、重读再动：关的是新的那一格，不拿旧的那份盖掉它写的。
// 锁到期还拿不到，什么都不动，说可能还有正在开的格子。
func TestCloseStoppedWaitsForTheOpener(t *testing.T) {
	for _, late := range []bool{false, true} {
		h := closable(t)
		lock, err := proc.Lock(task.Dir+"host.lock", time.Now().Add(time.Second))
		task.Must(err)
		said := make(chan string)
		go func() { said <- CloseStopped(time.Now().Add(1500 * time.Millisecond)) }()
		time.Sleep(300 * time.Millisecond)
		if s4Actions() != "" {
			t.Errorf("别人拿着锁就去关了：%q", s4Actions())
		}
		if late {
			if s := <-said; !strings.Contains(s, "可能还有正在开的格子") || s4Actions() != "" {
				t.Errorf("一直拿不到锁，说的是 %q，做过 %q", s, s4Actions())
			}
			lock.Close()
			continue
		}
		h.Panes["dev"], h.Blocks["dev"] = Pane{Gen: "d2", Phase: "ready", Block: "mine"}, "mine"
		task.Put(h.Panes["dev"].Receipt(), []byte(`{"block_ids":["mine"]}`), 0o600)
		h.Save()
		lock.Close()
		if s := <-said; s != "" || !closedBlock("mine") || !closedBlock("wheel") || closedBlock("editor") {
			t.Errorf("该关新的那一格。说的是 %q，关过新的=%v、飞轮=%v、旧的=%v", s, closedBlock("mine"), closedBlock("wheel"), closedBlock("editor"))
		}
		if p := Load().Panes["dev"]; p.Gen != "d2" {
			t.Errorf("别人写的登记被盖掉了：%+v", p)
		}
	}
}

// 登记里、环境里的地址各种写法，落到哪个套接字。
func TestServerPath(t *testing.T) {
	for in, want := range map[string]string{
		"unix:///a%20b/s.sock": "/a b/s.sock",
		"unix:///a b/s.sock":   "/a b/s.sock",
		"/a b/s.sock":          "/a b/s.sock",
		"/a%20b/s.sock":        "/a%20b/s.sock", // 裸路径原样，%20 是文件名的一部分
		"unix:///a%2520b":      "/a%20b",        // 只解一层
		"unix:///a%zz":         "unix:///a%zz",
		"unix://a/b":           "unix://a/b",
		"tcp://h:1":            "tcp://h:1",
		"":                     "",
	} {
		if got := serverPath(in); got != want {
			t.Errorf("%q 成了 %q，该是 %q", in, got, want)
		}
	}
}
