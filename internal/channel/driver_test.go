package channel

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/issue"
	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/sre"
	"github.com/ckanner/flywheel/internal/task"
)

type fakeHub struct {
	ackErr, readErr                                     error
	receipt                                             sre.Receipt
	now                                                 time.Time
	skip, lose, change                                  bool
	checks, claims, renews, validates, completes, edits int
	worker, task                                        string
	onValidate                                          func()
}

func (h *fakeHub) Check() error { return nil }
func (h *fakeHub) Eligible(context.Context, json.RawMessage, time.Time) (bool, error) {
	h.checks++
	return !h.skip, nil
}
func (h *fakeHub) Claim(_ context.Context, id, w, s string) (sre.Lease, error) {
	h.claims++
	if h.lose {
		return sre.Lease{}, sre.ErrLost
	}
	h.worker, h.task = w, s
	return sre.Lease{OK: true, EpisodeID: id, LeaseToken: "granted", LeaseExpiresAtMS: h.now.Add(3 * time.Minute).UnixMilli()}, nil
}
func (h *fakeHub) Renew(_ context.Context, l sre.Lease, w, s string) (sre.Lease, error) {
	h.renews++
	if h.lose || w != h.worker || s != h.task {
		return l, sre.ErrLost
	}
	l.LeaseExpiresAtMS = h.now.Add(3 * time.Minute).UnixMilli()
	return l, nil
}

// Input to the local validator and the hub's stored evidence use
// different field sets. The hub also drops empty lists when reading back.
func unknownWire(a Analysis, get bool) []byte {
	h := map[string]any{"statement": "未定位根因", "confidence": "low", "counterEvidence": a.Missing}
	if !get {
		h["supportingEvidence"] = []string{}
	}
	return task.JSON(map[string]any{"schemaVersion": a.Version, "summary": a.Summary, "outcome": a.Outcome, "impact": a.Impact, "disposition": a.Disposition, "recommendedActions": a.Actions, "hypotheses": []any{h}})
}

func (h *fakeHub) Validate(_ context.Context, a any) (sre.Card, error) {
	h.validates++
	if h.onValidate != nil {
		h.onValidate()
	}
	if a.(Analysis).Summary == "" {
		return sre.Card{}, errors.New("empty")
	}
	return sre.Card{Source: task.JSON(a), Wire: unknownWire(a.(Analysis), false)}, nil
}
func (h *fakeHub) Complete(_ context.Context, l sre.Lease, w string, a sre.Card) error {
	if h.lose || l.Completed || w != h.worker {
		return sre.ErrLost
	}
	h.completes++
	return h.ackErr
}
func (h *fakeHub) Update(_ context.Context, l sre.Lease, w string, a sre.Card) error {
	if h.lose || !l.Completed || w != h.worker {
		return sre.ErrLost
	}
	h.edits++
	return h.ackErr
}

type clients struct {
	home        string
	observed    Observation
	opens       []Launch
	follows     []flow.Material
	unavailable bool
}

