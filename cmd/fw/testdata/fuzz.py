#!/usr/bin/env python3
"""一个随机的客户端，它真的在不在干活由这里另记一本账；裁判只看得到钩子、对话记录和人按的键。不看裁判心里怎么想，只查四件事：

  误放    客户端真在干活（它那条开始裁判已经收下），裁判却换了启动号、摆出新的交付页，或者收下了合并、点头、返工
  拦着    客户端真闲着，等够了，还拦着：每一串都要归得进写明的那几类，归不进的就是毛病
  攒着办  同一串事，裁判攒成几批办和一条一条当场办，走到同一处
  最后按的 你最后按的是暂停，就该停着

  python3 fuzz.py <从第几个种子> <几串> [设置]      设置用逗号连：resume 你随时按暂停、继续；expired 等满走了的开始，记录可以晚一眼才写；
                                                  rough 乱序、重复投递、别的会话来的停下、客户端崩了、裁判重起、撤回一轮换了记录文件；
                                                  flip 换会话那条钩子和跟着的开始，谁先起来倒了半拍；ask 开发问问题，有时写坏；
                                                  blind 有一阵查不出盘上文件的身份（只有小模型能排）；split 只查攒着办；cases 定好的几串
裁判是 Judge 那一个类；加第四个参数 pipe，换成管道那一头的（真的程序，见 fuzz_go_test.go）：一行一个 JSON 问，一行一个 JSON 答，结果写到标准错误。
"""
import collections
import json
import os
import random
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))


class Judge:
    """小模型当裁判。fuzz 只用这里的几样。"""
    def __init__(s, model, begin):
        s.o = o = model.Outer("s1"); o.text = collections.defaultdict(str); s.posted = 0; o.settle()
        if begin != "new":      # page 摆着交付页；fail 没过一次、又在查，再没过就换启动号
            s.turn1(1)
            s.check(begin == "fail")
            if begin == "fail": s.turn1(2)
            else:
                while o.j.check: s.check(False)
    def turn1(s, n):
        o = s.o; o.post("start", n, knock=s.letter(), alive=True); o.line("start", n); o.code += 1; o.receipts.add(o.j.letter["id"]); o.post("stop", n); o.line("end", n, "done"); o.settle()
    # 事
    def post(s, op, no=None, now=True, **k):          # 缺字段的，模型收件时就把那一样抹掉，不给真程序拿不到的东西
        s.posted += 1; s.o.add((op, no), dict(k, id=k.get("id", "m%d" % s.posted)))
        if now: s.o.receive(); s.o.settle()
    def line(s, sid, *l): s.o.log.setdefault(sid, []).append(l)
    def length(s, sid): return len(s.o.log.get(sid, []))
    def look(s): s.o.settle()
    def tick(s): s.o.settle(); s.o.tick()         # 看一眼，隔一秒再看一眼
    def over(s): s.o.over(); s.o.settle()
    def code(s): s.o.code += 1
    def receipt(s): s.o.receipts.add(s.o.j.letter["id"])
    def check(s, fail): s.o.j.check_done(s.o.j.check[0], dict(stage="checks" if fail else "pass", fails={"k1"} if fail else set(), open=set())); s.o.settle()
    def act(s, what):
        o = s.o; j = o.j; w = j.wait[1]
        if what == "merge": return bool(o.page(lambda: j.merge(w)))
        return bool(o.page(lambda: (j.ask_rework(w, s.posted), 1)[1]))
    def pause(s): s.o.pause()
    def resume(s, seen): s.o.clock += 1; at = s.o.clock; s.o.add(lambda: s.o.resume(seen, at), {}, at)
    def question(s, bad): s.asks = getattr(s, "asks", 0) + 1; s.o.put("question", dict(ID="q%d" % s.asks, Contract=s.o.j.contract, Question="题"), bad)
    def mend(s): s.o.file.pop("question", None); s.o.settle()
    def answer(s, how): w = s.o.j.wait[1]; s.o.human(lambda: (s.o.j.answer(w, how), how == "hold" and s.o.pause(s.o.clock))); s.o.settle()
    def reborn(s, kept): s.o.reborn(kept); s.o.settle()
    def blind(s): s.o.blind = not s.o.blind
    def unstick(s, how): w = s.o.j.wait[1]; s.o.human(lambda: s.o.j.unstick(w, how, s.posted)); s.o.settle()
    def exited(s): s.o.exited(); s.o.settle()
    def next(s, sid): s.o.next = sid
    # 看
    def now(s): s.o.clock += 1; return s.o.clock
    def letter(s): L = s.o.j.letter; return (L["id"], L["knocks"][-1]) if L and L["state"] == "knocked" else None
    launch = property(lambda s: s.o.j.launch); gen = property(lambda s: s.o.gen); wait = property(lambda s: s.o.j.wait); done = property(lambda s: s.o.j.done)
    checking = property(lambda s: bool(s.o.j.check)); asked = property(lambda s: s.o.asked); paused = property(lambda s: s.o.j.paused); quota = property(lambda s: s.o.j.quota)
    seen = property(lambda s: list(s.o.seen)); session = property(lambda s: s.o.session()); turn = property(lambda s: s.o.turn and s.o.turn["key"][1:])
    def freed(s): s.o.j.quota = False; s.o.settle()
    acts = property(lambda s: s.o.j.done + len(s.o.j.rework)); sid = property(lambda s: s.o.sid); mailed = property(lambda s: bool(s.o.j.letter))
    def moved(s, sid): s.o.phys = sid                       # 客户端那边现在是哪个会话
    def gone(s, away): pass                                 # 裁判离开了、回来了：离开的时候只管往收件夹里放
    # 攒着办：放进收件夹、一次收完、看走到了哪儿
    def put(s, op, no, k): s.o.add((op, no), k)
    def human(s, what, at): s.o.add(dict(press=lambda: s.o.resume([], at), contract=lambda: s.o.j.contract_changed([]), freed=lambda: setattr(s.o.j, "quota", False))[what], {}, at)
    def receive(s): s.o.receive()
    def state(s):
        o = s.o; L = o.j.letter
        return dict(会话=o.sid, 轮=o.turn, 宽限=o.esc, 已结=sorted(map(str, o.closed)), 先到的停下=sorted(map(str, o.halts - o.closed)), 坏开始=o.doubt, 提醒=o.mind, 没着落=sorted(map(str, o.unheard)), 信=(L["id"], L["state"], L["tries"], L["lost"]),
                    额度=o.j.quota, 约定=o.j.contract, 切换=(o.base, o.last, o.first), 光标=dict(o.cur), 收过的=sorted(o.handled))


