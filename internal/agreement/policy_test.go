package agreement

import (
	"slices"
	"strings"
	"testing"
)

func TestUnattendedAndBounds(t *testing.T) {
	p, _ := Parse(examplePage)
	pro := Project{Check: map[string]Command{"tests": {Run: "go test -v ./..."}, "vet": {Run: "go vet ./..."}}}
	pro.Paths.Risky = []string{"deployment/**"}
	pro.Paths.Protected = []string{"tests/private/**"}
	yes := Permission{true, true, true}
	if !p.CanStart(pro, yes) {
		t.Fatal(p.CheckProject(pro))
	}
	for _, r := range []Permission{{false, true, true}, {true, false, true}, {true, true, false}} {
		if p.CanStart(pro, r) {
			t.Fatal(r)
		}
	}
	pro.Paths.Risky = []string{"src/auth/*"}
	if p.CanStart(pro, yes) || p.CheckProject(pro) == nil {
		t.Fatal("risk was ignored")
	}
	p.Size = "中"
	files := []string{"src/shipping.go", "nested/.git/config", "tests/private/f", "tests/ok", "src/auth/login", "../bad", "other", "xsrc/go", ".fw/task.md"}
	b := p.Bounds(pro, files, true)
	if !slices.Equal(b.Return, []string{"../bad", ".fw/task.md", "nested/.git/config", "tests/private/f"}) || strings.Join(b.Approve, ",") != "other,src/auth/login,xsrc/go" {
		t.Fatal(b)
	}
	p.Protected = []string{"tests/private/f"}
	if !p.Bounds(pro, files, false).HighEffort || p.CheckProject(pro) != nil {
		t.Fatal("specific allowance lost")
	}
	pro.Check["tests"] = Command{Run: "go test"}
	if p.CheckProject(pro) == nil {
		t.Fatal("partial command match")
	}
}
