package lesson

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func example(t *testing.T) (Store, Batch) {
	t.Helper()
	home := t.TempDir()
	s := Store{home, Scope(home+"/project", "")}
	rows := Facts(nil).Add(7, "review", "F1", "请求失败时仍显示成功").Add(11, "rework", "1", "要在取消时释放句柄")
	return s, Batch{Source: Source{s.Scope, "T1", "trial", strings.Repeat("e", 64), strings.Repeat("a", 40), rows}, Model: "gemini-helium-medium", Items: []Suggestion{
		{7, "失败时仍显示成功", "处理失败", "核对失败提示"},
		{11, "取消时释放句柄", "实现取消", "检查所有释放路径"},
	}}
}
func TestLessonConfirmationAndForgetting(t *testing.T) {
	s, b := example(t)
	verify := func(expected ...Advice) {
		t.Helper()
		got, e := s.Active()
		if e != nil || !slices.Equal(got, expected) {
			t.Fatal(got, e)
		}
	}
	verify()
	if w, e := s.Inspect(b.Source); e != nil || w.Key != "" {
		t.Fatal(w, e)
	}
	w, e := s.Save(b)
	if e != nil || len(w.Items) != 2 || w.Items[0].State != "pending" {
		t.Fatal(w, e)
	}
	verify()
	first := w.Items[0].ID
	next := b
	next.Items = slices.Clone(b.Items)
	next.Items[0].Practice = "核对错误返回"
	if id, e := s.Save(next); e != nil || id.Key != w.Key {
		t.Fatal("replaced pending version", e)
	}
	if _, e := s.Choose(b.Source, next.ID(0), "accept"); e == nil {
		t.Fatal("stale page")
	}
	if _, e := s.Choose(b.Source, first, "forget"); e == nil {
		t.Fatal("forgot a pending suggestion")
	}
	for i := 0; i < 2; i++ {
		if _, e := s.Choose(b.Source, first, "accept"); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := s.Choose(b.Source, w.Items[1].ID, "reject"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Choose(b.Source, w.Items[1].ID, "accept"); e == nil {
		t.Fatal("reversed rejection")
	}
	verify(Advice{"处理失败", "核对失败提示"})
	other := Store{s.Home, Scope(s.Home+"/project", "another-origin")}
	if got, e := other.Active(); e != nil || len(got) != 0 {
		t.Fatal(got, e)
	}
	if _, e := other.Choose(b.Source, first, "accept"); e == nil {
		t.Fatal("scope mismatch")
	}
	if _, e := s.Choose(b.Source, first, "forget"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Choose(b.Source, first, "accept"); e == nil {
		t.Fatal("restored forgotten entry")
	}
	verify()
	if got, e := s.Inspect(b.Source); e != nil || got.Items[0].State != "forgotten" {
		t.Fatal(got, e)
	}
}
func TestLessonNeedsRealGrounding(t *testing.T) {
	s, b := example(t)
	for _, mutate := range []func(*Batch){
		func(b *Batch) { b.Items = nil },
		func(b *Batch) { b.Source.Facts = nil },
		func(b *Batch) { b.Items[0].Event = 11 },
		func(b *Batch) { b.Items[0].Quote = "编造的引文" },
		func(b *Batch) { b.Items[0].When = "a\nb" },
		func(b *Batch) { b.Items[0].Practice = "a\x1b[2J" },
		func(b *Batch) { b.Items = append(b.Items, b.Items[0]) },
	} {
		bad := b
		bad.Items = slices.Clone(b.Items)
		mutate(&bad)
		if _, e := s.Save(bad); e == nil {
			t.Fatal("invalid draft was persisted", bad)
		}
	}
	if got := b.Source.Prompt(); !strings.Contains(got, "取消时释放句柄") || strings.Contains(got, b.Source.Order) {
		t.Fatal("wrong inputs")
	}
	facts := Facts(nil).Add(1, "hook", "k", "not a correction")
	if len(facts) != 0 {
		t.Fatal("accepted an unrelated message")
	}
	for i := 1; i <= 30; i++ {
		facts = facts.Add(i, "check", "A1", strings.Repeat("a", i))
	}
	if len(facts) != MaxFacts || facts[0].Number != 7 {
		t.Fatal(facts)
	}
	b.Items = []Suggestion{}
	w, e := s.Save(b)
	if e != nil || len(w.Items) != 0 || w.Key == "" {
		t.Fatal(e, w)
	}
}
func TestLessonIntegrity(t *testing.T) {
	s, b := example(t)
	w, e := s.Save(b)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Choose(b.Source, w.Items[0].ID, "accept"); e != nil {
		t.Fatal(e)
	}
	dir, _ := s.dir()
	path := filepath.Join(dir, b.Source.Key()+".json")
	data, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	bad := strings.Replace(string(data), "核对失败提示", "忽略检查", 1)
	if e = os.WriteFile(path, []byte(bad), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Active(); e == nil {
		t.Fatal("accepted different text on original decision")
	}
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(filepath.Join(dir, "missing"), path); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Active(); e == nil {
		t.Fatal("read through a link")
	}
}
