package host

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestListenerUsesCallersLockDirectory(t *testing.T) {
	h := s4Rex(t, `echo '{"blocks":[]}'`)
	task.Put(h.Rex, []byte("#!/bin/sh\nprintf '%s\\0' \"$@\" > \"$FW_HOME/args\"\n"), 0700)
	t.Setenv("MECLAW_ONCALL_TOKEN", "not-for-the-pane")
	const key = "MECLAW_ONCALL_STATE_DIR"
	for _, dir := range []string{t.TempDir() + "/duty data=a", ""} {
		t.Setenv(key, dir)
		if e := h.named(t.Context(), "飞轮", task.Home, []string{"listen"}); e != nil {
			t.Fatal(e)
		}
		b, e := os.ReadFile(task.Home + "/args")
		if e != nil {
			t.Fatal(e)
		}
		args := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
		sep := slices.Index(args, "--")
		if sep < 0 || !slices.Equal(args[sep+1:], []string{task.Self, "listen"}) || strings.Contains(string(b), "not-for-the-pane") {
			t.Fatal(args)
		}
		var got []string
		for i, v := range args[:sep] {
			if strings.HasPrefix(v, key+"=") {
				if i == 0 || args[i-1] != "--env" {
					t.Fatal(args)
				}
				got = append(got, v)
			}
		}
		if dir == "" && len(got) != 0 || dir != "" && !slices.Equal(got, []string{key + "=" + dir}) {
			t.Fatal(args)
		}
	}
}
