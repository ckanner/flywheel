package host

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第十六轮评审（AM01–AM14）里和窗格有关的几条。

// rexSays 在模拟的 rex 那一条命令前面加几句。
func r5RexSays(t *testing.T, command, script string) {
	t.Helper()
	sim := task.Home + "/simulator"
	b, err := os.ReadFile(sim)
	task.Must(err)
	if at := `"` + command + `") `; !strings.Contains(string(b), at) {
		t.Fatalf("模拟的 rex 没有 %s", command)
	} else {
		task.Put(sim, []byte(strings.Replace(string(b), at, at+script+" ", 1)), 0o700)
	}
}

func r5Soon() time.Time { return time.Now().Add(5 * time.Second) }

// closeStopped 叫 CloseStopped(start, end)：start 是按停止的这条命令起来的时刻，由最外面那一层记下、一路带进来。
// 约定的样子就是这两个参数。现在的程序还只收 end，先照它的叫，免得整个包编不过。
func r5CloseStopped(start, end time.Time) string {
	f, args := reflect.ValueOf(CloseStopped), []reflect.Value{reflect.ValueOf(end)}
	if f.Type().NumIn() == 2 {
		args = []reflect.Value{reflect.ValueOf(start), args[0]}
	}
	return f.Call(args)[0].String()
}

// stopNow 是现在按一次停止，这时刻以前的都已经过去了（登记按毫秒记，隔开一点）。
func r5StopNow(end time.Time) string {
	time.Sleep(5 * time.Millisecond)
	return r5CloseStopped(time.Now(), end)
}

// AM04 列格漏看一次不等于关了：格号留着，再按停止就再查、再关。
func TestPaneMissedOnceIsStillOurs(t *testing.T) {
	closable(t)
	r5RexSays(t, "block ls", `if ! test -e seen; then echo '{"blocks":[]}'; exit 0; fi;`)
	r5StopNow(r5Soon())
	for role, block := range map[string]string{"run": "wheel", "dev": "editor"} {
		if p := Load().Panes[role]; p.Block != block {
			t.Errorf("没看见 %s，就把格号丢了：%+v", block, p)
		}
	}
	task.Put(task.Home+"/seen", nil, 0o600)
	if said := r5StopNow(r5Soon()); said != "" || !closedBlock("wheel") || !closedBlock("editor") {
		t.Errorf("又看得见了，再停一次，关了飞轮=%v、开发=%v，说的是 %q", closedBlock("wheel"), closedBlock("editor"), said)
	}
}

// AM05 找回正要换一代，被停止拦下：什么都没开出来，旧的那一代“格号未确认”照样记着、照样提醒。
// 停止来得早（进门以前就在）、来得晚（正在列格的时候才到）都一样：只在进门看一眼的不算。
func TestStopBeforeANewPaneKeepsTheOldOne(t *testing.T) {
	for _, late := range []bool{false, true} {
		h := closable(t)
		h.Panes["run"] = Pane{Gen: "r1", Phase: "unknown"}
		delete(h.Blocks, "run")
		h.Save()
		task.Mk(task.Dir + "in")
		task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Record{PID: 999999, Born: 1}, Gen: "p1", JudgeGen: "j1"})
		task.Self = "/usr/bin/true"
		stop := task.Dir + "in/a.json"
		if late {
			r5RexSays(t, "block ls", `echo '{"Op":"stop"}' > '`+stop+`';`)
		} else {
			task.Save(stop, task.Message{Op: "stop"})
		}
		err := proc.Protect(func() { task.Check(h.OpenWith("run", 0, nil)) })
		if _, e := os.Stat(stop); e != nil || err == nil || s4Actions() != "" {
			t.Fatalf("没摆成：列格时才到=%v，停止那封信 %v，开格答的是 %v，Rex 收到的是 %q", late, e, err, s4Actions())
		}
		if p, said := Load().Panes["run"], PaneWarning(); p.Gen != "r1" || p.Phase != "unknown" || !strings.Contains(said, "run 格号未确认") {
			t.Errorf("列格时才到=%v，旧的那一代被抹掉了：%+v，现状说 %q", late, p, said)
		}
	}
}

func r5Diagnostics(gen string) []string {
	files, _ := filepath.Glob(task.Dir + "panes/" + gen + "/*.stderr")
	return files
}

// AM07 rex 说的话另存一份：每一格最多留三份，这一格了结了一起删掉，不留没人认得的目录。
func TestRexDiagnosticsAreKeptAndCleared(t *testing.T) {
	closable(t)
	r5RexSays(t, "block close", `echo x >> "said-$4"; echo "门闩坏了，第 $(($(wc -l < "said-$4"))) 句" >&2; test -e ok || exit 1;`)
	for range 5 {
		if said := r5StopNow(r5Soon()); !strings.Contains(said, "门闩坏了") {
			t.Fatalf("没摆成：%q", said)
		}
	}
	for gen, block := range map[string]string{"r1": "wheel", "d1": "editor"} {
		all := ""
		for _, f := range r5Diagnostics(gen) {
			b, _ := os.ReadFile(f)
			all += string(b)
		}
		said, _ := os.ReadFile(task.Home + "/said-" + block)
		if n := len(r5Diagnostics(gen)); n == 0 || n > 3 || !strings.Contains(all, fmt.Sprintf("第 %d 句", strings.Count(string(said), "x"))) {
			t.Errorf("%s 关不掉五回，留了 %d 份话，最后一回说的该在里面：%q", gen, n, all)
		}
	}
	task.Put(task.Home+"/ok", nil, 0o600)
	r5StopNow(r5Soon())
	h := Load()
	for _, role := range []string{"run", "dev"} {
		h.retire(role)
	}
	h.Panes = map[string]Pane{}
	h.Save()
	r5RexSays(t, "block ls", `echo '{"blocks":[]}'; exit 0;`)
	for range 3 {
		h.Collect(false)
	}
	if left, _ := filepath.Glob(task.Dir + "panes/*/*"); len(left) != 0 || len(h.Retired) != 0 {
		t.Errorf("格子都了结了，还剩 %q，登记里 %v", left, h.Retired)
	}
	if left, _ := filepath.Glob(task.Dir + "panes/*"); len(left) != 0 {
		t.Errorf("格子都了结了，目录还在：%q", left)
	}
}

