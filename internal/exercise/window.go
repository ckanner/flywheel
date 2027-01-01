package exercise

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/task"
)

//go:embed window.html
var windowHTML string

// Window is a hand-off to the official Codex desktop client. The address is
// short lived and local. It must never be posted in an event or a notification.
type Window struct {
	Address, Candidate, Mode string
	Owner                    task.Record
}

type Shot struct {
	ID, Action, Seen, Picture, Source string
}

type state struct {
	Index, Count          int
	ID, Expected, Do, Tag string
}

type receiver struct {
	mu                        sync.Mutex
	address, path, guest, out string
	ready                     func() bool
	started                   atomic.Bool
	report                    *Report
	done                      chan error
	cursor                    state
}

func (b *receiver) advance() {
	i := len(b.report.Observations)
	b.cursor = state{Index: i + 1, Count: len(b.report.Steps)}
	if i < len(b.report.Steps) {
		s := b.report.Steps[i]
		b.cursor.ID, b.cursor.Expected, b.cursor.Do = s.ID, s.Expected, s.Do
		if len(b.report.Directions) == b.cursor.Count {
			b.cursor.Do += " · " + b.report.Directions[i]
		}
		b.cursor.Tag = rand.Text()[:8]
	}
}

// A changing strip in the frame binds a full screenshot to this step. Rely
// only on high contrast, so browser scaling and JPEG compression are harmless.
// It prevents accidental reuse. It is not proof of a particular account.
func matchingStrip(data []byte, tag string) bool {
	if len(tag) != 8 {
		return false
	}
	img, _, e := image.Decode(bytes.NewReader(data))
	if e != nil {
		return false
	}
	bounds := img.Bounds()
	if bounds.Dx() < 240 || bounds.Dy() < 120 {
		return false
	}
	for i := 0; i < 32; i++ {
		x := (2*i + 1) * bounds.Dx() / 64
		red, green, blue, _ := img.At(x, 4).RGBA()
		v := (red + green + blue) / 3
		light := tag[i/4]&(1<<uint(i%4)) != 0
		if light && v < 0xaaaa || !light && v > 0x6666 {
			return false
		}
	}
	return true
}

func (b *receiver) receive(s Shot) error {
	if s.ID == "" || b.cursor.ID != s.ID || s.Source != "codex-desktop" ||
		strings.TrimSpace(s.Action) == "" || strings.TrimSpace(s.Seen) == "" ||
		!utf8.ValidString(s.Seen+s.Action) || len(s.Action) > 8192 || len(s.Seen) > 8192 {
		return errors.New("需要当前步骤编号、桌面端操作和实际看到的结果")
	}
	if !b.started.Load() || !b.ready() {
		return errors.New("尚未访问本次应用，或应用已退出")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(s.Picture)
	if err != nil || len(data) > Limit || !Image(data) {
		return errors.New("截图不是有效的 JPEG 或 PNG，或超过 8 MiB")
	}
	if b.report.Mode == "browser" && !matchingStrip(data, b.cursor.Tag) {
		return errors.New("请在当前步骤重新截取整个标签页，保留上方的进度条")
	}
	format := "jpeg"
	if bytes.HasPrefix(data, []byte("\x89PNG")) {
		format = "png"
	}
	if prev := b.report.Format; prev != "" && prev != format {
		return errors.New("截图格式发生改变")
	}
	b.report.Format = format
	if !b.ready() {
		return errors.New("收图时应用已退出或被替换")
	}
	if err = b.report.collect(b.out, s.Action, s.Seen, 0, data); err != nil {
		return err
	}
	b.advance()
	return nil
}

func (b *receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != strings.TrimPrefix(b.address, "http://") || r.URL.Path != b.path || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cursor.ID == "" {
		http.Error(w, "本次验收已结束", 410)
		return
	}
	switch r.Method {
	case http.MethodGet:
		nonce := rand.Text()
		guest := b.guest
		if guest == "" {
			guest = "'none'"
		}
		w.Header().Set("Content-Security-Policy", fmt.Sprintf("default-src 'none'; base-uri 'none'; form-action 'none'; object-src 'none'; frame-ancestors 'none'; frame-src %s; connect-src 'self'; style-src 'unsafe-inline'; script-src 'nonce-%s'", guest, nonce))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		page := strings.ReplaceAll(windowHTML, "NONCE", nonce)
		page = strings.ReplaceAll(page, "GUEST", b.guest)
		page = strings.ReplaceAll(page, "STATE", string(task.JSON(b.cursor)))
		_, _ = io.WriteString(w, page)
	case http.MethodPost:
		if r.Header.Get("Origin") != b.address || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("X-Flywheel-Step") != b.cursor.Tag {
			http.Error(w, "步骤或窗口已经变化", 409)
			return
		}
		var s Shot
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 12<<20))
		if err != nil || task.DecodeInput(data, &s) != nil {
			http.Error(w, "请提交一份完整的桌面端记录", 400)
			return
		}
		if err = b.receive(s); err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(b.cursor)
		if b.cursor.ID == "" {
			b.done <- nil
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func localServer(h http.Handler) (*http.Server, net.Listener, error) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, nil, e
	}
	return &http.Server{Handler: h, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 32 << 10}, l, nil
}
func drain(s *http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if s.Shutdown(ctx) != nil {
		_ = s.Close()
	}
}

