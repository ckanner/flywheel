package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/task"
)

func TestIndependentReview(t *testing.T) {
	l := newLab(t, "codex", host())
	exe := l.dir + "/reader"
	l.ok(os.WriteFile(exe, []byte(`#!/usr/bin/python3 -B
import sys,json,os,pathlib
P=pathlib.Path
assert not P('.git').exists()
assert not P('.env').exists()
meta=json.loads(P('.fw/review.json').read_text())
v=P('code.txt').read_text().strip()
assert v and v!='uncommitted'
line=dict(path='code.txt',start=1,end=1,quote=v)
row=dict(**line,trigger='call(18)',impact='denied',fix='include lower boundary',severity='P1')
bad=dict(row,quote='wrong')
home=P(__file__).parent
with (home/'reads').open('a') as f:f.write('read\n')
ready=(home/'ready').exists()
result=dict(summary='done',complete=ready,checked=[line] if ready else [],findings=[bad,row] if ready else [])
P(sys.argv[sys.argv.index('-o')+1]).write_text(json.dumps(result))
print(json.dumps(dict(type='thread.started',thread_id='inspection')))
print(json.dumps(dict(type='turn.completed',usage={'input_tokens':1})))
`), 0700))
	fakeNotify := l.dir + "/notify"
	l.ok(os.WriteFile(fakeNotify, []byte(`#!/usr/bin/python3 -B
import json,sys,pathlib
args=sys.argv[1:]
def arg(name):return args[args.index(name)+1]
assert arg('--profile')=='fixture' and arg('--as')=='bot'
assert arg('--user-id')=='ou_12345678'
msg=arg('--text')
assert '客户端需要处理' in msg and 'review one file' not in msg and 'code.txt' not in msg
with (pathlib.Path(__file__).parent/'reminders').open('a') as f:f.write(arg('--idempotency-key')+'\n')
print('{"ok":true,"identity":"bot","data":{"message_id":"om_demo"}}')
`), 0700))
	l.write(l.home+"/config.toml", fmt.Sprintf("[clients.codex]\nprogram = %q\n[notify]\nprofile='fixture'\nas='bot'\nrecipient='ou_12345678'\nprogram=%q\n", exe, fakeNotify))
	l.write(l.tree+"/code.txt", "uncommitted")
	l.write(l.tree+"/.env", "ignored")
	invoke := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), l.fw, args...)
		cmd.Dir = l.tree
		cmd.Env = append(l.env(), "HOME="+l.dir+"/user")
		b, e := cmd.CombinedOutput()
		if e != nil {
			l.fail("%v %v %s", args, e, b)
		}
		return string(b)
	}
	invoke("start", l.task, "--kind", "review", "--request", "review one file", "--author", "claude", "--path", "code.txt")
	l.until("没有读到材料不能交空报告", func(s status) bool { return s.NeedsYou && strings.Contains(s.Line, "评审未完成") })
	delivered := func() bool {
		var x task.State
		return task.ReadJSON(l.home+"/tasks/"+l.task+"/state.json", &x) == nil && x.Notice != nil && x.Notice.Status == "sent"
	}
	l.poll("收到提醒", delivered)
	l.killJudge()
	l.until("中断后等待原因不变", func(s status) bool { return s.NeedsYou && strings.Contains(s.Line, "评审未完成") })
	l.poll("提醒回执重放", delivered)
	l.write(l.dir+"/ready", "")
	l.do("resume")
	complete := func(s status) bool {
		return strings.Contains(s.Line, "1 条已核引文，1 条仅供参考") && !s.Gate.Done && s.Gate.Wait == nil
	}
	l.until("核引文和降级", complete)
	l.refused("contract", "2")
	l.refused("pause")
	l.killJudge()
	l.until("独立评审重放", complete)
	var s task.State
	l.ok(task.ReadJSON(l.home+"/tasks/"+l.task+"/state.json", &s))
	if s.Report == nil || s.Report.Reviewer != "codex" || s.Report.Rows[0].Advisory != "" || s.Report.Rows[1].Advisory == "" || s.Usage == nil || s.Usage.Calls != 2 {
		t.Fatalf("%+v %+v", s.Report, s.Usage)
	}
	if b := invoke("show", l.task, "e"); !strings.Contains(b, "阅读证据") || !strings.Contains(b, "引文与冻结版本不符") {
		t.Fatal(b)
	}
	if read(l.tree+"/code.txt") != "uncommitted" || read(l.dir+"/reads") != "read\nread\n" {
		t.Fatal("damaged source or repeated review")
	}
	if ks := strings.Fields(read(l.dir + "/reminders")); len(ks) != 1 || !strings.HasPrefix(ks[0], "fw-") {
		t.Fatal("重复提醒", ks)
	}
	l.do("stop")
}
