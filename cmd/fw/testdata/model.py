#!/usr/bin/env python3
"""照第十版的规矩写的外层小模型：不碰盘，不看 Go 程序怎么写。拿 outer.py 排的操作喂它，逐步比规格看到的现状；
对拍排不出、不比的场面在 hand.py。

  python3 model.py <从第几个种子> <几串>        环境变量 BREAK 选一处改坏，看比不比得出来
"""
import copy
import json
import os
import pickle
import sys

sys.dont_write_bytecode = True
argv, sys.argv = sys.argv, ["outer.py", "0", "0"]
sys.path.insert(0, os.environ.get("OUTER", os.path.dirname(os.path.abspath(__file__))))
import outer  # noqa: E402

m = outer.m
class Breaks:
    """改坏哪几处，逗号连。比相等就是问“这一处在不在里面”。"""
    def __init__(s, names): s.names = frozenset(names.split(","))
    def __eq__(s, x): return x in s.names
    def __ne__(s, x): return x not in s.names
BREAK = Breaks(os.environ.get("BREAK", ""))
BOOT = 10 ** 9      # 一个时刻是（第几次开机，那次开机以后走了多久），写成一个数：先比开机，再比多久。以前那些开机谁先谁后，照流水


class Spec(outer.Quiet):
    """规格从外层看到的东西。"""
    def __init__(s, x):
        s.no_upgrade = False
        s.x = x; s.code = s.table = 0; s.session = "idle"; s.question = s.dispute = None; s.receipts = set(); s.truth = outer.Quiet()
    def lost(s, L): v, s.x.missed = s.x.missed, False; return v
    def new_session(s): s.no_upgrade = False; s.question = s.dispute = None
    def knock(s, L): s.x.write(L)


QUIET = round(float(os.environ.get("QUIET", "5")) * 1000)      # 安静满几毫秒才放行。真客户端上量到最长的空当是 2.7 秒


class Last:
    """最后一道关。收不回来的事办之前，要有正面的证据：最后开的那一轮结束了，之后没有更晚的开始，又安静满了 QUIET。
    自己记账：只吃这一代客户端的钩子和它写进记录的行，不看外层怎么推忙闲。分不清的一律当成还没结束。换一代客户端就是新的一本。"""
    def __init__(g, awake=0):
        g.stir = awake                                              # 客户端那边最后一次动静（钩子到、行落盘），醒着的钟
        g.open = {}                                                 # 开了、还没有结束凭据的：轮 → when 最晚几时开的（钩子的出生；只见过行的，是读到它的那一刻）；heard 有没有钩子报过；at 那一行在哪儿；again 又来过一句
        g.over = {}                                                 # 结束了的、人看过了的轮：几时以前出生的开始都算过去了
        g.done = {}                                                 # 真有结束凭据的轮 → 开始那一行在哪儿：那一行再晚写，也不算又开了
        g.end = g.moved = 0; g.sid = None                           # 最晚一条停下几时出生；最近一次换会话几时、换到哪个
        g.got = set()                                               # 收过的原件：没删成又看见，不算动静
    nil = dict(at=None)
    def hook(g, op, k, id, born, path, length, src, lack, awake, known, knock=None):
        if id in g.got: return
        g.got.add(id)
        if BREAK != "g-hookstir": g.stir = awake
        if lack: return                                             # 坏的：只算动静。坏开始另有问人那一套
        seen = lambda x: x["at"] and x["at"][0] == path and x["at"][1] < length       # 这条钩子出生的时候，那一行已经写着
        for q, x in g.open.items():
            if seen(x) and not x["heard"] and q != k: x["when"] = min(x["when"], born - 1)
        if op == "start":
            if born <= max(g.end if BREAK != "g-late" else 0, g.over.get(k, 0), g.moved if k[1] != g.sid else 0) or BREAK == "g-hook": return
            if k in g.done and any(at and at[0] == path and length <= at[1] for at in g.done.values()) and BREAK != "g-own": return      # 它起来以后才写下的一轮都结束了：就是那一轮的开始，或者就是答这一句的，迟到了
            # 报的是停了的那一轮：是又来的一句，等客户端自己另开一轮。那一轮的行写在这之后，它结束了，这一句也就过去了
            x = g.open.setdefault(k, dict(when=born, heard=False, at=(path, length) if k in g.done and path and BREAK != "g-phrase" else None, again=False))
            # 同一封信的同一次敲门写进记录，又由第一个开始钩子报到，只算一句。
            pair = knock and knock == x.get("knock") and not x["heard"] and BREAK != "g-knock"
            x["again"] = x["again"] or x["heard"] and x["when"] != born or (bool(seen(x)) and not pair); x["when"] = max(born, x["when"]) if x["heard"] else born; x["heard"] = True
        elif op == "stop":
            g.over[k] = max(born, g.over.get(k, 0)); g.done[k] = g.open.get(k, g.nil)["at"] or g.done.get(k)
            if known or BREAK == "g-stray": g.end = max(g.end, born)      # 没听说过的会话来的停下，说不准是谁的：只算它自己那一轮停了
            g.open = {q: x for q, x in g.open.items() if not (x["when"] < born and (q == k or known or BREAK == "g-stray") or q == k and (not x["heard"] or BREAK == "g-again"))}      # 客户端一次只干一轮：它停的时候，比它早开的都过去了
        elif src != "compact":                                      # 换了会话，别的会话里开着的都过去了。报的是同一个会话的不算凭据
            if born > g.moved: g.moved, g.sid = born, k[1]
            g.open = {q: x for q, x in g.open.items() if q[1] == k[1] and BREAK != "g-same" or x["when"] > born and BREAK != "g-switch"}
        elif not known: g.open[k] = dict(when=born, heard=True, at=(path, length - 1), again=False)      # 自动压缩只在一轮中间响：没听说过的会话正干着
    def line(g, kind, k, how, at, now, awake):
        if BREAK != "g-linestir": g.stir = awake
        if kind == "start" and k in g.done: g.done[k] = at
        elif kind == "start" and BREAK != "g-line":
            x = g.open.setdefault(k, dict(when=now, heard=False, at=None, again=False))
            if not x["at"]: x["knock"] = how
            x["at"] = at
        elif kind == "end" and (k not in g.done or BREAK == "g-tail"):      # 早有凭据的，结尾行只是拖后了：停了以后又来的那一句不跟着它勾销
            x = g.open.get(k)
            if x and x["again"] and (how != "interrupted" or BREAK == "g-esc") and BREAK != "g-endline": return      # 又来过一句，只见到结尾行：那一句在它结束以前还是以后说的，分不清
            if x and x["heard"]: g.over[k] = max(x["when"], g.over.get(k, 0))
            g.open = {q: x for q, x in g.open.items() if q != k and not (x["at"] and x["at"][0] == at[0] and x["at"][1] < at[1])}
            g.done[k] = x and x["at"]
    def asks(g): return ["%s#%s@%s" % (k[1], k[2], x["when"]) for k, x in g.open.items()]
    def looked(g, seen):
        """人看过、按了继续：这几条不再问。以后又有新的开始，是另一回事。"""
        for (k, x), name in zip(list(g.open.items()), g.asks()):
            if name in seen: del g.open[k]; g.over[k] = max(x["when"] if x["heard"] and BREAK != "g-twice" else 0, g.over.get(k, 0))
    def lacks(g, awake):
        """还缺哪一样。"""
        if awake - g.stir < QUIET and BREAK != "g-quiet": return "安静"
        return "结束" if g.open and BREAK != "g-open" else ""


