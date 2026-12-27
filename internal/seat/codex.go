package seat

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"
)

type codex struct{}

func (r Request) codexConfig(interactive bool) string {
	var b strings.Builder
	if r.Client.Model != "" {
		fmt.Fprintf(&b, "model = %q\n", r.Client.Model)
	}
	if r.Client.Effort != "" {
		fmt.Fprintf(&b, "model_reasoning_effort = %q\n", r.Client.Effort)
	}
	if r.Role == "plan" && !r.Client.QuietPlan {
		b.WriteString("approval_policy = \"on-request\"\n")
	} else {
		b.WriteString("approval_policy = \"never\"\n")
	}
	// Allow the client's search tool while the local shell remains offline.
	if r.Role == "investigator" || r.Role == "report-review" {
		b.WriteString("web_search = \"live\"\n")
	}
	fmt.Fprintf(&b, `default_permissions = "flywheel"
[features]
hooks = %t
plugins = false
apps = false
browser_use = false
computer_use = false
memories = false
network_proxy = true
[projects.%q]
trust_level = "trusted"
[permissions.flywheel.filesystem]
":root" = "read"
`, interactive, r.Tree)
	if interactive && r.Role != "plan" {
		b.WriteString("\":tmpdir\" = \"write\"\n\":slash_tmp\" = \"write\"\n")
	}
	if r.Main != "" && r.Main != r.Tree {
		fmt.Fprintf(&b, "%q = \"read\"\n", filepath.Join(r.Main, ".git"))
	}
	for _, p := range r.hidden() {
		fmt.Fprintf(&b, "%q = \"none\"\n", p)
	}
	b.WriteString("[permissions.flywheel.filesystem.\":workspace_roots\"]\n")
	if interactive && r.Role != "plan" {
		b.WriteString("\".\" = \"write\"\n")
		for _, p := range r.locked() {
			if name, e := filepath.Rel(r.Tree, p); e == nil && filepath.IsLocal(name) {
				fmt.Fprintf(&b, "%q = \"read\"\n", name)
			}
		}
	} else {
		b.WriteString("\".\" = \"read\"\n")
		if interactive {
			b.WriteString("\".fw/draft\" = \"write\"\n")
		}
	}
	if r.Role == "investigator" || r.Role == "report-review" {
		b.WriteString(`[permissions.flywheel.network]
enabled = false
allow_local_binding = false
`)
		return b.String()
	}
	b.WriteString(`[permissions.flywheel.network]
enabled = true
allow_local_binding = true
[permissions.flywheel.network.domains]
"*" = "allow"
`)
	return b.String()
}

func (r Request) Codex(interactive bool) Command {
	c := r.base()
	home := CodexHome(r.Home)
	c.Env = append(c.Env, "CODEX_HOME="+home)
	cfg := r.codexConfig(interactive)
	profile := fmt.Sprintf("fw-%x", sha256.Sum256([]byte(cfg)))[:27]
	c.Files[filepath.Join(home, profile+".config.toml")] = []byte(cfg)
	c.Args = append(c.Args, "--no-daemon", "-p", profile)
	return c
}
func (codex) Interactive(r Request) (Command, error) {
	c := r.Codex(true)
	if r.Session != "" {
		c.Args = append(c.Args, "resume", r.Session)
	}
	if r.Prompt != "" {
		c.Args = append(c.Args, r.Prompt)
	}
	return c, nil
}
func (codex) OneShot(r Request, schema []byte) (Command, error) {
	c := r.Codex(false)
	file := filepath.Join(r.Dir, "schema.json")
	c.Files[file] = schema
	c.Args = append(c.Args, "exec", "--json", "--skip-git-repo-check", "--output-schema", file, "-o", filepath.Join(r.Dir, "reply.json"))
	if r.Session != "" {
		c.Args = append(c.Args, "resume", r.Session)
	}
	c.Args = append(c.Args, r.Prompt)
	return c, nil
}

func (r Request) Queue() Command {
	c := r.Codex(true)
	// Codex rejects --no-daemon on queue. Only the interactive owner and
	// one-shot jobs receive it. Queue uses the same isolated CODEX_HOME.
	c.Args = append(c.Args[:1], c.Args[2:]...)
	c.Args = append(c.Args, "queue", "--thread", r.Session, "--message", r.Prompt)
	return c
}
