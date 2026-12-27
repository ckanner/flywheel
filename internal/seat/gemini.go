package seat

import (
	"path/filepath"

	"github.com/ckanner/flywheel/internal/task"
)

type gemini struct{}

func (r Request) agy(interactive bool) Command {
	c := r.base()
	file := filepath.Join(r.Dir, "settings.json")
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
	c.Files[file] = task.JSON(map[string]any{
		"enableTerminalSandbox": true, "toolPermission": "proceed-in-sandbox",
		"permissions": map[string]any{"allow": []string{"read_url(*)"}, "deny": deny},
	})
	c.Args = append(c.Args, "--no-server", "--sandbox", "--settings", file)
	if r.Client.Model != "" {
		c.Args = append(c.Args, "--model", r.Client.Model)
	}
	if r.Client.Effort != "" {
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
