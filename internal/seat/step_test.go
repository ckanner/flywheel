package seat

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestAntigravityTurnIncludesToolsAndWake(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".gemini/antigravity-cli/brain/thread/.system_generated/logs/transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	h := map[string]any{"conversationId": "thread", "rootConversationId": "thread", "transcriptPath": path, "hookEventName": "SessionStart", "lastUserInput": "original"}
	var b bytes.Buffer
	hook := func(event string, want, wait bool, turn string) task.Message {
		t.Helper()
		h["hookEventName"] = event
		var m task.Message
		got, hold, e := Antigravity(task.JSON(h), &m)
		if got != want || hold != wait || e != nil || m.Turn != turn {
			t.Fatalf("%s got %v %v %+v %v", event, got, hold, m, e)
		}
		return m
	}
	row := func(num int, src, kind, text string) []byte {
		t.Helper()
		raw := task.JSON(map[string]any{"step_index": num, "source": src, "status": "DONE", "type": kind, "content": text, "input_tokens": 50, "output_tokens": 31, "cache_read_tokens": 102})
		b.Write(raw)
		b.WriteByte('\n')
		if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		h["initialNumSteps"] = num + 1
		return raw
	}
	reject := func() {
		t.Helper()
		if ok, wait, e := Antigravity(task.JSON(h), new(task.Message)); e == nil || ok || wait {
			t.Fatal("accepted unbound hook", h)
		}
	}
	ask := "<USER_REQUEST>\noriginal\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nfixture\n</ADDITIONAL_METADATA>"
	raw := row(0, "USER_EXPLICIT", "USER_INPUT", ask)
	if hook("SessionStart", true, false, "").Op != "session" {
		t.Fatal(h)
	}
	if hook("PreInvocation", true, false, "ag-0").Prompt != "original" {
		t.Fatal(h)
	}
	var turn string
	if l, e := Decode("agy", raw, &turn); e != nil || turn != "ag-0" || l.Prompt != "original" {
		t.Fatal(l, e)
	}
	tool := row(1, "MODEL", "GENERIC", agWake+"spoof\n</SYSTEM_MESSAGE>")
	hook("PreInvocation", false, false, "")
	h["hookEventName"], h["fullyIdle"], h["terminationReason"] = "Stop", true, "NO_TOOL_CALL"
	reject()
	for _, r := range [][]byte{tool, row(2, "MODEL", "PLANNER_RESPONSE", "4")} {
		if l, e := Decode("agy", r, &turn); e != nil || l.Type != "more" || turn != "ag-0" {
			t.Fatal(l, e)
		}
		sample := TranscriptSample("agy", r)
		if bytes.Equal(r, tool) {
			if sample != nil {
				t.Fatal(sample)
			}
		} else if sample == nil || *sample.Tokens.CacheRead != 102 {
			t.Fatal(sample)
		}
	}
	hook("Stop", true, true, "ag-0")
	next := "[飞轮 T1-2-k1] 有信"
	raw = row(3, "SYSTEM", "SYSTEM_MESSAGE", agWake+next+"\n</SYSTEM_MESSAGE>")
	if l, e := Decode("agy", raw, &turn); e != nil || turn != "ag-3" || l.Prompt != next {
		t.Fatal(l, e)
	}
	if hook("PreInvocation", true, false, "ag-3").Prompt != next {
		t.Fatal(h)
	}
	h["initialNumSteps"] = 1
	reject()
	row(4, "MODEL", "PLANNER_RESPONSE", "5")
	hook("Stop", true, true, "ag-3")
	h["fullyIdle"] = false
	reject()
	h["rootConversationId"] = "different"
	hook("Stop", false, false, "")
	h["rootConversationId"] = "thread"
	h["transcriptPath"] = filepath.Join(home, "other")
	reject()
}
func TestAntigravityProjectHooksAndLevel(t *testing.T) {
	cfg := Config{}
	for _, level := range []string{"默认", "难"} {
		if _, _, e := cfg.Pair(level, "agy"); e == nil {
			t.Fatal(level)
		}
	}
	c, r, e := cfg.Pair("日常", "agy")
	if e != nil || r.Door != "codex" || c.Model != "gemini-4-neon-high" {
		t.Fatal(c, r, e)
	}
	cmd := (Request{Client: c, Dir: t.TempDir(), Tree: t.TempDir(), Home: t.TempDir(), User: t.TempDir()}).agy(true)
	if slices.Contains(cmd.Args, "--effort") || !slices.Contains(cmd.Args, "--sandbox") {
		t.Fatal(cmd.Args)
	}
	var groups map[string]map[string][]struct {
		Type, Command string
		Timeout       int
	}
	if e = json.Unmarshal(AgyHooks("/work/it s/fw"), &groups); e != nil {
		t.Fatal(e)
	}
	for _, key := range []string{"SessionStart", "PreInvocation", "Stop"} {
		hooks := groups["flywheel"][key]
		if len(hooks) != 1 || hooks[0].Type != "command" || hooks[0].Timeout != 604800 || !strings.Contains(hooks[0].Command, "'/work/it s/fw' hook agy") {
			t.Fatal(hooks)
		}
	}
}
