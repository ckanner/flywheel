package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReviewSources(t *testing.T) {
	r := newRepo(t)
	r.put(".env", "excluded")
	r.put("a b", "old\n")
	r.put("empty", "")
	r.put("binary", "z\x00q")
	if e := os.Mkdir(filepath.Join(r.Dir, ".agents"), 0700); e != nil {
		t.Fatal(e)
	}
	r.put(".agents/config", "x")
	if e := os.Symlink("code", filepath.Join(r.Dir, "link")); e != nil {
		t.Fatal(e)
	}
	r.git("add", ".")
	r.git("commit", "-qm", "snapshot")
	head, e := r.InspectRef(t.Context(), "main")
	if e != nil {
		t.Fatal(e)
	}
	r.put("a b", "unsaved")
	r.put("code", "pending")
	for _, ref := range []string{"HEAD", "", head} {
		got, e := r.InspectRef(t.Context(), ref)
		if e != nil || head != got {
			t.Fatal(ref, got, e)
		}
	}
	for _, ref := range []string{"--help", "main~1", "main:code", r.code} {
		if _, e = r.InspectRef(t.Context(), ref); e == nil {
			t.Fatal(ref)
		}
	}
	for _, p := range []string{"../", "/tmp", ".agents", ".env", "x/.git/y", "x/../y"} {
		if _, e = r.Material(t.Context(), head, p); e == nil {
			t.Fatal(p)
		}
	}
	c, e := r.Material(t.Context(), head, "")
	if e != nil {
		t.Fatal(e)
	}
	if string(c.Files["a b"]) != "old\n" || string(c.Files["code"]) != "v1" || !c.Exists("empty") {
		t.Fatal(c)
	}
	for _, name := range []string{"binary", ".env", ".agents/config", "link"} {
		if c.Exists(name) || !slices.Contains(c.Skipped, name) {
			t.Fatal(c)
		}
	}
	one, e := r.Material(t.Context(), head, "a b")
	if e != nil || len(one.Files) != 1 || strings.Contains(string(one.Files["a b"]), "unsaved") {
		t.Fatal(one, e)
	}
	d := t.TempDir()
	if e = one.Write(d); e != nil {
		t.Fatal(e)
	}
	if e = one.Write(d); e == nil {
		t.Fatal("overwrote unrelated file")
	}
	if r.read("code") != "pending" {
		t.Fatal("working tree changed")
	}
}
