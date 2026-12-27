package task

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectHooksStayOutOfDelivery(t *testing.T) {
	old, dir := Config, Dir
	defer func() { Config, Dir = old, dir }()
	for _, mode := range []string{"", "100644", "100755", "ignored"} {
		t.Run("mode"+mode, func(t *testing.T) {
			base := t.TempDir()
			tree := base + "/work"
			Must(os.Mkdir(tree, 0700))
			Dir = t.TempDir() + "/"
			Config = Spec{Tree: tree}
			run := func(args ...string) string {
				c := exec.Command("git", args...)
				c.Dir = tree
				out, e := c.CombinedOutput()
				if e != nil {
					t.Fatalf("git %v %s: %v", args, out, e)
				}
				return strings.TrimRight(string(out), "\n")
			}
			run("init", "-q")
			tracked := strings.HasPrefix(mode, "100")
			file := filepath.Join(tree, AgentPath)
			var oid, perm string
			if tracked {
				Must(os.Mkdir(filepath.Dir(file), 0700))
				bits := fs.FileMode(0644)
				if mode == "100755" {
					bits = 0755
				}
				Must(os.WriteFile(file, []byte("original\n"), bits))
				oid, perm = run("hash-object", AgentPath), mode
			} else if mode == "ignored" {
				Must(os.WriteFile(tree+"/.gitignore", []byte(".agents/\n"), 0600))
			}
			Must(os.WriteFile(tree+"/sample", []byte("start"), 0600))
			run("add", "-A")
			expected := run("write-tree")
			next := []byte("synthetic\n")
			a := AgentImage(oid, perm, next)
			Config.Dev.Agent = &a
			Must(a.Install(tree, next))
			Must(a.Install(tree, next))
			if a.Install(tree, []byte("unknown")) == nil {
				t.Fatal("changed command")
			}
			var c Cache
			for _, s := range []Snapshot{c.Tree(), c.Content(), c.Tree()} {
				if s.Code != expected {
					t.Fatalf("candidate leaked hooks: %s %s", s.Code, run("ls-tree", "-r", s.Code))
				}
				out := t.TempDir()
				Must(s.FreezeForCheck(out))
				b, e := os.ReadFile(filepath.Join(out, AgentPath))
				if tracked && (e != nil || string(b) != "original\n") || !tracked && !os.IsNotExist(e) {
					t.Fatal(string(b), e)
				}
			}
			raw := run("ls-tree", "-rz", expected)
			except := func(p string, f fs.DirEntry) (bool, error) { return p == ".git", nil }
			Must(VerifyMounted(tree, raw, &a, except))
			Must(os.WriteFile(file, []byte("unexpected"), 0600))
			if a.Check(tree) == nil || a.Install(tree, next) == nil || VerifyMounted(tree, raw, &a, except) == nil {
				t.Fatal("accepted modified hooks")
			}
			func() {
				defer func() {
					if recover() == nil {
						t.Fatal("hid unregistered changes")
					}
				}()
				c.Content()
			}()
			Must(os.Remove(file))
			Must(os.Symlink(tree+"/sample", file))
			if a.Install(tree, next) == nil {
				t.Fatal("followed file symlink")
			}
		})
	}
	tree := t.TempDir()
	dst := t.TempDir()
	Must(os.Symlink(dst, tree+"/.agents"))
	a := AgentImage("", "", nil)
	if a.Install(tree, nil) == nil {
		t.Fatal("followed directory symlink")
	}
	if _, e := os.Lstat(dst + "/hooks.json"); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}
