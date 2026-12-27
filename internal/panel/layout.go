package panel

import (
	"fmt"
	"strings"
	"time"
)

func (b brush) hero(f *Frame, x, y, w int, p Page) int {
	framed := b.Width >= 48
	pad, edge := 0, 0
	if framed {
		pad, edge = 2, 1
	}
	inner := w - 2*pad
	status := wrap(p.Status, inner-2)
	head := len(status)
	var detail []string
	if p.Detail != "" {
		detail = wrap(p.Detail, inner)
	}
	header := head + len(detail)
	choices := len(p.Choices) > 0
	rows := p.Now
	if choices {
		rows = p.Choices
	}
	content := 0
	for _, r := range rows {
		content += b.row(nil, 0, 0, inner, r, choices)
	}
	if !choices && len(rows) > 1 && framed {
		content++
	}
	h := header + content + edge*2
	if f == nil {
		return h
	}
	if framed {
		b.border(f, x, y, w, h, p.State)
		switch p.State {
		case Waiting:
			b.cap(f, x, y, w, "要你定", p.Badge, true)
		case Talking:
			for i := 0; i < 3; i++ {
				col := b.line
				phase := b.Elapsed - time.Duration(i)*230*time.Millisecond
				if b.anim {
					part := ((phase % (1260 * time.Millisecond)) + 1260*time.Millisecond) % (1260 * time.Millisecond)
					if part < 420*time.Millisecond {
						col = mix(b.blue, b.line, float64(part)/float64(420*time.Millisecond))
					}
				} else if i == 0 {
					col = b.blue
				}
				f.put(x+w-7+2*i, y, "●", Paint{FG: col})
			}
		default:
			b.cap(f, x, y, w, "", p.Badge, false)
		}
	}
	x += pad
	y += edge
	mark, col := b.symbol(p.State)
	f.put(x, y, mark, Paint{FG: col, Bold: true})
	for _, s := range status {
		f.put(x+2, y, s, Paint{FG: b.text, Bold: true})
		y++
	}
	for _, s := range detail {
		f.put(x, y, s, Paint{FG: b.dim})
		y++
	}
	for _, r := range rows {
		y += b.row(f, x, y, inner, r, choices)
	}
	if !choices && len(rows) > 1 && framed {
		b.progress(f, x, y, inner, rows)
	}
	return h
}

func (b brush) box(f *Frame, x, y, w int, s Section, full bool) int {
	if len(s.Rows) == 0 {
		return 0
	}
	framed := b.Width >= 48
	edge, pad := 0, 0
	if framed {
		edge, pad = 2, 2
	} else if s.Title != "" {
		edge = 1
	}
	height := edge
	for _, r := range s.Rows {
		height += b.row(nil, 0, 0, w-pad*2, r, full || r.Note != "")
	}
	if f == nil {
		return height
	}
	if framed {
		b.border(f, x, y, w, height, Next)
		b.cap(f, x, y, w, s.Title, s.Right, false)
		y++
	} else if s.Title != "" {
		f.put(x, y, crop(s.Title, w-width(s.Right)-1), Paint{FG: b.text, Bold: true})
		f.right(x+w, y, s.Right, Paint{FG: b.dim})
		y++
	}
	for _, r := range s.Rows {
		y += b.row(f, x+pad, y, w-pad*2, r, full || r.Note != "")
	}
	return height
}

func checkLabel(rows []Row) string {
	n := 0
	for _, r := range rows {
		if r.State == Verified || r.State == Delivered {
			n++
		}
	}
	return fmt.Sprintf("%d/%d", n, len(rows))
}
func (b brush) rounds(f *Frame, x, y, w int, items []Round, chart bool) int {
	if len(items) == 0 {
		return 0
	}
	if chart {
		if f != nil {
			b.border(f, x, y, w, 7, Next)
			b.cap(f, x, y, w, "来回", "", false)
			b.chart(f, x+2, y+1, w-4, items)
		}
		return 7
	}
	group := Section{Title: "来回"}
	longest := 1.
	for _, r := range items {
		longest = max(longest, r.Duration.Seconds())
	}
	for _, r := range items {
		value := r.Duration.Seconds() / longest
		group.Rows = append(group.Rows, Row{State: r.State, Text: fmt.Sprintf("%d %s", r.ID, r.Result), Right: Duration(r.Duration), Key: r.Key, Meter: &value, Selected: r.Key != "" && r.Key == b.focus})
	}
	return b.box(f, x, y, w, group, false)
}

func (b brush) usage(f *Frame, x, y, w int, p Page) int {
	if p.Calls == 0 && p.Work == 0 && p.Idle == 0 {
		return 0
	}
	if f == nil {
		return 4
	}
	b.border(f, x, y, w, 4, Next)
	b.cap(f, x, y, w, "用量", fmt.Sprintf("调用 %d 次", p.Calls), false)
	f.put(x+2, y+1, crop("干活 "+Duration(p.Work), w/2-2), Paint{FG: b.text})
	f.right(x+w-2, y+1, crop("等你 "+Duration(p.Idle), w/2-2), Paint{FG: b.text})
	n := w - 4
	working := int(float64(n) * float64(p.Work) / float64(max(1, p.Work+p.Idle)))
	f.put(x+2, y+2, strings.Repeat("━", working), Paint{FG: b.blue})
	f.put(x+2+working, y+2, strings.Repeat("━", n-working), Paint{FG: b.amber})
	return 4
}

// The reductions are ordered. Once the optional rows have been removed,
// leave the buttons pinned and scroll just the content area.
type layout struct {
	step, remaining, rounds, oneLine, inline bool
}

