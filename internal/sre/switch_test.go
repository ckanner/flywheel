package sre

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAlertsOffUnlessExplicitlyEnabled(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	check(SetEnabled(home, false))
	if _, e := os.Stat(home); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if _, e := Load(home); !errors.Is(e, ErrDisabled) {
		t.Fatal(e)
	}
	check(SetEnabled(home, true))
	p, e := Require(home)
	check(e)
	check(SetEnabled(home, true))
	check(p.Check())
	info, e := os.Stat(filepath.Join(home, marker))
	check(e)
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	check(SetEnabled(home, false))
	if !errors.Is(p.Check(), ErrDisabled) {
		t.Fatal("previous activation survived off")
	}
	check(SetEnabled(home, true))
	if p.Check() == nil {
		t.Fatal("revived stale activation")
	}
	if _, e := Require(t.TempDir()); !errors.Is(e, ErrDisabled) {
		t.Fatal(e)
	}
}

func TestAlertsRejectForeignMarkers(t *testing.T) {
	for _, kind := range []string{"invalid", "public", "link", "directory"} {
		t.Run(kind, func(t *testing.T) {
			src := t.TempDir()
			if e := SetEnabled(src, true); e != nil {
				t.Fatal(e)
			}
			home := t.TempDir()
			dst := filepath.Join(home, marker)
			path := filepath.Join(src, marker)
			b, e := os.ReadFile(path)
			if e != nil {
				t.Fatal(e)
			}
			switch kind {
			case "invalid":
				e = os.WriteFile(dst, append(b, '\n'), 0600)
			case "public":
				e = os.WriteFile(dst, b, 0600)
				if e == nil {
					e = os.Chmod(dst, 0644)
				}
			case "link":
				e = os.Symlink(path, dst)
			case "directory":
				e = os.Mkdir(dst, 0700)
			}
			if e != nil {
				t.Fatal(e)
			}
			if p, e := Status(home); e == nil || p.Enabled() {
				t.Fatal("accepted unsafe marker")
			}
			if SetEnabled(home, true) == nil || SetEnabled(home, false) == nil {
				t.Fatal("altered foreign marker")
			}
			if _, e := os.Lstat(dst); e != nil {
				t.Fatal(e)
			}
			if _, e := Require(src); e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestDisabledClientCannotSendOrReconnect(t *testing.T) {
	c := service(t)
	home := c.Workspace
	if _, e := c.Version(t.Context()); e != nil {
		t.Fatal(e)
	}
	if e := SetEnabled(home, false); e != nil {
		t.Fatal(e)
	}
	for _, on := range []bool{false, true} {
		if e := SetEnabled(home, on); e != nil {
			t.Fatal(e)
		}
		if _, e := c.Version(t.Context()); e == nil {
			t.Fatal("stale client invoked tool")
		}
		if _, e := c.Claim(t.Context(), "e", "fw-worker", "session"); e == nil {
			t.Fatal("stale client claimed")
		}
		if e := c.Stream(t.Context(), "one", 41, func([]byte) error { t.Fatal("stale client received"); return nil }); e == nil {
			t.Fatal("stale client connected")
		}
	}
	fresh, e := Load(home)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := fresh.Version(t.Context()); e != nil {
		t.Fatal(e)
	}
}
