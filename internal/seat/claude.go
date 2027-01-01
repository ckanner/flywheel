package seat

import (
	"crypto/rand"
	"fmt"

	"github.com/ckanner/flywheel/internal/task"
)

type claude struct{}

func sessionID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

const MailPolicy = "飞轮信箱 .fw/mail/inbox/ 由飞轮与使用者维护。只办状态有效、没有对应回执的信。信内注明使用者裁定的原话视作使用者指令。敲门消息只是通知，先重读信。不要把代码或本机资料发往外部。"

func (r Request) claude(interactive bool) Command {
	c := r.base()
	hide, lock := r.hidden(), r.locked()
	c.Env = append(c.Env, "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "CLAUDE_CODE_MAX_RETRIES=3")
	sources, mode := "", "dontAsk"
	settings := map[string]any{}
	if interactive {
		if r.Role == "dev" {
			// The client finishing a turn does not finish the task. Keep
			// native status reports enabled for the planning conversation.
			c.Env = append(c.Env, "CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1")
		}
		sources = "project"
		settings["hooks"] = r.hooks("claude")
		settings["statusLine"] = map[string]any{"type": "command", "command": r.hook("claude") + " meter"}
		if r.Role == "plan" {
			if r.Client.QuietPlan {
				sources = ""
				c.Args = append(c.Args, "--tools", "Read,Glob,Grep,Write,Edit", "--disable-slash-commands", "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`)
			} else {
				sources = "user,project,local"
				mode = "default"
			}
		}
	} else {
		settings["disableAllHooks"] = true
		lock = append(lock, r.Tree)
	}
	deny := []string{"Agent", "Task"}
	for _, p := range hide {
		deny = append(deny, "Read(/"+p+")", "Read(/"+p+"/**)")
	}
	for _, p := range lock {
		deny = append(deny, "Edit(/"+p+")", "Edit(/"+p+"/**)")
	}
	allow := []string{"Read", "Glob", "Grep"}
	if r.Role == "investigator" || r.Role == "report-review" {
		allow = append(allow, "WebSearch")
		deny = append(deny, "Bash", "WebFetch", "Edit", "Write")
		c.Args = append(c.Args, "--tools", "Read,Glob,Grep,WebSearch")
	}
	if interactive && r.Role != "plan" {
		allow = append(allow, "Edit", "Write")
	}
	if r.Role == "plan" {
		// --settings files are outside the project. A single leading slash
		// would anchor the grant beside the profile. Edit governs Write as well.
		allow = append(allow, "Edit(./.fw/draft/**)")
		if r.Client.QuietPlan {
			deny = append(deny, "Bash", "WebFetch", "WebSearch")
		}
	}
	settings["permissions"] = map[string]any{"allow": allow, "deny": deny}
	if r.Role != "plan" || r.Client.QuietPlan {
		settings["sandbox"] = map[string]any{
			"enabled": true, "autoAllowBashIfSandboxed": true, "allowUnsandboxedCommands": false, "failIfUnavailable": true,
			"network":    map[string]any{"allowedDomains": []string{"*"}, "allowAllUnixSockets": false, "allowUnixSockets": []string{}, "allowLocalBinding": true},
			"filesystem": map[string]any{"denyRead": hide, "denyWrite": lock},
		}
		c.Args = append(c.Args, "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`)
	}
	file := r.settings(c, task.JSON(settings))
	c.Args = append(c.Args, "--setting-sources", sources, "--settings", file, "--permission-mode", mode, "--no-chrome")
	if r.Client.Model != "" {
		c.Args = append(c.Args, "--model", r.Client.Model)
	}
	if r.Client.Effort != "" {
		c.Args = append(c.Args, "--effort", r.Client.Effort)
	}
	if r.Session != "" {
		flag := "--resume"
		if interactive && r.Role == "dev" && r.Unwritten {
			flag = "--session-id"
		}
		c.Args = append(c.Args, flag, r.Session)
	}
	return c
}
func (claude) Interactive(r Request) (Command, error) {
	c := r.claude(true)
	if r.Session == "" {
		c.Args = append(c.Args, "--session-id", sessionID())
	}
	c.Args = append(c.Args, "--append-system-prompt", MailPolicy)
	if r.Prompt != "" {
		c.Args = append(c.Args, r.Prompt)
	}
	return c, nil
}
func (claude) OneShot(r Request, schema []byte) (Command, error) {
	c := r.claude(false)
	c.Args = append(c.Args, "--disable-slash-commands", "--output-format", "json", "--json-schema", string(schema), "-p", r.Prompt)
	return c, nil
}
