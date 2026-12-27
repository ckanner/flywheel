package seat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassifierHasNoTools(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "double")
	if e := os.WriteFile(file, []byte(`#!/bin/sh
set -eu
test "$PWD" != "$HOME"
test "$3" = --agent
test "$4" = fw-kind
test "$5" = --model
test "$6" = gemini-helium-low
test "$7" = --output-format
test "$8" = json
test "$9" = --print-timeout

grep -Fx 'tools: []' .agents/agents/fw-kind.md >/dev/null
test "$(find . -type f | wc -l)" -eq 1
case "$*" in *--json-schema*) exit 1;; esac
printf '%s' "$PWD" > "$HOME/cwd"
echo '{"conversation_id":"one","status":"SUCCESS","response":"{\"kind\":2,\"sure\":true,\"why\":\"x\"}"}'
`), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[clients.agy]\nprogram='"+file+"'\n"), 0600); e != nil {
		t.Fatal(e)
	}
	c, e := LoadConfig(home)
	if e != nil {
		t.Fatal(e)
	}
	v, e := c.Decide(t.Context(), home, home, "classify")
	if e != nil || !strings.Contains(string(v.Body), "kind") {
		t.Fatal(v, e)
	}
	dir, e := os.ReadFile(filepath.Join(home, "cwd"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(string(dir)); !os.IsNotExist(e) {
		t.Fatal("classifier workspace left behind")
	}
	if e = os.WriteFile(filepath.Join(home, "config.toml"), []byte("decision = false\n"), 0600); e != nil {
		t.Fatal(e)
	}
	c, e = LoadConfig(home)
	if e != nil || c.CanDecide() {
		t.Fatal(e)
	}
	if _, e = c.Decide(t.Context(), home, home, "classify"); e == nil {
		t.Fatal("ran despite disabled decision")
	}
}
