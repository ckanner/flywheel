package exercise

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// A synthetic frame exercises the receiver only. It is not acceptance evidence.
func strip(t *testing.T, id string) string {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 640, 320))
	for i := range 32 {
		if id[i/4]&(1<<uint(i%4)) != 0 {
			for x := 20 * i; x < 20*(i+1); x++ {
				for y := range 20 {
					img.SetGray(x, y, color.Gray{Y: 255})
				}
			}
		}
	}
	var b bytes.Buffer
	if e := jpeg.Encode(&b, img, nil); e != nil {
		t.Fatal(e)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}
func TestBrowserStepBindsTheScreenshot(t *testing.T) {
	b := &receiver{address: "http://127.0.0.1:40000", path: "/window", out: t.TempDir(), ready: func() bool { return true }, done: make(chan error, 1),
		report: &Report{Mode: "browser", Steps: []Step{{ID: "A1.1"}, {ID: "A1.2"}}}}
	b.advance()
	tag := b.cursor.Tag
	s := Shot{ID: b.cursor.ID, Source: "codex-desktop", Action: "click", Seen: "ok", Picture: strip(t, tag)}
	post := func(capability string, shot Shot, code int) {
		req := httptest.NewRequest("POST", b.address+b.path, bytes.NewReader(task.JSON(shot)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", b.address)
		req.Header.Set("X-Flywheel-Step", capability)
		rec := httptest.NewRecorder()
		b.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Fatalf("want %d got %d %s", code, rec.Code, rec.Body)
		}
	}
	other := httptest.NewRequest("POST", b.address+b.path, bytes.NewReader(task.JSON(s)))
	other.Header.Set("Content-Type", "application/json")
	other.Header.Set("Origin", "https://example.com")
	other.Header.Set("X-Flywheel-Step", tag)
	denied := httptest.NewRecorder()
	b.ServeHTTP(denied, other)
	if denied.Code != 409 {
		t.Fatalf("cross-origin capture returned %d", denied.Code)
	}
	post("unrelated", s, 409)
	post(tag, s, 422)
	b.started.Store(true)
	post(tag, s, 200)
	post(tag, s, 409)
	s.ID = b.cursor.ID
	post(b.cursor.Tag, s, 422)
	s.Picture = strip(t, b.cursor.Tag)
	post(b.cursor.Tag, s, 200)
	post(b.cursor.Tag, s, 410)
	if len(b.report.Observations) != 2 || b.report.Observations[0].Artifact != "A1.1.jpg" {
		t.Fatal(b.report)
	}
}
func TestBrowserUsesTheRegisteredInstance(t *testing.T) {
	l, r := fixture(t, "browser")
	const page = `from http.server import HTTPServer,BaseHTTPRequestHandler
import os
class App(BaseHTTPRequestHandler):
 def do_GET(self):
  if self.path=="/jump":
   self.send_response(302)
   self.send_header("Location","http://example.com/")
  else:
   self.send_response(200)
   self.send_header("Set-Cookie","test=value")
   self.send_header("Content-Type","text/html")
  self.end_headers()
  self.wfile.write(b"<button>store</button>")
HTTPServer(("127.0.0.1",int(os.environ["PORT"])),App).serve_forever()
`
	l.App.Start = "/usr/bin/python3 -B app.py"
	l.App.Ready = "http://127.0.0.1:$PORT/ready"
	if e := os.WriteFile(l.Source+"/app.py", []byte(page), 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	tr := &http.Transport{Proxy: nil}
	defer tr.CloseIdleConnections()
	c := &http.Client{Transport: tr, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(addr string, code int) string {
		res, e := c.Get(addr)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		data, e := io.ReadAll(res.Body)
		if e != nil || res.StatusCode != code || res.Header.Get("Set-Cookie") != "" || res.Header.Get("Location") != "" || res.Header.Get("Content-Security-Policy") == "" {
			t.Fatal(e, res.StatusCode, res.Header)
		}
		return string(data)
	}
	e := l.Visual(ctx, &r, func(w Window) error {
		if !w.Owner.Alive() || w.Mode != "browser" {
			t.Fatal(w)
		}
		html := get(w.Address, 200)
		guest := regexp.MustCompile(`app='(http://127\.0\.0\.1:[0-9]+)'`).FindStringSubmatch(html)
		step := regexp.MustCompile(`let cursor=(\{.*\})`).FindStringSubmatch(html)
		var state state
		if len(step) != 2 || json.Unmarshal([]byte(step[1]), &state) != nil || state.ID != "A1.1" || len(guest) != 2 {
			t.Fatal("missing first step")
		}
		if !strings.Contains(get(guest[1]+"/", 200), "store") {
			t.Fatal("isolated page missing")
		}
		get(guest[1]+"/jump", 502)
		data := task.JSON(Shot{ID: state.ID, Source: "codex-desktop", Action: "load", Seen: "button", Picture: strip(t, state.Tag)})
		q, e := http.NewRequest("POST", w.Address, bytes.NewReader(data))
		if e != nil {
			return e
		}
		q.Header.Set("Content-Type", "application/json")
		q.Header.Set("Origin", "http://"+q.Host)
		q.Header.Set("X-Flywheel-Step", state.Tag)
		res, e := c.Do(q)
		if e != nil {
			return e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			data, _ := io.ReadAll(res.Body)
			t.Fatalf("unexpected response %d %s", res.StatusCode, data)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	r.Marks = []Mark{{ID: "A1.1", Conclusion: "通过", Quote: "A1.1.jpg", Why: "有按钮"}}
	if e = r.Validate(l.Out); e != nil {
		t.Fatal(e)
	}
}

func TestLocalPreviewCannotApproveOrForwardRedirects(t *testing.T) {
	l, _ := fixture(t, "browser")
	if e := os.WriteFile(l.Source+"/api.py", []byte(service), 0600); e != nil {
		t.Fatal(e)
	}
	l.App.Start = "/usr/bin/python3 -B api.py"
	l.App.Ready = "http://127.0.0.1:$PORT/health"
	data, e := base64.StdEncoding.DecodeString(strip(t, "12345678"))
	if e != nil {
		t.Fatal(e)
	}
	p := Preview{Entry: "mock.html", Assets: map[string][]byte{"mock.html": []byte("mock screen"), "bad.exe": []byte("skip")}, Title: "<script>alert(1)</script>", Pictures: []Picture{{Caption: "<img src=evil>", Data: data}}, Checks: []string{"first item"}}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 3 * time.Second}
	fetch := func(link string, status int) string {
		r, e := client.Get(link)
		if e != nil {
			t.Fatal(e)
		}
		defer r.Body.Close()
		if r.StatusCode != status {
			t.Fatalf("status %d, wanted %d", r.StatusCode, status)
		}
		b, e := io.ReadAll(r.Body)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	opened := ""
	e = p.Show(ctx, &l, func(link string) error {
		opened = link
		raw := fetch(link, 200)
		if strings.Contains(raw, "<script>") || strings.Contains(raw, "<img src=evil>") || !strings.Contains(raw, "first item") || !strings.Contains(raw, "sandbox=\"allow-scripts allow-forms\"") {
			t.Fatal("unescaped content or missing sandbox")
		}
		if fetch(link+"/0", 200) != string(data) {
			t.Fatal("image mismatch")
		}
		if fetch(link+"/mock/mock.html", 200) != "mock screen" {
			t.Fatal("incorrect design")
		}
		fetch(link+"/mock/bad.exe", 404)
		fetch(link+"/mock/other.html", 404)
		fetch(link+"x", 404)
		fetch(link+"?x", 404)
		res, e := client.Post(link, "application/json", strings.NewReader("{}"))
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		if res.StatusCode != 404 {
			t.Fatal("unexpected write")
		}
		matches := regexp.MustCompile(`src="(http://127.0.0.1:[0-9]+)/"`).FindStringSubmatch(raw)
		if len(matches) != 2 {
			t.Fatal("missing guest")
		}
		if fetch(matches[1]+"/health", 200) != "page /health" {
			t.Fatal("wrong instance")
		}
		fetch(matches[1]+"/jump", 502)
		cancel()
		return nil
	})
	if e != nil || opened == "" {
		t.Fatal(e, opened)
	}
	if res, e := client.Get(opened); e == nil {
		res.Body.Close()
		t.Fatal("still live")
	}
	l.App.Isolated = false
	if e = p.Show(t.Context(), &l, func(string) error { t.Fatal("unisolated"); return nil }); e == nil {
		t.Fatal("no isolation")
	}
}
