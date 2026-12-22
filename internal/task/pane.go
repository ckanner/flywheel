package task

import (
	"errors"
	"os"
	"syscall"
)

// 开窗方和拿锁前报到的进程都要能按代号找到同一份凭据。
func (g Generation) PaneDir() string  { return Dir + "panes/" + string(g) }
func (g Generation) Receipt() string  { return g.PaneDir() + "/receipt.json" }
func (g Generation) Lost() string     { return g.PaneDir() + "/lost.json" }
func (g Generation) Starting() string { return g.PaneDir() + "/starting.json" }
func (g Generation) ExecPID() string  { return g.Starting() + ".pid" }

// 回执最后删。清到一半退出，接手者还能用它核对格号。归档和陌生文件留在原处。
func (g Generation) DiscardPane() bool {
	if !g.Valid() {
		return false
	}
	for _, path := range []string{g.Lost(), g.ExecPID() + ".tmp", g.ExecPID(), g.Starting(), g.Receipt()} {
		Point("remove")
		err := os.Remove(path)
		if err != nil && !os.IsNotExist(err) {
			return false
		}
	}
	Point("remove")
	err := os.Remove(g.PaneDir())
	return err == nil || os.IsNotExist(err) || errors.Is(err, syscall.ENOTEMPTY)
}

// 手动运行没有开窗代号，只能登记所在的格子，不能取得关格权限。
func CurrentPane(role string, launch int) bool {
	_, ok := PanePhase(role, launch)
	return ok
}

func PanePhase(role string, launch int) (string, bool) {
	id := Generation(os.Getenv("FW_PANE_GEN"))
	if id == "" {
		return "", true
	}
	var h struct {
		Panes map[string]struct {
			Gen    Generation
			Phase  string
			Launch int
		}
	}
	Check(ReadJSON(Dir+"host.json", &h))
	p := h.Panes[role]
	switch p.Phase {
	case "local", "opening", "empty", "ready", "unknown", "attached":
		return p.Phase, id.Valid() && p.Gen.Matches(id) && p.Launch == launch
	}
	return "", false
}