class Pipe(Judge):
    """管道那一头的裁判。每问一句，答回来的是它现在的样子。"""
    def __init__(s, model, begin): s.posted = 0; s.ask("new", begin=begin)
    def ask(s, do, /, **k):
        print(json.dumps(dict(k, do=do), ensure_ascii=False), flush=True); line = sys.stdin.readline()
        if not line: sys.exit("裁判那一头没了")
        s.v = json.loads(line)
        if s.v.get("why"): raise Hit("裁判停下来了：" + s.v["why"])
        return s.v.get("did")
    def post(s, op, no=None, now=True, **k): s.posted += 1; s.ask("post", op=op, no=no, now=now, k=dict(k, id=k.get("id", "m%d" % s.posted)))
    def line(s, sid, *l): s.ask("line", sid=sid, kind=l[0], no=l[1], x=l[2])
    def length(s, sid): return s.v["lens"].get(sid, 0)
    def check(s, fail): s.ask("check", fail=fail)
    def act(s, what): return s.ask("act", what=what)
    def resume(s, seen): s.ask("resume", seen=seen, born=s.now())
    def unstick(s, how): s.ask("unstick", how=how)
    def next(s, sid): s.ask("next", sid=sid)
    def moved(s, sid): s.ask("moved", sid=sid)
    def gone(s, away): s.ask("gone", away=away)
    def now(s): return s.ask("now")                         # 那一头的钟：登记座位用的也是它
    def letter(s): k = s.v["knock"]; return tuple(k) if k else None
    def put(s, op, no, k): s.ask("post", op=op, no=no, now=False, k=k)
    def human(s, what, at): s.ask("human", what=what, born=at)
    def question(s, bad): s.ask("question", fail=bad)
    def answer(s, how): s.ask("answer", how=how)
    def reborn(s, kept): s.ask("reborn", now=kept)
    def blind(s): sys.exit("真程序这一头排不出“查不出身份”")
    def state(s): return s.v["state"]
    wait = property(lambda s: tuple(s.v["wait"]) if s.v["wait"] else None); turn = property(lambda s: tuple(s.v["turn"]) if s.v["turn"] else None)
for _n in ("look", "tick", "over", "code", "receipt", "pause", "exited", "freed", "receive", "mend"): setattr(Pipe, _n, lambda s, _n=_n: s.ask(_n))
for _n in ("launch", "gen", "done", "checking", "asked", "paused", "quota", "seen", "session", "sid", "mailed", "acts"): setattr(Pipe, _n, property(lambda s, _n=_n: s.v[_n]))


class Hit(Exception): pass


