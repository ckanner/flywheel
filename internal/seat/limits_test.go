package seat

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFrozenLimits(t *testing.T) {
	dir := t.TempDir()
	c, e := LoadConfig(dir)
	if e != nil || c.Limits.Filled().Stall != 780 || c.Limits.Filled().Work != 28800 || c.Limits.Filled().Calls != 400 {
		t.Fatal(c, e)
	}
	for _, x := range []string{"calls = -1", "work_seconds = 9999999999", "stall_seconds = 9999999", "rounds = 2", "stall_seconds = 8\ncalls=48\nwork_seconds=600"} {
		if e = os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[limits]\n"+x+"\n"), 0600); e != nil {
			t.Fatal(e)
		}
		c, e = LoadConfig(dir)
		if (e == nil) != (c.Limits.Stall == 8 && c.Limits.Calls == 48 && c.Limits.Work == 600) {
			t.Fatal(x, c, e)
		}
	}
}
