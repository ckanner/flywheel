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
    assert "--json" in sys.argv and "--output-schema" in sys.argv
    page = json.loads(Path(".fw/review.json").read_text())
    old = page["open"] or []
    integration = page.get("integration")
    assert len(old) == (1 if "resume" in sys.argv and not integration else 0)
    value = dict(matrix=[dict(id=k, where="code.txt:1", conclusion="checked") for k in page["due"]],
                 carried=[], findings=[])
    line = Path("code.txt").read_text()
    proof = dict(path="code.txt", start=1, end=1, quote=line)
    if integration:
        assert "resume" in sys.argv and line == "correct" and Path("other").read_text() == "new"
        assert "other" in page["changed"] and integration["merged"] != integration["prior"]
    elif old:
        assert line == "correct" and old[0]["id"] == "F1"
        value["carried"].append(dict(id="F1", status="resolved", reason="correct", evidence=[proof], patch="", command=""))
    else:
        assert line == "partial"
        finding = dict(id="F1", target="code.txt", criterion="A2", severity="blocker",
                       defect="", mechanism="", fix="finish the word", evidence=[proof],
                       command="", patch="", files=[], distinct="")
        value["findings"] = [finding, dict(finding, id="F2", evidence=[dict(proof, quote="wrong")])]
    Path(arg("-o")).write_text(json.dumps(value))
    print(json.dumps(dict(type="thread.started", thread_id="review")))
    print(json.dumps(dict(type="turn.completed", usage={"input_tokens": 10})))


def develop():
    hooks = json.loads(Path(arg("--settings")).read_text())["hooks"]
    os.environ.update(CLAUDE_PID=str(os.getpid()), CLAUDE_CODE_ENTRYPOINT="cli")
    chat = Path(os.environ["FW_HOME"]) / "fixture.jsonl"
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
        name = re.search(r"\.fw/mail/inbox/(\d+)\.md", prompt)
        assert name, prompt
        n = int(name[1])
        letter = Path(name[0]).read_text()
        assert "状态：有效" in letter
        if "- start " in letter:
            assert ".fw/task.md" in letter
            content = "incorrect"
        elif "- fix A1" in letter:
            content = "partial"
        else:
            assert "- fix F1" in letter and "- fix F2" not in letter, letter
            content = "correct"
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


if "exec" in sys.argv:
    review()
else:
    develop()
