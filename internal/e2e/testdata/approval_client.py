#!/usr/bin/python3 -B
"""Scripted wire fixture, invoked directly instead of either official CLI."""
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import time


def arg(name):
    return sys.argv[sys.argv.index(name) + 1]


def review():
    gemini = "--json-schema" in sys.argv
    home = Path(__file__).parent if gemini else Path(os.environ["CODEX_HOME"]).parent.parent
    if (home/"drop-review").exists():
        waiting = home/"drop-review"
        waiting.rename(home/"signed-out")
        if (home/"early-exit").exists():
            print("not logged in", file=sys.stderr)
            sys.exit(1)
        print(json.dumps(dict(type="turn.failed",error=dict(code="authentication_failed",message="official login required"))))
        sys.exit(1)
    if gemini:
        assert arg("--model") == "gemini-4-carbon-high"
        assert "--conversation" not in sys.argv and "--sandbox" in sys.argv
    else:
        assert "--json" in sys.argv and "--output-schema" in sys.argv
    if Path(".fw/input.json").exists():
        art = json.loads(Path(".fw/input.json").read_text())
        assert art["manifest"]["source"] == "stitch"
        assert Path(".fw/proof/design-c.png").is_file()
        assert "resume" not in sys.argv and not gemini
        note = dict(id="P1", interaction="checked", copy="readable", api="possible", suggestions=[])
        Path(arg("-o")).write_text(json.dumps(dict(pages=[note])))
        print(json.dumps(dict(type="thread.started", thread_id="visual-review")))
        print(json.dumps(dict(type="turn.completed", usage={"input_tokens": 10})))
        return
    page = json.loads(Path(".fw/review.json").read_text())
    if "inventory" in page and "map" in page:
        assert "resume" not in sys.argv and Path("B1/code.txt").read_text()=="correct"
        assert Path("B2/label.txt").read_text()=="complete"
        rows=[]
        for k in page["inventory"]:
            label=k in ("R2","A2")
            proof=dict(path="B2/label.txt" if label else "B1/code.txt",start=1,end=1,quote="complete" if label else "correct")
            rows.append(dict(id=k,state="done",evidence=proof,reason="checked"))
        Path(arg("-o")).write_text(json.dumps(dict(coverage=rows)))
        print(json.dumps(dict(type="thread.started",thread_id="audit")))
        print(json.dumps(dict(type="turn.completed",usage=dict(input_tokens=13))))
        return
    if "request" in page:
        if gemini:
            assert Path(".fw/task.md").read_text()==""
            option = dict(approach="先添加标签",delivery=["标签","单词"],risks=["先后顺序"],checks=["核对单词与标签"])
            print(json.dumps(dict(status="SUCCESS",conversation_id="alternate",response=option)))
            return
        assert "Word" in Path(".fw/task.md").read_text()
        assert "open" not in page
        quotes = {"范围":"碰到：code.txt", "取舍":"显示正确的词", "R1":"存入正确的单词", "A1":"检查", "A2":"单词完整"}
        if "map" in page:
            assert page["map"]["blocks"][0]["id"]=="B1"
            quotes={"范围":"总图","取舍":"显示正确的词","R1":"存入正确的单词","R2":"添加标签","A1":"单词正确","A2":"标签完整"}
        elif "第 2 块" in Path(".fw/task.md").read_text():
            quotes={"范围":"碰到：label.txt","取舍":"显示正确的词","R2":"添加标签","A1":"检查","A2":"标签完整"}
        if "options" in page:
            assert page["options"]["Second"]["Door"]=="agy"
            assert page["options"]["Decision"]["choice"]=="原稿"
            quotes.update(R2="添加标签",A3="标签符合要求")
        if "design" in page:
            assert "resume" not in sys.argv
            assert page["design"]["Sheet"]["Reviewer"] == "codex"
            quotes.pop("A2")
            quotes["A1"] = "读得清单词"
        assert set(page["due"]) == set(quotes)
        if "amendment" in page:
            assert "resume" in sys.argv and "revised" in page["old"]
            assert len(page["changes"]) == 4 and "完整" in page["amendment"]
        rows = [dict(item=k, quote=q, why="checked", block=False) for k, q in quotes.items()]
        if "revise" in page["request"] and "resume" not in sys.argv:
            rows[0]["block"] = True
        Path(arg("-o")).write_text(json.dumps(dict(rows=rows, advice=["advice"])))
        print(json.dumps(dict(type="thread.started", thread_id="planning-review")))
        print(json.dumps(dict(type="turn.completed", usage={"input_tokens": 10})))
        return
    if (home/"blocks").exists():
        assert Path("code.txt").read_text()=="correct"
        if "第 2 块" in Path(".fw/task.md").read_text():
            assert Path("label.txt").read_text()=="complete"
        response=dict(matrix=[dict(id=k,where="code.txt:1",conclusion="checked") for k in page["due"]],carried=[],findings=[])
        Path(arg("-o")).write_text(json.dumps(response))
        print(json.dumps(dict(type="thread.started",thread_id="review-part")))
        print(json.dumps(dict(type="turn.completed",usage=dict(input_tokens=12))))
        return
    if (home/"split").exists():
        segment = page["segment"]
        assert page["due"] == {1:["A1","A2"],2:["A1","A3"],3:["A1","A2","A3"]}[segment]
        assert Path("code.txt").read_text()=="correct"
        value = dict(matrix=[dict(id=k, where="code.txt:1", conclusion="checked") for k in page["due"]],carried=[],findings=[])
        if segment==3:
            text=Path("label.txt").read_text()
            assert ("resume" in sys.argv)==(text=="complete")
            value["coverage"]=[]
            for k in page["inventory"]:
                label=k in ("R2","A3")
                proof=dict(path="label.txt" if label else "code.txt",start=1,end=1,quote=text if label else "correct")
                state="partial" if k=="R2" and text!="complete" else "done"
                value["coverage"].append(dict(id=k,state=state,reason="check label",evidence=proof))
        else:
            assert "inventory" not in page and "resume" not in sys.argv
        Path(arg("-o")).write_text(json.dumps(value))
        print(json.dumps(dict(type="thread.started",thread_id="segment-"+str(segment))))
        print(json.dumps(dict(type="turn.completed",usage=dict(input_tokens=12))))
        return
    old = page["open"] or []
    integration = page.get("integration")
    amended = "Word amended" in Path(".fw/task.md").read_text()
    if old and not gemini and (home/"switch-reader").exists():
        (home/"switch-reader").rename(home/"signed-out")
        print(json.dumps(dict(type="turn.failed",error=dict(code="authentication_failed",message="need login"))))
        sys.exit(1)
    assert len(old) == (1 if gemini or "resume" in sys.argv and not integration and not amended else 0)
    value = dict(matrix=[dict(id=k, where="code.txt:1", conclusion="checked") for k in page["due"]],
                 carried=[], findings=[])
    line = Path("code.txt").read_text()
    proof = dict(path="code.txt", start=1, end=1, quote=line)
    if integration:
        assert "resume" in sys.argv and line == "correct" and Path("other").read_text() == "new"
        assert "other" in page["changed"] and integration["merged"] != integration["prior"]
    elif amended:
        assert "resume" in sys.argv and line=="correct"
    elif old:
        assert line == "correct" and old[0]["id"] == "F1"
        value["carried"].append(dict(id="F1", status="resolved", reason="correct", evidence=[proof], patch="", command=""))
    else:
        assert line == "partial"
        finding = dict(id="F1", target="code.txt", criterion="A2", severity="blocker",
                       defect="", mechanism="", fix="finish the word", evidence=[proof],
                       command="", patch="", files=[], distinct="")
        value["findings"] = [finding, dict(finding, id="F2", evidence=[dict(proof, quote="wrong")])]
    if gemini:
        Path(__file__).with_name("gemini").write_text(old[0]["id"])
        print(json.dumps(dict(status="SUCCESS",conversation_id="review-next",response=value)))
        return
    Path(arg("-o")).write_text(json.dumps(value))
    print(json.dumps(dict(type="thread.started", thread_id="review")))
    print(json.dumps(dict(type="turn.completed", usage={"input_tokens": 10})))


