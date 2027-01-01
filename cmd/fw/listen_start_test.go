package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

func TestOnlyOneListenerOpensRex(t *testing.T) {
	t.Setenv("FW_HOME", t.TempDir())
	task.Init("listen", "channels")
	ctx := t.Context()
	var owner *os.File
	refuse := func(context.Context) error { t.Fatal("opened another Rex session"); return nil }
	e := startListener(ctx, func(ctx context.Context) error {
		if startListener(ctx, refuse) == nil {
			t.Fatal("concurrent launcher succeeded")
		}
		var e error
		owner, e = listenerLock("listener.lock", time.Time{})
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	if e := startListener(ctx, refuse); e == nil {
		t.Fatal("duplicate listener started")
	}
	if e := owner.Close(); e != nil {
		t.Fatal(e)
	}
	broken := errors.New("Rex unavailable")
	if e := startListener(ctx, func(context.Context) error { return broken }); !errors.Is(e, broken) {
		t.Fatal(e)
	}
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	if e := startListener(cancelled, func(context.Context) error { cancel(); return nil }); e == nil {
		t.Fatal("reported a launch without a listener")
	}
}