class Outer:
    def __init__(o, sid):
        o.w = Spec(o); o.j = m.Judge(o.w); o.missed = False
        # 盘上的
        o.code = o.table = 0; o.receipts = set(); o.file = {}; o.made = 0; o.log = {}
        # 外层记着的
        o.gen, o.sid, o.base, o.last = 1, sid, 0, 0 # 座位代、会话、上次切换那条钩子的出生时间、最近一条证实人还在这个会话的完整消息的出生时间
        o.prior = None                              # 切换以前的 last：切换以后还没开过轮时，拿它当“过去的事”的界线
        o.paths, o.pathat = {sid: sid}, 0           # 每个会话现在读哪一份记录（见过的会话都在里面）；这一份是几时出生的消息报的
        o.turn = None                               # 没结的一轮：key no src(H 钩子报的 T 只有记录) knock end
        o.esc = False                               # 轮已结，宽限还在
        o.closed, o.cur, o.used = set(), {sid: 0}, set()     # cur：每份记录读到第几行
        o.view = (0, 0, frozenset()); o.proof = {}; o.isolated = False
        o.bad_ = 0; o.held = None; o.user = False; o.notes = []         # held：读不懂的是哪几份，因为它停着；user：你自己按的暂停
        o.blind = False; o.inbox = []; o.unheard = {}                  # 这一眼查不出文件身份；还没收的钩子、排在一条线上的人的话；已经没人等、记录里也还没有的那几轮：是哪几份原件报的、各是几时出生的
        o.just = False                                                 # 上次看过以后，刚结过一轮
        o.first = True                                                 # 上次换会话、换座位以后，还没开过轮
        o.mind = []                                                    # 挂着的提醒：(哪种钩子, 收件的文件名)
        o.halts = {}                                                   # 停下先到、还没见过开始的轮：那条停下是几时出生的
        o.doubt, o.asked, o.seen = [], False, []                       # 坏了的开始，记收件的文件名；停着是因为闸；人眼前写着的是哪几条
        o.keyat, o.told = 0, []                                        # 你最近一次按的暂停或者继续是几时；上一次继续消掉了哪几条
        o.odd, o.stuck, o.oddat = set(), False, 0                      # 哪几份记录读过的那一段变了；正读着的就是这样一份，停着，等你按继续；几时停的
        o.quotaat = o.pageat = 0                                       # 额度用完、恢复，最近一次是几时说的；合并、返工，最近一次是几时按的，收没收下都算
        o.awake, o.since = 0, {}                                       # 醒着走了几毫秒；没着落的那几轮，各是几时开始等的
        o.exiting = False                                              # 客户端没了，可是这一眼查不出文件身份：还没收尾
        o.far = None                                                   # 往回找一轮，最多翻多少行（None 不限）。不是记着的东西，是个常数
        o.last_ = Last(); o.slept, o.queue, o.waited = 0, None, None                                  # 最后一道关；合着盖子过了几毫秒
        o.handled = set()                                              # 办过的坏钩子、陌生停下、等过一秒放掉的开始：原件没删成，再收到也不重办
        o.text, o.mail, o.words, o.shown = {}, {}, [], ""              # 原话；每封信写了哪几句；裁定时带的话；摆出来的那一句
        # 场面
        o.proofs, o.slow, o.boot, o.clock = {}, {}, 0, 1; o.phys = o.next = sid; o.late = None; o.away = False          # away：裁判不在，什么都先放着
        o.client, o.files = (1, o.j.launch), {}                       # 真客户端是哪一代、哪个启动号；它每个会话现在写哪一份记录

    def now(o): o.clock += 1; return (o.boot if BREAK != "boots" else 0) * BOOT + o.clock

    # ---- 盘
    def disk(o): return o.code, o.table, frozenset(o.receipts)
    def put(o, name, d, bad=False): o.made += 1; o.file[name] = (o.made, d, bad)
    def pending(o, name): f = o.file.get(name); return f if f and f[0] not in o.used else None
    def show(o, v): o.view = v; o.w.code, o.w.table, o.w.receipts = v[0], v[1], set(v[2])

    # ---- 会话
    def session(o):
        if o.turn: return "grace" if o.turn["end"] else "busy"
        return "grace" if o.esc else "idle"
    def verify(o):
        t = o.turn
        for k in t["knocks"]: o.j.turn_started(t["key"], *k)
        t["knocks"] = []
    def spent(o, on, at):
        """额度用完、恢复：钩子报的、你按的，都记下是几时。后到的那一下要是更早说的，改不了更晚说的。"""
        if at < o.quotaat and BREAK != "quotakey": o.notes.append("older"); return
        o.quotaat = at
        if on: o.j.quota_out()
        else: o.j.quota = False
    def quota(o, on): at = o.now(); o.add(lambda: o.spent(on, at), {}, at); o.receive()
    def wait(o, k, ids):
        """没着落：说不准是不是正开着，等一眼再说。每一条各等各的一秒，从收下它那一刻起。"""
        if k not in o.unheard or not set(ids) <= set(o.unheard[k]): o.since[k] = o.awake
        o.unheard.setdefault(k, {}).update(ids)
    def close(o, quota=0, away=False):
        """K：结轮。这时才看它留下的代码、回执。away：因为换了会话。只从记录里看见的、还没写结束的一轮，不知道它几时开的，
        说不准是不是换会话以后才开的：结是结，不记进“已结”，它自己的开始后来到了照样开。"""
        if not o.turn: return
        o.verify(); o.show(o.disk()); o.just = True
        pending = any(o.pending(x) for x in ("question", "dispute"))
        o.j.turn_stopped(o.turn["key"], quota or pending)
        if quota: o.spent(True, quota)
        if not (away and o.turn["src"] == "T" and not o.turn["end"]) or BREAK == "unborn": o.closed.add(o.turn["key"])
        o.turn = None; o.mind = [x for x in o.mind if x[0] == "start"]
    def early(o):
        if o.view: o.w.session = "grace"; o.j.step()                # 按宽限走一次规格：收回执，作废旧信
    def open(o, no, src, knock, born=None, id=None):
        """A、T：先结上一轮，看到它留下的，再开新的一轮，冻结这一份。"""
        had = bool(o.turn); o.close(); o.first = False                               # 结过一轮就重看过盘；换会话时结的也算
        if src == "H" and not had: o.show(o.disk())                 # T 不当场看：冻结上一眼的
        told = o.unheard.pop((o.gen, o.sid, no), None)              # 钩子先到、那一行后写的：几时开的，钩子早报过了
        if told and BREAK != "noborn": born = max([born or 0, *told.values()])
        if (o.gen, o.sid, no) in o.halts and BREAK != "stopborn": born = max(born or 0, o.halts[o.gen, o.sid, no])      # 停下先到的：这一轮早于那条停下
        o.turn = dict(key=(o.gen, o.sid, no), no=no, src=src, knocks=[knock] if knock else [], end=None, born=born, at=None, heard={id, *(told or ())} - {None}, more={})
        if src == "T" and o.just and BREAK != "half": o.verify()    # 刚看的这一眼，可能已经是新一轮干了一半的：先认信，再看
        if BREAK != "noearly": o.early()
        if src == "H": o.verify()
        if o.turn["key"] in o.halts and BREAK != "halts": o.finish("done")
    def said(o, id, born, length, path):
        """这一轮的开始钩子又来一条。它起来的时候这一轮已经开了（钩子报过，或者那一行已经写着）：是你在它干活时又打的一句。
        可能并进这一轮，也可能等这一轮停下、马上另开一轮，那一轮没有自己的开始钩子。"""
        t = o.turn
        if id in t["heard"]: return
        if t["heard"] or t["at"] and t["at"][0] == path and t["at"][1] < length: t["more"][id] = born
        t["heard"].add(id)
    def finish(o, x): o.turn["end"] = x; o.verify(); o.esc = o.esc or x == "interrupted"
    def records(o, to=None):
        """读当前会话的记录。to：只读到这个长度，不给就读到头。"""
        if o.isolated and BREAK != "oldseat": return                # 启动号已经变了：旧客户端再写什么都不算
        if o.changed():
            if not o.stuck: o.stuck, o.oddat = True, o.now()
            o.j.pause(); return         # 读过的那一段变了：停下来，你按继续以前一行都不读
        p = o.here(); lines = o.log.get(p, []); end = len(lines) if to is None else min(to, len(lines))
        while o.cur[p] < end:
            o.cur[p] += 1; at, l = (p, o.cur[p] - 1), lines[o.cur[p] - 1]
            o.last_.line(l[0], (o.gen, o.sid, l[1]), l[2], at, o.clock + (o.boot if BREAK != "boots" else 0) * BOOT, o.ticks()); o.line1(*l, at)
    def ticks(o): return o.awake + (o.slept if BREAK == "g-sleep" else 0)
    def here(o): return o.paths[o.sid]
    def changed(o): return o.here() in o.odd or o.cur[o.here()] > len(o.log.get(o.here(), []))      # 比读到的（或者消息说见过的）还短，也是变了
    def upto(o):
        """收件里还有没办的：当前会话的记录，读到下一条提到它的消息所见的长度。中间离开过再回来的，也不越过回来以后点名的那一轮。
        再没有提到它的，读到头；提到了可是没带长度，先不读。"""
        if BREAK == "ahead": return None
        end, lines, away = None, o.log.get(o.here(), []), False
        for act, k, _ in o.inbox:
            if callable(act) or not o.ours(k["seat"]): continue
            # 缺会话号的，按它报的记录认；没报记录的，按会话号认。同一个会话换了一份记录：它说的长度是另一份的，不拿来截
            if (k["path"] != o.here() if k["path"] else k["sid"] != o.sid):
                away = away or k["sid"] != o.sid and act[0] != "stop" and not k.get("lack"); continue
            if end is None: end = k.get("length") or 0
            if away and act[0] == "start" and k.get("lack") not in ("turn", "session") and BREAK != "named":
                for n in range(o.cur[o.here()], min(end, len(lines))):
                    if lines[n][1] == act[1]: end = n; break
        return end
    def line1(o, kind, no, x, at=None):
        k, t = (o.gen, o.sid, no), o.turn
        if k in o.closed: return
        if kind == "start":
            if t and t["key"] != k and t["born"] is not None and BREAK != "lateline":      # 上一轮的开始拖到这时才写。它几时开的，钩子报过，或者早于它那条停下：比正干着的早，就是过去的事
                was = max(o.unheard.get(k, {}).values(), default=None); was = o.halts.get(k) if was is None else was
                if was is not None and was < t["born"]: o.closed.add(k); o.unheard.pop(k, None); return
            if not t or t["key"] != k: o.open(no, "T", x); o.turn["at"] = at
            elif x and BREAK != "again": t["knocks"].append(x)      # 同一轮里又敲了一次，钩子没来：结轮时认
        elif t and t["key"] == k and not t["end"]: o.finish(x)
    def switch(o, sid, path, length, born, src, id):
        """C：结旧的一轮，换会话。分界以前写着的都是历史：不收进“已结”，只把游标放到分界。"""
        o.leave_behind(); o.prior = o.last if BREAK != "invert" else None; o.sid, o.base, o.last = sid, born, born
        path = path or o.paths.get(sid, sid); seen = o.cur.get(path, 0); o.paths[sid], o.pathat = path, born; o.cur[path] = max(length, o.cur.get(path, 0)) if BREAK != "goback" else o.cur.get(path, length); o.first = True
        if src in ("startup", "clear") or o.changed() or BREAK == "rescan": return
        if src == "compact": return o.squeezed(id, born)
        low = max(length, seen - int(o.far or seen)); again = o.log[path][low:seen] if low < seen else []
        if low > length and all(l[0] == "more" for l in again) and BREAK != "cutshort": o.bad("start", id)      # 翻够了还没碰到是哪一轮：看不清，照坏开始问人
        for i in range(low, seen): o.line1(*o.log[path][i], (path, i))      # 消息晚到，它后面的那几行先读过了：再看一遍，没结过的轮照开
    def squeezed(o, id, born):
        """压缩过。自动压缩只在干到一半响：记录末尾那一轮没写结束，就是正干着，它自己的开始还在路上。翻够了还没碰到是哪一轮，照坏开始问人。
        记录换过内容以前压缩的，说的是旧的那一份；最近一次切换以前压缩的，说的是离开以前的事：都不看。"""
        if BREAK == "squeeze" or born < o.oddat and BREAK != "squeezeold" or born < o.base and BREAK != "squeezeaway": return
        p = o.here(); lines, n = o.log.get(p, []), o.cur[p]; stop = max(0, n - int(o.far or n))
        while n > stop and lines[n - 1][0] == "more": n -= 1
        if n > stop: lines[n - 1][0] == "start" and o.line1(*lines[n - 1], (p, n - 1))
        elif n: o.bad("start", id)
    def leave_behind(o):
        """换会话时结掉手上那一轮。它只从记录里看见、没写结束的：说不准是不是正开着，和没着落的开始一样，等一眼再说。"""
        t = o.turn; o.close(away=True)
        if t and t["src"] == "T" and not t["end"] and BREAK != "peek": o.wait(t["key"], {})
    def rewrite(o, path, lines):
        """场面：一份记录整份换了内容。读过的那一段变了，看过三眼，停下来。"""
        o.log[path] = lines
        if not o.cur.get(path): return
        o.odd.add(path)
        if o.stuck and path == o.here() and BREAK != "oddonce": o.oddat = o.now()        # 停着的时候又变了一回：几时停的从这一回算，早先看过的不是这一份
        o.records()
        if path == o.here() and o.turn and BREAK != "oldat": o.turn["at"] = None         # 记着的位置说的是旧内容，一起作废
    def adopt(o):
        """记录变了，你看过、按了继续：照换会话那样读。写着的都是历史，从末尾接着读；开着的那一轮照旧算在忙，有没有开始的钩子都一样；还有没着落的那几轮。"""
        o.stuck, p = False, o.here()
        if not o.changed(): return
        o.odd.discard(p); o.cur[p] = end = len(o.log.get(p, []))
        if BREAK == "whole": o.cur[p] = 0; return
        if o.turn and o.turn["born"] is None and BREAK == "ownstart": o.leave_behind()
        if o.turn:      # 它停没停，从这份记录里看不出来了：提醒一句，这一轮结掉就撤。换以前已经见到它写了结束、只在等宽限的，不提醒：等满就结
            if BREAK != "silent" and (not o.turn["end"] or BREAK == "saidanyway"): o.mind.append(("lost", None))
            return
        o.first = True
        for k, ids in list(o.unheard.items()):
            if ids and k not in o.closed and k[:2] == (o.gen, o.sid) and BREAK != "adopt" and o.own(k[2], end): o.unheard.pop(k); [o.bad("start", id) for id in ids]
    def own(o, no, length):
        """分界以前，只补认切换那一刻正干着的那一轮：消息自己报的，切换以后还没开过别的轮。明确比切换早的不走到这里。
        开始的钩子起来的那一刻（length），它那一轮要么还没写，要么就在记录的末尾，也不可能已经写了结束；分界比那时还晚，就看分界那里的末尾。
        往回翻，碰到别的轮、碰到结束就停：再往前写着同一个号的，是早做完的，或者是上一代用过的。
        翻够了还什么都没碰到（前一轮没写结束，又写了很长），答“看不清”：不当成没有，也不留到下一眼接着翻。"""
        if BREAK != "own" and not o.first or o.changed(): return
        p = o.here(); lines = o.log.get(p, []); n, low = max(o.cur[p] if BREAK != "early" else 0, min(length, len(lines))) if BREAK != "reused" else o.cur[p], None
        stop = 0 if o.far is None else max(0, n - int(o.far))        # 只读整行：上限落在一行中间，那半行不算翻到
        while n > stop:
            n -= 1
            if lines[n][0] == "more": continue                      # 一轮中间那些行，没写是哪一轮的
            if lines[n][1] == no and (lines[n][0] == "start" or BREAK == "reused"): low = n
            elif low is not None or BREAK != "reused": break
        else:
            if n and low is None and BREAK != "dim": return True
        if low is not None: [o.line1(*lines[i], (p, i)) for i in range(low, o.cur[p]) if lines[i][1] == no]
    def hook(o, *a, **k):
        o.add(a, k); o.receive()
    def add(o, act, k, born=None):
        o.count = getattr(o, "count", 0) + 1
        if not callable(act):
            k.setdefault("id", "in-%d" % o.count); born = k.get("born", 0); k.setdefault("seat", o.client); k.setdefault("path", o.files.get(k["sid"], k["sid"]))
            lack = k.get("lack")                                    # 缺的就是没有，不给真程序拿不到的东西
            if lack == "session": k["sid"] = None
            elif lack == "turn": act = (act[0], None)
            elif lack == "path": k["path"] = k["length"] = None
            elif lack == "size": k["length"] = None                 # 记录在，可是读不了，不知道多长。记录还不存在，长度是 0，不算缺
        o.inbox.append((act, k, born))
    def ours(o, seat): return seat == (o.gen, o.j.launch) or BREAK == "oldseat"
    def human(o, act, *a):
        """继续、答题、裁定、改约定、额度用完和恢复、重开格子：照按下的时刻排进同一条线。
        不排的只有暂停、停止、找回、放开信箱；合并、点头、返工等这一批办完再看（serve）。"""
        if BREAK == "order": return act(*a)
        o.add(lambda: act(*a), {}, o.now()); o.receive()
    def hold(o, q):
        """答题选“先停下”：照答题排队；收下了才停，停算在按键那一刻，比它晚按的继续解得开。"""
        said, at = {}, o.now()
        def act(): said["did"] = o.j.answer(q, "hold"); (said["did"] or BREAK == "holdany") and o.pause(at if BREAK != "holdlate" else o.now())
        o.human(act); return said
    def receive(o):
        """按出生先后一条一条办；办每一条以前，当前会话的记录只读到那时候为止；都办完再读到头。
        查不出文件身份的时候，结轮算不算有交代说不准：钩子、记录都先不收，留到查得出再说。"""
        if o.blind or o.away: return
        if BREAK != "unsorted": o.inbox.sort(key=lambda x: x[2])
        while (at := next((i for i, x in enumerate(o.inbox) if "page" not in x[1]), None)) is not None:
            act, k, _ = o.inbox[at]
            if callable(act):
                launch = o.j.launch; o.records(o.upto()); o.inbox.pop(at); act()
                if o.j.launch != launch and not o.isolated: o.leaving()      # 换启动号也是人按的：后面还没办的，已经是旧客户端的话
            else: o.take(*act, **k); o.inbox.pop(at)
        o.records()
    def clear(o, ids=None):
        """闸和它的提醒一起消。ids：人看过的是哪几条；不给就是客户端换了，全消。"""
        o.doubt = [d for d in o.doubt if ids is not None and d not in ids]
        o.mind = [x for x in o.mind if x[0] != "start" or x[1] in o.doubt]
    def reminds(o): return [x[0] for x in o.mind]
    def bad(o, op, id):
        """缺字段＝没来，外加一句提醒。坏的是开始，还要疑它正在干活，不管它说的是哪一轮。"""
        o.handled.add(id); o.notes.append(op); o.mind.append((op, id))
        if op == "start" and BREAK != "nogate": o.doubt.append(id)
    def take(o, op, no=None, lack="", sid=None, knock=None, alive=False, born=0, length=0, quota=False, src="", id=None, seat=None, path=None, barrier=False):
        if not o.ours(seat): return                                 # 上一代、上一个启动号的客户端说的：过去的事
        if id in o.handled and BREAK != "twice": return                   # 同一份原件没删成又收到：什么都不动
        dim = False
        edge = o.prior if o.first and o.prior is not None else o.base      # 换过来以后还没开过轮：两条钩子谁先起来说不准，比切换以前那条晚的就算新的
        if op == "start" and not lack and sid == o.sid and (path == o.here() or BREAK == "wrongfile") and (born >= o.base or born > edge): dim = o.own(no, length)      # 赶在后面写的那些前头
        o.records(o.upto())                                         # 它起来以前写下的，先读
        tail = [l[0] for l in o.log.get(path, [])[:length] if l[0] != "more"][-1:] if src == "compact" and path else []
        o.last_.hook(op, (o.gen, sid, no), id, born, path, length, src, lack, o.ticks(), sid in o.paths or tail == ["end"], knock)      # 压缩的时候最后一轮写着结束：是你闲着时自己压的
        if lack: return o.bad(op, id)
        k, t = (o.gen, sid, no), o.turn
        if sid == o.sid and path and born > o.pathat and op == "session" and src == "resume" and BREAK != "reopen" and (path != o.here() and BREAK != "samepath" or not (t and t["born"] is not None) and BREAK != "awol"):
            o.switch(sid, path, length, born, src, id)                  # 接回来的，记录里早先写着的是历史：离开的那条坏了、没见它离开过，也一样。钩子报过开始的那一轮正干着，不动它
        elif sid == o.sid and path == o.here(): o.pathat = max(o.pathat, born)
        elif sid == o.sid and path and born > o.pathat:             # 干着干着换了一份记录：旧的上面读完了，新的没读过就从头读
            o.paths[sid], o.pathat, new = path, born, path not in o.cur
            if new: o.cur[path] = length if o.first and BREAK != "stale" or BREAK == "path" else 0      # 这一代、这次换过来以后还没开过轮：里面早写着的都是历史
            if new and o.first and op == "start": dim = o.own(no, length)
            o.records(length); t = o.turn
        if sid == o.sid and BREAK != "last": o.last = max(o.last, born)
        if op == "stop":
            if k in o.closed: return
            o.unheard.pop(k, None)
            if t and t["key"] == k:
                o.close(quota and born)
                # 已采集盘面，且停下钩子仍等着裁判放行。此时旧信不能越过这次确认。
                if barrier: o.early()
                if t["more"] and BREAK != "queued": o.wait(k, t["more"])      # 它干活时你又打过一句：那一句可能马上另开一轮
                return
            if sid != o.sid and sid in o.paths and (born < o.base or BREAK == "drop"): return     # 切换以前的，说的是过去的事
            o.handled.add(id); o.notes.append(op); o.halts[k] = max(born, o.halts.get(k, 0))       # 没见过它开始，或者是另一个会话的：提醒，额度照记，不切会话
            if quota: o.spent(True, born)
            return
        if sid != o.sid:
            if born < o.last or born == o.last and not alive: o.notes.append("older"); return
            o.switch(sid, path, 0 if src in ("startup", "clear") and BREAK != "absorb" else length, born, src, id)
            if op == "start": dim = o.own(no, length)
            o.records(length); t = o.turn; edge = o.base
        if op == "session" and src == "compact" and not o.turn and not o.changed(): o.squeezed(id, born)
        if op == "session" or k in o.closed and BREAK == "reclosed": return
        if born < o.base and not born > edge and not (t and t["key"] == k and BREAK != "samehook") and BREAK != "older": o.notes.append("older"); return     # 上次切换以前的：那一轮早随着切走结了
        if t and t["key"] != k and t["born"] is not None and born < t["born"] and BREAK != "older": o.notes.append("older"); return     # 正干着的那一轮比它晚开
        if t and t["key"] != k and t["src"] == "T" and (t["born"] is None or BREAK == "byline") and t["at"] and t["at"][0] == path and length <= t["at"][1] and BREAK != "lineat":
            o.notes.append("older"); return                             # 只有记录的那一轮没有出生时刻；这条钩子起来的时候，它那一行还没写：这条更早
        if k in o.closed: return o.wait(k, {id: born})              # 停了以后同一个号又来：停下的钩子还没退你就打了一句，记录里马上要出现下一轮
        if t and t["key"] == k: o.said(id, born, length, path)
        if not alive:
            if dim: return o.bad(op, id)                            # 记录里翻了那么多还看不清它在不在：照坏开始办，问人
            if t and t["key"] == k and BREAK != "halfbeat": t["born"] = max(born, t["born"] or 0)      # 记录里有它，钩子又点过名：几时开的就知道了
            elif not (t and t["key"] == k): o.wait(k, {id: born})      # 收不回来的事，等记录写出来再说
            return
        if not t or t["key"] != k: return o.open(no, "H", knock, born, id)
        t["src"], t["born"] = "H", max(born, t["born"] or 0); o.early()  # J：同一轮又来一句，或者记录先到、钩子后到
        if knock: t["knocks"].append(knock)
        o.verify()

    # ---- 闸：收不回来的几件事（规格要换启动号、分段、摆出新的交付页，人按的合并、点头、返工）都走 held_back
    def asks(o): return o.doubt + (o.last_.asks() if BREAK != "nolast" else [])      # 一次问全：人反正要去看那一格
    def ask(o): o.asked = True; o.seen = o.asks(); o.j.pause()
    def held_back(o):
        """该不该先别办。有坏的开始：停下问人；只是有一轮还没写进记录：等下一眼，不问。都过了，还要过最后一道关：
        没安静够就等着；安静够了、结束的凭据还是凑不齐，问人一次，不自己放。"""
        if o.doubt: o.ask(); return True
        if o.unheard and BREAK != "unheard": return True
        lack = o.last_.lacks(o.ticks()) if BREAK != "nolast" else ""
        if lack == "安静" and o.queue is None: o.queue = o.awake       # 只差安静：从这一刻起多等的
        if lack == "结束" and BREAK == "g-self": return False
        if lack == "结束" and BREAK != "g-ask": o.ask()
        return bool(lack)
    def quieting(o): return BREAK != "nolast" and o.last_.lacks(o.ticks()) == "安静"
    def shaky(o): return bool(o.doubt or o.unheard or BREAK != "nolast" and o.last_.lacks(o.ticks()))
    def risky(o):
        """规格下一步是不是要换启动号、摆出新的交付页。在副本上走一步就知道。"""
        j, o.j.w = o.j, None
        try: t = pickle.loads(pickle.dumps(j))
        finally: j.w = o.w
        w = t.w = Spec(None); w.lost = lambda L: False
        for x in ("code", "table", "session", "question", "dispute", "no_upgrade"): setattr(w, x, getattr(o.w, x))
        w.receipts = set(o.w.receipts); w.knock = lambda L: None
        return t.step() == "deliver" or t.launch != j.launch

    # ---- 一眼
    def look(o):
        j, w = o.j, o.w
        if o.blind: return None
        if o.session() != "idle" or o.asked: o.queue = None         # 又忙了、停着问人：往后等的不是安静
        if o.exiting: o.exited()
        o.receive(); o.just = False
        if o.serve(): return "page"
        if o.asked: o.seen = o.asks()                               # 停着问人的时候又来一条，也写给人看
        if o.isolated:
            if o.late: o.leave(o.late); o.late = None
            if not j.paused:                                        # 旧组核空：拍下身份，再开新客户端
                if BREAK != "boundary": o.used |= {f[0] for f in o.file.values()}
                o.gen += 1; o.isolated = False; o.sid = o.phys = o.next; o.cur[o.sid] = 0; o.base = o.last = o.now(); o.prior = None; o.first = True; o.mind = []; o.unheard = {}; o.last_ = Last(o.ticks()); o.clear()
                o.paths[o.sid], o.pathat, o.client = o.sid, o.base, (o.gen, j.launch)
        if o.asked and not o.doubt and not (o.last_.open and BREAK != "nolast") and BREAK != "g-lift":      # 客户端换了，要护的没了；或者结束的凭据后来到了：只解开闸引起的停
            o.asked = False
            if not (o.user or o.held or o.stuck): j.resume(); return "clear"
        if not o.turn or BREAK == "fresh": o.show(o.disk())
        if o.view is None: return None                              # 一轮正干着，它开头那一份取不到了：等它停了再看
        w.session, launch = o.session(), j.launch
        if w.session != "idle" or j.paused: o.queue = None
        free = not (j.wait or j.paused or j.quota or o.isolated) and w.session == "idle"        # 规格这一眼收得了请求
        if o.held and all(f is None or f not in o.held or not f[2] for f in (o.pending("question"), o.pending("dispute"))) \
                and not any(f and f[2] for f in (o.pending("question"), o.pending("dispute"))):
            o.held, o.bad_ = None, 0; o.notes.append("readable")         # 改好了、挪走了：只解开它引起的停
            if not (o.user or o.asked or o.stuck): j.resume(); return "readable"
        q, d = (o.pending("question"), o.pending("dispute")) if not o.isolated else (None, None)
        if (free or BREAK == "decode") and any(f and f[2] for f in (q, d)):
            o.bad_ += 1
            o.early()                                               # 收回执、作废旧信照做
            if o.bad_ >= 3: o.held = [f for f in (q, d) if f and f[2]]; j.pause()
            return None
        o.bad_ = 0
        w.question = q[1]["Contract"] if q and free else None; w.dispute = None     # 收不了的时候不读里面
        now = w.code, w.table
        if d and o.proof.get(d[0], (now,))[0] != now: del o.proof[d[0]]
        judge = d and not q and free
        if judge:
            i, r, _ = d
            if r["Contract"] == j.contract and r["Issue"] in j.open and r["Issue"] not in j.ruled and not o.proof.get(i, (0, None))[1]:
                o.early(); w.session = "idle"; j.stop_check()
                o.proof[i] = now, None if o.slow[r["Evidence"]] else o.proofs[r["Evidence"]]
                return "verify" if o.proof[i][1] else None
            w.dispute = r["Issue"], o.proof.get(i, (0, ""))[1], r["Contract"]
        if o.shaky() and o.risky() and o.held_back(): return "wait" if o.doubt else None
        if o.queue is not None and not any("page" in x[1] for x in o.inbox): o.waited, o.queue = o.queue, None
        a = j.step()
        if a == "upgrade": w.no_upgrade = True
        if q and a in ("ask", "drop") and w.question is None:
            o.used.add(q[0])
            if a == "ask": o.shown = q[1]["Question"]
        elif judge and w.dispute is None and a in ("ask", "appeal", "reject"):
            o.used.add(d[0])
            if a != "reject": o.shown = d[1]["Evidence"]
        if j.launch != launch: o.leaving()
        return a
    def exited(o):
        """客户端确认退了，同一个启动号再开一格：它留下的消息先收完，再结轮、换代。接回原来的会话，以前写的都算历史。
        这一眼查不出文件身份，就收不了：先不换代，查得出了再办。"""
        if o.blind and BREAK != "darkexit": o.exiting = True; return
        o.exiting = False
        if BREAK != "exitlast": o.receive()
        o.records(); o.close()
        o.gen += 1; o.base = o.last = o.pathat = o.now(); o.prior = None; o.first = True; o.mind = []; o.unheard = {}; o.last_ = Last(o.ticks()); o.clear(); o.cur[o.here()] = len(o.log.get(o.here(), [])); o.client = o.gen, o.j.launch
    def reborn(o, kept=True):
        """裁判没了又起来。上一眼看过的代码、用例表、回执随流水恢复。取不到：一轮正干着，等它停了再看；没有，只能看现在的，那就先认信、再看。"""
        if not kept and o.turn and BREAK != "midway": o.view = None
        elif not kept or BREAK == "view": o.show(o.disk()); o.just = BREAK != "view"
        if BREAK == "forgetwait": o.unheard = {}                    # 随流水恢复的几样，丢了哪一样都不行
        o.since = {k: o.awake for k in o.unheard}                   # 从头等
        if BREAK != "g-reborn": o.last_.stir = o.ticks()            # 关的账随流水恢复，安静从头等
        if BREAK == "g-forget": o.last_ = Last(o.ticks())
        if BREAK == "g-forgetend": o.last_.end = 0
        if BREAK == "g-forgetover": o.last_.over = {}
        if BREAK == "g-forgetmoved": o.last_.moved, o.last_.sid = 0, None
        if BREAK == "forgethalts": o.halts = {}
        if BREAK == "forgetmore" and o.turn: o.turn["more"] = {}
        if BREAK == "forgetheard" and o.turn: o.turn["heard"] = set()
        if BREAK == "forgetline" and o.turn: o.turn["at"] = None
        if BREAK == "forgetclosed": o.closed = set()
        if BREAK == "forgethandled": o.handled = set()
        if BREAK == "forgetkey": o.keyat = 0
        if BREAK == "forgetquota": o.quotaat = 0
        if BREAK == "forgetodd": o.oddat = 0
        if BREAK == "forgetpagekey": o.pageat = 0
        if BREAK == "forgetlast": o.last = o.base
        if BREAK == "forgetprior": o.prior = None
        if BREAK == "forgetfirst": o.first = False
        if BREAK == "forgetpathat": o.pathat = 0
        if BREAK == "forgetdoubt": o.doubt, o.asked = [], False
        if BREAK == "forgetpage": o.inbox = [x for x in o.inbox if "page" not in x[1]]
    def reboot(o):
        """电脑重启：钟从头走，等着的钩子、裁判、客户端都没了；收件夹里的还在。"""
        for x in o.inbox: "alive" in x[1] and x[1].update(alive=False)
        o.boot += 1; o.clock = 0; o.reborn(); o.exited()
    def leaving(o): o.close(); o.isolated, o.esc = True, False; o.w.question = o.w.dispute = None

    def tick(o, secs=1):
        """又醒着过了几秒，看一眼。没写进记录的那几轮，等满一秒就该写出来了：每一条从收下它那一刻起各算各的。"""
        o.awake += round(secs * 1000); o.receive()                   # 毫秒，整数：小数加来加去，一秒会差一丝
        if (o.blind or o.stuck) and BREAK != "blind": o.since = {k: o.awake for k in o.unheard}      # 这一眼没读成记录，不算等过。一秒是醒着的一秒：合着盖子的不算
        first = min((o.since[x] for x in o.unheard), default=0)
        for k in list(o.unheard):
            if o.awake - (o.since[k] if BREAK != "onewatch" else first) >= 1000:
                ids = o.unheard.pop(k)
                if BREAK != "released": o.handled |= set(ids)         # 放掉也算办过
        return o.settle()
    def page(o, act, adds=False, at=None, page=None):
        """你按的合并、点头、返工：也放进收件夹，等这一批办完再看。答 None 就是还留着，等过了自己办，不用再按。
        at：几时按的，不是几时到的。page：按的时候眼前是哪一页。"""
        x = act, dict(page=page or o.j.wait, adds=adds), at if at and BREAK != "bylate" else o.now(); o.inbox.append(x); o.receive(); o.serve(); return x[1].get("did")
    def serve(o):
        """办留在收件夹里的合并、点头、返工。在忙、刚停下不收；收不回来，先过闸；只是有一轮还没写进记录、或者这一眼看不清，接着留。
        合并和返工只办最后按的那一个（看几时按的，不看几时到的），前面的说一声“被后按的顶掉了”；点头（adds）是一条一条攒的，都办。页已经换了的不办。"""
        if o.blind or o.away: return
        asks = sorted((x for x in o.inbox if "page" in x[1]), key=lambda x: x[2]); last = [x for x in asks if not x[1]["adds"]][-1:]
        if last and last[0][2] < o.pageat and BREAK != "pagekey": last = []      # 后按的那一个早答过了：先按的这一个晚到，也不作数
        elif last: o.pageat = last[0][2]
        def answer(x, did): o.inbox[:] = [y for y in o.inbox if y is not x]; x[1]["did"] = did; return did
        for x in list(asks):
            if x[1]["page"] != o.j.wait or not x[1]["adds"] and x not in last and BREAK != "firstkey": asks.remove(x); answer(x, False); x[1]["page"] == o.j.wait and o.notes.append("replaced")
        if not asks: return
        if o.j.paused:      # docs/files.md：停着时当场拒绝，不留到继续后再办
            for x in asks: answer(x, False)
            return
        no = o.session() != "idle" or o.held_back()
        if BREAK == "g-ack" and no and o.session() == "idle" and not (o.asked or o.unheard): asks, no = [x for x in asks if x[1]["adds"]], False
        if no and o.session() == "idle" and not o.asked and BREAK != "keepreq": return
        if not no and BREAK != "oldcode": o.show(o.disk())          # 收不收看此刻的代码，不看上一眼的：你自己、脱离出去的命令，闲着的时候也会改
        for x in asks:
            left = o.unread()
            if answer(x, not no and x[1]["page"] == o.j.wait and x[0]()) and o.j.done: o.notes += ["unasked " + n for n in left]      # 你直接合并了：流水里记一笔，这道题没提过
        return any(x[1]["did"] for x in asks)
    def unread(o):
        """交付页摆着，开发又写了一份问题或者申诉，还没读：现状里说一句，合并不拦。两份都写了，两份都说。"""
        left = [n for n in ("question", "dispute") if o.pending(n)] if o.j.wait and o.j.wait[0] == "deliver" and not o.isolated else []
        return left if BREAK != "unreadone" else left[:1]
    def pause(o, at=None):
        """你按的暂停：不排队，马上停手。暂停、继续都记下是几时按的：后到的那一下要是更早按的，只答一句，改不了更晚按的。"""
        at = o.now() if at is None else at
        if at < o.keyat and BREAK != "latepause": o.notes.append("older"); return
        o.keyat, o.user = at, True; o.j.pause()
    def resume(o, seen=None, at=None):
        """seen：按下的时候眼前写着的是哪几条坏开始。没写给人看过的，不算看过。at：几时按的。消掉了哪几条，答复里说。"""
        was = list(o.doubt)
        seen = o.seen if seen is None else seen
        o.clear(o.doubt if BREAK == "blind" else seen); o.seen = []
        if BREAK != "nolast": o.last_.looked(seen)
        o.told = [d for d in was if d not in o.doubt]; o.asked = False; o.held = None; o.bad_ = 0
        if o.stuck and (at is None or at > o.oddat or BREAK == "unseenodd"): o.adopt()      # 停下来以前按的，你没看过
        o.user = o.user and at is not None and o.keyat > at and BREAK != "lastkey"; o.keyat = max(o.keyat, at or 0)
        if not (o.user or o.stuck): o.j.resume()
    def press(o): at, seen = o.now(), list(o.seen); o.add(lambda: o.resume(seen, at), {}, at); o.receive()
    def over(o):
        """等够了。"""
        o.settle(); o.esc = False
        if o.turn and o.turn["end"]: o.close()

    # ---- 信里写哪几句
    def tidy(o):
        """作废了的信带的话接着等下一封；点名的那条意见没了，话也撤掉。"""
        for r in o.words:
            L = r["in"]
            if L and L["state"] == "void": r["in"] = L = None
            if r["about"] and r["about"] not in o.j.open and not (L and L["state"] == "done"): r["dead"] = True
    def write(o, L):
        o.tidy()
        if L["id"] in o.mail: return
        about = {i for kind, i in L["items"] if kind in ("fix", "ruled")}
        says = [i.split("\0")[1] if "\0" in str(i) else o.text[kind, i] for kind, i in ((("review", i) if kind in ("fix", "ruled") else (kind, i)) for kind, i in L["items"] if kind != "start")]
        for r in o.words:
            if not r["in"] and not r["dead"] and (not r["about"] or r["about"] in about): r["in"] = L; says += r["says"]
        o.mail[L["id"]] = says

    # ---- 场面：把 outer.py 的一步变成盘上的东西和一条条消息
    def settle(o):
        for _ in range(60):
            if o.look() is None and not (o.isolated and not o.j.paused) and not o.bad_: return
        raise SystemExit("停不下来")
    def leave(o, f):
        d = dict(ID=f["ID"], Contract=f["Contract"], Question=f["Text"], Issue=f["Issue"], Evidence=f["Text"])
        o.slow.setdefault(f["Text"], False); o.proofs.setdefault(f["Text"], "成立")
        o.put(f["Name"], d, f["How"] in ("half", "nocontract"))
    def line(o, kind, no, x=None):
        l = o.log.setdefault(o.files.get(o.phys, o.phys), [])
        if kind == "end" and not any(a[:2] == ("start", no) for a in l): l.append(("start", no, None))
        l.append((kind, no, x))
    def post(o, op, no=None, sid=None, born=None, **k):
        at = o.now(); o.hook(op, no, sid=sid or o.phys, born=born or at, length=len(o.log.get(o.files.get(o.phys, o.phys), [])), **k)


