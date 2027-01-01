package seat

import "testing"

func TestHigherTierUsesFrozenProvider(t *testing.T) {
	for _, x := range []struct{ level, door, model, effort string }{
		{"日常", "claude", "claude-opus-5-5", "high"},
		{"默认", "claude", "claude-fable-5-2", "high"},
		{"难", "codex", "gpt-6.3-astra", "xhigh"},
		{"默认", "codex", "gpt-6.3-astra", "high"},
		{"日常", "codex", "gpt-6.2-sol", "high"},
		{"日常", "agy", "gemini-4-neon-xhigh", "xhigh"},
	} {
		dev, review, err := (Config{}).Pair(x.level, x.door)
		up := dev.Stronger()
		if err != nil || dev.AtTop() || !up.AtTop() || up.Door != x.door || up.Model != x.model || up.Effort != x.effort || up.Door == review.Door || dev.Command[0] != up.Command[0] {
			t.Fatal(x, dev, up, err)
		}
	}
	dev, _, e := (Config{Models: map[string]string{"claude-fable-5-2": "claude-opus-5-5"}}).Pair("默认", "")
	if e != nil || !dev.AtTop() {
		t.Fatal(dev, e)
	}
}
