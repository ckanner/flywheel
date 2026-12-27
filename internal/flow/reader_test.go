package flow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

// Exercise the real client settings with the actual review path. Testing
// file existence alone missed the case where the client denied its own cwd.
func checkReaderAccess(t *testing.T, req seat.Request, schema []byte) {
	t.Helper()
	req.Binary = "/usr/local/bin/fw"
	cmd, err := req.Start(schema)
	check(t, err)
	var cfg struct {
		Sandbox struct {
			Filesystem struct{ DenyRead, DenyWrite []string }
		}
	}
	for name, data := range cmd.Files {
		if strings.HasPrefix(filepath.Base(name), "settings-") {
			check(t, json.Unmarshal(data, &cfg))
		}
	}
	fs := cfg.Sandbox.Filesystem
	for _, denied := range fs.DenyRead {
		if denied == req.Tree || strings.HasPrefix(req.Tree, denied+"/") {
			t.Fatal("evidence is inside a denied path", denied)
		}
	}
	for _, name := range []string{"tasks", "clients", "sre.json", "inbound", "issue-read-token"} {
		if !slices.Contains(fs.DenyRead, filepath.Join(req.Home, name)) {
			t.Fatal("private location visible", name)
		}
	}
	if !slices.Contains(fs.DenyWrite, req.Tree) {
		t.Fatal("reader can modify evidence")
	}
}

func TestStandalonePrivateWorkspace(t *testing.T) {
	p := trial(t, "")
	spec, err := p.Inquiry(t.Context(), ReviewRequest{Request: "Read the limit function.", Author: "codex"})
	check(t, err)
	j := InspectJob{Home: p.Home, ID: p.ID, User: p.User, Spec: spec, Instance: task.Token(), Out: filepath.Join(p.Home, "tasks", p.ID, "rounds/1/inspect/out")}
	check(t, os.MkdirAll(j.Out, 0700))
	var copyDir string
	j.Ask = func(ctx context.Context, r seat.Request, schema []byte) (seat.Reply, error) {
		checkReaderAccess(t, r, schema)
		copyDir = r.Tree
		b, e := os.ReadFile(filepath.Join(copyDir, "clamp.py"))
		check(t, e)
		f := Findings{Complete: true, Summary: "Read limit", Checked: []task.Citation{{Path: "clamp.py", Start: 1, End: 1, Quote: strings.TrimSpace(string(b))}}, Rows: []task.Finding{}}
		return seat.Reply{Body: task.JSON(f)}, nil
	}
	v, err := j.Run(t.Context())
	check(t, err)
	if v.Report == nil || copyDir == "" {
		t.Fatal("no proof", v)
	}
	if _, err = os.Lstat(copyDir); !os.IsNotExist(err) {
		t.Fatal("copy not removed", err)
	}
}