def develop():
    hooks = json.loads(Path(arg("--settings")).read_text())["hooks"]
    os.environ.update(CLAUDE_PID=str(os.getpid()), CLAUDE_CODE_ENTRYPOINT="cli")
    plan = os.environ["FW_SEAT"] == "plan"
    chat = Path(os.environ["FW_HOME"]) / ("planning.jsonl" if plan else "fixture.jsonl")
    escalate = (Path(os.environ["FW_HOME"]) / "escalate").exists()
    split = (chat.parent/"split").exists()
    blocks=(chat.parent/"blocks").exists()
    if blocks and not plan:
        chat=chat.with_name(Path.cwd().parent.name+".jsonl")
    if split and not plan:
        chat = chat.with_name("launch-"+os.environ["FW_LAUNCH"]+".jsonl")
    if escalate:
        n = int(os.environ["FW_LAUNCH"])
        assert n in (1, 2)
        assert arg("--model") == ("claude-opus-5-5" if n == 1 else "claude-fable-5-2")
        assert "--resume" not in sys.argv
        chat = chat.with_name("tier-%d.jsonl" % n)
    chat.touch()
    session = arg("--resume") if "--resume" in sys.argv else arg("--session-id")
    prompt = sys.argv[-1]

    def send(name, wait=False):
        hook = hooks[name][0]["hooks"][int(wait)]
        argv = shlex.split(hook["command"])
        assert argv.pop(0) == "exec"
        payload = dict(session_id=session, transcript_path=str(chat), hook_event_name=name, prompt=prompt, prompt_id=turn)
        raw = json.dumps(payload).encode()
        if not wait:
            subprocess.run(argv, input=raw, check=True)
            return
        child = subprocess.Popen(argv, stdin=subprocess.PIPE, stderr=subprocess.PIPE)
        child.stdin.write(raw)
        child.stdin.close()
        return child

    def add(**row):
        with chat.open("a") as f:
            print(json.dumps(row), file=f)

    turn = ""
    send("SessionStart")
    while True:
        turn = str(time.time_ns())
        send("UserPromptSubmit")
        sleeper = send("UserPromptSubmit", True)
        add(type="user", promptId=turn, message=dict(content=prompt))
        if (chat.parent / "hang").exists():
            with (chat.parent/"hung-turns").open("a") as log:
                print(session, os.getpid(), "--resume" in sys.argv, file=log)
            while True:
                time.sleep(1)
        if plan:
            raw = Path(os.environ["FW_HOME"],"fixture.md").read_text()
            if "feedback.json" in prompt:
                feedback = json.loads(Path(".fw/feedback.json").read_text())
                if blocks:
                    path=re.search(r"\.fw/draft/parts/([a-f0-9-]+)/",feedback["feedback"])[1]
                    assert Path(".fw/source-"+path+"/B1/code.txt").read_text()=="correct"
                    place=Path(".fw/draft/parts",path)
                    place.mkdir(parents=True,exist_ok=True)
                    (place/"task.md").write_text((chat.parent/"second.md").read_text())
                    (place/"ready.json").write_text('{"ready":true}')
                elif split:
                    key=re.search(r'"alternative":"([a-f0-9]{64})"',feedback["feedback"])[1]
                    Path(".fw/draft/comparison.json").write_text(json.dumps(dict(alternative=key,choice="原稿",tradeoff="先定词再定标签")))
                elif "revision" in feedback:
                    assert "完整" in feedback["request"]
                    raw = raw.replace("# Word", "# Word amended").replace("单词完整", "单词完整并且没有多余空格")
                    changes=[dict(how="改写" if x=="A2" else "没变", **{"from":x,"to":x}) for x in ("R1","A1","A1.1","A2")]
                    Path(".fw/draft/changes.json").write_text(json.dumps(changes))
                else:
                    assert "范围" in feedback["feedback"]
                    raw = raw.replace("# Word", "# Word revised")
            if blocks:
                Path(".fw/draft/first.md").write_text((chat.parent/"first.md").read_text())
                Path(".fw/draft/map.md").write_text((chat.parent/"blocks").read_text())
            if "交：设计稿" in raw:
                [folder] = Path(".fw").glob("design-*")
                key = folder.name.removeprefix("design-")
                Path(".fw/draft/design.json").write_text(json.dumps(dict(id=key, compare=[], responses=[])))
            Path(".fw/draft/task.md").write_text(raw)
            Path(".fw/draft/ready.json").write_text('{"ready":true}')
            send("Stop")
            add(type="system", subtype="turn_duration", promptId=turn)
            prompt = sleeper.stderr.read().decode().strip()
            if sleeper.wait() != 2:
                return
            continue
        name = re.search(r"\.fw/mail/inbox/(\d+)\.md", prompt)
        assert name, prompt
        n = int(name[1])
        letter = Path(name[0]).read_text()
        assert "状态：有效" in letter
        if (chat.parent / "repeat-question").exists():
            # Keep submitting a question for the original contract, even
            # when the next letter contains the answer and a newer version.
            with (chat.parent / "turns").open("a") as f:
                print(n, "answer" if "- answer " in letter else "first", file=f)
            question = dict(id="again", contract=1, question="保留哪一份？",
                            options=[dict(key="1", text="第一份", kind="choice")])
            Path(".fw/mail/question.json").write_text(json.dumps(question))
            send("Stop")
            add(type="system", subtype="turn_duration", promptId=turn)
            prompt = sleeper.stderr.read().decode().strip()
            if sleeper.wait() != 2:
                return
            continue
        if blocks:
            content="correct"
            if "第 2 块" in Path(".fw/task.md").read_text():
                assert Path("code.txt").read_text()=="correct"
                Path("label.txt").write_text("complete")
        elif split:
            content="correct"
            if "- start " in letter:
                assert "--resume" not in sys.argv
                if os.environ["FW_LAUNCH"]=="2":
                    assert Path("code.txt").read_text()=="correct" and "第 2 段" in letter
                    Path("label.txt").write_text("temp")
            else:
                assert "whole.R2" in letter and os.environ["FW_LAUNCH"]=="2",letter
                Path("label.txt").write_text("complete")
        elif "- start " in letter:
            assert ".fw/task.md" in letter
            content = "incorrect"
        elif "- contract 2" in letter:
            assert "Word amended" in Path(".fw/task.md").read_text()
            assert Path("code.txt").read_text()=="correct"
            content = "correct"
        elif "- fix A1" in letter:
            content = "partial"
        else:
            assert "- fix F1" in letter and "- fix F2" not in letter, letter
            content = "correct"
        if escalate:
            if os.environ["FW_LAUNCH"] == "2":
                assert "升档" in letter and ".fw/task.md" in letter
                assert "- fix A1" in letter
            content = "incorrect"
        if not blocks or "第 2 块" not in Path(".fw/task.md").read_text():
            Path("code.txt").write_text(content)
        Path(".fw/cases.json").write_text(json.dumps({"A1.1":"test_word.py#test_word"}))
        Path(".fw/mail/done").mkdir(exist_ok=True)
        with Path(".fw/mail/done/%d.json" % n).open("x") as f:
            json.dump(dict(letter=n, how="changed", note=content), f)
        send("Stop")
        add(type="system", subtype="turn_duration", promptId=turn)
        prompt = sleeper.stderr.read().decode().strip()
        if sleeper.wait() != 2:
            return


