package seat

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/ckanner/flywheel/internal/notice"
	"github.com/ckanner/flywheel/internal/task"
)

// Only the user's private configuration can select executables. Project
// files and model output may not inject client command lines.
type Config struct {
	Notify   *notice.Config
	Decision *bool `toml:"decision"`
	Limits   task.Limits
	Clients  map[string]struct{ Program string }
	Models   map[string]string
}

func LoadConfig(home string) (Config, error) {
	var c Config
	b, e := task.ReadFile(filepath.Join(home, "config.toml"), 1<<20)
	if os.IsNotExist(e) {
		return c, nil
	}
	if e != nil {
		return c, e
	}
	if e = toml.NewDecoder(bytes.NewReader(b)).DisallowUnknownFields().Decode(&c); e != nil {
		return c, e
	}
	if c.Notify != nil {
		if e = c.Notify.Check(); e != nil {
			return c, e
		}
	}
	if e = c.Limits.Check(); e != nil {
		return c, e
	}
	for key, x := range c.Clients {
		if _, e = For(key); e != nil {
			return c, e
		}
		if x.Program != "" && (!filepath.IsAbs(x.Program) || strings.ContainsAny(x.Program, "\000\r\n")) {
			return c, errors.New("客户端程序需要写绝对路径")
		}
	}
	for k, m := range c.Models {
		if k == "" || m == "" || strings.HasPrefix(m, "-") || strings.ContainsAny(m, "\000 \r\n\t") {
			return c, fmt.Errorf("模型 %q 无效", k)
		}
	}
	return c, nil
}
func (c Config) Select(door, model, effort string) task.Client {
	program := c.Clients[door].Program
	if program == "" {
		program = door
	}
	if v := c.Models[model]; v != "" {
		model = v
	}
	return task.Client{Door: door, Native: true, Command: []string{program}, Model: model, Effort: effort}
}
func higher(base, next task.Client) task.Client {
	if base.Door == next.Door && next.Model != "" && (base.Model != next.Model || base.Effort != next.Effort) {
		base.NextModel, base.NextEffort = next.Model, next.Effort
	}
	return base
}
func (c Config) Pair(level, developer string) (task.Client, task.Client, error) {
	if developer == "" {
		developer = "claude"
		if level == "难" {
			developer = "codex"
		}
	}
	switch developer {
	case "agy":
		if level != "日常" {
			return task.Client{}, task.Client{}, errors.New("Gemini 开发只接日常档")
		}
		dev := higher(c.Select("agy", "gemini-4-neon-high", "high"), c.Select("agy", "gemini-4-neon-xhigh", "xhigh"))
		return dev, c.Select("codex", "gpt-6.2-sol", "high"), nil
	case "claude":
		model := "claude-opus-5-5"
		if level == "日常" {
			model = "claude-sonnet-5-5"
		}
		if level == "难" {
			model = "claude-fable-5-2"
		}
		next, effort := "claude-fable-5-2", "high"
		if level == "日常" {
			next = "claude-opus-5-5"
		}
		if level == "难" {
			effort = "xhigh"
		}
		dev := higher(c.Select("claude", model, "high"), c.Select("claude", next, effort))
		return dev, c.Select("codex", "gpt-6.2-sol", "high"), nil
	case "codex":
		model, effort := "gpt-6.2-sol", "high"
		if level == "日常" {
			effort = "medium"
		}
		if level == "难" {
			model = "gpt-6.3-astra"
		}
		next, stronger := "gpt-6.3-astra", "high"
		if level == "日常" {
			next = model
		}
		if level == "难" {
			stronger = "xhigh"
		}
		dev := higher(c.Select("codex", model, effort), c.Select("codex", next, stronger))
		return dev, c.Select("claude", "claude-opus-5-5", "high"), nil
	}
	return task.Client{}, task.Client{}, fmt.Errorf("尚不支持的开发客户端 %q", developer)
}
