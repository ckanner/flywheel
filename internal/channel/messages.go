package channel

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ckanner/flywheel/internal/report"
	"github.com/ckanner/flywheel/internal/task"
)

const eventType = "im.message.receive_v1"

type Message struct {
	Type    string `json:"type"`
	ID      string `json:"message_id"`
	Chat    string `json:"chat_id"`
	Root    string `json:"root_id"`
	Parent  string `json:"reply_to"`
	Sender  string `json:"sender_id"`
	From    string `json:"sender_type"`
	Format  string `json:"message_type"`
	Content string `json:"content"`
	Created string `json:"create_time"`
}
type Messenger interface {
	Check(context.Context) error
	// Events calls ready after the official consumer is listening; it
	// buffers concurrent deliveries while ready recovers missed messages.
	Events(context.Context, func(context.Context) error, func(Message) error) error
	History(context.Context, string, int64, int64, func(Message) error) error
	Reply(context.Context, string, Reply) error
	Received(context.Context, string, string, Reply) (bool, error)
}
type Watermark struct{ From, Through int64 }

func (s *Store) since(v *LarkRule, now int64) (map[string]Watermark, error) {
	values := map[string]Watermark{}
	e := s.edit(func(x *index) (bool, error) {
		if x.Since == nil {
			x.Since = map[string]Watermark{}
		}
		changed := false
		for i := range v.Chats {
			key := v.key(&v.Chats[i])
			pos, ok := x.Since[key]
			if !ok {
				pos = Watermark{now, now}
				x.Since[key], changed = pos, true
			}
			if pos.From <= 0 || pos.Through < pos.From || pos.Through > now {
				return false, errors.New("请核对本机时间和飞书补收进度")
			}
			values[key] = pos
		}
		return changed, nil
	})
	return values, e
}
func (s *Store) advance(key string, old Watermark, until int64) error {
	return s.edit(func(x *index) (bool, error) {
		if x.Since[key] != old || until < old.Through {
			return false, errors.New("飞书补收进度已变化")
		}
		x.Since[key] = Watermark{old.From, until}
		return true, nil
	})
}
func (d *Driver) accept(m Message, pos map[string]Watermark) error {
	v := d.Rules.Lark
	c := v.chat(m.Chat)
	if !c.allows(m.Sender) || m.Format != "text" || m.From != "user" {
		return nil
	}
	created, e := strconv.ParseInt(m.Created, 10, 64)
	if e != nil || created <= 0 || m.Type != eventType || !larkID(m.ID, "om") {
		return errors.New("消息缺少时间或编号")
	}
	rule := v.key(c)
	floor, ok := pos[rule]
	if !ok || created < floor.From {
		return nil
	}
	text := strings.TrimSpace(m.Content)
	if text == "" || len(text) > 64<<10 || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return nil
	}
	root := m.Root
	if root == "" || root == m.ID {
		if m.Parent != "" {
			return nil
		}
		if _, ok := c.request(m.Sender, text); !ok {
			return nil
		}
		root = m.ID
	} else if !larkID(root, "om") {
		return nil
	}
	// Do not import unrelated conversations into a task. A reply arriving
	// while its root is queued can still be routed after a restart.
	if root != m.ID {
		first := Frame{Type: Chat, Identity: v.AppID, ID: root, Root: root, Chat: m.Chat}
		x, e := d.Store.snapshot()
		if e != nil {
			return e
		}
		if p, ok := x.Seen[first.key()]; !ok || p.Topic != first.topic() {
			return nil
		}
	}
	return d.Store.ReceiveChat(Frame{Type: Chat, ID: m.ID, Chat: m.Chat, Root: root, Actor: m.Sender, Identity: v.AppID, Kind: rule, Latest: created, Payload: task.JSON(report.Clean(text))})
}
func (d *Driver) connectChat(ctx context.Context) error {
	v := d.Rules.Lark
	if e := v.validate(); e != nil {
		return e
	}
	if e := d.Lark.Check(ctx); e != nil {
		return e
	}
	pos, e := d.Store.since(v, d.now().UnixMilli())
	if e != nil {
		return e
	}
	ready := false
	receive := func(m Message) error { return d.accept(m, pos) }
	return d.Lark.Events(ctx, func(live context.Context) error {
		through := d.now().UnixMilli()
		for i := range v.Chats {
			c := &v.Chats[i]
			k := v.key(c)
			cursor := pos[k]
			// The API uses second precision. The overlap also covers
			// messages indexed after the previous connection became ready.
			if e := d.Lark.History(live, c.Chat, max(cursor.From, cursor.Through-60000), through, func(m Message) error {
				if m.Chat != c.Chat {
					return errors.New("消息来自其他会话")
				}
				return receive(m)
			}); e != nil {
				return e
			}
			if e := live.Err(); e != nil {
				return e
			}
			if e := d.Store.advance(k, cursor, through); e != nil {
				return e
			}
		}
		d.mu.Lock()
		d.receipts = nil
		d.mu.Unlock()
		ready = true
		return nil
	}, func(m Message) error {
		if !ready {
			return errors.New("尚未补收完毕")
		}
		return receive(m)
	})
}
func (d *Driver) hear(ctx context.Context, notify func(error)) {
	attempt := 0
	for ctx.Err() == nil {
		start := time.Now()
		e := d.connectChat(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			attempt = 0
		}
		attempt++
		if notify != nil {
			var diagnostic transportError
			if errors.As(e, &diagnostic) {
				notify(diagnostic)
			} else {
				notify(errors.New("飞书断开，请检查授权和消息历史权限，将重新补收"))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retryAfter(attempt)):
		}
	}
}
