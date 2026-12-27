package seat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/ckanner/flywheel/internal/task"
)

// Plain prose, including stderr, can contain arbitrary project and model
// text. It is never a classifier. Only the client's error envelope counts.
type wireFailure struct {
	Type, Code, Status json.RawMessage
	Error              json.RawMessage
	Info               json.RawMessage `json:"codex_error_info"`
	Reason             string          `json:"error_type"`
	Detail             string          `json:"error_details"`
	Message            string
	Reset              int64 `json:"resets_at"`
	At                 int64 `json:"reset_at"`
	Rejected           bool  `json:"is_error"`
}

func reasonCode(code string) string {
	switch code {
	case "401", "unauthenticated", "unauthorized", "auth", "authentication_failed", "authentication_error", "cloud_credential_error", "oauth_org_not_allowed", "account_on_hold", "login_required", "not_authenticated", "invalid_grant", "auth_required":
		return task.Auth
	case "usage_limit_reached", "usage_limit", "quota_exceeded", "quota", "insufficient_quota", "credit_balance_too_low":
		return task.Quota
	case "429", "rate_limit", "rate_limit_error", "rate_limit_exceeded", "too_many_requests", "resource_exhausted", "server_overloaded":
		return task.Limited
	case "500", "502", "503", "504", "529", "server_error", "internal_server_error", "overloaded_error", "unavailable", "internal", "api_error":
		return task.Server
	case "network_error", "connection_failed", "transport_error", "stream_disconnected", "http_connection_failed", "connection_error", "stream_connection_failed", "stream_disconnected_error":
		return task.Network
	case "408", "timeout", "request_timeout", "timed_out", "deadline_exceeded":
		return task.Timeout
	case "context_window_exceeded", "context_length_exceeded", "prompt_too_long", "context_too_long":
		return task.ContextFull
	case "400", "403", "404", "invalid_request", "invalid_request_error", "invalid_argument", "bad_request", "model_not_found", "billing_error", "permission_denied", "max_output_tokens", "invalid_model":
		return task.Invalid
	case "policy_violation", "content_filter", "content_policy_violation", "cyber_policy", "safety", "safety_filter", "content_policy":
		return task.Filter
	default:
		return task.Unknown
	}
}

func enum(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n int
	if json.Unmarshal(raw, &n) == nil && n > 0 {
		return strconv.Itoa(n)
	}
	var keyed map[string]json.RawMessage
	if json.Unmarshal(raw, &keyed) == nil && len(keyed) == 1 {
		for key := range keyed {
			return key
		}
	}
	return ""
}

var codeName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var sensitive = regexp.MustCompile(`(?i)(?:bearer\s|auth(?:orization)?[=: ]|key[=: ]|password[=: ]|token[=: ]|sk-[a-z]|[A-Za-z0-9_/+.-]{50,})`)

func briefDetail(s string) string {
	if sensitive.MatchString(s) {
		return "诊断含私密内容，请在原客户端查看"
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	r := []rune(strings.Join(strings.Fields(s), " "))
	return string(r[:min(240, len(r))])
}

func fault(door string, data []byte) *task.Failure {
	f := &task.Failure{Door: door, Kind: task.Unknown}
	var w wireFailure
	if json.Unmarshal(data, &w) != nil {
		return f
	}
	var nested wireFailure
	_ = json.Unmarshal(w.Error, &nested)
	detail := w.Detail
	if detail == "" {
		detail = nested.Message
	}
	if detail == "" {
		detail = w.Message
	}
	f.Detail = briefDetail(detail)
	f.Reset = max(w.Reset, w.At, nested.Reset, nested.At)
	for _, c := range []string{enum(w.Info), enum(nested.Info), w.Reason, nested.Reason, enum(nested.Code), enum(nested.Type), enum(w.Error), enum(w.Code), enum(w.Status), enum(nested.Status)} {
		if !codeName.MatchString(c) {
			continue
		}
		if f.Code == "" {
			f.Code = c
		}
		if k := reasonCode(strings.ToLower(c)); k != task.Unknown {
			f.Kind, f.Code = k, c
			break
		}
	}
	if f.Kind != task.Quota && f.Kind != task.Limited {
		f.Reset = 0
	}
	return f
}

func exitFailure(door string, out []byte) *task.Failure {
	f := &task.Failure{Door: door, Kind: task.Unknown}
	if door != "codex" {
		return fault(door, out)
	}
	for line := range bytes.Lines(out) {
		var header struct{ Type string }
		if json.Unmarshal(line, &header) == nil && (header.Type == "turn.failed" || header.Type == "error") {
			if v := fault(door, line); v.Kind != task.Unknown || f.Kind == task.Unknown {
				f = v
			}
		}
	}
	return f
}

func Failure(door string, err error) *task.Failure {
	var f *task.Failure
	if errors.As(err, &f) {
		return f
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &task.Failure{Door: door, Kind: task.Timeout}
	}
	return nil
}
