package panel

import (
	"strings"
	"testing"
	"time"
)

func TestHaloAtReferencePositions(t *testing.T) {
	pts := [...][2]int{{0, 0}, {28, 0}, {55, 0}, {55, 5}, {55, 9}, {28, 9}, {0, 9}, {0, 5}}
	for n, want := range map[int]string{
		0:  "╭dbe7fb ─dbe7fb ╮dbe7fb │c6e2fb ╯9ad6fa ━319af3 ╰4c8ef5 ┃78b4fb",
		8:  "╭2978ee ━a2cdfc ╮dbe7fb │dbe7fb ╯dbe7fb ─c5e1fb ╰36b5f7 ┃319af3",
		16: "╭8dd3fa ━2e8ff1 ╮5396f7 ┃b1d6fd ╯dbe7fb ─dbe7fb ╰dbe7fb │c5e1fb",
		24: "╭dbe7fb ─b3ddfa ╮35adf6 ┃2e8cf1 ╯2871ed ━b3d7fd ╰dbe7fb │dbe7fb",
	} {
		for _, i := range []int{n, n + 33} {
			f := blank(56, 10)
			b := newBrush(Viewport{Theme: Light, Elapsed: time.Second * time.Duration(i) / 15})
			b.border(&f, 0, 0, 56, 10, Working)
			for k, code := range strings.Fields(want) {
				x, y := pts[k][0], pts[k][1]
				c := f.Cells[y][x]
				if got := c.Text + strings.TrimPrefix(c.FG, "#"); got != code {
					t.Errorf("frame %d at %d,%d: %s, want %s", i, x, y, got, code)
				}
			}
		}
	}
}
