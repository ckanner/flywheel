package exercise

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

func (r Report) CheckScript(s Script) error {
	if strings.TrimSpace(s.Blocked) != "" {
		return fmt.Errorf("未做实机验收，操作方无法继续 %s", s.Blocked)
	}
	if len(s.Moves) != len(r.Steps) || len(s.Moves) == 0 || len(s.Moves) > 128 {
		return errors.New("操作必须逐项覆盖")
	}
	for i, m := range s.Moves {
		if m.ID != r.Steps[i].ID || len(m.Body) > 64<<10 || len(m.Path) > 8192 || len(m.Args) > 128 || len(task.JSON(m)) > 128<<10 {
			return fmt.Errorf("操作 %d 标识不符或过长", i+1)
		}
		switch r.Mode {
		case "http":
			u, e := url.ParseRequestURI(m.Path)
			if e != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(m.Path, "/") || strings.HasPrefix(u.Path, "//") || strings.ContainsAny(u.Path, "\\\r\n\x00") || strings.Contains(m.Path, "#") || len(m.Args) != 0 || !slices.Contains([]string{"GET", "POST", "DELETE", "PUT", "PATCH", "HEAD"}, m.Method) {
				return fmt.Errorf("%s 只能操作本次应用的相对地址", m.ID)
			}
		case "cli":
			if m.Method != "" || m.Path != "" || slices.ContainsFunc(m.Args, func(a string) bool { return strings.ContainsRune(a, 0) }) {
				return fmt.Errorf("%s 只能给批准的命令传入数据", m.ID)
			}
		default:
			return errors.New("界面不能用命令代替")
		}
	}
	return nil
}

type Lab struct {
	evidence.Lab
	Peers       map[string]string
	App         agreement.Application
	Source, Out string
}
type workspace struct {
	Lab
	work, cache, profile, origin, port string
	client                             *http.Client
	manual                             bool
}

func snapshot(dir string) (string, error) {
	h := sha256.New()
	e := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %v %d\n", rel, st.Mode(), st.Size())
		switch {
		case d.IsDir():
			return nil
		case d.Type()&os.ModeSymlink != 0:
			v, err := os.Readlink(path)
			if err == nil {
				fmt.Fprintf(h, "%q\n", v)
			}
			if !filepath.IsLocal(filepath.Join(filepath.Dir(rel), v)) || filepath.IsAbs(v) {
				return errors.New("验收链接超出副本")
			}
			return err
		case st.Mode().IsRegular():
			f, e := os.Open(path)
			if e != nil {
				return e
			}
			defer f.Close()
			n, e := io.Copy(h, f)
			if e == nil && n != st.Size() {
				return errors.New("应用代码发生变化")
			}
			return e
		}
		return errors.New("应用副本含特殊文件")
	})
	return fmt.Sprintf("%x", h.Sum(nil)), e
}

func (l Lab) prepare(r *Report) (*workspace, func() error, error) {
	if !filepath.IsAbs(l.Source) || !filepath.IsAbs(l.Out) || !filepath.IsAbs(l.User) || !filepath.IsAbs(l.Home) || !filepath.IsAbs(l.Dir) || !r.Independent() {
		return nil, nil, errors.New("缺少隔离目录或独立判读人")
	}
	compare := slices.ContainsFunc(r.Steps, func(s Step) bool { return s.Compare })
	if e := l.App.Validate(compare); e != nil {
		return nil, nil, e
	}
	if l.App.Interface(compare) != r.Mode || len(r.Observations) > 0 || len(r.Marks) > 0 {
		return nil, nil, errors.New("验收设置与本轮约定不符")
	}
	return l.isolate()
}

