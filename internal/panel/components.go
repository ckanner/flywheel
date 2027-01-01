package panel

import (
	"fmt"
	"math"
	"strings"
)

func (b brush) steps(f *Frame, x, y, w int, page Page) {
	if w < 44 || page.Step < 1 {
		return
	}
	words := []string{"聊", "批准", "做和查", "交", "记"}
	gap := min(7, max(3, (w-31)/4))
	for i, label := range words {
		state := Next
		if i+1 < page.Step {
			state = Verified
		} else if i+1 == page.Step {
			state = page.State
		}
		mark, c := b.symbol(state)
		x = f.put(x, y, mark, Paint{FG: c, Bold: i+1 == page.Step})
		ink := b.text
		if state == Next {
			ink = b.dim
		}
		x = f.put(x+1, y, label, Paint{FG: ink, Bold: i+1 == page.Step})
		if i == len(words)-1 {
			break
		}
		ch, color := "─", b.line
		if i+1 < page.Step {
			ch, color = "━", b.blue
		}
		x = f.put(x+1, y, strings.Repeat(ch, gap-2), Paint{FG: color}) + 1
	}
}

func (b brush) progress(f *Frame, x, y, w int, rows []Row) {
	if len(rows) == 0 || w < 7 {
		return
	}
	idx := 0
	for _, r := range rows {
		if r.State != Next {
			idx++
		}
	}
	caption := fmt.Sprintf("%d/%d", idx, len(rows))
	f.right(x+w, y, caption, Paint{FG: b.dim})
	n := len(rows)
	avail := w - width(caption) - 1
	if avail < 2*n-1 {
		b.meter(f, x, y, avail, float64(idx)/float64(n), b.blue, "")
		return
	}
	for i, r := range rows {
		color := b.line
		switch r.State {
		case Verified, Delivered:
			color = b.blue
		case Working:
			color = b.blue
			if b.anim {
				color = mix(b.pulseA, b.pulseB, oscillate(b.Elapsed, 1.6))
			}
		case Next:
		default:
			_, color = b.symbol(r.State)
		}
		start, end := (avail+1)*i/n, (avail+1)*(i+1)/n-1
		f.put(x+start, y, strings.Repeat("━", max(0, end-start)), Paint{FG: color})
	}
}
func (b brush) meter(f *Frame, x, y, w int, fraction float64, color, bg string) {
	if w < 1 {
		return
	}
	n := int(math.Round(2 * float64(w) * min(1, max(0, fraction))))
	f.put(x, y, strings.Repeat("━", w), Paint{FG: b.line, BG: bg})
	f.put(x, y, strings.Repeat("━", n/2), Paint{FG: color, BG: bg})
	if n%2 == 1 {
		f.put(x+n/2, y, "╸", Paint{FG: color, BG: bg})
	}
}
func (b brush) chart(f *Frame, x, y, w int, history []Round) {
	n := min(len(history), w/11)
	if n == 0 {
		return
	}
	rounds := history[len(history)-n:]
	longest := 1.
	for _, r := range rounds {
		longest = max(longest, r.Duration.Seconds())
	}
	for i, r := range rounds {
		height := max(1, int(math.Round(24*r.Duration.Seconds()/longest)))
		cx := x + (2*i+1)*w/(2*n)
		ink := b.blue
		if r.State == Verified || r.State == Delivered {
			ink = b.green
		}
		for j := 0; j < 3; j++ {
			size := min(8, max(0, height-j*8))
			if size > 0 {
				f.put(cx-2, y+2-j, strings.Repeat(string([]rune("▁▂▃▄▅▆▇█")[size-1]), 4), Paint{FG: ink})
			}
		}
		duration := fmt.Sprintf("%.0f 分", r.Duration.Minutes())
		if r.Duration.Seconds() < 60 {
			duration = Duration(r.Duration)
		}
		f.put(cx-width(duration)/2, y+3, duration, Paint{FG: b.dim})
		note := crop(fmt.Sprintf("%d %s", r.ID, r.Result), w/n-1)
		f.put(cx-width(note)/2, y+4, note, Paint{FG: b.text})
		f.hit(cx-w/n/2, y, w/n, 5, r.Key)
	}
}
func (b brush) cap(f *Frame, x, y, w int, title, right string, tag bool) {
	if w < 7 {
		return
	}
	text := Paint{FG: b.text, Bold: true}
	if tag {
		text.FG, text.BG = "#16191d", b.tag
		if b.Theme == Basic {
			text.FG = "0"
		}
	}
	end := x + 2
	if title != "" {
		end = f.put(end, y, " "+crop(title, w-6)+" ", text)
	}
	if right != "" && width(right)+2 <= x+w-end-2 {
		f.right(x+w-2, y, " "+right+" ", Paint{FG: b.dim})
	}
}
func (b brush) row(f *Frame, x, y, w int, r Row, wrapText bool) int {
	indent := 0
	mark, color := b.symbol(r.State)
	if r.State == Next && r.Strong {
		mark = ""
	}
	if r.Key != "" && len(r.Key) == 1 && r.Key[0] >= '0' && r.Key[0] <= '9' {
		mark = r.Key
		color = b.blue
	}
	if mark != "" {
		indent = 2
	}
	fg, dim, bg := b.text, b.dim, ""
	if r.State == Next && !r.Strong {
		fg = b.dim
	}
	if r.Selected {
		bg = b.selected
		fg, dim = b.text, b.text
	}
	right := single(r.Right)
	if width(right) > w-indent-5 {
		right = ""
	}
	avail := w - indent
	if right != "" {
		avail -= width(right) + 1
	}
	meter := 0
	if r.Meter != nil && avail > 14 {
		meter = max(0, min(avail-10, max(7, w/3)))
		avail -= meter + 1
	}
	lines := []string{crop(r.Text, avail)}
	if wrapText {
		lines = wrap(r.Text, avail)
	}
	if r.Note != "" {
		lines = append(lines, wrap(r.Note, w-indent)...)
	}
	h := len(lines)
	if f == nil {
		return h
	}
	if r.Selected {
		for j := 0; j < h; j++ {
			f.put(x, y+j, strings.Repeat(" ", w), Paint{FG: fg, BG: bg})
		}
	}
	f.put(x, y, mark, Paint{FG: color, BG: bg, Bold: r.Strong || r.Selected})
	for j, t := range lines {
		c := fg
		if j > 0 && r.Note != "" {
			c = dim
		}
		f.put(x+indent, y+j, crop(t, w-indent), Paint{FG: c, BG: bg, Bold: r.Strong && j == 0})
	}
	if r.State == Working || r.State == Returned || r.State == Waiting {
		dim = color
	}
	if r.Selected {
		dim = b.text
	}
	f.right(x+w, y, right, Paint{FG: dim, BG: bg})
	if meter > 0 {
		b.meter(f, x+indent+avail+1, y, meter, *r.Meter, color, bg)
	}
	f.hit(x, y, w, h, r.Key)
	return h
}

