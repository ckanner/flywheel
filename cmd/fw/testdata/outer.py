#!/usr/bin/env python3
"""随机排操作，规格先走一遍，把每一步做了什么、规格走完是什么样子写出来，给外层（收件 → 轮询 → 记流水）逐步对照。

  python3 outer.py <从第几个种子> <几串>     标准输出一行一串 JSON

gate 的 lockstep.py 比的是裁判自己；这里比的是外层：钩子、对话记录、读到的问题和申诉、回执、代码，按什么先后、什么时候
交给裁判，什么时候才算用掉。规格里有的事照抄规格，不改 next_step.py。外层自己多出来的有这几件，这里另写一份独立的：

  核对  申诉先核对证据：没核对完，这条先不给规格看，会话当作还没说完（收回执、作废旧信照做，不敲门，不查）；问题照样先摆出来；
        代码、对应表变了，核对完的结论也不算数，重新核对。
  归属  问题、申诉归这一次启动，不归哪个会话。同一格里换会话、切回旧会话、关格再开，都不动它们：没办的照办。只有换启动号，
        旧的没办的才作废，留下的文件不管读不读得懂都不算数。规格已经摆给你的题、正在问评审的申诉不动。
        办没办过只认这一份文件。编号只是个标签：编号重用了、内容一字不差，只要是另写的一份，就是新的一件；办过的那份原样还在，
        不重来。还没办就改写了，按新的那份来，正在核对的重新核对；挪走了，就当没提过。
  一轮  开始、停下各有钩子和对话记录两个来源，先后不定，也可能只来一个。钩子缺了该有的字段，就等于它没来：不认轮，不验信，
        不结轮，不切会话，额度也不认（要另外提醒一句，这里不管）；它投到的时候已经没人在等了，也一样只看记录。
        会话只有三种：闲着、忙、刚停下还没到时候；没有“说不清”。只从记录里看见的开始，等它结束了才算信送到。
        没头没尾的停下什么都不算（带着额度用完的，额度照记），迟到的开始、停下也是，不管是哪个会话的。
        忙着换会话、客户端没了，都照规格结掉这一轮：有回执、留下了没办的问题或申诉（读不读得懂都算）才算有交代。
        忙着的时候又送进来一句，并进这一轮，轮号不变：不另开一轮，那一句要是敲门，信照样算送到。
        一轮没结，给规格看的代码、对应表、回执一直是它开头那一份；写到一半的不算。上一轮没结就来了新的一轮：先结上一轮，看到它留下的，
        再开新的一轮。
        切到一个会话，它的记录里早先写着的都是历史，没结束的也是；只有消息自己报的那一轮不是。新开的、清空的会话没有历史，从头读。
        刚结掉上一轮、新的一轮又只从记录里看见：这时看到的代码可能已经是它干了一半的，先认它带的敲门，再看代码。
        停下比开始先到：记着，记录里后来开出这一轮，就是已经停了的。没见过的会话来的停下，额度照记；见过的旧会话来的，丢。
  闸    开始的钩子坏了，裁判就可能以为它空着、其实正在干活。这时候只有做了收不回来的几件事要先停下来问人：自动换启动号（要收掉客户端）、
        摆出新的交付页、收下合并点头返工。那一轮后来有凭据说结了（完整的停下，或者记录里结束又等够了），或者换了会话、客户端没了、你按了继续，就不用问了。
  读得懂  规格收得了的时候，写坏了的一份看三眼就停下来；改好了、挪走了自己解开，你按继续重新数。规格这时收不了问题和申诉（在等你、暂停、额度用完、在忙、刚停下），那两份文件坏着也不碍事，看多少眼都一样。
  原话  你裁定时带的话跟着下一封信走，那封办完了才算送到，作废了就跟到再下一封；恰好送到一次。
"""
import copy
import json
import os
import random
import sys

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "../../../internal/gate/testdata"))
import next_step as m  # noqa: E402

m.SEGMENTS = 0
SKIP = os.environ.get("FW_OUTER_SKIP", "").split(",")       # 查毛病的时候先不排这几样：操作的名字，或者 old spoiled same new bad race back over gone spoil extra blind ghost strange noend early broken waits first
LIVING = "knocked", "received", "new"


