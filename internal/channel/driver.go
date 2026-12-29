package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/issue"
	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

// Tasks owns local side effects. Open and Follow reconcile with the original
// task instance on retry. External commands never enter this interface.
type Tasks interface {
	Open(context.Context, Launch) (string, error)
	Follow(context.Context, Route, string) error
	Inspect(context.Context, Route) (Observation, error)
}
type Hub interface {
	Check() error
	Receipt(context.Context, string) (sre.Receipt, error)
	Eligible(context.Context, json.RawMessage, time.Time) (bool, error)
	Claim(context.Context, string, string, string) (sre.Lease, error)
	Renew(context.Context, sre.Lease, string, string) (sre.Lease, error)
	Validate(context.Context, any) (sre.Card, error)
	Complete(context.Context, sre.Lease, string, sre.Card) error
	Update(context.Context, sre.Lease, string, sre.Card) error
}
type Observation struct {
	Instance, Paper string
	State           *task.State
	Scene           report.Record
	Answer          report.Finding
}
type Driver struct {
	receipts map[string]bool
	Lark     Messenger
	Home     string
	Rules    Rules
	Store    *Store
	Tasks    Tasks
	GitHub   issue.Call
	Hub      Hub
	Now      func() time.Time
	mu       sync.Mutex
	working  map[string]bool
	errors   map[string]time.Time
	checked  map[string]time.Time
}

func (d *Driver) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

const workers = 8

func (d *Driver) reserve(job pending, wait bool) bool {
	topic := job.Topic
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.working == nil {
		d.working = map[string]bool{}
		d.errors = map[string]time.Time{}
		d.checked = map[string]time.Time{}
	}
	if d.working[topic] || d.now().Before(d.errors[topic]) {
		return false
	}
	if len(d.working) >= workers {
		return false
	}
	if !wait && job.Key == "" && job.Route != nil && job.Route.Completed && job.Route.Pending == nil {
		if d.now().Before(d.checked[topic].Add(30 * time.Second)) {
			return false
		}
		d.checked[topic] = d.now()
	}
	d.working[topic] = true
	return true
}
func (d *Driver) release(topic string, e error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.working, topic)
	if e != nil {
		d.errors[topic] = d.now().Add(5 * time.Second)
	} else {
		delete(d.errors, topic)
	}
}

type pending struct {
	Entry
	Route *Route
}

func (d *Driver) work() ([]pending, error) {
	v, e := d.Store.snapshot()
	if e != nil {
		return nil, e
	}
	var out []pending
	active := map[string]bool{}
	for _, p := range v.Queue {
		// A shared index may contain alert work from a prior activation.
		// Keep it durable without consuming it or blocking the issue feed.
		if d.Rules.Alerts == nil && strings.HasPrefix(p.Topic, "alert/") {
			continue
		}
		if active[p.Topic] {
			continue
		}
		active[p.Topic] = true
		x := pending{Entry: p}
		if r, ok := v.Routes[p.Topic]; ok {
			x.Route = &r
		}
		out = append(out, x)
	}
	for key, r := range v.Routes {
		if r.Source == "alert" && d.Rules.Alerts == nil {
			continue
		}
		if active[key] || r.Lost || !r.Started || r.Source != "alert" && !(r.Source == "lark" && !r.Build && d.enabled(r)) {
			continue
		}
		out = append(out, pending{Entry: Entry{Topic: key}, Route: &r})
	}
	// Protect in-flight leases when a catch-up delivers a long queue of
	// independent topics. Unscheduled work stays on disk in arrival order.
	now := d.now().UnixMilli()
	priority := func(p pending) int {
		if r := p.Route; r != nil && !r.Lost && r.Source == "alert" && (r.Pending != nil || !r.Completed && r.Lease.OK && r.RenewAt <= now) {
			return 0
		}
		if p.Key != "" {
			return 1
		}
		if p.Route != nil && !p.Route.Completed {
			return 2
		}
		return 3
	}
	slices.SortStableFunc(out, func(a, b pending) int { return priority(a) - priority(b) })
	return out, nil
}