class Client:
    def __init__(w, judge, r, flags):
        w.j, w.r, w.flags = judge, r, flags
        w.busy = False; w.turn = 0; w.sid = "s1"; w.most = 1; w.ids = {"s1": 5}; w.lag = None; w.away = False
        w.owed = {}         # 投到了、还没被人看过的坏开始：几时生的
        w.untold = set()    # 停了可是谁也没说的轮：停下没来或者坏了，记录里也没写结束
        w.transit = []      # 投出去还在路上的
        w.queued = set()    # 裁判离开时投到的坏开始：它回来以前，谁也没看过
        w.gen = judge.gen; w.told = True; w.looked = 0; w.trail = []; w.kinds = collections.Counter()
        w.seat = judge.gen, judge.launch    # 它自己是哪一代、哪个启动号；裁判换了启动号、还没收掉它的时候，它还是旧的
        w.paths, w.known, w.clean = {}, None, False         # 撤回过一轮的会话，现在写的是哪一份记录；哪一轮的开始裁判收下过
        w.want = False                      # 你最后按的是暂停
        w.fresh = False                     # 查不出身份的那一阵你按了换新会话，要等查得出了才办
        w.torn, w.dark, w.fog = False, False, False       # 问题写坏了；裁判这一阵查不出文件身份
    def file(w): return w.paths.get(w.sid, w.sid)
    def flush(w):
        if w.lag: w.j.line(*w.lag); w.lag = None
    def renew(w):
        """裁判换了一代客户端（照规矩换的）：新的会话，闲着。"""
        if w.j.gen == w.gen: return
        w.gen = w.j.gen; w.most += 1; w.sid = "s%d" % w.most; w.ids = {w.sid: 0}; w.busy = False; w.lag = None; w.owed = {}; w.untold = set(); w.told = True; w.seat = w.j.gen, w.j.launch      # 旧客户端路上的消息还会到
        w.j.moved(w.sid)
    def guard(w, f, what, mine=False):
        """mine：人自己点的头要收掉它，不算误放。"""
        j = w.j; L, wait, acts = j.launch, j.wait, j.acts; j.next("s%d" % (w.most + 1))
        did = f(); mine = mine or w.fresh
        if not w.dark: w.looked = j.now(); w.queued = set(); w.fresh = False      # 查不出身份的那一阵什么都没收，屏幕上也就没有新的
        page = j.wait and j.wait[0] == "deliver" and j.wait != wait
        if w.busy and w.told and not mine and (j.launch != L or page or j.acts > acts):
            raise Hit("误放：" + ("换启动号" if j.launch != L else "新交付页" if page else "收下了合并、返工"))
        if w.want and not j.paused and not j.done: raise Hit("你最后按的是暂停，却没停着")
        w.renew(); return did
    def post(w, op, n=None, **k):
        k = dict(dict(sid=w.sid, born=w.j.now(), length=w.j.length(w.file()), seat=w.seat, path=w.file()), **{a: b for a, b in k.items() if b is not None}); r = w.r
        if op == "start" and w.known != (w.seat, w.sid, n): w.told = w.clean = False
        if op == "stop" and "rough" in w.flags and r.random() < .1: w.send("stop", r.randint(1, 9), dict(k, sid="x%d" % r.randint(1, 3), quota=r.random() < .3))     # 子客户端也停了
        if op == "start" and k.get("lack"): w.owed[k["born"]] = 1
        if "rough" in w.flags and r.random() < .15: w.transit.append(((op, n), k)); return
        w.send(op, n, k)
        while w.transit and r.random() < .7: w.arrive(r.randrange(len(w.transit)))
    def arrive(w, i):
        """晚到的。客户端已经往下走了，那条钩子就不会还在等。"""
        (op, n), k = w.transit.pop(i)
        if op == "start" and (not w.busy or (n, k["sid"], k["seat"]) != (w.turn, w.sid, w.seat)): k["alive"] = False
        w.send(op, n, k)
    def send(w, op, n, k):
        if op == "start" and n == w.turn and k["sid"] == w.sid and k["seat"] == w.seat: w.told = True; w.known = w.seat, w.sid, n; w.clean = w.clean or not k.get("lack") and k["alive"]
        if w.away: w.j.post(op, n, now=False, **k); w.queued.add(k["born"])
        else: w.guard(lambda: w.j.post(op, n, **k), "收钩子")
        if "rough" in w.flags and "id" not in k and op != "session" and w.r.random() < .15: w.transit.append(((op, n), dict(k, id="m%d" % w.j.posted, alive=False)))     # 原件没删成，过一阵又看见它

    def step(w):
        w.act()
        # 好的开始收到了、它还在忙，就得显示在忙：不等到真的放行才喊
        if w.busy and w.clean and not (w.away or w.dark or w.fog or w.transit or w.j.done) and w.j.session != "busy": raise Hit("真忙着，说成 " + w.j.session)
    def act(w):
        j, r, F = w.j, w.r, w.flags
        c = ["look"] * 2 + ["tick", "away"] + ["check"] * 5 * j.checking + ["merge", "merge", "rework"] * bool(j.wait and j.wait[0] == "deliver") + ["unstick"] * 3 * bool(j.wait and j.wait[0] == "stuck") + ["freed"] * 5 * j.quota
        if w.busy: c += ["end"] * 5 + ["esc", "again", "code", "compact", "over"]     # 宽限到不到期，不看它忙不忙
        else: c += ["begin"] * 6 + ["clear", "back"] + ["over"] * 2
        if "resume" in F: c += ["pause", "resume"]
        elif j.paused: c += ["resume"] * 3
        if "rough" in F: c += ["strange"] + ["crash"] * (r.random() < .4 and not w.dark) + ["reborn"] * (r.random() < .5) + ["undo"] * (not w.busy)
        if "blind" in F: c += ["blind"]
        if w.torn: c += ["mend"] * 2
        if j.wait and j.wait[0] == "question": c += ["answer"] * 3
        e = r.choice(c); w.trail.append(e)
        note = lambda *a: w.trail.append("".join(map(str, a)))
        if w.lag and r.random() < .6: w.flush()
        here = not w.away
        if e == "look": here and w.guard(j.look, e); w.fog = w.dark
        elif e == "tick": w.flush(); here and w.guard(j.tick, e)
        elif e == "away":
            w.away = here; j.gone(here)
            if not w.away: w.guard(j.look, "回来")
        elif e == "begin":
            w.flush(); first = r.random() < .2          # 换了会话，要等说了第一句，会话消息才来：那时记录里已经有这一轮
            if first: src = w.move(r.random() < .5)
            w.ids[w.sid] += 1; w.turn = n = w.ids[w.sid]
            lack = r.choice(["", "", "", "prompt", "turn", "session", "path"]); alive = r.random() < (.3 if w.away else .8)
            w.lag = w.file(), "start", n, j.letter() if r.random() < .7 else None
            if first or r.random() < .6: w.flush()
            flip = j.now() if first and "flip" in F else None                    # 开始那条钩子先起来，会话那条先送到
            if first: w.post("session", src=src, lack=r.choice(["", "", "path"]))
            if not lack and not alive and "expired" not in F: w.flush()
            w.busy = True; note(w.sid, "#", n, "缺" + lack if lack else "", "" if alive else "已退")
            w.post("start", n, lack=lack, alive=alive, knock=w.lag[3] if w.lag else None, born=flip)
        elif e == "blind": w.dark = not w.dark; w.fog = True; j.blind()
        elif e == "reborn" and here: w.guard(lambda: j.reborn(r.random() < .7), e)
        elif e == "undo": w.flush(); w.paths[w.sid] = w.file() + "'"          # 撤回一轮：接着写另一份记录，旧的内容不带过去；下一句话的钩子才报
        elif e == "mend": w.torn = False; w.guard(j.mend, e) if here else None
        elif e == "answer" and here: how = r.choice(["ok", "ok", "hold"]); w.want = w.want or how == "hold"; w.guard(lambda: j.answer(how), e)
        elif e == "again": lack = r.choice(["", "prompt", "turn"]); note(lack); w.post("start", w.turn, lack=lack, alive=True)
        elif e == "code": j.code()
        elif e == "compact": w.post("session", src="compact", lack=r.choice(["", "path"]))
        elif e in ("end", "esc"):
            w.flush(); n = w.turn; how = r.choice(["good"] * 3 + ["bad", "lost"]) if e == "end" else "lost"; wrote = r.random() < .8
            j.code()
            if j.mailed and r.random() < .7: j.receipt()
            w.busy = False; note(w.sid, "#", n, how, "" if wrote else "记录没写结束")
            if how != "lost": w.post("stop", n, lack="turn" if how == "bad" else "", quota=r.random() < .05)
            if "ask" in F and r.random() < .3: w.torn = r.random() < .3; j.question(w.torn)
            if wrote: j.line(w.file(), "end", n, "done" if e == "end" else "interrupted")
            if how != "good" and not wrote: w.untold.add((w.sid, n))
        elif e in ("clear", "back"):
            src = w.move(e == "back"); lack = r.choice(["", "", "path"]); note(w.sid, lack); w.post("session", src=src, lack=lack)
        elif e == "over" and here: w.flush(); w.guard(j.look, e); w.guard(j.over, e)
        elif e == "check" and here: fail = r.random() < .5; note(fail); w.guard(lambda: j.check(fail), e)
        elif e in ("merge", "rework") and here and j.wait: w.guard(lambda: j.act(e), e)
        elif e == "unstick" and here: how = r.choice(["keep", "fresh"]); w.fresh = w.fresh or w.dark and how == "fresh"; w.guard(lambda: j.unstick(how), e, True)
        elif e == "freed" and here: w.guard(j.freed, e)
        elif e == "pause": w.want = True; j.pause()
        elif e == "resume":
            if j.asked and w.busy: return               # 话里写着：在忙就等它停
            w.press()
        elif e == "strange": w.guard(lambda: j.post("stop", r.randint(1, 9), now=here, sid="x%d" % r.randint(1, 3), born=j.now(), length=0, quota=r.random() < .2), e) if here else None
        elif e == "crash" and here:                     # 客户端没了，裁判核实以后再开一格
            w.flush(); w.busy = False; ids = w.ids
            w.guard(j.exited, e, True); w.gen = j.gen; w.seat = j.gen, j.launch; w.owed = {}; w.untold = set(); w.told = True
            w.sid = j.sid; w.known = None; w.ids = {w.sid: max(0, ids.get(w.sid, 50) - r.choice([0, 0, 1, 2]))}; j.moved(w.sid)     # 新的一代可能从头数，用上一代用过的号
    def move(w, back):
        old = [s for s in w.ids if s != w.sid]
        if back and old: w.sid = w.r.choice(old); return "resume"
        w.most += 1; w.sid = "s%d" % w.most; w.ids[w.sid] = 0; return "clear"
    def press(w):
        j = w.j
        if j.asked:
            for b in [b for b in w.owed if b <= w.looked and b not in w.queued and b not in [k["born"] for _, k in w.transit if "id" not in k]]: del w.owed[b]
        w.want = False; j.resume(j.seen if j.asked else [])
        if not w.away: w.guard(j.look, "继续")

    def settle(w):
        """收场：停下来，等够了，看还拦不拦着。"""
        j = w.j
        if w.dark: w.dark = False; j.blind()
        if w.away: w.away = False; j.gone(False); w.guard(j.look, "回来")
        if w.torn: w.torn = False; w.guard(j.mend, "mend")
        while w.transit: w.arrive(0)
        if j.done: return "合并了"
        if w.busy: return "还在忙"
        w.flush(); w.guard(j.tick, "收场"); w.guard(j.over, "收场"); w.guard(j.tick, "收场")
        if j.done: return "合并了"
        if j.asked and not w.owed: raise Hit("拦着：没有坏开始，却停着问人")
        if j.session != "idle":
            if j.turn in w.untold: return "停下没来或者坏了，记录里也没写结束：一直算忙"
            raise Hit("拦着：真闲着，说成 %s" % j.session)
        if j.wait and j.wait[0] == "deliver" and not j.paused:
            if not w.guard(lambda: j.act("rework"), "rework"):
                if w.owed: return "坏开始来过，还没问过人：问一次"
                raise Hit("拦着：没来由地不收")
            if w.owed: raise Hit("漏问：坏开始来过，没问就收了")
            return "照收"
        return "停着问人" if j.asked else "没到那一步"


