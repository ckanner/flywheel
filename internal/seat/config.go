package seat

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/ckanner/flywheel/internal/task"
)

// Only the user's private configuration can select executables. Project
// files and model output may not inject client command lines.
type Config struct {
	Clients map[string]struct{ Program string }
	Models  map[string]string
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
func (c Config) Pair(level, developer string) (task.Client, task.Client, error) {
	if developer == "" {
		developer = "claude"
		if level == "难" {
			developer = "codex"
		}
	}
	switch developer {
	case "claude":
		model := "claude-opus-5-5"
		if level == "日常" {
			model = "claude-sonnet-5-5"
		}
		if level == "难" {
			model = "claude-fable-5-2"
		}
		return c.Select("claude", model, "high"), c.Select("codex", "gpt-6.2-sol", "high"), nil
	case "codex":
		model, effort := "gpt-6.2-sol", "high"
		if level == "日常" {
			effort = "medium"
		}
		if level == "难" {
			model = "gpt-6.3-astra"
		}
		return c.Select("codex", model, effort), c.Select("claude", "claude-opus-5-5", "high"), nil
	}
	return task.Client{}, task.Client{}, fmt.Errorf("尚不支持的开发客户端 %q", developer)
}
