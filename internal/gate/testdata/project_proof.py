"""与 Go 一起跑的总图剧本。只打印有 --emit 的用例，不触及磁盘。"""
from next_step import project_step, joint_valid, joint_start, resegment
from random import Random
import copy
import json
import sys

emit = "--emit" in sys.argv
counts = {}


def step(m, expect=None):
    result = project_step(m)
    counts[result[0]] = counts.get(result[0], 0) + 1
    if expect:
        assert result == list(expect), (m, expect, result)
    if emit:
        print(json.dumps([m, result], separators=(",", ":")))
    return result


def graph():
    return dict(Revision="v1", Applied="v1", Parts=[
        dict(ID="a", State="empty"), dict(ID="b", State="empty"),
        dict(ID="c", State="empty", After=["a", "b"])])


def scripts():
    pending = [("start", "3"), ("contract", "2"), ("fix", "carry")]
    assert resegment(1, 1, 2, pending) == (1, 2, pending)
    assert resegment(3, 3, 5, pending) == (1, 6, [("start", "1")] + pending[1:])
    assert resegment(2, 1, 1, []) == (1, 2, [("start", "1")])
    m = graph()
    a, b, c = m["Parts"]
    step(m, ("plan", "a"))
    a["State"] = "waiting"
    step(m, ("plan", "b"))
    a["State"] = b["State"] = "approved"
    step(m, ("reserve", "a"))
    a["State"] = "reserved"
    for _ in range(3):  # 记完编号才断，还没建出来
        step(copy.deepcopy(m), ("launch", "a"))
    a["State"] = "running"
    step(m, ("reserve", "b"))
    b["State"] = "running"
    a["State"] = "candidate"
    step(m, ("wait", ""))
    b["State"] = "candidate"
    step(m, ("plan", "c"))
    c["State"] = "approved"
    step(m, ("wait", ""))
    a["State"] = "done"
    step(m, ("wait", ""))
    b["State"] = "done"
    step(m, ("reserve", "c"))
    c["State"] = "running"
    m["Revision"] = "v2"
    step(m, ("adopt", ""))
    m["Applied"] = "v2"
    b["State"] = "stopped"
    step(m, ("hold", "c"))
    c["Held"] = True
    step(m, ("blocked", "b"))
    b["State"] = "cancelled"
    step(m, ("blocked", "b"))
    b["State"] = "done"
    c["Manual"] = True
    step(m, ("wait", ""))
    c["Manual"] = False
    step(m, ("recheck", "c"))
    c["Changed"] = True
    a["State"] = "candidate"
    step(m, ("wait", ""))
    m["Parts"].append(dict(ID="d", State="empty"))
    step(m, ("plan", "d"))
    m["Parts"].pop()
    a["State"] = "done"
    step(m, ("revise", "c"))
    c.update(Held=False, State="done", Changed=False)
    step(m, ("audit", ""))
    m["Audit"] = "missing"
    step(m, ("repair", ""))
    m["Audit"] = "passed"
    step(m, ("finish", ""))
    m = graph()
    a, b, c = m["Parts"]
    a["State"] = "cancelled"
    step(m, ("plan", "b"))
    b.update(State="observe", Due=True)
    step(m, ("remind", "b"))
    b.update(Notified=True)
    step(m, ("blocked", "a"))
    a.update(State="running")
    m["Paused"] = True
    step(m, ("hold", "a"))
    a["Held"] = True
    step(m, ("wait", ""))
    page = dict(Candidate="tree", Revision="map", Next="b", Agreement="order")
    for field in page:
        for invalid in ("", "other", None):
            stale = dict(page, **{field: invalid})
            assert not joint_valid(page, stale)
            assert not joint_start(stale, page, True, False)
    for check in (None, False, True):
        for changed in (None, False, True):
            assert joint_start(page, page, check, changed) == (check is True and changed is False)


def campaign(n):
    rng = Random(45)
    for i in range(n):
        m = graph()
        if i % 73 == 0:
            m["Revision"] = ""
        elif i % 17 == 0:
            m["Applied"] = "v0"
        m["Paused"] = i % 10 == 0
        m["Planning"] = i % 5 == 0
        m["Audit"] = rng.choice(["", "passed", "missing", "checking"])
        parts = m["Parts"]
        for p in parts:
            p.update(State=rng.choice(["running", "empty", "reserved", "approved", "candidate",
                "done", "cancelled", "stopped", "waiting", "observe"]))
            for key in ("Manual", "Held", "Changed", "Due", "Notified"):
                p[key] = rng.randrange(4) == 0
        rng.shuffle(parts)
        act, key = step(m)
        assert project_step(copy.deepcopy(m)) == [act, key]
        if act in ("finish", "audit", "repair"):
            assert all(p["State"] == "done" for p in parts)
            assert act != "finish" or m["Audit"] == "passed"
        if act in ("reserve", "launch", "recheck", "plan", "revise"):
            assert m["Revision"] == m["Applied"] and not m["Paused"]
            p = next(p for p in parts if p["ID"] == key)
            assert not p["Manual"]
            upstream = [d["State"] for d in parts if d["ID"] in p.get("After", [])]
            if act in ("reserve", "launch", "recheck"):
                assert not p["Changed"] and set(upstream) <= {"done"}
                assert (act == "launch") == (p["State"] == "reserved")
            else:
                assert not m["Planning"] and set(upstream) <= {"done", "candidate"}
                if act == "revise":
                    assert set(upstream) <= {"done"}


if __name__ == "__main__":
    scripts()
    campaign(2400 if emit else 20000)
    if not emit:
        print(sum(counts.values()), counts)
