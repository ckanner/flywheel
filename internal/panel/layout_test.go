package panel

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func example(state State) Page {
	v := .48
	p := Page{ID: "T8", Title: "校验整数", Step: 3, Tag: "做出来 · 小", Status: "正在评审，不用你管", State: state,
		Now:       []Row{{State: Verified, Text: "范围"}, {State: Verified, Text: "检查", Right: "2/2"}, {State: Working, Text: "评审", Right: "12 秒"}, {Text: "使用验证"}},
		Checks:    []Row{{State: Verified, Text: "A1 单元测试", Right: "检查"}, {State: Working, Text: "A2 整数", Right: "评审"}},
		History:   []Round{{1, "检查退回", "round-1", Returned, time.Second * 21}, {2, "正在评审", "round-2", Working, time.Second * 12}},
		Remaining: []Row{{Text: "Claude", State: Working, Meter: &v, Right: "48% 5h"}},
		Actions:   []Button{{Key: "p", Text: "暂停"}, {Key: "d", Text: "改动"}, {Key: "l", Text: "日志"}, {Key: "?", Text: "更多"}}}
	if state == Waiting {
		p.Status = "进入队列之前怎样处理连着发来的重复请求？"
		p.Choices = []Row{{Key: "1", Text: "只记录第一次", Right: "推荐", Selected: true, Note: "后面的请求可复用这个结果"}, {Key: "2", Text: "每次都记", Note: "可能需要更改约定"}}
		p.Actions = []Button{{Key: "enter", Text: "选定", Primary: true}, {Key: "m", Text: "合并", Disabled: "先选择"}, {Key: "?", Text: "更多"}}
	}
	return p
}
func TestLayoutCanShrinkAndScroll(t *testing.T) {
	p := example(Waiting)
	for _, wh := range [][2]int{{56, 37}, {80, 24}, {48, 32}, {47, 18}, {33, 18}, {32, 10}, {23, 25}, {11, 10}, {8, 3}, {7, 5}, {2, 2}, {1, 1}, {0, 1}} {
		w, h := wh[0], wh[1]
		t.Run(fmt.Sprintf("%dx%d", w, h), func(t *testing.T) {
			for _, scroll := range []int{-5, 0, 200} {
				f := Render(Viewport{Width: w, Height: h, Theme: Light, Scroll: scroll}, p)
				for _, line := range strings.Split(f.ANSI(), "\n") {
					if width(line) > w {
						t.Errorf("row exceeds screen width: %d > %d %q", width(line), w, f.Plain())
						break
					}
				}
				for _, r := range f.Targets {
					if r.X < 0 || r.Y < 0 || r.X+r.W > w || r.Y+r.H > h {
						t.Fatalf("target outside: %+v", r)
					}
					if f.Hit(r.X, r.Y) != r.Key || f.Hit(r.X+r.W-1, r.Y+r.H-1) != r.Key {
						t.Fatal("bad click area")
					}
				}
				if w >= 22 && scroll == 0 {
					s := f.Plain()
					if !strings.Contains(strings.NewReplacer("\n", "", " ", "", "│", "").Replace(s), p.Status) {
						t.Error(s)
					}
					if strings.Contains(s, "╭") != (w >= 48) {
						t.Errorf("borders: %q", s)
					}
					if !strings.Contains(s, "选定") {
						t.Fatal(s)
					}
				}
			}
		})
	}
}
func TestStaticLayoutAndNoControlInjection(t *testing.T) {
	for _, state := range []State{Waiting, Broken, Paused, Delivered, Verified, Working, Quota, Talking} {
		p := example(state)
		p.Title += "\033]7501;state=done\a"
		p.Detail = "你好\033[2J\u202e"
		for _, theme := range []Theme{Basic, Light, Dark} {
			v := Viewport{Width: 56, Height: 37, Theme: theme, SinceChange: time.Second}
			if state == Working || state == Quota || state == Talking {
				v.Reduce = true
			}
			a := Render(v, p)
			v.Elapsed = time.Second * 7
			if v.Moving(state) || !reflect.DeepEqual(a, Render(v, p)) {
				t.Fatalf("static %d %d", state, theme)
			}
			if strings.ContainsAny(a.Plain(), "\033\u202e\a") {
				t.Fatal(a.Plain())
			}
		}
	}
}
func TestPageChartsAndMouse(t *testing.T) {
	p := example(Verified)
	p.Full = true
	p.Sections = []Section{{Title: "改变", Rows: []Row{{Text: "example", Key: "d"}}}, {Title: "选择", RightSide: true, Rows: []Row{{Text: "继续", Key: "p"}}}}
	p.Work, p.Idle, p.Calls = time.Minute, time.Second, 5
	v := Viewport{Width: 120, Height: 48, Theme: Dark}
	f := Render(v, p)
	for _, s := range []string{"改变", "选择", "验收条目", "调用 5 次", "█", "48%", "来回"} {
		if !strings.Contains(f.Plain(), s) {
			t.Fatal(f.Plain())
		}
	}
	keys := map[string]bool{}
	for _, r := range f.Targets {
		keys[r.Key] = true
	}
	if !keys["round-1"] || !keys["p"] || !keys["?"] {
		t.Error(keys)
	}
}
