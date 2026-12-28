package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/seat"
	"github.com/ckanner/flywheel/internal/task"
)

// This is a foreground diagnostic, outside any task or project. A bare
// invocation checks installation only. Never infer --live from configuration.
func doctor(args []string, out io.Writer) error {
	doors := []string{"claude", "codex", "agy"}
	live := len(args) > 0 && args[0] == "--live"
	if live {
		args = args[1:]
	}
	if len(args) > 1 || (len(args) == 1 && !slices.Contains(doors, args[0])) {
		return errors.New("用法 fw doctor [--live] [claude|codex|agy]")
	}
	if len(args) == 1 {
		doors = args
	}
	task.Init("doctor", "doctor")
	cfg, err := seat.LoadConfig(task.Home)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	defer stop()
	var problems []error
	switch os.Getenv("FW_HOST") {
	case "none":
		fmt.Fprintln(out, "Rex · 已跳过（FW_HOST=none）")
	case "", "rex":
		if os.Getenv("REX_SERVER") == "" {
			problems = append(problems, errors.New("Rex · 需要明确设置 REX_SERVER"))
		} else if e := task.Try(func() { host.FromEnv().CheckVersion() }); e != nil {
			problems = append(problems, fmt.Errorf("Rex · %w", e))
		} else {
			fmt.Fprintln(out, "Rex · 服务接口版次符合要求")
		}
	default:
		return errors.New("未知的 FW_HOST")
	}
	if !live {
		fmt.Fprintln(out, "只检查本机程序和配置，未调用模型")
	}
	for _, door := range doors {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		cli, _, e := cfg.Pair("日常", door)
		r := seat.Request{Home: task.Home, User: os.Getenv("HOME"), Binary: task.Self, Client: cli, Role: "review"}
		if e == nil {
			_, e = exec.LookPath(cli.Command[0])
		}
		if e == nil && door == "codex" {
			e = r.VerifyHooks()
		}
		if e == nil && live {
			fmt.Fprintf(out, "%s · 实测启动、退回和交回，最多三次调用\n", door)
			e = checkSession(ctx, r, seat.Request.Ask)
		}
		if e != nil {
			problems = append(problems, fmt.Errorf("%s · %w", door, e))
			continue
		}
		if live {
			fmt.Fprintf(out, "%s · 同一会话三次结构化回答通过\n", door)
		} else {
			fmt.Fprintf(out, "%s · 程序和本地配置可用\n", door)
		}
	}
	return errors.Join(problems...)
}

type diagnosticAnswer struct {
	Tag  string `json:"tag"`
	Word string `json:"word"`
}

// Only the first prompt contains the challenge. A client that silently
// starts a new session on resume must not receive credit for a fresh answer.
func checkSession(ctx context.Context, r seat.Request, ask func(seat.Request, context.Context, []byte) (seat.Reply, error)) error {
	root, e := os.MkdirTemp("", "fw-doctor-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(root)
	r.Tree = filepath.Join(root, "empty")
	if e = os.Mkdir(r.Tree, 0700); e != nil {
		return e
	}
	_, tag, _ := strings.Cut(task.Token(), "-")
	prompts := []string{
		"首次练习。记住标记 " + tag + "，tag 填此标记，word 填 draft。",
		"退回练习。tag 保持首次标记，word 改成 fixed。",
		"最终交回。tag 保持首次标记，word 填 done。",
	}
	for i, text := range prompts {
		if err := ctx.Err(); err != nil {
			return err
		}
		r.Dir = filepath.Join(root, task.Num(i+1))
		r.Prompt = text + "不要使用工具或访问文件。只交一个符合指定格式的 JSON 对象。"
		call, cancel := context.WithTimeout(ctx, 2*time.Minute)
		v, err := ask(r, call, seat.Schema[diagnosticAnswer]())
		cancel()
		if err != nil {
			return fmt.Errorf("第 %d 次调用失败，%w", i+1, err)
		}
		a, err := seat.DecodeAnswer[diagnosticAnswer](v.Body)
		if err != nil || a.Tag != tag || a.Word != []string{"draft", "fixed", "done"}[i] || v.Session == "" || (i > 0 && v.Session != r.Session) {
			return fmt.Errorf("第 %d 次会话或结构化结果不符", i+1)
		}
		r.Session = v.Session
	}
	return nil
}
