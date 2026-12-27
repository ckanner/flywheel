package agreement

import (
	"bytes"
	"fmt"
	"github.com/pelletier/go-toml/v2"
	"strings"
)

// ProjectFile accepts never at the root or immediately after the project facts.
// TOML keeps keys in the last opened table. Silently dropping that array would
// lose the project's read-only policy.
func ProjectFile(raw []byte) (Project, error) {
	var w struct {
		Git   struct{ From, Into string }
		Check map[string]Command
		Paths struct{ Tests, Risky, Protected, Bring []string }
		App   struct{ Start, Ready string }
		Facts map[string]any
		Never []string
	}
	var p Project
	if len(raw) > 1<<20 {
		return p, fmt.Errorf("project.toml 超过 1 MiB")
	}
	if err := toml.NewDecoder(bytes.NewReader(raw)).DisallowUnknownFields().Decode(&w); err != nil {
		return p, fmt.Errorf("project.toml 无效 %w", err)
	}
	p.Git, p.Paths, p.App, p.Check, p.Never = w.Git, w.Paths, w.App, w.Check, w.Never
	p.Facts = map[string]string{}
	for k, v := range w.Facts {
		if k == "never" {
			arr, ok := v.([]any)
			if !ok || w.Never != nil {
				return Project{}, fmt.Errorf("never 需要是唯一的命令数组")
			}
			for _, x := range arr {
				str, ok := x.(string)
				if !ok {
					return Project{}, fmt.Errorf("never 只接受文本")
				}
				p.Never = append(p.Never, str)
			}
			continue
		}
		str, ok := v.(string)
		if !ok || strings.TrimSpace(str) == "" || strings.TrimSpace(k) == "" {
			return Project{}, fmt.Errorf("facts.%s 缺少提示", k)
		}
		p.Facts[k] = str
	}
	for _, v := range p.Never {
		if strings.TrimSpace(v) == "" || strings.ContainsAny(v, "\n\r\000") {
			return Project{}, fmt.Errorf("never 每条需要一行非空文本")
		}
	}
	for _, patt := range p.Paths.Risky {
		if patt == "project.toml" {
			return p, p.Validate()
		}
	}
	p.Paths.Risky = append(p.Paths.Risky, "project.toml")
	return p, p.Validate()
}
