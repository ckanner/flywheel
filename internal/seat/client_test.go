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

func testRequest(t *testing.T, door string) Request {
	t.Helper()
	root := t.TempDir()
	return Request{Client: task.Client{Door: door, Command: []string{door}, Native: true, Model: "sample", Effort: "high"}, Tree: filepath.Join(root, "repo"), Main: filepath.Join(root, "main"), Home: filepath.Join(root, "fw"), User: root, Dir: filepath.Join(root, "job"), Binary: filepath.Join(root, "my fw"), Role: "dev", Prompt: "read the file"}
}
func TestNativeCommandsAndProfiles(t *testing.T) {
	for _, door := range []string{"codex", "claude", "agy"} {
		t.Run(door, func(t *testing.T) {
			t.Setenv("REX_SERVER", "should not be copied")
			t.Setenv("AWS_PROFILE", "should not be copied")
			t.Setenv("OSC7577_TOKEN", "should not be copied")
			t.Setenv("FW_BEARER", "should not be copied")
			r := testRequest(t, door)
			for _, resume := range []string{"", "thread"} {
				r.Session = resume
				for _, schema := range []string{"", `{"type":"object"}`} {
					cmd, err := r.Start([]byte(schema))
					if err != nil {
						t.Fatal(err)
					}
					if strings.Contains(strings.Join(cmd.Env, ","), "should not be copied") || cmd.Args[0] != door || cmd.Args[len(cmd.Args)-1] != r.Prompt || slices.Contains(cmd.Args, "-c") || strings.Contains(strings.Join(cmd.Args, " "), "dangerously") {
						t.Fatalf("unsafe argv: %v", cmd.Args)
					}
					if resume != "" && !slices.Contains(cmd.Args, "thread") {
						t.Fatalf("no resume: %v", cmd.Args)
					}
					if err = r.Prepare(cmd); err != nil {
						t.Fatal(err)
					}
					if err = r.Prepare(cmd); err != nil {
						t.Fatal(err)
					}
					for path, raw := range cmd.Files {
						if filepath.Base(path) == "schema.json" {
							continue
						}
						for _, part := range []string{".git", ".claude", ".agents", ".mcp.json", ".codex", ".gemini", ".npmrc"} {
							if schema != "" && door == "codex" && part == ".mcp.json" {
								continue
							}
							if schema != "" && door == "codex" && (part == ".agents") {
								continue
							}
							if !bytes.Contains(raw, []byte(part)) {
								t.Errorf("missing %s in %s", part, path)
							}
						}
						if door == "codex" {
							for _, s := range []string{"network_proxy = true", `"*" = "allow"`, "allow_local_binding = true"} {
								if !bytes.Contains(raw, []byte(s)) {
									t.Fatal(s)
								}
							}
							if !slices.Contains(cmd.Args, "--no-daemon") || slices.Contains(r.Queue().Args, "--no-daemon") {
								t.Fatal("daemon policy")
							}
						} else if !json.Valid(raw) {
							t.Fatal("invalid settings")
						}
					}
					r.Dir = t.TempDir()
				}
			}
		})
	}
}

func TestOnlyClaudeDevelopmentDefersTerminalStatusToThePanel(t *testing.T) {
	const option = "CLAUDE_CODE_DISABLE_TERMINAL_TITLE"
	t.Setenv(option, "0")
	for _, door := range []string{"claude", "codex", "agy"} {
		r := testRequest(t, door)
		for _, role := range []string{"dev", "plan", "review"} {
			r.Role = role
			for _, resume := range []string{"", "session-id"} {
				r.Session = resume
				var schema []byte
				if role == "review" {
					schema = []byte(`{"type":"object"}`)
				}
				cmd, err := r.Start(schema)
				if err != nil {
					t.Fatal(door, role, err)
				}
				var values []string
				for _, v := range cmd.Env {
					if value, ok := strings.CutPrefix(v, option+"="); ok {
						values = append(values, value)
					}
				}
				var want []string
				if door == "claude" && role == "dev" {
					want = []string{"1"}
				}
				if !slices.Equal(values, want) {
					t.Errorf("%s/%s session %q: got %q, want %q", door, role, r.Session, values, want)
				}
			}
		}
	}
}

func TestDedicatedCodexTrust(t *testing.T) {
	r := testRequest(t, "codex")
	if err := r.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := r.CheckHooks(); err == nil {
		t.Fatal("missing consent")
	}
	raw, err := os.ReadFile(r.TrustFile())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("StopFailure")) || bytes.Count(raw, []byte("hook codex")) != 4 {
		t.Fatal(string(raw))
	}
	r.Tree = t.TempDir()
	if !bytes.Equal(raw, r.CodexHooks()) {
		t.Fatal("command depends on task")
	}
	if err = os.WriteFile(r.TrustFile(), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = r.InstallHooks(); err == nil {
		t.Fatal("overwrote edited hooks")
	}
	if b, _ := os.ReadFile(r.TrustFile()); string(b) != "changed" {
		t.Fatal("changed hooks")
	}
}

func TestNativeUserItem(t *testing.T) {
	var turn string
	raw := []byte(`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"X","item":{"type":"UserMessage","content":[{"type":"text","text":"note"}]}}}`)
	got, err := Decode("codex", raw, &turn)
	if err != nil || got.Prompt != "note" || turn != "X" || got.Type != "start" {
		t.Fatal(got, turn, err)
	}
}