func (b brush) body(f *Frame, top, margin, w int, p Page, c layout) int {
	y, x := top, margin
	if b.Width >= 32 && b.Width < 48 {
		if f != nil {
			for i := 0; i < b.Width; i++ {
				g, c := b.edge(p.State, i, b.Width, "─")
				f.put(i, y, g, Paint{FG: c})
			}
		}
		y++
	}
	y += b.hero(f, x, y, w, p)
	double := p.Full && w >= 92
	half := w
	if double {
		half = (w - 2) / 2
	}
	left, right := y, y
	rx, rw := x, w
	if double {
		rx = x + half + 2
		rw = w - half - 2
	}
	for _, s := range p.Sections {
		if s.RightSide && double {
			right += b.box(f, rx, right, rw, s, true)
		} else {
			left += b.box(f, x, left, half, s, true)
		}
	}
	if len(p.Checks) > 0 {
		label := checkLabel(p.Checks)
		if c.oneLine && !p.Full {
			if f != nil {
				f.put(x, left, "验收 "+label, Paint{FG: b.dim, Bold: true})
			}
			left++
		} else {
			left += b.box(f, x, left, half, Section{Title: "验收条目", Right: label, Rows: p.Checks}, p.Full)
		}
	}
	if c.rounds {
		left += b.rounds(f, x, left, half, p.History, double)
	}
	if !double {
		right = left
	}
	if c.remaining {
		right += b.box(f, rx, right, rw, Section{Title: "还剩", Rows: p.Remaining}, false)
		if b.Width >= 48 {
			right += b.usage(f, rx, right, rw, p)
		}
	}
	return max(left, right) - top
}

func (b brush) bar(f *Frame, p Page, x, w int, steps bool) int {
	if f != nil {
		left := w
		if width(single(p.ID+" "+p.Title))+width(single(p.Tag))+2 <= w {
			f.right(x+w, 0, p.Tag, Paint{FG: b.dim})
			left -= width(single(p.Tag)) + 1
		}
		f.put(x, 0, crop(strings.TrimSpace(p.ID+" "+p.Title), left), Paint{FG: b.text, Bold: true})
		if steps {
			b.steps(f, x, 1, w, p)
		}
	}
	if steps {
		return 2
	}
	return 1
}

func Render(v Viewport, p Page) Frame {
	w, h := min(600, max(0, v.Width)), min(260, max(0, v.Height))
	if w < 1 || h < 1 {
		return Frame{}
	}
	v.Width, v.Height, v.Elapsed = w, h, max(0, v.Elapsed)
	if p.State != Working && p.State != Talking && p.State != Quota {
		v.Elapsed = 0
	}
	b := newBrush(v)
	b.focus = p.Focus
	f := blank(w, h)
	if w < 7 || h < 3 {
		for i, t := range wrap(p.Status, w) {
			if i >= h {
				break
			}
			f.put(0, i, t, Paint{FG: b.text, Bold: true})
		}
		return f
	}
	margin := 1
	inner := w - margin*2
	l := layout{step: w >= 48 && p.Step >= 1, remaining: w >= 48, rounds: w >= 48, inline: w < 48}
	buttons := p.Actions
	hint := p.Hint
	if hint == "" {
		hint = p.OffsetLabel
	}
	extra := 0
	if hint != "" {
		extra = 1
	}
	var bh, top, height int
	measure := func() int {
		bh = b.buttons(nil, margin, 0, inner, buttons, l.inline)
		top = b.bar(nil, p, margin, inner, l.step)
		height = b.body(nil, 0, margin, inner, p, l)
		return bh + extra + top + height
	}
	if measure() > h && !p.Full {
		l.remaining = false
		if measure() > h {
			l.rounds = false
		}
		if measure() > h {
			l.oneLine = true
		}
		if measure() > h {
			l.step = false
		}
	}
	if measure() > h && !l.inline && (!p.Full || bh > h/4) {
		l.inline = true
		measure()
	}
	if bh+extra+top+2 >= h {
		if len(buttons) > 1 {
			main := buttons[0]
			for _, a := range buttons {
				if a.Primary {
					main = a
					break
				}
			}
			buttons = []Button{main}
			if main.Key != "?" {
				buttons = append(buttons, Button{Key: "?", Text: "更多"})
			}
		}
		l.step = false
		measure()
	}
	if top+extra+bh >= h-1 {
		if h > 4 {
			extra = 0
		} else {
			bh, extra = 0, 0
		}
	}
	top = b.bar(&f, p, margin, inner, l.step)
	bottom := max(top+1, h-bh-extra)
	f.MaxScroll = max(0, height-(bottom-top))
	f.Scroll = min(f.MaxScroll, max(0, v.Scroll))
	content := Frame{Cells: f.Cells[top:bottom]}
	b.body(&content, -f.Scroll, margin, inner, p, l)
	for _, r := range content.Targets {
		lo, hi := max(0, r.Y), min(bottom-top, r.Y+r.H)
		f.hit(r.X, lo+top, r.W, hi-lo, r.Key)
	}
	if f.MaxScroll > 0 {
		if f.Scroll > 0 {
			f.put(w-1, top, "↑", Paint{FG: b.dim})
		}
		if f.Scroll < f.MaxScroll {
			f.put(w-1, bottom-1, "↓", Paint{FG: b.dim})
		}
	}
	if extra > 0 {
		f.put(margin, h-bh-1, crop(hint, inner), Paint{FG: b.amber, Bold: true})
	}
	if bh > 0 {
		b.buttons(&f, margin, h-bh, inner, buttons, l.inline)
	}
	return f
}
