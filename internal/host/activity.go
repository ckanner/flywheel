package host

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// Only the live screen of the registered block. Full scrollback is expensive
// and can contain unrelated history. Never include its text in diagnostics.
func (h *Host) Activity(role, block string) (string, error) {
	if h == nil || block == "" || h.Server == "" || h.Session == "" || h.Blocks[role] != block {
		return "", errors.New("没有对应的终端")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	args := map[string]any{"method": "format", "block_id": block, "args": map[string]any{
		"area": map[string]any{"from": map[string]any{"tag": "active", "x": 0, "y": 0}}, "max_bytes": 512 << 10, "format": "text",
	}}
	out, err := h.rex(ctx, "", nil, "api", "call", "-s", h.Session, "block.method", string(task.JSON(args)))
	var result struct {
		Content *string
		EOF     bool
		ID      string
	}
	if err != nil || json.Unmarshal(out, &result) != nil || result.Content == nil || !result.EOF || result.ID != "" {
		return "", errors.New("暂时看不到完整的终端画面")
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(*result.Content))), nil
}