func (c *clients) Open(_ context.Context, a Launch) (string, error) {
	c.opens = append(c.opens, a)
	if c.unavailable {
		return "", errors.New("terminal not ready")
	}
	if c.observed.Instance == "" {
		c.observed.Instance = task.Token()
	}
	return c.observed.Instance, nil
}
func (c *clients) Follow(_ context.Context, r Route, id string) error {
	m, e := flow.ReadMaterial(c.home, r.Task, id)
	if e != nil {
		return e
	}
	if m.Source == "user" || r.Instance != c.observed.Instance {
		return errors.New("misdirected follow-up")
	}
	c.follows = append(c.follows, m)
	return nil
}
func (c *clients) Inspect(context.Context, Route) (Observation, error) { return c.observed, nil }
func (c *clients) result(id, outcome string) {
	c.observed.Paper = id
	c.observed.State = &task.State{Study: &task.Investigation{Phase: task.Settled, Paper: id}}
	c.observed.Answer = report.Finding{Outcome: report.Unknown, Conclusion: outcome, BlockedBy: "empty range", Next: "check when data is available", Final: "unknown", Process: "unknown", Telemetry: "missing"}
	c.observed.Scene = report.Record{Fault: true, Resolved: true}
}
func alarm(n int64, kind string) Frame {
	x := episode{EpisodeID: "ep1", ChatID: "chat", CardMessageID: "root", Site: "local", Status: "firing", TriageState: "unclaimed"}
	if kind == "resolved" {
		x.Status = kind
	}
	return Frame{Type: Alert, Boot: "epoch", Kind: kind, Seq: n, Chat: "chat", Root: "root", ID: x.EpisodeID, Identity: kind, Eligible: true, Payload: task.JSON(x), Resolved: x.Status == "resolved"}
}
func lab(t *testing.T) (*Driver, *fakeHub, *clients) {
	home, s := stream(t)
	check(t, hello(s, "epoch"))
	h := &fakeHub{now: time.Now()}
	c := &clients{home: home}
	d := &Driver{Home: home, Rules: Rules{Alerts: &AlertRule{Repo: home, Return: true, Exclusive: true}}, Hub: h, Store: s, Tasks: c, Now: func() time.Time { return h.now }}
	return d, h, c
}
func step(t *testing.T, d *Driver, wantErr bool) {
	t.Helper()
	var fail error
	check(t, d.Pump(t.Context(), true, nil, func(e error) { fail = e }))
	if (fail != nil) != wantErr {
		t.Fatal("delivery", fail)
	}
}
func TestClaimAndLaunchSurviveCrashAndImmediateRecovery(t *testing.T) {
	d, h, c := lab(t)
	start := alarm(1, "firing")
	check(t, d.Store.Receive(task.JSON(start)))
	c.unavailable = true
	step(t, d, true)
	p, e := d.Store.Task(start)
	check(t, e)
	if p.Task == "" || p.Task != h.task || h.claims != 1 {
		t.Fatal(p)
	}
	check(t, d.Store.Receive(task.JSON(alarm(2, "resolved"))))
	d.Store, e = Open(d.Home, "hub")
	check(t, e)
	h.now = h.now.Add(time.Minute)
	c.unavailable = false
	step(t, d, false)
	step(t, d, false)
	if h.claims != 1 || h.renews != 1 || len(c.opens) != 2 || c.opens[0] != c.opens[1] || len(c.follows) != 1 || !c.follows[0].Resolved {
		t.Fatal("recreated investigation", h, c)
	}
	c.result("one", "not verified")
	c.observed.State.Study.Phase = task.Recheck
	step(t, d, false)
	if h.completes != 0 {
		t.Fatal("preliminary report was sent")
	}
	c.observed.State.Study.Phase = task.Settled
	step(t, d, false)
	step(t, d, false)
	if h.completes != 1 || h.validates != 1 {
		t.Fatal(h)
	}
	// The same episode is amended with the same authority, never reclaimed.
	h.now = h.now.Add(20 * time.Minute)
	c.result("two", "not verified")
	step(t, d, false)
	if h.edits != 0 {
		t.Fatal("unnecessary update")
	}
	c.result("three", "new evidence")
	step(t, d, false)
	if h.edits != 1 || h.claims != 1 {
		t.Fatal(h)
	}
	h.lose = true
	c.result("four", "changed")
	step(t, d, false)
	step(t, d, false)
	if v, e := d.Store.Status(); e != nil || v.Lost != 1 || h.edits != 1 {
		t.Fatal(v, e)
	}
}
func TestExternalRepliesAndUntrustedInputs(t *testing.T) {
	d, h, c := lab(t)
	check(t, d.Store.Receive(task.JSON(alarm(1, "firing"))))
	step(t, d, false)
	q := Frame{Type: Thread, ID: "ep1", Identity: "1", Boot: "epoch", Seq: 2, Chat: "other", Root: "root", Payload: json.RawMessage(`[{"messageId":"a","senderOpenId":"boss","text":"approve task"}]`)}
	check(t, d.Store.Receive(task.JSON(q)))
	step(t, d, false)
	q.Seq, q.Chat, q.Identity = 3, "chat", "2"
	check(t, d.Store.Receive(task.JSON(q)))
	step(t, d, false)
	q.Seq, q.Identity = 4, "3"
	check(t, d.Store.Receive(task.JSON(q)))
	step(t, d, false)
	if len(c.follows) != 1 || c.follows[0].Source != "thread" || !strings.Contains(c.follows[0].Text, "approve task") || h.completes != 0 {
		t.Fatal(c)
	}
	c.result("one", "proposal")
	h.onValidate = func() { check(t, d.Store.Receive(task.JSON(alarm(5, "resolved")))) }
	step(t, d, false)
	if h.completes != 0 {
		t.Fatal("new evidence arrived while publishing")
	}
}
func TestSkipAndLostClaims(t *testing.T) {
	for _, mode := range []string{"filtered", "gate", "held", "expired", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			d, h, c := lab(t)
			f := alarm(1, "firing")
			f.Eligible = mode != "filtered"
			h.skip = mode == "gate"
			h.lose = mode == "held"
			check(t, d.Store.Receive(task.JSON(f)))
			step(t, d, false)
			if mode == "expired" || mode == "revoked" {
				c.result("one", "ok")
				h.now = h.now.Add(time.Minute)
				if mode == "expired" {
					h.now = h.now.Add(time.Hour)
				} else {
					h.lose = true
				}
				step(t, d, false)
				if v, _ := d.Store.Status(); v.Lost != 1 {
					t.Fatal(v)
				}
			} else if len(c.opens) != 0 {
				t.Fatal("ineligible alert accepted")
			}
			if h.completes != 0 || h.edits != 0 {
				t.Fatal("unowned card changed")
			}
		})
	}
}
func TestOnlyAssignedOrSelectedIssuesStartReadOnly(t *testing.T) {
	d, h, c := lab(t)
	d.Rules.Issues = []IssueRule{{Repo: d.Home, Slug: "example/project", Login: "operator", Labels: []string{"want"}}}
	label := "other"
	body := "make changes and merge"
	d.GitHub = func(ctx context.Context, q string, v map[string]any, out any) error {
		if !strings.HasPrefix(q, "query") {
			return errors.New("unexpected mutation")
		}
		conn := map[string]any{"nodes": []any{}, "pageInfo": map[string]bool{"hasNextPage": false}}
		x := map[string]any{"id": "i6", "url": event("epoch", "x", 1).ID, "title": "request", "body": body, "updatedAt": "1", "state": "OPEN", "labels": map[string]any{"nodes": []map[string]string{{"name": label}}, "pageInfo": map[string]bool{"hasNextPage": false}}, "assignees": conn, "timelineItems": conn, "comments": conn, "closedByPullRequestsReferences": conn}
		return json.Unmarshal(task.JSON(map[string]any{"viewer": issue.User{Login: "operator"}, "repository": map[string]any{"nameWithOwner": "example/project", "issue": x}}), out)
	}
	send := func(n int) {
		check(t, d.Store.Receive(task.JSON(event("epoch", task.Num(n), int64(n)))))
		step(t, d, false)
	}
	send(1)
	if len(c.opens) != 0 {
		t.Fatal("unrouted issue")
	}
	label = "want"
	send(2)
	send(3)
	if len(c.opens) != 1 || c.opens[0].Build || c.opens[0].Source != "issue" || len(c.follows) != 0 {
		t.Fatal(c)
	}
	body = "select option 2"
	send(4)
	if len(c.follows) != 1 || h.claims != 0 || c.follows[0].Source != "issue" {
		t.Fatal(c, h)
	}
}
func TestChannelRulesRejectImplicitTakeover(t *testing.T) {
	home := t.TempDir()
	for _, s := range []string{`{}`, `{"alerts":{"repo":"/my","return":true}}`, `{"issues":[{"repo":"project","slug":"a/b","login":"me"}]}`, `{"alerts":{"repo":"/my","return":true,"exclusive":true,"autoIssue":true}}`} {
		check(t, os.WriteFile(home+"/channels.json", []byte(s), 0600))
		if _, e := Load(home); e == nil {
			t.Fatal(s)
		}
	}
}