// The only accessible backend is the live process owned by this stage. No
// cookies, credentials, redirect locations, or browser headers cross over.
func (w *workspace) viewer(b *receiver) http.HandlerFunc {
	return func(out http.ResponseWriter, q *http.Request) {
		if q.Host != strings.TrimPrefix(b.guest, "http://") || q.URL.IsAbs() || !strings.HasPrefix(q.URL.Path, "/") ||
			strings.HasPrefix(q.URL.Path, "//") || strings.ContainsAny(q.URL.Path, "\\\x00\r\n") || !b.ready() {
			http.Error(out, "应用不可用", 403)
			return
		}
		if !slices.Contains([]string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}, q.Method) {
			out.WriteHeader(405)
			return
		}
		out.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; font-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors "+b.address)
		out.Header().Set("Cache-Control", "no-store")
		out.Header().Set("Referrer-Policy", "no-referrer")
		out.Header().Set("X-Content-Type-Options", "nosniff")
		out.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), clipboard-read=(), clipboard-write=()")
		if q.Header.Get("Origin") == "null" {
			out.Header().Set("Access-Control-Allow-Origin", "null")
			out.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			out.Header().Set("Access-Control-Allow-Methods", "GET,HEAD,POST,PUT,PATCH,DELETE")
		}
		if q.Method == "OPTIONS" {
			out.WriteHeader(204)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(out, q.Body, Limit))
		if err != nil {
			out.WriteHeader(413)
			return
		}
		next, err := http.NewRequestWithContext(q.Context(), q.Method, w.origin+q.URL.RequestURI(), bytes.NewReader(body))
		if err != nil {
			out.WriteHeader(400)
			return
		}
		next.Header.Set("Content-Type", q.Header.Get("Content-Type"))
		res, err := w.client.Do(next)
		if err != nil {
			out.WriteHeader(502)
			return
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, Limit+1))
		if err != nil || len(data) > Limit || res.StatusCode >= 300 && res.StatusCode < 400 || !b.ready() {
			out.WriteHeader(502)
			return
		}
		if q.Method == "GET" && res.StatusCode >= 200 && res.StatusCode < 300 && strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
			b.started.Store(true)
		}
		out.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		out.WriteHeader(res.StatusCode)
		_, _ = out.Write(data)
	}
}

func (w *workspace) receive(ctx context.Context, r *Report, alive func() bool, publish func(Window) error) error {
	b := &receiver{report: r, out: w.Out, ready: alive, path: "/" + rand.Text(), done: make(chan error, 2)}
	b.advance()
	s, l, e := localServer(b)
	if e != nil {
		return e
	}
	defer l.Close()
	b.address = "http://" + l.Addr().String()
	if r.Mode == "browser" {
		v, p, e := localServer(w.viewer(b))
		if e != nil {
			return e
		}
		b.guest = "http://" + p.Addr().String()
		go func() {
			if err := v.Serve(p); !errors.Is(err, http.ErrServerClosed) {
				b.done <- err
			}
		}()
		defer drain(v)
	} else {
		b.started.Store(true)
	}
	go func() {
		if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
			b.done <- err
		}
	}()
	defer func() { drain(s); b.mu.Lock(); b.cursor = state{}; b.mu.Unlock() }()
	if e = publish(Window{b.address + b.path, r.Candidate, r.Mode, task.SelfRecord()}); e != nil {
		return e
	}
	select {
	case <-ctx.Done():
		return fmt.Errorf("没做完实机验收 %w", ctx.Err())
	case e := <-b.done:
		return e
	}
}

func (l Lab) Visual(ctx context.Context, r *Report, publish func(Window) error) (err error) {
	if !r.Visual() || len(r.Steps) == 0 || len(r.Steps) > 128 || publish == nil {
		return errors.New("缺少桌面操作或验收入口")
	}
	w, close, e := l.prepare(r)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, close()) }()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	if r.Mode == "browser" {
		return w.serve(ctx, func(_ string, owns func() bool) error { return w.receive(ctx, r, owns, publish) })
	}
	args := w.argv("exec " + l.App.Start)
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	c.Env, c.Dir = w.environment(), w.work
	if e = c.Start(); e != nil {
		return e
	}
	owner := task.Lookup(c.Process.Pid)
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	defer func() {
		if owner.Alive() {
			_ = c.Process.Kill()
		}
		<-done
	}()
	return w.receive(ctx, r, owner.Alive, publish)
}
