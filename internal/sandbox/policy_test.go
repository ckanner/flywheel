package sandbox

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMacCheckIsolation(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	// A short path stays inside the Unix socket limit even under go test.
	dir, e := os.MkdirTemp("/private/tmp", "fw-isolate-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(dir)
	secret := filepath.Join(dir, "credential")
	if e = os.WriteFile(secret, []byte("test only"), 0600); e != nil {
		t.Fatal(e)
	}
	sock := filepath.Join(dir, "test.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for _, write := range []bool{true, false} {
		cmd, err := Command(root, cache, []string{secret}, write, []string{"/usr/bin/python3", "-c", `import os,sys,socket
def can(fn):
 try:fn();return True
 except PermissionError:return False
assert can(lambda:open("mine","w"))==(sys.argv[1]=="yes")
assert can(lambda:open(os.path.join(os.environ['HOME'],"tmp"),"w"))
assert not can(lambda:open(sys.argv[2],"r"))
assert not can(lambda:open(sys.argv[2],"w"))
assert not can(lambda:socket.socket(socket.AF_UNIX).connect(sys.argv[3]))
server=socket.socket()
server.bind(("127.0.0.1",0));server.listen(1)
socket.create_connection(server.getsockname(),1).close()
print("ok")`, map[bool]string{true: "yes", false: "no"}[write], secret, sock})
		if err != nil {
			t.Fatal(err)
		}
		c := exec.Command(cmd[0], cmd[1:]...)
		c.Dir, c.Env = root, Environment(cache)
		// The launcher's own xcrun cache warnings go to stderr on CI.
		// Check the child process's exit status and exact stdout separately.
		var diag strings.Builder
		c.Stderr = &diag
		if out, e := c.Output(); e != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Log(diag.String())
			t.Fatalf("writable %v: %v %s", write, e, out)
		}
	}
}