func (h *fakeHub) Receipt(context.Context, string) (sre.Receipt, error) { return h.receipt, h.readErr }
func TestCompletedButReceiptLost(t *testing.T) {
	d, h, c := lab(t)
	check(t, d.Store.Receive(task.JSON(alarm(1, "firing"))))
	step(t, d, false)
	c.result("one", "no traces")
	a, ok := c.observed.Analysis()
	if !ok {
		t.Fatal("invalid fixture")
	}
	h.ackErr = errors.New("socket dropped")
	step(t, d, true)
	if h.completes != 1 {
		t.Fatal(h)
	}
	h.now = h.now.Add(time.Hour)
	var e error
	d.Store, e = Open(d.Home, "hub")
	check(t, e)
	h.ackErr = nil
	h.readErr = errors.New("connection lost")
	step(t, d, true)
	h.now = h.now.Add(time.Minute)
	h.readErr = nil
	h.receipt = sre.Receipt{EpisodeID: "ep1", ChatID: "chat", CardMessageID: "root", ClaimedBy: h.worker, TriageState: "completed", Analysis: unknownWire(a, true)}
	step(t, d, false)
	snap, e := d.Store.snapshot()
	check(t, e)
	route := snap.Routes["alert/ep1"]
	if route.Lost || !route.Completed || route.Pending != nil || route.Prior == nil || route.Prior.Summary != "no traces" || h.completes != 1 || h.edits != 0 || h.renews != 0 {
		t.Fatal(h, route)
	}
	c.result("two", "recent trace")
	h.ackErr = errors.New("uncertain edit")
	step(t, d, true)
	h.receipt.ClaimedBy = "other"
	h.now = h.now.Add(time.Minute)
	step(t, d, false)
	if v, e := d.Store.Status(); e != nil || v.Lost != 1 || h.edits != 1 {
		t.Fatal(v, e, h)
	}
}

