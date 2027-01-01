package terminal

import (
	"context"
	"errors"
	"image/color"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/ckanner/flywheel/internal/panel"
)

type desk struct {
	*model
	shown Screen
	calls []Intent
}

func setup(t *testing.T) *desk {
	t.Helper()
	d := &desk{shown: Screen{
		Version: "v1", Reduce: true,
		Page:   panel.Page{State: panel.Waiting, Status: "怎样办？", Actions: []panel.Button{{Key: "m", Text: "合并"}, {Key: "r", Text: "返工"}, {Key: "?", Text: "更多"}}},
		More:   []panel.Button{{Key: "p", Text: "暂停"}, {Key: "g", Text: "开合并请求", Disabled: "已开过了"}},
		Inputs: map[string]string{"r": "说哪里不对"},
	}}
	d.model = newModel(t.Context(), Source{
		Read: func(context.Context) (Screen, error) { return d.shown, nil },
		Do: func(_ context.Context, v Intent) (Result, error) {
			d.calls = append(d.calls, v)
			return Result{Note: "已收到"}, nil
		},
	}, time.Now())
	d.refresh()
	return d
}
func (d *desk) refresh() { d.accept(snapshot{Screen: d.shown, at: time.Now()}) }
func (d *desk) press(key string) tea.Cmd {
	cmd := d.key(key, key)
	d.render()
	return cmd
}
func (d *desk) finish(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	for n := 0; cmd != nil; n++ {
		if n > 5 {
			t.Fatal("unexpected refresh loop")
		}
		_, cmd = d.Update(cmd())
	}
}
func TestConfirmationAndVersionChanges(t *testing.T) {
	d := setup(t)
	for _, k := range []string{"a", "m", "u", "g", "x"} {
		d.shown.Page.Actions = []panel.Button{{Key: k, Text: "测试"}}
		d.shown.More = nil
		d.refresh()
		if d.press(k) != nil || d.queued == nil || !strings.Contains(d.frame.Plain(), "确认测试") {
			t.Fatal(d.frame.Plain())
		}
		if d.press("p") != nil || d.queued != nil {
			t.Fatal("cancel also executed p")
		}
	}
	d = setup(t)
	d.press("m")
	d.shown.Version = "v2"
	d.refresh()
	if d.queued != nil || d.press("enter") != nil {
		t.Fatal("page changed but still confirmed")
	}
	d.press("m")
	cmd := d.press("enter")
	if cmd == nil || !d.busy || d.press("p") != nil {
		t.Fatal("missing confirmation lock")
	}
	d.shown.Version = "v3"
	d.refresh()
	d.finish(t, cmd)
	if d.busy || len(d.calls) != 0 || !strings.Contains(d.notice, "未执行") {
		t.Fatal("stale action", d.calls, d.notice)
	}
	d.press("m")
	d.finish(t, d.press("enter"))
	if len(d.calls) != 1 || d.calls[0] != (Intent{"v3", "m", ""}) || d.busy || d.notice != "已收到" {
		t.Fatal(d.calls, d.notice)
	}
}
func TestMouseAndDisabledActions(t *testing.T) {
	d := setup(t)
	d.shown.Page.Sections = []panel.Section{{Rows: []panel.Row{{Key: "g", Text: "开合并请求"}}}}
	d.refresh()
	click := func(key string, b tea.MouseButton) tea.Cmd {
		t.Helper()
		for _, hit := range d.frame.Targets {
			if hit.Key == key {
				_, cmd := d.Update(tea.MouseClickMsg{X: hit.X, Y: hit.Y, Button: b})
				return cmd
			}
		}
		t.Fatalf("%s missing from %s", key, d.frame.Plain())
		return nil
	}
	if click("g", tea.MouseLeft) != nil || d.queued != nil || d.notice != "已开过了" {
		t.Fatal("disabled row activated")
	}
	if click("?", tea.MouseLeft) != nil || !d.more {
		t.Fatal("more did not open")
	}
	if click("g", tea.MouseLeft) != nil || d.queued != nil || d.more || d.notice != "已开过了" {
		t.Fatal("disabled in more")
	}
	if click("m", tea.MouseRight) != nil || d.queued != nil {
		t.Fatal("right click")
	}
	click("m", tea.MouseLeft)
	click("esc", tea.MouseLeft)
	if d.queued != nil {
		t.Fatal("cancel failed")
	}
	click("m", tea.MouseLeft)
	d.finish(t, click("enter", tea.MouseLeft))
	if len(d.calls) != 1 || d.calls[0].Key != "m" {
		t.Fatal(d.calls)
	}
}
func TestTypedAndPastedText(t *testing.T) {
	d := setup(t)
	d.Update(tea.PasteMsg{Content: "m\n"})
	if d.queued != nil || d.input != "" {
		t.Fatal("paste acted as keys")
	}
	d.press("r")
	d.press("enter")
	if d.editing != "r" || d.notice == "" {
		t.Fatal("empty accepted")
	}
	d.Update(tea.PasteMsg{Content: "第一行\n第二行甲"})
	d.press("backspace")
	d.Update(tea.PasteMsg{Content: "\x00"})
	d.edit(strings.Repeat("x", 16<<10))
	d.finish(t, d.press("enter"))
	if len(d.calls) != 1 || d.calls[0] != (Intent{"v1", "r", "第一行\n第二行"}) {
		t.Fatal(d.calls)
	}
	d.press("r")
	d.press("q")
	d.press("esc")
	if d.input != "" || d.editing != "" {
		t.Fatal("cancelled text survived")
	}
}
func TestExplicitChoiceAndReadFailures(t *testing.T) {
	d := setup(t)
	d.shown.Page.Choices = []panel.Row{{Key: "1", Text: "先做"}, {Key: "2", Text: "先放"}}
	d.shown.Page.Actions = []panel.Button{{Key: "enter", Text: "选定", Primary: true}}
	d.refresh()
	if d.press("enter") != nil || d.notice != "请先选一项" {
		t.Fatal("no selection")
	}
	d.Update(tea.WindowSizeMsg{Width: 28, Height: 11})
	d.press("2")
	d.press("up")
	if d.selected != "1" {
		t.Fatal(d.frame.Plain())
	}
	d.accept(snapshot{err: errors.New("oops")})
	if !d.disconnected || !strings.Contains(d.notice, "oops") {
		t.Fatal(d.notice)
	}
	d.finish(t, d.press("enter"))
	if d.disconnected || len(d.calls) != 0 || d.selected != "" {
		t.Fatal("stale read")
	}
	d.press("down")
	d.press("down")
	d.finish(t, d.press("enter"))
	if len(d.calls) != 1 || d.calls[0].Key != "2" {
		t.Fatal(d.calls)
	}
	d.shown.Version = ""
	d.refresh()
	if !d.disconnected {
		t.Fatal("unversioned actions must be refused")
	}
}
func TestVersionedShutdown(t *testing.T) {
	d := setup(t)
	if d.key("q", "q") != nil {
		t.Fatal("supervisor cannot quit on q")
	}
	d.src.CanQuit = true
	if d.key("q", "q") == nil {
		t.Fatal("standalone cannot quit")
	}
	if Run(t.Context(), Source{}) == nil {
		t.Fatal("empty source")
	}
	d.size.Theme = panel.Dark
	d.screen.Reduce = false
	d.screen.Page.State = panel.Working
	d.render()
	if d.motion() == nil || d.motion() != nil {
		t.Fatal("multiple animation timers")
	}
	d.screen.Page.State = panel.Waiting
	if _, cmd := d.Update(animate(time.Now())); cmd != nil || d.ticking {
		t.Fatal("waiting animation")
	}
}

