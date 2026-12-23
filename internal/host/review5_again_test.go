package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 第十六轮评审（AM01–AM14）里和窗格有关的几条。

// rexSays 在模拟的 rex 那一条命令前面加几句。
func rexSays(t *testing.T, command, script string) {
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

func soon() time.Time { return time.Now().Add(5 * time.Second) }

// AM04 列格漏看一次不等于关了：格号留着，再按停止就再查、再关。
func TestPaneMissedOnceIsStillOurs(t *testing.T) {
	closable(t)
	rexSays(t, "block ls", `if ! test -e seen; then echo '{"blocks":[]}'; exit 0; fi;`)
	CloseStopped(soon())
	for role, block := range map[string]string{"run": "wheel", "dev": "editor"} {
		if p := Load().Panes[role]; p.Block != block {
			t.Errorf("没看见 %s，就把格号丢了：%+v", block, p)
		}
	}
	task.Put(task.Home+"/seen", nil, 0o600)
	if said := CloseStopped(soon()); said != "" || !closedBlock("wheel") || !closedBlock("editor") {
		t.Errorf("又看得见了，再停一次，关了飞轮=%v、开发=%v，说的是 %q", closedBlock("wheel"), closedBlock("editor"), said)
	}
}

// AM05 找回正要换一代，被停止拦下：什么都没开出来，旧的那一代“格号未确认”照样记着、照样提醒。
func TestStopBeforeANewPaneKeepsTheOldOne(t *testing.T) {
	h := closable(t)
	h.Panes["run"] = Pane{Gen: "r1", Phase: "unknown"}
	delete(h.Blocks, "run")
	h.Save()
	task.Save(task.Dir+"in/a.json", task.Message{Op: "stop"})
	task.Save(task.Dir+"run.json", proc.RunRecord{Record: proc.Record{PID: 999999, Born: 1}, Gen: "p1", JudgeGen: "j1"})
	task.Self = "/usr/bin/true"
	if err := proc.Protect(func() { task.Check(h.OpenWith("run", 0, nil)) }); err == nil || s4Actions() != "" {
		t.Fatalf("没摆成：正在停止，开格答的是 %v，Rex 收到的是 %q", err, s4Actions())
	}
	if p, said := Load().Panes["run"], PaneWarning(); p.Gen != "r1" || p.Phase != "unknown" || !strings.Contains(said, "run 格号未确认") {
		t.Errorf("旧的那一代被抹掉了：%+v，现状说 %q", p, said)
	}
}

func diagnostics(gen string) []string {
	files, _ := filepath.Glob(task.Dir + "panes/" + gen + "/*.stderr")
	return files
}

// AM07 rex 说的话另存一份：每一格最多留三份，这一格了结了一起删掉，不留没人认得的目录。
func TestRexDiagnosticsAreKeptAndCleared(t *testing.T) {
	closable(t)
	rexSays(t, "block close", `echo 门闩坏了 >&2; test -e ok || exit 1;`)
	for range 5 {
		if said := CloseStopped(soon()); !strings.Contains(said, "门闩坏了") {
			t.Fatalf("没摆成：%q", said)
		}
	}
	for _, gen := range []string{"r1", "d1"} {
		if n := len(diagnostics(gen)); n == 0 || n > 3 {
			t.Errorf("%s 关不掉五回，留了 %d 份话", gen, n)
		}
	}
	task.Put(task.Home+"/ok", nil, 0o600)
	CloseStopped(soon())
	h := Load()
	for _, role := range []string{"run", "dev"} {
		h.retire(role)
	}
	h.Panes = map[string]Pane{}
	h.Save()
	rexSays(t, "block ls", `echo '{"blocks":[]}'; exit 0;`)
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
func TestUnfinishedRexCommandSaysWhereItWrites(t *testing.T) {
	closable(t)
	rexSays(t, "block close", `sleep 2;`)
	said := CloseStopped(time.Now().Add(time.Second))
	files := append(diagnostics("r1"), diagnostics("d1")...)
	named := false
	for _, f := range files {
		named = named || strings.Contains(said, f)
	}
	if !named {
		t.Errorf("结果未知，没说它的话写在哪（有 %q）：%q", files, said)
	}
	for end := time.Now().Add(8 * time.Second); !closedBlock("editor") && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
}

// AM08 关不掉的那一格，人照话自己关了：再按一次停止就不再提，话里要说到这一步。
func TestPaneYouClosedIsNotMentionedAgain(t *testing.T) {
	closable(t)
	rexSays(t, "block close", `test "$4" = editor && exit 1;`)
	again := task.Ctl("stop", task.ID, task.Home)
	for what, said := range map[string]string{"停止": CloseStopped(soon()), "现状": PaneWarning()} {
		if !strings.Contains(said, "editor") || !strings.Contains(said, again) {
			t.Errorf("%s该说剩了 editor，关掉以后再按一次停止：%q", what, said)
		}
	}
	rexSays(t, "block ls", `echo '{"blocks":[]}'; exit 0;`)
	if said, state := CloseStopped(soon()), PaneWarning(); said != "" || state != "" {
		t.Errorf("人已经关掉了，再按停止说 %q，现状说 %q", said, state)
	}
}

// AM08 格号认不出来的，请人看一眼，看过了再按一次停止就不再提。
// 时间不够、那一格还没放手的都不算问过：那时候再按，照样要说。
func TestUnknownPaneCanBeAcknowledged(t *testing.T) {
	again := task.Ctl("stop", task.ID, task.Home)
	for _, phase := range []string{"unknown", "opening"} {
		h := closable(t)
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
		says("时间已经用完", CloseStopped(time.Now()))
		if phase == "opening" { // 开格的命令还没做完，格子随时会出来
			f, err := proc.Lock(h.Panes["dev"].Receipt(), time.Now().Add(time.Second))
			task.Must(err)
			says("那一格还没放手", CloseStopped(time.Now().Add(time.Second)))
			says("那一格还是没放手", CloseStopped(time.Now().Add(time.Second)))
			f.Close()
		}
		says("头一回看清了", CloseStopped(soon()))
		says("现状", PaneWarning())
		if said, state := CloseStopped(soon()), PaneWarning(); said != "" || state != "" {
			t.Errorf("%s：看过了、再按一次，停止还说 %q，现状还说 %q", phase, said, state)
		}
		// 不再提的只是话。这一代发过开格的命令、没确认，这件事还是这样记着
		if p := Load().Panes["dev"]; p.Gen != "d1" || p.Phase != "unknown" || p.Block != "" {
			t.Errorf("%s：不再提了，登记也跟着改了：%+v", phase, p)
		}
	}
}
