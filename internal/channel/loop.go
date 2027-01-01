package channel

import (
	"context"
	"errors"
	"sync"
	"time"
)

type Stream interface {
	Stream(context.Context, string, int64, func([]byte) error) error
}

// A corrupt or oversized message stops this connection. A reconnect starts
// at the last *durable* cursor. Receiving hello is mandatory on every socket.
func (d *Driver) Connect(ctx context.Context, source Stream) error {
	c, e := d.Store.Position()
	if e != nil {
		return e
	}
	hello := false
	return source.Stream(ctx, c.Boot, c.Seq, func(b []byte) error {
		var f Frame
		if err := decodeFrame(b, &f); err != nil {
			return err
		}
		if !hello && f.Type != "hello" {
			return errors.New("等待中枢确认启动编号")
		}
		if hello && f.Type == "hello" {
			return errors.New("重复握手，请重新补收")
		}
		if e := d.Store.Receive(b); e != nil {
			return e
		}
		hello = true
		return nil
	})
}
func (d *Driver) Run(ctx context.Context, source Stream, notify func(error)) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	if d.Lark != nil {
		wg.Go(func() { d.hear(ctx, notify) })
	}
	if source != nil {
		wg.Go(func() {
			attempt := 0
			for ctx.Err() == nil {
				start := time.Now()
				_ = d.Connect(ctx, source)
				if ctx.Err() != nil {
					return
				}
				if time.Since(start) > time.Minute {
					attempt = 0
				}
				attempt++
				if notify != nil {
					notify(errors.New("与中枢的连接已断开，按上次序号补收"))
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(retryAfter(attempt)):
				}
			}
		})
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		if e := d.Pump(ctx, false, &wg, notify); e != nil && ctx.Err() == nil {
			return e
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}