// The receiver can continue committing frames while a lease or a task
// launch is in flight. A slow repository never holds another topic's lease.
func (d *Driver) Pump(ctx context.Context, wait bool, wg *sync.WaitGroup, notify func(error)) error {
	jobs, e := d.work()
	if e != nil {
		return e
	}
	for _, job := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !d.reserve(job, wait) {
			continue
		}
		run := func() {
			e := d.claimWork(ctx, job)
			d.release(job.Topic, e)
			if e != nil && notify != nil {
				id := job.Task
				if job.Route != nil {
					id = job.Route.Task
				}
				what := "接收或交接未完成，将重试"
				if errors.Is(e, errOnCallBusy) {
					what = "本机值班插件可能正在接告警，暂不认领，稍后重试。可用 fw oncall 查看关联的 issue"
				}
				notify(Problem{id, what})
			}
		}
		if wait {
			run()
		} else {
			wg.Go(run)
		}
	}
	return nil
}

func (d *Driver) canHandOff(r *Route) error {
	if r.Source == "alert" {
		return d.Hub.Check() // own verified the hub and the route
	}
	return nil
}

func (d *Driver) handle(ctx context.Context, j pending) error {
	p, r := j.Entry, j.Route
	if r != nil && r.Lost {
		if p.Key == "" {
			return nil
		}
		return d.Store.record(p, r, "lost")
	}
	if r != nil && r.Source == "lark" && d.binding(*r) == nil {
		return errors.New("飞书话题的授权已变更，保留已接收的事件")
	}
	if r != nil && r.Source == "alert" {
		if e := d.own(ctx, p, r); e != nil || r.Lost {
			return e
		}
	}
	if p.Key == "" {
		if r.Source == "lark" {
			return d.reply(ctx, *r)
		}
		return d.publish(ctx, *r)
	}
	f, e := d.Store.frame(p)
	if e != nil {
		return e
	}
	if r == nil {
		r, e = d.route(ctx, p, f)
		if e != nil {
			return e
		}
		if r == nil {
			return d.Store.record(p, nil, "ignored")
		}
		// Persist ownership before the first network write or task launch.
		if e = d.Store.record(p, r, ""); e != nil {
			return e
		}
		if r.Source == "alert" {
			if e = d.own(ctx, p, r); e != nil || r.Lost {
				return e
			}
		}
	}
	if !r.Started {
		if r.First != p.Key {
			return errors.New("需要先交接任务的首条材料")
		}
		if f.Type == Chat || r.Source == "lark" {
			proof := Route{Topic: p.Topic}
			m, ok := d.root(&proof, f)
			if !ok || m.ID() != r.Initial || d.binding(*r) == nil || proof.Build != r.Build || d.Lark == nil {
				return errors.New("无法重新核对消息和开工授权")
			}
			if e := d.Lark.Check(ctx); e != nil {
				return e
			}
		}
		// A claim can finish under an activation that was turned off
		// while the hub was replying. Keep the lease for the next listener.
		if err := d.canHandOff(r); err != nil {
			return err
		}
		inst, e := d.Tasks.Open(ctx, r.Launch)
		if e != nil {
			return e
		}
		if !task.ValidInstance(inst) {
			return errors.New("未核对任务实例")
		}
		r.Started, r.Instance = true, inst
		return d.Store.record(p, r, "opened")
	}
	if r.First == p.Key {
		return d.Store.record(p, r, "opened")
	}
	m, e := d.more(ctx, r, f)
	if e != nil {
		return e
	}
	if r.Lost {
		return d.Store.record(p, r, "lost")
	}
	if m == nil {
		return d.Store.record(p, r, "ignored")
	}
	id, e := flow.SaveMaterial(d.Home, r.Task, *m)
	if e != nil {
		return e
	}
	if !r.Seen[id] {
		if err := d.canHandOff(r); err != nil {
			return err
		}
		if e = d.Tasks.Follow(ctx, *r, id); e != nil {
			return e
		}
		if r.Seen == nil {
			r.Seen = map[string]bool{}
		}
		r.Seen[id] = true
	}
	return d.Store.record(p, r, "delivered")
}
func (d *Driver) github(ctx context.Context, f Frame) (*issue.Snapshot, error) {
	ref, e := issue.Parse(f.ID)
	if e != nil || ref.URL() != f.ID || d.GitHub == nil {
		return nil, nil
	}
	route := d.Rules.issue(ref.Slug())
	if route == nil {
		return nil, nil
	}
	x, e := issue.Fetch(ctx, d.GitHub, ref)
	if e != nil {
		return nil, e
	}
	if !strings.EqualFold(x.Viewer, route.Login) {
		return nil, errors.New("GitHub 账号不匹配")
	}
	return &x, nil
}
func IssueMaterial(x issue.Snapshot) (flow.Material, error) {
	txt, e := x.Data()
	return flow.Material{Source: "issue", Identity: x.URL, Event: x.Digest(), Text: txt}, e
}

