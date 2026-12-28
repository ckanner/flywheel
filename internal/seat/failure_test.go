package seat

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

func TestNativeErrorsAreTyped(t *testing.T) {
	for _, c := range []struct{ raw, category string }{
		{`{"type":"turn.failed","error":{"message":"please sign in","code":"network_error"}}`, task.Network},
		{`{"type":"error","codex_error_info":"usage_limit_reached","resets_at":1893123000}`, task.Quota},
		{`{"type":"error","codex_error_info":{"stream_disconnected":{"attempt":1}}}`, task.Network},
		{`{"type":"error","error":{"code":429}}`, task.Limited},
		{`{"type":"error","error":{"type":"context_window_exceeded"}}`, task.ContextFull},
		{`{"type":"error","error":{"type":"content_policy_violation"}}`, task.Filter},
		{`{"type":"error","error":{"message":"rate_limit, quota or sign in"}}`, task.Unknown},
		{`{"type":"item.completed","code":"server_error"}`, task.Unknown},
		{`not logged in, rate_limit`, task.Unknown},
	} {
		f := exitFailure("codex", []byte(c.raw))
		if f.Kind != c.category || f.Error() == "" {
			t.Fatal(c, f)
		}
		if c.category == task.Quota && f.Reset != 1893123000 {
			t.Fatal(f)
		}
	}
	got := StopFailure("claude", []byte(`{"hook_event_name":"StopFailure","error":"authentication_failed","error_details":"authorization: Bearer secret","last_assistant_message":"private"}`))
	if got == nil || got.Kind != task.Auth || strings.Contains(got.Error(), "secret") || strings.Contains(got.Error(), "private") {
		t.Fatal(got)
	}
	for _, kind := range []string{"Stop", "Interrupt", "SessionStart"} {
		if StopFailure("claude", []byte(`{"hook_event_name":"`+kind+`","error":"interrupted"}`)) != nil {
			t.Fatal(kind)
		}
	}
	if Failure("codex", context.DeadlineExceeded).Kind != task.Timeout || Failure("claude", errors.New("timeout")) != nil {
		t.Fatal("inferred timeout")
	}
	for k, want := range map[string]string{"server_error": task.Server, "invalid_request": task.Invalid, "billing_error": task.Invalid, "rate_limit": task.Limited, "authentication_failed": task.Auth} {
		_, e := (Request{Client: task.Client{Door: "claude"}}).decodeReply([]byte(`{"type":"result","is_error":true,"error":"` + k + `"}`))
		f := Failure("claude", e)
		if f == nil || f.Kind != want || f.Door != "claude" {
			t.Fatal(k, e)
		}
	}
}

func TestNativeUsageKeepsUnknowns(t *testing.T) {
	for _, raw := range []string{
		`{"type":"response_item","payload":{"type":"error","error":"quota"}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"primary":{"used_percent":110}}}}`,
		`{"type":"event_msg","payload":{"type":"agent_message","message":"authentication_failed"}}`,
	} {
		if v := TranscriptSample("codex", []byte(raw)); v != nil {
			t.Fatal(v)
		}
	}
	x := TranscriptSample("codex", []byte(`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":20,"cached_input_tokens":0,"total_tokens":40},"model_context_window":100},"rate_limits":{"primary":{"used_percent":100,"resets_at":80,"window_minutes":10080}}}}`))
	if x == nil || x.Capacity.Short != nil || x.Tokens.Output != nil || *x.Tokens.CacheRead != 0 || *x.Tokens.Context != 40 {
		t.Fatal(x)
	}
	if ok, at := x.Capacity.Exhausted(); !ok || at != 80 {
		t.Fatal(ok, at)
	}
	if got := TranscriptSample("claude", []byte(`{"type":"assistant","message":{"usage":{"input_tokens":12,"output_tokens":2,"cache_read_input_tokens":10}}}`)); got == nil || *got.Tokens.CacheRead != 10 || got.Tokens.CacheWrite != nil {
		t.Fatal(got)
	}
	id, c := ClaudeStatus([]byte(`{"session_id":"s1","context_window":{"used_percentage":38.5},"rate_limits":{"five_hour":{"used_percentage":5},"seven_day":{"used_percentage":33}}}`))
	if id != "s1" || c == nil || *c.Tokens.Context != 38.5 || !c.Capacity.Known() || c.Capacity.Week.Percent != 33 {
		t.Fatal(id, c)
	}
	g := GeminiCapacity([]byte(`{"status":"SUCCESS","command":{"data":{"groups":[{"buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0,"reset_time":"2030-01-01T00:00:00Z"},{"id":"3p-weekly","window":"weekly","remaining_fraction":1},{"id":"gemini-5h","window":"5h"}]}]}}}`))
	if full, at := g.Exhausted(); !full || at != 1893456000 || g.Short != nil {
		t.Fatal(g)
	}
}

func TestCodexExitsBeforeWritingJSON(t *testing.T) {
	for _, tc := range []struct {
		name, result, out, want string
	}{
		{"needs-login", `{"account":null,"requiresOpenaiAuth":true}`, "", task.Auth},
		{"optional", `{"account":null,"requiresOpenaiAuth":false}`, "", task.Unknown},
		{"missing-account", `{"requiresOpenaiAuth":true}`, "", task.Unknown},
		{"missing-requirement", `{"account":null}`, "", task.Unknown},
		{"logged-in", `{"account":{"type":"chatgpt"},"requiresOpenaiAuth":true}`, "", task.Unknown},
		{"malformed", `{"account":null,"requiresOpenaiAuth":"yes"}`, "", task.Unknown},
		{"structured", `{"account":null,"requiresOpenaiAuth":true}`, `{"type":"turn.failed","error":{"code":"network_error"}}`, task.Network},
		{"prose", `{"account":null,"requiresOpenaiAuth":true}`, "not logged in", task.Unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testRequest(t, "codex")
			if err := os.MkdirAll(r.Tree, 0700); err != nil {
				t.Fatal(err)
			}
			script := `
if [ "$1" = --no-daemon ] && [ "$2" = app-server ]; then
  test "$PWD" -ef "$0" || exit 3
  read -r _; echo '{"id":1,"result":{}}'
  read -r _; read -r query
  case "$query" in *account/read*) ;; *) exit 4;; esac
  echo checked > "$0/probed"
  echo '{"id":2,"result":` + tc.result + `}'
  exit 0
fi
echo 'not logged in' >&2
printf '%s' '` + tc.out + `'
exit 1`
			r.Client.Command = []string{"/bin/sh", "-c", script, r.Dir}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			_, err := r.invoke(ctx, r.base())
			f := Failure("codex", err)
			if f == nil || f.Kind != tc.want {
				t.Fatalf("got %v, expected %v", err, tc.want)
			}
			_, stat := os.Stat(r.Dir + "/probed")
			if (stat == nil) != (tc.out == "") {
				t.Errorf("unexpected probe state: %v", stat)
			}
		})
	}
}