def develop_neon():
    assert "--sandbox" in sys.argv and arg("--model") == "gemini-4-neon-high"
    hooks = json.loads(Path(".agents/hooks.json").read_text())["flywheel"]
    chat = Path.home()/".gemini/antigravity-cli/brain/test/.system_generated/logs/transcript_full.jsonl"
    chat.parent.mkdir(parents=True)
    index = 0

    def add(source, kind, text):
        nonlocal index
        with chat.open("a") as f:
            print(json.dumps(dict(source=source, type=kind, status="DONE", step_index=index, content=text)), file=f)
        index += 1

    def send(name):
        argv = shlex.split(hooks[name][0]["command"])
        payload = dict(rootConversationId="test", conversationId="test", transcriptPath=str(chat),
                       hookEventName=name, initialNumSteps=index, terminationReason="NO_TOOL_CALL", fullyIdle=True)
        return subprocess.check_output(argv, input=json.dumps(payload).encode())

    prompt = arg("-i")
    add("USER_EXPLICIT", "USER_INPUT", "<USER_REQUEST>\n"+prompt+"\n</USER_REQUEST>")
    send("SessionStart")
    for iteration, result in enumerate(["incorrect", "partial", "correct"]):
        send("PreInvocation")
        name = re.search(r"\.fw/mail/inbox/(\d+)\.md", prompt)
        assert name and ["- start ", "- fix A1", "- fix F1"][iteration] in Path(name[0]).read_text()
        add("MODEL", "PLANNER_RESPONSE", "")
        add("MODEL", "GENERIC", "done with tool")
        send("PreInvocation")
        Path("code.txt").write_text(result)
        Path(".fw/cases.json").write_text(json.dumps({"A1.1":"test_word.py#test_word"}))
        Path(".fw/mail/done").mkdir(exist_ok=True)
        with Path(".fw/mail/done/"+name[1]+".json").open("x") as f:
            json.dump(dict(letter=int(name[1]), how="changed", note=result),f)
        add("MODEL", "PLANNER_RESPONSE", "done")
        raw = send("Stop")
        if iteration == 2:
            assert not raw
            while True:
                time.sleep(1)
        reply = json.loads(raw)
        assert reply["decision"] == "continue"
        prompt = reply["reason"]
        add("SYSTEM", "SYSTEM_MESSAGE", "The following is a <SYSTEM_MESSAGE> not actually sent by the user. It is provided by the system as important information to pay attention to.\n\n<SYSTEM_MESSAGE>\nStop hook blocked termination: "+prompt+"\n</SYSTEM_MESSAGE>")


if "app-server" in sys.argv:
    home = Path(os.environ["CODEX_HOME"]).parent.parent
    assert json.loads(input())["method"] == "initialize"
    print(json.dumps(dict(id=1, result={})), flush=True)
    assert json.loads(input())["method"] == "initialized"
    assert json.loads(input())["method"] == "account/read"
    account = None if (home/"signed-out").exists() else dict(type="chatgpt")
    (home/"queried").write_text("ok" if account else "out")
    print(json.dumps(dict(id=2, result=dict(account=account, requiresOpenaiAuth=True))), flush=True)
elif "exec" in sys.argv or "--json-schema" in sys.argv:
    review()
elif "-i" in sys.argv:
    develop_neon()
else:
    develop()
