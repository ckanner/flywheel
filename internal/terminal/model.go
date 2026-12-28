// Package terminal binds the pure panel to a terminal. Readers are snapshots,
// never mutable judge state. The caller must revalidate the version on action.
package terminal

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/ckanner/flywheel/internal/panel"
)

type Screen struct {
	Options map[string][]string
	Page    panel.Page
	Version string
	More    []panel.Button
	Inputs  map[string]string
	Confirm map[string]string
	Status  string
	Reduce  bool
}
type Intent struct{ Version, Key, Text string }
type Result struct {
	Note  string
	Close bool
}
type Source struct {
	Read    func(context.Context) (Screen, error)
	Do      func(context.Context, Intent) (Result, error)
	CanQuit bool
}
type snapshot struct {
	Screen
	err error
	at  time.Time
}
type completed struct {
	Result
	err error
}
type animate time.Time
type refresh time.Time
type release struct{ action Intent }
type model struct {
	option                                     int
	src                                        Source
	ctx                                        context.Context
	screen                                     Screen
	frame                                      panel.Frame
	view                                       tea.View
	size                                       panel.Viewport
	started, change, colorAt                   time.Time
	queued                                     *Intent
	selected, editing, input, notice           string
	more, loading, busy, ticking, disconnected bool
}

func newModel(ctx context.Context, src Source, now time.Time) *model {
	m := &model{ctx: ctx, src: src, started: now, change: now, colorAt: now, disconnected: true}
	m.screen.Page = panel.Page{State: panel.Paused, Status: "正在读取任务"}
	m.size.Width, m.size.Height = 48, 16
	m.render()
	return m
}
func (m *model) read() tea.Cmd {
	if m.loading {
		return nil
	}
	m.loading = true
	return func() tea.Msg {
		s, e := m.src.Read(m.ctx)
		return snapshot{Screen: s, err: e, at: time.Now()}
	}
}
func poll() tea.Cmd {
	return tea.Tick(450*time.Millisecond, func(t time.Time) tea.Msg { return refresh(t) })
}
func (m *model) Init() tea.Cmd  { return tea.Batch(tea.RequestBackgroundColor, m.read(), poll()) }
func (m *model) View() tea.View { return m.view }
func (m *model) drawPage() panel.Page {
	p := m.screen.Page
	if m.more {
		p.Full = true
		p.Status = "可用操作"
		p.State = panel.Paused
		p.Detail, p.Badge = "按对应键操作，Esc 返回", ""
		p.Checks, p.Now, p.Remaining, p.History, p.Choices = nil, nil, nil, nil, nil
		p.Calls, p.Work, p.Idle = 0, 0, 0
		group := panel.Section{Title: "按键"}
		for _, a := range slices.Concat(p.Actions, m.screen.More) {
			if a.Key != "?" {
				group.Rows = append(group.Rows, panel.Row{Text: a.Key + "   " + a.Text, Note: a.Disabled, Key: a.Key, Strong: true})
			}
		}
		p.Actions = []panel.Button{{Key: "esc", Text: "收起"}}
		p.Sections = []panel.Section{group}
	}
	if m.notice != "" {
		p.Hint = m.notice
	}
	if m.editing != "" || m.queued != nil {
		p.Now, p.Choices = nil, nil
		p.Status = m.screen.Inputs[m.editing]
		p.Detail = m.input + "▏"
		p.State = panel.Waiting
		p.Badge = ""
		p.Actions = []panel.Button{{Key: "enter", Text: "确定", Primary: true}, {Key: "esc", Text: "取消"}}
		if m.queued != nil {
			p.Status = m.confirm(m.queued.Key)
			p.Detail = "回车确认，其他键取消"
			if m.queued.Text != "" {
				p.Detail = m.queued.Text + "\n" + p.Detail
			}
		}
	}
	if len(p.Choices) > 0 || m.selected != "" {
		p.Choices = slices.Clone(p.Choices)
		for i := range p.Choices {
			r := &p.Choices[i]
			r.Selected = r.Key == m.selected
			if items := m.screen.Options[r.Key]; r.Selected && len(items) > 0 {
				r.Right = "‹ " + items[m.option%len(items)] + " ›"
				r.Note = "← → 选择，回车确认"
			}
		}
		p.Focus = m.selected
	}
	if m.busy {
		p.Hint = "正在处理，请稍候"
	}
	return p
}
func (m *model) render() {
	p := m.drawPage()
	m.size.Reduce = m.screen.Reduce
	m.frame = panel.Render(m.size, p)
	m.size.Scroll = m.frame.Scroll
	v := tea.NewView(m.frame.ANSI())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.ReportFocus = true
	m.view = v
}
func (m *model) motion() tea.Cmd {
	if m.ticking || m.more || m.queued != nil || m.editing != "" || !m.size.Moving(m.screen.Page.State) {
		return nil
	}
	m.ticking = true
	return tea.Tick(time.Second/15, func(t time.Time) tea.Msg { return animate(t) })
}
func (m *model) clear() {
	m.option = 0
	m.editing, m.input, m.selected, m.notice, m.queued, m.more = "", "", "", "", nil, false
	m.size.Scroll = 0
}
func (m *model) accept(s snapshot) tea.Cmd {
	m.loading = false
	if s.err == nil && s.Version == "" {
		s.err = errors.New("缺少页面版本")
	}
	if s.err != nil {
		m.disconnected = true
		m.queued = nil
		m.editing, m.input = "", ""
		m.notice = "暂时读不到现状，操作已停用。" + s.err.Error()
		if m.screen.Version == "" {
			m.screen.Page.Status = "正在等任务就绪"
		}
		m.render()
		return nil
	}
	previous := m.screen
	if !m.disconnected && reflect.DeepEqual(s.Screen, previous) {
		return nil
	}
	if m.disconnected || s.Version != previous.Version {
		pending := m.queued != nil || m.editing != "" || m.selected != "" && !m.busy
		m.clear()
		if pending {
			m.notice = "这一版已经变了，请重新选择"
		}
		for _, r := range s.Page.Choices {
			if r.Selected && !pending {
				m.selected = r.Key
				break
			}
		}
	}
	if m.disconnected || s.Page.State != previous.Page.State {
		m.change = s.at
		m.size.SinceChange = 0
	}
	m.disconnected = false
	m.screen = s.Screen
	m.render()
	if s.Status != previous.Status && s.Status != "" {
		return tea.Raw(s.Status)
	}
	return nil
}
func (m *model) confirm(key string) string {
	if text := m.screen.Confirm[key]; text != "" {
		return text
	}
	for _, a := range slices.Concat(m.screen.Page.Actions, m.screen.More) {
		if a.Key == key {
			if a.Confirm != "" {
				return a.Confirm
			}
			if guarded(key) {
				return "确认" + a.Text + "？"
			}
		}
	}
	if guarded(key) {
		return "确认执行 " + key + "？"
	}
	return ""
}
func guarded(key string) bool { return slices.Contains([]string{"a", "m", "u", "g", "x"}, key) }
func (m *model) blocked(key string) bool {
	for _, a := range slices.Concat(m.screen.Page.Actions, m.screen.More) {
		if a.Key == key && a.Disabled != "" {
			m.notice = a.Disabled
			return true
		}
	}
	return false
}
func (m *model) send(v Intent) tea.Cmd {
	m.queued = nil
	m.busy = true
	m.size.Pressed = v.Key
	if m.size.Reduce || m.size.Theme == panel.Basic {
		return func() tea.Msg { return release{v} }
	}
	return tea.Tick(150*time.Millisecond, func(time.Time) tea.Msg { return release{v} })
}
func (m *model) request(key, text string) tea.Cmd {
	if m.blocked(key) {
		return nil
	}
	v := Intent{m.screen.Version, key, text}
	if text == "" && m.screen.Inputs[key] != "" {
		m.editing, m.input = key, ""
		m.size.Scroll = 0
		return nil
	}
	m.editing, m.input = "", ""
	if m.confirm(key) != "" {
		m.queued = &v
		m.size.Scroll = 0
		return nil
	}
	return m.send(v)
}
func (m *model) edit(s string) {
	if len(s)+len(m.input) > 16<<10 || strings.ContainsRune(s, 0) {
		m.notice = "内容过长或包含无效字符"
		return
	}
	m.input += s
}
func (m *model) scrollTo(key string) {
	if key == "" {
		return
	}
	p := m.drawPage()
	v := m.size
	// Locate an off-screen selection without depending on a terminal query.
	v.Scroll = 0
	v.Height = 260
	f := panel.Render(v, p)
	for _, r := range f.Targets {
		if r.Key == key {
			if r.Y < m.size.Scroll+2 {
				m.size.Scroll = max(0, r.Y-3)
			}
			if r.Y+r.H >= m.size.Scroll+m.size.Height-4 {
				m.size.Scroll = max(0, r.Y+r.H-m.size.Height+5)
			}
			return
		}
	}
}
func (m *model) key(k, text string) tea.Cmd {
	if m.busy {
		return nil
	}
	if m.disconnected {
		if k == "q" && m.src.CanQuit {
			return tea.Quit
		}
		return m.read()
	}
	if m.queued != nil {
		v := *m.queued
		m.queued = nil
		if k == "enter" {
			return m.send(v)
		}
		m.notice = "已取消"
		return nil
	}
	if k == "esc" || k == "ctrl+c" {
		m.clear()
		return nil
	}
	if m.editing != "" {
		switch k {
		case "enter":
			if strings.TrimSpace(m.input) == "" {
				m.notice = "请先写下内容"
				return nil
			}
			return m.request(m.editing, m.input)
		case "backspace":
			_, size := utf8.DecodeLastRuneInString(m.input)
			m.input = m.input[:len(m.input)-size]
		case "ctrl+u":
			m.input = ""
		case "pgdown":
			m.size.Scroll += max(1, m.size.Height-5)
		case "pgup":
			m.size.Scroll -= max(1, m.size.Height-5)
		default:
			m.edit(text)
		}
		return nil
	}
	switch k {
	case "q":
		if m.src.CanQuit {
			return tea.Quit
		}
	case "?":
		m.more = !m.more
		m.notice = ""
		m.size.Scroll = 0
		return nil
	case "pgup", "pgdown", "home", "end", "wheelup", "wheeldown":
		m.size.Scroll += map[string]int{"pgup": -max(1, m.size.Height-5), "pgdown": max(1, m.size.Height-5), "home": -m.frame.MaxScroll, "end": m.frame.MaxScroll, "wheelup": -3, "wheeldown": 3}[k]
		return nil
	case "up", "down", "left", "right":
		delta := 1
		if k == "left" || k == "up" {
			delta = -1
		}
		if m.more {
			m.size.Scroll += delta
			return nil
		}
		if items := m.screen.Options[m.selected]; len(items) > 0 && (k == "left" || k == "right") {
			m.option = (m.option + delta + len(items)) % len(items)
			return nil
		}
		m.option = 0
		var keys []string
		for _, r := range m.screen.Page.Choices {
			if r.Key != "" {
				keys = append(keys, r.Key)
			}
		}
		if len(keys) == 0 {
			for _, r := range m.screen.Page.History {
				if r.Key != "" {
					keys = append(keys, r.Key)
				}
			}
		}
		if len(keys) == 0 {
			m.size.Scroll += delta
			return nil
		}
		pos := slices.Index(keys, m.selected)
		if pos < 0 && delta < 0 {
			pos = 0
		}
		m.selected = keys[(pos+delta+len(keys))%len(keys)]
		m.scrollTo(m.selected)
		return nil
	}
	m.more = false
	m.notice = ""
	p := m.screen.Page
	if k == "enter" {
		if m.blocked("enter") {
			return nil
		}
		if m.selected != "" {
			if items := m.screen.Options[m.selected]; len(items) > 0 {
				return m.request(m.selected, items[m.option%len(items)])
			}
			return m.request(m.selected, "")
		}
		if len(p.Choices) > 0 {
			m.notice = "请先选一项"
			return nil
		}
	}
	for _, r := range p.Choices {
		if k == r.Key && k != "" {
			m.option = 0
			m.selected = k
			m.scrollTo(k)
			return nil
		}
	}
	for _, r := range p.History {
		if k == r.Key && k != "" {
			m.selected = k
			m.scrollTo(k)
			return nil
		}
	}
	for _, s := range p.Sections {
		for _, r := range s.Rows {
			if k == r.Key && k != "" {
				return m.request(k, "")
			}
		}
	}
	for _, a := range slices.Concat(p.Actions, m.screen.More) {
		if a.Key != k && !(k == "enter" && a.Primary) {
			continue
		}
		return m.request(a.Key, "")
	}
	return nil
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	render := true
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		m.size.Width, m.size.Height = v.Width, v.Height
	case tea.BackgroundColorMsg:
		if v.Color == nil {
			return m, nil
		}
		theme := panel.Light
		if v.IsDark() {
			theme = panel.Dark
		}
		render = m.size.Theme != theme
		m.size.Theme = theme
	case tea.FocusMsg:
		cmd = tea.Batch(tea.RequestBackgroundColor, m.read())
		render = false
	case refresh:
		// Rex can change the background of a focused block without a
		// focus event. Reuse the existing timer even with motion disabled.
		var color tea.Cmd
		if time.Time(v).Sub(m.colorAt) >= 2*time.Second {
			color = tea.RequestBackgroundColor
			m.colorAt = time.Time(v)
		}
		cmd = tea.Batch(poll(), m.read(), color)
		render = false
	case snapshot:
		return m, tea.Batch(m.accept(v), m.motion())
	case animate:
		m.ticking = false
		m.size.Elapsed = time.Time(v).Sub(m.started)
		m.size.SinceChange = time.Time(v).Sub(m.change)
		if m.more || m.queued != nil || m.editing != "" {
			render = false
		}
	case tea.KeyPressMsg:
		cmd = m.key(v.String(), v.Text)
	case tea.PasteMsg:
		if m.editing != "" && !m.busy {
			m.edit(v.Content)
		}
	case tea.MouseClickMsg:
		if v.Button != tea.MouseLeft {
			return m, nil
		}
		k := m.frame.Hit(v.X, v.Y)
		if k != "" {
			cmd = m.key(k, "")
		}
	case tea.MouseWheelMsg:
		switch v.Button {
		case tea.MouseWheelUp:
			cmd = m.key("wheelup", "")
		case tea.MouseWheelDown:
			cmd = m.key("wheeldown", "")
		}
	case release:
		m.size.Pressed = ""
		if v.action.Version != m.screen.Version || m.disconnected || m.blocked(v.action.Key) {
			m.busy = false
			m.notice = "这一版已经变了，未执行"
			break
		}
		cmd = func() tea.Msg {
			result, e := m.src.Do(m.ctx, v.action)
			return completed{result, e}
		}
	case completed:
		m.busy = false
		if v.err == nil && v.Close {
			return m, tea.Quit
		}
		m.clear()
		m.notice = v.Note
		if v.err != nil {
			m.notice = v.err.Error()
		}
		cmd = m.read()
	default:
		return m, nil
	}
	if render {
		m.render()
	}
	return m, tea.Batch(cmd, m.motion())
}
func Run(ctx context.Context, src Source) error {
	if src.Do == nil || src.Read == nil {
		return fmt.Errorf("缺少面板读写入口")
	}
	p := tea.NewProgram(newModel(ctx, src, time.Now()), tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithFPS(60))
	_, err := p.Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return err
}