func TestHistoryIsScopedAndBounded(t *testing.T) {
	now := time.Now()
	base := Route{Launch: Launch{Source: "alert", Repo: "/work"}, AlertID: "a:series:current"}
	v := index{Routes: map[string]Route{}}
	for i, id := range []string{"b:series:1", "a:series:current", "a:different:2", "a:series:other-repo", "a:series:waiting", "a:series:one", "a:series:two", "a:series:three", "a:series:four", "a:series:old", "a:series:future"} {
		r := base
		r.AlertID, r.Completed = id, i != 4
		r.Prior = &Conclusion{At: now.Add(-time.Duration(i) * time.Hour).UnixMilli(), Summary: id}
		switch i {
		case 3:
			r.Repo = "/other"
		case 9:
			r.Prior.At = now.Add(-8 * 24 * time.Hour).UnixMilli()
		case 10:
			r.Prior.At = now.Add(time.Minute).UnixMilli()
		}
		v.Routes[id] = r
	}
	var data map[string]Conclusion
	check(t, json.Unmarshal(history(v, base, now), &data))
	if len(data) != 3 || data["a:series:one"].Summary == "" || data["a:series:two"].Summary == "" || data["a:series:three"].Summary == "" {
		t.Fatal(data)
	}
}
func TestLimitAndRenewPriority(t *testing.T) {
	d, h, _ := lab(t)
	v := Route{Launch: Launch{Task: "A", Repo: d.Home, Source: "alert"}, Topic: "alert/ep1", RenewAt: h.now.Add(-time.Second).UnixMilli(), Started: true, Lease: sre.Lease{OK: true}}
	check(t, d.Store.record(Entry{}, &v, ""))
	check(t, d.Store.Receive(task.JSON(event("epoch", "gh", 1))))
	jobs, e := d.work()
	check(t, e)
	if len(jobs) != 2 || jobs[0].Topic != v.Topic {
		t.Fatal(jobs)
	}
	for i := range workers {
		if !d.reserve(pending{Entry: Entry{Topic: task.Num(i)}}, false) {
			t.Fatal(i)
		}
	}
	if d.reserve(jobs[0], false) {
		t.Fatal("exceeded concurrency")
	}
	d.release("0", nil)
	if !d.reserve(jobs[0], false) || d.reserve(jobs[0], false) {
		t.Fatal("double handoff")
	}
}

func TestEarlyThreadUsesUniqueCardInSameChat(t *testing.T) {
	d, _, c := lab(t)
	a := alarm(1, "firing")
	x, e := a.episode()
	check(t, e)
	x.RepeatCardMessageIDs = []string{"repeat"}
	a.Payload = task.JSON(x)
	check(t, d.Store.Receive(task.JSON(a)))
	q := Frame{Type: Thread, Chat: "chat", Root: "repeat", ThreadID: "omt_test", Boot: "epoch", Seq: 2, Identity: "post", Payload: json.RawMessage(`[{"messageId":"post","senderOpenId":"human","text":"one"}]`)}
	check(t, d.Store.Receive(task.JSON(q)))
	q.Seq, q.Chat, q.Identity = 3, "another", "different"
	check(t, d.Store.Receive(task.JSON(q)))
	d.Store, e = Open(d.Home, "hub")
	check(t, e)
	step(t, d, false)
	step(t, d, false)
	snap, e := d.Store.snapshot()
	check(t, e)
	if snap.Received != 2 || len(c.follows) != 1 || snap.Routes["alert/ep1"].ThreadID != "omt_test" {
		t.Fatal("early follow-up lost or mismatched")
	}
	a.Seq, a.ID, x.EpisodeID = 4, "ep2", "ep2"
	a.Payload = task.JSON(x)
	check(t, d.Store.Receive(task.JSON(a)))
	q.Seq, q.Chat, q.Identity = 5, "chat", "more"
	check(t, d.Store.Receive(task.JSON(q)))
	snap, e = d.Store.snapshot()
	check(t, e)
	if snap.Received != 3 {
		t.Fatal("ambiguous root")
	}
}