func (l Lab) isolate() (*workspace, func() error, error) {
	if !filepath.IsAbs(l.Source) || !filepath.IsAbs(l.Out) || !filepath.IsAbs(l.User) || !filepath.IsAbs(l.Home) || !filepath.IsAbs(l.Dir) {
		return nil, nil, errors.New("缺少隔离目录")
	}
	if !l.App.Isolated {
		return nil, nil, errors.New("没做实机验收，尚未确认使用隔离数据和测试接收端")
	}
	root, e := os.MkdirTemp(l.Dir, "exercise-")
	if e != nil {
		return nil, nil, e
	}
	w := &workspace{Lab: l, work: root + "/tree", cache: root + "/cache"}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(root)
		}
	}()
	if e = os.Mkdir(w.cache, 0700); e != nil {
		return nil, nil, e
	}
	skip := func(p string) bool { return strings.EqualFold(p, ".fw") || sandbox.Protected(p) }
	if e = sandbox.CopyTree(l.Source, w.work, skip); e != nil {
		return nil, nil, e
	}
	for alias, dir := range l.Peers {
		if !filepath.IsLocal(alias) || filepath.Base(alias) != alias || alias == "." || !filepath.IsAbs(dir) {
			return nil, nil, errors.New("联调副本路径不正确")
		}
		if e = sandbox.CopyTree(dir, filepath.Join(w.work, ".fw/peers", alias), skip); e != nil {
			return nil, nil, e
		}
	}
	hidden := append(sandbox.Private(l.User, l.Home), l.Hidden...)
	w.profile, e = sandbox.Profile(w.work, w.cache, hidden, false)
	if e != nil {
		return nil, nil, e
	}
	// No egress for the application, including to unrelated local services.
	w.profile += "\n(deny network*)\n"
	old, e := snapshot(w.work)
	if e != nil {
		return nil, nil, e
	}
	if e = os.Mkdir(l.Out, 0700); e != nil {
		return nil, nil, e
	}
	ok = true
	return w, func() error {
		defer os.RemoveAll(root)
		now, err := snapshot(w.work)
		if err != nil || now != old {
			return errors.New("验收前后应用代码不一致")
		}
		return nil
	}, nil
}
func (w *workspace) argv(start string, args ...string) []string {
	return append([]string{"/usr/bin/sandbox-exec", "-p", w.profile, "/bin/sh", "-c", start, "fw-app"}, args...)
}
func (w *workspace) environment() []string {
	return append(sandbox.Environment(w.cache), "PYTHONDONTWRITEBYTECODE=1", "PORT="+w.port)
}

func (l Lab) Use(ctx context.Context, r *Report, s Script) (err error) {
	if e := r.CheckScript(s); e != nil {
		return e
	}
	w, close, e := l.prepare(r)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, close()) }()
	if r.Mode == "http" {
		return w.serve(ctx, func(addr string, owns func() bool) error {
			for _, m := range s.Moves {
				if !owns() {
					return errors.New("验收端口已不属于本次应用")
				}
				status, b, err := w.send(ctx, m)
				if err != nil {
					return err
				}
				if !owns() {
					return errors.New("验收期间应用已退出或被替换")
				}
				if err = r.collect(l.Out, m.Method+" "+m.Path+" "+m.Body, "", status, b); err != nil {
					return err
				}
			}
			return nil
		})
	}
	for _, m := range s.Moves {
		step, cancel := context.WithTimeout(ctx, 60*time.Second)
		// Arguments go through positional shell parameters, never concatenated.
		argv := w.argv(w.App.Start+` "$@"`, m.Args...)
		code, data, e := evidence.Capture(step, w.work, w.environment(), argv, []byte(m.Body), Limit)
		cancel()
		if e != nil {
			return e
		}
		if e = r.collect(l.Out, w.App.Start+" "+string(task.JSON(m.Args))+" stdin="+strconv.Quote(m.Body), "", code, data); e != nil {
			return e
		}
	}
	return nil
}

