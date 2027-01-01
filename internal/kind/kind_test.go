package kind

import (
	"context"
	"github.com/ckanner/flywheel/internal/terminal"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestContract(t *testing.T) {
	m, e := Available()
	if e != nil || len(m) < 2 {
		t.Fatal(m, e)
	}
	b, _ := m.Find("build")
	for _, s := range [][]string{{"talk", "work*", "deliver"}, {"talk", "work*", "contract-review", "deliver"}, {"talk", "contract-review", "x", "deliver"}, {"talk", "design?", "contract-review", "work*", "work*", "deliver"}} {
		c := b.Recipe
		c.Steps = s
		if c.Validate() == nil {
			t.Fatal(s)
		}
	}
	if _, ok := m.Find("auto"); ok || strings.Contains(m.Prompt("x"), "别停") {
		t.Fatal("unattended leaked")
	}
	for _, raw := range []string{`{"kind":5,"sure":true,"why":"x"}`, `{"kind":2,"sure":true,"why":"x","go":true}`, `{"kind":2,"sure":true}`, `{"kind":2,"sure":true,"kind":2,"why":"x"}`, `{"kind":2,"sure":true,"why":"\u001b"}`} {
		if _, e = m.Decode([]byte(raw)); e == nil {
			t.Fatal(raw)
		}
	}
}
func TestFirstWins(t *testing.T) {
	m, _ := Available()
	for i := 0; i < 100; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		r := New(m, cancel)
		var wg sync.WaitGroup
		wg.Go(func() { r.Reply(ctx, []byte(`{"kind":2,"sure":true,"why":"意见"}`), nil, 10*time.Second) })
		wg.Go(func() { r.Select(3) })
		wg.Wait()
		cancel()
		v := r.Get()
		if v.Manual && v.Pick != "build" || !v.Manual && v.Pick != "review" || r.Select(3) {
			t.Fatal(v)
		}
	}
}
func TestWait(t *testing.T) {
	m, _ := Available()
	for _, v := range []struct {
		raw, s string
		d      time.Duration
	}{{"{}", "invalid", 0}, {`{"kind":0,"sure":true,"why":"x"}`, "none", 0}, {`{"kind":3,"sure":false,"why":"x"}`, "unsure", 0}, {`{"kind":2,"sure":true,"why":"x"}`, "timeout", 30 * time.Second}} {
		r := New(m, func() {})
		r.Reply(t.Context(), []byte(v.raw), nil, v.d)
		src := r.Source("t", "text")
		p, _ := src.Read(t.Context())
		if r.Get().Result != v.s || r.Get().Pick != "" || r.Select(0) || v.s == "unsure" && p.Page.Sections[0].Rows[0].Key != "3" {
			t.Fatal(v, p)
		}
		_, e := src.Do(t.Context(), terminal.Intent{Version: "t", Key: "2"})
		if e != nil || r.Get().Pick != "review" {
			t.Fatal(r.Get(), e)
		}
	}
}
