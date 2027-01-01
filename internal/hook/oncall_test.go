package hook

import (
	"slices"
	"testing"
)

func TestPrivateDirectoryOnlyForInternalWorkers(t *testing.T) {
	const key = "MECLAW_ONCALL_STATE_DIR"
	dir := t.TempDir() + "/duty data"
	t.Setenv(key, dir)
	t.Setenv("MECLAW_ONCALL_TOKEN", "private")
	for _, own := range []bool{true, false} {
		env := CleanEnv(own)
		if slices.Contains(env, key+"="+dir) != own || slices.Contains(env, "MECLAW_ONCALL_TOKEN=private") {
			t.Fatalf("wrong private environment for internal=%v", own)
		}
	}
}
