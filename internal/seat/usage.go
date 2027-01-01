package seat

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

type bucket struct {
	Percentage *float64 `json:"used_percentage"`
	Minutes    int      `json:"window_minutes"`
	Duration   int      `json:"windowDurationMins"`
	Used       *float64 `json:"used_percent"`
	UsedAlt    *float64 `json:"usedPercent"`
	Reset      int64    `json:"resets_at"`
	ResetAlt   int64    `json:"resetsAt"`
}

func (b bucket) read() *task.Window {
	p := b.Used
	if p == nil {
		p = b.Percentage
	}
	if p == nil {
		p = b.UsedAlt
	}
	if p == nil || *p < 0 || *p > 100 {
		return nil
	}
	return &task.Window{Minutes: max(0, b.Minutes, b.Duration), Percent: *p, Reset: max(0, b.Reset, b.ResetAlt)}
}

type windows struct {
	Primary, Secondary bucket
	Five               bucket `json:"five_hour"`
	Seven              bucket `json:"seven_day"`
}

func (b windows) codex() task.Capacity {
	p, s := b.Primary.read(), b.Secondary.read()
	if p != nil && p.Minutes == 10080 && (s == nil || s.Minutes != 10080) {
		p, s = s, p
	}
	return task.Capacity{Short: p, Week: s}
}

type tokenCounts struct {
	Input    *int64 `json:"input_tokens"`
	Output   *int64 `json:"output_tokens"`
	Total    *int64 `json:"total_tokens"`
	Cached   *int64 `json:"cached_input_tokens"`
	Read     *int64 `json:"cache_read_input_tokens"`
	Write    *int64 `json:"cache_creation_input_tokens"`
	WriteAlt *int64 `json:"cache_write_input_tokens"`
	ReadAlt  *int64 `json:"cache_read_tokens"`
}

func (u tokenCounts) read() *task.Tokens {
	if u.Read == nil {
		u.Read = u.Cached
	}
	if u.Read == nil {
		u.Read = u.ReadAlt
	}
	if u.Write == nil {
		u.Write = u.WriteAlt
	}
	t := task.Tokens{Input: u.Input, Output: u.Output, CacheRead: u.Read, CacheWrite: u.Write}
	if t == (task.Tokens{}) {
		return nil
	}
	for _, v := range []*int64{t.Input, t.Output, t.CacheRead, t.CacheWrite} {
		if v != nil && *v < 0 {
			return nil
		}
	}
	return &t
}
func Counts(b []byte) *task.Tokens {
	var u tokenCounts
	if json.Unmarshal(b, &u) != nil {
		return nil
	}
	return u.read()
}

// TranscriptSample is independent of turn parsing. Only native event records can
// supply an error. Tool outputs, user messages and stderr are untrusted text.
func TranscriptSample(door string, raw []byte) *task.Sample {
	s := &task.Sample{Door: door}
	switch door {
	case "agy":
		var row struct {
			Type, Status, Source string
			tokenCounts
		}
		if json.Unmarshal(raw, &row) != nil || row.Type != "PLANNER_RESPONSE" || row.Source != "MODEL" || row.Status != "DONE" {
			return nil
		}
		s.Tokens = row.tokenCounts.read()
	case "codex":
		if !bytes.Contains(raw, []byte("token_count")) && !bytes.Contains(raw, []byte("error")) && !bytes.Contains(raw, []byte("task_complete")) {
			return nil
		}
		var row struct {
			Type    string
			Payload json.RawMessage
		}
		if json.Unmarshal(raw, &row) != nil || row.Type != "event_msg" {
			return nil
		}
		var p struct {
			Type   string
			Error  json.RawMessage
			Limits windows `json:"rate_limits"`
			Info   struct {
				Usage tokenCounts `json:"last_token_usage"`
				Size  int64       `json:"model_context_window"`
			}
		}
		if json.Unmarshal(row.Payload, &p) != nil {
			return nil
		}
		switch p.Type {
		case "token_count":
			s.Capacity = p.Limits.codex()
			u := p.Info.Usage
			s.Tokens = u.read()
			if s.Tokens != nil && u.Total != nil && *u.Total >= 0 && p.Info.Size > 0 {
				pct := min(100, 100*float64(*u.Total)/float64(p.Info.Size))
				s.Tokens.Context = &pct
			}
		case "error":
			s.Fault = fault(door, row.Payload)
		case "task_complete":
			if len(p.Error) > 0 && string(p.Error) != "null" && string(p.Error) != `""` {
				s.Fault = fault(door, row.Payload)
			}
		}
	case "claude":
		if !bytes.Contains(raw, []byte("usage")) {
			return nil
		}
		var row struct {
			Type                string
			IsSidechain, IsMeta bool
			Message             struct{ Usage tokenCounts }
		}
		if json.Unmarshal(raw, &row) != nil || row.Type != "assistant" || row.IsSidechain || row.IsMeta {
			return nil
		}
		s.Tokens = row.Message.Usage.read()
	}
	if s.Fault == nil && s.Tokens == nil && !s.Capacity.Known() {
		return nil
	}
	return s
}

func StopFailure(door string, raw []byte) *task.Failure {
	var row struct {
		Event string `json:"hook_event_name"`
		Error string
	}
	if json.Unmarshal(raw, &row) != nil || row.Event != "StopFailure" && (row.Event != "Stop" || row.Error == "" || row.Error == "interrupted") {
		return nil
	}
	return fault(door, raw)
}

func ClaudeStatus(raw []byte) (string, *task.Sample) {
	var row struct {
		Session string  `json:"session_id"`
		Limits  windows `json:"rate_limits"`
		Context struct {
			Used *float64 `json:"used_percentage"`
		} `json:"context_window"`
	}
	if json.Unmarshal(raw, &row) != nil || row.Session == "" {
		return "", nil
	}
	s := &task.Sample{Door: "claude", Capacity: task.Capacity{Short: row.Limits.Five.read(), Week: row.Limits.Seven.read()}}
	if p := row.Context.Used; p != nil && *p >= 0 && *p <= 100 {
		s.Tokens = &task.Tokens{Context: p}
	}
	if !s.Capacity.Known() && s.Tokens == nil {
		return "", nil
	}
	return row.Session, s
}

func GeminiCapacity(raw []byte) task.Capacity {
	var row struct {
		Status  string
		Command struct {
			Data struct {
				Groups []struct {
					Buckets []struct {
						ID, Window string
						Remaining  *float64 `json:"remaining_fraction"`
						Reset      string   `json:"reset_time"`
					}
				}
			}
		}
	}
	var out task.Capacity
	if json.Unmarshal(raw, &row) != nil || row.Status != "SUCCESS" {
		return out
	}
	for _, g := range row.Command.Data.Groups {
		for _, b := range g.Buckets {
			if !strings.HasPrefix(b.ID, "gemini-") || b.Remaining == nil || *b.Remaining < 0 || *b.Remaining > 1 {
				continue
			}
			w := &task.Window{Percent: 100 * (1 - *b.Remaining)}
			if at, e := time.Parse(time.RFC3339, b.Reset); e == nil {
				w.Reset = at.Unix()
			}
			switch b.Window {
			case "weekly":
				out.Week = w
			case "5h":
				out.Short = w
			}
		}
	}
	return out
}
