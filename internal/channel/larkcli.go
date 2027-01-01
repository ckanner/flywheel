package channel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

type transportError string

func (e transportError) Error() string { return string(e) }

const disconnected = transportError("飞书连接异常，将重新核对应用身份并补收")
const historyPath = "/open-apis/im/v1/messages"

func (v *LarkRule) command(ctx context.Context, args ...string) *exec.Cmd {
	name := v.Program
	if name == "" {
		name = "lark-cli"
	}
	cmd := exec.CommandContext(ctx, name, append([]string{"--profile", v.Profile}, args...)...)
	for _, key := range []string{"HOME", "PATH", "USER", "LANG", "TMPDIR"} {
		if s := os.Getenv(key); s != "" {
			cmd.Env = append(cmd.Env, key+"="+s)
		}
	}
	cmd.Env = append(cmd.Env, "LARKSUITE_CLI_NO_UPDATE_NOTIFIER=1", "LARKSUITE_CLI_NO_SKILLS_NOTIFIER=1")
	cmd.WaitDelay = 4 * time.Second
	return cmd
}

type limited struct{ data bytes.Buffer }

func (b *limited) Write(p []byte) (int, error) {
	if b.data.Len()+len(p) > 8<<20 {
		return 0, errors.New("飞书单页过大")
	}
	return b.data.Write(p)
}

func (v *LarkRule) call(ctx context.Context, output any, dry bool, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if dry {
		args = append(args, "--dry-run")
	}
	cmd := v.command(ctx, append(args, "--as", "bot", "--format", "json")...)
	var stdout limited
	cmd.Stdout = &stdout
	var doc struct {
		OK       bool
		Identity string
		Dry      bool `json:"dry_run"`
		Data     json.RawMessage
	}
	if cmd.Run() != nil || task.DecodeInput(stdout.data.Bytes(), &doc) != nil || !doc.OK || doc.Identity != "bot" || doc.Dry != dry || task.DecodeInput(doc.Data, output) != nil {
		return transportError("飞书未确认本次操作，请检查官方客户端、应用身份和权限")
	}
	return nil
}
func listArgs(chat string, start, end int64, token string) []string {
	args := map[string]any{"container_id_type": "chat", "container_id": chat, "sort_type": "ByCreateTimeAsc", "page_size": 50,
		"only_thread_root_messages": false, "start_time": strconv.FormatInt(max(0, start/1000-1), 10), "end_time": strconv.FormatInt(end/1000+1, 10)}
	if token != "" {
		args["page_token"] = token
	}
	return []string{"api", "GET", historyPath, "--params", string(task.JSON(args))}
}
func (v *LarkRule) Check(ctx context.Context) error {
	if e := v.validate(); e != nil {
		return e
	}
	var out struct {
		Context struct {
			App   string `json:"app_id"`
			Owner string `json:"user_open_id"`
		}
	}
	if e := v.call(ctx, &out, true, listArgs(v.Chats[0].Chat, 1000, 2000, "")...); e != nil {
		return e
	}
	if out.Context.App != v.AppID {
		return transportError("飞书配置对应的应用变了，请重新确认")
	}
	for _, c := range v.Chats {
		if c.Build && c.Owner != out.Context.Owner {
			return transportError("无法核对飞书开工账号，请确认官方客户端的本人身份")
		}
	}
	return nil
}

type historical struct {
	ID               string `json:"message_id"`
	Chat             string `json:"chat_id"`
	Root             string `json:"root_id"`
	Parent           string `json:"parent_id"`
	Created          string `json:"create_time"`
	Format           string `json:"msg_type"`
	Deleted, Updated bool
	Sender           struct {
		ID   string
		Kind string `json:"sender_type"`
		Type string `json:"id_type"`
	}
	Body struct{ Content string }
}