def play(model, seed, flags):
    r = random.Random(seed); j = JUDGE(model, r.choice(["page", "page", "fail", "new"])); w = Client(j, r, flags)
    try:
        for _ in range(r.randint(8, 45)):
            if j.done: break
            w.step()
        return w, w.settle(), None
    except Hit as x: return w, None, str(x)


def split(model, seed):
    """先排好一串事，再走两遍：一遍当场办，一遍随便攒成几批。中间不看下一步，盘上的代码、回执从头到尾不变。
    你按的键不带记录的长度：两条消息之间写进记录的几行，和夹在中间的你那一下，分不出谁先谁后，一律当成先写的。所以按完以后、下一条消息以前，这里不写记录。
    换了会话、说了第一句，记录先写、会话消息晚几毫秒才到：偏偏在这中间收了一次，也分不出那一轮是离开以前还是回来以后的（不会误放，信多算一回没送到）。这里不在那中间切。"""
    r = random.Random(seed); log = collections.Counter(); ev = []; clock = 1000; sid, most, ids, busy, acted, glued = "s1", 1, {"s1": 5}, 0, False, set()
    def post(op, n=None, **k): nonlocal clock, acted; acted = False; clock += 1; ev.append(("post", op, n, dict(k, sid=sid, born=clock, length=log[sid], id="p%d" % clock)))
    def line(*l): ev.append(("line", sid) + l); log[sid] += 1
    for _ in range(r.randint(3, 14)):
        e = r.choice(["end"] * 5 + ["esc", "again", "compact"] if busy else ["begin"] * 6 + ["clear", "back", "back", "press", "contract", "freed"])
        if e == "begin":
            ids[sid] += 1; busy = ids[sid]; early = r.random() < .3 and not acted; kn = r.random() < .5
            if early: line("start", busy, kn)
            post("start", busy, lack=r.choice(["", "", "", "prompt", "turn", "session"]), alive=r.random() < .6, knock=kn)
            if not early: line("start", busy, kn)
        elif e == "again": post("start", busy, lack=r.choice(["", "prompt"]), alive=True)
        elif e == "compact": post("session", src="compact")
        elif e in ("end", "esc"):
            how = r.choice(["", "", "", "turn", "lost"]) if e == "end" or acted else "lost"
            if how == "lost" and acted: continue
            if how != "lost": post("stop", busy, lack=how, quota=r.random() < .1)
            if r.random() < .8: line("end", busy, "done" if e == "end" else "interrupted")
            busy = 0
        elif e in ("press", "contract", "freed"): clock += 1; acted = True; ev.append((e, clock))
        else:
            old = [s for s in ids if s != sid]
            if e == "back" and old: sid, src = r.choice(old), "resume"
            else: most += 1; sid, src = "s%d" % most, "clear"; ids[sid] = 0
            if r.random() < .3:                         # 说了第一句，会话消息才来：它看见的记录里已经有这一轮
                ids[sid] += 1; busy = ids[sid]; kn = r.random() < .5; line("start", busy, kn); glued.add(len(ev)); post("session", src=src); glued.add(len(ev)); post("start", busy, alive=r.random() < .6, knock=kn)
            else: post("session", src=src)
    def go(cut, mix):
        j = JUDGE(model, "new"); kn = j.letter()
        batch = []
        def flush():
            mix(batch)                                  # 收件夹里排的次序，不一定是出生的次序
            for f, a in batch: f(*a)
            batch.clear(); j.receive()
        for n, x in enumerate(ev, 1):
            if x[0] == "post": batch.append((j.put, (x[1], x[2], dict(x[3], **({"knock": kn if x[3]["knock"] else None} if "knock" in x[3] else {})))))
            elif x[0] == "line": j.line(x[1], x[2], x[3], (kn if x[4] else None) if x[2] == "start" else x[4])
            else: batch.append((j.human, x))
            if n not in glued and cut(): flush()
        flush(); return j.state()
    a, b = go(lambda: True, lambda x: None), go(lambda: r.random() < .25, r.shuffle)
    return ev, {k: (a[k], b[k]) for k in a if a[k] != b[k]}


