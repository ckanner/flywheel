package channel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/task"
)

// Only the local operator binds an official app, a conversation and its
// members to a repository. A mention, display name or message is never an ID.
type LarkRule struct {
	Profile string         `json:"profile"`
	AppID   string         `json:"app_id"`
	Program string         `json:"program,omitempty"`
	Chats   []Conversation `json:"chats"`
}
type Conversation struct {
	Repo    string   `json:"repo"`
	Chat    string   `json:"chat_id"`
	Owner   string   `json:"owner,omitempty"`
	Senders []string `json:"senders,omitempty"`
	Build   bool     `json:"build"`
	Return  bool     `json:"return"`
}

var (
	larkProfile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	identifier  = regexp.MustCompile(`^[a-z]+_[A-Za-z0-9_-]{8,96}$`)
)

func larkID(id, prefix string) bool {
	return strings.HasPrefix(id, prefix+"_") && identifier.MatchString(id)
}
func (v *LarkRule) validate() error {
	if v == nil || !larkProfile.MatchString(v.Profile) || !larkID(v.AppID, "cli") || len(v.Chats) == 0 || v.Program != "" && (!filepath.IsAbs(v.Program) || !incomingString(v.Program)) {
		return errors.New("请核对飞书配置、应用和接收范围")
	}
	known := map[string]bool{}
	for _, c := range v.Chats {
		if !larkID(c.Chat, "oc") || known[c.Chat] || !repository(c.Repo) || c.Owner == "" && (c.Build || len(c.Senders) == 0) || c.Owner != "" && !larkID(c.Owner, "ou") {
			return errors.New("要为每个飞书会话单独指定项目和发送人名单，开工还要指定本人")
		}
		known[c.Chat] = true
		names := map[string]bool{c.Owner: true}
		for _, name := range c.Senders {
			if !larkID(name, "ou") || names[name] {
				return errors.New("核对会话内的发送者编号")
			}
			names[name] = true
		}
	}
	return nil
}
func (v *LarkRule) chat(chat string) *Conversation {
	if v != nil {
		for i := range v.Chats {
			if v.Chats[i].Chat == chat {
				return &v.Chats[i]
			}
		}
	}
	return nil
}
func (v *LarkRule) key(c *Conversation) string { return sum([]any{v.Profile, v.AppID, v.Program, c}) }
func (c *Conversation) allows(who string) bool {
	return c != nil && who != "" && (who == c.Owner || slices.Contains(c.Senders, who))
}
func (c *Conversation) request(actor, text string) (build, ok bool) {
	if !c.allows(actor) {
		return false, false
	}
	for _, verb := range []string{"飞轮 查 ", "飞轮 做 "} {
		if rest, ok := strings.CutPrefix(text, verb); ok && strings.TrimSpace(rest) != "" {
			build := verb == "飞轮 做 "
			return build, !build || c.Build && c.Owner == actor
		}
	}
	return false, false
}

func (d *Driver) binding(r Route) *Conversation {
	v := d.Rules.Lark
	c := v.chat(r.Chat)
	if c == nil || r.Source != "lark" || r.Account != v.key(c) || r.Repo != c.Repo || !larkID(r.Root, "om") || r.Topic != "chat/"+r.Chat+"/"+r.Root || r.Task != identity("L", r.Topic) {
		return nil
	}
	return c
}
func (d *Driver) enabled(r Route) bool {
	c := d.binding(r)
	return c != nil && c.Return && d.Lark != nil
}
func (v *LarkRule) material(f Frame) (flow.Material, *Conversation) {
	c := v.chat(f.Chat)
	var text string
	if !c.allows(f.Actor) || f.Identity != v.AppID || f.Kind != v.key(c) || !larkID(f.Root, "om") || !larkID(f.ID, "om") || task.DecodeInput(f.Payload, &text) != nil {
		return flow.Material{}, nil
	}
	m := flow.Material{Source: "lark", Identity: strings.Join([]string{v.AppID, f.Chat, f.Root}, "/"), Actor: f.Actor, Event: f.ID, Text: text}
	if !m.Valid() {
		return flow.Material{}, nil
	}
	return m, c
}
func (d *Driver) root(r *Route, f Frame) (flow.Material, bool) {
	m, c := d.Rules.Lark.material(f)
	if c == nil || f.Root != f.ID || f.topic() != r.Topic {
		return m, false
	}
	build, ok := c.request(f.Actor, m.Text)
	if !ok {
		return m, false
	}
	r.Chat, r.Root, r.Account = f.Chat, f.Root, f.Kind
	r.Source, r.Repo, r.Task, r.Build = "lark", c.Repo, identity("L", r.Topic), build
	r.Bodies = map[string]bool{sum(m.Text): true}
	return m, true
}
func (d *Driver) supplement(r *Route, f Frame) *flow.Material {
	m, c := d.Rules.Lark.material(f)
	if c == nil || c != d.binding(*r) || f.Root != r.Root || f.ID == r.Root || r.Bodies[sum(m.Text)] {
		return nil
	}
	if r.Bodies == nil {
		r.Bodies = map[string]bool{}
	}
	r.Bodies[sum(m.Text)] = true
	return &m
}