func TestApprovalChoiceIsVersioned(t *testing.T) {
	d := setup(t)
	d.shown.Page.Choices = []panel.Row{{Key: "1", Text: "A0 原有检查"}, {Key: "t", Text: "开发难度"}}
	d.shown.Options = map[string][]string{"1": {"修复", "不管"}, "t": {"默认", "日常", "难"}}
	d.shown.Version = "options"
	d.refresh()
	d.press("1")
	d.press("right")
	if !strings.Contains(d.frame.Plain(), "不管") {
		t.Fatal(d.frame.Plain())
	}
	d.finish(t, d.press("enter"))
	if len(d.calls) != 1 || d.calls[0] != (Intent{"options", "1", "不管"}) {
		t.Fatalf("wrong baseline %v", d.calls)
	}
	d.press("t")
	d.press("left")
	d.shown.Version = "new"
	d.refresh()
	if d.press("enter") != nil || len(d.calls) != 1 {
		t.Fatal("reused a stale selection")
	}
}

func TestThemeChangesWhileTheSameBlockKeepsFocus(t *testing.T) {
	d := setup(t)
	d.Update(tea.BackgroundColorMsg{Color: color.White})
	d.press("m")
	if d.size.Theme != panel.Light || d.queued == nil {
		t.Fatal("expected light confirmation screen")
	}
	old := d.View().Content
	start := d.started
	d.Update(refresh(start.Add(time.Second)))
	if !d.colorAt.Equal(start) {
		t.Fatal("theme was probed on every read")
	}
	_, cmd := d.Update(refresh(start.Add(2300 * time.Millisecond)))
	if cmd == nil {
		t.Fatal("no refresh command")
	}
	// The outstanding snapshot prevents a duplicate read. The remaining
	// commands are the normal timer and the background query.
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 || batch[1]() != tea.RequestBackgroundColor() {
		t.Fatal("missing background query")
	}
	d.Update(tea.BackgroundColorMsg{Color: color.Black})
	if d.size.Theme != panel.Dark || d.View().Content == old || d.queued == nil || d.queued.Key != "m" || len(d.calls) != 0 {
		t.Fatal("theme update must repaint without approving or dropping the queued action")
	}
	d.Update(tea.BackgroundColorMsg{})
	if d.size.Theme != panel.Dark {
		t.Fatal("empty reply changed theme")
	}
}