# ---- 定好的几串：随机走不容易撞上、或者撞上了也看不出来的。模型和真程序走同一份，每一处写明该是什么。
def _begin(model, how="page"): return JUDGE(model, how)
def _say(j, op, no=None, sid="s1", now=False, **k):
    """投一条：平常的出生时刻、所见长度照当场的。"""
    path = k.get("path") or sid; k = dict(dict(sid=sid, path=path, seat=(j.gen, j.launch), born=j.now(), length=j.length(path)), **k)
    if op == "start": k.setdefault("alive", True)
    j.post(op, no, now=now, **k)
def _all(j): j.receive(); j.look()                    # 攒着的一次收完
def _busy(j): return j.session, j.turn


def _lastkey(model):
    for what, keys, want in (("继续、暂停", "rp", True), ("暂停、继续", "pr", False), ("暂停、继续、暂停", "prp", True)):
        j = _begin(model); j.gone(True)
        for key in keys: j.pause() if key == "p" else j.resume([])
        j.gone(False); j.look(); yield "裁判回来一批办：" + what, j.paused, want
def _flip(model):
    j = _begin(model); j.line("s2", "start", 8, None); early, late = j.now(), j.now(); w = j.length("s2")
    _say(j, "session", sid="s2", src="resume", born=late, length=w, now=True); _say(j, "start", 8, sid="s2", born=early, length=w, now=True)
    yield "开始先起来、后送到：在忙", _busy(j), ("busy", ("s2", 8)); yield "合并不收", j.act("merge"), False
