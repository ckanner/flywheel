package design

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/exercise"
	"github.com/ckanner/flywheel/internal/task"
)

func write(t *testing.T, root, name string, b []byte) {
	t.Helper()
	if e := os.WriteFile(filepath.Join(root, name), b, 0600); e != nil {
		t.Fatal(e)
	}
}
func fixture(t *testing.T, dir string) Manifest {
	t.Helper()
	p := Page{ID: "P1", Title: "填单", Done: "ready.png"}
	m := Manifest{Audience: "值班人员", Goal: "提交申请", Source: "existing", Pages: []Page{p}}
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	img.Set(17, 19, color.White)
	if e := png.Encode(&data, img); e != nil {
		t.Fatal(e)
	}
	write(t, dir, p.Done, data.Bytes())
	write(t, dir, "design.json", task.JSON(m))
	return m
}
func TestDesignImportIsAClosedSet(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	m := fixture(t, dir)
	write(t, dir, "notes.txt", []byte("ignored"))
	if _, e := Import(root, dir, false); e == nil || !strings.Contains(e.Error(), "P1 出错") {
		t.Fatal("missing states accepted", e)
	}
	b, e := Import(root, dir, true)
	if e != nil {
		t.Fatal(e)
	}
	again, e := Import(root, dir, true)
	if e != nil || again.ID() != b.ID() || len(b.Files) != 1 || b.Reviewer() != "agy" {
		t.Fatal("incorrect import", again, e)
	}
	if _, e := os.Stat(b.Root(root) + "/notes.txt"); !os.IsNotExist(e) {
		t.Fatal("received an extra file")
	}
	var gallery exercise.Preview
	if e := b.Preview(root, &gallery); e != nil || len(gallery.Assets) != 1 || len(gallery.Pictures) != 1 || !exercise.Image(gallery.Pictures[0].Data) || !strings.Contains(gallery.Pictures[0].Caption, "填单") {
		t.Fatal(e)
	}
	copy := t.TempDir()
	if e := b.Copy(root, copy); e != nil {
		t.Fatal(e)
	}
	write(t, dir, "ready.png", []byte("changed"))
	if e := b.Verify(copy); e != nil {
		t.Fatal(e)
	}
	if _, e := Import(root, dir, true); e == nil {
		t.Fatal("broken source accepted")
	}
	if _, e := Load(root, "../designs"); e == nil {
		t.Fatal("path traversal")
	}
	if e := os.Symlink(filepath.Join(copy, "ready.png"), filepath.Join(dir, "link.png")); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"link.png", "../ready.png", "a.exe", ".file", "a\n.png"} {
		m.Pages[0].Done = name
		write(t, dir, "design.json", task.JSON(m))
		if _, e := Import(root, dir, true); e == nil {
			t.Fatal(name)
		}
	}
	if e := os.Rename(b.Root(root)+"/ready.png", dir+"/previous"); e != nil {
		t.Fatal(e)
	}
	write(t, b.Root(root), "ready.png", []byte("changed"))
	if _, e := Load(root, b.ID()); e == nil {
		t.Fatal("mutated copy accepted")
	}
}
func TestDesignReviewAndEvidence(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	fixture(t, dir)
	b, e := Import(root, dir, true)
	if e != nil {
		t.Fatal(e)
	}
	page := agreement.Page{Design: "用现成的", Output: "代码", Criteria: []agreement.Criterion{{ID: "A1", Kind: agreement.Action, Text: "填写", Compare: true}}}
	c := Choice{ID: b.ID(), Compare: []Pair{{Step: "A1", Page: "P1", State: "done"}}}
	sheet := Sheet{ID: b.ID(), Reviewer: "agy", Critique: Critique{Pages: []Note{{"P1", "提交入口清晰", "缺错误文案", "需要错误码", []string{"补提示"}}}}}
	s := Signed{b, c, sheet}
	if s.Validate(page) == nil {
		t.Fatal("missing disposition")
	}
	s.Choice.Responses = []Response{{"P1.1", "不采纳", "沿用现有提示"}}
	if err := s.Validate(page); err != nil {
		t.Fatal(err)
	}
	if ref := s.Reference("A1"); ref != "design-ready.png" {
		t.Fatal(ref)
	}
	s.Choice.Compare[0].Step = "A9"
	if s.Validate(page) == nil {
		t.Fatal("wrong step")
	}
	s.Choice.Compare = nil
	if s.Validate(page) == nil {
		t.Fatal("untested state")
	}
	s.Sheet.Reviewer = "codex"
	if s.Validate(page) == nil {
		t.Fatal("wrong reviewer")
	}
}
func TestDesignRequiresBeforeShotsAndSamples(t *testing.T) {
	m := fixture(t, t.TempDir())
	m.Source = "stitch"
	m.Rules = "沿用导航"
	m.Entry = "index.html"
	p := Page{"P1", "填单", "empty.png", "busy.png", "fail.png", "done.png", "before.png"}
	q := p
	q.ID = "P2"
	m.Pages = []Page{p, q}
	x := Bundle{Manifest: m}
	if _, e := x.list(); e == nil {
		t.Fatal("sample list missing")
	}
	x.Manifest.Samples = []string{"P1", "P2"}
	if _, e := x.list(); e != nil || x.Reviewer() != "codex" {
		t.Fatal(e)
	}
	x.Manifest.Pages[1].Before = ""
	if _, e := x.list(); e == nil {
		t.Fatal("before shot missing")
	}
}
