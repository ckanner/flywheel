package seat

import "testing"

func TestNativeLineObservations(t *testing.T) {
	for _, tc := range []struct {
		door string
		rows []struct{ raw, kind, turn, prompt, how string }
	}{
		{"claude", []struct{ raw, kind, turn, prompt, how string }{
			{`{"type":"user","promptId":"a","message":{"content":"work"}}`, "start", "a", "work", ""},
			{`{"type":"user","promptId":"b","message":{"content":[{"type":"tool_result","content":"not a prompt"}]}}`, "more", "", "", ""},
			{`{"type":"user","promptId":"b","isMeta":true,"message":{"content":"noise"}}`, "more", "", "", ""},
			{`{"type":"system","subtype":"turn_duration"}`, "end", "a", "", "done"},
			{`{"type":"user","promptId":"c","message":{"content":[{"type":"text","text":"go"}]}}`, "start", "c", "go", ""},
			{`{"type":"user","message":{"content":"[Request interrupted by user for tool use]"}}`, "end", "c", "", "interrupted"},
			{`{"type":"system","subtype":"turn_duration"}`, "more", "", "", ""},
		}},
		{"codex", []struct{ raw, kind, turn, prompt, how string }{
			{`{"type":"event_msg","payload":{"type":"task_started","turn_id":"X"}}`, "start", "X", "", ""},
			{`{"type":"event_msg","payload":{"type":"user_message","message":"ask"}}`, "start", "X", "ask", ""},
			{`{"type":"response_item","payload":{"type":"message"}}`, "more", "", "", ""},
			{`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"X","error":null}}`, "end", "X", "", "done"},
			{`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"Y","error":{"message":"transport"}}}`, "end", "Y", "", "interrupted"},
			{`{"type":"event_msg","payload":{"type":"turn_aborted","turn_id":"Z"}}`, "end", "Z", "", "interrupted"},
		}},
	} {
		var cur string
		for _, r := range tc.rows {
			line, err := Decode(tc.door, []byte(r.raw), &cur)
			if err != nil || line != (Line{r.kind, r.turn, r.prompt, r.how}) {
				t.Fatalf("%s %s: %+v %v", tc.door, r.raw, line, err)
			}
		}
		for _, bad := range []string{`{}`, "{"} {
			if _, err := Decode(tc.door, []byte(bad), &cur); err == nil {
				t.Fatal(bad)
			}
		}
	}
}
func TestExactRewakeEnvelope(t *testing.T) {
	const note = "[飞轮 t-1-k1] 有信"
	msg := "<task-notification>\n<summary>Stop hook feedback</summary>\n</task-notification>\n<system-reminder>\nStop hook blocking error from command \"UserPromptSubmit\": " + note + "\n\n</system-reminder>"
	if !Matches("claude", msg, note) || Matches("codex", msg, note) || Matches("claude", "I saw "+msg, note) || Matches("claude", msg+"a", note) || Matches("claude", msg, note+"2") {
		t.Fatal("untrusted envelope")
	}
}