def _oldseat(model):
    j = _begin(model, "new"); old = j.gen, j.launch
    for n in (1, 2):
        k = j.letter(); _say(j, "start", n, knock=k, now=True); j.line("s1", "start", n, k); _say(j, "stop", n, now=True); j.line("s1", "end", n, "done"); j.look()
    yield "摆成了：两次没回执", j.wait and j.wait[0], "stuck"
    j.next("s2"); j.unstick("fresh"); j.moved("s2"); yield "换了启动号", j.launch, 2
    _say(j, "start", 3, seat=old); _say(j, "session", sid="s3", src="clear", seat=old); _all(j); yield "旧客户端的话都不算", (_busy(j), j.sid), (("idle", None), "s2")
def _path(model):
    j = _begin(model); j.gone(True); j.line("s1'", "start", 5, None); _say(j, "start", 5, path="s1'", alive=False); j.line("s1'", "end", 5, "done"); j.line("s1'", "start", 6, None)
    j.gone(False); _all(j); j.tick(); yield "撤回一轮、换了记录文件：新的从头读", _busy(j), ("busy", ("s1", 6)); yield "合并不收", j.act("merge"), False
    j = _begin(model); born = j.now(); [j.line("s1'", "start", n, None) for n in (5, 6)]; _say(j, "start", 5, path="s1'", born=born, alive=False, now=True); _say(j, "stop", 5, path="s1'", now=True)
    yield "新的那份里第 6 轮早写下了，第 5 轮的钩子才到：在忙第 6 轮", _busy(j), ("busy", ("s1", 6))
