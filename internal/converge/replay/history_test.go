package replay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/converge"
)

func writeJSON(t *testing.T, p string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

type hf = map[string]any

func rev(at, verdict string, findings []hf, reasons ...string) hf {
	return hf{"at": at, "verdict": verdict, "findings": findings, "reasons": reasons, "advisory": []any{"a"}}
}

func ev(r hf, changed ...string) hf {
	return hf{"evidence": hf{"review": r, "executor": hf{"changed-files": changed}}}
}

// historyFixture: task v1 with packets
//   - P1: free-text rounds (transcribed), an architect-lane finding that
//     closes after two rounds, and a minor reclassification (withdrawal).
//   - P2: structured findings; F-1 closes, F-2 stays one round, passes.
//   - P3: no reviews (skipped).
//
// plus plan reviews of two kinds.
func historyFixture(t *testing.T) (string, string) {
	dir := t.TempDir()
	task := filepath.Join(dir, "v1")
	state := hf{
		"status": "done",
		"packets": hf{
			"P1": hf{"milestone": "M-01", "evidence-history": []hf{
				ev(rev("1", "return", nil, "free text one")),
				ev(rev("2", "verification-gap", nil, "free text two")),
				ev(rev("3", "verification-gap", []hf{{"id": "X-1", "severity": "major", "status": "open", "target": "src/x.ts:3", "evidence": "src/x.ts:3 crashes"}}, "free three")),
			}, "evidence": ev(rev("4", "pass", nil))["evidence"]},
			"P2": hf{"milestone": "M-02", "evidence-history": []hf{
				ev(rev("1", "return", []hf{
					{"id": "F-1", "severity": "blocker", "status": "open", "target": "src/a.ts:10", "evidence": "src/a.ts:10 丢失数据，违反 R-01"},
					{"id": "F-2", "severity": "major", "status": "open", "target": hf{"path": "tests/a.test.ts"}, "evidence": "第 5 行只断言长度"},
					{"id": "F-3", "severity": "minor", "status": "open", "target": nil, "evidence": "style"},
					{"id": "F-0", "severity": "blocker", "status": "resolved"},
				}), "src/a.ts", "tests/a.test.ts"),
				ev(rev("2", "return", []hf{
					{"id": "F-1", "severity": "blocker", "status": "resolved"},
					{"id": "F-2", "severity": "minor", "status": "resolved"},
					{"id": "F-2", "severity": "major", "status": "open"},
				})),
				ev(rev("2", "return", nil)), // duplicate review (same at)
			}, "evidence": ev(rev("3", "pass", []hf{{"id": "F-2", "severity": "major", "status": "resolved"}}))["evidence"]},
			"P3": hf{"milestone": "M-02"},
			"P5": hf{"milestone": "M-03", "evidence": ev(rev("1", "return", []hf{{"id": "Z-1", "severity": "blocker", "status": "open", "target": "src/z.ts"}}))["evidence"]},
			"P4": hf{"milestone": "M-03", "evidence-history": []hf{
				ev(rev("1", "return", []hf{{"id": "F-9", "severity": "blocker", "status": "open", "target": "src/b.ts", "evidence": "任务包第 7 行要求；第 3 行缺"}})),
			}, "evidence": ev(rev("2", "pass", []hf{{"id": "F-9", "severity": "minor", "status": "open"}}))["evidence"]},
		},
		"planning": hf{"reviews": []hf{
			{"kind": "design", "verdict": "revise", "target": hf{"Revision": 1}, "findings": []hf{{"id": "D-1", "severity": "blocker", "status": "open", "evidence": "§2 缺少验证 R-01", "target": "§2"}, {"id": "D-2", "severity": "minor", "status": "open"}}},
			{"kind": "design", "verdict": "revise", "target": hf{"Revision": 2}, "findings": []hf{{"id": "D-1", "severity": "blocker", "status": "open"}}},
			{"kind": "design", "verdict": "revise", "target": hf{"Revision": 3}, "findings": []hf{{"id": "D-1", "severity": "blocker", "status": "open"}}},
			{"kind": "design", "verdict": "pass", "target": hf{"Revision": 4}, "findings": []hf{{"id": "D-1", "severity": "blocker", "status": "resolved"}}},
			{"kind": "plan", "verdict": "revise", "target": hf{"Revision": 1}, "findings": []hf{{"id": "D-1", "severity": "major", "status": "open", "evidence": "", "target": "M-01"}, {"id": "D-9", "severity": "major", "status": "minor"}}},
			{"kind": "plan", "verdict": "revise", "target": hf{"Revision": 2}, "findings": []hf{{"id": "D-1", "severity": "minor", "status": "open"}}},
		}},
	}
	writeJSON(t, filepath.Join(task, "state.json"), state)
	writeFile(t, filepath.Join(task, "spec.md"), "| R-01 | x |\n| SJ-01 | y |\nG1（门禁）\nUX-2 here\n")
	zero, one := 0, 1
	ft := hf{"rounds": []hf{
		{"task": "v1", "packet": "P1", "round": 1, "verdict": "return", "items": []hf{
			{"id": "P1-a", "status": "open", "reason": zero, "target": "code"},
			{"id": "P1-b", "status": "open", "reason": one, "target": "code"}, // reason index out of range
		}},
		{"task": "v1", "packet": "P1", "round": 2, "verdict": "verification-gap", "items": []hf{
			{"id": "P1-a", "status": "resolved", "inferred": true, "target": "code"},
			{"id": "P1-b", "status": "resolved", "target": "code"},
			{"id": "P1-k", "status": "open", "reason": zero, "target": "contract-check"},
		}},
		{"task": "v1", "packet": "P1", "round": 3, "verdict": "verification-gap", "supplement": true, "items": []hf{
			{"id": "P1-k", "status": "open", "inferred": true, "target": "contract-check"},
		}},
		{"task": "v1", "packet": "P1", "round": 4, "verdict": "pass", "items": []hf{
			{"id": "P1-k", "status": "resolved", "inferred": true, "target": "contract-check"},
			{"id": "X-1", "status": "resolved", "target": "code"},
		}},
	}}
	ftp := filepath.Join(dir, "ft.json")
	writeJSON(t, ftp, ft)
	return task, ftp
}

func loadFixture(t *testing.T) ([]*Task, Freetext) {
	task, ftp := historyFixture(t)
	t1, err := LoadTask("v1", "首版", task)
	if err != nil {
		t.Fatal(err)
	}
	ft, err := LoadFreetext(ftp)
	if err != nil {
		t.Fatal(err)
	}
	return []*Task{t1}, ft
}

func TestReplayHistoryLanes(t *testing.T) {
	tasks, ft := loadFixture(t)
	if !tasks[0].SpecIDs["R-01"] || !tasks[0].SpecIDs["G1"] || !tasks[0].SpecIDs["UX-2"] || !tasks[0].SpecIDs["SJ-01"] {
		t.Errorf("spec IDs: %v", tasks[0].SpecIDs)
	}
	h, err := ReplayHistory(tasks, ft)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.D) != 4 || h.RawCount != 10 {
		t.Fatalf("packets %d reviews %d", len(h.D), h.RawCount)
	}
	p1, p2 := h.D[0], h.D[1]
	// P1: the developer lane passes at r2, gets X-1 at r3 and passes at r4;
	// the architect lane (P1-k) takes r2–r4 and escalates when r3 closes nothing.
	if trail(p1.Lanes[converge.KindCode]) != "r1 继续 → r2 通过 → r3 继续 → r4 通过" {
		t.Errorf("P1 developer: %s", trail(p1.Lanes[converge.KindCode]))
	}
	if trail(p1.Lanes[converge.KindContract]) != "r2 继续 → r3 **升档**(no-close) → r4 通过" {
		t.Errorf("P1 architect: %s", trail(p1.Lanes[converge.KindContract]))
	}
	if p1.LaneOf["P1-k"] != converge.KindContract || p1.LaneOf["X-1"] != converge.KindCode {
		t.Errorf("routing: %v", p1.LaneOf)
	}
	if p1.PassLabel() != "r4" || p2.PassLabel() != "r3" {
		t.Errorf("pass labels %s %s", p1.PassLabel(), p2.PassLabel())
	}
	// P2 r2: F-1 closed, F-2 reported twice (minor, then open): the open
	// report wins as written in the map, so F-2 stays; continue.
	if trail(p2.Lanes[converge.KindCode]) != "r1 继续 → r2 继续 → r3 通过" {
		t.Errorf("P2: %s", trail(p2.Lanes[converge.KindCode]))
	}
	// DC treats inferred "resolved" as unreported: P1-a stays open in r2.
	dc := h.DC[0]
	if dc.Count(converge.ActionEscalate) == 0 {
		t.Errorf("DC P1: %s", laneTrails(dc))
	}
	if p4 := h.D[2]; trail(p4.Lanes[converge.KindCode]) != "r1 继续 → r2 通过" || p4.PassLabel() != "r2" {
		t.Errorf("P4 withdrawal: %s", laneTrails(p4))
	}
	if len(h.Plans) != 2 {
		t.Fatalf("plan segments: %d", len(h.Plans))
	}
	if trail(h.Plans[0].Steps) != "v1 继续 → v2 **升档**(no-close) → v3 **找你**(no-close) → v4 通过" || trail(h.Plans[1].Steps) != "v1 继续 → v2 通过" {
		t.Errorf("plans: %s | %s", trail(h.Plans[0].Steps), trail(h.Plans[1].Steps))
	}
	if !p1.OverExpected() || p2.OverExpected() {
		t.Error("over expected")
	}
	var sb strings.Builder
	RenderHistory(&sb, h)
	for _, want := range []string{"| v1 | P1 | RVVP |", "| v1 | P5 | R |", "| 否 |", "D 升档", "方案评审（补充）：2 段", "minor-reclass"} {
		if !strings.Contains(sb.String(), want) {
			t.Errorf("render lacks %q:\n%s", want, sb.String())
		}
	}
}

