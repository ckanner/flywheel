package project

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func folderOK(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func scratch(t *testing.T) (string, string) {
	t.Helper()
	root, e := filepath.EvalSymlinks(t.TempDir())
	folderOK(t, e)
	dir := filepath.Join(root, "draft")
	folderOK(t, os.Mkdir(dir, 0750))
	folderOK(t, os.Mkdir(dir+"/empty", 0700))
	for name, data := range map[string]string{"main.txt": "v1", "remove": "old", ".gitignore": "scratch\n", "scratch": "keep"} {
		folderOK(t, os.WriteFile(dir+"/"+name, []byte(data), 0600))
	}
	return dir, root + "/home"
}
func TestFolderPrivateSnapshot(t *testing.T) {
	dir, home := scratch(t)
	ctx := t.Context()
	g, e := OpenFolder(ctx, home, dir)
	folderOK(t, e)
	if !inside(home, g.Dir) || g.Dir == dir {
		t.Fatal(g)
	}
	if _, e = os.Lstat(dir + "/.git"); !os.IsNotExist(e) {
		t.Fatal("initialized original")
	}
	id, e := g.Resolve(ctx, "main")
	folderOK(t, e)
	f, e := g.BindFolder(ctx, home, id)
	folderOK(t, e)
	if f == nil || f.Dir != dir || f.Commit != id {
		t.Fatal(f)
	}
	if text, e := g.Run(ctx, "show", id+":scratch"); e != nil || text != "keep" {
		t.Fatal(text, e)
	}
	again, e := OpenFolder(ctx, home, dir)
	folderOK(t, e)
	if second, e := again.Resolve(ctx, "main"); e != nil || second != id {
		t.Fatal(second, e)
	}
	folderOK(t, os.WriteFile(dir+"/main.txt", []byte("v2"), 0600))
	if f.Live(ctx, home, g, id) == nil {
		t.Fatal("did not notice edit")
	}
	if _, e = g.BindFolder(ctx, home, id); e == nil {
		t.Fatal("bound stale source")
	}
	again, e = OpenFolder(ctx, home, dir)
	folderOK(t, e)
	if second, e := again.Resolve(ctx, "main"); e != nil || second == id {
		t.Fatal(second, e)
	}
}
func TestFolderRejectsUncontrolledSources(t *testing.T) {
	for _, name := range []string{".git", ".env.local", ".fw", ".agents", "link", "multi", "nested", "anonymous"} {
		t.Run(name, func(t *testing.T) {
			dir, home := scratch(t)
			switch name {
			case "link":
				folderOK(t, os.Symlink("main.txt", dir+"/link"))
			case "multi":
				folderOK(t, os.Link(dir+"/main.txt", dir+"/multi"))
			case "nested":
				folderOK(t, os.MkdirAll(filepath.Dir(dir)+"/.git", 0700))
			case "anonymous":
				home = dir + "/private"
			default:
				folderOK(t, os.WriteFile(dir+"/"+name, []byte("private"), 0600))
			}
			if _, e := OpenFolder(t.Context(), home, dir); e == nil {
				t.Fatal("imported", name)
			}
			if _, e := os.Lstat(home); !os.IsNotExist(e) {
				t.Fatal("touched home before eligibility")
			}
		})
	}
	dir, home := scratch(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := OpenFolder(ctx, home, dir); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func folderChange(t *testing.T) (string, Git, Folder, task.Delivery) {
	t.Helper()
	dir, home := scratch(t)
	g, e := OpenFolder(t.Context(), home, dir)
	folderOK(t, e)
	id, e := g.Resolve(t.Context(), "main")
	folderOK(t, e)
	f, e := g.BindFolder(t.Context(), home, id)
	folderOK(t, e)
	work := filepath.Dir(home) + "/work"
	folderOK(t, g.Checkout(t.Context(), id, work))
	folderOK(t, os.WriteFile(work+"/main.txt", []byte("v2"), 0600))
	folderOK(t, os.Remove(work+"/remove"))
	folderOK(t, os.MkdirAll(work+"/new", 0700))
	folderOK(t, os.WriteFile(work+"/new/script", []byte("test"), 0700))
	worker := Git{Dir: work}
	_, e = worker.Run(t.Context(), "add", "-A")
	folderOK(t, e)
	tree, e := worker.Run(t.Context(), "write-tree")
	folderOK(t, e)
	tr, e := g.Prepare(t.Context(), "main", id, tree, "feat: revise files")
	folderOK(t, e)
	return home, g, *f, task.Delivery{Transfer: tr, Page: 3, Request: task.Token(), Status: task.Applying}
}
func TestFolderExchangeAndLostReceipt(t *testing.T) {
	home, g, f, p := folderChange(t)
	ctx := t.Context()
	if ok, e := f.Recovered(ctx, home, g, p); e != nil || ok {
		t.Fatal("premature", e)
	}
	folderOK(t, f.Apply(ctx, home, g, p))
	for name, text := range map[string]string{f.Dir + "/main.txt": "v2", f.Dir + "/new/script": "test", f.Dir + "/scratch": "keep", f.Backup(p) + "/main.txt": "v1", f.Backup(p) + "/remove": "old"} {
		if b, e := os.ReadFile(name); e != nil || string(b) != text {
			t.Fatal(name, string(b), e)
		}
	}
	for name, mode := range map[string]os.FileMode{"main.txt": 0600, "new/script": 0700, "empty": 0700, ".": 0750} {
		if st, e := os.Stat(f.Dir + "/" + name); e != nil || st.Mode().Perm() != mode {
			t.Fatal(name, st, e)
		}
	}
	for _, name := range []string{".git", ".fw", "remove"} {
		if _, e := os.Lstat(f.Dir + "/" + name); !os.IsNotExist(e) {
			t.Fatal(name, e)
		}
	}
	// Simulate the window after the filesystem commit and before the private
	// reference advanced. Recovery may advance that reference, never swap again.
	_, e := g.Run(ctx, "update-ref", "refs/heads/main", p.Head, p.End)
	folderOK(t, e)
	for range 2 {
		if ok, e := f.Recovered(ctx, home, g, p); e != nil || !ok {
			t.Fatal("lost receipt", e)
		}
	}
	if actual, e := g.Resolve(ctx, "main"); e != nil || actual != p.End {
		t.Fatal(actual, e)
	}
	if f.Apply(ctx, home, g, p) == nil {
		t.Fatal("accepted duplicate write")
	}
	if next, e := g.BindFolder(ctx, home, p.End); e != nil || next.Seal == f.Seal {
		t.Fatal("next snapshot", e)
	}
	folderOK(t, os.WriteFile(f.Dir+"/main.txt", []byte("user"), 0600))
	if ok, e := f.Recovered(ctx, home, g, p); e == nil || ok {
		t.Fatal("ignored later edits", e)
	}
}
func TestFolderEditorWinsBeforeSwap(t *testing.T) {
	home, g, f, p := folderChange(t)
	e := f.exchange(t.Context(), home, g, p, func() { folderOK(t, os.WriteFile(f.Dir+"/main.txt", []byte("user"), 0600)) })
	if !errors.Is(e, errFolderChanged) {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(f.Dir + "/main.txt"); e != nil || string(b) != "user" {
		t.Fatal(string(b), e)
	}
	if head, e := g.Resolve(t.Context(), "main"); e != nil || head != p.Head {
		t.Fatal("moved", head, e)
	}
	if ok, _ := f.Recovered(t.Context(), home, g, p); ok {
		t.Fatal("candidate staging counted as delivery")
	}
}
func TestFolderRefusesLinkAtDelivery(t *testing.T) {
	home, g, f, p := folderChange(t)
	w := Git{Dir: filepath.Dir(home) + "/work"}
	folderOK(t, os.Symlink("main.txt", w.Dir+"/link"))
	_, e := w.Run(t.Context(), "add", "link")
	folderOK(t, e)
	tree, e := w.Run(t.Context(), "write-tree")
	folderOK(t, e)
	p.Transfer, e = g.Prepare(t.Context(), "main", p.From, tree, "feat: link")
	folderOK(t, e)
	if e = f.Apply(t.Context(), home, g, p); e == nil {
		t.Fatal("unexpected link")
	}
	if _, e = os.Stat(f.Backup(p)); !os.IsNotExist(e) {
		t.Fatal("touched backup before validating candidate", e)
	}
	if e = f.Live(t.Context(), home, g, p.From); e != nil {
		t.Fatal(e)
	}
}
