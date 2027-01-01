package host

import (
	"os"
	"os/exec"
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
			said := r5StopNow(start.Add(c.wait))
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
			// 自己的期限先到，照实说时间不够、再按一次停止；真连不上才说等 Rex。
			late, down := c.wait < 5*time.Second, name == "连不上"
			if strings.Contains(said, "时间不够") != late || late && !strings.Contains(said, task.Ctl("stop", task.ID, task.Home)) || strings.Contains(said, "Rex 恢复后") != down {
				t.Errorf("时间不够=%v、连不上=%v，说的是 %q", late, down, said)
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
	t.Run("发过开格命令，没有回执，从找回到停止", func(t *testing.T) {
		h := closable(t)
		p := Pane{Gen: "d1", Phase: "opening"}
		h.Panes["dev"] = p
		delete(h.Blocks, "dev")
		h.Save()
		task.Put(p.Receipt(), nil, 0600)
		task.Save(p.Gen.RexChange(), task.PaneChange{Action: "block"})
		find := task.Ctl("find", task.ID, task.Home)
		stop := task.Ctl("stop", task.ID, task.Home)
		err := h.Reconcile(r5Soon(), "")
		if err == nil || !strings.Contains(err.Error(), find) {
			t.Fatalf("任务还能找回，应提醒核对格子：%v", err)
		}
		said := r5StopNow(r5Soon())
		for _, out := range []string{said, PaneWarning()} {
			if !strings.Contains(out, stop) || !strings.Contains(out, "未返回开窗回执") || strings.Contains(out, find) {
				t.Errorf("停妥后应只提示核对格子再停：%q", out)
			}
		}
		h = Load()
		p = h.Panes["dev"]
		if strings.Contains(p.Reason.Owned, "ctl ") || closedBlock("editor") {
			t.Errorf("没确认的格子不能关，登记只留原因：%+v", p)
		}
		// 旧登记把找回提示也存进了原因，读取时同样要按停妥状态显示。
		p.Reason.Owned = "：" + err.Error()
		h.Panes["dev"] = p
		h.Save()
		if got := PaneWarning(); strings.Contains(got, find) || !strings.Contains(got, stop) || !strings.Contains(got, "未返回开窗回执") {
			t.Errorf("停妥后的旧登记：%q", got)
		}
		if out := r5StopNow(r5Soon()); strings.Contains(out, "格号未确认") || PaneWarning() != "" {
			t.Errorf("核对之后仍在提醒：%q", out)
		}
	})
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
		"开发那格的回执只有半份": {func(h *Host) {
			h.Panes["dev"] = Pane{Gen: "d1", Phase: "opening"}
			delete(h.Blocks, "dev")
			h.Save()
			task.Put(h.Panes["dev"].Receipt(), []byte(`{"block_ids":["edi`), 0o600)
		}, []string{"wheel"}, []string{"dev", "格号未确认", "多出来的格子"}, []string{"wheel", "Rex 恢复后"}},
		"开发那格的登记没写成": {func(h *Host) {
			h.Panes["dev"] = Pane{Gen: "d1", Phase: "empty"}
			delete(h.Blocks, "dev")
			h.Save()
			task.Put(h.Panes["dev"].Receipt(), []byte("{"), 0o600)
		}, []string{"wheel"}, nil, []string{"wheel", "Rex 恢复后"}},
		"地址是旧程序写的": {func(h *Host) {
			h.Server = "unix:///a/b.sock"
			h.Save()
		}, nil, []string{"wheel", "editor"}, []string{"Rex 恢复后"}},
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
			said := r5StopNow(time.Now().Add(2 * time.Second))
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
			// 停完以后只说原因和真能做的事：找回、重开都做不成了。
			for _, w := range []string{"找回", "重开", "ctl find", "ctl reopen", "ctl resume"} {
				if strings.Contains(said, w) {
					t.Errorf("已经停妥了，还叫人%s：%q", w, said)
				}
			}
			if after, _ := os.ReadFile(task.Dir + "host.json"); len(c.closed) == 0 && string(after) != string(before) {
				t.Errorf("一格没关，登记却改了：%s 成了 %s", before, after)
			}
		})
	}
}

