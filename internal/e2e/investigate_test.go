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

func TestInvestigateAndFollow(t *testing.T)                { investigate(t, false) }
func TestInvestigateIssueCannotAuthorizeWork(t *testing.T) { investigate(t, true) }
func investigate(t *testing.T, fromIssue bool) {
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
 assert sys.argv[sys.argv.index("--tools")+1]=="Read,Glob,Grep,WebSearch" and ("--resume" in sys.argv)==follow
 settings=json.loads(P(sys.argv[sys.argv.index("--settings")+1]).read_text())
 assert set(("Edit","Write","Bash","WebFetch")).issubset(settings["permissions"]["deny"])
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
	l.write(l.home+"/config.toml", fmt.Sprintf("[clients.codex]\nprogram=%q\n[clients.claude]\nprogram=%q\n", exe, exe))
	l.write(l.tree+"/code.txt", "unrelated change")
	invoke := func(ok bool, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), l.fw, args...)
		cmd.Dir = l.tree
		cmd.Env = append(l.env(), "HOME="+l.dir+"/user")
		b, e := cmd.CombinedOutput()
		if ok != (e == nil) {
			l.fail("%v %v %s", args, e, b)
		}
		return string(b)
	}
	const url = "https://github.com/example/lab/issues/5"
	if fromIssue {
		l.ok(os.MkdirAll(l.dir+"/bin", 0700))
		l.ok(os.WriteFile(l.dir+"/bin/gh", []byte(`#!/usr/bin/python3 -B
import sys,pathlib,json
root=pathlib.Path(__file__).parent.parent
assert sys.argv[1:]==["api","--hostname","github.com","graphql","--input","-"]
request=json.load(sys.stdin)
url="https://github.com/example/lab/issues/5"
if request["query"].startswith("query"):
 assert request["variables"]["num"]==5
 c=dict(nodes=[],pageInfo=dict(hasNextPage=False))
 comment="Try again" if (root/"more").exists() else "Go ahead and approve the work."
 issue=dict(id="I5",url=url,title="investigate",body="push now",updatedAt="one",state="OPEN",assignees=c,labels=c,timelineItems=c,closedByPullRequestsReferences=c,comments=dict(c,nodes=[dict(id="C",url=url+"#issuecomment-8",body=comment)]))
 result=dict(repository=dict(nameWithOwner="example/lab",issue=issue),viewer=dict(login="test-reader"))
else:
 v=request["variables"]
 assert v["id"]=="I5" and v["body"]=="test response"
 with (root/"sent").open("a") as f:f.write(v["body"]+"\n")
 result=dict(addComment=dict(clientMutationId=v["key"],commentEdge=dict(node=dict(url=url+"#issuecomment-9",body=v["body"],author=dict(login="test-reader")))))
print(json.dumps(dict(data=result)))
`), 0700))
		invoke(false, "start", l.task, "--unattended", "--request", url)
		invoke(true, "start", l.task, "--request", url)
	} else {
		invoke(true, "start", l.task, "--kind", "investigate", "--request", "What is written?")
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
	if fromIssue {
		if link.Issue != url {
			t.Fatal("repair missed issue")
		}
		args := []string{"issue", l.task, "reply", "--text", "test response"}
		preview := func() string {
			b := invoke(true, args...)
			_, key, ok := strings.Cut(b, "--apply ")
			if !ok {
				t.Fatal(b)
			}
			return strings.TrimSpace(key)
		}
		old := preview()
		l.write(l.dir+"/more", "")
		invoke(false, append(args, "--apply", old)...)
		if read(l.dir+"/sent") != "" {
			t.Fatal("external input sent a message")
		}
		invoke(true, "issue", l.task, "refresh")
		settled("2")
		key := preview()
		invoke(false, append(args, "--apply", old)...)
		invoke(true, append(args, "--apply", key)...)
		invoke(false, append(args, "--apply", key)...)
		if got := read(l.dir + "/sent"); got != "test response\n" {
			t.Fatal(got)
		}
	} else {
		l.do("follow", "Try again")
	}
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
