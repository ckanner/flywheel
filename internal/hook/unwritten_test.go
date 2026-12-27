package hook

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ckanner/flywheel/internal/gate"
	"github.com/ckanner/flywheel/internal/task"
)

func TestAbsentFirstClaudeTranscript(t *testing.T) {
	id := "e67fad78-b1ca-4e42-a418-72b957c580f7"
	path := filepath.Join(t.TempDir(), id+".jsonl")
	makeState := func() *task.State {
		return &task.State{Thread: id, Transcript: path, Usage: &task.Usage{Turns: 1}, Gate: gate.New(1), Chats: map[string]task.Cursor{path: {Path: path}}}
	}
	s := makeState()
	if !unwritten(s) {
		t.Fatal("first hook cannot be recovered")
	}
	for _, alter := range []func(*task.State){
		func(s *task.State) { s.ObservedChat = true },
		func(s *task.State) { s.Rounds = 1 },
		func(s *task.State) { s.Gate.Launch++ },
		func(s *task.State) { s.Usage.Turns++ },
		func(s *task.State) { s.Thread = "another" },
		func(s *task.State) { s.Chats[path] = task.Cursor{Path: path, Offset: 1} },
		func(s *task.State) { s.Chats[path] = task.Cursor{Path: path, ResetGen: "former"} },
	} {
		s := makeState()
		alter(s)
		if unwritten(s) {
			t.Fatal("started over despite earlier transcript or changed session")
		}
	}
	task.Must(os.WriteFile(path, nil, 0600))
	if unwritten(s) {
		t.Fatal("existing empty file is ambiguous")
	}
}