// 同一个角色有两格：回执那一格关不掉，它实际在的那一格又问到了期限。两边的原因都说，别拿后一个盖掉前一个；还有时间不够、怎么再试。
func TestBothPanesOfOneRoleSayWhy(t *testing.T) {
	h := closable(t)
	sim := task.Home + "/simulator"
	b, err := os.ReadFile(sim)
	task.Must(err)
	text := strings.Replace(string(b), `"block close") `, `"block close") test "$4" = wheel && { touch tried; echo 门闩坏了 >&2; exit 1; }; `, 1)
	text = strings.Replace(text, `"block ls") `, `"block ls") if test -e again; then exec sleep 5; elif test -e tried; then touch again; fi; `, 1)
	task.Put(sim, []byte(text), 0o700)
	h.Blocks["run"] = "mine"
	h.Save()
	said := r5StopNow(time.Now().Add(2 * time.Second))
	for _, w := range []string{"editor", "wheel", "门闩坏了", "mine 不是飞轮开的", "时间不够", "ctl stop"} {
		if want := w != "editor"; strings.Contains(said, w) != want {
			t.Errorf("话里有没有 %q，该是 %v：%q", w, want, said)
		}
	}
	if !closedBlock("editor") || closedBlock("wheel") || closedBlock("mine") {
		t.Errorf("该只关掉 editor：%q", s4Actions())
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
		go func() { said <- r5StopNow(time.Now().Add(1500 * time.Millisecond)) }()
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

// 开格的登记写下了，命令还没发就被停止拦下：什么都没开出来，这一代记成没开过，停完不说“格号未确认”。
// 命令已经发出去的不算：开没开成说不准，照样要说。
func TestBlockedOpenLeavesNoUnknownPane(t *testing.T) {
	for _, sent := range []bool{false, true} {
		h := closable(t)
		h.Panes["dev"] = Pane{Gen: "d1", Phase: "closed"}
		delete(h.Blocks, "dev")
		h.Save()
		stop := func() { task.Put(task.Dir+"state.json", []byte(`{"gate":{"Launch":1},"StopComplete":true}`), 0o600) }
		if sent { // 命令发出去以后才停妥，它一个字的回执也没写
			sim := task.Home + "/simulator"
			b, err := os.ReadFile(sim)
			task.Must(err)
			task.Put(sim, []byte(strings.Replace(string(b), "  *) echo", `  "split -s") echo sent >> actions; echo '{"gate":{"Launch":1},"StopComplete":true}' > '`+task.Dir+`state.json'; exit 0 ;;`+"\n  *) echo", 1)), 0o700)
		}
		err := proc.Protect(func() {
			task.Check(h.OpenWith("dev", 1, func(task.Generation) {
				if !sent {
					stop()
				}
			}))
		})
		if err == nil || !proc.StopComplete() {
			t.Fatalf("没摆成：发出去=%v，开格 %v，停妥了=%v", sent, err, proc.StopComplete())
		}
		if s4Actions() != map[bool]string{true: "sent\n"}[sent] {
			t.Errorf("命令发出去=%v，Rex 收到的是 %q", sent, s4Actions())
		}
		said := r5StopNow(time.Now().Add(2 * time.Second))
		if strings.Contains(said, "格号未确认") != sent {
			t.Errorf("命令发出去=%v，停完说的是 %q；登记是 %+v", sent, said, Load().Panes["dev"])
		}
	}
}

// 有人按了停止、父进程正在收：这时候谁也不开新格子。
func TestNoPaneOpensWhileStopping(t *testing.T) {
	h := closable(t)
	h.Panes["dev"] = Pane{Gen: "d1", Phase: "closed"}
	delete(h.Blocks, "dev")
	h.Save()
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Self(), Gen: "r1"})
	task.Save(task.Dir+"in/a.json", task.Message{Op: "stop"})
	err := proc.Protect(func() { task.Check(h.OpenWith("dev", 1, nil)) })
	if err == nil || !strings.Contains(err.Error(), "正在停止") || s4Actions() != "" {
		t.Errorf("正在停止，开格答的是 %v，Rex 收到的是 %q", err, s4Actions())
	}
}

// 只管停机的那一份还没退完：它不是平常的父进程，找回不能把它当成“已经在跑”。等它退了，照常开一格飞轮。
func TestWakeDoesNotMistakeTheStopperForARun(t *testing.T) {
	h := closable(t)
	task.Config.MS.Run = 2000 // 替身 0.8 秒后退，留足余量；模拟的 Rex 不会真起 fw run，末尾要等满这么久
	c := exec.Command("/bin/sh", "-c", "while ! test -e go; do sleep 0.02; done")
	c.Dir = task.Home
	task.Must(c.Start())
	go c.Wait()
	t.Cleanup(func() { c.Process.Kill() })
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Lookup(c.Process.Pid), Gen: "s1", StopOnly: true})
	// 去问一个不答话的父进程要等 0.3 秒，替身得比那更久才退，不然认错了也看不出来。
	time.AfterFunc(800*time.Millisecond, func() { task.Put(task.Home+"/go", nil, 0o600) })
	task.Try(func() { h.Wake(true) })
	if a := s4Actions(); !strings.Contains(a, "split -s") && !strings.Contains(a, "window new") {
		t.Errorf("找回没有开飞轮那一格，Rex 收到的是 %q", a)
	}
}

// 裁判拿着的登记旧了：另一条命令已经改过 host.json。它存盘前先比一眼，不一样就不写，不把别人写的盖掉。
func TestStaleRegistrationIsNotWrittenBack(t *testing.T) {
	h := closable(t)
	old := Load()
	old.saved = string(task.JSON(old))
	h.Panes["dev"] = Pane{Gen: "d2", Phase: "ready", Block: "mine"}
	h.Save()
	old.Panes["run"] = Pane{Gen: "r1", Phase: "closing", Block: "wheel"}
	err := proc.Protect(old.Save)
	if now := Load().Panes; err == nil || !strings.Contains(err.Error(), "登记已变") || now["dev"].Gen != "d2" || now["run"].Phase != "ready" {
		t.Errorf("拿旧登记存盘，答的是 %v，登记成了 %+v", err, now)
	}
}

// A recovering parent can clear StopFailed without replacing the active judge
// while find is asking if the old one is closing.
func TestWakeAcceptsSameParentAfterClearingStopFailure(t *testing.T) {
	h := closable(t)
	task.Config.MS.Run = 800
	r := proc.RunRecord{Record: proc.Self(), Gen: "parent1", JudgeGen: "child1"}
	r.StopFailed.At = 1
	task.Save(task.Dir+"run.json", r)
	done := make(chan error, 1)
	go func() { done <- proc.Protect(func() { h.Wake(true) }) }()
	changed := false
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		select {
		case e := <-done:
			if e != nil || !changed || s4Actions() != "" {
				t.Fatalf("active parent changed its status: changed=%v, error=%v, host actions=%s", changed, e, s4Actions())
			}
			return
		default:
		}
		names, e := task.List("in/probe")
		task.Must(e)
		if !changed && len(names) > 0 {
			r.StopFailed.At = 0
			task.Save(task.Dir+"run.json", r)
			changed = true
		}
	}
	t.Fatal("healthy parent was treated as exiting")
}
