package channel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

func issued(t *testing.T, home string) string {
	t.Helper()
	key := strings.Repeat("k", 32)
	check(t, os.WriteFile(filepath.Join(home, "issue-read-token"), []byte(key+"\n"), 0600))
	return key
}

func TestIssueOnlyReplay(t *testing.T) {
	home, s := stream(t)
	key := issued(t, home)
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit := hits.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/v1/github/events" || r.Method != "GET" || len(q) != 2 || strings.Contains(r.URL.String(), key) || r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("X-Issue-Token") != "" {
			t.Error("bad endpoint or authorization")
		}
		if hit == 1 && (q.Get("boot_id") != "" || q.Get("after_seq") != "0") || hit > 1 && (q.Get("boot_id") != "one:issues" || q.Get("after_seq") != strconv.Itoa(int(hit)-1)) {
			t.Error("wrong cursor", q)
		}
		boot := "one:issues"
		if hit == 3 {
			boot = "two:issues"
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w)
		fmt.Fprintf(w, "{\"type\":\"hello\",\"bootId\":%q,\"latestSeq\":%d,\"serverTimeMs\":5}\n", boot, hit)
		for i := 1; i <= int(hit); i++ {
			fmt.Fprintf(w, `{"type":"github.issue","bootId":%q,"seq":%d,"deliveryId":"00000000-1234-1234-1234-%012d","url":"https://github.com/example/project/issues/6","body":"untrusted, never persist"}`+"\n", boot, i, i)
		}
	}))
	defer ts.Close()
	src := IssueStream{Home: home, URL: ts.URL + "/v1/github/events"}
	check(t, src.Check())
	for n := int64(1); n <= 3; n++ {
		d := Driver{Home: home, Store: s}
		if e := d.Connect(t.Context(), src); !errors.Is(e, io.EOF) {
			t.Fatal(e)
		}
		s2, e := Open(home, "hub")
		check(t, e)
		s = s2
		st, e := s.Status()
		check(t, e)
		if st.Cursor.Seq != n || st.Received != n || int64(st.Pending) != n || st.Cursor.Missing != 0 || n == 3 && st.Cursor.Boot != "two:issues" {
			t.Fatal(st)
		}
		state, e := s.snapshot()
		check(t, e)
		f, e := s.frame(state.Queue[n-1])
		check(t, e)
		if f.Type != Issue || f.ID != "https://github.com/example/project/issues/6" || string(f.Payload) != `{"url":"https://github.com/example/project/issues/6"}` {
			t.Fatal(f)
		}
	}
}

func TestIssueIntakeRestrictions(t *testing.T) {
	home := t.TempDir()
	s := IssueStream{Home: home, URL: "https://hub.invalid/v1/github/events"}
	if s.Check() == nil {
		t.Fatal("no reader key")
	}
	key := issued(t, home)
	check(t, s.Check())
	for _, bad := range []string{"http://example.com/v1/github/events", "https://user@host/v1/github/events", "https://hub.invalid/v1/github/events?key=abc", "https://a/v1/github/events#key", "https://example.net/v1/ws", "https://[", "https:///v1/github/events"} {
		wrong := s
		wrong.URL = bad
		if wrong.Check() == nil {
			t.Fatal(bad)
		}
	}
	both := s
	both.Combined = &sre.Config{Node: "/does/not/exist"}
	if both.Check() == nil {
		t.Fatal("conflicting credentials/endpoint")
	}
	both.URL = ""
	check(t, both.Check())
	if both.Stream(t.Context(), "", 0, nil) == nil {
		t.Fatal("no alert client")
	}
	p := filepath.Join(home, "issue-read-token")
	check(t, os.Chmod(p, 0644))
	if s.Check() == nil {
		t.Fatal("world-readable key")
	}
	check(t, os.Chmod(p, 0600))
	for _, bad := range []string{"short", key + " ", key + "\r\n", key + "\n\n", strings.Repeat("x", 4097)} {
		check(t, os.WriteFile(p, []byte(bad), 0600))
		if s.Check() == nil {
			t.Fatal("bad credential")
		}
	}
	check(t, os.Rename(p, p+".real"))
	check(t, os.Symlink(p+".real", p))
	if s.Check() == nil {
		t.Fatal("following link")
	}
	for _, bad := range []issueNotice{{Type: "hello"}, {Type: "hello", BootID: "new", Seq: 1}, {Type: Issue, BootID: "new", Seq: 1, URL: "https://github.com/o/r/issues/6", Delivery: "invalid"}, {Type: Issue, BootID: "new", Seq: 1, URL: "https://github.com/o/r/issues/6/", Delivery: "00000000-1234-1234-1234-000000000001"}} {
		if _, e := bad.frame(); e == nil {
			t.Fatal(bad)
		}
	}
	rules := Rules{IssueStream: s.URL}
	for i := 0; i < 2; i++ {
		check(t, os.WriteFile(filepath.Join(home, "channels.json"), task.JSON(rules), 0600))
		if _, e := Load(home); e == nil {
			t.Fatal("no route or conflicting connection")
		}
		rules.Alerts = &AlertRule{Repo: home, Exclusive: true, Return: true}
		rules.Issues = []IssueRule{{Repo: home, Slug: "o/r", Login: "reader"}}
	}
	rules.Alerts = nil
	check(t, os.WriteFile(filepath.Join(home, "channels.json"), task.JSON(rules), 0600))
	_, e := Load(home)
	check(t, e)
}

func TestIssueStreamDoesNotFollowOrAdvance(t *testing.T) {
	home, s := stream(t)
	key := issued(t, home)
	d := Driver{Home: home, Store: s}
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed redirect") }))
	defer target.Close()
	for _, data := range []string{"redirect", "type", "bad", `{"type":"hello","bootId":"one","BootId":"x"}`, strings.Repeat("x", 17000), `{"type":"github.issue","seq":1,"bootId":"new","url":"https://github.com/o/r/issues/6","deliveryId":"00000000-1234-1234-1234-000000000001"}`, `{"type":"hello","bootId":"old","latestSeq":0}`} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if data == "redirect" {
				http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
				return
			}
			if data != "type" {
				w.Header().Set("Content-Type", "application/x-ndjson")
			}
			fmt.Fprintln(w, data)
		}))
		src := IssueStream{Home: home, URL: ts.URL + "/v1/github/events"}
		var e error
		if strings.Contains(data, `"old"`) {
			e = src.Stream(t.Context(), "old", 2, func([]byte) error { t.Error("accepted backwards cursor"); return nil })
		} else {
			e = d.Connect(t.Context(), src)
		}
		ts.Close()
		if e == nil || strings.Contains(e.Error(), key) || errors.Is(e, io.EOF) {
			t.Fatal(data[:min(len(data), 30)], e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e := (IssueStream{Home: home, URL: target.URL + "/v1/github/events"}).Stream(ctx, "", 0, nil); e == nil {
		t.Fatal("connected after cancellation")
	}
	v, e := s.Status()
	check(t, e)
	if v != (Status{}) {
		t.Fatal(v)
	}
}
