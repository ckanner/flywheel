package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ckanner/flywheel/internal/task"
)

// Show creates an ordinary Rex terminal in a floating layer of the
// *originating* window. It has no writable seat or continuation rule.
func (h *Host) Show(ctx context.Context, origin, kind, version string) error {
	title := map[string]string{"d": "改动", "l": "日志", "e": "证据", "k": "清理", "v": "预览"}[kind]
	if title == "" || h.Mode != "rex" || origin == "" || h.Session == "" || origin != h.Blocks["run"] || origin != h.Panes["run"].Block || version == "" {
		return errors.New("原面板不在，无法查看")
	}
	raw, e := h.rex(ctx, "", nil, "block", "ls", "-s", h.Session, "--json")
	if e != nil {
		return e
	}
	var body struct {
		Blocks []struct {
			ID     string `json:"block_id"`
			Window string `json:"window_id"`
		} `json:"blocks"`
	}
	if e = json.Unmarshal(raw, &body); e != nil {
		return e
	}
	window := ""
	for _, b := range body.Blocks {
		if b.ID == origin {
			window = b.Window
		}
	}
	if !strings.HasPrefix(window, "window:") {
		return errors.New("原窗格已经移走")
	}
	cmd := []string{task.Self, "view", task.ID, kind, version}
	if kind == "k" {
		cmd = []string{task.Self, "clean-pane", task.ID, version}
	}
	options := map[string]any{
		"shell": "none", "command": cmd,
		"env": map[string]string{"REX_SERVER": h.Server, "FW_HOME": task.Home, "FW_TASK_ROOT": task.Instance()},
		"cwd": task.Home,
	}
	args := map[string]any{
		"bounds": []float64{.045, .05, .91, .9}, "window_id": window, "focus": true,
		"layout": map[string]any{"block": map[string]any{"flavor": "com.superlogical.terminal.shell", "label": "飞轮 · " + title, "options": options}},
	}
	out, e := h.rex(ctx, "", nil, "api", "call", "-s", h.Session, "session.new_layer", string(task.JSON(args)))
	if e != nil {
		return fmt.Errorf("无法打开%s %w", title, e)
	}
	var res struct {
		ID     string   `json:"layer_id"`
		Blocks []string `json:"block_ids"`
	}
	if json.Unmarshal(out, &res) != nil || !strings.HasPrefix(res.ID, "layer:") || len(res.Blocks) != 1 || !strings.HasPrefix(res.Blocks[0], "block:") {
		return errors.New("未收到浮动窗格的完整回执")
	}
	return nil
}
