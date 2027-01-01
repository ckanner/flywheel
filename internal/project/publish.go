package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/task"
)

// Credentials, additional push destinations and remote helpers are not
// admissible evidence. Never include rejected URLs in diagnostics or orders.
var githubOrigin = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)([a-zA-Z0-9][a-zA-Z0-9-]*/[a-zA-Z0-9._-]+)$`)
var publicRef = regexp.MustCompile(`^flywheel/[a-f0-9]{20}$`)

func GitHub(origin string) string {
	m := githubOrigin.FindStringSubmatch(origin)
	if len(m) != 2 {
		return ""
	}
	slug := strings.TrimSuffix(m[1], ".git")
	_, name, _ := strings.Cut(slug, "/")
	if name == "" || name == "." || name == ".." || strings.HasSuffix(name, ".git") {
		return ""
	}
	return slug
}

func (g Git) Origin(ctx context.Context) string {
	raw, e := g.Run(ctx, "remote", "get-url", "--push", "--all", "origin")
	if e != nil || strings.ContainsAny(raw, "\x00\r\n\t") {
		return ""
	}
	if GitHub(raw) != "" {
		return raw
	}
	if filepath.IsAbs(raw) && filepath.Clean(raw) == raw {
		if p, e := filepath.EvalSymlinks(raw); e == nil && p == raw {
			b, err := (Git{Dir: p}).Run(ctx, "rev-parse", "--is-bare-repository")
			if err == nil && b == "true" {
				return p
			}
		}
	}
	return ""
}

// A branch contains exactly the reviewed result. No candidate pins or
// intermediate worktree commits enter the history.
func (g Git) Side(ctx context.Context, from, code, branch, title string) (task.Transfer, error) {
	p := task.Transfer{From: from, Head: from, Tree: code, Code: code, Branch: branch}
	if !evidence.ObjectID(from) || !evidence.ObjectID(code) || title == "" || strings.ContainsAny(title, "\x00\r\n") {
		return p, errors.New("交付内容无效")
	}
	var err error
	p.End, err = g.commit(ctx, code, from, "feat: "+title)
	return p, err
}

type remoteCall func(...string) (string, error)

func (g Git) Publish(ctx context.Context, p task.Publication, dir, title string) (string, error) {
	if p.Origin == "" || p.Origin != g.Origin(ctx) || !publicRef.MatchString(p.Ref) || p.Branch == p.Ref {
		return "", errors.New("推送目的地有变化或无效")
	}
	if e := g.validate(ctx, p.Transfer); e != nil {
		return "", e
	}
	if p.Op != "push" && (p.Op != "pr" || !p.Pushed || GitHub(p.Origin) == "") {
		return "", errors.New("尚未推送到 GitHub")
	}
	// Stage in a new bare repository. Never follow a local URL rewrite,
	// upload local tags, or inherit the project's push/credential helpers.
	common, e := g.commonDir(ctx)
	if e != nil {
		return "", e
	}
	objects := filepath.Join(common, "objects")
	if strings.ContainsAny(objects, ":\x00\n\r\"") {
		return "", errors.New("不能引用源对象库")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	env := []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "TMPDIR=" + os.TempDir(), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_ALLOW_PROTOCOL=file:https:ssh", "GIT_SSH_COMMAND=/usr/bin/ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -o UpdateHostKeys=no", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_HOST=github.com"}
	if v := os.Getenv("SSH_AUTH_SOCK"); v != "" {
		env = append(env, "SSH_AUTH_SOCK="+v)
	}
	call := func(args ...string) (string, error) {
		if args[0] == "git" {
			args = append([]string{"/usr/bin/git", "-c", "core.hooksPath=/dev/null", "-c", "credential.https://github.com.helper=!gh auth git-credential", "-c", "http.followRedirects=false"}, args[1:]...)
		}
		n, b, err := evidence.Capture(ctx, dir, env, args, nil, 1<<20)
		if err != nil || n != 0 {
			return "", errors.New("远端命令未确认，网络、权限或登录未确认")
		}
		return strings.TrimSpace(string(b)), nil
	}
	format := "sha1"
	if len(p.End) == 64 {
		format = "sha256"
	}
	if _, err := call("git", "init", "--quiet", "--bare", "--template=", "--object-format="+format, "."); err != nil {
		return "", err
	}
	env = append(env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+objects)
	return send(p, title, call)
}

func send(p task.Publication, title string, call remoteCall) (string, error) {
	ref := "refs/heads/" + p.Ref
	inspect := func() (bool, error) {
		v, e := call("git", "ls-remote", "--refs", p.Origin, ref)
		if e != nil || v == "" {
			return false, e
		}
		if v != p.End+"\t"+ref {
			return false, errors.New("远端分支已指向其他提交，未覆盖")
		}
		return true, nil
	}
	exists, err := inspect()
	if err != nil {
		return "", err
	}
	if p.Op == "push" {
		if exists {
			return "", nil
		}
		// The empty expected object is create-only, including a race in
		// which another writer happens to have published an ancestor.
		_, _ = call("git", "push", "--porcelain", "--no-follow-tags", "--force-with-lease="+ref+":", p.Origin, p.End+":"+ref)
		if ok, e := inspect(); e != nil {
			return "", e
		} else if !ok {
			return "", errors.New("未确认分支已推送")
		}
		return "", nil
	}
	if !exists {
		return "", errors.New("找不到先前推送的分支")
	}
	slug := GitHub(p.Origin)
	lookup := func() (string, error) {
		v, e := call("gh", "pr", "list", "--repo", slug, "--head", p.Ref, "--base", p.Branch, "--state", "all", "--limit", "2", "--json", "url,headRefOid,headRefName,baseRefName,isCrossRepository,state")
		if e != nil {
			return "", e
		}
		var rows []struct {
			URL, HeadRefOid, HeadRefName, BaseRefName, State string
			IsCrossRepository                                bool
		}
		if json.Unmarshal([]byte(v), &rows) != nil || rows == nil || len(rows) > 1 {
			return "", errors.New("PR 记录不唯一或格式不符")
		}
		if len(rows) == 0 {
			return "", nil
		}
		r := rows[0]
		if r.HeadRefOid != p.End || r.IsCrossRepository || r.HeadRefName != p.Ref || r.BaseRefName != p.Branch || !ValidPull(slug, r.URL) || r.State != "OPEN" && r.State != "MERGED" {
			return "", errors.New("已有同名 PR，但状态或版本不符")
		}
		return r.URL, nil
	}
	if link, e := lookup(); link != "" || e != nil {
		return link, e
	}
	body := fmt.Sprintf("Reviewed tree `%s` from `%s`.", p.Tree, p.Head)
	if p.Issue != "" {
		body += "\n\nRelated issue " + p.Issue
	}
	_, _ = call("gh", "pr", "create", "--repo", slug, "--head", p.Ref, "--base", p.Branch, "--title", title, "--body", body)
	link, e := lookup()
	if e != nil {
		return "", e
	}
	if link == "" {
		return "", errors.New("GitHub PR 结果未知")
	}
	return link, nil
}
func ValidPull(slug, link string) bool {
	id, ok := strings.CutPrefix(link, "https://github.com/"+slug+"/pull/")
	return ok && regexp.MustCompile(`^[1-9][0-9]*$`).MatchString(id)
}
