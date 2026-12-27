package channel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/task"
)

func TestOnCallKeepsOwnership(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("MECLAW_ONCALL_STATE_DIR", "")
	if LocalOnCall().Dir != filepath.Join(dir, ".local/state/meclaw-oncall") {
		t.Fatal("default location")
	}
	t.Setenv("MECLAW_ONCALL_STATE_DIR", dir)
	if !slices.Contains(sandbox.Private(t.TempDir(), ""), dir) {
		t.Fatal("client can see on-call records")
	}
	h := &fakeHub{}
	active := ExclusiveAlerts{Hub: h, Owner: LocalOnCall()}
	check(t, active.Owner.CheckOwner())
	path := filepath.Join(dir, "daemon.lock")
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	check(t, e)
	defer f.Close()
	check(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	if _, e = active.Claim(t.Context(), "e", "w", "s"); e == nil || h.claims != 0 {
		t.Fatal("overlapping on-call owners")
	}
	check(t, syscall.Flock(int(f.Fd()), syscall.LOCK_UN))
	v, e := active.Claim(t.Context(), "e", "w", "s")
	check(t, e)
	if !v.OK || h.claims != 1 {
		t.Fatal("missing claim")
	}
	check(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	check(t, os.Rename(path, path+".moved"))
	check(t, os.Symlink(path+".moved", path))
	if active.Owner.CheckOwner() == nil {
		t.Fatal("followed lock symlink")
	}
}
func TestOnCallReferrals(t *testing.T) {
	owner := OnCall{Dir: t.TempDir()}
	if _, err := owner.Issues(); err == nil {
		t.Fatal("no snapshot")
	}
	const link = "https://github.com/example/proj/issues/7"
	entry := func(id, state, url string) map[string]string {
		return map[string]string{"episodeId": id, "triageState": state, "issueUrl": url, "chatId": "private", "sessionTitle": "sensitive"}
	}
	path := filepath.Join(owner.Dir, "episodes.json")
	write := func(items ...map[string]string) { check(t, os.WriteFile(path, task.JSON(items), 0600)) }
	live := entry("episode", "completed", link)
	write(live, entry("unfinished", "claimed", link+"1"), entry("fork", "completed", link+"/../"), entry("no-link", "completed", ""), live, entry("other", "completed", link+"2"))
	refs, err := owner.Issues()
	check(t, err)
	if len(refs) != 2 || refs[0].URL != link || len(refs[0].Key) != 24 || strings.Contains(string(task.JSON(refs)), "private") {
		t.Fatal(refs)
	}
	url, err := owner.Resolve(refs[0].Key)
	check(t, err)
	if url != link {
		t.Fatal(url)
	}
	write(entry("episode", "completed", link+"1"))
	if _, err = owner.Resolve(refs[0].Key); err == nil {
		t.Fatal("stale issue selection")
	}
	check(t, os.WriteFile(path, []byte(`[{"issueUrl":1,"ISSUEURL":"forged"}]`), 0600))
	if _, err = owner.Issues(); err == nil {
		t.Fatal("malformed")
	}
}
