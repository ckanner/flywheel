package panel

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

type palette struct {
	text, dim, line, blue, green, success, amber, tag, red, selected, base, ink, down, pulseA, pulseB string
}

var light = palette{"#1f2328", "#6e7781", "#d0d7de", "#2563eb", "#116329", "#16a34a", "#9d5c00", "#d97706", "#cf222e", "#eff6ff", "#dbe7fb", "#ffffff", "#2453ba", "#306bec", "#9db9f6"}
var dark = palette{"#e6edf3", "#8b949e", "#30363d", "#58a6ff", "#3fb950", "#3fb950", "#d29922", "#d29922", "#f85149", "#132339", "#1b2b45", "#16191d", "#7cb8fc", "#549ff3", "#2f547f"}
var basic = palette{"", "8", "8", "4", "2", "2", "3", "3", "1", "0", "4", "15", "4", "4", "4"}

type brush struct {
	Viewport
	palette
	anim  bool
	focus string
}

func newBrush(v Viewport) brush {
	p := basic
	switch v.Theme {
	case Dark:
		p = dark
	case Light:
		p = light
	}
	if v.Reduce || v.Theme == Basic {
		v.Elapsed = 0
		v.Pressed = ""
	}
	return brush{Viewport: v, palette: p, anim: !v.Reduce && v.Theme != Basic}
}
func (v Viewport) Moving(state State) bool {
	if v.Reduce || v.Theme == Basic {
		return false
	}
	return state == Talking || state == Working || state == Quota || state == Verified && v.SinceChange >= 0 && v.SinceChange < 600*time.Millisecond
}
func (b brush) symbol(s State) (string, string) {
	switch s {
	case Working, Talking:
		return string([]rune("◐◓◑◒")[int(b.Elapsed/(250*time.Millisecond))%4]), b.blue
	case Waiting:
		return "■", b.amber
	case Quota:
		return "◷", b.blue
	case Broken:
		return "✕", b.red
	case Verified, Delivered:
		return "✓", b.green
	case Returned:
		return "↩", b.amber
	case Paused:
		return "‖", b.dim
	}
	return "·", b.dim
}
func mix(a, b string, t float64) string {
	if t <= 0 || a == b {
		return a
	}
	if t >= 1 {
		return b
	}
	x, _ := strconv.ParseInt(a[1:], 16, 32)
	y, _ := strconv.ParseInt(b[1:], 16, 32)
	var c int64
	for _, n := range []int{16, 8, 0} {
		u, v := float64(x>>n&255), float64(y>>n&255)
		c |= int64(math.Round(u+(v-u)*t)) << n
	}
	return fmt.Sprintf("#%06x", c)
}
func (b brush) glow(pos, total int, glyph string) (string, string) {
	// Quantize the motion to the same 33 angular positions on every resize.
	frame := int64(math.Round(b.Elapsed.Seconds()*15)) % 33
	q := float64(pos)/float64(total) - float64(frame)/33
	q -= math.Floor(q)
	levels := [...]float64{0, .42, .62, .80, .92, .985, 1}
	ramp := [...]string{b.base, b.base, "#38bdf8", "#2563eb", "#60a5fa", "#e0f2fe", b.base}
	for i := 1; i < len(levels); i++ {
		if q <= levels[i] {
			c := mix(ramp[i-1], ramp[i], (q-levels[i-1])/(levels[i]-levels[i-1]))
			return lineWeight(glyph, q > .5), c
		}
	}
	return glyph, b.base
}
func lineWeight(s string, thick bool) string {
	if thick {
		switch s {
		case "─":
			return "━"
		case "│":
			return "┃"
		}
	}
	return s
}
func oscillate(t time.Duration, secs float64) float64 {
	return .5 - .5*math.Cos(2*math.Pi*t.Seconds()/secs)
}
func (b brush) edge(s State, pos, total int, mark string) (string, string) {
	switch s {
	case Working:
		if b.anim {
			return b.glow(pos, total, mark)
		}
		return mark, b.blue
	case Waiting, Returned:
		return mark, b.tag
	case Quota:
		if b.anim {
			return mark, mix(b.line, b.blue, oscillate(b.Elapsed, 4))
		}
	case Broken:
		return mark, b.red
	case Paused:
		if mark == "─" {
			mark = "╌"
		} else if mark == "│" {
			mark = "╎"
		}
		return mark, b.dim
	case Verified:
		return lineWeight(mark, b.Moving(s)), b.success
	}
	return mark, b.line
}
func (b brush) border(f *Frame, x, y, w, h int, state State) {
	if w < 2 || h < 2 {
		return
	}
	total, pos := 2*(w-2)+4*(h-2)+8, 0
	draw := func(i, j int, mark string) {
		glyph, color := b.edge(state, pos, total, mark)
		f.put(x+i, y+j, glyph, Paint{FG: color})
		pos++
		if mark != "─" {
			pos++
		}
	}
	draw(0, 0, "╭")
	for i := 1; i < w-1; i++ {
		draw(i, 0, "─")
	}
	draw(w-1, 0, "╮")
	for i := 1; i < h-1; i++ {
		draw(w-1, i, "│")
	}
	draw(w-1, h-1, "╯")
	for i := w - 2; i > 0; i-- {
		draw(i, h-1, "─")
	}
	draw(0, h-1, "╰")
	for i := h - 2; i > 0; i-- {
		draw(0, i, "│")
	}
}
