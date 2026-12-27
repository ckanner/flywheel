package seat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

// Reply captures only the structured answer and accounting fields. The
// developer's conversation is never part of a review request.
type Reply struct {
	Body    json.RawMessage
	Session string
	Usage   json.RawMessage
	MS      int64
}
type limited struct {
	buf  bytes.Buffer
	lost bool
}

func (b *limited) Write(p []byte) (int, error) {
	n := min(len(p), max(0, 16<<20-b.buf.Len()))
	if n != len(p) {
		b.lost = true
	}
	b.buf.Write(p[:n])
	return len(p), nil
}

type ClientError struct {
	Door   string
	Reason string
}

func (e ClientError) Error() string { return e.Door + " " + e.Reason }
func reason(raw string) string {
	s := strings.ToLower(raw)
	for _, p := range []struct{ word, txt string }{
		{"rate_limit", "额度或限流"}, {"usage limit", "额度或限流"}, {"quota", "额度或限流"}, {"rate limit", "额度或限流"},
		{"not logged in", "请登录"}, {"login required", "请登录"}, {"not authenticated", "请登录"}, {"unauthorized", "请登录"}, {"sign in", "请登录"},
		{"context length", "上下文不足"}, {"context window", "上下文不足"}, {"timed out", "等待超时"}, {"sandbox", "沙箱或权限错误"},
	} {
		if strings.Contains(s, p.word) {
			return p.txt
		}
	}
	return "客户端没有交回完整结果"
}

func (r Request) Ask(ctx context.Context, schema []byte) (Reply, error) {
	var z Reply
	if len(schema) == 0 || strings.TrimSpace(r.Prompt) == "" || len(r.Prompt) > 100<<10 {
		return z, fmt.Errorf("缺少结构化请求或提示超过 100 KiB")
	}
	if _, err := os.Lstat(filepath.Join(r.Dir, "reply.json")); !os.IsNotExist(err) {
		return z, errors.New("结果目录不能重复使用")
	}
	c, e := r.Start(schema)
	if e != nil {
		return z, e
	}
	if e = r.Prepare(c); e != nil {
		return z, e
	}
	if err := os.MkdirAll(r.Dir, 0700); err != nil {
		return z, err
	}
	var out, diag limited
	begin := time.Now()
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = c.Env, r.Tree, &out, &diag
	cmd.WaitDelay = 2 * time.Second
	e = cmd.Run()
	if ctx.Err() != nil {
		return z, ctx.Err()
	}
	if out.lost || diag.lost {
		return z, errors.New("客户端输出超过上限，不采用部分输出")
	}
	if e != nil {
		var exit *exec.ExitError
		if !errors.As(e, &exit) {
			return z, e
		}
		return z, ClientError{r.Client.Door, reason(diag.buf.String() + "\n" + out.buf.String())}
	}
	res, e := r.decodeReply(out.buf.Bytes())
	res.MS = time.Since(begin).Milliseconds()
	if e != nil {
		return z, e
	}
	if r.Session != "" && res.Session != "" && res.Session != r.Session {
		return z, errors.New("恢复的会话编号不一致")
	}
	// Do not accept null, a markdown fence, duplicate keys, or a partial answer.
	var fields map[string]json.RawMessage
	if task.DecodeInput(res.Body, &fields) != nil || len(fields) == 0 {
		return z, errors.New("需要一个完整的结构化回答")
	}
	return res, nil
}
func (r Request) decodeReply(raw []byte) (Reply, error) {
	var v Reply
	switch r.Client.Door {
	case "codex":
		complete := false
		for line := range bytes.Lines(raw) {
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			var event struct {
				Type   string
				Thread string `json:"thread_id"`
				Usage  json.RawMessage
			}
			if err := json.Unmarshal(line, &event); err != nil {
				return v, errors.New("Codex 事件格式无效")
			}
			switch event.Type {
			case "thread.started":
				v.Session = event.Thread
			case "turn.completed":
				complete = true
				v.Usage = event.Usage
			case "turn.failed":
				return v, ClientError{"codex", reason(string(line))}
			}
		}
		if !complete || v.Session == "" {
			return v, errors.New("Codex 没有完整的会话和回合记录")
		}
		path := filepath.Join(r.Dir, "reply.json")
		st, e := os.Lstat(path)
		if e != nil || !st.Mode().IsRegular() {
			return v, errors.New("缺少本次 Codex 回答文件")
		}
		v.Body, e = task.ReadFile(path, 2<<20)
		if e != nil {
			return v, e
		}
	case "claude":
		var payload struct {
			Type, Subtype string
			Error         bool            `json:"is_error"`
			Session       string          `json:"session_id"`
			Body          json.RawMessage `json:"structured_output"`
			Usage         json.RawMessage
		}
		if json.Unmarshal(raw, &payload) != nil || payload.Type != "result" || payload.Subtype != "success" || payload.Error {
			return v, ClientError{"claude", reason(string(raw))}
		}
		v.Body, v.Session, v.Usage = payload.Body, payload.Session, payload.Usage
	case "agy":
		var payload struct {
			Status   string
			Session  string `json:"conversation_id"`
			Response json.RawMessage
			Usage    json.RawMessage
		}
		if json.Unmarshal(raw, &payload) != nil || payload.Status != "SUCCESS" {
			return v, ClientError{"agy", reason(string(raw))}
		}
		v.Body, v.Session, v.Usage = payload.Response, payload.Session, payload.Usage
		var embedded string
		if json.Unmarshal(v.Body, &embedded) == nil {
			v.Body = []byte(embedded)
		}
	default:
		return v, errors.New("未知客户端")
	}
	if len(v.Body) > 2<<20 || v.Session == "" {
		return v, errors.New("结构化结果过大或没有会话号")
	}
	return v, nil
}
