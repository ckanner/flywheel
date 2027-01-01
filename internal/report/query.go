package report

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/project"
	"github.com/ckanner/flywheel/internal/sandbox"
	"github.com/ckanner/flywheel/internal/task"
)

type Service interface {
	Query(context.Context, string, json.RawMessage) (json.RawMessage, error)
	Prefetch(context.Context, string, json.RawMessage, json.RawMessage) (json.RawMessage, error)
	Guard(context.Context, string) error
}
type Sources struct {
	Service            Service
	Episode, History   json.RawMessage
	ThreadID, ChatID   string
	User, Home, Parent string
	Repo               project.Git
	Files              project.Material
}
type Query struct {
	Tool string `json:"tool"`
	Args string `json:"args"`
}
type Turn struct {
	Queries []Query   `json:"queries"`
	Reports []Finding `json:"reports"`
}

const maxObservation = 256 << 10

var secrets = regexp.MustCompile(`(?i)(\b(?:authorization|bearer|password|cookie|token|secret|api[_-]?key|session[_-]?key|access[_-]?key|leaseToken)["' \t]*[:= ]+["' \t]*)(?:bearer[ \t]+)?[^"',;\s}]+`)
var keys = regexp.MustCompile(`(?i)(?:gh[pousr]_|github_pat_|glsa_|xox[baprs]-|sk-[a-z0-9_-]{3})[A-Za-z0-9_.-]{9,}|(?:AKIA|ASIA)[A-Z0-9]{16}|[a-z0-9_-]{20,}\.[a-z0-9_-]{12,}\.[a-z0-9_-]{12,}`)
var privateKey = regexp.MustCompile(`(?s)-----BEGIN [^-\n]*PRIVATE KEY-----.*?(?:-----END [^-\n]*PRIVATE KEY-----|$)`)

func Clean(s string) string {
	return keys.ReplaceAllString(secrets.ReplaceAllString(privateKey.ReplaceAllString(s, "[redacted]"), "${1}[redacted]"), "[redacted]")
}
func (r *Record) Add(f Evidence) {
	f.ID = "Q" + task.Num(len(r.Facts)+1)
	f.At = time.Now().UTC().Format(time.RFC3339Nano)
	if len(f.Text) > maxObservation || !utf8.ValidString(f.Text) || strings.ContainsRune(f.Text, 0) {
		f.Text, f.Problem = "", "未取到，输出过大或不是文字"
	}
	f.Text, f.Problem, f.Query = Clean(f.Text), Clean(f.Problem), Clean(f.Query)
	if f.Problem != "" {
		f.Text = ""
	}
	r.Facts = append(r.Facts, f)
}
func readable(b json.RawMessage) string {
	var dst bytes.Buffer
	if json.Indent(&dst, b, "", "  ") != nil {
		return ""
	}
	return dst.String()
}
func (s Sources) Prepare(ctx context.Context, r *Record) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	jobs := []string{"changes"}
	if len(s.Episode) > 0 {
		jobs = append(jobs, "context", "facts")
	}
	type done struct {
		n int
		f Evidence
	}
	ch := make(chan done, len(jobs))
	facts := make([]Evidence, len(jobs))
	for n, tool := range jobs {
		facts[n] = Evidence{Tool: tool, Problem: "未取到，现场准备超时"}
		go func() {
			f := Evidence{Tool: tool}
			var err error
			if tool == "changes" {
				f.Query = "git log --no-merges -12 " + r.Commit
				f.Text, err = s.Repo.Run(ctx, "log", "--no-merges", "--no-decorate", "-12", "--format=%h %cI %s", r.Commit)
			} else if s.Service != nil {
				f.Query = "同一告警、近期变更、重启、错误基线和规则片段"
				var raw json.RawMessage
				raw, err = s.Service.Prefetch(ctx, tool, s.Episode, s.History)
				f.Text = readable(raw)
			}
			if err != nil || strings.TrimSpace(f.Text) == "" {
				f.Problem = "未取到，检查查询权限、数据源或时间窗"
			}
			ch <- done{n, f}
		}()
	}
loop:
	for range jobs {
		select {
		case x := <-ch:
			facts[x.n] = x.f
		case <-ctx.Done():
			break loop
		}
	}
	for _, f := range facts {
		r.Add(f)
	}
}

type metrics struct {
	Site  string `json:"site"`
	Expr  string `json:"expr"`
	Start string `json:"start"`
	End   string `json:"end"`
	Limit int    `json:"limit,omitempty"`
	Step  int    `json:"stepSeconds,omitempty"`
}

