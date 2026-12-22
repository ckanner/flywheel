#!/usr/bin/env python3
"""随机排操作，规格先走一遍，把每一步做了什么、规格走完是什么样子写出来，给外层（observe → advance → record）逐步对照。

  python3 outer.py <从第几个种子> <几串>     标准输出一行一串 JSON

gate 的 lockstep.py 比的是裁判自己；这里比的是外层：读到的问题、申诉、回执、代码，按什么先后、什么时候交给裁判，
什么时候才算用掉。规格里一眼就能看完的事照抄规格；外层自己多出来的只有一件，就是先核对申诉的证据：
证据没核对完，这条申诉先不给规格看，会话当作还没说完（收回执、作废旧信照做，不敲门，不查）；问题照样先摆出来；
代码、对应表变了，核对完的结论也不算数，重新核对。不改 next_step.py。
"""
import json
import os
import random
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "../../../internal/gate/testdata"))
import next_step as m  # noqa: E402

m.SEGMENTS = 0
SHOWN = dict(knocked="有效", received="有效", new="有效", void="作废", done="已办")


class Quiet:
    def __getattr__(s, name): return lambda *a: None


class World:
    def __init__(w):
        w.code = w.table = 0
        w.session = "idle"
        w.question = w.dispute = None
        w.filed = None              # 写出来、还没被规格收走的申诉
        w.receipts = set()
        w.truth = Quiet()
        w.j = m.Judge(w)
        w.acts = []
        w.named = w.turns = 0       # 这个会话起过几个编号、说过几轮：换了会话从头来

    def lost(w, L): return False
    def check_stopped(w): pass
    def check_started(w, n): pass
    def appeal_started(w, *a): pass
    def appeal_stopped(w): pass
    def knock(w, L): pass
    def new_session(w): w.question = w.dispute = w.filed = None; w.named = w.turns = 0

    def name(w, kind):
        w.named += 1
        return "%s%d" % (kind, w.named)

    def unproved(w):
        """这条申诉要先核对，还没核对完。"""
        d, j = w.filed, w.j
        return bool(d and not d["proved"] and d["ver"] == j.contract and d["issue"] in j.open and d["issue"] not in j.ruled)

    def proving(w):
        """现在正核对着：看到过它，结论还没出来。摆着问题也照样核对。"""
        j = w.j
        return bool(w.unproved() and w.filed["seen"] and not j.paused and not j.quota and (not j.wait or j.wait[0] == "question") and w.session == "idle")

    def look(w):
        j, d = w.j, w.filed
        now = (w.code, w.table)
        if d and d["seen"] and d["seen"] != now: d["proved"] = False; d["seen"] = None      # 核对着的停掉，下次看到再重新核对
        show = d and not w.question and not j.wait and not j.paused and not j.quota and w.session == "idle"
        if show:
            d["seen"] = now
            if w.unproved():
                w.session = "grace"; a = j.step(); w.session = "idle"; j.stop_check()
                assert a is None, a
                if d["slow"]: return None
                d["proved"] = True
                return "verify"
            w.dispute = (d["issue"], d["proof"], d["ver"])
        a = j.step()
        if show and w.filed is d and w.dispute is None: w.filed = None
        w.dispute = None
        return a

    def settle(w):
        for _ in range(60):
            a = w.look()
            if a is None: return
            w.acts.append(a)
        raise SystemExit("规格停不下来")


def view(w):
    j = w.j
    L = j.letter
    return dict(
        Wait=[j.wait[0], str(j.wait[2] or "") if j.wait[0] != "deliver" else ""] if j.wait else None,
        Todo=["%s:%s" % (k, v if k in ("fix", "ruled", "start", "contract") else "") for k, v in j.todo],
        Open=sorted(j.open), Ruled=sorted(j.ruled), Contract=j.contract, Launch=j.launch, Paused=j.paused, Quota=j.quota,
        Letter=SHOWN[L["state"]] if L else "", Tries=L["tries"] if L else 0, Check=bool(j.check), Upgraded=j.upgraded)


