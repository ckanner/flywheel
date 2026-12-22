package task

import (
	"os"
	"path/filepath"
)

type Generation string

func (g Generation) Matches(id Generation) bool {
	return g != "" && g == id
}

// 调用者持有本类登记的写锁。旧代收尾失败就保留原登记，发布新代成功后才能启动。
// 重放时用已落盘的代号，不再发号。
func (g Generation) Next(finish func(), publish func(Generation)) Generation {
	if g != "" {
		finish()
	}
	next := Generation(Token())
	publish(next)
	return next
}

func (g Generation) Valid() bool {
	return filepath.IsLocal(string(g)) && filepath.Base(string(g)) == string(g) && g != "."
}

func (g Generation) Lost() string     { return Dir + "panes/" + string(g) + "/lost.json" }
func (g Generation) Starting() string { return Dir + "panes/" + string(g) + "/starting.json" }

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

func (g Generation) ExecPID() string { return g.Starting() + ".pid" }
