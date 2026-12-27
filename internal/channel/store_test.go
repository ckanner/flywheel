package channel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func stream(t *testing.T) (string, *Store) {
	home := t.TempDir()
	s, e := Open(home, "hub")
	check(t, e)
	return home, s
}
func event(boot, id string, n int64) Frame {
	return Frame{Type: Issue, Boot: boot, ID: "https://github.com/example/project/issues/6", Identity: id, Seq: n, Payload: task.JSON(map[string]any{"url": "issue"})}
}
func hello(s *Store, boot string) error {
	return s.Receive(task.JSON(Frame{Boot: boot, Type: "hello"}))
}
func TestReceiveBeforeAcknowledgement(t *testing.T) {
	home, s := stream(t)
	msg := event("one", "a", 1)
	if s.Receive(task.JSON(msg)) == nil {
		t.Fatal("event before hello")
	}
	check(t, hello(s, "one"))
	died := errors.New("power lost")
	s.beforeCursor = func() error { return died }
	if e := s.Receive(task.JSON(msg)); !errors.Is(e, died) {
		t.Fatal(e)
	}
	_, e := os.Stat(filepath.Join(s.root, "events", msg.key()+".json"))
	check(t, e)
	s, e = Open(home, "hub")
	check(t, e)
	if p, _ := s.Position(); p.Seq != 0 {
		t.Fatal("acked a partial write")
	}
	check(t, s.Receive(task.JSON(msg)))
	check(t, s.Receive(task.JSON(msg)))
	check(t, s.Receive(task.JSON(event("one", "b", 4))))
	if c, _ := s.Position(); c.Seq != 4 || c.Missing != 2 {
		t.Fatal(c)
	}
	check(t, hello(s, "two"))
	if e := s.Receive(task.JSON(event("one", "foreign", 5))); e == nil {
		t.Fatal("wrong epoch")
	}
	check(t, s.Receive(task.JSON(event("two", "b", 1))))
	check(t, s.Receive(task.JSON(event("two", "c", 2))))
	if v, e := s.Status(); e != nil || v.Received != 3 || v.Pending != 3 || v.Cursor.Boot != "two" || v.Cursor.Seq != 2 {
		t.Fatal(v, e)
	}
	v, e := s.snapshot()
	check(t, e)
	var ids []string
	for _, p := range v.Queue {
		f, e := s.frame(p)
		check(t, e)
		ids = append(ids, f.Identity)
	}
	if !slices.Equal(ids, []string{"a", "b", "c"}) {
		t.Fatal(ids)
	}
	old := v.Queue[0]
	check(t, os.WriteFile(filepath.Join(s.root, "events", old.Key+".json"), task.JSON(event("two", "a", 2)), 0600))
	if _, e = s.frame(old); e == nil {
		t.Fatal("unverified payload")
	}
	if err := os.WriteFile(filepath.Join(s.root, "index.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e = Open(home, "hub"); e == nil {
		t.Fatal("lost cursor was silently reset")
	}
}

type streamStub struct {
	t      *testing.T
	frames []Frame
	want   Cursor
}

func (x streamStub) Stream(ctx context.Context, b string, seq int64, receive func([]byte) error) error {
	if x.want.Boot != b || x.want.Seq != seq {
		x.t.Fatalf("resumed %s %d", b, seq)
	}
	for _, f := range x.frames {
		if e := receive(task.JSON(f)); e != nil {
			return e
		}
	}
	return nil
}
func TestConnectionMustResumeFromDurableSequence(t *testing.T) {
	_, s := stream(t)
	d := Driver{Store: s}
	a := Frame{Type: "hello", Boot: "epoch"}
	check(t, d.Connect(t.Context(), streamStub{t, []Frame{a, event(a.Boot, "e", 1)}, Cursor{}}))
	want := Cursor{Boot: a.Boot, Seq: 1}
	if d.Connect(t.Context(), streamStub{t, []Frame{event(a.Boot, "e", 2)}, want}) == nil {
		t.Fatal("no hello on reconnect")
	}
	check(t, d.Connect(t.Context(), streamStub{t, []Frame{a, event(a.Boot, "e", 1), event(a.Boot, "f", 2)}, want}))
	x, e := s.Status()
	check(t, e)
	if x.Received != 2 || x.Cursor.Seq != 2 {
		t.Fatal(x)
	}
}
func TestOneChatDeliveryAcrossConcurrentReceivers(t *testing.T) {
	s, e := Open(t.TempDir(), "lark")
	check(t, e)
	f := Frame{Type: Chat, ID: "chat", Chat: "chat", Root: "thread", Actor: "person", Identity: "m", Payload: task.JSON("hello")}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if e := s.ReceiveChat(f); e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if v, e := s.Status(); e != nil || v.Received != 1 || v.Pending != 1 {
		t.Fatal(v, e)
	}
}
