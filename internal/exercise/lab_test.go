package exercise

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
)

func fixture(t *testing.T, mode string) (Lab, Report) {
	t.Helper()
	dir := t.TempDir()
	l := Lab{Lab: evidence.Lab{Home: dir, User: t.TempDir(), Dir: dir}, Source: dir + "/app", Out: dir + "/proof", App: agreement.Application{Mode: mode, Isolated: true}}
	if e := os.Mkdir(l.Source, 0700); e != nil {
		t.Fatal(e)
	}
	r := Report{Mode: mode, Candidate: strings.Repeat("a", 40), Operator: "codex", Reader: "agy", Authors: []string{"claude"}, Steps: []Step{{ID: "A1.1", Do: "run", Criterion: "A1"}}}
	return l, r
}
func TestApplicationUsesDataArgumentsAndReturnsExactBytes(t *testing.T) {
	l, r := fixture(t, "cli")
	const py = `import os,pathlib,socket,sys
try:
 pathlib.Path("cli.py").write_text("modified")
 print("unsafe")
except OSError: print("readonly")
s=socket.socket()
try:
 s.bind(("127.0.0.1",0))
 print("unsafe")
except OSError: print("private")
print(sys.argv[1])
print(input())
sys.exit(3)
`
	if e := os.WriteFile(l.Source+"/cli.py", []byte(py), 0600); e != nil {
		t.Fatal(e)
	}
	l.App.Start = "/usr/bin/python3 -B cli.py"
	msg := "$(echo wrong); $HOME '"
	s := Script{Moves: []Move{{ID: "A1.1", Args: []string{msg}, Body: "my input\n"}}}
	if e := l.Use(t.Context(), &r, s); e != nil {
		t.Fatal(e)
	}
	o := r.Observations[0]
	if o.Status != 3 || !strings.Contains(o.Seen, "readonly\nprivate\n"+msg+"\nmy input") {
		t.Fatal(o)
	}
	r.Marks = []Mark{{ID: "A1.1", Quote: msg, Why: "exact", Conclusion: "未过"}}
	if e := r.Validate(l.Out); e != nil || len(r.Failed()) != 1 {
		t.Fatal(e, r)
	}
	r.Marks[0].Quote = "invented"
	if e := r.Validate(l.Out); e == nil {
		t.Fatal("invented quote")
	}
	r.Marks[0].Quote = msg
	if e := os.WriteFile(filepath.Join(l.Out, o.Artifact), []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := r.Validate(l.Out); e == nil {
		t.Fatal("stale artifact")
	}
}

const service = `from http.server import HTTPServer, BaseHTTPRequestHandler
import os
class App(BaseHTTPRequestHandler):
 def do_POST(self):
  data=self.rfile.read(int(self.headers.get('Content-Length','0')))
  self.send_response(201)
  self.end_headers()
  self.wfile.write(b"stored "+data)
 def do_GET(self):
  if self.path=="/jump":
   self.send_response(302)
   self.send_header("Location","/destination")
  else:self.send_response(200 if self.path=="/health" else 404)
  self.end_headers()
  self.wfile.write(b"page "+self.path.encode())
HTTPServer(("127.0.0.1",int(os.environ["PORT"])),App).serve_forever()
`

func TestServiceNormalInvalidAndRedirect(t *testing.T) {
	l, r := fixture(t, "http")
	if e := os.WriteFile(l.Source+"/api.py", []byte(service), 0600); e != nil {
		t.Fatal(e)
	}
	l.App.Start = "/usr/bin/python3 -B api.py"
	l.App.Ready = "http://127.0.0.1:$PORT/health"
	r.Steps = append(r.Steps, Step{ID: "A1.2"}, Step{ID: "A1.3"})
	script := Script{Moves: []Move{{ID: "A1.1", Method: "POST", Path: "/create", Body: `{"a":5}`}, {ID: "A1.2", Method: "GET", Path: "/missing"}, {ID: "A1.3", Method: "GET", Path: "/jump"}}}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if e := l.Use(ctx, &r, script); e != nil {
		t.Fatal(e)
	}
	for i, status := range []int{201, 404, 302} {
		o := r.Observations[i]
		quote := []string{`stored {"a":5}`, "page /missing", "page /jump"}[i]
		if o.Status != status || !strings.Contains(o.Seen, quote) {
			t.Fatal(o)
		}
		r.Marks = append(r.Marks, Mark{ID: fmt.Sprintf("A1.%d", i+1), Conclusion: "通过", Quote: quote, Why: "as expected"})
	}
	if e := r.Validate(l.Out); e != nil {
		t.Fatal(e)
	}
	r.Marks = r.Marks[:2]
	if e := r.Validate(l.Out); e == nil {
		t.Fatal("missing step")
	}
	files, e := filepath.Glob(l.Dir + "/exercise-*")
	if e != nil || len(files) != 0 {
		t.Fatal(files, e)
	}
}
func TestNoOperationWithoutScopeAndIsolation(t *testing.T) {
	l, r := fixture(t, "http")
	s := Script{Moves: []Move{{ID: "A1.1", Method: "GET", Path: "/"}}}
	for _, url := range []string{"http://outside.invalid/", "//host", "/%2fother", "/a#b", "/\\url", "*"} {
		trial := s
		trial.Moves = slices.Clone(s.Moves)
		trial.Moves[0].Path = url
		if r.CheckScript(trial) == nil {
			t.Fatal(url)
		}
	}
	l.App.Start = "exit 0"
	l.App.Ready = "http://127.0.0.1:$PORT/"
	l.App.Isolated = false
	if e := l.Use(t.Context(), &r, s); e == nil || !strings.Contains(e.Error(), "隔离") {
		t.Fatal(e)
	}
	if _, e := os.Stat(l.Out); !os.IsNotExist(e) {
		t.Fatal("touched application")
	}
	for _, person := range []string{"claude", "codex", ""} {
		r.Reader = person
		if r.Independent() {
			t.Fatal(person)
		}
	}
}

func TestListenerPIDRequiresOneProcess(t *testing.T) {
	for _, s := range []string{"p123\n", "p123\nf4\n"} {
		if v, e := listenerPID(s); e != nil || v != 123 {
			t.Fatal(v, e)
		}
	}
	for _, s := range []string{"", "p42\np27\n", "p123\nf4\np42\nf6\n", "p1\nf1a", "x123", "p123\nf4\nf6"} {
		if _, e := listenerPID(s); e == nil {
			t.Fatal(s)
		}
	}
}

func TestEvidenceIsReadableWithoutChangingBytes(t *testing.T) {
	for _, v := range []struct{ data, suffix string }{
		{"成功\n\t\r\n", ".txt"}, {"header\x00data", ".bin"}, {"\xff", ".bin"}, {"", ".txt"},
	} {
		l, r := fixture(t, "http")
		if e := os.Mkdir(l.Out, 0700); e != nil {
			t.Fatal(e)
		}
		if e := r.collect(l.Out, "GET /", "", 200, []byte(v.data)); e != nil {
			t.Fatal(e)
		}
		o := &r.Observations[0]
		if o.Artifact != "A1.1"+v.suffix {
			t.Fatal(o.Artifact)
		}
		got, e := r.Evidence(l.Out)
		if e != nil || string(got[o.Artifact]) != v.data {
			t.Fatal(e, got)
		}
		name := "A1.1.bin"
		if v.suffix == ".bin" {
			name = "A1.1.txt"
		}
		if e := os.Rename(filepath.Join(l.Out, o.Artifact), filepath.Join(l.Out, name)); e != nil {
			t.Fatal(e)
		}
		o.Artifact = name
		_, e = r.Evidence(l.Out)
		if (e != nil) != (v.suffix == ".bin") {
			t.Fatal("legacy text and mislabeled binary", o, e)
		}
	}
}

func TestJoinedApplicationUsesReadOnlyPeers(t *testing.T) {
	l, r := fixture(t, "cli")
	peer := t.TempDir()
	l.Peers = map[string]string{"main": peer}
	for path, data := range map[string]string{
		peer + "/value.txt": "from other repo", peer + "/.mcp.json": "private",
		l.Source + "/client.py": `from pathlib import Path
root=Path(".fw/peers/main")
assert not (root/".mcp.json").exists()
file=root/"value.txt"
print(file.read_text())
try:
 file.write_text("changed")
except OSError:
 print("frozen")
`,
	} {
		if e := os.WriteFile(path, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	l.App.Start = "/usr/bin/python3 -B client.py"
	if e := l.Use(t.Context(), &r, Script{Moves: []Move{{ID: "A1.1"}}}); e != nil {
		t.Fatal(e)
	}
	if o := r.Observations[0]; o.Status != 0 || !strings.Contains(o.Seen, "from other repo\nfrozen") {
		t.Fatal(o)
	}
	// Even edits performed outside the application invalidate the receipt.
	l.Out = l.Home + "/next"
	w, close, e := l.isolate()
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(w.work+"/.fw/peers/main/value.txt", []byte("tamper"), 0600); e != nil {
		t.Fatal(e)
	}
	if close() == nil {
		t.Fatal("accepted changed dependency")
	}
	l.Peers = map[string]string{"../outside": peer}
	if _, _, e = l.isolate(); e == nil {
		t.Fatal("path escape")
	}
}