// A public reply is made of constants plus an evidence count. No substring
// of a message, report, command, log or identifier may appear by interpolation.
func (o Observation) public() (string, bool) {
	if o.State == nil || o.State.Stopped || !o.State.FinishedStudy() || o.Paper == "" || o.State.Study.Paper != o.Paper {
		return "", false
	}
	a := o.Answer
	outcome := map[string]string{report.Answer: "已核对问题", report.Confirmed: "已确认故障原因", report.Possible: "存在可疑原因，尚待确认", report.Healthy: "未发现故障", report.Unknown: "现有信息不足，暂时无法确定"}[a.Outcome]
	if outcome == "" {
		return "", false
	}
	result := map[string]string{"success": "最终结果成功", "failure": "最终结果失败"}[a.Final]
	if result != "" {
		outcome += "，" + result
	}
	process := map[string]string{"failed": "处理过程曾失败", "slow": "处理缓慢", "retry": "处理时有重试", "fallback": "使用了兜底途径"}[a.Process]
	if process != "" {
		outcome += "，" + process
	}
	return fmt.Sprintf("%s。已核对 %d 条证据。", outcome, len(a.Evidence)), true
}

type Reply struct {
	Paper, Digest, Key, Text string
	Since                    int64
}

func (d *Driver) reply(ctx context.Context, r Route) error {
	if r.Build || !d.enabled(r) || r.Lost {
		return nil
	}
	if p := r.Returning; p != nil {
		// At most one receipt lookup per connection. Even an absent
		// receipt cannot turn recovery into a history poller or a resend.
		d.mu.Lock()
		if d.receipts == nil {
			d.receipts = map[string]bool{}
		}
		checked := d.receipts[p.Key]
		d.receipts[p.Key] = true
		d.mu.Unlock()
		if checked {
			return nil
		}
		// With an uncertain remote outcome, reconcile against the original
		// thread. Absence alone does not prove the write failed.
		yes, e := d.Lark.Received(ctx, r.Chat, r.Root, *p)
		if e != nil {
			return e
		}
		if !yes {
			return nil
		}
		r.sent()
		return d.Store.record(Entry{}, &r, "")
	}
	o, e := d.Tasks.Inspect(ctx, r)
	if e != nil {
		return e
	}
	if o.Instance != r.Instance {
		return errors.New("飞书任务已更换")
	}
	msg, ok := o.public()
	if !ok || sum(msg) == r.Sent {
		return nil
	}
	now, e := d.Tasks.Inspect(ctx, r)
	if e != nil {
		return e
	}
	check, ok := now.public()
	if !ok || now.Instance != r.Instance || now.Paper != o.Paper || check != msg || !d.ready(r) {
		return nil
	}
	if e = d.Lark.Check(ctx); e != nil {
		return e
	}
	r.Returning = &Reply{Paper: o.Paper, Digest: sum(msg), Key: "fw-" + sum([]string{r.Instance, r.Topic, o.Paper, msg})[:40], Text: msg, Since: d.now().UnixMilli()}
	r.Problem = "飞书回执待核对"
	if e = d.Store.record(Entry{}, &r, ""); e != nil {
		return e
	}
	if e = d.Lark.Reply(ctx, r.Root, *r.Returning); e != nil {
		return e
	}
	r.sent()
	return d.Store.record(Entry{}, &r, "")
}
func (r *Route) sent() {
	r.Last, r.Sent, r.Completed = r.Returning.Paper, r.Returning.Digest, true
	r.Returning, r.Problem = nil, ""
}

// Inbox shows the locally attributed message and delivery state, including
// duplicates which were recorded without re-opening or nudging the client.
type Letter struct {
	From, ID, Status, Text string
	At                     int64
}

func (s *Store) Inbox(id, instance string) ([]Letter, error) {
	x, e := s.snapshot()
	if e != nil {
		return nil, e
	}
	var route Route
	for _, r := range x.Routes {
		if r.Task == id && r.Instance == instance && r.Source == "lark" && r.Started {
			route = r
			break
		}
	}
	if route.First == "" || !task.ValidInstance(instance) {
		return nil, errors.New("本次任务没有飞书收件夹")
	}
	var events []Entry
	for _, p := range x.Seen {
		if p.Topic == route.Topic {
			events = append(events, p)
		}
	}
	slices.SortFunc(events, func(a, b Entry) int {
		if a.Order < b.Order {
			return -1
		}
		if a.Order > b.Order {
			return 1
		}
		return 0
	})
	var rows []Letter
	for _, p := range events {
		f, e := s.frame(p)
		var text string
		if e != nil || f.Kind != route.Account || f.Chat != route.Chat || f.Root != route.Root || task.DecodeInput(f.Payload, &text) != nil {
			return nil, errors.New("收件夹中有无法核对的消息")
		}
		rows = append(rows, Letter{f.Actor, f.ID, p.Status, text, f.Latest})
	}
	return rows, nil
}
