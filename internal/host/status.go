package host

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"unicode"

	"github.com/ckanner/flywheel/internal/task"
)

// ProgramStatus returns a root status for the run block. Only this block
// reports on the task. Text from a model or a checkout is always encoded.
func ProgramStatus(state, kind, text string, progress int) string {
	switch state {
	case "working", "blocked", "idle", "error", "done", "clear":
	default:
		return ""
	}
	msg := "\x1b]7501;state=" + state + ":app=fw"
	if state == "blocked" && (kind == "permission" || kind == "question" || kind == "auth") {
		msg += ":kind=" + kind
	}
	if (state == "working" || state == "blocked") && progress >= 0 && progress <= 100 {
		msg += ":progress=" + strconv.Itoa(progress)
	}
	var cleaned strings.Builder
	for _, r := range text {
		if cleaned.Len() > 320 {
			break
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) {
			r = ' '
		}
		cleaned.WriteRune(r)
	}
	if s := strings.TrimSpace(cleaned.String()); s != "" {
		msg += ":msg=" + base64.StdEncoding.EncodeToString([]byte(s))
	}
	return msg + "\x1b\\"
}

func (h *Host) Navigate(ctx context.Context, action, origin string) error {
	if h.Mode != "rex" || origin == "" || h.Blocks["run"] != origin || h.Session == "" {
		return errors.New("原来的飞轮窗格已关闭")
	}
	block := origin
	if action == "focus" {
		block = h.Blocks["dev"]
	} else if action == "chat" {
		block = h.Blocks["plan"]
		action = "focus"
	} else if action != "zoom" {
		return errors.New("没有这项窗格操作")
	}
	if block == "" || !strings.HasPrefix(block, "block:") {
		return errors.New("会话尚未就绪")
	}
	all, e := h.list(ctx, h.Session)
	if e != nil {
		return e
	}
	if !all[block] || !all[origin] {
		return errors.New("窗格已改变，请重新选择")
	}
	_, e = h.rex(ctx, task.Generation(""), nil, action, "-s", h.Session, block)
	return e
}

// Follow moves only the panel that this task actually opened. Never move a
// block adopted by position, even if it happens to be running our program.
func (h *Host) Follow(visible map[string]bool) error {
	if h.Mode != "rex" || !h.Chat || h.WorkLayout || h.Session == "" {
		return nil
	}
	run, dev := h.Blocks["run"], h.Blocks["dev"]
	if run == "" || dev == "" || run == dev || !visible[run] || !visible[dev] {
		return nil
	}
	if h.Panes["run"].Block != run || h.Panes["dev"].Block != dev {
		return nil
	}
	if _, err := h.rex(context.Background(), "", nil, "move", run, "right", dev, "-s", h.Session, "--ratio", "34"); err != nil {
		return err
	}
	h.WorkLayout = true
	h.Save()
	return nil
}
