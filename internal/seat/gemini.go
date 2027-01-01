package seat

import (
	"path/filepath"
	"strings"

	"github.com/ckanner/flywheel/internal/task"
)

type gemini struct{}

// Antigravity reads project hooks in its own flat group format.
func AgyHooks(binary string) []byte {
	events := map[string]any{}
	for _, ev := range []string{"SessionStart", "PreInvocation", "Stop"} {
		events[ev] = []any{map[string]any{"type": "command", "command": task.ShellArg(binary) + " hook agy", "timeout": 604800}}
	}
	return task.JSON(map[string]any{"flywheel": events})
}

func (r Request) agy(interactive bool) Command {
	c := r.base()
	var deny []string
	for _, p := range r.hidden() {
		deny = append(deny, "read_file("+p+")")
	}
	for _, p := range r.locked() {
		deny = append(deny, "write_file("+p+")")
	}
	if !interactive {
		deny = append(deny, "write_file(*)")
	}
	file := r.settings(c, task.JSON(map[string]any{
		"enableTerminalSandbox": true, "toolPermission": "proceed-in-sandbox",
		"permissions": map[string]any{"allow": []string{"read_url(*)"}, "deny": deny},
	}))
	c.Args = append(c.Args, "--no-server", "--sandbox", "--settings", file)
	if r.Client.Model != "" {
		c.Args = append(c.Args, "--model", r.Client.Model)
	}
	if r.Client.Effort != "" && !strings.HasSuffix(r.Client.Model, "-"+r.Client.Effort) {
		c.Args = append(c.Args, "--effort", r.Client.Effort)
	}
	if r.Session != "" {
		c.Args = append(c.Args, "--conversation", r.Session)
	}
	return c
}
func (gemini) Interactive(r Request) (Command, error) {
	c := r.agy(true)
	c.Args = append(c.Args, "--mode", "accept-edits")
	if r.Prompt != "" {
		c.Args = append(c.Args, "-i", r.Prompt)
	}
	return c, nil
}
func (gemini) OneShot(r Request, schema []byte) (Command, error) {
	c := r.agy(false)
	file := filepath.Join(r.Dir, "schema.json")
	c.Files[file] = schema
	c.Args = append(c.Args, "--disable-slash-commands", "--output-format", "json", "--json-schema", file, "-p", r.Prompt)
	return c, nil
}
