package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/flow"
	"github.com/ckanner/flywheel/internal/task"
)

func TestInvestigateAndFollow(t *testing.T) {
	l := newLab(t, "codex", host())
	exe := l.dir + "/agents"
	l.ok(os.WriteFile(exe, []byte(`#!/usr/bin/python3 -B
import sys,json,os,pathlib
P=pathlib.Path
assert P("code.txt").read_text()=="开工"
assert not P(".git").exists()
home=P(__file__).parent
q=json.loads(P(".fw/question.json").read_text())
follow=any("Try again" in f.read_text() for f in P(".fw/facts").glob("*.txt"))
peer=P(".fw/paper.json").exists()
with (home/'observed').open('a') as f:f.write(str((peer,follow))+'\n')
if peer:
 assert "Read,Glob,Grep" in sys.argv and ("--resume" in sys.argv)==follow
 paper=json.loads(P(".fw/paper.json").read_text())
 assert paper["Version"]==(2 if follow else 1)
 payload=dict(supported=True,reason="exact quote",evidence=[dict(id="E1",valid=True,reason="only line")])
 print(json.dumps(dict(type="result",subtype="success",session_id="review",structured_output=payload)))
else:
 assert ("resume" in sys.argv)==follow
 proof=dict(id="E1",source="code.txt",start=1,end=1,quote="开工",shows="content")
 row=dict(question=q["question"],conclusion="Original text",evidence=[proof],outcome="answer",unknowns="future updates",supports=[],ruled_out=[],owner="",affected="",cause="",missing="",blocked_by="",next="",final="",process="",telemetry="",normal_sample="",mitigation="",tried="")
 P(sys.argv[sys.argv.index("-o")+1]).write_text(json.dumps(dict(queries=[],reports=[row])))
 print(json.dumps(dict(type="thread.started",thread_id="research")))
 print(json.dumps(dict(type="turn.completed",usage=dict(input_tokens=2))))
`), 0700))
	l.write(l.home+"/config.toml", fmt.Sprintf("[codex]\nprogram=%q\n[claude]\nprogram=%q\n", exe, exe))
	l.write(l.tree+"/code.txt", "unrelated change")
	cmd := exec.CommandContext(t.Context(), l.fw, "start", l.task, "--kind", "investigate", "--request", "What is written?")
	cmd.Dir = l.tree
	cmd.Env = append(l.env(), "HOME="+l.dir+"/user")
	if b, e := cmd.CombinedOutput(); e != nil {
		l.fail("start %v %s", e, b)
	}
	settled := func(n string) {
		t.Helper()
		l.until("第"+n+"版定稿", func(s status) bool { return strings.Contains(s.Line, "第 "+n+" 版 · 定稿") })
	}
	settled("1")
	l.refused("merge", "1")
	l.killJudge()
	settled("1")
	state := func() task.State {
		var s task.State
		l.ok(task.ReadJSON(l.home+"/tasks/"+l.task+"/state.json", &s))
		return s
	}
	a := state()
	link, _, e := flow.Link(t.Context(), l.home, l.tree, l.task, a.Study.Paper)
	l.ok(e)
	l.do("follow", "Try again")
	settled("2")
	l.killJudge()
	settled("2")
	b := state()
	if flow.CheckOrigin(l.home, &link) == nil || !b.FinishedStudy() || len(b.Study.History) != 2 || b.Study.Calls != 4 || b.Study.Paper == a.Study.Paper {
		t.Fatal(b.Study)
	}
	if read(l.tree+"/code.txt") != "unrelated change" || read(l.dir+"/observed") != "(False, False)\n(True, False)\n(False, True)\n(True, True)\n" {
		t.Fatal(read(l.dir + "/observed"))
	}
	l.do("stop")
}
