package rexplugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewIsReadOnlyAndApprovalBound(t *testing.T) {
	d := t.TempDir()
	c := Config{Dir: d, Program: d + `/a b"\\fw`, Home: d + "/数据", Server: d + "/private.sock"}
	ok := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	p, e := c.Preview()
	ok(e)
	read := func(n string) string { b, e := os.ReadFile(filepath.Join(d, n)); ok(e); return string(b) }
	if _, e = os.Stat(d + "/init.lua"); !os.IsNotExist(e) {
		t.Fatal("preview wrote files")
	}
	if !strings.Contains(p.String(), `a b\"\\\\fw"`) {
		t.Fatal("unsafe quoting", p.String()[:120])
	}
	ok(os.WriteFile(d+"/init.lua", []byte("-- hello"), 0640))
	if p.Apply(p.ID) == nil || p.Apply("other") == nil {
		t.Fatal("overwrote concurrent change")
	}
	next, e := c.Preview()
	ok(e)
	if next.Apply(p.ID) == nil {
		t.Fatal("stale preview")
	}
	ok(next.Apply(next.ID))
	if read("init.lua") != "-- hello\n"+importLine+"\n" {
		t.Fatal("lost init")
	}
	src := read("flywheel.lua")
	if strings.Count(src, "rex.action{") != 4 || !strings.Contains(src, `{fw,"run",rex.match.any,rex.match.any}`) || !strings.Contains(src, `{fw,"listen"}`) {
		t.Fatal("missing action or resume rule")
	}
	same, e := c.Preview()
	ok(e)
	ok(same.Apply(same.ID))
	if strings.Count(read("init.lua"), importLine) != 1 || !strings.Contains(same.String(), "已是这一版") {
		t.Fatal("not idempotent")
	}
	ok(os.WriteFile(d+"/flywheel.lua", []byte(src+"-- custom"), 0600))
	if _, e = c.Preview(); e == nil {
		t.Fatal("accepted changed file")
	}
}
func TestConfigConfinement(t *testing.T) {
	d := t.TempDir()
	c := Config{Dir: d, Program: "/opt/fw", Home: d, Server: "unix://relative"}
	if _, e := c.Source(); e == nil {
		t.Fatal("non-local address")
	}
	c.Server = d + "/sock"
	if e := os.Symlink("/dev/null", d+"/init.lua"); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Preview(); e == nil {
		t.Fatal("followed init link")
	}
	c.Program = "/tmp/bin\nexit()"
	if _, e := c.Source(); e == nil {
		t.Fatal("control in program path")
	}
}

func TestInstallKeepsTheUserEntryAndShowsOnlyTheInsertion(t *testing.T) {
	const private = "user-only-lua-value"
	for _, body := range []string{
		"return {}",
		"do return end",
		"--[=[\n" + importLine + "\n]=]\nreturn {}",
		"local help = [[\n" + importLine + "\n]]",
		"if false then\n" + importLine + "\nend",
	} {
		d := t.TempDir()
		c := Config{Dir: d, Entry: "custom.lua", Program: "/opt/fw", Home: d, Server: d + "/sock"}
		original := "-- " + private + "\n" + body
		path := filepath.Join(d, c.Entry)
		if err := os.WriteFile(path, []byte(original), 0640); err != nil {
			t.Fatal(err)
		}
		p, err := c.Preview()
		if err != nil {
			t.Fatal(err)
		}
		if text := p.String(); !strings.Contains(text, importLine) || strings.Contains(text, private) {
			t.Fatal("insertion hidden or user file disclosed")
		}
		if err = p.Apply(p.ID); err != nil {
			t.Fatal(err)
		}
		content, e := os.ReadFile(path)
		if e != nil || string(content) != "-- "+private+"\n"+importLine+"\n"+body {
			t.Fatalf("changed existing text: %q %v", content, e)
		}
		if _, err := os.Lstat(filepath.Join(d, "init.lua")); !os.IsNotExist(err) {
			t.Fatal("wrote default entry")
		}
		again, err := c.Preview()
		if err != nil || !strings.Contains(again.String(), "已是这一版") {
			t.Fatalf("not idempotent: %v", err)
		}
	}
}

func TestInstallConfirmationBindsTheEntryName(t *testing.T) {
	d := t.TempDir()
	c := Config{Dir: d, Program: "/opt/fw", Home: d, Server: d + "/sock"}
	plain, err := c.Preview()
	if err != nil {
		t.Fatal(err)
	}
	c.Entry = "alternate.lua"
	other, err := c.Preview()
	if err != nil || other.Apply(plain.ID) == nil {
		t.Fatalf("accepted a different entry: %v", err)
	}
	for _, name := range []string{"..", ".", "../mine.lua", "/mine.lua", "foo/bar", "flywheel.lua", "FlyWheel.lua", "file\n.lua"} {
		c.Entry = name
		if _, e := c.Preview(); e == nil {
			t.Errorf("accepted %q", name)
		}
	}
}
