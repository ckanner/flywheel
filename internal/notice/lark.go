// Package notice sends a fixed, private one-line reminder. Neither project
// text nor client output is accepted as a message or an address.
package notice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

type Config struct {
	Profile   string `toml:"profile"`
	As        string `toml:"as"`
	Recipient string `toml:"recipient"`
	Program   string `toml:"program"`
}

var (
	recipient = regexp.MustCompile(`^ou_[A-Za-z0-9_-]{8,80}$`)
	profile   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	taskName  = regexp.MustCompile(`^(?:[A-Z][0-9]{1,8}|F[0-9a-f]{16})$`)
)

func (c Config) Check() error {
	if !profile.MatchString(c.Profile) || !recipient.MatchString(c.Recipient) || c.As != "bot" && c.As != "user" || c.Program != "" && (!filepath.IsAbs(c.Program) || strings.ContainsAny(c.Program, "\r\n\000")) {
		return errors.New("请在私有配置里指定飞书应用、身份和个人收件人")
	}
	return nil
}
func hash(v any) string         { return fmt.Sprintf("%x", sha256.Sum256(task.JSON(v))) }
func (c Config) Digest() string { return hash(c) }
func Key(instance string, n task.Notice) string {
	return "fw-" + hash([]any{instance, n.Topic, n.Since, n.Version})[:40]
}
func Alias(id string) string {
	if taskName.MatchString(id) {
		return id
	}
	return "#" + hash(id)[:10]
}

var topics = map[string]string{
	"plan": "等你批准约定", "amend": "等你确认约定变更", "choice": "有取舍等你定", "dispute": "有分歧等你裁定", "stuck": "进展停滞，等你定方向",
	"deliver": "等你验收交付", "quota": "额度暂停，等恢复或由你选择", "auth": "请在官方客户端登录", "budget": "等你确认是否增加预算",
	"service": "客户端需要处理", "check": "请检查运行环境", "report": "排查已有结论", "design": "等你确认设计稿",
}

func Text(id, topic string) (string, error) {
	what, ok := topics[topic]
	if !ok {
		return "", errors.New("没有对应的提醒类型")
	}
	return "飞轮 " + Alias(id) + " · " + what + "。请打开 Rex。", nil
}

func (c Config) Arguments(instance, id string, n task.Notice) ([]string, error) {
	if e := c.Check(); e != nil {
		return nil, e
	}
	if instance == "" || n.Since < 1 || n.Target != c.Digest() || n.Status != "sending" {
		return nil, errors.New("提醒版本或目标已变化")
	}
	msg, e := Text(id, n.Topic)
	if e != nil {
		return nil, e
	}
	return []string{"im", "+messages-send", "--profile", c.Profile, "--as", c.As, "--user-id", c.Recipient, "--idempotency-key", Key(instance, n), "--text", msg, "--format", "json"}, nil
}

type bounded struct {
	bytes.Buffer
	overflow bool
}

func (b *bounded) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 1<<20 {
		b.overflow = true
		return len(p), nil
	}
	return b.Buffer.Write(p)
}
func (c Config) Send(ctx context.Context, instance, id string, n task.Notice) string {
	args, e := c.Arguments(instance, id, n)
	if e != nil {
		return "changed"
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	name := c.Program
	if name == "" {
		name = "lark-cli"
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	for _, key := range []string{"HOME", "PATH", "USER", "TMPDIR", "LANG"} {
		if s := os.Getenv(key); s != "" {
			cmd.Env = append(cmd.Env, key+"="+s)
		}
	}
	cmd.Env = append(cmd.Env, "LARKSUITE_CLI_NO_UPDATE_NOTIFIER=1", "LARKSUITE_CLI_NO_SKILLS_NOTIFIER=1")
	var stdout bounded
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if e = cmd.Run(); e != nil {
		var ex *exec.ExitError
		if errors.As(e, &ex) && ex.ExitCode() == 10 {
			return "confirmation"
		}
		return "failed"
	}
	var v struct {
		OK       bool
		Identity string
		Dry      bool `json:"dry_run"`
		Data     struct {
			ID string `json:"message_id"`
		}
	}
	if stdout.overflow || json.Unmarshal(stdout.Bytes(), &v) != nil || !v.OK || v.Dry || v.Identity != c.As || !strings.HasPrefix(v.Data.ID, "om_") {
		return "unconfirmed"
	}
	return "sent"
}
