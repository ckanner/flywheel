package evidence

import (
	"context"
	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/task"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, s string) {
	t.Helper()
	f := filepath.Join(dir, name)
	if e := os.MkdirAll(filepath.Dir(f), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(f, []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
}
func labFor(t *testing.T) (Lab, string) {
	t.Helper()
	user := t.TempDir()
	home := user + "/.flywheel/rex"
	dir := home + "/tasks/t1/rounds/out"
	src := home + "/work/t1/tree"
	write(t, dir, "key", "secret")
	write(t, src, "candidate", "frozen")
	write(t, user, ".netrc", "synthetic")
	return Lab{Dir: dir, User: user, Home: home}, src
}
func TestCheckInProtectedTask(t *testing.T) {
	l, src := labFor(t)
	t.Setenv("FW_FAKE_SECRET", "secret")
	cmd := agreement.Command{Run: `set -e
test -z "$FW_FAKE_SECRET"
test "$(cat candidate)" = frozen
! cat ../../key
! cat '` + l.User + `/.netrc'
echo change > candidate
echo ok > "$HOME/private"
echo 'ok 1 - correct'`}
	r, e := l.Run(t.Context(), src, cmd, nil)
	if e != nil || !r.Passed() || r.Tests["correct"].Outcome != Pass || strings.Contains(r.Output, "secret") || strings.Contains(r.Output, "synthetic") {
		t.Fatal(r, e)
	}
	if b, e := Read(src, "candidate", 99); e != nil || string(b) != "frozen" {
		t.Fatal("modified frozen tree")
	}
}
func TestFreshReportOnly(t *testing.T) {
	l, src := labFor(t)
	xml := `<testsuite><testcase name="old"/></testsuite>`
	write(t, src, "report.xml", xml)
	c := agreement.Command{Run: "true", Report: "report.xml"}
	if _, e := l.Run(t.Context(), src, c, nil); e == nil {
		t.Fatal("stale JUnit")
	}
	c.Run = "printf '%s' '" + strings.Replace(xml, "old", "fresh", 1) + "' > report.xml"
	if r, e := l.Run(t.Context(), src, c, nil); e != nil || r.Tests["fresh"].Outcome != Pass {
		t.Fatal(r, e)
	}
	c.Run = "ln -s '" + src + "/report.xml' report.xml"
	if _, e := l.Run(t.Context(), src, c, nil); e == nil {
		t.Fatal("external link")
	}
}
func TestIncompleteRun(t *testing.T) {
	dir := t.TempDir()
	if _, b, e := Capture(t.Context(), dir, []string{}, []string{"/bin/echo", "12345"}, nil, 3); e == nil || len(b) > 0 {
		t.Fatal("admitted a prefix")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, _, e := Capture(ctx, dir, []string{}, []string{"/bin/sleep", "5"}, nil, 30); e == nil {
		t.Fatal("timeout ignored")
	}
}

func TestBaselineOwnsChildAfterShellExit(t *testing.T) {
	l, src := labFor(t)
	r, e := l.Run(t.Context(), src, agreement.Command{Run: "/bin/sleep 15 </dev/null >/dev/null 2>&1 & echo $!; exit 9"}, nil)
	if e != nil || r.Exit != 9 {
		t.Fatal(r, e)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(r.Output))
	if err != nil || pid < 2 {
		t.Fatalf("missing child pid %q", r.Output)
	}
	if task.Lookup(pid).Born != 0 {
		t.Fatal("baseline left a running child")
	}
}
