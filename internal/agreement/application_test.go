package agreement

import (
	"strings"
	"testing"
)

func TestOperationContract(t *testing.T) {
	s := strings.Replace(examplePage, "A2 [你看]", "A2 [操作]", 1)
	s = strings.TrimSpace(s) + "\n  - A2.1 调用命令\n  - A2.2 检查退出状态\n"
	p, e := Parse(s)
	if e != nil {
		t.Fatal(e)
	}
	a := p.Criteria[len(p.Criteria)-1]
	if len(a.Actions()) != 2 || len(a.Cases) != 0 || a.Actions()[1].ID != "A2.2" {
		t.Fatal(a)
	}
	if _, e = Parse(s + "  - A2.2 再点\n"); e == nil {
		t.Fatal("duplicate step")
	}
	app := Application{Start: "./run"}
	if app.Validate(false) != nil || app.Validate(true) == nil {
		t.Fatal(app)
	}
	app.Mode = "http"
	for _, r := range []string{"", "http://127.0.0.1:80/", "http://127.0.0.1:$PORT@remote.test", "http://127.0.0.1:$PORT#frag", "http://[::1]:$PORT/"} {
		app.Ready = r
		if app.Validate(false) == nil {
			t.Fatal(r)
		}
	}
	app.Ready = "http://127.0.0.1:$PORT/health"
	if e = app.Validate(false); e != nil {
		t.Fatal(e)
	}
	app.Mode = "browser"
	if e = app.Validate(true); e != nil {
		t.Fatal(e)
	}
}
