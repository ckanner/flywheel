package seat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/ckanner/flywheel/internal/task"
	"github.com/pelletier/go-toml/v2"
)

// Only create a missing file. A personal hooks file or edited profile is not ours.
// Link a complete temporary inode so concurrent launches never see a partial file.
func provision(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	check := func() error {
		st, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("%s 不是普通文件", path)
		}
		old, e := task.ReadFile(path, 2<<20)
		if e != nil {
			return e
		}
		if !bytes.Equal(old, b) {
			return fmt.Errorf("%s 已更改，未覆盖", path)
		}
		return nil
	}
	if err := check(); !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".fw-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Link(f.Name(), path); os.IsExist(err) {
		return check()
	}
	return err
}

func (r Request) Prepare(c Command) error {
	for path, data := range c.Files {
		if err := provision(path, data); err != nil {
			return err
		}
	}
	return nil
}

func (r Request) TrustFile() string   { return filepath.Join(CodexHome(r.Home), "hooks.json") }
func (r Request) InstallHooks() error { return provision(r.TrustFile(), r.CodexHooks()) }

// Never enable a project hook implicitly. The official client owns the approval
// and rechecks each hash when the hook is actually executed.
func (r Request) CheckHooks() error {
	if err := r.InstallHooks(); err != nil {
		return err
	}
	return r.VerifyHooks()
}

// VerifyHooks inspects an existing registration without creating it. Only
// the official client can verify the trusted hashes when it runs a hook.
func (r Request) VerifyHooks() error {
	file := r.TrustFile()
	if data, err := task.ReadFile(file, 1<<20); err != nil || !bytes.Equal(data, r.CodexHooks()) {
		return errors.New("未找到匹配当前程序的 Codex 钩子，请用 fw connect codex 核对")
	}
	cfg, e := task.ReadFile(filepath.Join(filepath.Dir(file), "config.toml"), 4<<20)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	var settings struct {
		Hooks struct {
			State map[string]struct {
				Hash string `toml:"trusted_hash"`
			}
		}
	}
	if err := toml.Unmarshal(cfg, &settings); err != nil {
		return fmt.Errorf("Codex 专用配置无效 %w", err)
	}
	approved := regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	for _, ev := range []string{"session_start", "user_prompt_submit", "stop", "interrupt"} {
		key := file + ":" + ev + ":0:0"
		if !approved.MatchString(settings.Hooks.State[key].Hash) {
			return fmt.Errorf("尚未确认 %s，先运行 fw connect codex 核对飞轮钩子", ev)
		}
	}
	return nil
}

func (r Request) Capture(raw []byte, kind string) {
	if !r.Client.CaptureHooks {
		return
	}
	// Only explicitly enabled in a lab. Raw inputs can contain private prompts.
	task.Put(task.PrivateDir("hooks")+"/"+task.Token()+"-"+kind+".json", raw, 0600)
}
func HookKind(raw []byte) (string, string) {
	var in struct {
		Event string `json:"hook_event_name"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", err.Error()
	}
	switch in.Event {
	case "SessionStart":
		return "session", ""
	case "UserPromptSubmit":
		return "start", ""
	case "Stop", "StopFailure", "Interrupt":
		return "stop", ""
	}
	return "", fmt.Sprintf("未知钩子 %q", in.Event)
}

// The client owns this file once created, including all trust decisions.
func (r Request) Bootstrap() error {
	file := filepath.Join(CodexHome(r.Home), "config.toml")
	if info, e := os.Lstat(file); e == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s 必须是普通文件", file)
		}
		return nil
	} else if !os.IsNotExist(e) {
		return e
	}
	return provision(file, []byte(fmt.Sprintf("[features]\nhooks = true\nplugins = false\n[projects.%q]\ntrust_level = \"trusted\"\n", r.Tree)))
}
