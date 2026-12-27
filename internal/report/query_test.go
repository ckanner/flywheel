package report

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/project"
)

type observationStub struct {
	calls int
	last  string
}

func (s *observationStub) Guard(_ context.Context, cmd string) error {
	if cmd == "forbidden" {
		return errors.New("not read-only")
	}
	return nil
}
func (s *observationStub) Query(_ context.Context, name string, b json.RawMessage) (json.RawMessage, error) {
	s.calls++
	s.last = string(b)
	return json.RawMessage(`{"lines":["ok"],"authorization":"Bearer samplecredential"}`), nil
}
func (*observationStub) Prefetch(_ context.Context, name string, _, _ json.RawMessage) (json.RawMessage, error) {
	if name == "facts" {
		return nil, errors.New("failed")
	}
	return json.RawMessage(`{"tree":"upstream"}`), nil
}
func TestOnlyBoundQueriesReachService(t *testing.T) {
	ctx := t.Context()
	mock := new(observationStub)
	s := Sources{Service: mock, Episode: json.RawMessage(`{"episodeId":"alert1","site":"test"}`), Repo: project.Git{Dir: t.TempDir()}}
	var r Record
	s.Prepare(ctx, &r)
	if len(r.Facts) != 3 || r.Facts[1].Tool != "context" || !strings.Contains(r.Facts[1].Text, "upstream") || r.Facts[2].Problem == "" || r.Facts[0].Text != "" {
		t.Fatal(r.Facts)
	}
	good := `{"site":"test","expr":"up","start":"2026-01-02T02:00:00Z","end":"2026-01-02T03:00:00Z"}`
	m := "grafana_query_metrics"
	for _, q := range []Query{
		{"alert_get_context", `{"episodeId":"wrong"}`},
		{"alert_complete", good},
		{"feishu_get_thread_messages", good},
		{m, strings.Replace(good, "test", "other", 1)},
		{m, strings.Replace(good, "up", "password=secret", 1)},
		{m, strings.Replace(good, "02T03", "12T03", 1)},
		{m, strings.Replace(good, "02T03", "02T01", 1)},
		{m, strings.Replace(good, "00Z", "00", 1)},
		{m, strings.Replace(good, "{", `{"extra":true,`, 1)},
		{m, strings.Replace(good, "{", `{"site":"other",`, 1)},
		{m, "null"},
	} {
		if s.Query(ctx, q).Problem == "" {
			t.Fatal(q)
		}
	}
	if mock.calls != 0 {
		t.Fatal("unbound service call")
	}
	r.Add(s.Query(ctx, Query{m, good}))
	f := r.Facts[len(r.Facts)-1]
	if f.From == "" || f.To == "" || !strings.Contains(f.Text, "ok") || strings.Contains(f.Text, "samplecredential") {
		t.Fatal(f)
	}
	if s.Query(ctx, Query{"alert_get_context", "{}"}).Problem != "" || !strings.Contains(mock.last, "alert1") || mock.calls != 2 {
		t.Fatal(mock)
	}
	r.Add(Evidence{Text: strings.Repeat("a", maxObservation+1)})
	if x := r.Facts[len(r.Facts)-1]; x.Problem == "" || x.Text != "" {
		t.Fatal("partial observation accepted")
	}
}

func TestExperimentStaysInDisposableSnapshot(t *testing.T) {
	d, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(d+"/outside", []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	src := Sources{Service: &observationStub{}, User: d, Home: d + "/fw", Parent: d, Repo: project.Git{Dir: d}, Files: project.Material{Files: map[string][]byte{"n.txt": []byte("original")}}}
	run := func(cmd, name string) Evidence {
		t.Helper()
		b, _ := json.Marshal(experiment{Command: cmd, Files: map[string]string{name: "hello"}})
		return src.Query(t.Context(), Query{"experiment", string(b)})
	}
	for _, name := range []string{"../outside", "/outside", ".git/config", ".fw/info"} {
		if run("cat n.txt", name).Problem == "" {
			t.Error(name)
		}
	}
	if run("forbidden", "file").Problem == "" {
		t.Fatal("command passed guard")
	}
	f := run("test ! -r '"+d+"/outside' && printf 'changed ' >n.txt && cat n.txt file", "file")
	if f.Problem != "" || !strings.Contains(f.Text, "exit 0\nchanged hello") || string(src.Files.Files["n.txt"]) != "original" {
		t.Fatal(f)
	}
	v, e := os.ReadDir(d)
	if e != nil || len(v) != 1 {
		t.Fatal(v, e)
	}
}

func TestObservedThreadOnly(t *testing.T) {
	mock := new(observationStub)
	s := Sources{Service: mock, Episode: json.RawMessage(`{"episodeId":"alarm","site":"test"}`)}
	ask := func(a string) Evidence { return s.Query(t.Context(), Query{"feishu_get_thread_messages", a}) }
	if ask("{}").Problem == "" {
		t.Fatal("thread without observation")
	}
	s.ChatID, s.ThreadID = "c", "thread"
	for _, q := range []string{"null", `{"chatId":"other"}`, `{"limit":51}`, `{"threadId":"other"}`} {
		if ask(q).Problem == "" {
			t.Fatal(q)
		}
	}
	if mock.calls != 0 || ask(`{"limit":25}`).Problem != "" || mock.calls != 1 || !strings.Contains(mock.last, `"threadId":"thread"`) || !strings.Contains(mock.last, `"chatId":"c"`) {
		t.Fatal(mock)
	}
}
