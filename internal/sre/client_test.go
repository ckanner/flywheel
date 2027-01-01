package sre

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/task"
)

func service(t *testing.T) Config {
	t.Helper()
	home := t.TempDir()
	exe := home + "/test-service"
	b := []byte(`#!/usr/bin/python3 -B
import json,sys,time
x=json.load(sys.stdin)
op=x['op']
v=x['input']
if op=='gate': out={'eligible':v['episode'].get('fresh')==True}
elif op=='guard': out={'allowed':v['command']=='pwd'}
elif op=='version':out=dict(version='fixture',build='b'*64,tools=['grafana_query_metrics','grafana_query_logs','alert_get_context','feishu_get_thread_messages'])
elif op=='stream':
 assert v['boot']=='one' and v['seq']==41
 print(json.dumps(dict(boot='one',seq=42)),flush=True)
 time.sleep(5)
 sys.exit(0)
elif op in ('claim','renew','complete'):
 if v['id']=='other':sys.exit(9)
 if v['id']=='offline':sys.exit(1)
 body=v['body']
 assert body['workerId']=='fw'
 if op!='claim':assert body['leaseToken']=='lease'
 if op=='complete':assert v['expected']=={'fixture':True} and body['analysis']!={'fixture':True}
 out=dict(ok=True,episodeId=v['id'],leaseToken='lease',leaseExpiresAtMs=int(time.time()*1000)+60000)
 if v['id']=='stale':out['leaseExpiresAtMs']=1
elif op in ('facts','context','query','validate'):out={'fixture':True}
else:sys.exit(1)
print(json.dumps(out))
`)
	if e := os.WriteFile(exe, b, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(home+"/sre.json", task.JSON(Config{Node: exe, Workspace: home, Plugin: home}), 0600); e != nil {
		t.Fatal(e)
	}
	if e := SetEnabled(home, true); e != nil {
		t.Fatal(e)
	}
	c, e := Load(home)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestReadOnlyBridgeAndLeases(t *testing.T) {
	c := service(t)
	ctx := t.Context()
	if v, e := c.Version(ctx); e != nil || v.Version != "fixture" || len(c.Digest()) != 64 {
		t.Fatal(v, e)
	}
	event := json.RawMessage(`{"fresh":true}`)
	if ok, e := c.Eligible(ctx, event, time.Now()); !ok || e != nil {
		t.Fatal(ok, e)
	}
	if c.Guard(ctx, "pwd") != nil || c.Guard(ctx, "write") == nil {
		t.Fatal("guard")
	}
	if _, e := c.Query(ctx, "complete", event); e == nil {
		t.Fatal("write tool")
	}
	if _, e := c.Query(ctx, "alert_get_context", event); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Prefetch(ctx, "facts", event, nil); e != nil {
		t.Fatal(e)
	}
	if _, e := c.Prefetch(ctx, "claim", event, nil); e == nil {
		t.Fatal("claim via prefetch")
	}
	for id, want := range map[string]error{"other": ErrLost, "stale": ErrLost, "offline": ErrUnavailable} {
		if _, e := c.Claim(ctx, id, "fw", "s"); !errors.Is(e, want) {
			t.Fatalf("%s %v", id, e)
		}
	}
	l, e := c.Claim(ctx, "own", "fw", "s")
	if e != nil {
		t.Fatal(e)
	}
	l, e = c.Renew(ctx, l, "fw", "s")
	if e != nil || l.EpisodeID != "own" || l.LeaseToken == "" {
		t.Fatal("lease renewal", e)
	}
	card, e := c.Validate(ctx, event)
	if e != nil || c.Complete(ctx, l, "fw", card) != nil {
		t.Fatal("completion failed")
	}
	l.LeaseExpiresAtMS = 0
	if !errors.Is(c.Complete(ctx, l, "fw", card), ErrLost) {
		t.Fatal("expired lease")
	}
	stop := errors.New("transaction aborted")
	if e := c.Stream(context.Background(), "one", 41, func(b []byte) error {
		if !strings.Contains(string(b), "42") {
			return errors.New("bad cursor")
		}
		return stop
	}); !errors.Is(e, stop) {
		t.Fatal(e)
	}
}
func TestBridgeLimitsAndConfiguration(t *testing.T) {
	w := reply{limit: 3}
	if n, e := w.Write([]byte("abcde")); n != 5 || e != nil || !w.lost || w.buf.String() != "abc" {
		t.Fatal("unbounded output")
	}
	home := t.TempDir()
	if e := SetEnabled(home, true); e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{`{}`, `{"Plugin":"local","Workspace":"/x"}`, `{"plugin":"/x","workspace":"/x","node":"my-script"}`, `{"plugin":"/x","workspace":"/x","state":"/existing"}`, `{"plugin":"/x","workspace":"/x","secret":"x"}`} {
		if e := os.WriteFile(home+"/sre.json", []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := Load(home); e == nil {
			t.Fatal(s)
		}
	}
}
