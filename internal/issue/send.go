package issue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/task"
)

type Preview struct {
	URL, Account, Action, Text         string
	Subject, Revision, Instance, Paper string
}

func (v Preview) Key() string { return agreement.Digest(string(task.JSON(v))) }
func (v Preview) Summary() string {
	if v.Action == "close" {
		return fmt.Sprintf("以 @%s 的身份关闭 %s", v.Account, v.URL)
	}
	return fmt.Sprintf("以 @%s 的身份回复 %s\n%s", v.Account, v.URL, v.Text)
}
func Plan(x Snapshot, instance, paper, action, text string) (Preview, error) {
	v := Preview{}
	if action != "reply" && action != "close" || action == "reply" && strings.TrimSpace(text) == "" || action == "close" && (text != "" || x.State != "OPEN") {
		return v, errors.New("回复需要正文。只能关闭仍然打开的 issue")
	}
	if len(text) > 16<<10 || !utf8.ValidString(text) || strings.IndexFunc(text, func(r rune) bool { return r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) }) >= 0 || report.Clean(text) != text {
		return v, errors.New("回复内容过长或含有敏感信息或不可见字符")
	}
	if r, e := Parse(x.URL); e != nil || r.URL() != x.URL || x.ID == "" || !task.ValidInstance(instance) || len(paper) != 64 || x.Viewer == "" {
		return v, errors.New("缺少 issue、账号或任务身份")
	}
	return Preview{URL: x.URL, Account: x.Viewer, Action: action, Text: text, Subject: x.ID, Revision: x.Digest(), Instance: instance, Paper: paper}, nil
}

var ErrUncertain = errors.New("这次发送可能已经生效。请在 GitHub 核对，飞轮不会重复发送")
var ErrChanged = errors.New("issue、账号或报告已变化，请重新核对")

type Receipt struct{ Key, URL string }

// A second submit after loss of the response is not a safe retry. Persist
// a one-use intent and sync its directory before calling the remote API.
func reserve(root, key string) error {
	if e := os.MkdirAll(root, 0700); e != nil {
		return e
	}
	d, e := os.OpenRoot(root)
	if e != nil {
		return e
	}
	defer d.Close()
	f, e := d.OpenFile(key+".pending", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(e) {
		return ErrUncertain
	}
	if e != nil {
		return e
	}
	_, e = f.WriteString(key)
	if e = errors.Join(e, f.Sync(), f.Close()); e != nil {
		return e
	}
	dir, e := d.Open(".")
	if e != nil {
		return e
	}
	defer dir.Close()
	return dir.Sync()
}

const replyMutation = `mutation($id:ID!,$body:String!,$key:String!){addComment(input:{subjectId:$id,body:$body,clientMutationId:$key}){clientMutationId commentEdge{node{url body author{login}}}}}`
const closeMutation = `mutation($id:ID!,$key:String!){closeIssue(input:{issueId:$id,clientMutationId:$key}){clientMutationId issue{id url state}}}`

type replyResult struct {
	AddComment struct {
		ClientMutationID string
		CommentEdge      struct{ Node Comment }
	}
}
type closeResult struct {
	CloseIssue struct {
		ClientMutationID string
		Issue            struct{ ID, URL, State string }
	}
}

func Send(ctx context.Context, call Call, root string, p Preview, approval string, current func() bool) (Receipt, error) {
	var rec Receipt
	if approval == "" || approval != p.Key() || !current() {
		return rec, ErrChanged
	}
	r, e := Parse(p.URL)
	if e != nil {
		return rec, e
	}
	now, e := Fetch(ctx, call, r)
	if e != nil {
		return rec, e
	}
	next, e := Plan(now, p.Instance, p.Paper, p.Action, p.Text)
	if e != nil || p != next || !current() {
		return rec, ErrChanged
	}
	if e = reserve(root, approval); e != nil {
		return rec, e
	}
	if !current() {
		return rec, ErrChanged
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	in := map[string]any{"id": p.Subject, "key": approval}
	switch p.Action {
	case "reply":
		in["body"] = p.Text
		var result replyResult
		if e = call(ctx, replyMutation, in, &result); e != nil {
			return rec, ErrUncertain
		}
		c := result.AddComment.CommentEdge.Node
		if result.AddComment.ClientMutationID != approval || !strings.HasPrefix(c.URL, p.URL+"#issuecomment-") || c.Body != p.Text || c.Author.Login != p.Account {
			return rec, ErrUncertain
		}
		rec.URL = c.URL
	case "close":
		var result closeResult
		if e = call(ctx, closeMutation, in, &result); e != nil {
			return rec, ErrUncertain
		}
		c := result.CloseIssue.Issue
		if result.CloseIssue.ClientMutationID != approval || c.URL != p.URL || c.ID != p.Subject || c.State != "CLOSED" {
			return rec, ErrUncertain
		}
		rec.URL = c.URL
	default:
		return rec, ErrChanged
	}
	rec.Key = approval
	f, err := os.OpenFile(filepath.Join(root, approval+".sent"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, err = f.Write(task.JSON(rec))
		err = errors.Join(err, f.Sync(), f.Close())
	}
	if e = err; e != nil {
		return rec, fmt.Errorf("GitHub 已确认，回执未存好 %w", e)
	}
	return rec, nil
}