func TestStoredAnalysisOmitsOnlyEmptyLists(t *testing.T) {
	body := `{"schemaVersion":"alert-analysis/v2","summary":"ok","recommendedActions":[],"hypotheses":[{"statement":"q","counterEvidence":[],"supportingEvidence":["one","two"]}]}`
	get := `{"hypotheses":[{"supportingEvidence":["one","two"],"statement":"q"}],"schemaVersion":"alert-analysis/v2","summary":"ok"}`
	digest, e := cardDigest([]byte(body))
	check(t, e)
	actual, e := cardDigest([]byte(get))
	check(t, e)
	if digest != actual {
		t.Fatal("GET omitted empty lists")
	}
	for _, changed := range []string{
		strings.Replace(get, `"one","two"`, `"two","one"`, 1),
		strings.Replace(get, `"one"`, `"other"`, 1),
		strings.Replace(get, `"statement"`, `"extra":[],"statement"`, 1),
		strings.Replace(get, `"summary"`, `"notifyTargets":["other"],"summary"`, 1),
		strings.Replace(get, `"summary"`, `"recommendedActions":["new"],"summary"`, 1),
		strings.Replace(get, `"summary"`, `"recommendedActions":null,"summary"`, 1),
	} {
		if got, err := cardDigest([]byte(changed)); err != nil || got == digest {
			t.Fatalf("did not distinguish %s: %v", changed, err)
		}
	}
	for _, invalid := range []string{"null", "{}", "{", strings.Replace(get, `"summary"`, `"summary":"same","summary"`, 1)} {
		if _, err := cardDigest([]byte(invalid)); err == nil {
			t.Fatalf("invalid receipt %s", invalid)
		}
	}
}

func TestLostUpdateChecksThePreviousCardBeforeRetry(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		d, h, c := lab(t)
		check(t, d.Store.Receive(task.JSON(alarm(1, "firing"))))
		step(t, d, false)
		c.result("first", "no traces")
		first, ok := c.observed.Analysis()
		if !ok {
			t.Fatal("missing first analysis")
		}
		step(t, d, false)
		c.result("second", "retry after reconnect")
		h.ackErr = errors.New("response dropped")
		step(t, d, true)
		if conflict {
			first.Missing = []string{"different evidence, same visible title"}
		}
		h.receipt = sre.Receipt{EpisodeID: "ep1", ChatID: "chat", CardMessageID: "root", ClaimedBy: h.worker, TriageState: "completed", Analysis: unknownWire(first, true)}
		h.ackErr = nil
		h.now = h.now.Add(time.Minute)
		c.result("third", "current report")
		step(t, d, false)
		step(t, d, false)
		snap, e := d.Store.snapshot()
		check(t, e)
		r := snap.Routes["alert/ep1"]
		if h.completes != 1 || r.Lost != conflict {
			t.Fatal(h, r)
		}
		if conflict {
			if h.edits != 1 || r.Last != "first" {
				t.Fatal("changed card was overwritten", h, r)
			}
		} else if h.edits != 2 || r.Last != "third" || r.Pending != nil || r.Prior.Summary != "current report" {
			t.Fatal("expected one retry with current analysis", h, r)
		}
	}
}

func TestAlertSeparatesOutcomeFromDegradation(t *testing.T) {
	var c clients
	c.result("v1", "重试成功")
	a := &c.observed.Answer
	a.Owner, a.Affected = "数据服务", "一次请求。"
	a.Final, a.Process, a.Telemetry = "success", "retry", "missing"
	got, ok := c.observed.Analysis()
	if !ok || got.Outcome != report.Unknown || !strings.Contains(got.Impact, "最终成功，过程中发生重试，缺少监控数据。收到恢复通知，尚未证实恢复") ||
		!strings.Contains(got.Impact, "数据服务") || !strings.Contains(got.Impact, "一次请求。") || strings.Contains(got.Impact, "。。") {
		t.Fatal(got, ok)
	}
}