def run(seed):
    r = random.Random(seed)
    w = World()
    j = w.j
    ops = []
    n = problems = 0
    busy = None

    def op(name, **k):
        w.acts = []
        w.settle()
        ops.append(dict(Op=name, Acts=w.acts, Want=view(w), **k))

    op("begin")
    for _ in range(r.randint(10, 60)):
        if j.done: break
        c = []
        L = j.letter
        fixes = [i[1] for i in L["items"] if i[0] in ("fix", "ruled")] if L else []
        if busy is None:
            if L and L["state"] == "knocked": c += ["turn"] * 8
            if j.check: c += ["check"] * 8
            if w.proving(): c += ["prove"] * 6
            if j.wait and not j.paused:
                c += dict(question=["answer"] * 5 + ["hold"], appeal=["reply"] * 5, dispute=["decide"] * 5, stuck=["stuck"] * 5, deliver=["rework"] * 3)[j.wait[0]]
                if j.wait[0] != "deliver": c += ["files"] * 3       # 等你的时候，你在开发那格跟它说话，它又写了一条
            c += ["edit"] + ["files"] * (4 if j.open else 1)
        else:
            c += ["stop"] * 8
        if j.paused: c += ["resume"] * 9
        if j.quota: c += ["back"] * 9
        if r.random() < .3: c += ["contract", "restart", "pause", "out"] * 2
        e = r.choice(c)
        k = {}

        def moved():
            if r.random() < .25: w.table += 1
            else: w.code += 1
            k.update(Code=w.code, Table=w.table)

        def files(pool):
            nonlocal n
            what = r.choice(["q", "d", "d", "d", "qd", "qd"])
            version = lambda: r.choice([j.contract] * 4 + [max(1, j.contract - 1)])
            if "q" in what and w.question is None:
                n += 1; w.question = version(); k["Q"] = dict(ID=w.name("q"), Contract=w.question, Question="题%d" % n)
            if "d" in what and w.filed is None:
                n += 1
                w.filed = d = dict(issue=r.choice((pool or sorted(j.open) or ["没有这条"]) * 3 + ["没有这条"]), ver=version(), proof=r.choice(["成立", "成立", "不成立", "核对不了"]),
                                   slow=r.random() < .5, proved=False, seen=None)
                k["D"] = dict(ID=w.name("d"), Contract=d["ver"], Issue=d["issue"], Evidence="证据%d" % n)
                k["Proof"], k["Slow"] = d["proof"], d["slow"]

        if e == "turn":
            n += 1; w.turns += 1; busy = n, w.turns; w.session = "busy"; j.turn_started(n, L["id"], L["knock"]); k["Turn"] = w.turns
        elif e == "stop":
            (turn, k["Turn"]), busy = busy, None
            how = r.choice(["receipt"] * 3 + ["files"] * 2 + ["both", "none"]) if fixes else r.choice(["receipt"] * 5 + ["files", "both", "none"])
            if how in ("files", "both"): files(fixes)
            if how in ("receipt", "both"):
                w.receipts.add(L["id"]); k["Receipt"] = True
                if r.random() < .6: moved()
            w.session = "idle"; j.turn_stopped(turn, bool(w.question or w.filed))
        elif e == "files":
            files([])
            if not k: continue
        elif e == "prove":
            w.filed["proved"] = True
        elif e == "check":
            got = set()
            if r.random() >= .2:
                got = {p for p in j.open if r.random() < .7}
                if not got or r.random() < .3: problems += 1; got.add("p%d" % problems)
            k["Open"] = sorted(got)
            j.check_done(j.check[0], dict(stage="review" if got else "pass", fails=set(), open=got))
        elif e in ("answer", "hold"): j.answer(j.wait[1], "hold" if e == "hold" else "ok")
        elif e == "reply": k["Kept"] = r.random() < .5; j.appeal_reply(j.wait[1], k["Kept"])
        elif e in ("decide", "stuck"):
            k["Side"] = r.choice(["dev", "review"] if e == "decide" else ["keep", "fresh"]); n += 1; j.unstick(j.wait[1], k["Side"], n)
        elif e == "rework": n += 1; j.ask_rework(j.wait[1], n)
        elif e == "edit": moved()
        elif e == "contract": k["Drop"] = [p for p in sorted(j.open) if r.random() < .4]; j.contract_changed(k["Drop"])
        elif e == "pause": j.pause()
        elif e == "resume": j.resume()
        elif e == "out": j.quota_out()
        elif e == "back": j.quota = False
        elif e == "restart": j.restart()
        op(e, **k)
    return dict(Seed=seed, Ops=ops)


for seed in range(int(sys.argv[1]), int(sys.argv[1]) + int(sys.argv[2])):
    print(json.dumps(run(seed), ensure_ascii=False))