type episode struct {
	EpisodeID, Status, Site, TriageState, ClaimedBy, ChatID, CardMessageID string
	RepeatCardMessageIDs                                                   []string
	FirstReceivedAtMs, LastUpdatedAtMs                                     int64
}

func (f Frame) episode() (episode, error) {
	var x episode
	if task.DecodeInput(f.Payload, &x) != nil || x.EpisodeID != f.ID || x.Site == "" || x.ChatID != f.Chat || x.CardMessageID != f.Root || f.Chat == "" || f.Root == "" || f.Resolved != (x.Status == "resolved") {
		return x, errors.New("告警与原卡片不匹配")
	}
	return x, nil
}
func (d *Driver) route(ctx context.Context, p Entry, f Frame) (*Route, error) {
	r := Route{Topic: p.Topic, First: p.Key, Seen: map[string]bool{}}
	var m flow.Material
	switch f.Type {
	case Chat:
		msg, ok := d.root(&r, f)
		if !ok {
			return nil, nil
		}
		m = msg
	case Alert:
		if d.Rules.Alerts == nil || !f.Eligible || d.Hub == nil || f.Resolved {
			return nil, nil
		}
		x, e := f.episode()
		if e != nil {
			return nil, e
		}
		ok, e := d.Hub.Eligible(ctx, f.Payload, d.now())
		if e != nil || !ok {
			return nil, e
		}
		r.ExtraRoots = slices.Clone(x.RepeatCardMessageIDs)
		r.Worker = "fw-" + task.Token()
		r.AlertID, r.Chat, r.Root = x.EpisodeID, x.ChatID, x.CardMessageID
		r.Task, r.Repo, r.Source = identity("A", p.Topic), d.Rules.Alerts.Repo, "alert"
		m = flow.Material{Source: "alert", Identity: f.ID, Event: f.Identity, Episode: f.Payload, Resolved: f.Resolved}
	case Issue:
		x, e := d.github(ctx, f)
		if e != nil || x == nil {
			return nil, e
		}
		ref, _ := issue.Parse(f.ID)
		set := d.Rules.issue(ref.Slug())
		if !x.Eligible(set.Login, set.Labels) {
			return nil, nil
		}
		r.Task, r.Repo, r.Source, r.Account = identity("G", p.Topic), set.Repo, "issue", x.Viewer
		if m, e = IssueMaterial(*x); e != nil {
			return nil, e
		}
	default:
		return nil, nil
	}
	id, e := flow.SaveMaterial(d.Home, r.Task, m)
	if e != nil {
		return nil, e
	}
	r.Initial = id
	r.Seen[id] = true
	return &r, nil
}
func (d *Driver) more(ctx context.Context, r *Route, f Frame) (*flow.Material, error) {
	switch f.Type {
	case Chat:
		return d.supplement(r, f), nil
	case Issue:
		x, e := d.github(ctx, f)
		if e != nil || x == nil {
			return nil, e
		}
		if !strings.EqualFold(x.Viewer, r.Account) {
			return nil, errors.New("原账号不可用")
		}
		m, e := IssueMaterial(*x)
		return &m, e
	case Alert:
		x, e := f.episode()
		if e != nil {
			return nil, e
		}
		if f.Chat != r.Chat || f.Root != r.Root && !slices.Contains(x.RepeatCardMessageIDs, r.Root) {
			return nil, nil
		}
		if x.ClaimedBy != "" && x.ClaimedBy != r.Worker {
			r.lost()
			return nil, nil
		}
		for _, root := range append(x.RepeatCardMessageIDs, f.Root) {
			if incomingString(root) && root != r.Root && !slices.Contains(r.ExtraRoots, root) {
				r.ExtraRoots = append(r.ExtraRoots, root)
			}
		}
		// Claim and completion echoes are receipts, not new observations.
		if f.Kind != "resolved" && f.Kind != "repeat" && f.Kind != "firing" {
			return nil, nil
		}
		return &flow.Material{Source: "alert", Identity: f.ID, Event: f.Identity, Episode: f.Payload, Resolved: f.Resolved}, nil
	case Thread:
		if f.Chat != r.Chat || f.Root != r.Root && !slices.Contains(r.ExtraRoots, f.Root) || f.Kind != "" && f.Kind != "alert_card" {
			return nil, nil
		}
		if f.ThreadID != "" && (!incomingString(f.ThreadID) || r.Threads[f.Root] != "" && f.ThreadID != r.Threads[f.Root]) {
			return nil, nil
		}
		var items []struct{ MessageID, SenderOpenID, Text string }
		if task.DecodeInput(f.Payload, &items) != nil {
			return nil, errors.New("话题格式不完整")
		}
		var lines []string
		for _, item := range items {
			if !incomingString(item.MessageID) || !incomingString(item.SenderOpenID) || strings.TrimSpace(item.Text) == "" {
				continue
			}
			key := sum([]string{"reply", f.ID, item.MessageID})
			if r.Seen[key] {
				continue
			}
			r.Seen[key] = true
			lines = append(lines, fmt.Sprintf("发言者 %s\n%s", item.SenderOpenID, report.Clean(item.Text)))
		}
		if len(lines) > 0 {
			if f.ThreadID != "" {
				if r.Threads == nil {
					r.Threads = map[string]string{}
				}
				r.Threads[f.Root] = f.ThreadID
				r.ThreadID = f.ThreadID
			}
			return &flow.Material{Source: "thread", Identity: f.ID, Event: f.key(), Text: strings.Join(lines, "\n\n")}, nil
		}
	}
	return nil, nil
}