def _reused(model):
    for over in (False, True):
        j = _begin(model); _say(j, "start", 6, now=True); j.line("s1", "start", 6, None); j.look(); _say(j, "stop", 6, now=True); j.line("s1", "end", 6, "done"); j.look(); j.over(); j.exited()
        if over: j.line("s1", "start", 6, None)
        _say(j, "start", 6, now=True); j.look(); yield "上一代做完过第 6 轮，新的一代又是第 6 轮，记录写了=%s：在忙" % over, _busy(j), ("busy", ("s1", 6))
    j = _begin(model); j.line("s1", "start", 6, None); j.look(); j.exited(); [j.line("s1", k, n, x) for k, n, x in (("start", 5, None), ("end", 5, "interrupted"), ("start", 6, None))]
    _say(j, "start", 6, now=True); j.look(); yield "上一代第 6 轮没写结束，新的一代先第 5 轮、再第 6 轮：在忙", _busy(j), ("busy", ("s1", 6))
def _missed(model):
    j = _begin(model); j.line("s1", "start", 6, None); j.look(); _say(j, "stop", 6, now=True); j.line("s1", "end", 6, "done"); j.look(); j.over()
    _say(j, "session", sid="s2", src="clear", now=True); at7 = j.now(); j.line("s1", "start", 7, None); long = j.length("s1"); j.line("s1", "end", 7, "interrupted"); at8 = j.now(); j.line("s1", "start", 8, None)
    _say(j, "session", src="compact", now=True); _say(j, "start", 7, born=at7, length=long, alive=False, now=True); _say(j, "start", 8, born=at8, now=True); j.look()
    yield "切回来的钩子全晚到，靠压缩才知道：早做完的第 7 轮先到，第 8 轮照样在忙", _busy(j), ("busy", ("s1", 8))
def _stale(model):
    j = _begin(model); j.look(); j.exited(); [j.line("s1'", k, n, x) for k, n, x in (("start", 6, None), ("end", 6, "done"), ("start", 7, None))]
    _say(j, "start", 6, path="s1'", now=True); j.look(); yield "这一代头一句才知道换了记录：里面上一代没写结束的是历史，在忙第 6 轮", _busy(j), ("busy", ("s1", 6))
def _reopen(model):
    j = _begin(model); j.line("s1'", "start", 6, None); _say(j, "session", src="resume", path="s1'", now=True); yield "接回原来的会话、换了一份记录：里面没写结束的是历史", _busy(j), ("idle", None)
    _say(j, "start", 7, path="s1'", now=True); _say(j, "session", src="resume", path="s1", born=1, now=True); yield "早先的那条晚到：不换回旧记录", _busy(j), ("busy", ("s1", 7))
def _wrongfile(model):
    j = _begin(model); [j.line("s1", k, 51, x) for k, x in (("start", None), ("end", "done"))]; j.look(); j.exited(); j.line("s1'", "start", 53, None); j.line("s1'", "start", 51, None)
    _say(j, "start", 51, path="s1'", now=True); yield "换了一代、又换了记录：编号和旧记录里的一样，也是新的一轮", _busy(j), ("busy", ("s1", 51))
    j = _begin(model); born = j.now(); j.line("s1", "start", 6, None); _say(j, "start", 6, born=born, now=True); j.look(); j.over(); j.line("s1", "end", 6, "done"); j.look(); j.line("s1", "start", 7, None); _say(j, "stop", 7, now=True)
    j.line("s1'", "start", 8, None); j.line("s1'", "end", 8, "done"); j.exited(); long = j.length("s1'"); j.line("s1'", "start", 7, None); _say(j, "start", 7, path="s1'", length=long, now=True); j.look(); yield "旧记录末尾是没写结束的同一个号，也不是这一轮", _busy(j), ("busy", ("s1", 7))
def _lineat(model):
    j = _begin(model); born, seen = j.now(), j.length("s1"); j.line("s1", "start", 8, None); j.look(); yield "摆成了：第 8 轮只有记录", _busy(j), ("busy", ("s1", 8))
    _say(j, "start", 7, born=born, length=seen, now=True); _say(j, "stop", 7, now=True); yield "第 7 轮的开始迟到：第 8 轮还在忙", _busy(j), ("busy", ("s1", 8))
def _released(model):
    j = _begin(model); m = dict(born=j.now(), length=j.length("s1"), alive=False, id="same"); _say(j, "start", 5, now=True, **m); j.tick()
    _say(j, "start", 5, now=True, **m); yield "等过一秒放掉了，原件又收到：不重新等", j.act("merge"), True
