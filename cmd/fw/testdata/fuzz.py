#!/usr/bin/env python3
"""一个随机的客户端，它真的在不在干活由这里另记一本账；裁判只看得到钩子、对话记录和人按的键。不看裁判心里怎么想，只查三件事：

  误放    客户端真在干活（它那条开始裁判已经收下），裁判却换了启动号、摆出新的交付页，或者收下了合并、点头、返工
  拦着    客户端真闲着，等够了，还拦着：每一串都要归得进写明的那几类，归不进的就是毛病
  攒着办  同一串事，裁判攒成几批办和一条一条当场办，走到同一处

  python3 fuzz.py <从第几个种子> <几串> [设置]      设置用逗号连：resume 你随时按暂停、继续；expired 等满走了的开始，记录可以晚一眼才写；
                                                  rough 乱序、重复投递、别的会话来的停下、客户端崩了；split 只查攒着办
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
    def post(s, op, no=None, now=True, **k):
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
    def pause(s): s.o.j.pause(); s.o.user = True
    def resume(s, seen): s.o.clock += 1; s.o.add(lambda: s.o.resume(seen), {}, s.o.clock)
    def unstick(s, how): s.o.j.unstick(s.o.j.wait[1], how, s.posted); s.o.settle()
    def exited(s): s.o.records(); s.o.close(); s.o.exited(); s.o.settle()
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
    def human(s, what, at): s.o.add((lambda: s.o.resume([])) if what == "press" else lambda: s.o.j.contract_changed([]), {}, at)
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
    def state(s): return s.v["state"]
    wait = property(lambda s: tuple(s.v["wait"]) if s.v["wait"] else None); turn = property(lambda s: tuple(s.v["turn"]) if s.v["turn"] else None)
for _n in ("look", "tick", "over", "code", "receipt", "pause", "exited", "freed", "receive"): setattr(Pipe, _n, lambda s, _n=_n: s.ask(_n))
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
    def flush(w):
        if w.lag: w.j.line(*w.lag); w.lag = None
    def renew(w):
        """裁判换了一代客户端（照规矩换的）：新的会话，闲着。"""
        if w.j.gen == w.gen: return
        w.gen = w.j.gen; w.most += 1; w.sid = "s%d" % w.most; w.ids = {w.sid: 0}; w.busy = False; w.lag = None; w.owed = {}; w.untold = set(); w.told = True; w.transit = []
        w.j.moved(w.sid)
    def guard(w, f, what, mine=False):
        """mine：人自己点的头要收掉它，不算误放。"""
        j = w.j; L, wait, acts = j.launch, j.wait, j.acts; j.next("s%d" % (w.most + 1))
        did = f(); w.looked = j.now(); w.queued = set()
        page = j.wait and j.wait[0] == "deliver" and j.wait != wait
        if w.busy and w.told and not mine and (j.launch != L or page or j.acts > acts):
            raise Hit("误放：" + ("换启动号" if j.launch != L else "新交付页" if page else "收下了合并、返工"))
        w.renew(); return did
    def post(w, op, n=None, **k):
        k = dict(k, sid=w.sid, born=w.j.now(), length=w.j.length(w.sid)); r = w.r
        if op == "start": w.told = False
        if op == "stop" and "rough" in w.flags and r.random() < .1: w.send("stop", r.randint(1, 9), dict(k, sid="x%d" % r.randint(1, 3), quota=r.random() < .3))     # 子客户端也停了
        if op == "start" and k.get("lack"): w.owed[k["born"]] = 1
        if "rough" in w.flags and r.random() < .15: w.transit.append(((op, n), k)); return
        w.send(op, n, k)
        while w.transit and r.random() < .7: w.arrive(r.randrange(len(w.transit)))
    def arrive(w, i):
        """晚到的。客户端已经往下走了，那条钩子就不会还在等。"""
        (op, n), k = w.transit.pop(i)
        if op == "start" and (not w.busy or (n, k["sid"]) != (w.turn, w.sid)): k["alive"] = False
        w.send(op, n, k)
    def send(w, op, n, k):
        if op == "start" and n == w.turn and k["sid"] == w.sid: w.told = True
        if w.away: w.j.post(op, n, now=False, **k); w.queued.add(k["born"])
        else: w.guard(lambda: w.j.post(op, n, **k), "收钩子")
        if "rough" in w.flags and "id" not in k and op != "session" and w.r.random() < .15: w.transit.append(((op, n), dict(k, id="m%d" % w.j.posted, alive=False)))     # 原件没删成，过一阵又看见它

    def step(w):
        j, r, F = w.j, w.r, w.flags
        c = ["look"] * 2 + ["tick", "away"] + ["check"] * 5 * j.checking + ["merge", "merge", "rework"] * bool(j.wait and j.wait[0] == "deliver") + ["unstick"] * 3 * bool(j.wait and j.wait[0] == "stuck") + ["freed"] * 5 * j.quota
        if w.busy: c += ["end"] * 5 + ["esc", "again", "code", "compact"]
        else: c += ["begin"] * 6 + ["clear", "back"] + ["over"] * 2
        if "resume" in F: c += ["pause", "resume"]
        elif j.paused: c += ["resume"] * 3
        if "rough" in F: c += ["strange"] + ["crash"] * (r.random() < .4)
        e = r.choice(c); w.trail.append(e)
        note = lambda *a: w.trail.append("".join(map(str, a)))
        if w.lag and r.random() < .6: w.flush()
        here = not w.away
        if e == "look": here and w.guard(j.look, e)
        elif e == "tick": w.flush(); here and w.guard(j.tick, e)
        elif e == "away":
            w.away = here; j.gone(here)
            if not w.away: w.guard(j.look, "回来")
        elif e == "begin":
            w.flush(); first = r.random() < .2          # 换了会话，要等说了第一句，会话消息才来：那时记录里已经有这一轮
            if first: src = w.move(r.random() < .5)
            w.ids[w.sid] += 1; w.turn = n = w.ids[w.sid]
            lack = r.choice(["", "", "", "prompt", "turn", "session", "path"]); alive = r.random() < (.3 if w.away else .8)
            w.lag = w.sid, "start", n, j.letter() if r.random() < .7 else None
            if first or r.random() < .6: w.flush()
            if first: w.post("session", src=src, lack=r.choice(["", "", "path"]))
            if not lack and not alive and "expired" not in F: w.flush()
            w.busy = True; note(w.sid, "#", n, "缺" + lack if lack else "", "" if alive else "已退")
            w.post("start", n, lack=lack, alive=alive, knock=w.lag[3] if w.lag else None)
        elif e == "again": lack = r.choice(["", "prompt", "turn"]); note(lack); w.post("start", w.turn, lack=lack, alive=True)
        elif e == "code": j.code()
        elif e == "compact": w.post("session", src="compact", lack=r.choice(["", "path"]))
        elif e in ("end", "esc"):
            w.flush(); n = w.turn; how = r.choice(["good"] * 3 + ["bad", "lost"]) if e == "end" else "lost"; wrote = r.random() < .8
            j.code()
            if j.mailed and r.random() < .7: j.receipt()
            w.busy = False; note(w.sid, "#", n, how, "" if wrote else "记录没写结束")
            if how != "lost": w.post("stop", n, lack="turn" if how == "bad" else "", quota=r.random() < .05)
            if wrote: j.line(w.sid, "end", n, "done" if e == "end" else "interrupted")
            if how != "good" and not wrote: w.untold.add((w.sid, n))
        elif e in ("clear", "back"):
            src = w.move(e == "back"); lack = r.choice(["", "", "path"]); note(w.sid, lack); w.post("session", src=src, lack=lack)
        elif e == "over" and here: w.flush(); w.guard(j.look, e); w.guard(j.over, e)
        elif e == "check" and here: fail = r.random() < .5; note(fail); w.guard(lambda: j.check(fail), e)
        elif e in ("merge", "rework") and here and j.wait: w.guard(lambda: j.act(e), e)
        elif e == "unstick" and here: w.guard(lambda: j.unstick(r.choice(["keep", "fresh"])), e, True)
        elif e == "freed" and here: w.guard(j.freed, e)
        elif e == "pause": j.pause()
        elif e == "resume":
            if j.asked and w.busy: return               # 话里写着：在忙就等它停
            w.press()
        elif e == "strange": w.guard(lambda: j.post("stop", r.randint(1, 9), now=here, sid="x%d" % r.randint(1, 3), born=j.now(), length=0, quota=r.random() < .2), e) if here else None
        elif e == "crash" and here:                     # 客户端没了，裁判核实以后再开一格
            w.flush(); w.busy = False
            w.guard(j.exited, e, True); w.gen = j.gen; w.owed = {}; w.untold = set(); w.transit = []; w.told = True
            w.sid = j.sid; w.ids = {w.sid: w.ids.get(w.sid, 50)}; j.moved(w.sid)
    def move(w, back):
        old = [s for s in w.ids if s != w.sid]
        if back and old: w.sid = w.r.choice(old); return "resume"
        w.most += 1; w.sid = "s%d" % w.most; w.ids[w.sid] = 0; return "clear"
    def press(w):
        j = w.j
        if j.asked:
            for b in [b for b in w.owed if b <= w.looked and b not in w.queued and b not in [k["born"] for _, k in w.transit if "id" not in k]]: del w.owed[b]
        j.resume(j.seen if j.asked else [])
        if not w.away: w.guard(j.look, "继续")

    def settle(w):
        """收场：停下来，等够了，看还拦不拦着。"""
        j = w.j
        if w.away: w.away = False; j.gone(False); w.guard(j.look, "回来")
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
        e = r.choice(["end"] * 5 + ["esc", "again", "compact"] if busy else ["begin"] * 6 + ["clear", "back", "back", "press", "contract"])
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
        elif e in ("press", "contract"): clock += 1; acted = True; ev.append((e, clock))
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


def main():
    global JUDGE
    if ARGS[3:] == ["pipe"]: JUDGE, model, say = Pipe, None, sys.stderr
    else: import model; JUDGE, say = Judge, sys.stdout
    out = lambda x: print(x, file=say)
    a, n = int(ARGS[0]), int(ARGS[1]); flags = set((ARGS[2] if len(ARGS) > 2 else "").split(",")); bad, ends = collections.defaultdict(list), collections.Counter()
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