func (d *Driver) own(ctx context.Context, p Entry, r *Route) error {
	if r.Lost {
		return nil
	}
	if d.Hub == nil || d.Rules.Alerts == nil || !d.Rules.Alerts.Exclusive || !d.Rules.Alerts.Return || r.Repo != d.Rules.Alerts.Repo {
		return errors.New("原告警渠道未启用")
	}
	// A cached lease or completed card may need no other SDK calls.
	if err := d.Hub.Check(); err != nil {
		return err
	}
	if r.Pending != nil {
		if e := d.reconcile(ctx, p, r); e != nil || r.Lost {
			return e
		}
	}
	if r.Completed {
		return nil
	}
	now := d.now().UnixMilli()
	if r.Lease.OK && now < r.RenewAt && now < r.Lease.LeaseExpiresAtMS {
		return nil
	}
	var e error
	var lease sre.Lease
	switch {
	case !r.Lease.OK:
		// A reservation can survive a crash or a failed first attempt.
		// Its original eligibility may have expired before we acquire a lease.
		if p.Task != "" {
			f, err := d.Store.frame(p)
			if err != nil {
				return err
			}
			if p.Task != r.Task || p.Key != r.First || f.Type != Alert || f.ID != r.AlertID || !f.Eligible || f.Resolved {
				return errors.New("无法核对先前认领的告警")
			}
			ok, err := d.Hub.Eligible(ctx, f.Payload, d.now())
			if err != nil {
				return err
			}
			if !ok {
				e = sre.ErrLost
				break
			}
		}
		lease, e = d.Hub.Claim(ctx, r.AlertID, r.Worker, r.Task)
	case r.Lease.LeaseExpiresAtMS <= now:
		e = sre.ErrLost
	default:
		lease, e = d.Hub.Renew(ctx, r.Lease, r.Worker, r.Task)
	}
	if errors.Is(e, sre.ErrLost) {
		r.Lost = true
		r.Lease = sre.Lease{}
		return d.Store.record(p, r, "lost")
	}
	if e != nil {
		return e
	}
	now = d.now().UnixMilli()
	if !lease.OK || lease.EpisodeID != r.AlertID || lease.LeaseExpiresAtMS <= now || lease.LeaseToken == "" {
		return errors.New("认领未确认")
	}
	r.Lease, r.RenewAt = lease, now+min(int64(45000), (lease.LeaseExpiresAtMS-now)/3)
	return d.Store.record(p, r, "")
}
