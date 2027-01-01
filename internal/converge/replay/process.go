package replay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/task"
)

// Historical trial data has two kinds of operations. Copy and git read a
// maintainer-selected archive. Commands from that archive run in Seatbelt.
type cmdOpts struct {
	Cwd           string
	Env           []string
	WallTimeoutMs int64
}
type cmdResult struct {
	ExitCode                   *int
	TimedOut                   bool
	SpawnError, Stdout, Stderr string
}

type stream struct {
	sync.Mutex
	b bytes.Buffer
}

func (s *stream) Write(p []byte) (int, error) { s.Lock(); defer s.Unlock(); return s.b.Write(p) }
func (s *stream) String() string              { s.Lock(); defer s.Unlock(); return s.b.String() }

func runLocal(name string, args []string, o cmdOpts) cmdResult {
	cache, err := os.MkdirTemp("", "fw-replay-cache-")
	if err != nil {
		return cmdResult{SpawnError: err.Error()}
	}
	defer os.RemoveAll(cache)
	switch name {
	case "git":
		args = append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "diff.external="}, args...)
	case "/bin/cp":
	case "/bin/sh":
		cmd, e := sandbox.Command(o.Cwd, cache, sandbox.Private(os.Getenv("HOME"), os.Getenv("FW_HOME")), true, append([]string{name}, args...))
		if e != nil {
			return cmdResult{SpawnError: e.Error()}
		}
		name, args = cmd[0], cmd[1:]
	default:
		return cmdResult{SpawnError: fmt.Sprintf("unsupported replay command %q", name)}
	}
	if o.WallTimeoutMs <= 0 {
		o.WallTimeoutMs = (10 * time.Minute).Milliseconds()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(o.WallTimeoutMs)*time.Millisecond)
	defer cancel()
	var out, diag stream
	_, err = task.Run(ctx, name, args, func(c *exec.Cmd) {
		c.Dir = o.Cwd
		c.Env = append(sandbox.Environment(cache), o.Env...)
		c.Stdout = io.MultiWriter(c.Stdout, &out)
		c.Stderr = io.MultiWriter(c.Stderr, &diag)
	})
	r := cmdResult{Stdout: out.String(), Stderr: diag.String(), TimedOut: ctx.Err() != nil}
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() < 0 || r.TimedOut {
			r.SpawnError = err.Error()
			return r
		}
		code = exit.ExitCode()
	}
	r.ExitCode = &code
	return r
}
