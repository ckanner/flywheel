package evidence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/task"
)

const OutputLimit = 8 << 20

type bounded struct {
	bytes.Buffer
	limit int
	lost  bool
}

func (b *bounded) Write(p []byte) (int, error) {
	n := min(len(p), max(b.limit-b.Len(), 0))
	if n != len(p) {
		b.lost = true
	}
	b.Buffer.Write(p[:n])
	return len(p), nil
}
func (b *bounded) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{b}, r)
}

type Result struct {
	Exit   int
	Output string
	Tests  Tests
	Metric *float64 `json:",omitempty"`
	Grade  *Grade   `json:",omitempty"`
	Missed []string `json:",omitempty"`
}

func (r Result) Passed() bool {
	if r.Exit != 0 {
		return false
	}
	if r.Grade != nil {
		// Individual misses are recorded, but the agreement sets a total
		// and mandatory cases. A miss does not invalidate the measurement.
		return r.Metric != nil && len(r.Tests) == len(r.Grade.Visible)
	}
	for _, test := range r.Tests {
		if test.Outcome == Failed || test.Outcome == Ambiguous {
			return false
		}
	}
	return true
}

type Lab struct {
	Dir, User, Home string
	Hidden          []string
}

// ErrReplaced indicates that two regular files were observed at the
// same path. Immutable inputs still fail on the first such observation.
var ErrReplaced = errors.New("在读取时发生变化")

// Read only a bounded regular file, never a pipe, device, or symlink
// outside the candidate. Re-check the open descriptor before reading it.
func Read(tree, name string, limit int64) ([]byte, error) {
	if !fs.ValidPath(name) || name == "." || strings.ContainsRune(name, 0) {
		return nil, fmt.Errorf("非法路径 %q", name)
	}
	root, e := os.OpenRoot(tree)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	st, e := root.Lstat(name)
	if e != nil {
		return nil, e
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("%s 不是大小合规的普通文件", name)
	}
	f, e := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st2, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !st2.Mode().IsRegular() || !os.SameFile(st, st2) {
		if st2.Mode().IsRegular() && st2.Size() <= limit {
			return nil, fmt.Errorf("%s %w", name, ErrReplaced)
		}
		return nil, fmt.Errorf("%s 在读取时发生变化", name)
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e == nil && int64(len(b)) > limit {
		e = fmt.Errorf("%s 超长", name)
	}
	return b, e
}

// Capture stays in the registered job's process group. All writers must
// close their pipes before any bytes can be treated as evidence.
func Capture(ctx context.Context, dir string, env, args []string, stdin []byte, limit int) (int, []byte, error) {
	if len(args) == 0 || args[0] == "" {
		return -1, nil, errors.New("命令为空")
	}
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	var out bounded
	out.limit = limit
	c.Dir, c.Env, c.Stdout, c.Stderr = dir, env, &out, &out
	c.WaitDelay = time.Second
	if stdin != nil {
		c.Stdin = bytes.NewReader(stdin)
	}
	// A stage is already owned by the judge. Standalone sandbox checks
	// need an owner as well, even when their program leaves a child behind.
	if args[0] == "/usr/bin/sandbox-exec" && task.Role != "stage" {
		code, e := task.RunForExit(ctx, args[0], args[1:], func(cmd *exec.Cmd) {
			cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = dir, env, c.Stdin, &out, &out
			cmd.WaitDelay = time.Second
		})
		if e != nil {
			return -1, nil, e
		}
		if out.lost {
			return -1, nil, fmt.Errorf("输出超过 %d 字节，不采用截断结果", limit)
		}
		return code, out.Bytes(), nil
	}
	e := c.Run()
	if ctx.Err() != nil {
		return -1, nil, ctx.Err()
	}
	if out.lost {
		return -1, nil, fmt.Errorf("输出超过 %d 字节，不采用截断结果", limit)
	}
	var exit *exec.ExitError
	if errors.As(e, &exit) && exit.ExitCode() >= 0 {
		return exit.ExitCode(), out.Bytes(), nil
	}
	if e != nil {
		return -1, nil, e
	}
	return 0, out.Bytes(), nil
}

type Prepare func(work string) error

// Run removes any pre-existing report before the command starts. Each run
// receives a distinct copy, including two runs of the same command.
func (l Lab) Run(ctx context.Context, src string, c agreement.Command, prepare Prepare) (Result, error) {
	if t := c.Metric; t != nil && t.Suite != "" {
		seconds := c.Timeout
		if seconds == 0 {
			seconds = 600
		}
		ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
		defer cancel()
		return l.grade(ctx, src, c, prepare)
	}
	return l.run(ctx, src, c, prepare, nil)
}

func (l Lab) run(ctx context.Context, src string, c agreement.Command, prepare Prepare, sample *Sample) (Result, error) {
	var r Result
	if !filepath.IsAbs(l.Dir) || !filepath.IsAbs(l.User) || !filepath.IsAbs(l.Home) || c.Run == "" {
		return r, errors.New("缺少隔离路径或检查命令")
	}
	d, e := os.MkdirTemp(l.Dir, "run-")
	if e != nil {
		return r, e
	}
	defer os.RemoveAll(d)
	work, cache := d+"/tree", d+"/cache"
	if e = os.Mkdir(cache, 0700); e != nil {
		return r, e
	}
	if e = sandbox.CopyTree(src, work, func(name string) bool { return strings.EqualFold(name, ".git") || strings.EqualFold(name, ".fw") }); e != nil {
		return r, e
	}
	if prepare != nil {
		if e = prepare(work); e != nil {
			return r, e
		}
	}
	if c.Report != "" {
		if !agreement.Local(c.Report) {
			return r, fmt.Errorf("报告路径无效 %s", c.Report)
		}
		root, err := os.OpenRoot(work)
		if err != nil {
			return r, err
		}
		err = root.Remove(c.Report)
		root.Close()
		if err != nil && !os.IsNotExist(err) {
			return r, err
		}
	}
	hidden := append(sandbox.Private(l.User, l.Home), l.Hidden...)
	argv, e := sandbox.Command(work, cache, hidden, true, []string{"/bin/sh", "-c", c.Run})
	if e != nil {
		return r, e
	}
	seconds := c.Timeout
	if seconds == 0 {
		seconds = 600
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	var input []byte
	limit := OutputLimit
	if sample != nil {
		input = []byte(sample.Input)
		limit = 64 << 10
	}
	code, data, err := Capture(ctx, work, sandbox.Environment(cache), argv, input, limit)
	if err != nil {
		return r, fmt.Errorf("检查没有完整运行 %w", err)
	}
	r.Exit = code
	if sample != nil {
		if code == 126 || code == 127 {
			return r, errors.New("评分命令不可用")
		}
		r.Output = string(data)
		return r, nil
	}
	r.Output = strings.NewReplacer(work, "<tree>", cache, "<cache>").Replace(string(data))
	if strings.Contains(r.Output, "sandbox-exec:") || code == 126 || code == 127 {
		return r, fmt.Errorf("检查无法启动，退出码 %d", code)
	}
	if c.Report != "" {
		report, e := Read(work, c.Report, OutputLimit)
		if e != nil {
			return r, fmt.Errorf("没有新的测试报告 %w", e)
		}
		r.Tests, e = JUnit(report)
		if e != nil {
			return r, e
		}
	} else {
		r.Tests = OutputTests(r.Output)
	}
	if c.Metric != nil && code == 0 {
		v, e := number(r.Output)
		if e != nil {
			return r, e
		}
		r.Metric = &v
	}
	return r, nil
}
