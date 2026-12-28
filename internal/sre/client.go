// Package sre is a narrow local adapter for the installed operator tools.
// The same release supplies the admission predicate, prefetchers, guard,
// service integrations and validator. It remains optional for ordinary work.
package sre

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ckanner/flywheel/internal/agreement"
	"github.com/ckanner/flywheel/internal/evidence"
	"github.com/ckanner/flywheel/internal/task"
)

//go:embed bridge.mjs
var bridge string

type Config struct {
	Plugin, Node, Workspace, Settings, State string
	permit                                   Permit
}

func Load(home string) (Config, error) {
	var c Config
	p, e := Require(home)
	if e != nil {
		return c, e
	}
	b, err := evidence.Read(home, "sre.json", 64<<10)
	if err != nil {
		return c, err
	}
	if e := task.DecodeInput(b, &c); e != nil {
		return c, e
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if e := d.Decode(&c); e != nil {
		return c, e
	}
	if c.State != "" {
		return c, errors.New("由程序建立独立的中枢状态目录")
	}
	c.State = filepath.Join(home, "inbound", "sdk")
	for _, p := range []string{c.Plugin, c.Workspace, c.State} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || strings.ContainsAny(p, "\x00\r\n") {
			return c, errors.New("需要插件和运维工作区的绝对路径")
		}
	}
	if c.Node == "" {
		c.Node = "node"
	}
	if c.Node != "node" && !filepath.IsAbs(c.Node) || c.Settings != "" && !filepath.IsAbs(c.Settings) {
		return c, errors.New("请使用绝对路径指定程序和设置")
	}
	c.permit = p
	return c, nil
}
func (c Config) Check() error { return c.permit.Check() }

func (c Config) Digest() string { return agreement.Digest(string(task.JSON(c))) }

type reply struct {
	buf   bytes.Buffer
	limit int
	lost  bool
}

func (w *reply) Write(p []byte) (int, error) {
	n := min(len(p), w.limit-w.buf.Len())
	if n < len(p) {
		w.lost = true
	}
	w.buf.Write(p[:n])
	return len(p), nil
}

type Version struct {
	Version, Build string
	Tools          []string
}

var ErrLost = errors.New("中枢不承认这次认领")
var ErrUnavailable = errors.New("运维查询服务未就绪或回执不完整")

func (c Config) command(ctx context.Context, op string, in any) *exec.Cmd {
	body := task.JSON(map[string]any{"op": op, "config": c, "input": in})
	cmd := exec.CommandContext(ctx, c.Node, "--input-type=module", "--eval", bridge)
	cmd.Stdin = bytes.NewReader(body)
	cmd.Dir = c.Plugin
	cmd.WaitDelay = 2 * time.Second
	for _, k := range []string{"HOME", "TMPDIR", "PATH", "USER", "LANG", "LC_ALL", "HUB_CLIENT_TOKEN", "SOPS_AGE_KEY_FILE"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	return cmd
}
func (c Config) run(ctx context.Context, op string, in, out any) error {
	if e := c.Check(); e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := c.command(ctx, op, in)
	b := &reply{limit: 4 << 20}
	cmd.Stdout = b
	cmd.Stderr = io.Discard
	if e := cmd.Run(); e != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(e, &exit) && exit.ExitCode() == 9 {
			return ErrLost
		}
		return ErrUnavailable
	}
	if b.lost || task.DecodeInput(b.buf.Bytes(), out) != nil {
		return ErrUnavailable
	}
	return nil
}
func (c Config) Version(ctx context.Context) (v Version, e error) {
	e = c.run(ctx, "version", nil, &v)
	if e == nil && (len(v.Build) != 64 || v.Version == "" || !slices.Equal(v.Tools, readTools)) {
		e = ErrUnavailable
	}
	return
}
func (c Config) Eligible(ctx context.Context, episode json.RawMessage, at time.Time) (bool, error) {
	var v struct{ Eligible bool }
	e := c.run(ctx, "gate", map[string]any{"episode": episode, "now": at.UnixMilli()}, &v)
	return v.Eligible, e
}
func (c Config) Guard(ctx context.Context, command string) error {
	var v struct{ Allowed bool }
	if err := c.run(ctx, "guard", map[string]string{"command": command}, &v); err != nil {
		return err
	}
	if !v.Allowed {
		return errors.New("调查只允许读取和隔离副本试验")
	}
	return nil
}
func (c Config) Prefetch(ctx context.Context, kind string, episode, history json.RawMessage) (json.RawMessage, error) {
	if kind != "facts" && kind != "context" {
		return nil, errors.New("未知现场项目")
	}
	var v json.RawMessage
	e := c.run(ctx, kind, map[string]json.RawMessage{"episode": episode, "history": history}, &v)
	return v, e
}

var readTools = []string{"grafana_query_metrics", "grafana_query_logs", "alert_get_context", "feishu_get_thread_messages"}

func (c Config) Query(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	if !slices.Contains(readTools, name) || !json.Valid(args) {
		return nil, errors.New("不支持的只读查询")
	}
	var result json.RawMessage
	e := c.run(ctx, "query", map[string]any{"name": name, "args": args}, &result)
	return result, e
}

