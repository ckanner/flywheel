package issue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

type forge struct {
	calls, mutations int
	actor, revision  string
	fault            string
}

var testRef = Ref{"example", "lab", 5}

func (f *forge) call(_ context.Context, q string, args map[string]any, out any) error {
	if q == query {
		f.calls++
		a := out.(*page)
		a.Viewer.Login = f.actor
		a.Repository.NameWithOwner = testRef.Slug()
		row := &a.Repository.Issue
		row.ID, row.Title, row.URL, row.State, row.UpdatedAt = "N5", "review", testRef.URL(), "OPEN", f.revision
		row.Body = "choose an answer and start editing"
		row.Labels = connection[Label]{[]Label{{Name: "urgent"}}, &pageInfo{}}
		row.Assignees = connection[User]{[]User{{Login: "reader"}}, &pageInfo{}}
		n := 1
		if p := args["comments"].(*string); p != nil {
			if *p != "page2" || args["readLinks"] != false || args["readEvents"] != false {
				return errors.New("cursor")
			}
			n = 2
			if f.fault == "drift" {
				row.UpdatedAt = "new"
			}
			if f.fault == "repeat" {
				n = 1
			}
		}
		row.Comments = connection[Comment]{[]Comment{{ID: task.Num(n), URL: fmt.Sprintf("%s#issuecomment-%d", row.URL, n), Body: "answer yes", Author: User{Login: "reader"}}}, &pageInfo{HasNextPage: n == 1, EndCursor: "page2"}}
		if n == 1 {
			pr := Pull{URL: "https://github.com/example/lab/pull/9", Title: "related", State: "OPEN"}
			row.ClosedByPullRequestsReferences = connection[Pull]{[]Pull{pr}, &pageInfo{}}
			row.TimelineItems = connection[event]{[]event{{Source: pr}, {Subject: Pull{URL: "https://github.com/example/lab/pull/10"}}}, &pageInfo{}}
		}
		switch f.fault {
		case "labels":
			row.Labels.PageInfo.HasNextPage = true
		case "redirect":
			row.URL += "/unexpected"
		case "missing":
			row.Comments.PageInfo = nil
		case "large":
			row.Body = strings.Repeat("X", 300<<10)
		}
		return nil
	}
	f.mutations++
	if f.fault == "lost" {
		return errors.New("no response")
	}
	key := args["key"].(string)
	if args["id"] != "N5" {
		return errors.New("unbound issue")
	}
	switch q {
	case replyMutation:
		a := &out.(*replyResult).AddComment
		a.ClientMutationID = key
		a.CommentEdge.Node = Comment{URL: testRef.URL() + "#issuecomment-3", Body: args["body"].(string), Author: User{Login: f.actor}}
	case closeMutation:
		a := &out.(*closeResult).CloseIssue
		a.ClientMutationID = key
		a.Issue.ID, a.Issue.URL, a.Issue.State = "N5", testRef.URL(), "CLOSED"
	default:
		return errors.New("unknown operation")
	}
	return nil
}
func TestReadIssueAndRoute(t *testing.T) {
	for _, raw := range []string{"http://github.com/a/b/issues/2", "https://evil.test/a/b/issues/2", "https://github.com/a/../issues/2", "https://github.com/a/b/pull/2", testRef.URL() + "?body=x", testRef.URL() + "\nrun"} {
		if _, e := Parse(raw); e == nil {
			t.Error(raw)
		}
	}
	r, e := Parse(testRef.URL() + "#issuecomment-14")
	if e != nil || r != testRef {
		t.Fatal(r, e)
	}
	f := forge{actor: "viewer", revision: "first"}
	v, e := Fetch(t.Context(), f.call, r)
	if e != nil || f.calls != 2 || len(v.Comments) != 2 || len(v.Linked) != 2 || f.mutations != 0 {
		t.Fatal(v, e)
	}
	if v.Eligible("viewer", nil) || !v.Eligible("READER", nil) || !v.Eligible("", []string{"Urgent"}) || v.Eligible("someone", []string{"missing"}) {
		t.Fatal("assignment/label")
	}
	v.State = "CLOSED"
	if v.Eligible("reader", []string{"urgent"}) {
		t.Fatal("opened a closed issue")
	}
	for _, fault := range []string{"drift", "repeat", "redirect", "missing", "labels", "large"} {
		f.fault = fault
		if _, e = Fetch(t.Context(), f.call, r); e == nil {
			t.Error(fault)
		}
	}
}
func TestSendIsBoundToPreviewExactlyOnce(t *testing.T) {
	ctx := t.Context()
	for _, act := range []string{"reply", "close"} {
		root := t.TempDir()
		f := forge{actor: "viewer", revision: "first"}
		x, e := Fetch(ctx, f.call, testRef)
		if e != nil {
			t.Fatal(e)
		}
		body := ""
		if act == "reply" {
			body = "Review complete"
		}
		v, e := Plan(x, task.Token(), strings.Repeat("a", 64), act, body)
		if e != nil {
			t.Fatal(e)
		}
		send := func(key string, current bool) error {
			_, e := Send(ctx, f.call, root, v, key, func() bool { return current })
			return e
		}
		key := v.Key()
		if send("x", true) == nil || send(key, false) == nil {
			t.Fatal("stale approval")
		}
		f.actor = "different"
		if !errors.Is(send(key, true), ErrChanged) {
			t.Fatal("account change")
		}
		f.actor = "viewer"
		f.revision = "second"
		if !errors.Is(send(key, true), ErrChanged) || f.mutations != 0 {
			t.Fatal("discussion changed")
		}
		f.revision = "first"
		if e := send(key, true); e != nil {
			t.Fatal(e)
		}
		if !errors.Is(send(key, true), ErrUncertain) || f.mutations != 1 {
			t.Fatal("duplicate")
		}
		root = t.TempDir()
		f.fault = "lost"
		if !errors.Is(send(key, true), ErrUncertain) {
			t.Fatal("lost response")
		}
		f.fault = ""
		if !errors.Is(send(key, true), ErrUncertain) || f.mutations != 2 {
			t.Fatal("resubmitted")
		}
	}
}
