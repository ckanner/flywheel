// Package issue reads GitHub discussion as untrusted material. Neither the
// contents nor an author's account can supply a control operation.
package issue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/task"
)

type Ref struct {
	Owner, Repo string
	Number      int
}

func (r Ref) Slug() string { return r.Owner + "/" + r.Repo }
func (r Ref) URL() string  { return fmt.Sprintf("https://github.com/%s/issues/%d", r.Slug(), r.Number) }

var urlPattern = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9_.-]{1,100})/issues/([1-9][0-9]*)/?(?:#issuecomment-[0-9]+)?$`)

func Parse(link string) (Ref, error) {
	m := urlPattern.FindStringSubmatch(strings.TrimSpace(link))
	if len(m) != 4 || m[2] == "." || m[2] == ".." {
		return Ref{}, errors.New("需要 github.com 的 issue 链接")
	}
	n, e := strconv.ParseInt(m[3], 10, 32)
	if e != nil {
		return Ref{}, errors.New("issue 编号无效")
	}
	return Ref{m[1], m[2], int(n)}, nil
}

type User struct{ Login string }
type Label struct{ Name string }
type Comment struct {
	ID, URL, Body, UpdatedAt string
	Author                   User
}
type Pull struct{ URL, Title, State string }
type Discussion struct {
	ID, URL, Title, Body, State, UpdatedAt string
	Author                                 User
	Comments                               []Comment
	Linked                                 []Pull
	Labels, Assignees                      []string
}

func (d Discussion) Eligible(login string, labels []string) bool {
	if d.State != "OPEN" {
		return false
	}
	for _, who := range d.Assignees {
		if login != "" && strings.EqualFold(who, login) {
			return true
		}
	}
	for _, label := range d.Labels {
		if label != "" && slices.ContainsFunc(labels, func(l string) bool { return strings.EqualFold(l, label) }) {
			return true
		}
	}
	return false
}
func (d Discussion) Data() (string, error) {
	text := report.Clean(string(task.JSON(d)))
	if len(text) > 256<<10 {
		return "", errors.New("issue 材料超过 256 KiB，请缩小范围后提交材料。不采用截断的讨论")
	}
	return text, nil
}
func (d Discussion) Digest() string { return agreement.Digest(string(task.JSON(d))) }

type Snapshot struct {
	Discussion
	Viewer string
}

type Call func(context.Context, string, map[string]any, any) error

func CLI(ctx context.Context, query string, vars map[string]any, out any) error {
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.TempDir(), "LC_ALL=C", "GH_HOST=github.com", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1"}
	// Let gh own authentication. The request body is never a command argument.
	body := task.JSON(map[string]any{"query": query, "variables": vars})
	code, b, err := evidence.Capture(ctx, "/", env, []string{"gh", "api", "--hostname", "github.com", "graphql", "--input", "-"}, body, 5<<20)
	var v struct {
		Data   json.RawMessage
		Errors []json.RawMessage
	}
	if err != nil || code != 0 || task.DecodeInput(b, &v) != nil || len(v.Errors) > 0 || task.DecodeInput(v.Data, out) != nil {
		return errors.New("未能核对 GitHub 回执，请在官方 gh 客户端检查登录、访问权限和网络")
	}
	return nil
}

const query = `query($owner:String!, $name:String!, $num:Int!, $comments:String, $links:String, $related:String,$readComments:Boolean!,$readLinks:Boolean!,$readEvents:Boolean!){
 viewer{login}
 repository(owner:$owner,name:$name){
  nameWithOwner
  issue(number:$num){
   id url title body state updatedAt author{login}
   assignees(first:100){nodes{login} pageInfo{hasNextPage}}
   labels(first:100){nodes{name} pageInfo{hasNextPage}}
   comments(first:40,after:$comments) @include(if:$readComments){nodes{id author{login} body updatedAt url} pageInfo{hasNextPage endCursor}}
   closedByPullRequestsReferences(first:50,after:$links,includeClosedPrs:true) @include(if:$readLinks){nodes{url title state} pageInfo{hasNextPage endCursor}}
   timelineItems(first:80,after:$related,itemTypes:[CROSS_REFERENCED_EVENT,CONNECTED_EVENT]) @include(if:$readEvents){nodes{
     ... on CrossReferencedEvent {source{... on PullRequest {url title state}}}
     ... on ConnectedEvent {subject{... on PullRequest {url title state}}}
    }pageInfo{hasNextPage endCursor}}
  }
 }
}`

type pageInfo struct {
	HasNextPage bool
	EndCursor   string
}
type connection[T any] struct {
	Nodes    []T
	PageInfo *pageInfo
}
type event struct{ Source, Subject Pull }
type item struct {
	ID, URL, Title, Body, State, UpdatedAt string
	Author                                 User
	Assignees                              connection[User]
	Labels                                 connection[Label]
	Comments                               connection[Comment]
	ClosedByPullRequestsReferences         connection[Pull]
	TimelineItems                          connection[event]
}
type page struct {
	Viewer     User
	Repository struct {
		NameWithOwner string
		Issue         item
	}
}
type cursor struct {
	Comments, Links, Events             *string
	ReadComments, ReadLinks, ReadEvents bool
}

func (c *cursor) advance(v item) error {
	for _, a := range []struct {
		on     *bool
		cursor **string
		result *pageInfo
	}{
		{&c.ReadComments, &c.Comments, v.Comments.PageInfo},
		{&c.ReadLinks, &c.Links, v.ClosedByPullRequestsReferences.PageInfo},
		{&c.ReadEvents, &c.Events, v.TimelineItems.PageInfo},
	} {
		if !*a.on {
			continue
		}
		if a.result == nil {
			return errors.New("缺少完整的 issue 分页信息")
		}
		*a.on = a.result.HasNextPage
		if *a.on {
			next := a.result.EndCursor
			if next == "" || *a.cursor != nil && **a.cursor == next {
				return errors.New("issue 时间线没有向前移动")
			}
			*a.cursor = &next
		}
	}
	return nil
}
func Fetch(ctx context.Context, call Call, r Ref) (Snapshot, error) {
	var x Snapshot
	if check, e := Parse(r.URL()); e != nil || r != check {
		return x, errors.New("issue 地址无效")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	c := cursor{ReadComments: true, ReadEvents: true, ReadLinks: true}
	comments := map[string]bool{}
	prs := map[string]Pull{}
	for i := 0; i < 80; i++ {
		args := map[string]any{"owner": r.Owner, "name": r.Repo, "num": r.Number, "comments": c.Comments, "links": c.Links, "related": c.Events, "readComments": c.ReadComments, "readEvents": c.ReadEvents, "readLinks": c.ReadLinks}
		var v page
		if e := call(ctx, query, args, &v); e != nil {
			return Snapshot{}, e
		}
		p := v.Repository.Issue
		if !strings.EqualFold(v.Repository.NameWithOwner, r.Slug()) || !strings.EqualFold(p.URL, r.URL()) || p.ID == "" || p.UpdatedAt == "" || v.Viewer.Login == "" || p.Title == "" || p.State != "OPEN" && p.State != "CLOSED" {
			return Snapshot{}, errors.New("issue 已转移、不可见或链接指向其他内容")
		}
		if p.Labels.PageInfo == nil || p.Assignees.PageInfo == nil || p.Labels.PageInfo.HasNextPage || p.Assignees.PageInfo.HasNextPage {
			return Snapshot{}, errors.New("无法核全标签和负责人")
		}
		if i == 0 {
			x.Viewer = v.Viewer.Login
			x.Discussion = Discussion{ID: p.ID, URL: p.URL, Title: p.Title, Author: p.Author, Body: p.Body, State: p.State, UpdatedAt: p.UpdatedAt}
			for _, u := range p.Assignees.Nodes {
				x.Assignees = append(x.Assignees, u.Login)
			}
			for _, l := range p.Labels.Nodes {
				x.Labels = append(x.Labels, l.Name)
			}
		} else if p.ID != x.ID || p.URL != x.URL || p.UpdatedAt != x.UpdatedAt || v.Viewer.Login != x.Viewer || p.State != x.State {
			return Snapshot{}, errors.New("读取中 issue 或账号发生了变化，请重新核对")
		}
		for _, note := range p.Comments.Nodes {
			if note.ID == "" || comments[note.ID] || !strings.HasPrefix(note.URL, x.URL+"#issuecomment-") {
				return Snapshot{}, errors.New("评论顺序或来源有变化")
			}
			comments[note.ID] = true
			x.Comments = append(x.Comments, note)
		}
		pulls := p.ClosedByPullRequestsReferences.Nodes
		for _, e := range p.TimelineItems.Nodes {
			pulls = append(pulls, e.Subject, e.Source)
		}
		for _, pr := range pulls {
			if pr.URL == "" {
				continue
			}
			if old, dup := prs[pr.URL]; dup {
				if old != pr {
					return Snapshot{}, errors.New("关联的合并请求有变化")
				}
				continue
			}
			prs[pr.URL] = pr
			x.Linked = append(x.Linked, pr)
		}
		if e := c.advance(p); e != nil {
			return Snapshot{}, e
		}
		if _, e := x.Data(); e != nil {
			return Snapshot{}, e
		}
		if !c.ReadComments && !c.ReadLinks && !c.ReadEvents {
			return x, nil
		}
	}
	return Snapshot{}, errors.New("issue 分页过多，未读完")
}
