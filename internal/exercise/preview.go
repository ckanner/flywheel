package exercise

import (
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"html/template"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// Preview is for a person. It cannot produce an operation record or approve
// anything. Render only escaped text and revalidated PNG/JPEG assets.
type Preview struct {
	Title, Code, Directory, Command string
	Entry                           string
	Assets                          map[string][]byte
	Checks                          []string
	Pictures                        []Picture
}
type Picture struct {
	Caption string
	Data    []byte
}

//go:embed preview.html
var previewHTML string
var previewPage = template.Must(template.New("preview").Parse(previewHTML))

func (p Preview) display(ctx context.Context, w *workspace, ready func() bool, publish func(string) error) error {
	path := "/" + rand.Text()
	view := struct {
		Preview
		Path, Guest string
	}{p, path, ""}
	files := map[string][]byte{}
	for i, im := range p.Pictures {
		if !Image(im.Data) {
			return errors.New("预览图片无效")
		}
		files[path+"/"+task.Num(i)] = im.Data
	}
	if p.Entry != "" && (len(p.Assets[p.Entry]) == 0 || !strings.HasSuffix(p.Entry, ".html")) {
		return errors.New("缺少稿件入口")
	}
	var host string
	handle := http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.Method != "GET" || r.URL.IsAbs() || r.URL.RawQuery != "" || !ready() {
			http.NotFound(out, r)
			return
		}
		out.Header().Set("X-Content-Type-Options", "nosniff")
		out.Header().Set("Referrer-Policy", "no-referrer")
		out.Header().Set("Cache-Control", "no-store")
		out.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		if name, ok := strings.CutPrefix(r.URL.Path, path+"/mock/"); ok {
			data := p.Assets[name]
			media := map[string]string{".css": "text/css", ".html": "text/html; charset=utf-8", ".js": "application/javascript", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".svg": "image/svg+xml", ".woff2": "font/woff2"}[strings.ToLower(filepath.Ext(name))]
			if filepath.Base(name) != name || media == "" || len(data) == 0 || p.Entry == "" {
				http.NotFound(out, r)
				return
			}
			// Keep even a directly opened mockup in an opaque origin.
			out.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; frame-ancestors 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; font-src 'self'; form-action 'none'; base-uri 'none'")
			out.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
			out.Header().Set("Access-Control-Allow-Origin", "null")
			out.Header().Set("Content-Type", media)
			_, _ = out.Write(data)
			return
		}
		if data, ok := files[r.URL.Path]; ok {
			out.Header().Set("Content-Type", http.DetectContentType(data))
			_, _ = out.Write(data)
			return
		}
		if r.URL.Path != path {
			http.NotFound(out, r)
			return
		}
		csp := "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; img-src 'self'; style-src 'unsafe-inline'; form-action 'none'"
		if view.Guest != "" || p.Entry != "" {
			csp += "; frame-src 'self' " + view.Guest
		}
		out.Header().Set("Content-Security-Policy", csp)
		out.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = previewPage.Execute(out, view)
	})
	server, l, e := localServer(handle)
	if e != nil {
		return e
	}
	defer l.Close()
	host = l.Addr().String()
	address := "http://" + host
	failed := make(chan error, 2)
	if w != nil {
		b := &receiver{ready: ready, address: address}
		app, p, e := localServer(w.viewer(b))
		if e != nil {
			return e
		}
		view.Guest = "http://" + p.Addr().String()
		b.guest = view.Guest
		go func() { failed <- app.Serve(p) }()
		defer drain(app)
	}
	go func() { failed <- server.Serve(l) }()
	defer drain(server)
	if !ready() {
		return errors.New("应用停止，不能打开预览")
	}
	if err := publish(address + path); err != nil {
		return err
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-failed:
			return err
		case <-tick.C:
			if !ready() {
				return errors.New("预览应用已关闭")
			}
		}
	}
}

// Show serves a temporary read-only gallery. A live application is launched
// only on a checked copy and only when the caller supplies the isolated lab.
func (p Preview) Show(ctx context.Context, l *Lab, publish func(string) error) (err error) {
	if e := ctx.Err(); e != nil {
		return e
	}
	if l == nil {
		return p.display(ctx, nil, func() bool { return true }, publish)
	}
	if err = l.App.Validate(false); err != nil {
		return err
	}
	mode := l.App.Interface(false)
	if mode == "cli" {
		return errors.New("命令行项目请按说明运行")
	}
	w, close, err := l.isolate()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, close()) }()
	w.manual = true
	p.Directory = w.work
	p.Command = l.App.Start
	if mode == "desktop" {
		argv := w.argv("exec " + l.App.Start)
		owner, stop, e := task.ServePreview(ctx, argv[0], argv[1:], func(c *exec.Cmd) { c.Dir, c.Env = w.work, w.environment() })
		if e != nil {
			return e
		}
		defer func() { err = errors.Join(err, stop()) }()
		return p.display(ctx, nil, owner.Alive, publish)
	}
	return w.serve(ctx, func(_ string, alive func() bool) error {
		p.Command = strings.ReplaceAll(l.App.Start, "$PORT", w.port)
		return p.display(ctx, w, alive, publish)
	})
}
