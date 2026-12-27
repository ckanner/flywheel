package project

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestPublishToNewRef(t *testing.T) {
	r := newRepo(t)
	ctx := t.Context()
	bare := filepath.Join(filepath.Dir(r.Dir), "bare repo")
	r.git("init", "--bare", "-q", bare)
	r.git("remote", "add", "origin", bare)
	p := task.Publication{Ref: "flywheel/12345678123456781234", Origin: r.Origin(ctx), Op: "push"}
	if p.Origin != bare {
		t.Fatalf("%q vs %q", p.Origin, bare)
	}
	var e error
	p.Transfer, e = r.Side(ctx, r.base, r.code, "main", "one line")
	if e != nil {
		t.Fatal(e)
	}
	get := func(a ...string) string { return r.git(append([]string{"--git-dir=" + bare}, a...)...) }
	apply := func() {
		t.Helper()
		if url, e := r.Publish(ctx, p, t.TempDir(), "one line"); e != nil || url != "" {
			t.Fatal(url, e)
		}
	}
	refuse := func() {
		t.Helper()
		if _, e := r.Publish(ctx, p, t.TempDir(), "one line"); e == nil {
			t.Fatal("unexpected push", p)
		}
	}
	apply()
	apply()
	if get("for-each-ref", "--format=%(refname) %(objectname)") != "refs/heads/"+p.Ref+" "+p.End || get("show", "-s", "--format=%P", p.Ref) != r.base || get("show", p.Ref+":code") != "v2" || r.read("code") != "v1" || r.git("rev-parse", "main") != r.base {
		t.Fatal("wrong ref or history")
	}
	get("update-ref", "refs/heads/"+p.Ref, r.base)
	refuse()
	if get("rev-parse", p.Ref) != r.base {
		t.Fatal("existing branch overwritten")
	}
	p.Ref = "main"
	refuse()
	r.git("remote", "set-url", "--add", "--push", "origin", bare)
	r.git("remote", "set-url", "--add", "--push", "origin", "https://github.com/example/another")
	if r.Origin(ctx) != "" {
		t.Fatal("multiple push destinations")
	}
	r.git("remote", "remove", "origin")
	if r.Origin(ctx) != "" {
		t.Fatal("missing destination")
	}
}

func TestPublishOnlyCreates(t *testing.T) {
	r := newRepo(t)
	p := task.Publication{Op: "push", Origin: "https://github.com/example/project", Ref: "flywheel/12345678123456781234", Transfer: r.prepare()}
	ref := "refs/heads/" + p.Ref
	advanced := false
	_, err := send(p, "title", func(args ...string) (string, error) {
		if args[1] == "push" {
			if !slices.Contains(args, "--force-with-lease="+ref+":") || args[len(args)-1] != p.End+":"+ref {
				t.Fatal(args)
			}
			advanced = true
			return "", errors.New("creation race")
		}
		if advanced {
			return r.base + "\t" + ref, nil
		}
		return "", nil
	})
	if err == nil || !advanced {
		t.Fatal(err, advanced)
	}
}

func TestPublishPRReconciles(t *testing.T) {
	const slug = "Example/repo.name"
	for _, v := range []string{"git@github.com:" + slug, "ssh://git@github.com/" + slug + ".git", "https://github.com/" + slug} {
		if GitHub(v) != slug {
			t.Fatal(v)
		}
	}
	for _, v := range []string{"https://token@github.com/a/b", "git://github.com/a/b", "https://github.com/m/n?credential", "file:///repo", "ext::git test", "https://github.com/a/..", "https://github.com/a/\n", "ssh://x@github.com/a/b", "https://github.invalid/a/b"} {
		if GitHub(v) != "" {
			t.Fatal("accepted", v)
		}
	}
	p := task.Publication{Op: "pr", Origin: "git@github.com:" + slug, Ref: "flywheel/12345678123456781234", Pushed: true, Transfer: newRepo(t).prepare()}
	url := "https://github.com/" + slug + "/pull/21"
	row := fmt.Sprintf(`[{"url":%q,"headRefOid":%q,"headRefName":%q,"baseRefName":"main","state":"OPEN","isCrossRepository":false}]`, url, p.End, p.Ref)
	empty := "[]"
	writes := 0
	title := "test $(touch unexpected)"
	call := func(args ...string) (string, error) {
		if args[0] == "git" {
			if args[1] != "ls-remote" {
				t.Fatal(args)
			}
			return p.End + "\trefs/heads/" + p.Ref, nil
		}
		if !slices.Contains(args, slug) || !slices.Contains(args, p.Ref) || !slices.Contains(args, "main") {
			t.Fatal(args)
		}
		if args[2] == "list" {
			return empty, nil
		}
		if args[2] != "create" || !slices.Contains(args, title) {
			t.Fatal(args)
		}
		writes++
		empty = row
		return "", errors.New("connection lost")
	}
	for range 2 {
		link, err := send(p, title, call)
		if link != url || err != nil || writes != 1 {
			t.Fatal(link, err, writes)
		}
	}
	for _, bad := range []string{strings.Replace(row, ":false", ":true", 1), strings.Replace(row, "OPEN", "CLOSED", 1), strings.Replace(row, p.End, p.Head, 1), strings.Replace(row, "main", "other", 1), strings.Replace(row, url, url+"/x", 1), "null", "wrong", "[{},{}]"} {
		empty = bad
		if _, e := send(p, title, call); e == nil || writes != 1 {
			t.Fatal(bad, e)
		}
	}
	if _, e := os.Stat("unexpected"); !errors.Is(e, os.ErrNotExist) {
		t.Fatal(e)
	}
}