func TestResumeProtectsNewSiblingsWithoutOverwritingAnEditedPolicy(t *testing.T) {
	for _, door := range []string{"claude", "agy", "codex"} {
		t.Run(door, func(t *testing.T) {
			r := testRequest(t, door)
			r.Tree = filepath.Join(r.Home, "work/T/tree")
			if err := os.MkdirAll(r.Tree, 0700); err != nil {
				t.Fatal(err)
			}
			init, err := r.Start(nil)
			if err != nil {
				t.Fatal(err)
			}
			if err = r.Prepare(init); err != nil {
				t.Fatal(err)
			}
			extra := filepath.Join(r.Home, "work/other")
			if err = os.MkdirAll(extra, 0700); err != nil {
				t.Fatal(err)
			}
			r.Session = "same"
			fresh, err := r.Start(nil)
			if err != nil {
				t.Fatal(err)
			}
			if err = r.Prepare(fresh); err != nil {
				t.Fatal(err)
			}
			if len(fresh.Files) != 1 {
				t.Fatal("missing policy")
			}
			for path, b := range fresh.Files {
				if init.Files[path] != nil || !bytes.Contains(b, []byte(extra)) {
					t.Fatal("stale access rules")
				}
				if err = os.WriteFile(path, []byte("edit"), 0600); err != nil {
					t.Fatal(err)
				}
				if r.Prepare(fresh) == nil {
					t.Fatal("accepted changed policy")
				}
				raw, e := os.ReadFile(path)
				if e != nil || string(raw) != "edit" {
					t.Fatal("policy edited", e)
				}
			}
			if err = r.Prepare(init); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOnlyAbsentFirstInteractiveTranscriptUsesSameID(t *testing.T) {
	r := testRequest(t, "claude")
	r.Session = "e67fad78-b1ca-4e42-a418-72b957c580f7"
	for _, x := range []struct {
		unwritten    bool
		schema, flag string
	}{{true, "", "--session-id"}, {false, "", "--resume"}, {true, "{}", "--resume"}} {
		r.Unwritten = x.unwritten
		c, e := r.Start([]byte(x.schema))
		i := slices.Index(c.Args, x.flag)
		if e != nil || i < 0 || i+1 >= len(c.Args) || c.Args[i+1] != r.Session || slices.Contains(c.Args, "--resume") && slices.Contains(c.Args, "--session-id") {
			t.Fatalf("%s %v", x.flag, e)
		}
	}
}

func TestPlanningPolicies(t *testing.T) {
	for _, door := range []string{"claude", "codex"} {
		for _, auto := range []bool{true, false} {
			r := testRequest(t, door)
			r.Role, r.Client.QuietPlan = "plan", auto
			cmd, e := r.Start(nil)
			if e != nil {
				t.Fatal(e)
			}
			var settings string
			for _, v := range cmd.Files {
				settings += string(v)
			}
			if !strings.Contains(settings, ".fw/draft") {
				t.Fatalf("draft missing %s", door)
			}
			if door == "claude" {
				if auto != slices.Contains(cmd.Args, "dontAsk") || auto == slices.Contains(cmd.Args, "user,project,local") {
					t.Fatal("settings", cmd.Args)
				}
				if auto && (!slices.Contains(cmd.Args, "--tools") || !strings.Contains(settings, "Bash")) {
					t.Fatal("unattended tools")
				}
			} else if !strings.Contains(settings, "approval_policy =") || strings.Contains(settings, "on-request") == auto {
				t.Fatal("codex planner permissions")
			}
		}
	}
}

func TestReportSearchWithoutShellEgress(t *testing.T) {
	for _, role := range []string{"investigator", "report-review"} {
		r := testRequest(t, "codex")
		r.Role = role
		cfg := r.codexConfig(false)
		if !strings.Contains(cfg, `web_search = "live"`) || !strings.Contains(cfg, "[permissions.flywheel.network]\nenabled = false") || strings.Contains(cfg, `"." = "write"`) {
			t.Fatal("search must not grant terminal access")
		}
		r = testRequest(t, "claude")
		r.Role = role
		cmd, e := r.Start([]byte(`{"type":"object"}`))
		if e != nil || !slices.Contains(cmd.Args, "Read,Glob,Grep,WebSearch") {
			t.Fatal("unexpected tools", e)
		}
		var p struct {
			Permissions struct{ Allow, Deny []string }
		}
		for path, v := range cmd.Files {
			if strings.HasPrefix(filepath.Base(path), "settings-") {
				if e = json.Unmarshal(v, &p); e != nil {
					t.Fatal(e)
				}
			}
		}
		if !slices.Contains(p.Permissions.Allow, "WebSearch") || !slices.Contains(p.Permissions.Deny, "Bash") || !slices.Contains(p.Permissions.Deny, "WebFetch") || !slices.Contains(p.Permissions.Deny, "Edit") {
			t.Fatal(p)
		}
	}
}

func TestNativeHooksUseOnlyBuildTimeRaceOptions(t *testing.T) {
	t.Setenv("GORACE", "log_path=must-not-forward")
	env := testRequest(t, "claude").base().Env
	var got []string
	for _, v := range env {
		if strings.HasPrefix(v, "GORACE=") {
			got = append(got, v)
		}
	}
	want := []string{}
	if strings.TrimSpace(task.HookEnv) != "" {
		want = append(want, "GORACE=atexit_sleep_ms=0")
	}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
}
