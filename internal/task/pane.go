package task

import (
	"errors"
	"os"
	"strings"
	"syscall"
)

// 开窗方和拿锁前报到的进程都要能按代号找到同一份凭据。
func (g Generation) PaneDir() string   { return Dir + "panes/" + string(g) }
func (g Generation) RexChange() string { return g.PaneDir() + "/rex.json" }

type PaneChange struct {
	Action string
	Record
}

func (g Generation) Receipt() string  { return g.PaneDir() + "/receipt.json" }
func (g Generation) Lost() string     { return g.PaneDir() + "/lost.json" }
func (g Generation) Starting() string { return g.PaneDir() + "/starting.json" }
func (g Generation) ExecPID() string  { return g.Starting() + ".pid" }
func (g Generation) SeatOut() string  { return g.PaneDir() + "/seat.out" }

// 回执最后删。清到一半退出，接手者还能用它核对格号。归档和陌生文件留在原处。
func (g Generation) DiscardPane() bool {
	if !g.Valid() {
		return false
	}
	dir := g.PaneDir()
	entries, err := ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return false
	}
	paths := []string{g.RexChange(), g.Lost(), g.ExecPID() + ".tmp", g.ExecPID(), g.Starting(), g.SeatOut(), g.Receipt()}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".stderr") {
			paths = append([]string{dir + "/" + e.Name()}, paths...)
		}
	}
	for _, path := range paths {
		Point("remove")
		err := Unlink(path)
		if err != nil && !os.IsNotExist(err) {
			return false
		}
	}
	Point("remove")
	err = Unlink(dir)
	return err == nil || os.IsNotExist(err) || errors.Is(err, syscall.ENOTEMPTY)
}

func (id Generation) CurrentPane(role string, launch int) bool {
	if !id.Valid() {
		return false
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
		return p.Gen.Matches(id) && p.Launch == launch
	}
	return false
}
