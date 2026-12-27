package seat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const classifier = `---
name: fw-kind
description: Select one of the available work types. No tools are available.
tools: []
---
Classify the supplied text. Only output the requested one-line JSON object.
`

func (c Config) CanDecide() bool { return c.Decision == nil || *c.Decision }

// This call never enters the checkout and cannot inherit an author session.
// A schema flag would make the client require a response tool.
func (c Config) Decide(ctx context.Context, home, user, prompt string) (Reply, error) {
	if !c.CanDecide() || strings.TrimSpace(prompt) == "" || len(prompt) > 100<<10 {
		return Reply{}, errors.New("无法启动分类")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dir, e := os.MkdirTemp("", "fw-kind-")
	if e != nil {
		return Reply{}, e
	}
	defer os.RemoveAll(dir)
	r := Request{User: user, Home: home, Client: c.Select("agy", "gemini-helium-low", ""), Tree: dir, Dir: dir}
	a := r.base()
	a.Files[filepath.Join(dir, ".agents", "agents", "fw-kind.md")] = []byte(classifier)
	a.Args = append(a.Args, "--no-server", "--disable-slash-commands", "--agent", "fw-kind", "--model", r.Client.Model, "--output-format", "json", "--print-timeout", "30s", "-p", prompt)
	return r.invoke(ctx, a)
}