func TestHistoryPassLabelEdges(t *testing.T) {
	if (PacketReplay{}).PassLabel() != "r1" {
		t.Error("no lanes: passes at the first review")
	}
	pr := PacketReplay{Lanes: map[string][]LaneStep{converge.KindCode: {{Label: "r2", Decision: converge.ProgressDecision{Action: converge.ActionContinue}}}}}
	if pr.PassLabel() != "" {
		t.Error("a lane that never passes")
	}
	if verdictLetters([]string{"return", "pass", "pass"}, 1) != "RP·P" {
		t.Error("reviews after the first pass are marked")
	}
	for _, m := range []bool{(historyContract{}).HasCriterion("P", "code", "R-01"), (historyContract{}).Exists("R-01"), (historyContract{}).IsNonGoal("N")} {
		if m {
			t.Error("history has no numbered packet criteria")
		}
	}
	if c, v := (historyContract{}).Covers("P", "R-01"); c || v {
		t.Error("history Covers")
	}
	if firstPass([]snap{{Verdict: "return"}, {Verdict: "return"}}) != 1 {
		t.Error("no pass: last review")
	}
	if (histFinding{Target: 3}).targetString() != "3" {
		t.Error("non-string target")
	}
}

func TestHistoryErrors(t *testing.T) {
	task, ftp := historyFixture(t)
	if _, err := LoadTask("v1", "x", filepath.Join(task, "nope")); err == nil {
		t.Error("missing state.json")
	}
	bad := t.TempDir()
	writeFile(t, filepath.Join(bad, "state.json"), "{")
	if _, err := LoadTask("v1", "x", bad); err == nil {
		t.Error("bad state.json")
	}
	nospec := t.TempDir()
	writeFile(t, filepath.Join(nospec, "state.json"), "{}")
	if _, err := LoadTask("v1", "x", nospec); err == nil {
		t.Error("missing spec.md")
	}
	if _, err := LoadFreetext(filepath.Join(bad, "none.json")); err == nil {
		t.Error("missing freetext")
	}
	if _, err := LoadFreetext(filepath.Join(bad, "state.json")); err == nil {
		t.Error("bad freetext")
	}
	t1, _ := LoadTask("v1", "x", task)
	ft, _ := LoadFreetext(ftp)
	// Verdict mismatch between transcription and state.json.
	wrong := Freetext{}
	for k, v := range ft {
		wrong[k] = v
	}
	r := wrong[ftKey("v1", "P1", 1)]
	r.Verdict = "pass"
	wrong[ftKey("v1", "P1", 1)] = r
	if _, err := ReplayHistory([]*Task{t1}, wrong); err == nil {
		t.Error("verdict mismatch accepted")
	}
	if _, err := ReplayH2([]*Task{t1}, wrong); err == nil {
		t.Error("H2: verdict mismatch accepted")
	}
	// A transcribed item without a target.
	noTarget := Freetext{}
	for k, v := range ft {
		noTarget[k] = v
	}
	r = noTarget[ftKey("v1", "P1", 2)]
	r.Items = append([]ftItem(nil), r.Items...)
	r.Items[2].Target = ""
	noTarget[ftKey("v1", "P1", 2)] = r
	if _, err := ReplayHistory([]*Task{t1}, noTarget); err == nil {
		t.Error("missing target accepted")
	}
	// The same ID routed to two lanes.
	split := Freetext{}
	for k, v := range ft {
		split[k] = v
	}
	r = split[ftKey("v1", "P1", 4)]
	r.Items = []ftItem{{ID: "P1-a", Status: "open", Target: "contract-check"}}
	r.Verdict = "pass"
	split[ftKey("v1", "P1", 4)] = r
	if _, err := ReplayHistory([]*Task{t1}, split); err == nil {
		t.Error("lane conflict accepted")
	}
}
