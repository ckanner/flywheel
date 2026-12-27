package task

import "fmt"

// Failure describes one failed client invocation. Detail is displayed
// locally. All decisions use Kind, never a substring of Detail.
type Failure struct {
	Door, Kind, Code string
	Detail           string `json:",omitempty"`
	Reset            int64  `json:",omitempty"` // provider's Unix seconds, only for a quota check
}

const (
	Stalled     = "stalled"
	Budget      = "budget"
	Auth        = "auth"
	Quota       = "quota"
	Limited     = "rate"
	Server      = "server"
	Network     = "network"
	Timeout     = "timeout"
	Invalid     = "request"
	ContextFull = "context"
	Filter      = "policy"
	Unknown     = "unknown"
)

func (e Failure) Error() string {
	reason := map[string]string{
		Stalled: "会话没有新输出", Budget: "已到资源上限",
		Auth: "登录失效", Quota: "额度用完", Limited: "请求太频繁", Server: "服务端出错",
		Network: "网络中断", Timeout: "等待超时", Invalid: "请求无效", ContextFull: "上下文已满", Filter: "被服务方拦下",
	}[e.Kind]
	if reason == "" {
		reason = "不知道为什么停了"
	}
	if e.Code != "" {
		reason += " (" + e.Code + ")"
	}
	if e.Detail != "" {
		reason += " · " + e.Detail
	}
	return fmt.Sprintf("%s %s", e.Door, reason)
}

// Window is present only if the client actually supplied a percentage.
type Window struct {
	Minutes int `json:",omitempty"`
	Percent float64
	Reset   int64 `json:",omitempty"`
}
type Capacity struct {
	Short, Week *Window `json:",omitempty"`
}

func (c Capacity) Exhausted() (bool, int64) {
	full := false
	var when int64
	for _, w := range []*Window{c.Short, c.Week} {
		if w != nil && w.Percent >= 100 {
			full = true
			when = max(when, w.Reset)
		}
	}
	return full, when
}
func (c Capacity) Known() bool { return c.Short != nil || c.Week != nil }

type Tokens struct {
	Input, Output, CacheRead, CacheWrite *int64   `json:",omitempty"`
	Context                              *float64 `json:",omitempty"`
}

// Sample has no prompt, reply, environment or account fields.
type Sample struct {
	Door     string
	Capacity Capacity
	Tokens   *Tokens  `json:",omitempty"`
	Fault    *Failure `json:",omitempty"`
}

func (c Capacity) String() string {
	text := func(w *Window) string {
		if w == nil {
			return "未知"
		}
		return fmt.Sprintf("已用 %.1f%%", w.Percent)
	}
	name := func(w *Window, usual int, label string) string {
		if w != nil && w.Minutes > 0 && w.Minutes != usual {
			return fmt.Sprintf("%d 分钟", w.Minutes)
		}
		return label
	}
	return name(c.Short, 300, "5 小时") + text(c.Short) + " · " + name(c.Week, 10080, "每周") + text(c.Week)
}

// Blocked is durable. On another boot the judge waits a full delay again.
type Blocked struct {
	Required Capacity `json:",omitzero"`
	Failure
	Stage   string
	Count   int
	Start   Runtime
	Checked bool `json:",omitempty"`
}

func (b Blocked) Delay() int64 {
	switch b.Kind {
	case Filter, ContextFull:
		if b.Count == 1 {
			return 5000
		}
	case Limited, Server, Network, Timeout:
		if b.Count >= 1 && b.Count <= 4 {
			return [...]int64{5000, 15000, 45000, 120000}[b.Count-1]
		}
	}
	return 0
}
func (t Tokens) String() string {
	n := func(v *int64) string {
		if v == nil {
			return "未知"
		}
		return fmt.Sprint(*v)
	}
	text := "输入 " + n(t.Input) + " · 输出 " + n(t.Output) + " · 缓存读 " + n(t.CacheRead) + " · 缓存写 " + n(t.CacheWrite)
	if t.Context != nil {
		text += fmt.Sprintf(" · 上下文 %.1f%%", *t.Context)
	}
	return text
}