func (w *workspace) send(ctx context.Context, m Move) (int, []byte, error) {
	req, e := http.NewRequestWithContext(ctx, m.Method, w.origin+m.Path, strings.NewReader(m.Body))
	if e != nil {
		return 0, nil, e
	}
	if m.Body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, e := w.client.Do(req)
	if e != nil {
		return 0, nil, e
	}
	defer resp.Body.Close()
	data, e := io.ReadAll(io.LimitReader(resp.Body, Limit+1))
	if e != nil {
		return 0, nil, e
	}
	if len(data) > Limit {
		return 0, nil, errors.New("应用响应超过 8 MiB")
	}
	return resp.StatusCode, data, nil
}

// Darwin lsof can include a file-descriptor record even with -Fp.
func listenerPID(out string) (int, error) {
	fields := strings.Fields(out)
	if (len(fields) != 1 && len(fields) != 2) || !strings.HasPrefix(fields[0], "p") {
		return 0, errors.New("监听进程不唯一")
	}
	if len(fields) == 2 {
		if !strings.HasPrefix(fields[1], "f") {
			return 0, errors.New("监听项不明")
		}
		if _, err := strconv.ParseUint(fields[1][1:], 10, 31); err != nil {
			return 0, err
		}
	}
	return strconv.Atoi(fields[0][1:])
}

// Refuse an unrelated service that won the race for the chosen port. No
// request, including readiness, is sent until the registered process or a
// descendant owns the only listening socket.
func ownsListener(ctx context.Context, owner task.Record, port string) bool {
	if !owner.Alive() {
		return false
	}
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(check, "/usr/sbin/lsof", "-nP", "-a", "-iTCP:"+port, "-sTCP:LISTEN", "-Fp")
	out, e := cmd.Output()
	pid, e2 := listenerPID(string(out))
	if e != nil || e2 != nil {
		return false
	}
	for i := 0; i < 32 && pid > 1; i++ {
		if pid == owner.PID {
			return owner.Alive()
		}
		p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
		if err != nil || p == nil {
			return false
		}
		pid = int(p.Eproc.Ppid)
	}
	return false
}

func (w *workspace) serve(ctx context.Context, visit func(string, func() bool) error) (result error) {
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	addr := listener.Addr().String()
	w.origin, w.port = "http://"+addr, strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	if err := listener.Close(); err != nil {
		return err
	}
	w.profile += fmt.Sprintf("(allow network-bind (local ip \"localhost:%s\"))\n(allow network-inbound (local ip \"localhost:%s\"))\n", w.port, w.port)
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10,
		DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
			if target != addr {
				return nil, errors.New("禁止连接应用以外的地址")
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
		}}
	defer tr.CloseIdleConnections()
	w.client = &http.Client{Timeout: 10 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	argv := w.argv("exec " + w.App.Start)
	var owner task.Record
	if w.manual {
		var stop func() error
		owner, stop, e = task.ServePreview(ctx, argv[0], argv[1:], func(c *exec.Cmd) { c.Env, c.Dir = w.environment(), w.work })
		if e != nil {
			return e
		}
		defer func() { result = errors.Join(result, stop()) }()
	} else {
		// The automated trial belongs to the stage's registered process group.
		c := exec.Command(argv[0], argv[1:]...)
		c.Env, c.Dir = w.environment(), w.work
		if e = c.Start(); e != nil {
			return e
		}
		owner = task.Lookup(c.Process.Pid)
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		defer func() {
			if owner.Alive() {
				_ = c.Process.Kill()
			}
			<-done
		}()
	}
	owns := func() bool { return ownsListener(ctx, owner, w.port) }
	ready := strings.TrimPrefix(strings.ReplaceAll(w.App.Ready, "$PORT", w.port), w.origin)
	until, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for {
		if !owner.Alive() {
			return errors.New("验收应用在就绪前退出")
		}
		if owns() {
			code, _, err := w.send(until, Move{Method: "GET", Path: ready})
			if err == nil && code >= 200 && code < 300 {
				return visit(w.origin, owns)
			}
		}
		select {
		case <-until.Done():
			return fmt.Errorf("应用未在本机就绪 %w", until.Err())
		case <-time.After(120 * time.Millisecond):
		}
	}
}
