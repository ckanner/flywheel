// Package seat keeps wire formats and command line details outside the judge.
package seat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Line is a single observation. The decoder only needs the last open turn,
// which must be checkpointed with the byte offset, never inferred from a hook.
type Line struct {
	Type   string `json:"type"`
	Turn   string `json:"turn"`
	Prompt string `json:"prompt"`
	How    string `json:"how"`
}

func Decode(door string, raw []byte, turn *string) (Line, error) {
	var line Line
	var err error
	switch door {
	case "codex":
		line, err = codexLine(raw, *turn)
	case "claude":
		line, err = claudeLine(raw, *turn)
	case "agy":
		var step agStep
		line, err = step.read(raw)
	default:
		err = json.Unmarshal(raw, &line)
	}
	if err != nil {
		return Line{}, err
	}
	if line.Type == "" || (line.Type == "start" || line.Type == "end") && line.Turn == "" {
		return Line{}, fmt.Errorf("对话记录缺少类型或轮次")
	}
	if line.Type == "start" {
		*turn = line.Turn
	} else if line.Type == "end" && *turn == line.Turn {
		*turn = ""
	}
	return line, nil
}

var more = Line{Type: "more"}

func codexLine(raw []byte, turn string) (Line, error) {
	var row struct {
		Type    string
		Payload json.RawMessage
	}
	if err := json.Unmarshal(raw, &row); err != nil || row.Type == "" {
		return Line{}, err
	}
	if row.Type != "event_msg" {
		return more, nil
	}
	var m struct {
		Type                 string
		Turn                 string `json:"turn_id"`
		Message, Error, Item json.RawMessage
	}
	if err := json.Unmarshal(row.Payload, &m); err != nil || m.Type == "" {
		return Line{}, err
	}
	switch m.Type {
	case "task_started":
		return Line{Type: "start", Turn: m.Turn}, nil
	case "item_completed":
		var item struct {
			Type    string
			Content json.RawMessage
		}
		if err := json.Unmarshal(m.Item, &item); err != nil {
			return Line{}, err
		}
		if item.Type != "UserMessage" {
			return more, nil
		}
		var parts []struct{ Type, Text string }
		if err := json.Unmarshal(item.Content, &parts); err != nil {
			return Line{}, err
		}
		var prompt string
		if len(parts) == 1 && parts[0].Type == "text" {
			prompt = parts[0].Text
		}
		return Line{Type: "start", Turn: m.Turn, Prompt: prompt}, nil
	case "user_message":
		if m.Turn == "" {
			m.Turn = turn
		}
		if m.Turn != "" {
			var prompt string
			if err := json.Unmarshal(m.Message, &prompt); err != nil {
				return Line{}, err
			}
			return Line{Type: "start", Turn: m.Turn, Prompt: prompt}, nil
		}
	case "task_complete", "turn_aborted":
		how := "done"
		if m.Type == "turn_aborted" || len(m.Error) > 0 && !bytes.Equal(m.Error, []byte("null")) && !bytes.Equal(m.Error, []byte(`""`)) {
			how = "interrupted"
		}
		return Line{Type: "end", Turn: m.Turn, How: how}, nil
	}
	return more, nil
}
func claudeLine(raw []byte, turn string) (Line, error) {
	var row struct {
		Type, Subtype, PromptID               string
		IsMeta, IsSidechain, IsCompactSummary bool
		Message                               json.RawMessage
	}
	if err := json.Unmarshal(raw, &row); err != nil || row.Type == "" {
		return Line{}, err
	}
	if row.IsSidechain || row.IsMeta || row.IsCompactSummary {
		return more, nil
	}
	if row.Type == "system" && row.Subtype == "turn_duration" {
		if row.PromptID != "" {
			turn = row.PromptID
		}
		if turn == "" {
			return more, nil
		}
		return Line{Type: "end", Turn: turn, How: "done"}, nil
	}
	if row.Type != "user" {
		return more, nil
	}
	var msg struct{ Content json.RawMessage }
	if err := json.Unmarshal(row.Message, &msg); err != nil {
		return Line{}, err
	}
	var txt string
	if err := json.Unmarshal(msg.Content, &txt); err != nil {
		var parts []struct{ Type, Text string }
		if err = json.Unmarshal(msg.Content, &parts); err != nil {
			return Line{}, err
		}
		if len(parts) == 0 {
			return more, nil
		}
		for _, part := range parts {
			if part.Type == "tool_result" {
				return more, nil
			}
			if part.Type == "text" {
				txt += part.Text
			}
		}
	}
	if txt == "[Request interrupted by user]" || txt == "[Request interrupted by user for tool use]" {
		if row.PromptID != "" {
			turn = row.PromptID
		}
		if turn == "" {
			return more, nil
		}
		return Line{Type: "end", Turn: turn, How: "interrupted"}, nil
	}
	// Context annotations, command output and replayed tool results lack a prompt id.
	if row.PromptID == "" {
		return more, nil
	}
	return Line{Type: "start", Turn: row.PromptID, Prompt: txt}, nil
}

func Matches(door, prompt, note string) bool {
	if prompt == note {
		return true
	}
	if door != "claude" {
		return false
	}
	const start = "<task-notification>\n<summary>Stop hook feedback</summary>\n</task-notification>\n<system-reminder>\nStop hook blocking error from command "
	if !strings.HasPrefix(prompt, start) || !strings.HasSuffix(prompt, "\n</system-reminder>") {
		return false
	}
	msg := strings.TrimRight(strings.TrimSuffix(prompt[len(start):], "\n</system-reminder>"), "\n")
	return msg == `"UserPromptSubmit": `+note || msg == `"SessionStart": `+note
}