func parseQuery(raw string, out any) error {
	if len(raw) > 16<<10 || Clean(raw) != raw {
		return errors.New("查询参数过长或带敏感内容")
	}
	if err := task.DecodeInput([]byte(raw), out); err != nil {
		return err
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(out)
}
func (s Sources) lookup(ctx context.Context, f *Evidence, q Query) error {
	if s.Service == nil || len(s.Episode) == 0 {
		return errors.New("未接只读工具")
	}
	var scope struct {
		EpisodeID string
		Site      string
	}
	if task.DecodeInput(s.Episode, &scope) != nil || scope.EpisodeID == "" || scope.Site == "" {
		return errors.New("缺少告警范围")
	}
	var args json.RawMessage
	switch q.Tool {
	case "grafana_query_metrics", "grafana_query_logs":
		var a metrics
		if parseQuery(q.Args, &a) != nil || a.Site != scope.Site || !text(a.Expr) || a.Limit < 0 || a.Limit > 1000 || a.Step < 0 {
			return errors.New("请核对站点、时间窗和查询条件")
		}
		begin, be := time.Parse(time.RFC3339, a.Start)
		end, ee := time.Parse(time.RFC3339, a.End)
		if be != nil || ee != nil || !end.After(begin) || end.Sub(begin) > 7*24*time.Hour {
			return errors.New("时间应含时区、先后有序且在七天以内")
		}
		f.From, f.To = a.Start, a.End
		args = task.JSON(a)
	case "feishu_get_thread_messages":
		var a struct {
			Limit int `json:"limit"`
		}
		if s.ChatID == "" || s.ThreadID == "" || parseQuery(q.Args, &a) != nil || strings.TrimSpace(q.Args) == "null" || a.Limit < 0 || a.Limit > 50 {
			return errors.New("请先等原告警话题送来消息，只能查询最近五十条")
		}
		if a.Limit == 0 {
			a.Limit = 20
		}
		args = task.JSON(map[string]any{"episodeId": scope.EpisodeID, "threadId": s.ThreadID, "chatId": s.ChatID, "limit": a.Limit})
	case "alert_get_context":
		if q.Args != "{}" {
			return errors.New("只能查询当前告警")
		}
		args = task.JSON(map[string]string{"episodeId": scope.EpisodeID})
	default:
		return errors.New("不提供此工具")
	}
	v, e := s.Service.Query(ctx, q.Tool, args)
	if e != nil {
		return e
	}
	f.Text = readable(v)
	if f.Text == "" || f.Text == "null" || f.Text == "{}" || f.Text == "[]" {
		return errors.New("没有返回数据")
	}
	return nil
}

func (s Sources) Query(ctx context.Context, q Query) Evidence {
	f := Evidence{Tool: q.Tool, Query: q.Args}
	if !text(q.Tool) || !text(q.Args) || Clean(q.Args) != q.Args {
		f.Query = ""
		f.Problem = "未取到，不支持的请求"
		return f
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var e error
	if q.Tool == "experiment" {
		f.Text, e = s.try(ctx, q.Args)
	} else {
		e = s.lookup(ctx, &f, q)
	}
	if e != nil {
		f.Problem = "未取到，无法核实参数、权限或结果"
	}
	return f
}

type experiment struct {
	Command string            `json:"command"`
	Files   map[string]string `json:"files"`
}

// The command cannot use a service account or an external working directory.
// Edits are applied to the temporary text snapshot, never to the pinned files.
func (s Sources) try(ctx context.Context, raw string) (string, error) {
	var x experiment
	if parseQuery(raw, &x) != nil || !text(x.Command) || len(x.Files) > 32 {
		return "", errors.New("试验格式错误")
	}
	if s.Service != nil {
		if err := s.Service.Guard(ctx, x.Command); err != nil {
			return "", err
		}
	}
	root, e := os.MkdirTemp(s.Parent, ".experiment-")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(root)
	work, cache := root+"/copy", root+"/cache"
	if e = os.Mkdir(work, 0700); e != nil {
		return "", e
	}
	if e = os.Mkdir(cache, 0700); e != nil {
		return "", e
	}
	files := project.Material{Files: map[string][]byte{}}
	for k, v := range s.Files.Files {
		files.Files[k] = v
	}
	for name, v := range x.Files {
		if !filepath.IsLocal(name) || filepath.Clean(name) != name || strings.HasPrefix(name, ".") || sandbox.Protected(name) {
			return "", errors.New("试验路径无效")
		}
		files.Files[name] = []byte(v)
	}
	if e = files.Write(work); e != nil {
		return "", e
	}
	// Material.Write normally prepares a read-only review. This disposable
	// copy belongs to the experiment. Allow writes here before starting any
	// subprocess, without relaxing permissions in the source or other copies.
	for name := range files.Files {
		if e = os.Chmod(filepath.Join(work, name), 0600); e != nil {
			return "", e
		}
	}
	hidden := append(sandbox.Private(s.User, s.Home), s.User, s.Repo.Dir, "/Users", "/Volumes", "/private/var/folders", "/private/tmp")
	args, e := sandbox.Command(work, cache, hidden, true, []string{"/bin/sh", "-c", x.Command})
	if e != nil {
		return "", e
	}
	args[2] += "\n(deny network*)\n(deny mach-lookup (global-name \"com.apple.securityd\"))\n"
	code, b, e := evidence.Capture(ctx, work, sandbox.Environment(cache), args, nil, maxObservation)
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("exit %d\n%s", code, b), nil
}
