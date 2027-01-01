package seat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/task"
)

// A tool invocation is not a turn. The step that contains a new request
// identifies the whole turn, including all subsequent tool steps.
type agStep struct {
	Index                *int `json:"step_index"`
	Source, Type, Status string
	Content              json.RawMessage
}

const agWake = "The following is a <SYSTEM_MESSAGE> not actually sent by the user. It is provided by the system as important information to pay attention to.\n\n<SYSTEM_MESSAGE>\nStop hook blocked termination: "

func (s *agStep) read(raw []byte) (Line, error) {
	if e := json.Unmarshal(raw, s); e != nil {
		return Line{}, e
	}
	if s.Index == nil || *s.Index < 0 || s.Type == "" {
		return Line{}, errors.New("Antigravity 记录缺少步骤号或类型")
	}
	if s.Status != "DONE" {
		return more, nil
	}
	var txt string
	switch {
	case s.Source == "USER_EXPLICIT" && s.Type == "USER_INPUT":
		if json.Unmarshal(s.Content, &txt) != nil {
			return Line{}, errors.New("Antigravity 缺少请求原文")
		}
		body, ok := strings.CutPrefix(txt, "<USER_REQUEST>\n")
		if !ok {
			return Line{}, errors.New("Antigravity 用户输入格式未识别")
		}
		end := strings.LastIndex(body, "\n</USER_REQUEST>")
		if end < 0 {
			return Line{}, errors.New("Antigravity 用户输入不完整")
		}
		txt = body[:end]
	case s.Source == "SYSTEM" && s.Type == "SYSTEM_MESSAGE":
		const end = "\n</SYSTEM_MESSAGE>"
		if json.Unmarshal(s.Content, &txt) != nil || !strings.HasPrefix(txt, agWake) || !strings.HasSuffix(txt, end) {
			return more, nil
		}
		txt = strings.TrimSuffix(txt[len(agWake):], end)
	default:
		return more, nil
	}
	return Line{Type: "start", Turn: fmt.Sprintf("ag-%d", *s.Index), Prompt: txt}, nil
}

type callback struct {
	HookEventName, ConversationID, RootConversationID, TranscriptPath string
	InitialNumSteps                                                   *int
	FullyIdle                                                         bool
	Error, TerminationReason                                          string
}

// A Stop is synchronous. Resolve it from the snapshot visible to that hook,
// never from a later published turn. A model response alone cannot close a
// turn, because Antigravity also emits one before each tool call.
func Antigravity(raw []byte, m *task.Message) (submit, hold bool, e error) {
	var h callback
	if err := json.Unmarshal(raw, &h); err != nil {
		return false, false, err
	}
	if h.RootConversationID != h.ConversationID || h.ConversationID == "" {
		return false, false, nil
	}
	sid := h.ConversationID
	if !filepath.IsLocal(sid) || filepath.Base(sid) != sid || sid == "." || strings.HasPrefix(sid, "-") {
		return false, false, errors.New("会话编号无效")
	}
	path := filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli", "brain", sid, ".system_generated", "logs", "transcript_full.jsonl")
	if h.TranscriptPath != path || !filepath.IsAbs(path) {
		return false, false, errors.New("Antigravity 对话记录不在本次会话目录")
	}
	m.Path, m.Session = path, sid
	m.ChatSize = task.ChatSizePtr(path)
	if h.HookEventName == "SessionStart" {
		m.Op, m.Source = "session", "resume"
		return m.ChatSize != nil, false, nil
	}
	if h.HookEventName != "PreInvocation" && h.HookEventName != "Stop" {
		return false, false, nil
	}
	if m.ChatSize == nil || *m.ChatSize == 0 {
		return false, false, errors.New("Antigravity 对话记录缺失")
	}
	offset := max(0, *m.ChatSize-16<<20)
	b, err := task.ReadAfter(path, offset, *m.ChatSize-offset)
	if err != nil || len(b) == 0 || int64(len(b))+offset != *m.ChatSize || b[len(b)-1] != '\n' {
		return false, false, errors.New("Antigravity 对话记录正在变化")
	}
	if offset > 0 {
		_, b, _ = bytes.Cut(b, []byte{'\n'})
	}
	last := true
	for len(b) > 0 {
		end := len(b) - 1
		pos := bytes.LastIndexByte(b[:end], '\n') + 1
		var step agStep
		l, e := step.read(b[pos:end])
		if e != nil {
			return false, false, e
		}
		if h.HookEventName == "PreInvocation" {
			if h.InitialNumSteps == nil || *h.InitialNumSteps != *step.Index+1 {
				return false, false, errors.New("调用的步骤号与记录不符")
			}
			if l.Type != "start" {
				return false, false, nil
			}
			m.Op, m.Turn, m.Prompt = "start", l.Turn, l.Prompt
			if *step.Index == 0 {
				m.Source = "startup"
			}
			return true, false, nil
		}
		if last {
			if h.Error != "" {
				m.Error = "client_failure"
				m.Sample = &task.Sample{Door: "agy", Fault: fault("agy", raw)}
			} else if !h.FullyIdle || h.TerminationReason != "NO_TOOL_CALL" || step.Source != "MODEL" || step.Status != "DONE" || step.Type != "PLANNER_RESPONSE" {
				return false, false, errors.New("Antigravity 尚未确认回合结束")
			}
			last = false
		}
		if l.Type == "start" {
			m.Op, m.Turn = "stop", l.Turn
			return true, m.Error == "", nil
		}
		b = b[:pos]
	}
	return false, false, errors.New("Antigravity 记录尾部找不到本轮的开始")
}
