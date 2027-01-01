package host

import (
	"context"
	"fmt"

	"github.com/ckanner/flywheel/internal/task"
)

// Host is the durable registration and owns the generation, receipt and
// retirement rules. Terminal I/O is selected from that registration, never
// from the environment of a process that happens to reopen it.
type terminal interface {
	checkVersion()
	launch(role string, args []string, issue func() Pane, check func(Pane)) error
	visible(context.Context, string) map[string]bool
	activity(role, block string) (string, error)
	follow(map[string]bool) error
}

type rexTerminal struct{ *Host }
type headless struct{}

func (h *Host) terminal() terminal {
	switch h.Mode {
	case "rex":
		return rexTerminal{h}
	case "none":
		return headless{}
	default:
		task.Check(fmt.Errorf("不支持的终端 %q", h.Mode))
		return nil
	}
}

func (headless) checkVersion()                                   {}
func (headless) visible(context.Context, string) map[string]bool { return map[string]bool{} }
func (headless) follow(map[string]bool) error                    { return nil }

func (h *Host) CheckVersion() { h.terminal().checkVersion() }
func (h *Host) visible(ctx context.Context, block string) map[string]bool {
	return h.terminal().visible(ctx, block)
}
func (h *Host) Activity(role, block string) (string, error) {
	if h == nil {
		return "", fmt.Errorf("没有对应的终端")
	}
	return h.terminal().activity(role, block)
}
func (h *Host) Follow(visible map[string]bool) error { return h.terminal().follow(visible) }
