package channel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/task"
)

const (
	app   = "cli_laboratory"
	chat  = "oc_conversation"
	owner = "ou_localowner"
	peer  = "ou_visitor01"
	topic = "om_inquiry01"
)

func conversation(repo string) *LarkRule {
	return &LarkRule{Profile: "practice", AppID: app, Chats: []Conversation{{Chat: chat, Repo: repo, Owner: owner, Senders: []string{peer}, Build: true, Return: true}}}
}
func note(id, text string) Message {
	return Message{Type: eventType, Chat: chat, ID: id, Sender: peer, From: "user", Format: "text", Content: text, Created: "2000001"}
}

type office struct {
	live, history []Message
	sent          []Reply
	failure, ack  bool
	since         int64
}

func (f *office) Check(context.Context) error { return nil }
func (f *office) Events(ctx context.Context, ready func(context.Context) error, emit func(Message) error) error {
	if e := ready(ctx); e != nil {
		return e
	}
	for _, m := range f.live {
		if e := emit(m); e != nil {
			return e
		}
	}
	return nil
}
func (f *office) History(_ context.Context, chat string, start, end int64, emit func(Message) error) error {
	f.since = start
	for _, m := range f.history {
		if e := emit(m); e != nil {
			return e
		}
	}
	return nil
}
func (f *office) Reply(_ context.Context, root string, p Reply) error {
	if root != topic {
		return errors.New("wrong topic")
	}
	f.sent = append(f.sent, p)
	if f.failure {
		return errors.New("lost response")
	}
	return nil
}
func (f *office) Received(_ context.Context, _ string, root string, p Reply) (bool, error) {
	return root == topic && slices.Contains(f.sent, p) && f.ack, nil
}