func buttonText(a Button) (string, string) {
	k := a.Key
	if k == "enter" {
		k = "回车"
	} else if k == "esc" {
		k = "返回"
	}
	return k, single(a.Text)
}
func (b brush) buttons(f *Frame, x, y, w int, list []Button, compact bool) int {
	if len(list) == 0 || w < 3 {
		return 0
	}
	base, dy := x, 3
	if compact {
		dy = 1
	}
	start := y
	primary := false
	for _, a := range list {
		k, s := buttonText(a)
		off, main, down := a.Disabled != "", a.Primary && !primary, b.Pressed == a.Key
		main = main && !off
		primary = primary || main
		extra := 4
		if compact {
			extra = 0
			if off {
				extra = 2
			}
		}
		s = crop(s, w-width(k)-1-extra)
		length := min(w, width(k)+1+width(s)+extra)
		if x+length > base+w {
			x = base
			y += dy
		}
		if f != nil {
			text, key, bg := b.text, b.text, ""
			if off {
				text, key = b.dim, b.dim
			}
			if main {
				text, key, bg = b.ink, b.ink, b.blue
				if down {
					bg = b.down
				}
			} else if down && !off {
				key = b.blue
				bg = b.selected
			}
			xx, yy := x, y
			if compact {
				if off {
					xx = f.put(x, y, "(", Paint{FG: b.dim})
					f.put(x+length-1, y, ")", Paint{FG: b.dim})
				}
			} else {
				xx, yy = x+2, y+1
				if main {
					f.put(x, y, strings.Repeat("▄", length), Paint{FG: bg})
					f.put(x, y+2, strings.Repeat("▀", length), Paint{FG: bg})
					f.put(x, yy, strings.Repeat(" ", length), Paint{BG: bg})
				} else {
					st := Next
					if off {
						st = Paused
					}
					border := b
					if down && !off {
						border.line = b.blue
						f.put(x+1, yy, strings.Repeat(" ", length-2), Paint{BG: bg})
					}
					border.border(f, x, y, length, 3, st)
				}
			}
			xx = f.put(xx, yy, k+" ", Paint{FG: key, BG: bg, Bold: true})
			f.put(xx, yy, s, Paint{FG: text, BG: bg})
			f.hit(x, y, length, dy, a.Key)
		}
		x += length + 1
		if compact {
			x++
		}
	}
	return y - start + dy
}