class Quiet:
    def __getattr__(s, name): return lambda *a: None


class World:
    def __init__(w):
        w.code = w.table = 0
        w.session = "idle"
        w.question = w.dispute = None
        w.qtext = w.shown = ""      # 写着的题；摆给你、送去评审的是哪一句
        w.filed = None              # 写出来、还没被规格收走的申诉
        w.receipts = set()
        w.truth = Quiet()
        w.acts = []
        w.sid = w.most = 0          # 第几个会话，一共有过几个
        w.kept = {}                 # 这个客户端里有过的会话：轮号数到哪儿
        w.past = []                 # 这个客户端里结了的轮
        w.away = False              # 客户端没了，暂停着，新的还没开
        w.turn = None               # 没结的那一轮
        w.wrote = {}                # 问题、申诉最近写的那一份
        w.named, w.used = 0, []     # 起过几个编号，都是哪些
        w.missed = False            # 敲门丢了
        w.esc = False               # 按了 Esc，还在留给你的那一分钟里
        w.doubt = None              # 有一条开始的钩子坏了，那一轮结没结还没有凭据：它报的会话和轮号、当时没结的是哪一轮
        w.heard = False             # 这个客户端来过完整的停下、会话消息：比它早的坏钩子说的是早就过去的事
        w.known = 0                 # 裁判以为还在的那个会话
        w.unseen = w.ghost = False  # 客户端去了裁判没跟上的会话；正在那儿干着
        w.broken = None             # 盘上有一份写坏了的：question 还是 dispute
        w.just = False              # 上次看过以后，刚结过一轮
        w.halt = w.user = w.asked = False       # 停着是因为它、因为你、因为闸
        w.text = {}                 # 每件事的原话
        w.mail = {}                 # 每封信该写哪几句
        w.letters = {}
        w.words = []                # 裁定时带的话
        w.j = m.Judge(w)
        w.fresh()

    def fresh(w, back=0):
        """换了会话。back 是切回以前的哪一个。轮号是会话自己数的。"""
        if w.sid: w.kept[w.sid] = w.turns
        w.sid = back or w.most + 1
        w.most = max(w.most, w.sid)
        w.turns = w.kept.get(w.sid, 0)

    def lost(w, L): lost, w.missed = w.missed, False; return lost
    def check_stopped(w): pass
    def check_started(w, n): pass
    def appeal_started(w, *a): pass
    def appeal_stopped(w): pass
    def new_session(w): w.question = w.dispute = w.filed = w.broken = w.doubt = None; w.unseen = w.ghost = False; w.heard = True; w.fresh(); w.kept, w.past = {}, []

    def knock(w, L):
        w.sync()
        if L["id"] in w.mail: return
        w.letters[L["id"]] = L
        says = w.mail[L["id"]] = []
        for kind, i in L["items"]:
            if kind in ("fix", "ruled"): says.append(i.split("\0")[1] if "\0" in i else w.text["review", i])
            elif kind != "start": says.append(w.text[kind, i])
        for r in w.words:
            if r["letter"] or r["withdrawn"] or r["side"] == "review" and not {("fix", r["issue"]), ("ruled", r["issue"])} & set(L["items"]): continue
            r["letter"] = L["id"]; says += [r["text"], r["original"]]

    def sync(w):
        for r in w.words:
            L = w.letters.get(r["letter"])
            if L and L["state"] == "void": r["letter"] = None
            if r["side"] == "review" and r["issue"] not in w.j.open and not (L and L["state"] == "done"): r["withdrawn"] = True

    def name(w, r, kind):
        """给这一份起个编号。会话之间谁也不知道谁用过什么，自己也会忘：撞上是常事。"""
        if not w.used or "same" in SKIP or r.random() < .7:
            w.named += 1
            w.used.append((kind, "%s%d" % (kind[0], w.named)))
            return w.used[-1][1]
        return r.choice(w.used)[1]

    def unproved(w):
        """这条申诉要先核对，还没核对完。"""
        d, j = w.filed, w.j
        return bool(d and not d["proved"] and d["ver"] == j.contract and d["issue"] in j.open and d["issue"] not in j.ruled)

    def proving(w):
        """现在正核对着：看到过它，结论还没出来。摆着问题也照样核对。"""
        j = w.j
        return bool(w.unproved() and w.filed["seen"] and not j.paused and not j.quota and (not j.wait or j.wait[0] == "question") and w.session == "idle")

    def risky(w):
        """规格下一步是不是自动换启动号，或者摆出新的交付页。在副本上走一步看看。"""
        was, w.j.w = w.j, None
        try: t = copy.deepcopy(was)
        finally: was.w = w
        t.w = stub = Quiet()
        stub.code, stub.table, stub.session, stub.receipts, stub.question, stub.dispute, stub.truth = w.code, w.table, w.session, set(w.receipts), w.question, w.dispute, Quiet()
        return t.step() == "deliver" or t.launch != was.launch

    def ask_first(w): w.asked = True; w.j.pause()

    def look(w):
        j, d = w.j, w.filed
        w.just = False
        if w.asked and not w.doubt:                         # 等到它停了：闸自己开
            w.asked = False
            if not w.user and not w.halt: j.resume(); return "clear"
        if w.halt and not w.broken:
            w.halt = False
            if not w.user and not w.asked: j.resume(); return "readable"
        if w.broken and not (j.wait or j.paused or j.quota) and w.session == "idle": w.halt = True; j.pause()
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
        q, sid = w.question, w.sid
        if w.doubt and w.risky(): w.ask_first()
        a = j.step()
        w.sync()
        if a in ("ask", "appeal") and j.wait[0] == "question" and q and not w.question: w.shown = w.qtext
        if sid == w.sid:
            if show and w.dispute is None:
                w.filed = None
                if a in ("ask", "appeal") and j.wait[0] in ("dispute", "appeal"): w.shown = d["evidence"]
        w.dispute = None
        return a

    def settle(w):
        for _ in range(60):
            a = w.look()
            if a is None: return
            w.acts.append(a)
        raise SystemExit("规格停不下来")

    # ---- 一轮 ----
    def begin(w, n, hooked, knock, first=False):
        """hooked：开始的钩子来了，字段齐全，还在等着。不然就是只从对话记录里看见的。first：记录比钩子先看到。"""
        w.stop(False)                                       # Esc 以后还没到时候就又说了话：上一轮到此为止
        w.turns += 1
        w.turn = dict(n=n, no=w.turns, knocks=[(w.j.letter["id"], knock)] if knock else [], left=None)
        if w.just and (first or not hooked): w.tell()       # 刚看的这一眼，代码可能是它干了一半的：先认信
        w.session = "grace"; w.j.step()                     # 它留下的先看到，再开新的一轮
        w.session = "busy"
        if hooked: w.tell()

    def tell(w):
        """这一轮的开始坐实了：钩子报的当场算，只有对话记录的等它结束才算。"""
        t = w.turn
        for letter, knock in t["knocks"]: w.j.turn_started(t["n"], letter, knock)
        t["knocks"] = []

    def hide(w, was):
        """一轮还没结，它写下的先不给规格看。"""
        w.turn["left"] = w.code, w.table, w.receipts
        w.code, w.table, w.receipts = was

    def show(w):
        if w.turn["left"]: (w.code, w.table, w.receipts), w.turn["left"] = w.turn["left"], None

    def stop(w, excused, quota=False):
        """这一轮到此为止。它留下的代码、回执这时才看得到。"""
        if not w.turn: return
        w.tell(); w.just = True
        w.show()
        w.j.turn_stopped(w.turn["n"], bool(excused or quota or w.question or w.filed or w.broken))
        if quota: w.j.quota_out()
        w.past.append((w.sid, w.turn["no"])); w.turn = None
        w.session = "grace" if w.esc else "idle"            # Esc 留给你的那一分钟，后来的对话不能缩短

    def over(w):
        """等够了：记录里写着结束，之后没有动静。"""
        t, d = w.turn, w.doubt
        if t and d and d["sid"] in (w.sid, None) and (d["no"] == t["no"] or d["open"] is not t or d["sid"] and not d["no"] and not d["ended"]): w.doubt = None     # 说的是这一轮，或者这一轮是它之后才开的
        w.esc = False; w.stop(False); w.session = "idle"

    def bad_start(w, lack, sid, no): w.doubt = dict(sid=None if lack == "session" else sid, no=None if lack == "turn" else no, open=w.turn, ended=w.session == "grace")
    def halted(w): w.doubt = None; w.heard = True              # 完整的停下、会话消息


