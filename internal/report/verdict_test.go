package report

import (
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/project"
)

func snapshot() (Record, Finding, project.Material) {
	rec := Record{Question: "Was the request healthy?", Commit: strings.Repeat("a", 40), Fault: true, Resolved: true, Facts: []Evidence{
		{ID: "Q1", Tool: "grafana_query_logs", Query: "service", From: "12:00", To: "12:05", Text: "start\nupstream timeout\nfallback succeeded"},
		{ID: "Q2", Tool: "thread", Text: "working", External: true},
		{ID: "Q3", Tool: "grafana_query_metrics", Query: "samples", From: "2026-01-01T00:00:00Z", To: "2026-01-01T00:10:00Z", Text: `{"series":[{"metric":{"signal":"success"},"samples":[{"tsSec":1767225601,"value":"1"}]}]}`},
	}}
	files := project.Material{Files: map[string][]byte{"handler.go": []byte("charge()\nretryAfterTimeout()\nreturn success\n")}}
	f := Finding{Question: rec.Question, Outcome: Confirmed, Conclusion: "Timeout followed by a successful retry", Unknowns: "frequency", Owner: "client", Affected: "one request", Cause: "upstream timeout", Supports: []string{"E1", "E2"}, RuledOut: []Alternative{{"total failure", "E3", "fallback ran"}}, Final: "success", Process: "retry", Telemetry: "missing", Evidence: []Proof{
		{"E1", "@Q1", 2, 2, "upstream timeout", "the first call timed out"},
		{"E2", "handler.go", 2, 2, "retryAfterTimeout()", "implementation"},
		{"E3", "@Q1", 3, 3, "fallback succeeded", "request completed"},
		{"E4", "@Q2", 1, 1, "working", "someone said it worked"},
	}}
	return rec, f, files
}
func TestIncidentEvidence(t *testing.T) {
	r, x, m := snapshot()
	if err := r.Validate(x, m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Recovery(x), "尚未证实") {
		t.Fatal("premature recovery")
	}
	for name, change := range map[string]func(*Finding){
		"unsupported":         func(x *Finding) { x.Supports = x.Supports[:1] },
		"same line":           func(x *Finding) { x.Supports[1] = "E1" },
		"outside opinion":     func(x *Finding) { x.Supports[1] = "E4" },
		"unknown evidence":    func(x *Finding) { x.Supports[1] = "E9" },
		"unclear":             func(x *Finding) { x.BlockedBy = "cannot access" },
		"no other hypothesis": func(x *Finding) { x.RuledOut = nil },
		"not verified":        func(x *Finding) { x.RuledOut[0].Against = "E4" },
		"wrong code":          func(x *Finding) { x.Evidence[1].Start = 3 },
		"lost log":            func(x *Finding) { x.Evidence[0].Source = "@Q6" },
		"changed metric":      func(x *Finding) { x.Evidence[2].Quote = "failed" },
		"not recovered":       func(x *Finding) { x.Telemetry = "normal"; x.NormalSample = "E4" },
		"not healthy":         func(x *Finding) { x.Outcome = Healthy },
		"missing reasoning":   func(x *Finding) { x.Outcome = Possible; x.Cause = ""; x.Supports = nil },
		"no path forward":     func(x *Finding) { x.Outcome = Unknown },
		"non-fault":           func(x *Finding) { x.Outcome = Answer },
	} {
		t.Run(name, func(t *testing.T) {
			r, x, m := snapshot()
			change(&x)
			if err := r.Validate(x, m); err == nil {
				t.Error("unsupported report accepted")
			}
		})
	}
}
func TestRecoveryDoesNotEraseProcessDegradation(t *testing.T) {
	r, x, m := snapshot()
	x.Outcome = Healthy
	x.Telemetry = "normal"
	x.NormalSample = "E5"
	x.Evidence = append(x.Evidence, Proof{"E5", "@Q3", 1, 1, r.Facts[2].Text, "now normal"})
	for _, state := range []string{"failed", "slow", "retry", "fallback", "unknown"} {
		x.Process = state
		if r.Validate(x, m) == nil {
			t.Fatal("healthy despite", state)
		}
	}
	x.Process = "normal"
	x.Conclusion = "a successful sample"
	x.Cause = "expected behavior"
	x.Supports = []string{"E5"}
	x.RuledOut = nil
	x.Evidence = x.Evidence[len(x.Evidence)-1:]
	x.Evidence[0].ID = "E1"
	x.Supports = []string{"E1"}
	x.NormalSample = "E1"
	if err := r.Validate(x, m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{Possible, Unknown} {
		x.Outcome = k
		x.BlockedBy = "sample dropped"
		x.Missing = "request trace"
		x.Next = "repeat with traces"
		if e := r.Validate(x, m); e != nil {
			t.Fatal(e)
		}
	}
	x.Outcome = Answer
	r.Fault = false
	if e := r.Validate(x, m); e != nil {
		t.Fatal(e)
	}
	v := Review{Supported: true, Reason: "evidence supports", Evidence: []Check{{"E1", true, "observed"}}}
	if err := x.Check(v); err != nil {
		t.Fatal(err)
	}
	v.Evidence[0].Valid = false
	if x.Check(v) == nil {
		t.Fatal("review contradicts verdict")
	}
}

func TestNormalSampleNeedsQuotedObservationInsideWindow(t *testing.T) {
	r, x, m := snapshot()
	x.Telemetry = "normal"
	x.NormalSample = "E5"
	f := &r.Facts[2]
	valid := `{"series":[{"samples":[{"tsSec":1767225600.5,"value":"0"}]}]}`
	empty := `{"seriesCount":0,"series":[]}`
	log := `{"streams":[{"entries":[{"tsNs":"1767225600000000000","isoTime":"2026-01-01T00:00:00.000Z","line":"request completed"}]}]}`
	for _, c := range []struct {
		name, raw  string
		logs, want bool
	}{
		{"no rows", empty, false, false},
		{"labels only", `{"series":[{"metric":{"value":"1"},"samples":[]}]}`, false, false},
		{"timestamp only", strings.Replace(valid, `,"value":"0"`, "", 1), false, false},
		{"NaN", strings.Replace(valid, `"0"`, `"NaN"`, 1), false, false},
		{"stale", strings.Replace(valid, "1767225600.5", "1767225599.9", 1), false, false},
		{"future", strings.Replace(valid, "1767225600.5", "1767226200.1", 1), false, false},
		{"wrong shape", log, false, false},
		{"metadata", valid, false, false},
		{"metric", valid, false, true},
		{"logs", log, true, true},
		{"empty log", strings.Replace(log, "request completed", "", 1), true, false},
		{"old log", strings.Replace(log, "2026-", "2025-", 1), true, false},
		{"request failed", `{"error":"failed"}`, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.Tool = "grafana_query_metrics"
			if c.logs {
				f.Tool = "grafana_query_logs"
			}
			f.Text = readable([]byte(c.raw))
			p := Proof{"E5", "@Q3", 1, strings.Count(f.Text, "\n") + 1, f.Text, "reported as normal"}
			if c.name == "metadata" {
				p.End = 2
				p.Quote = strings.Join(strings.Split(f.Text, "\n")[:2], "\n")
			}
			if err := r.Verify(p, m); err != nil {
				t.Fatal("bad control quotation", err)
			}
			v := x
			v.Evidence = append(x.Evidence, p)
			if err := r.Validate(v, m); (err == nil) != c.want {
				t.Fatal("sample decision", err)
			}
		})
	}
}

func TestFaultStatusLine(t *testing.T) {
	for _, c := range []struct{ final, process, telemetry, text string }{
		{"success", "normal", "normal", "最终成功，过程正常，监控数据正常"},
		{"failure", "failed", "abnormal", "最终失败，过程中出现失败，监控数据异常"},
		{"unknown", "slow", "missing", "最终结果未知，过程中出现延迟，缺少监控数据"},
		{"success", "fallback", "abnormal", "最终成功，过程中启用兜底，监控数据异常"},
		{"success", "retry", "unknown", "最终成功，过程中发生重试，监控状况未知"},
		{"unknown", "unknown", "unknown", "最终结果未知，过程未知，监控状况未知"},
	} {
		v := Finding{Final: c.final, Process: c.process, Telemetry: c.telemetry}
		if got := v.StatusLine(); got != c.text {
			t.Errorf("got %q, want %q", got, c.text)
		}
	}
}
