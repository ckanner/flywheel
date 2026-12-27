package flow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/project"
)

func TestConfigureFromFrozenFiles(t *testing.T) {
	d, h := t.TempDir(), t.TempDir()
	git(t, d, "init", "-q", "-b", "main")
	put := func(name, text string) {
		if e := os.WriteFile(filepath.Join(d, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put("go.mod", "module example")
	put("package.json", `{"scripts":{"test":"touch should-never-execute","typecheck":"tsc"}}`)
	put("test_sum.py", "")
	git(t, d, "add", ".")
	git(t, d, "commit", "-qm", "one")
	put("package.json", `{}`)
	put("Cargo.toml", "")
	ctx := t.Context()
	get := func(apply string) Setup {
		t.Helper()
		s, e := Configure(ctx, h, d, apply)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := get("")
	if len(s.Commands) != 4 || len(s.Tests) < 5 || s.Preview == "" || !strings.Contains(s.Content, "npm test") || strings.Contains(s.Content, "touch ") {
		t.Fatal(s)
	}
	if _, e := os.Stat(s.Path); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if _, e := DefaultConfig(ctx, h, d); e == nil || !strings.Contains(e.Error(), s.Preview) {
		t.Fatal(e)
	}
	git(t, d, "commit", "--allow-empty", "-qm", "two")
	if _, e := Configure(ctx, h, d, s.Preview); e == nil {
		t.Fatal("lost target change")
	}
	second := get("")
	if after := get(second.Preview); after.Preview != "" || after.Content != s.Content {
		t.Fatal(after)
	}
	if v, e := DefaultConfig(ctx, h, d); e != nil || v != s.Path {
		t.Fatal(v, e)
	}
	if _, e := Configure(ctx, h, d, second.Preview); e == nil {
		t.Fatal("overwrote configuration")
	}
	put("project.toml", "[git]\nfrom='main'\ninto='main'\n")
	if v := get(""); v.Preview != "" || v.Path == s.Path || !strings.HasPrefix(v.Content, "[git]") {
		t.Fatal(v)
	}
	if _, e := os.Stat(filepath.Join(d, "should-never-execute")); !os.IsNotExist(e) {
		t.Fatal("executed project scripts")
	}
}
func TestConfigureCannotWriteThroughLink(t *testing.T) {
	d, h, other := t.TempDir(), t.TempDir(), t.TempDir()
	git(t, d, "init", "-q", "-b", "main")
	if e := os.WriteFile(filepath.Join(d, "go.mod"), []byte("module test\n"), 0600); e != nil {
		t.Fatal(e)
	}
	git(t, d, "add", ".")
	git(t, d, "commit", "-qm", "one")
	v, e := Configure(t.Context(), h, d, "")
	if e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(other, filepath.Join(h, "projects")); e != nil {
		t.Fatal(e)
	}
	if _, e = Configure(t.Context(), h, d, v.Preview); e == nil {
		t.Fatal("followed link")
	}
	if entries, e := os.ReadDir(other); e != nil || len(entries) != 0 {
		t.Fatal("wrote through link")
	}
}

func TestFolderConfigAndStalePermissions(t *testing.T) {
	ctx := t.Context()
	p := trial(t, "")
	dir := filepath.Dir(p.Root) + "/plain"
	for _, name := range []string{"clamp.py", "test_clamp.py"} {
		data, e := os.ReadFile(filepath.Join(p.Root, name))
		check(t, e)
		put(t, dir, name, string(data))
	}
	g, e := project.OpenFolder(ctx, p.Home, dir)
	check(t, e)
	setup, e := Configure(ctx, p.Home, g.Dir, "")
	check(t, e)
	if setup.Root != dir || setup.Preview == "" || len(setup.Commands) != 1 {
		t.Fatal(setup)
	}
	if _, e = DefaultConfig(ctx, p.Home, g.Dir); e == nil || !strings.Contains(e.Error(), "--folder") {
		t.Fatal(e)
	}
	put(t, dir, "notes", "one")
	if _, e = Configure(ctx, p.Home, g.Dir, setup.Preview); e == nil {
		t.Fatal("accepted stale preview")
	}
	g, e = project.OpenFolder(ctx, p.Home, dir)
	check(t, e)
	next, e := Configure(ctx, p.Home, g.Dir, "")
	check(t, e)
	if next.Preview == setup.Preview {
		t.Fatal("failed to bind imported files")
	}
	if _, e = Configure(ctx, p.Home, g.Dir, next.Preview); e != nil {
		t.Fatal(e)
	}
	if name, e := DefaultConfig(ctx, p.Home, g.Dir); e != nil || name != next.Path || !strings.HasPrefix(name, p.Home+"/projects/") {
		t.Fatal(name, e)
	}
	raw, e := os.ReadFile(p.ProjectPath)
	check(t, e)
	put(t, dir, "project.toml", string(raw))
	g, e = project.OpenFolder(ctx, p.Home, dir)
	check(t, e)
	p.Root = g.Dir
	p.ProjectPath, e = DefaultConfig(ctx, p.Home, g.Dir)
	if e != nil || p.ProjectPath != dir+"/project.toml" {
		t.Fatal(p.ProjectPath, e)
	}
	v, e := p.Prepare(ctx)
	check(t, e)
	if v.Order.Folder == nil || v.Order.Folder.Dir != dir {
		t.Fatal(v.Order.Folder)
	}
	put(t, dir, "notes", "changed after preview")
	if _, e = v.Approve(ctx, p.Home, nil); e == nil {
		t.Fatal("accepted changed original")
	}
	if _, e = os.Lstat(dir + "/.git"); !os.IsNotExist(e) {
		t.Fatal("initialized original")
	}
}
