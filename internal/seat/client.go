package seat

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/task"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Request contains trusted, absolute locations. None of it is taken from the letter.
type Request struct {
	Unwritten                                 bool // first Claude session ID was issued before its transcript existed
	Client                                    task.Client
	Tree, Main, Home, User, Dir, Binary, Role string
	Session, Prompt                           string
}
type Command struct {
	Args, Env []string
	Files     map[string][]byte
}
type Client interface {
	Interactive(Request) (Command, error)
	OneShot(Request, []byte) (Command, error)
}

func For(door string) (Client, error) {
	switch door {
	case "codex":
		return codex{}, nil
	case "claude":
		return claude{}, nil
	case "agy":
		return gemini{}, nil
	}
	return nil, fmt.Errorf("不支持的客户端 %q", door)
}

func (r Request) Start(schema []byte) (Command, error) {
	client, e := For(r.Client.Door)
	if e != nil {
		return Command{}, e
	}
	if len(r.Client.Command) != 1 || r.Client.Command[0] == "" {
		return Command{}, fmt.Errorf("原生客户端只接受一个可执行文件名")
	}
	for _, p := range []string{r.Tree, r.Home, r.User, r.Dir, r.Binary} {
		if !filepath.IsAbs(p) || strings.ContainsAny(p, "\000\r\n") {
			return Command{}, fmt.Errorf("需要绝对路径 %q", p)
		}
	}
	if r.Session != "" && (strings.HasPrefix(r.Session, "-") || strings.ContainsAny(r.Session, " \n\t/")) {
		return Command{}, fmt.Errorf("会话编号无效")
	}
	if len(schema) > 0 {
		if !json.Valid(schema) {
			return Command{}, fmt.Errorf("返回格式无效")
		}
		return client.OneShot(r, schema)
	}
	return client.Interactive(r)
}

func (r Request) base() Command {
	var env []string
	for _, key := range []string{"PATH", "TERM", "LANG", "USER", "SHELL", "TMPDIR"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	// Native hooks inherit this environment instead of hook.CleanEnv.
	// Only an instrumented test binary sets HookEnv. Never forward the
	// caller's GORACE options (which can include a file destination).
	if option := strings.TrimSpace(task.HookEnv); option != "" {
		env = append(env, option)
	}
	env = append(env, "HOME="+r.User)
	return Command{Args: slices.Clone(r.Client.Command), Env: env, Files: map[string][]byte{}}
}

// A resumed seat can have new protected siblings. Never overwrite the
// previous policy, and never reuse it when the access rules changed.
func (r Request) settings(c Command, b []byte) string {
	file := filepath.Join(r.Dir, fmt.Sprintf("settings-%x.json", sha256.Sum256(b)))
	c.Files[file] = b
	return file
}

func (r Request) hook(door string) string {
	return "exec " + task.ShellArg(r.Binary) + " hook " + door
}
func (r Request) hooks(door string) map[string]any {
	out := map[string]any{}
	events := []string{"SessionStart", "UserPromptSubmit", "Stop", "Interrupt"}
	if door == "claude" {
		events = append(events, "StopFailure")
	}
	for _, ev := range events {
		list := []any{map[string]any{"type": "command", "command": r.hook(door)}}
		if door == "claude" && (ev == "SessionStart" || ev == "UserPromptSubmit") {
			list = append(list, map[string]any{"type": "command", "command": r.hook(door) + " wait", "asyncRewake": true, "timeout": 604800})
		}
		out[ev] = []any{map[string]any{"hooks": list}}
	}
	return out
}

// Keep workspaces out of blanket read-deny paths. Some clients publish
// the parent denial to the model even when their sandbox allows a more
// specific workspace. Never carve out credential folders.
func (r Request) hidden() []string {
	roots := sandbox.Private(r.User, r.Home)
	work := filepath.Join(r.Home, "work")
	if !strings.HasPrefix(r.Tree, work+"/") || filepath.Clean(r.Tree) != r.Tree {
		return roots
	}
	var paths []string
	for _, root := range roots {
		if root != r.Home && root != filepath.Join(r.User, ".flywheel") || !strings.HasPrefix(r.Tree, root+"/") {
			paths = append(paths, root)
			continue
		}
		// Every sibling of the path to this task is private. Include managed
		// locations that might not have been created yet, including credentials.
		for p := root; p != r.Tree; {
			children, err := os.ReadDir(p)
			if err != nil {
				return roots
			} // fail closed
			next, _, _ := strings.Cut(strings.TrimPrefix(r.Tree, p+"/"), "/")
			if next == "" || next == ".." || next == "." {
				return roots
			}
			for _, f := range children {
				if f.Name() != next {
					paths = append(paths, filepath.Join(p, f.Name()))
				}
			}
			if p == r.Home {
				// Protect both the permanent record and future siblings of
				// an already running developer (new review and check copies).
				for _, k := range []string{"check", "review", "plan"} {
					rel, _ := filepath.Rel(work, r.Tree)
					first, _, _ := strings.Cut(rel, "/")
					path := filepath.Join(work, first, k)
					if path != r.Tree && !strings.HasPrefix(r.Tree, path+"/") {
						paths = append(paths, path)
					}
				}
				for _, k := range []string{"config.toml", "clients", "runtime", "projects", "orders", "tasks", "quota.json", "roles", "flows", "events", "drafts", "designs", "inbound", "alerts.enabled", "sre.json", "channels.json", "issue-read-token", "investigations", "samples"} {
					paths = append(paths, filepath.Join(r.Home, k))
				}
			}
			p = filepath.Join(p, next)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}
func (r Request) locked() []string {
	locked := []string{}
	for _, rel := range append(slices.Clone(sandbox.Settings), ".fw/mail/inbox", ".fw/agreement", ".fw/task.md") {
		locked = append(locked, filepath.Join(r.Tree, rel))
	}
	if r.Main != "" && r.Main != r.Tree {
		locked = append(locked, filepath.Join(r.Main, ".git"))
	}
	return locked
}
func CodexHome(home string) string { return filepath.Join(home, "clients/codex") }
func (r Request) CodexHooks() []byte {
	return task.JSON(map[string]any{"hooks": r.hooks("codex")})
}
