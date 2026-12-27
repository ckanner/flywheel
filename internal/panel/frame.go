// Package panel draws a terminal page using only the supplied view, size and
// clock. No decisions about a task are made here.
package panel

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"charm.land/lipgloss/v2"
)

type State uint8

const (
	Next State = iota
	Talking
	Working
	Waiting
	Quota
	Broken
	Verified
	Delivered
	Returned
	Paused
)

type Theme uint8

const (
	Basic Theme = iota
	Light
	Dark
)

type Viewport struct {
	Width, Height        int
	Theme                Theme
	Reduce               bool
	Elapsed, SinceChange time.Duration
	Scroll               int
	Pressed              string
}

type Row struct {
	State                  State
	Text, Right, Note, Key string
	Selected, Strong       bool
	Meter                  *float64
}
type Button struct {
	Key, Text, Disabled, Confirm string
	Primary                      bool
}
type Section struct {
	Title, Right string
	Rows         []Row
	RightSide    bool
}
type Round struct {
	ID          int
	Result, Key string
	State       State
	Duration    time.Duration
}
type Page struct {
	ID, Title, Tag, Status, Detail, Badge string
	State                                 State
	Step                                  int
	Now, Choices, Checks, Remaining       []Row
	History                               []Round
	Sections                              []Section
	Actions                               []Button
	Work, Idle                            time.Duration
	Calls                                 int
	OffsetLabel, Hint                     string
	Focus                                 string
	Full                                  bool
}

type Paint struct {
	FG, BG string
	Bold   bool
}
type Cell struct {
	Text string
	Paint
	Continuation bool
}
type Target struct {
	X, Y, W, H int
	Key        string
}
type Frame struct {
	Cells             [][]Cell
	Targets           []Target
	Scroll, MaxScroll int
}

func (f Frame) Hit(x, y int) string {
	for _, b := range f.Targets {
		if x >= b.X && y >= b.Y && x < b.X+b.W && y < b.Y+b.H {
			return b.Key
		}
	}
	return ""
}

// Treat all titles, repository paths and model replies as plain text.
// In particular never let a file name become an OSC/CSI control sequence.
func Safe(text string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\t':
			return ' '
		case '\n':
			return r
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) {
			return '�'
		}
		return r
	}, text)
}
func single(text string) string { return strings.ReplaceAll(Safe(text), "\n", " ") }
func width(s string) int        { return lipgloss.Width(s) }
func crop(s string, n int) string {
	if n < 1 {
		return ""
	}
	s = single(s)
	if width(s) <= n {
		return s
	}
	taken := 0
	for i, r := range s {
		taken += width(string(r))
		if taken >= n {
			return s[:i] + "…"
		}
	}
	return s
}
func wrap(s string, n int) []string {
	s = Safe(s)
	if n < 2 {
		return []string{crop(s, n)}
	}
	if width(s) > n {
		s = lipgloss.Wrap(s, n, "")
	}
	return strings.Split(s, "\n")
}
func blank(w, h int) Frame {
	f := Frame{Cells: make([][]Cell, h)}
	storage := make([]Cell, w*h)
	for y := range f.Cells {
		f.Cells[y] = storage[w*y : w*(y+1) : w*(y+1)]
	}
	return f
}
func (f *Frame) put(x, y int, s string, paint Paint) int {
	if y < 0 || y >= len(f.Cells) || x < 0 {
		return x
	}
	line := f.Cells[y]
	start := x
	// Most labels are ASCII or CJK. Include zero-width marks in their
	// base cell, and preserve emoji joined with a zero-width joiner.
	join := false
	prev := -1
	for _, r := range single(s) {
		str := string(r)
		w := width(str)
		if (join || w == 0 || r >= 0x1f3fb && r <= 0x1f3ff) && prev >= start {
			cell := &line[prev]
			cell.Text += str
			if next := prev + width(cell.Text); next > x && next <= len(line) {
				for x < next {
					line[x] = Cell{Continuation: true, Paint: paint}
					x++
				}
			}
		} else if w > 0 {
			if x+w > len(line) {
				break
			}
			prev = x
			line[x] = Cell{Text: str, Paint: paint}
			for j := 1; j < w; j++ {
				line[x+j] = Cell{Continuation: true, Paint: paint}
			}
			x += w
		}
		join = r == 0x200d
	}
	return x
}
func (f *Frame) right(x, y int, s string, p Paint) { f.put(x-width(single(s)), y, s, p) }
func (f *Frame) hit(x, y, w, h int, key string) {
	if w > 0 && h > 0 && key != "" {
		f.Targets = append(f.Targets, Target{x, y, w, h, key})
	}
}

func (f Frame) Plain() string { return f.format(false) }
func (f Frame) ANSI() string  { return f.format(true) }
func (f Frame) format(color bool) string {
	var out strings.Builder
	styles := map[Paint]lipgloss.Style{}
	for y, row := range f.Cells {
		if y > 0 {
			out.WriteByte('\n')
		}
		end := len(row)
		for end > 0 && row[end-1].Text == "" && row[end-1].BG == "" && !row[end-1].Continuation {
			end--
		}
		for x := 0; x < end; {
			p := row[x].Paint
			var span strings.Builder
			for x < end && row[x].Paint == p {
				c := row[x]
				x++
				if !c.Continuation {
					if c.Text == "" {
						span.WriteByte(' ')
					} else {
						span.WriteString(c.Text)
					}
				}
			}
			if !color || p == (Paint{}) {
				out.WriteString(span.String())
				continue
			}
			style, ok := styles[p]
			if !ok {
				style = lipgloss.NewStyle().Bold(p.Bold)
				if p.FG != "" {
					style = style.Foreground(lipgloss.Color(p.FG))
				}
				if p.BG != "" {
					style = style.Background(lipgloss.Color(p.BG))
				}
				styles[p] = style
			}
			out.WriteString(style.Render(span.String()))
		}
	}
	return out.String()
}

func Duration(t time.Duration) string {
	t = max(0, t.Round(time.Second))
	h, m, s := int(t/time.Hour), int(t/time.Minute)%60, int(t/time.Second)%60
	if h > 0 {
		return fmt.Sprintf("%d 小时 %d 分", h, m)
	}
	if m == 0 {
		return fmt.Sprintf("%d 秒", s)
	}
	if s == 0 {
		return fmt.Sprintf("%d 分", m)
	}
	return fmt.Sprintf("%d 分 %d 秒", m, s)
}
