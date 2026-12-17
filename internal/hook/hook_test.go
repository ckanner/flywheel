package hook

import (
	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
	"strings"
	"testing"
)

func TestRewrite(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("judge", "T1")
	s := task.New()
	s.Gate.Step(gate.Seen{Session: "idle"})
	l := s.Gate.Letter
	Mail(s, l)
	if !strings.Contains(s.Mail[l.ID], "- start 1：") {
		t.Fatal(s.Mail)
	}
	l.State = "void"
	Mail(s, l)
	if !strings.Contains(s.Mail[l.ID], "作废") || strings.Contains(s.Mail[l.ID], "要办的") {
		t.Fatal(s.Mail)
	}
}
func TestWhitelist(t *testing.T) {
	t.Setenv("AWS_PROFILE", "secret")
	t.Setenv("OSC7577_TOKEN", "secret")
	t.Setenv("REX_SERVER", "secret")
	for _, kv := range env("dev", 1) {
		if strings.HasSuffix(kv, "=secret") {
			t.Fatal("泄漏环境变量")
		}
	}
}
