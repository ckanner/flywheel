package kind

import (
	"context"
	"errors"
	"github.com/ckanner/flywheel/internal/panel"
	"github.com/ckanner/flywheel/internal/terminal"
	"strconv"
	"sync"
	"time"
)

// Selection contains no incoming text or executable instructions.
type Selection struct {
	Result   string  `json:"result"`
	Model    *Answer `json:"model,omitempty"`
	Pick     string  `json:"pick,omitempty"`
	Manual   bool    `json:"manual"`
	Override bool    `json:"override"`
	Millis   int64   `json:"ms"`
}
type Race struct {
	mu     sync.Mutex
	menu   Menu
	pick   Selection
	finish context.CancelFunc
}

func New(menu Menu, done context.CancelFunc) *Race {
	return &Race{menu: menu, pick: Selection{Result: "pending"}, finish: done}
}
func (r *Race) Get() Selection { r.mu.Lock(); defer r.mu.Unlock(); return r.pick }
func (r *Race) Reply(ctx context.Context, raw []byte, e error, elapsed time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x := &r.pick
	if x.Result != "pending" || x.Pick != "" {
		return
	}
	x.Millis = elapsed.Milliseconds()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(e, context.DeadlineExceeded) || elapsed >= 30*time.Second:
		x.Result = "timeout"
	case e != nil:
		x.Result = "unavailable"
	default:
		a, err := r.menu.Decode(raw)
		if err != nil {
			x.Result = "invalid"
			return
		}
		x.Model = &a
		if a.Number == 0 {
			x.Result = "none"
			return
		}
		if !a.Sure {
			x.Result = "unsure"
			return
		}
		o, _ := r.menu.Option(a.Number)
		x.Pick, x.Result = o.ID, "selected"
		r.finish()
	}
}

func (r *Race) Select(n int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.menu.Option(n)
	if !ok || r.pick.Pick != "" {
		return false
	}
	x := &r.pick
	if x.Result == "pending" {
		x.Result = "preempted"
	}
	x.Override = x.Model != nil && x.Model.Number != n
	x.Manual = true
	x.Pick = o.ID
	r.finish()
	return true
}

func (r *Race) Source(id, request string) terminal.Source {
	return terminal.Source{CanQuit: true, Read: func(context.Context) (terminal.Screen, error) {
		x := r.Get()
		p := panel.Page{ID: id, Title: "开一件事", Status: "在判断是哪一种，约 10 秒", Tag: "选择", State: panel.Working, Detail: "按数字直接定，按 q 取消", Now: []panel.Row{{Text: request}}}
		if x.Result != "pending" {
			p.State = panel.Waiting
			p.Status = map[string]string{"none": "都不像", "unsure": "拿不准", "invalid": "答复格式不对", "timeout": "等了 30 秒", "unavailable": "暂时无法判断", "manual": "请直接选择"}[x.Result] + " · 请按数字"
			if x.Model != nil {
				p.Detail = x.Model.Why
			}
		}
		var rows []panel.Row
		for _, v := range r.menu {
			key := strconv.Itoa(v.Number)
			row := panel.Row{Key: key, Text: key + "  " + v.Name, Note: v.When}
			if x.Model != nil && v.Number == x.Model.Number {
				row.Right = "倾向"
				rows = append([]panel.Row{row}, rows...)
			} else {
				rows = append(rows, row)
			}
			p.Actions = append(p.Actions, panel.Button{Key: key, Text: v.Name})
		}
		p.Sections = []panel.Section{{Title: "选一项", Rows: rows}}
		return terminal.Screen{Page: p, Version: id}, nil
	}, Do: func(_ context.Context, i terminal.Intent) (terminal.Result, error) {
		n, _ := strconv.Atoi(i.Key)
		if i.Version != id || !r.Select(n) {
			return terminal.Result{}, errors.New("选择已失效")
		}
		return terminal.Result{Close: true}, nil
	}}
}
func (r *Race) Manual() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pick.Result == "pending" {
		r.pick.Result = "manual"
	}
}