def _exitlast(model):
    j = _begin(model); j.gone(True); _say(j, "start", 5); _say(j, "stop", 5, quota=True); j.gone(False); j.exited(); yield "客户端退了：它留下的话先收完，额度记上", j.quota, True
def _keepreq(model):
    for wrote in (False, True):
        j = _begin(model); _say(j, "start", 5, alive=False, now=True); j.act("merge"); yield "先留着，记录=%s" % wrote, (j.done, j.paused), (False, False)
        if wrote: j.line("s1", "start", 5, None)
        j.tick(); yield "等过了，按一次就够，记录=%s" % wrote, (j.done, j.session), (not wrote, "busy" if wrote else "idle")
def _compact(model):
    j = _begin(model); early, late = j.now(), j.now(); _say(j, "session", sid="s2", src="compact", born=late, now=True); _say(j, "start", 2, sid="s2", born=early, now=True)
    yield "压缩先到、同一轮的开始后到：在忙", _busy(j), ("busy", ("s2", 2))
def _older(model):
    j = _begin(model); early = j.now(); _say(j, "start", 8, now=True); _say(j, "start", 7, born=early, now=True); _say(j, "stop", 7, now=True); yield "早生的后到，第 8 轮还是第 8 轮", _busy(j), ("busy", ("s1", 8))
def _order(model):
    j = _begin(model); _say(j, "stop", 9, quota=True); j.human("freed", j.now()); _all(j); yield "先说额度用完，你后按恢复：恢复了", j.quota, False
    j = _begin(model); j.human("freed", j.now()); _say(j, "stop", 9, quota=True); _all(j); yield "你先按恢复，后说额度用完：停着", j.quota, True
def _unborn(model):
    j = _begin(model); j.line("s1", "start", 5, None); n = j.length("s1"); j.look(); _say(j, "session", sid="s3", src="clear", now=True); yield "随切走结了", (j.sid, j.session), ("s3", "idle")
    _say(j, "start", 5, length=n, now=True); yield "它自己的开始更晚：在忙", _busy(j), ("busy", ("s1", 5))
def _view(model):
    for kept in (True, False):
        j = _begin(model, "new"); k = j.letter(); j.gone(True); j.line("s1", "start", 1, k); j.code(); j.gone(False); j.reborn(kept)
        j.receipt(); j.code(); _say(j, "stop", 1, now=True); yield "重起以后第一眼就看见新一轮，上一眼的样子%s：信没作废，照查" % ("还在" if kept else "取不到"), (j.checking, j.wait), (True, None)
CASES = {"最后按的作数": _lastkey, "两条钩子倒了半拍": _flip, "旧启动号的话": _oldseat, "换了记录文件": _path, "接回来换了记录": _reopen, "旧记录里有同名的": _wrongfile, "两代同一个号": _reused, "切回来的都晚到": _missed, "头一句才知道换了记录": _stale, "只有记录的一轮": _lineat, "放掉也算办过": _released, "退出以前先收完": _exitlast,
         "合并先留着": _keepreq, "压缩": _compact, "早生的后到": _older, "额度也排队": _order, "只从记录看见的随切走结": _unborn, "重起以后的第一眼": _view}


def main():
    global JUDGE
    if ARGS[3:] == ["pipe"]: JUDGE, model, say = Pipe, None, sys.stderr
    else: import model; JUDGE, say = Judge, sys.stdout
    out = lambda x: print(x, file=say)
    a, n = int(ARGS[0]), int(ARGS[1]); flags = set((ARGS[2] if len(ARGS) > 2 else "").split(",")); bad, ends = collections.defaultdict(list), collections.Counter()
    if "cases" in flags:
        for what, scene in CASES.items():
            for begin, got, want in scene(model):
                if got != want: bad[what + "：" + begin].append((0, 0, "是 %r，该是 %r" % (got, want)))
                else: ends["对"] += 1
        n = 0
    for seed in range(a, a + n):
        if "split" in flags:
            ev, d = split(model, seed)
            if d: bad["攒着办不一样：" + "、".join(d)].append((len(ev), seed, ev, d))
        else:
            w, end, hit = play(model, seed, flags)
            if hit: bad[hit].append((len(w.trail), seed, " ".join(w.trail)))
            else: ends[end] += 1
    out("种子 %d–%d，设置 %s：不该有的 %d 串" % (a, a + n - 1, ",".join(sorted(flags)) or "平常", sum(map(len, bad.values()))))
    for k, v in ends.most_common(): out("  %6d  %s" % (v, k))
    for k, v in sorted(bad.items(), key=lambda x: -len(x[1])): out("  %6d  %s；最短的一串：%s" % (len(v), k, min(v, key=lambda x: x[0])))
    sys.exit(bool(bad))


if __name__ == "__main__":
    ARGS, sys.argv = sys.argv[1:], ["model.py", "0", "0"]
    main()