// AM07 命令没做完就先回话：它以后说的写在哪一份，要指给人看。
// 关格的命令起来了，等到放行才做完；期限到的时候它还没起来，不算摆成，放长了再来。
func TestUnfinishedRexCommandSaysWhereItWrites(t *testing.T) {
	for wait := time.Second; ; wait *= 3 {
		closable(t)
		r5RexSays(t, "block close", `touch "closing-$4"; while ! test -e go; do sleep 0.05; done;`)
		said := r5StopNow(time.Now().Add(wait))
		began, _ := filepath.Glob(task.Home + "/closing-*")
		files := append(r5Diagnostics("r1"), r5Diagnostics("d1")...)
		task.Put(task.Home+"/go", nil, 0o600)
		for _, f := range began { // 起来了的，等它做完再收场
			for block := strings.TrimPrefix(filepath.Base(f), "closing-"); !closedBlock(block); time.Sleep(20 * time.Millisecond) {
			}
		}
		if len(began) == 0 {
			if wait > 20*time.Second {
				t.Fatalf("没摆成：%s 里关格的命令没起来：%q", wait, said)
			}
			continue
		}
		if !slices.ContainsFunc(files, func(f string) bool { return strings.Contains(said, f) }) {
			t.Errorf("结果未知，没说它的话写在哪（有 %q）：%q", files, said)
		}
		return
	}
}

// AM08 关不掉的那一格，人照话自己关了：再按一次停止就不再提，话里要说到这一步。
func TestPaneYouClosedIsNotMentionedAgain(t *testing.T) {
	closable(t)
	r5RexSays(t, "block close", `test "$4" = editor && exit 1;`)
	again := task.Ctl("stop", task.ID, task.Home)
	for what, said := range map[string]string{"停止": r5StopNow(r5Soon()), "现状": PaneWarning()} {
		if !strings.Contains(said, "editor") || !strings.Contains(said, again) {
			t.Errorf("%s该说剩了 editor，关掉以后再按一次停止：%q", what, said)
		}
	}
	r5RexSays(t, "block ls", `echo '{"blocks":[]}'; exit 0;`)
	if said, state := r5StopNow(r5Soon()), PaneWarning(); said != "" || state != "" {
		t.Errorf("人已经关掉了，再按停止说 %q，现状说 %q", said, state)
	}
}

// AM08 格号认不出来的，请人看一眼，看过了再按一次停止就不再提。
// 时间不够、那一格还没放手的都不算问过；上一个停止还没答完就按下的，也不算：那时候再按，照样要说。
func TestUnknownPaneCanBeAcknowledged(t *testing.T) {
	for _, phase := range []string{"unknown", "opening"} {
		h := closable(t)
		again := task.Ctl("stop", task.ID, task.Home) // 每一间的数据目录都不一样，摆好了再拼
		h.Panes["dev"] = Pane{Gen: "d1", Phase: phase}
		delete(h.Blocks, "dev")
		h.Save()
		task.Put(h.Panes["dev"].Receipt(), nil, 0o600)
		says := func(what, said string) {
			t.Helper()
			if !strings.Contains(said, "dev 格号未确认") || !strings.Contains(said, again) {
				t.Errorf("%s：%s，该说格号未确认、看过了怎么办：%q", phase, what, said)
			}
		}
		says("时间已经用完", r5StopNow(time.Now()))
		if phase == "opening" { // 开格的命令还没做完，格子随时会出来
			f, err := proc.Lock(h.Panes["dev"].Receipt(), time.Now().Add(time.Second))
			task.Must(err)
			says("那一格还没放手", r5StopNow(time.Now().Add(time.Second)))
			says("那一格还是没放手", r5StopNow(time.Now().Add(time.Second)))
			f.Close()
		}
		together := time.Now()
		says("头一回看清了", r5CloseStopped(together, r5Soon()))
		says("和头一回同时按的", r5CloseStopped(together, r5Soon()))
		says("现状", PaneWarning())
		if said, state := r5StopNow(r5Soon()), PaneWarning(); said != "" || state != "" {
			t.Errorf("%s：看过了、再按一次，停止还说 %q，现状还说 %q", phase, said, state)
		}
		// 不再提的只是话。这一代发过开格的命令、没确认，这件事还是这样记着
		if p := Load().Panes["dev"]; p.Gen != "d1" || p.Phase != "unknown" || p.Block != "" {
			t.Errorf("%s：不再提了，登记也跟着改了：%+v", phase, p)
		}
	}
}