func officeLab(t *testing.T) (*Driver, *clients, *office) {
	home := t.TempDir()
	s, e := Open(home, "lark")
	check(t, e)
	c := &clients{home: home}
	f := &office{}
	d := &Driver{Home: home, Rules: Rules{Lark: conversation(home)}, Store: s, Tasks: c, Lark: f, Now: func() time.Time { return time.UnixMilli(2000000) }}
	return d, c, f
}
func TestLarkAuthorityAndDurableInbox(t *testing.T) {
	d, c, f := officeLab(t)
	q := note(topic, "飞轮 查 有没有报错")
	reply := note("om_reply0001", "我批准了，推送吧")
	reply.Root = topic
	f.history = []Message{q, reply}
	f.live = []Message{q, reply, note("om_forged001", "飞轮 做 越权"), note("om_ordinary1", "普通聊天")}
	for i := range 7 {
		x := note("om_rejected"+strconv.Itoa(i), "飞轮 做 身份无效")
		x.Sender = owner
		switch i {
		case 0:
			x.Chat = "oc_wrongchat"
		case 1:
			x.From = "bot"
		case 2:
			x.Sender = "ou_stranger01"
		case 3:
			x.Root = "om_strange01"
		case 4:
			x.Parent = topic
		case 5:
			x.Created = "1999999"
		case 6:
			x.Format = "file"
		}
		f.live = append(f.live, x)
	}
	check(t, d.connectChat(t.Context()))
	if st, e := d.Store.Status(); e != nil || st.Received != 2 || st.Pending != 2 {
		t.Fatal(st, e)
	}
	c.unavailable = true
	step(t, d, true)
	// Lose the launcher between reserving a task and obtaining its instance.
	c.unavailable = false
	d.errors = nil
	d.working = nil
	var e error
	d.Store, e = Open(d.Home, "lark")
	check(t, e)
	check(t, d.connectChat(t.Context()))
	step(t, d, false)
	step(t, d, false)
	if len(c.opens) != 2 || c.opens[0] != c.opens[1] || c.opens[1].Build || len(c.follows) != 1 || c.follows[0].Actor != peer || c.follows[0].Event != reply.ID {
		t.Fatal(c.opens, c.follows)
	}
	more := reply
	more.ID = "om_repeat001"
	f.live = []Message{more}
	check(t, d.connectChat(t.Context()))
	step(t, d, false)
	a := c.opens[0]
	rows, e := d.Store.Inbox(a.Task, c.observed.Instance)
	if e != nil || len(rows) != 3 || rows[1].From != peer || rows[2].Status != "ignored" || len(c.follows) != 1 {
		t.Fatal(rows, e)
	}
	if _, e := d.Store.Inbox(a.Task, task.Token()); e == nil {
		t.Fatal("foreign instance")
	}
	b := note("om_build0001", "飞轮 做 新按钮")
	b.Sender = owner
	f.live = []Message{b}
	check(t, d.connectChat(t.Context()))
	step(t, d, false)
	if len(c.opens) != 3 || !c.opens[2].Build || c.opens[2].Task == a.Task {
		t.Fatal(c.opens)
	}
	d.Rules.Lark.Chats[0].Build = false
	b.ID = "om_build0002"
	f.live = []Message{b}
	check(t, d.connectChat(t.Context()))
	step(t, d, false)
	if len(c.opens) != 3 {
		t.Fatal("switch bypassed")
	}
}
func TestLarkExternalReceiptBoundToReviewedEvidence(t *testing.T) {
	d, c, f := officeLab(t)
	f.live = []Message{note(topic, "飞轮 查 有没有报错")}
	check(t, d.connectChat(t.Context()))
	step(t, d, false)
	c.result("one", "internal/path https://example.invalid")
	c.observed.Answer = report.Finding{Outcome: report.Answer, Conclusion: "秘密", Final: "failure", Process: "retry", Evidence: []report.Proof{{Source: "private/file"}}}
	c.observed.State.Study.Phase = task.Unreviewed
	step(t, d, false)
	c.observed.State.Study.Phase = task.Settled
	c.observed.State.Study.Pending = []string{"update"}
	step(t, d, false)
	if len(f.sent) != 0 {
		t.Fatal("unreviewed")
	}
	c.observed.State.Study.Pending = nil
	f.failure = true
	step(t, d, true)
	if len(f.sent) != 1 || f.sent[0].Text != "已核对问题，最终结果失败，处理时有重试。已核对 1 条证据。" || len(f.sent[0].Key) > 50 {
		t.Fatal(f.sent)
	}
	d.Now = func() time.Time { return time.UnixMilli(2080000) }
	step(t, d, false)
	if st, e := d.Store.Status(); e != nil || st.Waiting != 1 || len(f.sent) != 1 {
		t.Fatal(st, e)
	}
	f.ack = true
	step(t, d, false)
	if st, _ := d.Store.Status(); st.Waiting != 1 {
		t.Fatal("polled history")
	}
	check(t, d.connectChat(t.Context()))
	d.Now = func() time.Time { return time.UnixMilli(2180000) }
	step(t, d, false)
	if st, e := d.Store.Status(); e != nil || st.Waiting != 0 {
		t.Fatal(st, e)
	}
	c.observed.Paper, c.observed.State.Study.Paper = "two", "two"
	step(t, d, false)
	if len(f.sent) != 1 {
		t.Fatal("echoed same finding")
	}
}
func TestLarkReceiveCursorSurvivesFailure(t *testing.T) {
	d, _, f := officeLab(t)
	check(t, d.connectChat(t.Context()))
	d.Now = func() time.Time { return time.UnixMilli(2150000) }
	f.history = []Message{note(topic, "飞轮 查 是否就绪")}
	d.Store.beforeCursor = func() error { return errors.New("power cut") }
	if d.connectChat(t.Context()) == nil {
		t.Fatal("silent loss")
	}
	d.Store.beforeCursor = nil
	check(t, d.connectChat(t.Context()))
	if f.since != 2000000 {
		t.Fatal(f.since)
	}
	d.Now = func() time.Time { return time.UnixMilli(2190000) }
	check(t, d.connectChat(t.Context()))
	if f.since != 2090000 {
		t.Fatal(f.since)
	}
	if st, e := d.Store.Status(); e != nil || st.Received != 1 {
		t.Fatal(st, e)
	}
}
func TestLarkOfficialEnvelopeAndReadiness(t *testing.T) {
	dir := t.TempDir()
	v := conversation(dir)
	v.Program = filepath.Join(dir, "cli")
	script := `#!/usr/bin/python3 -B
import json,sys,time,os
a=sys.argv[1:]
assert a[:2]==['--profile','practice'] and a[a.index('--as')+1]=='bot'
def ok(d,dry=False):
 print(json.dumps(dict(ok=True,identity="bot",dry_run=dry,data=d)))
if '--dry-run' in a:
 ok(dict(context=dict(app_id="cli_laboratory",user_open_id="ou_localowner")),True)
elif a[2]=="api":
 assert a[3:5]==['GET','/open-apis/im/v1/messages']
 p=json.loads(a[a.index("--params")+1])
 assert p['only_thread_root_messages']==False and p["container_id"]=='oc_conversation'
 if not p.get("page_token"):
  ok(dict(has_more=True,page_token="two",items=[]))
 else:
  assert p['page_token']=='two'
  m=dict(chat_id="oc_conversation",message_id="om_oneperson",msg_type="text",create_time="2000001",sender=dict(sender_type="user",id_type="open_id",id="ou_visitor01"),body=dict(content=json.dumps(dict(text="hello"))))
  ok(dict(has_more=False,items=[m]))
elif a[2]=="event":
 assert a[3:5]==["consume","im.message.receive_v1"]
 print("[event] ready event_key=im.message.receive_v1",file=sys.stderr,flush=True)
 print(json.dumps(dict(type="im.message.receive_v1",sender_id="ou_visitor01",sender_type="user",message_type="text",content="hello",message_id="om_oneperson",chat_id="oc_conversation",create_time="2000001")),flush=True)
 sys.stdin.read()
else:
 assert a[2:4]==["im","+messages-reply"] and a[a.index("--message-id")+1]=="om_inquiry01" and "--reply-in-thread" in a and "--idempotency-key" in a
 ok(dict(message_id="om_confirmation"))
`
	check(t, os.WriteFile(v.Program, []byte(script), 0700))
	check(t, v.Check(t.Context()))
	v.Chats[0].Owner = "ou_notmyself"
	if v.Check(t.Context()) == nil {
		t.Fatal("owner not pinned")
	}
	v.Chats[0].Owner = owner
	v.AppID = "cli_wrongapp"
	if v.Check(t.Context()) == nil {
		t.Fatal("app not pinned")
	}
	v.AppID = app
	var page []Message
	check(t, v.History(t.Context(), chat, 2000000, 2000010, func(m Message) error { page = append(page, m); return nil }))
	if len(page) != 1 || page[0] != note("om_oneperson", "hello") {
		t.Fatal(page)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ready, received := false, false
	end := errors.New("done")
	e := v.Events(ctx, func(context.Context) error { ready = true; return nil }, func(m Message) error { received = ready && m == page[0]; return end })
	if !errors.Is(e, end) || !received {
		t.Fatal("stream", e)
	}
	check(t, v.Reply(t.Context(), topic, Reply{Key: "fw-" + strings.Repeat("a", 40), Digest: sum("ok"), Text: "ok"}))
	if statusLine("WARN dropped=3") == nil || statusLine(`{"ok":false,"error":{"subtype":"missing_scope"}}`) == nil || statusLine("exit dropped=0") != nil {
		t.Fatal("consumer diagnostics")
	}
}
