package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

func TestDoctorOfflineNeverLaunchesClients(t *testing.T) {
	t.Setenv("FW_HOST", "none")
	dir := t.TempDir()
	t.Setenv("FW_HOME", dir)
	cli := filepath.Join(dir, "client")
	stamp := filepath.Join(dir, "called")
	task.Must(os.WriteFile(cli, []byte("#!/bin/sh\nexec /usr/bin/touch "+task.ShellArg(stamp)+"\n"), 0700))
	task.Must(os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[clients.claude]\nprogram = "+strconv.Quote(cli)+"\n[clients.codex]\nprogram = "+strconv.Quote(cli)+"\n"), 0600))
	var out strings.Builder
	if err := doctor([]string{"claude"}, &out); err != nil || !strings.Contains(out.String(), "未调用模型") {
		t.Fatalf("%s %v", out.String(), err)
	}
	for _, a := range [][]string{{"codex"}, {"--live", "codex"}, {"claude", "--live"}, {"--live", "--live"}, {"unknown"}} {
		if err := doctor(a, io.Discard); err == nil {
			t.Errorf("accepted %v", a)
		}
	}
	for _, p := range []string{stamp, filepath.Join(dir, "clients"), filepath.Join(dir, "tasks")} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("unexpected change to %s: %v", p, err)
		}
	}
}

func TestDoctorRequiresThreeBoundReplies(t *testing.T) {
	for _, problem := range []string{"", "failed", "other-session", "missing-session", "wrong-word", "missing-field", "lost-challenge", "canceled"} {
		t.Run("case-"+problem, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var tag, tree string
			seen := map[string]bool{}
			err := checkSession(ctx, seat.Request{}, func(r seat.Request, c context.Context, schema []byte) (seat.Reply, error) {
				if _, ok := c.Deadline(); !ok || len(schema) == 0 || seen[r.Dir] || filepath.Dir(r.Dir) != filepath.Dir(r.Tree) {
					t.Fatal("missing call isolation or deadline")
				}
				seen[r.Dir] = true
				entries, e := os.ReadDir(r.Tree)
				if e != nil || len(entries) != 0 {
					t.Fatal("expected empty workspace")
				}
				if len(seen) == 1 {
					tree = r.Tree
					_, s, _ := strings.Cut(r.Prompt, "记住标记 ")
					tag, _, _ = strings.Cut(s, "，")
					if tag == "" || r.Session != "" {
						t.Fatal("first challenge")
					}
					if problem == "canceled" {
						cancel()
					}
				} else if strings.Contains(r.Prompt, tag) || r.Session != "saved" || r.Tree != tree {
					t.Fatal("must actually resume to learn tag")
				}
				reply := seat.Reply{Body: task.JSON(diagnosticAnswer{tag, []string{"draft", "fixed", "done"}[len(seen)-1]}), Session: "saved"}
				if len(seen) == 2 {
					switch problem {
					case "failed":
						return seat.Reply{}, errors.New("failure")
					case "other-session":
						reply.Session = "different"
					case "missing-session":
						reply.Session = ""
					case "wrong-word":
						reply.Body = task.JSON(diagnosticAnswer{tag, "draft"})
					case "missing-field":
						reply.Body = []byte(`{"word":"fixed"}`)
					case "lost-challenge":
						reply.Body = task.JSON(diagnosticAnswer{"other", "fixed"})
					}
				}
				return reply, nil
			})
			want := 2
			if problem == "" {
				want = 3
			} else if problem == "canceled" {
				want = 1
			}
			if (err == nil) != (problem == "") || len(seen) != want {
				t.Fatalf("calls %d, err %v", len(seen), err)
			}
			if _, e := os.Lstat(tree); !os.IsNotExist(e) {
				t.Fatal("workspace survived", e)
			}
		})
	}
}
