package agreement

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Only project configuration, never a model answer, can select a program.
// A local server gets a fresh ephemeral port, with no alternate origin.
type Application struct {
	Start, Ready string
	Mode         string `json:",omitempty"`
	Isolated     bool   `json:",omitempty"`
}

func (a Application) Interface(compare bool) string {
	if a.Mode != "" {
		return a.Mode
	}
	if compare {
		return "browser"
	}
	if a.Ready != "" {
		return "http"
	}
	return "cli"
}
func (a Application) Validate(compare bool) error {
	if strings.TrimSpace(a.Start) == "" || strings.ContainsAny(a.Start, "\r\n\x00") || len(a.Start) > 8192 {
		return errors.New("需要 project.toml 的 app.start 提供一条启动命令")
	}
	m := a.Interface(compare)
	if compare && m != "browser" && m != "desktop" {
		return errors.New("并排比较需要浏览器或桌面操作")
	}
	switch m {
	case "cli":
		if a.Ready != "" {
			return errors.New("命令行验收不使用就绪网址")
		}
	case "http", "browser":
		const prefix = "http://127.0.0.1:$PORT"
		u, e := url.Parse(strings.ReplaceAll(a.Ready, "$PORT", "12345"))
		if e != nil || !strings.HasPrefix(a.Ready, prefix) || strings.Count(a.Ready, "$PORT") != 1 || u.Scheme != "http" || u.Host != "127.0.0.1:12345" || u.User != nil || u.Fragment != "" || strings.ContainsAny(a.Ready, "\\\r\n\x00") {
			return errors.New("app.ready 必须是 http://127.0.0.1:$PORT 下的就绪地址")
		}
	case "desktop":
		if a.Ready != "" {
			return errors.New("桌面操作不能借用外部服务的就绪地址")
		}
	default:
		return fmt.Errorf("未知 app.mode %q", a.Mode)
	}
	return nil
}
func (a Criterion) Actions() []Item {
	if a.Kind != Action {
		return nil
	}
	if len(a.Steps) > 0 {
		return a.Steps
	}
	return []Item{{ID: a.ID, Text: a.Text}}
}