func (v *LarkRule) History(ctx context.Context, chat string, start, end int64, receive func(Message) error) error {
	if v.chat(chat) == nil || start <= 0 || end < start {
		return errors.New("未启用此会话或时间窗无效")
	}
	seen := map[string]bool{}
	token := ""
	for {
		var page struct {
			Items []historical
			More  *bool  `json:"has_more"`
			Next  string `json:"page_token"`
		}
		if e := v.call(ctx, &page, false, listArgs(chat, start, end, token)...); e != nil {
			return e
		}
		if page.More == nil {
			return errors.New("未确认消息页是否完整")
		}
		for _, x := range page.Items {
			if x.Deleted || x.Updated || x.Format != "text" {
				continue
			}
			ms, e := strconv.ParseInt(x.Created, 10, 64)
			if e != nil || x.Chat != chat || !larkID(x.ID, "om") {
				return errors.New("历史消息会话、编号或时间不符")
			}
			if ms < start || ms > end {
				continue
			}
			var body struct{ Text string }
			if task.DecodeInput([]byte(x.Body.Content), &body) != nil {
				return errors.New("未能核对历史消息")
			}
			kind := ""
			switch {
			case x.Sender.Kind == "user" && x.Sender.Type == "open_id":
				kind = "user"
			case (x.Sender.Kind == "app" || x.Sender.Kind == "bot") && x.Sender.Type == "app_id":
				kind = "bot"
			default:
				continue
			}
			if e = receive(Message{Type: eventType, ID: x.ID, Chat: x.Chat, Root: x.Root, Parent: x.Parent, Created: x.Created, Format: x.Format, From: kind, Sender: x.Sender.ID, Content: body.Text}); e != nil {
				return e
			}
		}
		if !*page.More {
			return nil
		}
		if !incomingString(page.Next) || seen[page.Next] {
			return errors.New("飞书消息分页不完整")
		}
		token = page.Next
		seen[token] = true
	}
}
func (v *LarkRule) Received(ctx context.Context, chat, root string, p Reply) (bool, error) {
	if e := v.Check(ctx); e != nil {
		return false, e
	}
	ok := false
	e := v.History(ctx, chat, p.Since, time.Now().UnixMilli(), func(m Message) error {
		if m.Root == root && m.From == "bot" && m.Sender == v.AppID && m.Content == p.Text && sum(m.Content) == p.Digest {
			ok = true
		}
		return nil
	})
	return ok, e
}
func (v *LarkRule) Reply(ctx context.Context, root string, p Reply) error {
	if !larkID(root, "om") || len(p.Key) != 43 || !strings.HasPrefix(p.Key, "fw-") || sum(p.Text) != p.Digest {
		return errors.New("飞书回执与原话题不符")
	}
	if e := v.Check(ctx); e != nil {
		return e
	}
	var result struct {
		ID string `json:"message_id"`
	}
	if e := v.call(ctx, &result, false, "im", "+messages-reply", "--message-id", root, "--reply-in-thread", "--text", p.Text, "--idempotency-key", p.Key); e != nil {
		return e
	}
	if !larkID(result.ID, "om") {
		return transportError("未确认飞书回复编号")
	}
	return nil
}

func statusLine(line string) error {
	var v struct {
		OK    *bool
		Error struct{ Type, Subtype string }
	}
	if json.Unmarshal([]byte(line), &v) == nil && v.OK != nil && !*v.OK {
		if slices.Contains([]string{"missing_scope", "auth", "permission"}, v.Error.Type) || v.Error.Subtype == "missing_scope" {
			return transportError("飞书事件权限不足，请检查授权和接收范围")
		}
		return disconnected
	}
	l := strings.ToLower(line)
	if strings.Contains(l, "drop") && !strings.Contains(l, "dropped=0 ") && !strings.HasSuffix(l, "dropped=0") {
		return disconnected
	}
	return nil
}

// Keep stdin open. On cancellation the CLI receives EOF and SIGTERM.
// The ready signal gates stdout, including when recovery takes many pages.
func (v *LarkRule) Events(parent context.Context, ready func(context.Context) error, receive func(Message) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := v.command(ctx, "event", "consume", eventType, "--as", "bot")
	input, e := cmd.StdinPipe()
	if e != nil {
		return disconnected
	}
	defer input.Close()
	cmd.Cancel = func() error { _ = input.Close(); return cmd.Process.Signal(syscall.SIGTERM) }
	out, e := cmd.StdoutPipe()
	if e != nil {
		return disconnected
	}
	defer out.Close()
	diag, e := cmd.StderrPipe()
	if e != nil {
		return disconnected
	}
	defer diag.Close()
	if cmd.Start() != nil {
		return disconnected
	}
	opened := make(chan struct{})
	status := make(chan error, 1)
	go func() {
		defer cancel()
		scan := bufio.NewScanner(diag)
		scan.Buffer(nil, 1<<20)
		once := false
		for scan.Scan() {
			line := strings.TrimSpace(scan.Text())
			if line == "[event] ready event_key="+eventType {
				if once {
					break
				}
				once = true
				close(opened)
			}
			if e := statusLine(line); e != nil {
				status <- e
				return
			}
		}
		status <- disconnected
	}()
	read := func() error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Second):
			return disconnected
		case <-opened:
		}
		messages := make(chan Message, 256)
		done := make(chan error, 1)
		go func() {
			defer close(messages)
			scan := bufio.NewScanner(out)
			scan.Buffer(nil, 2<<20)
			for scan.Scan() {
				var m Message
				if task.DecodeInput(scan.Bytes(), &m) != nil || m.Type != eventType || m.ID == "" || m.Chat == "" {
					break
				}
				select {
				case messages <- m:
				case <-ctx.Done():
					done <- ctx.Err()
					return
				}
			}
			done <- disconnected
		}()
		defer func() { cancel(); _ = out.Close(); <-done }()
		if e := ready(ctx); e != nil {
			return e
		}
		for m := range messages {
			if e := receive(m); e != nil {
				return e
			}
		}
		return disconnected
	}
	stop := context.AfterFunc(ctx, func() { _ = out.Close(); _ = diag.Close() })
	result := read()
	cancel()
	_ = diag.Close()
	diagnostic := <-status
	stop()
	_ = cmd.Wait()
	if parent.Err() != nil {
		return parent.Err()
	}
	if diagnostic != disconnected {
		return diagnostic
	}
	return result
}