def view(w):
    j = w.j
    L = j.letter
    w.sync()
    living = L and L["state"] in LIVING
    return dict(
        Wait=[j.wait[0], str(j.wait[2] or "") if j.wait[0] != "deliver" else ""] if j.wait else None,
        Shown=w.shown if j.wait and j.wait[0] in ("question", "dispute", "appeal") else "",
        Todo=["%s:%s" % (k, v if k in ("fix", "ruled", "start", "contract") else "") for k, v in j.todo],
        Open=sorted(j.open), Ruled=sorted(j.ruled), Contract=j.contract, Launch=j.launch, Paused=j.paused, Quota=j.quota,
        Letter=L["state"] if L else "", Tries=L["tries"] if L else 0, Lost=L["lost"] if L else 0, Check=bool(j.check), Upgraded=j.upgraded,
        Session=w.session, Doubt=bool(w.doubt), Asked=w.asked, Says=sorted(set(w.mail[L["id"]])) if living else [],
        Sent=sorted(x["text"] for x in w.words if x["letter"] and w.letters[x["letter"]]["state"] == "done"), Done=j.done)


def run(seed):
    r = random.Random(seed)
    w = World()
    j = w.j
    ops = []
    n = problems = 0

    def op(name, **k):
        w.acts = []
        w.sync()
        launch = j.launch
        w.settle()
        assert not w.missed
        if not j.paused: w.away = False
        if j.launch != launch and "Old" not in k and r.random() < .5 and "old" not in SKIP: k["Old"] = dict(leftover(), Late=True)
        ops.append(dict(Op=name, Acts=w.acts, Want=view(w), Session="s%d" % w.sid, **k))

    def say(what):
        nonlocal n
        n += 1
        return "%s〔%d〕" % (what, n)

    def leftover():
        """换启动号之前，旧客户端最后留下的：好好的一条、写了一半、缺字段、拿用过的编号写了别的。"""
        old = w.last_used if w.last_used else None
        how = r.choice(["valid"] + (["half", "nocontract"] + ["reuse"] * 2 * bool(old)) * ("spoiled" not in SKIP))
        return dict(Name=r.choice(["question", "dispute"]) if how != "reuse" else old[0], How=how, ID=old[1] if how == "reuse" else "q%d" % (w.named + 1),
                    Issue=(sorted(j.open) or ["没有这条"])[0], Contract=j.contract, Text=say("旧会话留下的"))

    w.last_used = None
    op("begin")
    for _ in range(r.randint(10, 60)):
        if j.done: break
        c = []
        L = j.letter
        fixes = [i[1] for i in L["items"] if i[0] in ("fix", "ruled")] if L else []
        w.last_used = w.used[-1] if w.used else None
        quiet = not w.question and not w.filed and not w.broken
        alter = ["rewrite"] * 2 + ["remove"] if not quiet and "over" not in SKIP else []
        waits = [] if not j.wait or j.paused else dict(question=["answer"] * 5 + ["hold"], appeal=["reply"] * 5 * (not j.quota) + ["restart"] * 3, dispute=["decide"] * 5, stuck=["stuck"] * 5,
                                                       deliver=["rework"] * 3 + ["merge"] + ["ack"] * 3 * bool(j.rework))[j.wait[0]]
        if w.session != "idle" and "waits" not in SKIP: c += waits + ["check"] * 2 * bool(j.check)      # 它忙着，你照样答题；检查也照样出结果
        if w.session == "busy":
            c += ["stop"] * 8 + ["esc", "switch", "reseat", "talk"] + ["work"] * 2
            if L and L["state"] == "knocked": c += ["join"] * 3 + ["turn"] * 2 * ("early" not in SKIP)
        elif w.session == "grace":
            c += ["wait"] * 5 + ["talk", "switch"] + alter + ["reseat"] * ("waits" not in SKIP)
            if L and L["state"] == "knocked": c += ["turn"] * 2 * ("early" not in SKIP)
        else:
            if L and L["state"] == "knocked":
                c += ["turn"] * 8
                if quiet: c += ["lost"]
            if j.check: c += ["check"] * 8
            if w.proving(): c += ["prove"] * 6
            c += waits
            if waits and j.wait[0] != "deliver": c += ["files"] * 3         # 等你的时候，你在开发那格跟它说话，它又写了一条
            c += ["edit", "switch", "talk", "reseat"] + ["files"] * (4 if j.open else 1) + alter
            c += ["ghost"] * (2 + 2 * bool(j.check or j.wait)) * (not w.ghost)
            if quiet and not (j.wait or j.paused or j.quota): c += ["broken"]
            if w.ghost: c += ["ghoststop"] * 3 + ["edit"] * 3
        c = [x for x in c if x not in SKIP and not (w.away and x in ("turn", "talk", "switch", "reseat", "lost", "files", "rewrite", "ghost")) and not (w.unseen and x == "reseat")]
        if w.past and not w.away: c += ["late"] * ("late" not in SKIP)
        if not w.away and "strange" not in SKIP and r.random() < .3: c += ["strange"]
        if j.paused: c += ["resume"] * 9
        if j.quota: c += ["back"] * 9
        if r.random() < .2: c += ["contract", "restart", "pause", "out"] * 2
        e = r.choice(c)
        k = {}
        living = L and L["state"] in LIVING
        if "spoil" not in SKIP and e not in ("remove", "broken") and not w.broken and (w.session != "idle" or j.wait or j.paused or j.quota) and r.random() < .15:
            empty = [x for x, y in (("question", w.question), ("dispute", w.filed)) if not y]
            if empty: k["Spoil"] = r.choice(empty)      # 规格收不了的时候，盘上搁过半份文件，看了好几眼，后来又没了
        def moved():
            if r.random() < .25: w.table += 1
            else: w.code += 1
            k.update(Code=w.code, Table=w.table)

        def files(pool, over=False):
            """写一份问题、申诉。over：还没办的那一份在，就改写它；不然只写空着的。"""
            what = r.choice(["q", "d", "d", "d", "qd", "qd"])
            version = lambda: r.choice([j.contract] * 4 + [max(1, j.contract - 1)])
            again = lambda kind: w.wrote.get(kind) if r.random() < .25 and "same" not in SKIP else None       # 又写一份，和上一份一字不差
            if e == "rewrite": what = "q" * (w.question is not None or w.broken == "question") + "d" * (w.filed is not None or w.broken == "dispute")
            if "q" in what and (over or w.question is None):
                q = again("q") or dict(ID=w.name(r, "question"), Contract=version(), Question=say("题"))
                k["Q"] = w.wrote["q"] = q
                if w.broken == "question": w.broken = None
                w.qtext, w.question = q["Question"], q["Contract"]
            if "d" in what and (over or w.filed is None):
                old = again("d")
                d, w.filed = old if old else (dict(
                    ID=w.name(r, "dispute"), Contract=version(), Issue=r.choice((pool or sorted(j.open) or ["没有这条"]) * 3 + ["没有这条"]), Evidence=say("证据")),
                    dict(proof=r.choice(["成立"] * 3 + ["不成立", "核对不了", "核对不了"]), slow=r.random() < .5))
                w.filed = dict(w.filed, issue=d["Issue"], ver=d["Contract"], evidence=d["Evidence"], proved=False, seen=None)
                if w.broken == "dispute": w.broken = None
                k["D"] = d; w.wrote["d"] = d, dict(proof=w.filed["proof"], slow=w.filed["slow"])
                k["Proof"], k["Slow"] = w.filed["proof"], w.filed["slow"]

        def left():
            """停下之前写下了什么。早先写下、还没给规格看的，先算上。"""
            w.show()
            how = r.choice(["receipt"] * 3 + ["files"] * 2 + ["both", "none"]) if fixes and e != "talk" else r.choice(["receipt"] * 5 + ["files", "both", "none"])
            if how in ("files", "both"): files(fixes, over=r.random() < .3 and "over" not in SKIP)
            if how in ("receipt", "both") and L and L["state"] in LIVING:
                w.receipts.add(L["id"]); k["Receipt"] = True
                if r.random() < .6: moved()

        def start(knock):
            nonlocal n
            k["Start"] = r.choice(["hook"] * 6 + ["chat", "chathook", "hookchat"] + ["chatgone", "gonechat"] * ("gone" not in SKIP) + ["chatbad", "badchat"] * 2 * ("bad" not in SKIP))
            k["Lack"] = r.choice(["turn", "prompt", "session"]) if "bad" in k["Start"] else ""
            if w.unseen and (k["Lack"] or k["Start"] == "chat"): k["Start"], k["Lack"] = "hook", ""      # 裁判没跟上的会话，要有一条完整的开始才跟得上
            hooked, had = k["Start"] in ("hook", "chathook", "hookchat"), bool(w.turn)
            was = w.code, w.table, set(w.receipts)
            late = not hooked and "early" not in SKIP and r.random() < .5           # 裁判看见它的时候，它已经改了一半
            if late and had: w.show(); moved()
            if w.unseen: k["New"], k["To"], w.unseen, w.ghost = True, "s%d" % w.sid, False, False
            elif "new" not in SKIP and r.random() < .1 and (hooked or "gone" in k["Start"]):      # 换了会话，报会话号的钩子没来，从这一轮才看出来
                k["New"] = True
                switched()
            elif "first" not in SKIP and r.random() < .1 and k["Start"].startswith("chat"):       # 换了会话，会话消息来的时候，记录里已经有它的第一轮了
                k["New"] = k["First"] = True
                switched()
                if k["Src"] == "resume" and k["Start"] in ("chat", "chatbad"): k["Start"], k["Lack"], hooked = "chathook", "", True
            n += 1
            if k["Lack"] and k["Start"] != "chatbad": w.bad_start(k["Lack"], w.sid, w.turns + 1)
            if k["Lack"] and knock and "Code" not in k and "New" not in k and not late and r.random() < .3:     # 这一轮很短，对话记录还没写，停下就到了：等记录写出来再认，再等够了结掉
                k["Start"] = "bad"; k["Quota"] = r.random() < .5; k["NoEnd"] = "noend" not in SKIP and r.random() < .5
                w.halted()
                if k["Quota"]: j.quota_out(); j.step()
            w.begin(n, hooked, knock, k["Start"].startswith("chat"))
            k["Turn"] = w.turn["no"]
            if k["Start"] == "chatbad": w.bad_start(k["Lack"], w.sid, w.turns)
            if late and not had: moved(); w.hide(was)

        def switched():
            w.stop(False)
            back = [s for s in w.kept if s != w.sid]
            back = r.choice(back) if back and r.random() < .3 and "back" not in SKIP else 0
            followed = back and back == w.known             # 裁判一直跟着它：别处写进去的也当真，这里不排
            w.fresh(back)
            k["To"] = "s%d" % w.sid                         # 同一步里还可能接着换启动号，那时走完是另一个会话
            if not followed: history()
            k["Src"] = "resume" if back or k.get("Extra") else "clear"
            w.unseen = w.ghost = False; w.known = 0
            if e == "switch" or k.get("First"): w.halted()

        def history():
            """这个会话在别的终端里用过：记录里多了一轮，多半没写结束。"""
            if r.random() < .3 and "extra" not in SKIP: w.turns += 1; k["Extra"], k["Ended"] = w.turns, r.random() < .3

        if e == "turn":
            i = r.choice([len(L["knocks"]) - 1] * 4 + list(range(len(L["knocks"]))))        # 也可能是前一次敲的，迟到了
            k["Knock"] = i + 1; start(L["knocks"][i])
            if k["Start"] == "bad": w.over()
        elif e == "talk": start(None)
        elif e == "stop":
            left()
            k["Turn"], k["Stop"] = w.turn["no"], r.choice(["hook"] * 6 + ["chat", "chathook"] + ["badchat", "chatbad"] * ("bad" not in SKIP))
            k["Quota"] = k["Stop"] in ("hook", "chathook") and r.random() < .08
            if k["Stop"] in ("hook", "chathook"): w.halted(); w.stop(False, k["Quota"])
            else: w.over()
        elif e == "esc":
            was = w.code, w.table, set(w.receipts)
            left()
            k["Turn"], k["Stop"] = w.turn["no"], r.choice(["chathook", "none"])
            w.esc = True; w.session = "grace"; w.tell()
            if k["Stop"] != "none": w.halted(); w.stop(False)
            else:                                       # 停下的钩子没来：这一轮还没结，回执和代码等它结了再一起看
                w.hide(was)
        elif e == "work":                               # 干到一半写下的：回执可以早早就写好，代码接着改
            was = w.code, w.table, set(w.receipts)
            left(); w.hide(was)
            k["Turn"] = w.turn["no"]
            if "bad" not in SKIP: k["Noise"], k["Lack"] = r.choice([("", ""), ("start", "prompt"), ("start", "turn"), ("stop", "turn"), ("stop", "session")])
            if k.get("Noise") == "start": w.bad_start(k["Lack"], w.sid, w.turn["no"])
        elif e == "wait": w.over()
        elif e == "switch":
            if w.session == "busy" and r.random() < .4: left()
            switched()
        elif e == "reseat":                             # 客户端没了，再开一格，接回同一个会话
            if w.session == "busy" and r.random() < .6: left()
            w.stop(False); w.past, w.away = [], j.paused
            w.doubt = None; w.heard = True                  # 按过 Esc 留给你的那一分钟照旧
            history()
        elif e == "join":
            i = r.choice([len(L["knocks"]) - 1] * 4 + list(range(len(L["knocks"]))))
            k["Turn"], k["Knock"] = w.turn["no"], i + 1
            k["Start"] = r.choice(["hook"] * 3 + ["chat"] + ["chatbad"] * ("bad" not in SKIP)) if "early" not in SKIP else "hook"
            k["Lack"] = r.choice(["turn", "prompt", "session"]) if k["Start"] == "chatbad" else ""
            w.turn["knocks"].append((L["id"], L["knocks"][i]))
            if k["Start"] == "hook": w.session = "grace"; j.step(); w.session = "busy"; w.tell()        # 不然等它停了再认
            if k["Lack"]: w.bad_start(k["Lack"], w.sid, w.turn["no"])
        elif e == "late":
            s, k["Turn"] = r.choice(w.past); k["Of"] = "s%d" % s
            k["Late"] = r.choice(["stop"] * 2 + ["gone"] * ("gone" not in SKIP) + ["badstart", "badstop"] * ("bad" not in SKIP) + ["alive"] * ("strange" not in SKIP))
            k["Lack"] = r.choice(["prompt", "session"]) if k["Late"] == "badstart" else "session" if k["Late"] == "badstop" else ""
            if k["Lack"] == "session" and k["Late"] == "badstart" and not w.heard: w.bad_start("session", None, k["Turn"])
        elif e == "strange":                            # 没见过的会话来的停下
            k["Quota"] = r.random() < .3; w.halted()
            if k["Quota"]: j.quota_out()
        elif e == "ghost":                              # 换了会话，会话、开始两条都坏：它在干活，裁判以为空着
            if not w.unseen: w.known = w.sid; w.fresh(); w.unseen = True; k["To"] = "s%d" % w.sid
            w.ghost = True; w.turns += 1; k["Turn"] = w.turns; k["Lack"] = r.choice(["path", "prompt", "turn", "session"])
            if L and L["state"] == "knocked" and r.random() < .5: k["Knock"] = len(L["knocks"])
            w.bad_start(k["Lack"], w.sid, w.turns)
        elif e == "ghoststop":
            w.ghost = False; k["Turn"], k["Lack"] = w.turns, r.choice(["", "", "session"]); k["Quota"] = not k["Lack"] and r.random() < .2
            if not k["Lack"]:
                w.halted()
                if k["Quota"]: j.quota_out()
        elif e == "broken": k["Name"] = w.broken = r.choice(["question", "dispute"])
        elif e == "lost": w.missed = True
        elif e in ("files", "rewrite"):
            files([], over=e == "rewrite")
            if not k.keys() & {"Q", "D"}: continue
        elif e == "remove":                             # 你或者客户端把没办的那份挪走了
            k["Gone"] = r.choice([x for x, y in (("question", w.question), ("dispute", w.filed)) if y or w.broken == x])
            if k["Gone"] == w.broken: w.broken = None
            elif k["Gone"] == "question": w.question = None
            else: w.filed = None
        elif e == "prove": w.filed["proved"] = True
        elif e == "check":
            got, fails = set(), set()
            if r.random() < .2: fails = {"k%d\0没过%d" % (i, r.choice([1, 1, 2])) for i in range(1, 3) if r.random() < .7} or {"k1\0没过1"}
            elif r.random() >= .2:
                got = {p for p in sorted(j.open) if r.random() < .7}
                if not got or r.random() < .3: problems += 1; got.add("p%d" % problems)
            k["Fails"] = [f.split("\0") for f in sorted(fails)]
            k["Open"] = [[p, say(p + "的说明")] for p in sorted(got)]
            for p, text in k["Open"]: w.text["review", p] = text
            j.check_done(j.check[0], dict(stage="checks" if fails else "review" if got else "pass", fails=fails, open=got))
        elif e == "answer": k["Text"] = say("好"); w.text["answer", j.wait[1]] = k["Text"]; j.answer(j.wait[1], "ok")
        elif e == "hold": j.answer(j.wait[1], "hold"); w.user = True
        elif e == "reply": k["Kept"] = r.random() < .7; j.appeal_reply(j.wait[1], k["Kept"])
        elif e in ("decide", "stuck"):
            k["Side"] = r.choice(["dev", "review"] if e == "decide" else ["keep", "fresh", "fresh"]); k["Text"] = say("听我的")
            if e == "decide": w.words.append(dict(side=k["Side"], issue=j.wait[2], text=k["Text"], original=w.text["review", j.wait[2]], letter=None, withdrawn=False))
            elif k["Side"] == "fresh" and r.random() < .8 and "old" not in SKIP: k["Old"] = dict(leftover(), Late=r.random() < .5, Dwell=r.random() < .5)
            w.text["word", n] = k["Text"]
            if k["Side"] == "fresh": w.stop(False); w.esc = False; w.session = "idle"      # 正忙着：先结掉这一轮，再换
            j.unstick(j.wait[1], k["Side"], n)
        elif e in ("rework", "ack", "merge"):
            if e == "rework": k["Text"] = say("再改改"); k["Rid"] = n
            if e == "ack": k["Rid"] = r.choice(sorted(j.rework))
            if w.session != "idle": k["No"] = True
            elif w.doubt: k["No"] = True; w.ask_first()
            elif e == "rework": w.text["rework", n] = k["Text"]; j.ask_rework(j.wait[1], n)
            elif e == "ack": j.ack(j.wait[1], k["Rid"])
            else: k["No"] = not j.merge(j.wait[1])
        elif e == "edit":
            moved()
            if living and r.random() < .3 and "blind" not in SKIP: w.receipts.add(L["id"]); k["Receipt"] = True      # 这一轮的钩子、记录裁判一样没看见，回执倒是看见了
        elif e == "contract":
            k["Drop"] = [p for p in sorted(j.open) if r.random() < .4]; k["Text"] = say("新约定"); j.contract_changed(k["Drop"]); w.text["contract", j.contract] = k["Text"]
        elif e == "pause": j.pause(); w.user = True
        elif e == "resume": j.resume(); w.user = w.halt = w.asked = False; w.doubt = None
        elif e == "out": j.quota_out()
        elif e == "back": j.quota = False
        elif e == "restart": j.restart()
        op(e, **k)
        if "reject" in w.acts and living and L is j.letter and L["state"] in LIVING and w.session == "idle" and not w.question and not w.filed and not j.wait and not j.paused and not j.quota and r.random() < .5 and "race" not in SKIP:
            # 申诉刚被驳回，裁判正要再看一眼，回执和改好的代码同时落了盘：两样要配成一对，不能拿新回执配旧代码。
            before = ops.pop()
            k = {a: b for a, b in before.items() if a not in ("Op", "Acts", "Want", "Session")}
            w.receipts.add(j.letter["id"]); w.code += 1
            op(before["Op"], **k, Race=w.code)
    return dict(Seed=seed, Ops=ops)


for seed in range(int(sys.argv[1]), int(sys.argv[1]) + int(sys.argv[2])):
    print(json.dumps(run(seed), ensure_ascii=False))