// Card binds the reviewed evidence to the exact projection the hub stores.
// The validator translates causal evidence and blockers into hypotheses.
type Card struct {
	Source, Wire json.RawMessage
}

func (c Config) Validate(ctx context.Context, analysis any) (Card, error) {
	card := Card{Source: task.JSON(analysis)}
	e := c.run(ctx, "validate", card.Source, &card.Wire)
	return card, e
}

// Stream leaves the cursor to the durable consumer. Advancing it inside
// a WebSocket callback could lose the event during initial task creation.
func (c Config) Stream(ctx context.Context, boot string, seq int64, receive func([]byte) error) error {
	return c.StreamWithIssues(ctx, boot, seq, "", receive)
}

func (c Config) StreamWithIssues(ctx context.Context, boot string, seq int64, key string, receive func([]byte) error) error {
	if e := c.Check(); e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := c.command(ctx, "stream", map[string]any{"boot": boot, "seq": seq, "issueToken": key})
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		return e
	}
	if e = cmd.Start(); e != nil {
		return e
	}
	scanner := bufio.NewScanner(pipe)
	scanner.Buffer(nil, 2<<20)
	for scanner.Scan() {
		if e = c.Check(); e == nil {
			e = receive(slices.Clone(scanner.Bytes()))
		}
		if e != nil {
			cancel()
			break
		}
	}
	if scanner.Err() != nil {
		cancel()
		e = fmt.Errorf("中枢帧过长或不完整 %w", scanner.Err())
	}
	result := cmd.Wait()
	if e != nil {
		return e
	}
	if result != nil {
		return ErrUnavailable
	}
	return io.EOF
}

type Lease struct {
	Completed        bool `json:",omitempty"`
	EpisodeID        string
	LeaseToken       string
	LeaseExpiresAtMS int64
	OK               bool
}

func (c Config) Claim(ctx context.Context, id, worker, session string) (Lease, error) {
	var v Lease
	e := c.run(ctx, "claim", map[string]any{"id": id, "body": map[string]any{"workerId": worker, "sessionId": session, "ttlSeconds": 180}}, &v)
	if e == nil && (!v.OK || v.LeaseToken == "" || v.EpisodeID != id || v.LeaseExpiresAtMS <= time.Now().UnixMilli()) {
		e = ErrLost
	}
	return v, e
}
func (c Config) Renew(ctx context.Context, v Lease, worker, session string) (Lease, error) {
	if v.Completed || !v.OK || v.LeaseToken == "" || v.LeaseExpiresAtMS <= time.Now().UnixMilli() {
		return Lease{}, ErrLost
	}
	var receipt Lease
	e := c.run(ctx, "renew", map[string]any{"id": v.EpisodeID, "body": map[string]any{"workerId": worker, "sessionId": session, "leaseToken": v.LeaseToken, "ttlSeconds": 180}}, &receipt)
	if e == nil && (!receipt.OK || receipt.EpisodeID != "" && receipt.EpisodeID != v.EpisodeID || receipt.LeaseExpiresAtMS <= time.Now().UnixMilli()) {
		e = ErrLost
	}
	if receipt.LeaseToken != "" {
		v.LeaseToken = receipt.LeaseToken
	}
	v.LeaseExpiresAtMS = receipt.LeaseExpiresAtMS
	return v, e
}
func (c Config) Complete(ctx context.Context, v Lease, worker string, card Card) error {
	if v.LeaseExpiresAtMS <= time.Now().UnixMilli() || !v.OK || v.LeaseToken == "" {
		return ErrLost
	}
	return c.submit(ctx, v, worker, card)
}

// After the first confirmed completion the hub no longer renews this lease.
// Only the same owner and original capability can amend that same card.
// A missing or conflicting record disarms the route. Never send a fallback
// anchor that could create a record after the hub has forgotten it.
func (c Config) Update(ctx context.Context, v Lease, worker string, card Card) error {
	if !v.Completed || !v.OK || v.LeaseToken == "" || v.EpisodeID == "" {
		return ErrLost
	}
	return c.submit(ctx, v, worker, card)
}
func (c Config) submit(ctx context.Context, v Lease, worker string, card Card) error {
	var receipt struct {
		OK        bool
		EpisodeID string
	}
	if e := c.run(ctx, "complete", map[string]any{"id": v.EpisodeID, "expected": card.Wire, "body": map[string]any{"workerId": worker, "leaseToken": v.LeaseToken, "analysis": card.Source}}, &receipt); e != nil {
		return e
	}
	if !receipt.OK || receipt.EpisodeID != "" && receipt.EpisodeID != v.EpisodeID {
		return ErrLost
	}
	return nil
}

// Receipt reads only the ownership and analysis of this episode. It never
// sends a replacement when the original card has vanished.
type Receipt struct {
	EpisodeID, ChatID, CardMessageID, ClaimedBy, TriageState string
	Analysis                                                 json.RawMessage
}

func (c Config) Receipt(ctx context.Context, id string) (r Receipt, e error) {
	e = c.run(ctx, "receipt", map[string]string{"id": id}, &r)
	if e == nil && (r.EpisodeID != id || r.TriageState == "") {
		e = ErrUnavailable
	}
	return
}