def view(o, want):
    j = o.j; L = j.letter
    o.tidy()
    v = dict(Shown=o.shown if j.wait and j.wait[0] in ("question", "dispute", "appeal") else "", Doubt=bool(o.doubt), Asked=o.asked,
             Says=sorted(set(o.mail[L["id"]])) if L and L["state"] in ("knocked", "received", "new") else [],
             Sent=sorted(r["says"][0] for r in o.words if r["in"] and r["in"]["state"] == "done"),
             Wait=[j.wait[0], str(j.wait[2] or "") if j.wait[0] != "deliver" else ""] if j.wait else None,
             Todo=["%s:%s" % (k, v if k in ("fix", "ruled", "start", "contract") else "") for k, v in j.todo], Open=sorted(j.open), Ruled=sorted(j.ruled),
             Contract=j.contract, Launch=j.launch, Paused=j.paused, Quota=j.quota, Letter=L["state"] if L else "", Tries=L["tries"] if L else 0,
             Lost=L["lost"] if L else 0, Check=bool(j.check and (o.session() == "idle" or j.check[1] == j.key())), Upgraded=j.upgraded, Session=o.session(), Done=j.done)
    return {k: (a, want[k]) for k, a in v.items() if a != want[k]}


def replay(ops, trace=False):
    o = Outer(ops[0]["Session"])
    over = o.over
    def page_action(act, adds=False):
        page = o.j.wait
        accepted = o.page(act, adds=adds)
        # The outer generator has no last-turn confirmation. Unlike a
        # queued press, an explicit refusal requires a fresh human action.
        if accepted is False and o.asked and not o.doubt and o.last_.open and not p.get("No"):
            o.press(); o.settle(); replay.asked += 1
            if o.j.wait != page or o.j.paused: raise AssertionError("confirmation changed page")
            if o.page(act, adds=adds, page=page) is not True: raise AssertionError("fresh press refused")
    for n, p in enumerate(ops):
        j, e, old, no = o.j, p["Op"], p.get("Old"), p.get("Turn")
        launch = j.launch
        o.next = p["Session"]
        if p.get("Spoil"):
            kept = o.file.get(p["Spoil"]); o.put(p["Spoil"], None, True)
            for _ in range(4): o.settle()
            if kept: o.file[p["Spoil"]] = kept
            else: del o.file[p["Spoil"]]
        if old:
            if not old.get("Late"):
                o.leave(old)
                if old.get("Dwell"): [o.settle() for _ in range(4)]
            elif e != "stuck": o.late = old
        if p.get("To"): o.phys = p["To"]
        if p.get("Q"): o.put("question", p["Q"])
        if p.get("D"): o.slow[p["D"]["Evidence"]], o.proofs[p["D"]["Evidence"]] = p["Slow"], p["Proof"]; o.put("dispute", p["D"])
        if p.get("Receipt"): o.receipts.add(j.letter["id"])
        if "Code" in p: o.code, o.table = p["Code"], p["Table"]
        if e == "reseat": o.receive(); o.close()                    # 旧客户端没了：补读、结轮；以后写进记录的，登记新的一格时都算历史
        if p.get("Extra"):
            o.line("start", p["Extra"])
            if p["Ended"]: o.line("end", p["Extra"], "done")
        if e in ("turn", "talk"):
            L = j.letter; kn = (L["id"], L["knocks"][p["Knock"] - 1]) if p.get("Knock") else None
            s, lack = p["Start"], p["Lack"]
            if p.get("First"): o.line("start", no, kn); o.post("session", src=p["Src"])
            h = lambda: o.post("start", no, lack=lack, knock=kn, alive="gone" not in s)
            if s in ("hook", "bad"): h()
            elif s.startswith("chat"):
                if not p.get("First"): o.line("start", no, kn)
                if s != "chat": p.get("New") and p.get("Src") != "clear" or p.get("New") and not p.get("First") or o.settle(); h()
            else: h(); o.records(); o.line("start", no, kn)
            if s == "bad": o.post("stop", no, quota=p["Quota"]); o.settle(); o.line("start", no, kn); p["NoEnd"] or o.line("end", no, "done"); over()
        elif e in ("stop", "esc"):
            how, x = p["Stop"], "interrupted" if e == "esc" else "done"
            if how == "badchat": o.post("stop", no, lack="turn"); o.settle()
            if how != "hook": o.line("end", no, x)
            if how == "chatbad": o.settle(); o.post("stop", no, lack="turn")
            if how == "chathook": o.settle()
            if how in ("hook", "chathook"): o.post("stop", no, quota=p.get("Quota"))
            if "chat" in how and how != "chathook": over()
        elif e == "wait": over()
        elif e == "work":
            if p.get("Noise"): o.settle(); o.post(p["Noise"], no, lack=p["Lack"], alive=True)
        elif e == "switch": o.post("session", src=p["Src"])
        elif e == "reseat": o.exited()
        elif e == "join":
            L = j.letter; kn = L["id"], L["knocks"][p["Knock"] - 1]
            if p["Start"] != "hook": o.line("start", no, kn)
            if p["Start"] != "chat": o.post("start", no, knock=kn, alive=True, lack=p["Lack"])
        elif e == "strange": o.post("stop", 1, sid="别处%d" % n, quota=p["Quota"])
        elif e == "ghost":
            if p.get("To"): o.post("session", lack="path")
            kn = (j.letter["id"], j.letter["knocks"][p["Knock"] - 1]) if p.get("Knock") else None
            o.post("start", no, lack=p["Lack"], knock=kn, alive=True); o.line("start", no, kn)
        elif e == "ghoststop": o.line("end", no, "done"); o.post("stop", no, lack=p["Lack"], quota=p["Quota"])
        elif e == "broken": o.put(p["Name"], None, True)
        elif e == "late":
            k = p["Late"]; o.post("stop" if "stop" in k else "start", no, sid=p["Of"], born=1, lack=p["Lack"], alive=k in ("badstart", "alive"))
        elif e == "lost": o.missed = True
        elif e == "remove": del o.file[p["Gone"]]
        elif e == "prove": i, r, _ = o.file["dispute"]; o.proof[i] = (o.code, o.table), o.proofs[r["Evidence"]]
        elif e == "check":
            if not j.check: return n, {"check": "没有在查"}
            fails = {"\0".join(f) for f in p["Fails"]}; got = {a for a, _ in p["Open"]}
            o.text.update({("review", a): b for a, b in p["Open"]})
            j.check_done(j.check[0], dict(stage="checks" if fails else "review" if got else "pass", fails=fails, open=got))
        elif e == "answer": o.text["answer", j.wait[1]] = p["Text"]; o.human(lambda: j.answer(j.wait[1], "ok"))
        elif e == "hold": o.hold(j.wait[1])
        elif e == "reply": j.appeal_reply(j.wait[1], p["Kept"])
        elif e in ("decide", "stuck"):
            if e == "decide": issue = j.wait[2]; o.words.append({"says": [p["Text"], o.text["review", issue]], "about": issue if p["Side"] == "review" else None, "in": None, "dead": False})
            elif p["Side"] == "fresh": o.close()                    # 正忙着：先结掉这一轮，再换
            o.text["word", n] = p["Text"]
            o.human(lambda: j.unstick(j.wait[1], p["Side"], n))
            if e == "stuck" and old and old.get("Late"): o.leave(old)
        elif e == "rework": o.text["rework", p["Rid"]] = p["Text"]; page_action(lambda p=p: j.ask_rework(j.wait[1], p["Rid"]))
        elif e == "ack": page_action(lambda p=p: j.ack(j.wait[1], p["Rid"]), adds=True)
        elif e == "merge": page_action(lambda: j.merge(j.wait[1]))
        elif e == "contract": o.text["contract", j.contract + 1] = p["Text"]; o.human(lambda: j.contract_changed(p["Drop"]))
        elif e == "pause": o.pause()
        elif e == "resume": o.press()
        elif e in ("out", "back"): o.quota(e == "out")
        elif e == "restart": j.restart()
        if j.launch != launch and not o.isolated: o.leaving()
        o.settle()
        if o.unheard or o.quieting(): o.tick(max(1, QUIET / 1000))  # 收不回来的事先等一阵：规格里没有这一阵，走过去再比
        if o.asked and not o.doubt: o.press(); o.settle(); replay.asked += 1    # 结束的凭据凑不齐，关问了人：规格里没有这一问，当场答了继续，走过去再比
        if p.get("Race"): o.receipts.add(j.letter["id"]); o.code = p["Race"]; o.settle()
        d = view(o, p["Want"])
        if trace: print(n, e, {k: v for k, v in p.items() if k not in ("Op", "Want", "Acts") and v not in (None, "", False, [])}, "→", o.session(), o.turn, d)
        if d: return n, d
    return None


replay.asked = 0
if __name__ == "__main__":
    a, b = int(argv[1]), int(argv[2])
    bad, steps = {}, 0
    for seed in range(a, a + b):
        ops = outer.run(seed)["Ops"]; steps += len(ops)
        try: r = replay(ops)
        except Exception as x: r = -1, {"崩": repr(x)}
        if r:
            p = ops[r[0]]; k = p["Op"], p.get("Start", ""), p.get("Lack", ""), p.get("Stop", ""), p.get("Late", ""), bool(p.get("New")), ",".join(sorted(r[1]))
            bad.setdefault(k, []).append((seed, r[0], r[1]))
    print("种子 %d–%d，%d 步，不一样的 %d 串；关问了人、当场答了继续的 %d 次" % (a, a + b - 1, steps, sum(map(len, bad.values())), replay.asked))
    for k, v in sorted(bad.items(), key=lambda x: -len(x[1]))[:14]: print(len(v), k, "例：", v[0])
    sys.exit(bool(bad))
