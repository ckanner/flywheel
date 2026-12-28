package channel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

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

func TestOwnerAppearsWhileListening(t *testing.T) {
	for _, late := range []bool{false, true} {
		d, h, c := lab(t)
		owner := OnCall{Dir: t.TempDir()}
		check(t, owner.CheckOwner())
		d.Hub = ExclusiveAlerts{Hub: h, Owner: owner}
		f, e := os.Create(filepath.Join(owner.Dir, "daemon.lock"))
		check(t, e)
		defer f.Close()
		check(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
		in := alarm(1, "firing")
		check(t, d.Store.Receive(task.JSON(in)))
		for range 2 {
			var note string
			check(t, d.Pump(t.Context(), true, nil, func(e error) { note = e.Error() }))
			s, e := d.Store.Status()
			check(t, e)
			if s.Tasks != 0 || s.Pending != 1 || h.claims != 0 || len(c.opens) != 0 || !strings.Contains(note, "值班") || strings.HasPrefix(note, " · ") || strings.Contains(note, owner.Dir) {
				t.Errorf("active owner: %+v, claims=%d, opens=%d, note=%q", s, h.claims, len(c.opens), note)
			}
			h.now = h.now.Add(time.Minute)
		}
		check(t, syscall.Flock(int(f.Fd()), syscall.LOCK_UN))
		d.Store, e = Open(d.Home, "hub")
		check(t, e)
		if late {
			h.now = h.now.Add(time.Hour)
			h.skip = true // The SDK now refuses this old event.
		}
		step(t, d, false)
		s, e := d.Store.Status()
		check(t, e)
		want := 1
		if late {
			want = 0
		}
		if s.Pending != 0 || s.Lost != 0 || s.Tasks != want || len(c.opens) != want || h.claims != want {
			t.Errorf("after release (stale=%v): %+v, claims=%d, opens=%d", late, s, h.claims, len(c.opens))
		}
	}
}

// Persisting the route and trying to claim are separate crash boundaries.
func TestUnclaimedReservationMustStillBeEligible(t *testing.T) {
	d, h, c := lab(t)
	in := alarm(1, "firing")
	check(t, d.Store.Receive(task.JSON(in)))
	p, e := d.Store.Task(in)
	check(t, e)
	r, e := d.route(t.Context(), p, in)
	check(t, e)
	check(t, d.Store.record(p, r, ""))
	s, e := d.Store.Status()
	check(t, e)
	if s.Tasks != 0 || s.Pending != 1 {
		t.Fatal(s)
	}
	d.Store, e = Open(d.Home, "hub")
	check(t, e)
	h.now = h.now.Add(time.Hour)
	h.skip = true
	step(t, d, false)
	s, e = d.Store.Status()
	check(t, e)
	if h.checks != 2 || h.claims != 0 || len(c.opens) != 0 || s.Pending != 0 || s.Tasks != 0 || s.Lost != 1 {
		t.Fatal(s, h)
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
