#!/usr/bin/env python3
"""一个随机的客户端，它真的在不在干活由这里另记一本账；裁判只看得到钩子、对话记录和人按的键。不看裁判心里怎么想，只查这几件事：

  误放    客户端真在干活（它那条开始裁判已经收下），裁判却换了启动号、摆出新的交付页或者它写了一半的题，或者收下了合并、点头、返工
  拦着    收场的时候把这一轮停好，再当个规矩的客户端往下走：该问的问一次，之后一定走得到合并
  攒着办  同一串事，裁判攒成几批办和一条一条当场办，走到同一处
  最后按的 最后按的是暂停、先停下，就该停着；最后按的是继续，又没有别的原因，就不该停着；合并、返工都留着的，办的是最后按的那个
  归属    摆出来的题是现在这个启动号写的；这个启动号写了、没改写的题，一定摆出来过；交付页摆着时写的不读，可是现状里说着，合并了也记一笔

每一查都数它在多少串里真的查到了那一步，和“不该有的”一起报：0 串不对，查到的也只有 7 串，等于没查。“真忙着、没停着”那几样只数用得上的：
在副本上抹掉忙闲、没着落、坏开始，同一下再办一次，会放行的才算（接真的程序时没有副本，不挑）。

  python3 fuzz.py <从第几个种子> <几串> [设置]      设置用逗号连：resume 你随时按暂停、继续；expired 等满走了的开始，记录可以晚一眼才写；
                                                  你按的键也会晚到；
                                                  rough 乱序、重复投递、别的会话来的停下、客户端崩了、裁判重起、电脑重启、撤回一轮换了记录文件；
                                                  swap 正读着的记录整份换了内容；
                                                  flip 换会话那条钩子和跟着的开始，谁先起来、谁先送到都行（记录那一行落在哪儿，不加它也随便排）；ask 开发问问题（有时写坏）、申诉，评审有意见；
                                                  long 一轮写得很长，往回翻的上限很小；blind 有一阵查不出盘上文件的身份（只有小模型能排）；
                                                  chat 老在它干活时、刚停下时又打一句，排着好几句，它自己也开一轮；slow 停下的钩子比裁判等的还慢（已知拦不住，单列）；
                                                  split 只查攒着办；cases 定好的几串
裁判是 Judge 那一个类；加第四个参数 pipe，换成管道那一头的（真的程序，见 fuzz_go_test.go）：一行一个 JSON 问，一行一个 JSON 答，结果写到标准错误。
"""
import collections
import copy
import json
import os
import random
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))


GAP = 4         # 停下的钩子最慢几秒才全退：结尾行、另开的那一轮都等它们（真客户端量到最慢 2.7 秒）。不和裁判那头的 N 共用
SLOW = 5.5, 9   # 设置里加 slow：比 N 还慢，已知拦不住的，单列
PACE = [.6, 1, 1, 2, 4, 8, 40]          # 隔一阵再看，隔几秒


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
            s.calm()
    def calm(s): s.o.quieting() and s.o.tick(model_quiet())       # 早就安静满了
    def turn1(s, n):
        o = s.o; o.post("start", n, knock=s.letter(), alive=True); o.line("start", n); o.code += 1; o.receipts.add(o.j.letter["id"]); o.post("stop", n); o.line("end", n, "done"); o.settle()
    # 事
    def post(s, op, no=None, now=True, **k):          # 缺字段的，模型收件时就把那一样抹掉，不给真程序拿不到的东西
        s.posted += 1; s.o.add((op, no), dict(k, id=k.get("id", "m%d" % s.posted)))
        if now: s.o.receive(); s.o.settle()
    def line(s, sid, *l): s.o.log.setdefault(sid, []).append(l)
    def length(s, sid): return len(s.o.log.get(sid, []))
    def look(s): s.o.settle()
    def tick(s, secs=1): s.o.settle(); s.o.tick(secs)         # 看一眼，隔一秒（或者不到一秒）再看一眼
    def passing(s, secs): s.o.awake += round(secs * 1000); s.o.queue = s.o.queue and s.o.queue + round(secs * 1000)      # 裁判不在，钟照走
    def over(s): s.o.over(); s.o.settle()
    def code(s): s.o.code += 1
    def receipt(s): s.o.receipts.add(s.o.j.letter["id"])
    def check(s, fail, say=False):                    # say：检查过了，评审有意见
        s.o.j.check_done(s.o.j.check[0], dict(stage="checks" if fail else "review" if say else "pass", fails={"k1"} if fail else set(), open={"p1"} if say else set())); s.o.settle()
    unread = property(lambda s: s.o.unread()); skipped = property(lambda s: [n[8:] for n in s.o.notes if n.startswith("unasked ")])      # 交付页摆着时又写了哪几份没读；没读就合并了，记下了哪几份
    hint = property(lambda s: "lost" in s.o.reminds())        # 提醒你：这一轮停没停看不出来了，再说一句话就好
    def free(s, do):
        """把它在忙、没着落、坏开始都抹掉，同一下再办一次：会不会放行。"""
        c = copy.copy(s); held, s.o.inbox = s.o.inbox, []
        try: c.o = o = copy.deepcopy(s.o)
        finally: s.o.inbox = held
        o.w = o.j.w = w = type(s.o.w)(o); [setattr(w, x, copy.copy(getattr(s.o.w, x))) for x in ("code", "table", "session", "question", "dispute", "receipts")]
        o.turn, o.esc, o.unheard, o.doubt = None, False, {}, []; o.last_.open, o.last_.stir = {}, -10 ** 9; was = c.launch, c.wait, c.acts
        try: do(c)
        except SystemExit: return False
        return c.launch != was[0] or c.acts != was[2] or bool(c.wait and c.wait[0] == "deliver" and c.wait != was[1])
    def act(s, what, at=None, page=None):
        """合并、返工、点头（欠的几条一起点）。at、page：几时按的，按的时候是哪一页。答 None 是先留着。"""
        o = s.o; j = o.j; page = page or j.wait
        if not page: return False
        w = page[1]; s.pressed = getattr(s, "pressed", 0) + 1; n = "r%d" % s.pressed
        if what == "ack": return [None, *(o.page(lambda r=r: j.ack(w, r), True, at, page) for r in list(j.rework))][-1]
        return o.page((lambda: j.merge(w)) if what == "merge" else lambda: j.ask_rework(w, n), False, at, page)
    def waited(s): t = s.o.waited if s.o.queue is None else s.o.queue; s.o.waited = s.o.queue = None; return None if t is None else (s.o.awake - t) / 1000      # 放行以前，只为等安静多等了几秒
    def pause(s, at=None): s.o.pause(at)
    def resume(s, seen, at=None): at = at or s.o.now(); s.o.add(lambda: s.o.resume(seen, at), {}, at)
    def question(s, bad, text): s.asks = getattr(s, "asks", 0) + 1; s.o.put("question", dict(ID="q%d" % s.asks, Contract=s.o.j.contract, Question=text), bad)
    def dispute(s): s.asks = getattr(s, "asks", 0) + 1; e = "证据%d" % s.asks; s.o.slow[e], s.o.proofs[e] = False, "成立"; s.o.put("dispute", dict(ID="d%d" % s.asks, Contract=s.o.j.contract, Issue=min(s.o.j.open, default="p1"), Evidence=e))
    def reply(s, kept): s.o.j.appeal_reply(s.o.j.wait[1], kept); s.o.settle()
    def mend(s): s.o.file.pop("question", None); s.away or s.o.settle()
    def answer(s, how):
        """答题。选“先停下”的，答回来的那个函数说收下没有；还没办到，是 None。"""
        w = s.o.j.wait[1]
        if how == "hold": said = s.o.hold(w)
        else: said = {}; s.o.human(lambda: s.o.j.answer(w, how))
        s.away or s.o.settle(); return lambda: said.get("did")
    def limit(s, sid, n): s.o.far = n                       # 往回找一轮，最多翻几行
    def sleep(s): s.o.slept += 3600 * 1000; s.o.settle()                              # 合着盖子过了一小时，打开看一眼：醒着的钟没走
    def reborn(s, kept): s.o.reborn(kept); s.o.settle()
    def blind(s): s.o.blind = not s.o.blind
    def unstick(s, how): w = s.o.j.wait[1]; s.o.human(lambda: s.o.j.unstick(w, how, s.posted)); s.away or s.o.settle()
    def exited(s): s.o.exited(); s.o.settle()
    def reboot(s): s.o.reboot(); s.o.settle()
    def rewrite(s, sid, lines): s.o.rewrite(sid, lines)      # 这份记录整份换了内容
    def next(s, sid): s.o.next = sid
    # 看
    def now(s): return s.o.now()
    def letter(s): L = s.o.j.letter; return (L["id"], L["knocks"][-1]) if L and L["state"] == "knocked" else None
    launch = property(lambda s: s.o.j.launch); gen = property(lambda s: s.o.gen); wait = property(lambda s: s.o.j.wait); done = property(lambda s: s.o.j.done)
    checking = property(lambda s: bool(s.o.j.check)); asked = property(lambda s: s.o.asked); paused = property(lambda s: s.o.j.paused); quota = property(lambda s: s.o.j.quota)
    firm = property(lambda s: model_firm())                  # 有最后一道关：只从记录里看见过在忙的，也一直作数
    seen = property(lambda s: list(s.o.seen)); session = property(lambda s: s.o.session()); turn = property(lambda s: s.o.turn and s.o.turn["key"][1:])
    def money(s, on, at=None): at = at or s.o.now(); s.o.add(lambda: s.o.spent(on, at), {}, at); s.away or (s.o.receive(), s.o.settle())      # 你说额度用完了、恢复了
    acts = property(lambda s: s.o.j.done + len(s.o.j.rework) + sum(v is not None for v in s.o.j.rework.values())); reworks = property(lambda s: len(s.o.j.rework)); contract = property(lambda s: s.o.j.contract)
    shown = property(lambda s: s.o.shown if s.wait and s.wait[0] == "question" else ""); opens = property(lambda s: bool(s.o.j.open)); torn = property(lambda s: bool(s.o.held)); odd = property(lambda s: s.o.stuck); reading = property(lambda s: s.o.here())    # 摆着的题；还开着的意见；因为题读不懂、记录变了停着；正读着哪一份记录
    sid = property(lambda s: s.o.sid); mailed = property(lambda s: bool(s.o.j.letter))
    def moved(s, sid): s.o.phys = sid                       # 客户端那边现在是哪个会话
    def gone(s, away): s.o.away = away                      # 裁判离开了、回来了：离开的时候只管往收件夹里放
    away = property(lambda s: s.o.away)
    # 攒着办：放进收件夹、一次收完、看走到了哪儿
    def put(s, op, no, k): s.o.clock = max(s.o.clock, k["born"]); s.o.add((op, no), k)      # 钟走到这一条出生的时候
    def human(s, what, at):
        s.o.clock = max(s.o.clock, at)
        if what == "pause": return s.o.pause(at)
        s.o.add(dict(press=lambda: s.o.resume([], at), contract=lambda: s.o.j.contract_changed([]), freed=lambda: s.o.spent(False, at), out=lambda: s.o.spent(True, at))[what], {}, at)
    def receive(s): s.o.receive()
    def state(s):
        o = s.o; L = o.j.letter; g = o.last_
        return dict(关=(sorted((str(k), x["when"] if x["heard"] else "行", x["again"]) for k, x in g.open.items() if x["heard"] or not g.moved), sorted(map(str, g.done)), g.end, g.moved)      # 换过会话以后，只见过行的一轮不比：攒着读，说不准那一行写在换会话以前还是以后，留着问人
                   , 会话=o.sid, 轮=o.turn, 宽限=o.esc, 已结=sorted(map(str, o.closed)), 先到的停下=sorted(map(str, set(o.halts) - o.closed)), 坏开始=o.doubt, 提醒=o.mind, 没着落=sorted(map(str, o.unheard)), 信=(L["id"], L["state"], L["tries"], L["lost"]),
                    暂停=o.j.paused, 启动号=o.j.launch, 留着=sum("page" in x[1] for x in o.inbox), 额度=o.j.quota, 约定=o.j.contract, 切换=(o.base, o.last, o.first), 光标=dict(o.cur), 收过的=sorted(o.handled))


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
    def check(s, fail, say=False): s.ask("check", fail=fail, now=say)
    def free(s, do): return True
    def tick(s, secs=1): s.ask("tick", x=secs)
    def calm(s): s.tick(model_quiet())
    def passing(s, secs): s.ask("passing", x=secs)          # 裁判不在，钟照走
    def waited(s): return None                              # 多等了几秒，只在模型上数
    firm = True
    def money(s, on, at=None): s.ask("money", now=on, born=at or s.now())
    def act(s, what, at=None, page=None): return bool(page or s.wait) and s.ask("act", what=what, born=at or s.now(), no=(page or s.wait)[1])
    def pause(s, at=None): s.ask("pause", born=at or s.now())
    def resume(s, seen, at=None): s.ask("resume", seen=seen, born=at or s.now())
    def rewrite(s, sid, lines): s.ask("rewrite", sid=sid, lines=lines)
    def unstick(s, how): s.ask("unstick", how=how)
    def next(s, sid): s.ask("next", sid=sid)
    def moved(s, sid): s.ask("moved", sid=sid)
    def gone(s, away): s.ask("gone", away=away)
    def now(s): return s.ask("now")                         # 那一头的钟：登记座位用的也是它
    def letter(s): k = s.v["knock"]; return tuple(k) if k else None
    def put(s, op, no, k): s.ask("post", op=op, no=no, now=False, k=k)
    def human(s, what, at): s.ask("human", what=what, born=at)
    def question(s, bad, text): s.ask("question", fail=bad, what=text)
    def reply(s, kept): s.ask("reply", now=kept)
    def answer(s, how): n = s.ask("answer", how=how); return lambda: s.v["said"].get(n)
    def limit(s, sid, n): s.ask("limit", sid=sid, x=n)
    def reborn(s, kept): s.ask("reborn", now=kept)
    def blind(s): sys.exit("真程序这一头排不出“查不出身份”")
    def state(s): return s.v["state"]
    wait = property(lambda s: tuple(s.v["wait"]) if s.v["wait"] else None); turn = property(lambda s: tuple(s.v["turn"]) if s.v["turn"] else None)
for _n in ("look", "over", "code", "receipt", "exited", "reboot", "receive", "mend", "sleep", "dispute"): setattr(Pipe, _n, lambda s, _n=_n: s.ask(_n))
for _n in ("launch", "gen", "done", "checking", "asked", "paused", "quota", "seen", "session", "sid", "mailed", "acts", "reworks", "contract", "shown", "opens", "torn", "odd", "reading", "unread", "skipped", "hint", "away"): setattr(Pipe, _n, property(lambda s, _n=_n: s.v[_n]))


class Hit(Exception): pass
def model_firm(): import model; return model.BREAK != "nolast"
def model_quiet(): return float(os.environ.get("QUIET", "5"))


class Client:
    def __init__(w, judge, r, flags):
        w.j, w.r, w.flags = judge, r, flags
        w.busy = False; w.turn = 0; w.sid = "s1"; w.most = 1; w.ids = {"s1": 5}; w.lag = None; w.away = False
        w.ever = dict(w.ids)    # 每个会话数到过第几轮，换了一代也记着
        w.owed = {}         # 投到了、还没被人看过的坏开始：几时生的
        w.maybe = set()     # 等满走了的开始，它前面那一轮没写结束、又写得很长：翻够了也看不清，问一次是该的
        w.waited = {}       # 等满走了的开始：几时生的 → 报的是哪一份记录
        w.untold = set()    # 停了可是谁也没说的轮：停下没来或者坏了，记录里也没写结束
        w.astray = set()    # 别处写的、没写结束的轮：接回来那条会话消息要是好的，裁判就知道是历史
        w.others = set()    # 别处写的、没写结束的，一直记着
        w.transit = []      # 投出去还在路上的
        w.queued = set()    # 裁判离开时投到的坏开始：它回来以前，谁也没看过
        w.gen = judge.gen; w.told = True; w.looked = 0; w.trail = []
        w.seat = judge.gen, judge.launch    # 它自己是哪一代、哪个启动号；裁判换了启动号、还没收掉它的时候，它还是旧的
        w.paths, w.known, w.clean = {}, None, False         # 撤回过一轮的会话，现在写的是哪一份记录；哪一轮的开始裁判收下过
        w.keys = []                         # 你按过的暂停、继续、先停下，送到了的：(几时按的, 停不停, 收下没有)
        w.slowkeys = []                        # 按了、还没送到的键：(几时按的, 送到时做什么)
        w.peek = False                      # 裁判从记录里看见过它在忙，还没过下一眼
        w.roamed = set(); w.scene = set()    # 在别处写过的会话；这一轮是怎么来的：等满走了、倒了半拍、行夹在中间
        w.booted = False                    # 重启过电脑，还没好好停过一轮
        w.dirty = set()                     # 换过内容、裁判还没接着读的记录
        w.asks = []                         # 摆着的这一页上，你按过、送到了的合并、返工：(几时按的, 哪一个)
        w.fresh = False                     # 查不出身份的那一阵你按了换新会话，要等查得出了才办
        w.vague = False                     # 这一轮里又来过一句（或者看着像）
        w.torn, w.dark, w.fog, w.late = False, False, False, False       # 问题写坏了；裁判这一阵查不出文件身份
        w.wrote = {}                        # 每份记录里写过哪几种行
        w.final = None; w.quest, w.saw, w.mid = None, set(), set()      # 最近写的那道题：(原话, 约定, 写的时候在等什么)；摆出来过的题；这一轮中间写的题
        w.hits = collections.Counter()      # 每一查真的查到了几回
        w.far = r.randint(1, 4) if "long" in flags else 0
        w.typed = None                      # 它干活时你又打的那一句：几时按的回车，裁判收到没有。等这一轮停下，它自己另开一轮，那一轮没有开始的钩子
        w.extra = 0                         # 它干活时你又打的，除了头一句还排着几句：一句开一轮
        w.tail = []                         # 还没写的结尾行：停下的钩子还没全退
        w.left = 0                          # 欠着的行还有几秒一定落盘
        w.met = {"s1"}                      # 裁判听说过的会话：来过一条好的开始或者会话钩子
        w.loose = {}                        # 凑不齐结束凭据的来由 → 几时的事：问人一次是该的
        w.answered = set()                  # 问过、你看过按了继续的，是哪几条
        w.waits = []                        # 每次放行，只为等安静多等了几秒
        w.clock = 0                         # 一共过了几秒
        w.edits = w.paged = 0               # 代码改过几回；摆着的这一页上是第几回的
        w.behind = False                    # 裁判离开过、查不出身份过，排着的那一批还没收：按暂停不收它们
        w.odd = False; w.oddat = 0          # 裁判因为记录换了内容停着；几时停的
        w.money = []                        # 额度用完、恢复：(几时说的, 谁说的)
    def file(w): return w.paths.get(w.sid, w.sid)
    def write(w, kind, no=None, x=None, file=None): file = file or w.file(); w.j.line(file, kind, no, x); w.wrote.setdefault(file, []).append(kind)
    def edit(w): w.edits += 1; w.j.code()
    def ends(w):
        """欠着的结尾行落盘：总在下一轮第一行以前。"""
        for file, no, x in w.tail: w.write("end", no, x, file)
        w.tail = []
    def owe(w, own): w.left = w.r.uniform(*SLOW) if own and "slow" in w.flags else w.r.uniform(0, GAP if own else 1)
    def elapse(w, secs):
        """过了几秒。裁判大约一秒看一眼；欠着的行到点就落盘，和那一眼谁先谁后随便。"""
        j, r = w.j, w.r
        while secs > 1e-6 and not j.done:
            d = secs - 8 if secs > 9 and not (w.lag or w.tail) else min(secs, 1)
            due = (w.lag or w.tail) and w.left <= d
            if due: d = max(w.left, .001)
            secs -= d; w.left -= d; w.clock += d; first = r.random() < .5
            if due and first: w.flush()
            if w.away: j.passing(d)
            else: w.guard(lambda: j.tick(d), "tick" if d >= 1 else "look")
            if due and not first:
                if r.random() < .5: w.ends(); w.away or w.guard(j.look, "look")
                w.flush()
    def flush(w):
        w.ends(); w.left = 0
        if w.lag: (file, kind, no, x), w.lag = w.lag, None; w.write(kind, no, x, file)
    def renew(w):
        """裁判换了一代客户端（照规矩换的）：新的会话，闲着。"""
        if w.j.gen == w.gen: return
        w.gen = w.j.gen; w.most += 1; w.sid = "s%d" % w.most; w.ids = {w.sid: 0}; w.ever[w.sid] = 0; w.calm(); w.seat = w.j.gen, w.j.launch      # 旧客户端路上的消息还会到
        w.j.moved(w.sid)
    def calm(w): w.busy = w.peek = False; w.scene = set(); w.lag = None; w.tail = []; w.owed = {}; w.maybe = set(); w.waited = {}; w.untold = set(); w.astray = set(); w.told = True; w.typed = None; w.loose = {a: b for a, b in w.loose.items() if w.dirty and "换过内容" in a}
    def lastkey(w):
        """最后按的那一下叫不叫停。没收下的先停下不算；还没办到的，说不准（None）。"""
        for _, stop, said in sorted(w.keys, key=lambda k: k[0], reverse=True):
            if said is None or (did := said()): return stop
            if did is None: return None
        return False
    def guard(w, f, what, mine=False, redo=None):
        """mine：人自己点的头要收掉它（换新会话），或者客户端真没了，不算误放。redo：拿一份副本同一下再办一次，用来数分母。"""
        j = w.j; L, wait, acts, did_, shown = j.launch, j.wait, j.acts, (j.done, j.reworks, j.contract), j.shown; j.next("s%d" % (w.most + 1))
        due = w.busy and w.told and not mine and not w.fresh and not (w.dark or w.away or j.paused or j.asked) and redo and j.free(redo)
        if w.behind and not (w.dark or w.away): w.maybe |= {b for b, file in w.waited.items() if w.unclear(file)}      # 离开时攒着的开始，回来这一眼才往回翻
        if redo and what != "check" and w.edits != w.paged and not (w.busy or w.away or w.dark): w.hits["闲着时代码又变了，没等裁判看就按"] += 1
        if what in ("tick", "over", "收场") and not j.firm: w.peek = False        # 过了一眼：只从记录里看见过的，不再作数
        asked = j.asked; did = f(); mine = mine or w.fresh; known = w.told or w.peek
        if (j.launch, j.acts) != (L, acts) or j.wait and j.wait[0] == "deliver" and j.wait != wait:
            w.waits.append(("换启动号" if j.launch != L else "收下你按的" if j.acts != acts else "摆交付页", j.waited() or 0))
        if j.asked and not asked:
            why = "坏开始来过" if w.owed or w.maybe else "真在忙，外面看不出" if w.busy else next(iter(w.loose), "")
            w.hits["停下来问人：" + (why or "没来由")] += 1
            if not why: raise Hit("拦着：没来由地问人")
            if set(j.seen) <= w.answered: raise Hit("同一件事问了两遍")
        if not (w.dark or w.away or w.behind and what == "按键"): w.looked = j.now(); w.queued = set(); w.fresh = False      # 查不出身份的那一阵什么都没收，屏幕上也就没有新的；刚查得出就按暂停，也还没收
        page = j.wait and j.wait[0] == "deliver" and j.wait != wait; asks = j.shown and j.shown != shown
        if due:
            for x in ["：按合并、返工" if what != "check" else "：检查出了结果"] + ["，" + x for x in w.scene] + ["，重启过电脑"] * w.booted: w.hits["真忙着、没停着" + x] += 1
        if j.done and not did_[0]: w.final = wait
        if (j.done, j.reworks) != did_[:2] and w.edits != w.paged: raise Hit("收下的不是页上摆着的那份代码")
        if page: w.paged = w.edits
        if j.odd and not w.odd: w.oddat = j.now()
        w.odd = j.odd
        if w.dark or w.away: w.behind = True
        elif what != "按键": w.behind = False
        if w.money and not (w.behind or w.fog):
            last = max(w.money)[1]; w.hits["额度最后是你说的"] += last != "停下"
            if last != "停下" and j.quota != (last == "用完"): raise Hit("额度最后说的是%s，现在却不是" % last)
        if w.busy and known and not mine and (j.launch != L or page or asks and w.clean and j.shown in w.mid and not (w.fog or w.away) or j.acts > acts):
            raise Hit("误放：" + ("换启动号" if j.launch != L else "新交付页" if page else "写了一半的题" if asks else "收下了合并、返工"))
        if (j.done, j.reworks) != did_[:2] and w.asks:
            if len(w.asks) > 1: w.hits["留着不止一个合并、返工"] += 1
            if j.done != (max(w.asks)[1] == "merge"): raise Hit("最后按的是%s，办的却是另一个" % max(w.asks)[1])
        if j.wait != wait: w.asks = []
        if asks:
            w.saw.add(j.shown); w.hits["摆出来的题"] += 1
            if j.shown.split("@")[1] != str(j.launch): raise Hit("旧启动号的题摆出来了")
        if not (w.dark or w.away or j.done):
            stop = w.lastkey()
            if stop is not None and w.keys: w.hits["最后按的是" + ("暂停、先停下" if stop else "继续")] += 1
            if stop and not j.paused: raise Hit("最后按的是暂停、先停下，却没停着")
            if stop is False and j.paused and not (j.asked or j.torn or j.odd or w.fog): raise Hit("最后按的是继续、又没有别的原因，却停着" if w.keys else "没人按暂停，却停着")
        if w.quest and not (w.dark or w.away) and w.quest[0] not in w.saw and w.quest[1:] == (did_[2], w.final if j.done and not did_[0] else j.wait) and w.quest[0].endswith("@%d" % j.launch) and w.quest[2] and w.quest[2][0] == "deliver":
            w.hits["交付页摆着时写的题，还没读"] += 1
            if "question" not in (j.skipped if j.done else j.unread): raise Hit("交付页摆着时写的题没读，也没说")
        w.renew(); w.peek = w.peek or w.busy and j.turn == (w.sid, w.turn); return did
    def post(w, op, n=None, **k):
        k = dict(dict(sid=w.sid, born=w.j.now(), length=w.j.length(w.file()), seat=w.seat, path=w.file()), **{a: b for a, b in k.items() if b is not None}); r = w.r
        if op == "start" and w.known != (w.seat, w.sid, n): w.told = w.clean = False
        if op == "stop" and "rough" in w.flags and r.random() < .1: out = r.random() < .3; out and w.money.append((k["born"], "停下")); w.send("stop", r.randint(1, 9), dict(k, sid="x%d" % r.randint(1, 3), quota=out))     # 子客户端也停了
        if op == "session" and k.get("src") == "resume" and not k.get("lack"): w.astray = {x for x in w.astray if x[0] != w.sid}
        if op == "start" and k.get("lack"): w.owed[k["born"]] = 1
        if "rough" in w.flags and r.random() < .15:
            if op == "stop": w.loose["停下卡在路上"] = k["born"] - 1
            w.transit.append(((op, n), k)); return
        w.send(op, n, k)
        while w.transit and r.random() < .7: w.arrive(r.randrange(len(w.transit)))
    def arrive(w, i):
        """晚到的。客户端已经往下走了，那条钩子就不会还在等。"""
        (op, n), k = w.transit.pop(i)
        if op == "start" and (not w.busy or (n, k["sid"], k["seat"]) != (w.turn, w.sid, w.seat)):
            k["alive"] = False
            if "id" not in k and not k.get("lack"): w.loose["开始的钩子迟到，它那一轮早停了"] = w.j.now()
        w.send(op, n, k)
    def unclear(w, file): return w.far and "more" * w.far in "".join(w.wrote.get(file, []))      # 里面有一段长到翻够了上限还碰不到哪一轮的
    def send(w, op, n, k):
        if op == "start" and not k["alive"] and not k.get("lack"): w.waited[k["born"]] = k["path"]
        if op == "start" and not k["alive"] and w.unclear(k["path"]): w.maybe.add(k["born"])
        if op == "session" and k.get("src") in ("resume", "compact") and not k.get("lack") and w.unclear(k["path"]): w.maybe.add(k["born"])     # 往回看一遍，翻够了还没碰到是哪一轮
        if op == "start" and w.typed and k["born"] == w.typed["born"] and not k.get("lack"): w.typed["got"] = True; w.told = w.told or w.typed["left"]
        if op != "stop" and not k.get("lack"): w.met.add(k["sid"])
        if op == "stop" and not k.get("lack") and k["seat"] == w.seat and k["sid"] in w.met and not w.away: w.loose = {a: b for a, b in w.loose.items() if b > k["born"] or "停下卡" in a or "换过内容" in a and w.j.odd}      # 还停在换内容上：往后写的行照样会跳过去
        if op == "stop" and k.get("quota"): w.money.append((k["born"], "停下"))
        if op == "start" and n == w.turn and k["sid"] == w.sid and k["seat"] == w.seat: w.told = True; w.known = w.seat, w.sid, n; w.clean = w.clean or not k.get("lack") and k["alive"]
        if op == "session" and k.get("src") == "compact" and not k.get("lack") and w.busy and k["sid"] == w.sid and k["seat"] == w.seat and not w.lag: w.told = True      # 只有干到一半会压缩：这一条就是它在忙的凭据
        if w.away: w.j.post(op, n, now=False, **k); "id" in k or w.queued.add(k["born"])
        else: w.dark and "id" not in k and w.queued.add(k["born"]); w.guard(lambda: w.j.post(op, n, **k), "收钩子")
        if "rough" in w.flags and "id" not in k and op != "session" and w.r.random() < .15: w.transit.append(((op, n), dict(k, id="m%d" % w.j.posted, alive=False)))     # 原件没删成，过一阵又看见它

    def step(w):
        w.act()
        # 好的开始收到了、它还在忙，就得显示在忙：不等到真的放行才喊
        if w.busy and w.clean and not (w.away or w.dark or w.fog or w.transit or w.j.done):
            w.hits["真忙着，看它说不说在忙"] += 1
            for x in list(w.scene) + ["在别处写过的会话"] * (w.sid in w.roamed): w.hits["看它说不说在忙，" + x] += 1
            if w.j.session != "busy": raise Hit("真忙着，说成 " + w.j.session)
            if w.j.turn != (w.sid, w.turn): raise Hit("在忙，认错了轮")
    def act(w):
        if w.slowkeys and w.r.random() < .5: w.knock()
        j, r, F = w.j, w.r, w.flags; kind = j.wait and j.wait[0]
        c = ["look"] * 2 + ["tick", "away"] + ["check"] * 5 * j.checking + ["merge", "merge", "rework", "ack"] * (5 if w.lag and w.late else 1) * (kind == "deliver") + ["unstick"] * 3 * (kind in ("stuck", "dispute")) + ["reply"] * 3 * (kind == "appeal") + ["freed"] * 5 * j.quota + ["out"] * ("resume" in F and r.random() < .2)
        if r.random() < .25: w.elapse(r.choice(PACE))
        if j.done: return
        kind = j.wait and j.wait[0]
        if w.busy: c += ["end"] * 5 + ["esc", "again", "code", "code", "compact", "over", "jot"]     # 宽限到不到期，不看它忙不忙
        else: c += ["begin"] * 6 + ["clear", "back"] + ["auto"] * ("chat" in F) + ["back"] * 3 * bool(w.far) + ["over"] * 2 + ["drift"]
        if "resume" in F: c += ["pause", "resume"]
        elif j.paused: c += ["resume"] * 3
        if "rough" in F: c += ["strange"] + ["crash"] * (r.random() < .4) + ["reborn"] * (r.random() < .5) + ["reboot"] * (r.random() < .25 and not w.dark) + ["undo"] * (not w.busy)
        if "blind" in F: c += ["blind"]
        if "swap" in F and not w.dark: c += ["swap"] * (r.random() < .5)
        if w.torn: c += ["mend"] * 2
        if kind == "question": c += ["answer"] * 3
        e = r.choice(c); w.trail.append(e)
        note = lambda *a: w.trail.append("".join(map(str, a)))
        if (w.lag or w.tail) and r.random() < (.2 if w.late else .6): w.flush(); w.late = False
        here = not w.away
        if e == "look": here and w.guard(j.look, e); w.fog = w.dark
        elif e == "tick":
            secs = r.choice(PACE); note(secs); w.elapse(secs)
        elif e == "drift": w.edit()                     # 闲着的时候代码变了：你自己改的，或者它留在后台的命令写的
        elif e == "away":
            w.away = here; j.gone(here)
            if not w.away: w.guard(j.look, "回来")
        elif e == "begin":
            tail, w.tail = w.tail, []; w.flush(); first = r.random() < .2          # 换了会话，要等说了第一句，会话消息才来：两条钩子几乎同时起来，那一行可能落在它们前面、中间、后面
            w.tail = tail                               # 上一轮的结尾行会晚到这一轮的开始钩子以后（9.13，最多 73 毫秒）
            if first or r.random() < .7: w.ends()
            if first: src = w.move(r.random() < .5)
            w.ids[w.sid] += 1; w.turn = n = w.ids[w.sid]; w.ever[w.sid] = max(n, w.ever.get(w.sid, 0))
            lack = r.choice(["", "", "", "", "", "prompt", "turn", "session", "path", "size", "born", "boot"]); alive = r.random() < (.3 if w.away or w.far else .8)
            w.lag = w.file(), "start", n, j.letter() if r.random() < .7 else None; kn = w.lag[3]; w.owe(False); w.typed = None
            w.late = not alive and not lack              # 等满走了，记录又还没写：你这时按的合并、返工会先留着
            w.vague = False
            note(w.sid, "#", n, "缺" + lack if lack else "", "" if alive else "已退"); w.busy, w.mid, w.told, w.clean, w.peek = True, set(), False, False, False
            w.scene = {"开始等满走了"} if w.late else set(); born, gen, seat, sid, path = {}, w.gen, w.seat, w.sid, w.file()
            # 大写：起来、写下；小写：送到。会话消息一向先起来、先送到；flip 不管这一条
            todo = [x for x in "SLHsh" if first or x not in "Ss"]
            if r.random() < (.8 if w.far else .4) and not first: todo.remove("L")
            while todo:
                x = r.choice([x for x in todo if not (x.islower() and x.upper() in todo) and not ("flip" not in F and x in "Hh" and {"S", "s"} & set(todo))]); todo.remove(x); first and note(x)
                if x in "HS":
                    born[x] = dict(born=j.now(), length=j.length(path)); w.vague = w.vague or x == "H" and not w.lag      # 行先写、钩子后起来：和“又来一句”长得一样
                    if x == "S" and "H" in born: w.scene.add("开始那条先起来"); "L" not in todo and born["H"]["length"] < born["S"]["length"] and w.scene.add("行夹在中间")
                elif x == "L": w.lag and w.gen == gen and w.flush(); r.random() < .5 and not w.away and w.guard(j.look, "look")
                elif x == "s": w.gen == gen and w.post("session", src=src, lack=r.choice(["", "", "", "path", "size"]), **born["S"])
                elif w.gen != gen: w.send("start", n, dict(born["H"], sid=sid, seat=seat, path=path, lack=lack, alive=False))     # 会话那条一到，裁判就换了一代客户端：这一句是旧客户端说的，不算到新的头上
                else:
                    if not lack and not alive and "expired" not in F: w.flush()
                    w.post("start", n, lack=lack, alive=alive, knock=kn, **born["H"])
        elif e == "blind": w.dark = not w.dark; w.fog = True; j.blind()
        elif e == "reborn" and here: w.guard(lambda: j.reborn(r.random() < .7), e)
        elif e == "undo": w.flush(); w.paths[w.sid] = w.file() + "'"          # 撤回一轮：接着写另一份记录，旧的内容不带过去；下一句话的钩子才报
        elif e == "mend": w.mend()
        elif e == "answer" and here:
            how = r.choice(["ok", "ok", "hold"]); note(how)
            def ans():
                at = j.now(); said = j.answer(how); how == "hold" and w.keys.append((at, True, said))
            w.guard(ans, e)
        elif e == "auto": w.flush(); w.typed = dict(born=0, got=False, left=False); w.alone(note); w.lag = w.file(), "start", w.turn, None; w.owe(True); w.late = True      # 后台的活做完，客户端自己开一轮，不响开始的钩子（9.4）
        elif e == "again":                              # 你又打了一句：并进这一轮，或者等这一轮停下再单开一轮
            lack = r.choice(["", "", "prompt", "turn"]); note(lack); born = j.now(); w.vague = True
            if w.typed and not w.typed["left"] and not lack and "chat" in F: w.extra += 1; note("又排一句")
            elif r.random() < .5: w.flush(); w.typed = dict(born=born, got=False, left=False); w.extra = 0; note("等停下再说")
            w.post("start", w.turn, lack=lack, alive=True, born=born)
        elif e == "code":
            w.edit()
            if w.far: w.flush(); [w.write("more") for _ in range(r.randint(0, 4))]
        elif e == "jot": w.jot(note)
        elif e == "compact": w.flush(); w.post("session", src="compact", lack=r.choice(["", "path"]))
        elif e in ("end", "esc"):
            w.flush(); n, file, gen = w.turn, w.file(), w.gen; how = r.choice(["good"] * 3 + ["bad", "lost"]) if e == "end" else "lost"; wrote = r.random() < .8
            w.edit(); vague = w.vague
            if j.mailed and r.random() < .7: j.receipt()
            w.busy = w.booted = False; note(w.sid, "#", n, how, "" if wrote else "记录没写结束"); after = False
            if e == "esc": w.typed, w.extra = None, 0       # 按 Esc：打了还没送进去的退回输入框
            elif w.typed and w.typed["left"]:
                w.typed = dict(born=0, got=True, left=False) if w.extra else None; w.extra = max(0, w.extra - 1)
            if not w.typed and e == "end" and how == "good" and r.random() < (.5 if "chat" in F else .15): after = True; w.typed = dict(born=0, got=False, left=False)
            if w.typed and not after: w.alone(note)
            if how != "lost": w.post("stop", n, lack="turn" if how == "bad" else "", quota=r.random() < .05)
            if after and w.gen == gen and w.typed:       # 停下的钩子还没退你又打了一句：开始的钩子马上响，报的还是刚停的这一轮
                w.typed["born"] = at = j.now(); w.alone(note); w.post("start", n, alive=True, born=at)
            if "ask" in F and r.random() < .3: w.jot(note)
            if wrote and e == "esc": w.write("end", n, "interrupted", file)
            elif wrote: w.tail.append((file, n, "done")); w.owe(True); w.late = True; w.gen != gen and w.ends()       # 停下那条一到就可能换一代：结束还是写在它自己那份里
            if how != "good" and not wrote: w.loose["停下没来或者坏了，记录里也没写结束"] = j.now()
            elif how != "good" and e == "end" and vague: w.loose["停下没来或者坏了，只有结尾行，中间又来过一句"] = j.now()
            if how != "good" and (not wrote or file in w.dirty) and w.gen == gen: w.untold.add((w.sid, n))
            if w.busy and w.gen == gen: w.lag = file, "start", w.turn, None; w.owe(True); w.late = True
        elif e in ("clear", "back"):
            src = w.move(e == "back"); lack = r.choice(["", "", "path"]); note(w.sid, lack); w.post("session", src=src, lack=lack)
        elif e == "over" and here: w.flush(); w.guard(j.look, e); w.guard(j.over, e)
        elif e == "check" and here:
            w.elapse(r.choice([0, 0, .3, 3, 30]))        # 检查自己要跑一阵
            if not j.checking: return
            how = r.choice(["fail", "fail", "pass", "pass"] + ["say"] * 2 * ("ask" in F)); note(how); go = lambda j: j.check(how == "fail", how == "say"); w.guard(lambda: go(j), e, redo=go)
        elif e in ("merge", "rework", "ack") and j.wait:
            w.elapse(r.choice([0, 0, 0, 1, 10, 100]))    # 人看一阵再按
            if not j.done and j.wait and j.wait[0] == "deliver": w.page(e)
        elif e == "unstick" and here: how = r.choice(["dev", "review"] if kind == "dispute" else ["keep", "fresh"]); w.fresh = w.fresh or w.dark and how == "fresh"; note(how); w.guard(lambda: j.unstick(how), e, how == "fresh")
        elif e == "reply" and here: w.guard(lambda: j.reply(r.random() < .6), e)
        elif e in ("freed", "out"): w.cash(e == "out")
        elif e == "pause": at = j.now(); w.key(at, True, lambda: j.pause(at))
        elif e == "swap" and not w.away: w.swap(note)
        elif e == "resume":
            if j.asked and w.busy: return               # 话里写着：在忙就等它停
            w.press()
        elif e == "strange" and here:
            at, out = j.now(), r.random() < .2; out and w.money.append((at, "停下")); w.guard(lambda: j.post("stop", r.randint(1, 9), sid="x%d" % r.randint(1, 3), born=at, length=0, quota=out), e)
        elif e == "reboot":                             # 电脑重启：钟从头走，等着的钩子、客户端、裁判都没了；收件夹里的还在
            w.flush(); w.transit = [(a, dict(k, alive=False)) for a, k in w.transit]
            if w.away: w.away = False; j.gone(False)
            w.last = j.gen, j.launch; w.guard(j.reboot, e, True); w.back(note); w.booted = True
        elif e == "crash" and here:                     # 客户端没了，裁判核实以后再开一格，接回它记得的那个会话
            w.flush(); w.last = j.gen, j.launch; w.guard(j.exited, e, True)
            if w.dark: w.busy = w.dark = False; j.blind(); w.guard(j.look, e, True); note("查得出了")      # 查不出文件身份的那一眼不换代
            w.back(note)
    def back(w, note):
            j, r, old = w.j, w.r, w.last
            attempts = 0
            while (j.gen, j.launch) == old and not j.done:
                if attempts == 5:
                    raise Hit("拦着：客户端没了，按了五次继续还是没重开")
                attempts += 1
                w.busy = False
                note("没重开，按继续")
                if w.torn: w.mend()
                # 前几次可以还在路上。最后一次要送到，检查的是程序收到以后有没有重开。
                waiting = len(w.slowkeys)
                w.press()
                if attempts == 5 and len(w.slowkeys) > waiting:
                    w.knock(-1)
                w.guard(j.tick, "tick", True)
            w.calm(); w.gen = j.gen; w.seat = j.gen, j.launch
            w.sid = j.sid; w.known = None; w.ids = {w.sid: max(0, w.ever.get(w.sid, 0) - r.choice([0, 0, 1, 2]))}; j.moved(w.sid)     # 新的一代可能从头数，用上一代用过的号
            if r.random() < .5: note("报续接"); w.post("session", src="resume")
    def alone(w, note):
        """排着的那一句自己另开了一轮：没有开始的钩子，那一行过一会儿才写。"""
        w.vague = False; w.ids[w.sid] += 1; w.turn = n = w.ids[w.sid]; w.ever[w.sid] = max(n, w.ever.get(w.sid, 0)); note("又一句，自己开了#", n)
        w.busy, w.mid, w.clean, w.peek, w.scene, w.told = True, set(), False, False, {"没有自己的开始"}, w.typed["got"]; w.typed["left"] = True
    def cash(w, on):
        """你说额度用完了、恢复了。这一下也会晚到。"""
        at = w.j.now()
        def go(): w.hits["额度：后说的先到，早说的后到"] += any(x[0] > at for x in w.money); w.money.append((at, "用完" if on else "恢复")); w.j.money(on, at)
        w.slowkeys.append((at, go))
        if not ("resume" in w.flags and w.r.random() < .2): w.knock(-1)
    def key(w, at, stop, f):
        """按一下暂停、继续。命令也会被卡住，晚一阵才送到。"""
        def go(): late = any(k[0] > at for k in w.keys); w.hits["后按的先到，早按的后到"] += late; w.keys.append((at, stop, None)); f()
        w.slowkeys.append((at, go))
        if not ("resume" in w.flags and w.r.random() < .2): w.knock(-1)
    def knock(w, i=0): _, f, whole = (*w.slowkeys.pop(i), None)[:3]; whole() if whole else w.guard(f, "按键")
    def swap(w, note):
        """正读着的那份记录整份换了内容：里面有些什么都说不准，可能还有没写结束的一轮；正干着的这一轮，写没写在里面也说不准。看过三眼停下来，等你按继续。"""
        w.flush(); w.guard(w.j.look, "look"); r, file, wrote, lines = w.r, w.file(), w.busy, []
        if not w.wrote.get(file) or w.j.reading != file: return note("裁判还没在读它")
        for n in range(1, r.randint(1, 4)): lines.append(["start", n + 20, None]); r.random() < .6 and lines.append(["end", n + 20, "done"])
        if wrote and r.random() < .7: lines.append(["start", w.turn, None])
        w.wrote[file] = [l[0] for l in lines]; w.dirty.add(file); w.loose["记录换过内容，停着的那一阵写的行跳过去了"] = w.j.now(); note(len(lines), "行")
        w.busy and w.scene.add("记录换过内容"); w.guard(lambda: w.j.rewrite(file, lines), "swap"); w.guard(w.j.look, "swap")
        if w.j.odd: w.oddat = w.j.now()                       # 停着的时候又换一回，也从这一回算
    def jot(w, note):
        """干活中间（或者刚停下）写下的：回执、问题、申诉。"""
        j, r = w.j, w.r; what = r.choice(["receipt"] + ["question", "question", "dispute"] * ("ask" in w.flags)); note("写", what)
        if what == "receipt": j.mailed and j.receipt()
        elif what == "dispute": j.opens and j.dispute()
        else: w.torn = r.random() < .2; text = "题%d@%d" % (len(w.trail), w.seat[1]); w.quest = None if w.torn else (text, j.contract, j.wait); w.busy and w.mid.add(text); j.question(w.torn, text)
    def mend(w): w.torn = False; w.quest = None; w.j.mend() if w.away else w.guard(w.j.mend, "mend")
    def page(w, e):
        """在交付页上按一下。裁判不在、这一眼看不清、有一轮还没写进记录，就先留着。"""
        if e == "ack" and not w.j.reworks: return
        at, page = w.j.now(), w.j.wait
        def go():
            if e != "ack" and page == w.j.wait: late = any(x[0] > at for x in w.asks); w.hits["合并、返工：后按的先到，早按的后到"] += late; w.asks.append((at, e))
            return w.j.act(e, at, page) if w.away else w.guard(lambda: w.j.act(e, at, page), e, redo=page == w.j.wait and (lambda j: j.act(e, at, page)))
        if "resume" in w.flags and w.r.random() < .2: w.slowkeys.append((at, None, go)); return      # 这一下卡住了，晚一阵才送到
        return go()
    def move(w, back):
        old = [s for s in w.ids if s != w.sid]
        if back and old:
            w.sid = w.r.choice(old)
            if w.r.random() < (.7 if w.far else .4):    # 这个会话离开以后在别处用过，写了一轮，不一定写了结束：都是历史
                n = w.ids[w.sid] = w.ids[w.sid] + 1; w.ever[w.sid] = max(n, w.ever.get(w.sid, 0)); w.write("start", n); [w.write("more") for _ in range(w.r.randint(0, 6) if w.far else 0)]
                if w.r.random() < (.2 if w.far else .4): w.write("end", n, "done")
                else: w.astray.add((w.sid, n)); w.others.add((w.sid, n)); w.loose["别处写了没结束的一轮"] = w.j.now()
                w.trail.append("别处写过#%d" % n); w.roamed.add(w.sid)
            return "resume"
        w.most += 1; w.sid = "s%d" % w.most; w.ids[w.sid] = w.ever[w.sid] = 0; return "clear"
    def press(w):
        j = w.j; at, seen, gone = j.now(), j.seen if j.asked else [], (set(), set())
        if j.asked:
            fresh = lambda b: b > w.looked or b in w.queued or b in [k["born"] for _, k in w.transit if "id" not in k]       # 裁判还没看过的，你也没看过
            gone = {b for b in w.owed if not fresh(b)}, {b for b in w.maybe if not fresh(b)}
        def go():
            early = w.odd and at < w.oddat
            if j.asked and not (w.away or w.dark): w.answered |= set(seen); w.loose = {"你按了继续，那一轮开始的那一行这才读到，还是没有结束": w.j.now()} if w.untold else {}
            w.owed = {b: 1 for b in w.owed if b not in gone[0]}; w.maybe -= gone[1]; j.resume(seen, at)
            if not (w.away or w.dark):
                if w.odd and not early and w.unclear(j.reading): w.maybe |= {b for b, file in w.waited.items() if file == j.reading}      # 改从末尾读：还没着落的那几条，这时才往回翻
                j.look(); w.hits["停在记录换了内容上，早按的继续才到"] += early
                if early and not j.odd: raise Hit("没看过记录换了内容，早按的继续就当你看过了")
                if not j.odd: w.dirty.discard(j.reading)         # 还停着：这一眼才看见记录变了，或者按得太早，都不算你看过
        w.key(at, False, go)

    def speak(w, knock=None):
        """规规矩矩的一轮：钩子、记录都好，写回执，停下。"""
        w.ids[w.sid] += 1; w.turn = n = w.ids[w.sid]; w.write("start", n, knock); w.busy = True; w.mid = set(); w.typed = None; w.scene = set()
        w.post("start", n, alive=True, knock=knock); w.edit()
        if knock: w.j.receipt()
        w.close(n)
    def close(w, n): file = w.file(); w.busy = False; w.post("stop", n); w.write("end", n, "done", file); w.untold.discard((w.sid, n))
    def settle(w):
        """收场：把手上的收拾好，往后当个规矩的客户端，一路走到合并。中间只该为写明的那几样停下来问。"""
        j = w.j; w.flags = set()
        if w.dark: w.dark = False; j.blind(); w.away or w.guard(j.look, "查得出了")      # 排着的那几下继续，这一眼才办
        w.fog = False
        if w.away: w.away = False; j.gone(False); w.guard(j.look, "回来")
        if w.torn: w.mend()
        while w.slowkeys: w.knock()
        while w.transit: w.arrive(0)
        w.flush()
        if j.done: return "半路上就合并了"
        if w.busy: w.close(w.turn)
        w.guard(j.tick, "收场"); w.guard(j.over, "收场"); w.guard(j.tick, "收场"); why = []
        for _ in range(300):
            kind = j.wait and j.wait[0]
            if j.done: break
            if j.asked:
                if not w.owed and not w.maybe and not w.loose: raise Hit("拦着：没有坏开始，却停着问人")
                why.append("坏开始来过，问了一次" if w.owed else "记录太长，看不清那一轮在不在，问了一次" if w.maybe else "结束的凭据凑不齐，问了一次"); w.hits["停下来问：看不清那一轮在不在"] += not w.owed and bool(w.maybe); w.press()
                if j.asked: raise Hit("拦着：问过了、按了继续，还停着问人")
                w.guard(j.tick, "收场")         # 停着的时候不读记录，没着落的那一秒从按了继续才数起
            elif j.paused: w.press(); w.guard(j.tick, "收场")
            elif j.quota: w.cash(False)
            elif j.session == "grace":
                w.guard(j.over, "收场")
                if j.session == "grace": raise Hit("拦着：等够了，还说刚停下")
            elif j.session != "idle":
                if j.session == "busy" and j.turn in w.others and j.hint: why.append("别处写了没结束的一轮，记录换内容时正当着手上的：一直算忙，挂着提醒，再说一句就好"); w.speak(); continue
                if not (j.session == "busy" and j.turn in w.untold | w.astray): raise Hit("拦着：真闲着，说成 %s" % j.session)
                why.append("停下没来或者坏了，记录里也没写结束：一直算忙，再说一句就好" if j.turn in w.untold else "别处写了没结束的一轮，接回来那条又坏了：一直算忙，再说一句就好"); w.speak()
            elif kind == "deliver":
                w.hits["收场走到交付页，按了合并"] += 1; w.final = j.wait
                if j.reworks: w.page("ack")
                did = w.page("merge")
                for _ in range(12):
                    if j.done or j.asked: break
                    w.guard(j.tick, "收场")               # 先留着，等安静满
                if (did or j.done) and w.owed: raise Hit("漏问：坏开始来过，没问就收了")
                if not j.done and not j.asked: raise Hit("拦着：没来由地不收")
            elif kind == "question": w.guard(lambda: j.answer("ok") and None, "answer")
            elif kind == "appeal": w.guard(lambda: j.reply(True), "reply")
            elif kind: w.guard(lambda: j.unstick("dev" if kind == "dispute" else "keep"), "unstick")
            elif j.checking: w.guard(lambda: j.check(False), "check")
            elif j.letter(): w.speak(j.letter())
            else: w.guard(j.tick, "收场")
        else: raise Hit("拦着：走不到合并，停在 %s" % (j.wait or j.session,))
        if w.quest and w.quest[0].endswith("@%d" % j.launch):
            w.hits["收场时，这个启动号写过题"] += 1
            if w.quest[0] not in w.saw and w.quest[1] == j.contract:
                if w.quest[2] != w.final: raise Hit("写了的题没摆出来过")
                why.append("交付页摆着的时候写的题：在等你，先不读，你直接合并就没提过")
        return "合并了" + "".join("；" + x for x in sorted(set(why)))


def play(model, seed, flags):
    r = random.Random(seed); j = JUDGE(model, r.choice(["page", "page", "fail", "new"])); w = Client(j, r, flags)
    try:
        if w.far: j.limit("s1", w.far)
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
        e = r.choice(["end"] * 5 + ["esc", "again", "compact"] if busy else ["begin"] * 6 + ["clear", "back", "back", "press", "pause", "contract", "freed"])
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
        elif e in ("press", "pause", "contract", "freed"): clock += 1; acted = True; ev.append((e, clock))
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
            if x[0] == "post": batch.append((j.put, (x[1], x[2], dict(x[3], length=j.length(x[3]["sid"]), **({"knock": kn if x[3]["knock"] else None} if "knock" in x[3] else {})))))
            elif x[0] == "line": j.line(x[1], x[2], x[3], (kn if x[4] else None) if x[2] == "start" else x[4])
            else: batch.append((j.human, x))
            if n not in glued and cut(): flush()
        flush(); return j.state()
    a, b = go(lambda: True, lambda x: None), go(lambda: r.random() < .25, r.shuffle)
    if any(x[0] == "pause" for x in ev): del a["信"]     # 暂停不排队，看见就办：早办了，还没收到的信就作废了，和当场办的不一样是应当的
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
def _owed(j):
    """安静满了，结束的凭据还是凑不齐：没放，停着问了；你看过、按了继续。答的是问没问、按完还问不问。"""
    before = j.launch, j.acts; j.calm(); was = j.asked and (j.launch, j.acts) == before; j.resume(j.seen); j.look(); return was, j.asked


def _late_resume(model):
    # 退出或重启时正停着。前四次继续都在路上，第五次也可能被延迟。
    flags = set("resume,expired,rough,flip,ask,long,swap,chat".split(","))
    for seed in (1377, 1943):
        _, _, hit = play(model, seed, flags)
        yield "迟到的继续，种子 %d" % seed, hit, None


def _lastkey(model):
    for what, keys, want in (("继续、暂停", "rp", True), ("暂停、继续", "pr", False), ("暂停、继续、暂停", "prp", True)):
        j = _begin(model); j.gone(True)
        for key in keys: j.pause() if key == "p" else j.resume([])
        j.gone(False); j.look(); yield "裁判回来一批办：" + what, j.paused, want
def _flip(model):
    j = _begin(model); j.line("s2", "start", 8, None); early, late = j.now(), j.now(); w = j.length("s2")
    _say(j, "session", sid="s2", src="resume", born=late, length=w, now=True); _say(j, "start", 8, sid="s2", born=early, length=w, now=True)
    yield "开始先起来、后送到：在忙", _busy(j), ("busy", ("s2", 8)); yield "合并不收", j.act("merge"), False
    j = _begin(model); j.line("s2", "start", 8, None); early, late = j.now(), j.now(); w = j.length("s2"); _say(j, "start", 8, sid="s2", born=early, length=w, alive=False, now=True); _say(j, "session", sid="s2", src="resume", born=late, length=w, now=True)
    yield "开始等满走了，接回来那条晚半拍才到：还在忙", _busy(j), ("busy", ("s2", 8)); yield "合并还是不收", j.act("merge"), False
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
def _pending_copy(model):
    # 同一份开始在收件前又出现。副本没有等待的进程，原件仍然在等。
    j = _begin(model)
    m = dict(born=j.now(), length=j.length("s1"), id="pending")
    j.gone(True)
    _say(j, "start", 6, alive=True, **m)
    _say(j, "start", 6, alive=False, **m)
    j.gone(False)
    j.look()
    yield "同一条开始还在等，重投不能让它变成已退出", _busy(j), ("busy", ("s1", 6))
    _, _, hit = play(model, 1883, {"long", "expired", "rough"})
    yield "离开期间回到原会话，种子 1883", hit, None


def _damaged_path(model):
    j = _begin(model)
    j.rewrite("s1", [])
    j.look()
    path = "s1'"
    j.line(path, "start", 5, None)
    j.line(path, "end", 5, "interrupted")
    _say(j, "start", 6, path=path, now=True)
    busy = ("busy", ("s1", 6))
    yield "旧记录变短，先读新记录里已经停的上一轮", (_busy(j), j.reading, j.odd, j.act("merge")), (busy, path, True, False)
    j.reborn(True)
    j.look()
    yield "重启仍暂停，不丢手上的一轮", (_busy(j), j.paused), (busy, True)
    j.resume([])
    j.look()
    yield "继续后新的一轮还没结束", (_busy(j), j.paused), (busy, False)
    _, _, hit = play(model, 667, {"resume", "rough", "flip", "swap"})
    yield "换路径时上一条开始没带问题，种子 667", hit, None


def _paused_action(model):
    for action in ("merge", "rework", "ack"):
        j = _begin(model)
        if action == "ack":
            j.act("rework")
            j.look()
            _round(j, 2)
        j.rewrite("s1", [])
        j.look()
        _say(j, "start", 6, path="s1'", alive=False, now=True)
        yield "记录变短停着，不把%s留到继续以后" % action, (j.paused, j.act(action), j.done), (True, False, False)


def _released(model):
    j = _begin(model); m = dict(born=j.now(), length=j.length("s1"), alive=False, id="same"); _say(j, "start", 5, now=True, **m); j.tick(); yield "没影：问人", (j.act("merge"),) + _owed(j), (None, True, False)
    _say(j, "start", 5, now=True, **m); yield "放掉了、你也看过了，原件又收到：不重新等，也不算动静", j.act("merge"), True
def _exitlast(model):
    j = _begin(model); j.gone(True); _say(j, "start", 5); _say(j, "stop", 5, quota=True); j.gone(False); j.exited(); yield "客户端退了：它留下的话先收完，额度记上", j.quota, True
def _keepreq(model):
    for wrote in (False, True):
        j = _begin(model); _say(j, "start", 5, alive=False, now=True); j.act("merge"); yield "先留着，记录=%s" % wrote, (j.done, j.paused), (False, False)
        if wrote: j.line("s1", "start", 5, None)
        j.tick(); j.calm(); yield "安静满了：有就在忙，没有就问人，都不办，记录=%s" % wrote, (j.done, j.session, j.asked), (False, "busy" if wrote else "idle", not wrote)
def _compact(model):
    j = _begin(model); early, late = j.now(), j.now(); _say(j, "session", sid="s2", src="compact", born=late, now=True); _say(j, "start", 2, sid="s2", born=early, now=True)
    yield "压缩先到、同一轮的开始后到：在忙", _busy(j), ("busy", ("s2", 2))
def _older(model):
    j = _begin(model); early = j.now(); _say(j, "start", 8, now=True); _say(j, "start", 7, born=early, now=True); _say(j, "stop", 7, now=True); yield "早生的后到，第 8 轮还是第 8 轮", _busy(j), ("busy", ("s1", 8)); yield "合并不收", j.act("merge"), False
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
def _asks(model):
    for away in (False, True):
        for keys, want in ((("merge", "rework"), (False, 1)), (("rework", "merge"), (True, 0))):
            j = _begin(model)
            if away: j.gone(True)
            else: _say(j, "start", 5, now=True); j.line("s1", "start", 5, None); _say(j, "stop", 5, now=True); j.line("s1", "end", 5, "done"); j.look()
            for k in keys: j.act(k)
            if away: j.gone(False); j.look()
            else: yield "先都留着", (j.done, j.reworks), (False, 0)
            j.tick(); j.calm(); yield "%s，先按 %s 后按 %s：只办后按的" % (("裁判不在" if away else "刚停下、还没安静满",) + keys), (j.done, j.reworks), want
    j = _begin(model); _say(j, "start", 6, now=True); _say(j, "stop", 6, now=True); page, early = j.wait, j.now(); j.act("rework"); j.act("merge", early, page); j.tick(); j.calm(); yield "先按合并、后按返工，返工先到，都留着：办返工", (j.done, j.reworks), (False, 1)
    j = _begin(model); _say(j, "start", 6, now=True); page, early = j.wait, j.now(); yield "在忙，返工没收下", j.act("rework"), False; _say(j, "stop", 6, now=True); yield "更早按的合并这时才到：后按的早答过了，不办", (j.act("merge", early, page), j.done), (False, False); j.calm(); yield "现在再按合并：收", j.act("merge"), True
def _hold(model):
    for tail in (False, True):
        j = _begin(model, "new"); j.question(False, "题1@1"); j.look(); yield "摆成了：题", j.shown, "题1@1"
        j.gone(True); said = j.answer("hold"); j.resume([])
        if tail: _say(j, "session", src="compact")
        j.gone(False); j.look(); yield "先停下、继续，后面又来消息=%s：收下了，不停着" % tail, (said(), j.paused), (True, False)
    j = _begin(model, "new"); j.question(False, "题1@1"); j.look(); j.gone(True); j.answer("ok"); said = j.answer("hold"); j.gone(False); j.look(); yield "题已经答完了，又按先停下：没收下，不停", (said(), j.paused), (False, False)
    j = _begin(model, "new"); j.question(False, "题1@1"); j.look(); said = j.answer("hold"); yield "只按先停下：停着", (said(), j.paused), (True, True)
def _halfbeat(model):
    j = _begin(model); j.line("s2", "start", 8, None); start, back = j.now(), j.now(); _say(j, "session", sid="s2", src="clear", born=back, length=0, now=True); j.tick(); yield "切过去，那一行先读到：在忙", _busy(j), ("busy", ("s2", 8))
    _say(j, "start", 8, sid="s2", born=start, length=0, now=True); _say(j, "session", sid="s2", src="resume", now=True); yield "它的开始比切换早半拍起来、后到：也是钩子报过的。会话消息再来一条，不结它", _busy(j), ("busy", ("s2", 8))
    j = _begin(model); start = j.now(); j.line("s2", "start", 8, None); _say(j, "session", sid="s2", src="resume", now=True); _say(j, "start", 8, sid="s2", alive=False, born=start, length=0, now=True); j.tick(); yield "早半拍起来的开始等满走了，那一行写在切换以前：从切换那里往回翻得到，在忙", (j.act("merge"), _busy(j)), (False, ("busy", ("s2", 8)))
    j = _begin(model); start, seen = j.now(), j.length("s1"); [j.line("s1", *l) for l in (("start", 7, None), ("end", 7, "done"))]; _say(j, "session", src="resume", now=True); _say(j, "start", 7, alive=False, born=start, length=seen, now=True); yield "接回来以前早做完的一轮，它的开始才到：不翻出来", _busy(j), ("idle", None)
    j.tick(); j.calm(); yield "过了一眼，又安静满了，合并就收", j.act("merge"), True
def _elsewhere(model):
    for bad in ("", "path"):
        j = _begin(model); _say(j, "session", sid="s2", src="clear", lack=bad, now=True); j.line("s1", "start", 7, None); _say(j, "session", src="resume", now=True); j.look()
        yield "切走那条%s，别处在 s1 写了没结束的一轮，再接回来：是历史" % ("坏了" if bad else "是好的"), (j.sid, j.session), ("s1", "idle")
def _far(model):
    for more, want in ((2, (False, False, False)), (4, (False, True, True))):
        j = _begin(model); j.line("s2", "start", 7, None); [j.line("s2", "more", None, None) for _ in range(more)]; j.limit("s2", 3)
        if more == 2: j.line("s2", "end", 7, "done")
        _say(j, "session", sid="s2", src="resume", now=True); _say(j, "start", 8, sid="s2", alive=False, now=True); j.act("merge"); got = j.done, j.asked, j.paused
        yield "往回最多翻 3 行，%s" % ("碰到了结束：记录里没有它，先留着" if more == 2 else "全是没写轮号的行：看不清，停下问人"), got, want
        if j.asked: j.resume(j.seen); j.look(); j.calm(); yield "你看过，再按就办", j.act("merge"), True
        else: j.tick(); yield "安静满了，那一轮还是没影：不办，问人", _owed(j) + (j.done,), (True, False, False)
    j = _begin(model); j.line("s2", "start", 8, None); [j.line("s2", "more", None, None) for _ in range(2)]; j.limit("s2", 3); _say(j, "session", sid="s2", src="resume", now=True); _say(j, "start", 8, sid="s2", alive=False, now=True); yield "翻得到它自己的开始：在忙", _busy(j), ("busy", ("s2", 8))
def _nosize(model):
    j = _begin(model); j.line("s2", "start", 7, None); _say(j, "session", sid="s2", src="resume", lack="size", now=True); yield "会话消息没带长度：等于没来", (j.sid, j.session), ("s1", "idle")
    _say(j, "start", 8, sid="s2", lack="size", now=True); yield "开始没带长度：合并先问人", (j.act("merge"), j.asked), (False, True)
def _sleep(model):
    j = _begin(model); _say(j, "start", 5, alive=False, now=True); j.act("merge"); j.sleep(); yield "合着盖子一小时，打开看一眼：醒着的一秒还没过，留着", (j.done, j.session), (False, "idle")
    j.tick(); yield "又醒着过了一秒：还没安静满", (j.done, j.asked), (False, False); yield "醒着安静满了：不办，问人", _owed(j) + (j.done,), (True, False, False)
    j = _begin(model); _say(j, "start", 5, now=True); j.line("s1", "start", 5, None); _say(j, "stop", 5, now=True); j.line("s1", "end", 5, "done"); j.look(); j.act("merge"); j.sleep(); yield "刚停下就合盖子一小时，打开看一眼：安静不算合着的那一段，留着", (j.done, j.asked), (False, False); j.calm(); yield "醒着满了：办", j.done, True
def _midway(model):
    for kept in (True, False):
        j = _begin(model, "new"); k = j.letter(); _say(j, "start", 1, knock=k, now=True); j.line("s1", "start", 1, k); j.code(); j.receipt(); j.look(); j.reborn(kept); j.look()
        yield "一轮正干着裁判重起，上一眼的样子%s：不看写了一半的" % ("还在" if kept else "取不到"), (j.checking, _busy(j)), (False, ("busy", ("s1", 1)))
        _say(j, "stop", 1, now=True); j.look(); yield "停了：回执认，照查", j.checking, True
    j = _begin(model, "new"); k = j.letter(); _say(j, "start", 1, now=True); j.line("s1", "start", 1, None); j.look(); j.line("s1", "start", 1, k); j.look(); j.code(); j.reborn(False); j.look(); j.receipt(); _say(j, "stop", 1, now=True); j.look()
    yield "敲门只写在记录里，干到一半裁判重起、取不到上一眼：信没作废，停了照查", j.checking, True
def _latemove(model):
    j = _begin(model); early = j.now(); _say(j, "start", 6, now=True); _say(j, "session", sid="s2", src="clear", born=early, now=True); yield "早先的切换迟到：不把人从 s1 带走", (j.sid, _busy(j)), ("s1", ("busy", ("s1", 6))); yield "合并不收", j.act("merge"), False
def _named(model):
    for alive in (False, True):
        j = _begin(model); j.gone(True); _say(j, "session", sid="s2", src="clear"); j.line("s1", "start", 8, None); _say(j, "session", src="resume"); _say(j, "start", 8, alive=alive); j.gone(False); j.look()
        yield "切走又切回，回来那条来的时候第 8 轮已经写下了，钩子还等着=%s：在忙" % alive, (j.sid, _busy(j)), ("s1", ("busy", ("s1", 8))); yield "合并不收", j.act("merge"), False
    j = _begin(model, "new"); k = j.letter(); j.gone(True); _say(j, "session", sid="s2", src="clear"); j.line("s1", "start", 1, k); _say(j, "session", src="resume"); _say(j, "start", 1, knock=k); j.gone(False); j.look(); yield "切走以前不把回来以后的那一轮先读进来：信没算白办一回", (_busy(j), j.state()["信"][2]), (("busy", ("s1", 1)), 0)
def _ownone(model):
    j = _begin(model); [j.line("s2", "start", n, None) for n in (7, 8)]; _say(j, "session", sid="s2", src="resume", now=True); _say(j, "start", 8, sid="s2", alive=False, now=True); yield "分界那里正干着的一轮，钩子等满走了：认", _busy(j), ("busy", ("s2", 8))
    j = _begin(model); j.line("s2", "start", 7, None); _say(j, "session", sid="s2", src="resume", now=True); at, long = j.now(), j.length("s2"); _say(j, "start", 8, sid="s2", now=True); _say(j, "start", 7, sid="s2", born=at, length=long, alive=False, now=True); yield "已经开过第 8 轮，历史第 7 轮的开始才迟到：还在忙第 8 轮", _busy(j), ("busy", ("s2", 8))
def _between(model):
    for batch in (False, True):
        for what in ("崩了接回", "切回来"):
            j = _begin(model); sid = "s1"
            if what == "崩了接回": j.exited()
            else: sid = "s2"; j.line("s2", "start", 7, None); j.line("s2", "end", 7, "done")
            seen, start = j.length(sid), j.now(); j.line(sid, "start", 8, None); after, more = j.now(), j.length(sid); k = dict(sid=sid, now=not batch)
            _say(j, "start", 8, born=start, length=seen, alive=False, **k); _say(j, "session", src="resume", born=after, length=more, **k); _all(j)
            yield "%s：开始等满走了、那一行后写、会话消息最后到，一批办=%s：在忙" % (what, batch), _busy(j), ("busy", (sid, 8)); yield "合并不收", j.act("merge"), False
def _peek(model):
    j = _begin(model); j.exited(); j.line("s1", "start", 8, None); j.look(); yield "接回来，行先读到：在忙", _busy(j), ("busy", ("s1", 8))
    _say(j, "session", src="resume", now=True); j.act("merge"); yield "会话消息到了、开始还没到：合并先留着", j.done, False
    _say(j, "start", 8, now=True); j.tick(); yield "开始到了：在忙，留着的合并不收", (_busy(j), j.done), (("busy", ("s1", 8)), False)
    j = _begin(model); j.exited(); j.line("s1", "start", 8, None); j.look(); _say(j, "session", src="resume", now=True); j.act("merge"); j.tick(); yield "开始一直没到：不办，问人", _owed(j) + (j.done,), (True, False, False)
def _reboot(model):
    j = _begin(model); j.pause(); j.look(); yield "关机前按了暂停", j.paused, True
    j.reboot(); yield "重启以后照旧停着", j.paused, True
    j.resume([]); j.look(); yield "重启以后按继续：接着走", j.paused, False
    for mark in (True, False):
        j = _begin(model); _say(j, "session", sid="s2", src="clear", now=True); j.reboot(); j.moved("s2")
        if mark: _say(j, "session", sid="s2", src="resume", now=True)
        _say(j, "start", 1, sid="s2", now=True); yield "重启以后接回来说第一句，报续接=%s：在忙" % mark, _busy(j), ("busy", ("s2", 1)); yield "合并不收", j.act("merge"), False
    j = _begin(model); old = j.now(); j.reboot(); j.resume([]); j.pause(old); j.look(); yield "关机前按的暂停，重启以后才送到，比开机以后按的继续早：不停", j.paused, False
def _latekey(model):
    for tail in (False, True):
        j = _begin(model); a, b = j.now(), j.now(); j.resume([], b); j.look()
        if tail: _say(j, "session", src="compact", now=True)
        j.pause(a); j.look(); yield "先按的暂停后送到，中间又来消息=%s：只答一句，不停" % tail, j.paused, False
    j = _begin(model); a, b = j.now(), j.now(); j.pause(b); j.resume([], a); j.look(); yield "先按的继续后送到：照旧停着", j.paused, True
def _restart(model):
    for kept in (True, False):
        j = _begin(model); _say(j, "start", 5, alive=False, now=True); j.reborn(kept); j.act("merge"); yield "没着落的开始，等着时裁判重起，上一眼还在=%s：合并先留着" % kept, j.done, False
        j.line("s1", "start", 5, None); j.tick(); yield "记录里有了：不收", (j.done, _busy(j)), (False, ("busy", ("s1", 5)))
        j = _begin(model); _say(j, "start", 5, alive=False, now=True); j.act("merge"); j.reborn(kept); yield "留着合并时裁判重起：还没办", j.done, False
        j.tick(); yield "安静满了：不办，问人", _owed(j) + (j.done,), (True, False, False)
        j = _begin(model); _say(j, "start", 5, now=True); j.line("s1", "start", 5, None); _say(j, "stop", 5, now=True); j.line("s1", "end", 5, "done"); j.look(); j.act("merge"); j.reborn(kept); yield "等着安静时裁判重起，上一眼还在=%s：还没办，还留着" % kept, (j.done, j.asked), (False, False)
        j.tick(model_quiet() - .5); yield "安静从重起那一刻从头等", (j.done, j.asked), (False, False); j.tick(1); yield "满了就办，不用再按", (j.done, j.asked), (True, False)
        j = _begin(model); _say(j, "stop", 5, now=True); j.reborn(kept); j.line("s1", "start", 5, None); j.look(); j.over(); yield "停下先到，裁判重起，开始那一行才写：早停了", j.session, "idle"
        j = _begin(model); _say(j, "start", 5, lack="prompt", now=True); j.act("merge"); yield "坏开始：停下问", j.asked, True
        j.reborn(kept); yield "问着的时候裁判重起：照旧停着问", (j.asked, j.paused, j.act("merge")), (True, True, False)
        j.resume(j.seen); j.look(); j.calm(); yield "你看过了，按继续、再按合并：收", j.act("merge"), True
def _kept(model):
    """裁判没了又起来，流水里要留得住的几样，丢了哪一样都有一串不对。"""
    j = _begin(model); _say(j, "start", 6, now=True); j.line("s1", "start", 6, None); j.look(); j.reborn(True); _say(j, "start", 6, now=True); j.reborn(True); _say(j, "stop", 6, now=True); j.act("merge"); yield "这一轮里又来过哪几条：停下以后合并先留着", j.done, False
    j = _begin(model); _say(j, "start", 6, id="甲", now=True); j.line("s1", "start", 6, None); j.look(); j.reborn(True); _say(j, "start", 6, id="甲", now=True); _say(j, "stop", 6, now=True); j.calm(); yield "这一轮是哪一条报的：同一份又收到，不算又打一句，停下就收", j.act("merge"), True
    j = _begin(model); old, seen = j.now(), j.length("s1"); j.line("s1", "start", 7, None); j.look(); j.reborn(True); _say(j, "start", 6, born=old, length=seen, now=True); yield "这一轮写在第几行：上一轮的开始迟到，不顶掉它", _busy(j), ("busy", ("s1", 7))
    j = _begin(model); _say(j, "start", 6, now=True); _say(j, "stop", 6, now=True); j.reborn(True); j.line("s1", "start", 6, None); j.look(); yield "哪几轮已经结了：那一行后写，不再开回来", _busy(j), ("idle", None)
    j = _begin(model); _say(j, "start", 6, lack="prompt", id="甲", now=True); j.act("merge"); j.resume(j.seen); j.look(); j.reborn(True); _say(j, "start", 6, lack="prompt", id="甲", now=True); j.calm(); yield "哪几份办过了：看过的坏开始又收到，不再问", (j.act("merge"), j.asked), (True, False)
    j = _begin(model); early = j.now(); j.pause(); j.reborn(True); j.resume([], early); j.look(); yield "暂停是几时按的：早按的继续解不开", j.paused, True
    j = _begin(model); early = j.now(); j.money(True); j.reborn(True); j.money(False, early); yield "额度是几时说的：早说的恢复不改", j.quota, True
    j = _begin(model); page, early = j.wait, j.now(); _say(j, "start", 6, now=True); j.act("rework"); _say(j, "stop", 6, now=True); j.reborn(True); yield "返工是几时按的：早按的合并不办", (j.act("merge", early, page), j.done), (False, False)
    j = _begin(model); early = j.now(); _say(j, "start", 6, now=True); j.reborn(True); _say(j, "session", sid="s2", src="clear", born=early, now=True); yield "最近一条是几时的：早先的切换不把人带走", (j.sid, _busy(j)), ("s1", ("busy", ("s1", 6)))
    j = _begin(model); j.line("s2", "start", 8, None); start, late = j.now(), j.now(); seen = j.length("s2"); _say(j, "session", sid="s2", src="resume", born=late, now=True); j.reborn(True); _say(j, "start", 8, sid="s2", born=start, length=seen, now=True); yield "切换以前那一条是几时的：倒了半拍的开始照认", _busy(j), ("busy", ("s2", 8))
    j = _begin(model); j.line("s2", "start", 8, None); _say(j, "session", sid="s2", src="resume", now=True); j.reborn(True); _say(j, "start", 8, sid="s2", alive=False, now=True); yield "换过来以后还没开过轮：往回翻得到它，在忙", _busy(j), ("busy", ("s2", 8))
    j = _begin(model); early = j.now(); _say(j, "start", 6, path="s1'", now=True); j.reborn(True); _say(j, "stop", 5, path="s1", born=early, now=True); j.line("s1'", "start", 6, None); j.line("s1'", "end", 6, "done"); j.look(); yield "这份记录是几时报的：早先那条不把它换回去", (j.reading, j.session), ("s1'", "grace")
    j = _begin(model); early, seen = j.now(), j.length("s1"); _say(j, "start", 6, now=True); j.line("s1", "start", 6, None); j.look(); _say(j, "stop", 6, now=True); j.line("s1", "end", 6, "done"); j.look(); j.reborn(True); _say(j, "start", 5, born=early, length=seen, alive=False, now=True); j.act("merge"); j.tick(); j.calm(); j.look()
    yield "关的账，最晚一条停下是几时的：比它早起来的开始这才到，安静满了就办，不问人", (j.done, j.asked), (True, False)
    j = _begin(model); born = j.now(); _say(j, "start", 5, born=born, alive=False, now=True); j.act("merge"); j.tick(); yield "关的账，摆成了：问过一次", _owed(j), (True, False)
    j.reborn(True); _say(j, "start", 5, born=born, alive=False, now=True); j.act("merge"); j.tick(); j.calm(); j.look(); yield "关的账，哪几轮几时以前算过去：看过的那条又来一份，不再问", (j.done, j.asked), (True, False)
    j = _begin(model); early = j.now(); _say(j, "session", sid="s2", src="clear", now=True); j.reborn(True); _say(j, "start", 5, born=early, alive=False, now=True); j.act("merge"); j.tick(); j.calm(); j.look(); yield "关的账，最近一次换会话是几时、换到哪个：旧会话里早起来的开始不问人", (j.done, j.asked), (True, False)
def _rewrite(model):
    j = _begin(model); j.rewrite("s1", [["start", 21, None]]); j.look(); yield "读过的一段换了内容：停下来", (j.paused, j.odd), (True, True)
    yield "停着：合并不收", j.act("merge"), False; j.rewrite("s1", [["start", 21, None], ["start", 22, None]]); j.resume([]); j.look(); yield "按继续：里面早写着的没结束的一轮是历史", (_busy(j), j.paused, j.act("merge")), (("idle", None), False, True)
    for heard in ("还等着", "等满走了"):
        j = _begin(model); _say(j, "start", 8, alive=heard == "还等着", now=True); j.rewrite("s1", [["start", 21, None], ["start", 8, None]]); j.resume([]); j.look()
        yield "正干着的一轮，开始%s，记录换了内容：还在忙" % heard, _busy(j), ("busy", ("s1", 8)); yield "合并不收", j.act("merge"), False
        j.line("s1", "end", 8, "done"); j.look(); j.over(); yield "后来写的结束读得到", j.session, "idle"
    j = _begin(model); _say(j, "start", 8, now=True); j.line("s1", "start", 8, None); j.line("s1", "end", 8, "done"); j.look(); yield "摆成了：写了结束，停下还没来，在等宽限", _busy(j), ("grace", ("s1", 8))
    j.rewrite("s1", [["start", 21, None]]); j.resume([]); j.look(); yield "写了结束的一轮正等宽限，记录换了内容：照旧等满，不挂“再说一句”", (_busy(j), j.hint), (("grace", ("s1", 8)), False); j.over(); yield "等满就结", j.session, "idle"
    j = _begin(model); j.line("s1", "start", 6, None); j.look(); j.rewrite("s1", []); _say(j, "start", 7, length=0, now=True); yield "只从记录看见的一轮，记录变短了：记着的行号作废，新的一轮照开", _busy(j), ("busy", ("s1", 7))
    j = _begin(model); _say(j, "start", 6, now=True); j.line("s1", "start", 6, None); _say(j, "start", 6, now=True); _say(j, "stop", 6, now=True); j.line("s1", "start", 7, None); j.look(); yield "摆成了：另开的一轮，没有自己的开始", _busy(j), ("busy", ("s1", 7))
    j.rewrite("s1", [["start", 21, None], ["start", 7, None]]); j.resume([]); j.look(); yield "没有自己的开始的一轮正干着，记录换了内容：还在忙，说一句怎么办", (_busy(j), j.hint), (("busy", ("s1", 7)), True); j.tick(); yield "过一秒，合并也不收", j.act("merge"), False
    j = _begin(model); j.line("s1", "start", 6, None); j.look(); _say(j, "start", 6, alive=False, now=True); j.rewrite("s1", []); _say(j, "start", 7, now=True); yield "记录变短了，记着的行号作废：新的一轮照开", _busy(j), ("busy", ("s1", 7))
    j = _begin(model); j.line("s1", "start", 6, None); j.look(); _say(j, "session", sid="s2", src="clear", now=True); j.rewrite("s1", [["start", n, None] for n in range(21, 29)]); _say(j, "session", src="resume", now=True); j.look()
    yield "离开的时候换了内容，接回来：往前跳也不等于没变，照样停", (j.odd, _busy(j)), (True, ("idle", None))
    j = _begin(model); early, late = j.now(), j.now(); w = j.length("s2"); j.line("s2", "start", 8, None); _say(j, "session", sid="s2", src="clear", born=late, length=w, now=True); _say(j, "start", 8, sid="s2", born=early, length=w, now=True); j.rewrite("s2", [["start", 21, None]]); j.resume([]); j.look()
    yield "行先读到、开始那条早半拍起来：也是钩子报过的，换了内容照样在忙", _busy(j), ("busy", ("s2", 8))
    j = _begin(model); _say(j, "session", sid="s2", src="resume", length=9, now=True); j.look(); yield "消息说见过九行，盘上没有这么多：也是变了，停下来", (j.paused, j.odd), (True, True)
def _resumepath(model):
    j = _begin(model); _say(j, "start", 5, now=True); j.line("s1'", "start", 6, None); _say(j, "session", src="resume", path="s1'", now=True); yield "停下没来，又接回同一个会话、换了一份记录：里面没写结束的是历史", _busy(j), ("idle", None)
def _unread(model):
    j = _begin(model); yield "没写过题", j.unread, []
    j.question(False, "题1@1"); j.look(); yield "交付页摆着时写了一道：说一句，不摆", (j.unread, j.shown), (["question"], ""); yield "照样可以合并，记一笔", (j.act("merge"), j.skipped), (True, ["question"])
    j = _begin(model); j.act("merge"); yield "没写过题的合并：不记", (j.done, j.skipped), (True, [])
def _halfline(model):
    for far, want in ((2.5, "idle"), (3.5, "busy"), (.5, "idle")):
        j = _begin(model); j.line("s2", "start", 8, None); [j.line("s2", "more", None, None) for _ in range(2)]; j.limit("s2", far); _say(j, "session", sid="s2", src="resume", now=True); _say(j, "start", 8, sid="s2", alive=False, now=True)
        yield "往回最多翻 %s 行，它自己的开始在第三行" % far, j.session, want; j.act("merge"); yield "看不清就问，翻得到就是在忙", j.asked, want == "idle"
def _round(j, n):
    """好好的一轮，一路查到交付页。"""
    k = j.letter(); _say(j, "start", n, knock=k, now=True); j.line("s1", "start", n, k); j.code(); j.receipt(); _say(j, "stop", n, now=True); j.line("s1", "end", n, "done"); j.look(); j.over()
    while j.checking: j.check(False)
    j.calm()
def _acks(model):
    j = _begin(model)
    for n in (2, 3): j.act("rework"); j.look(); _round(j, n)
    yield "摆成了：欠两条点头", (j.wait and j.wait[0], j.reworks, j.act("merge")), ("deliver", 2, False)
    _say(j, "stop", 9, sid="x1", now=True); j.act("ack"); j.act("merge"); yield "都先留着", j.done, False
    j.tick(); j.calm(); yield "两条点头都办，合并收下", j.done, True
def _autolaunch(model):
    j = _begin(model, "fail"); _say(j, "start", 3, alive=False, now=True); j.check(True); yield "开始等满走了、还没写进记录，检查又没过：先不换启动号", j.launch, 1
    j.line("s1", "start", 3, None); j.tick(); yield "记录里有了：在忙，还是不换", (j.launch, _busy(j)), (1, ("busy", ("s1", 3)))
def _doubt(model):
    j = _begin(model); _say(j, "start", 6, lack="prompt", now=True); _say(j, "start", 7, now=True); _say(j, "stop", 7, now=True); j.look(); j.over()
    yield "坏开始以后别的一轮开了又停：还是要问", (j.act("merge"), j.asked, j.done), (False, True, False)
def _gap(model):
    j = _begin(model, "new"); old = j.gen, j.launch
    for n in (1, 2): k = j.letter(); _say(j, "start", n, knock=k, now=True); _say(j, "stop", n, now=True); j.look(); j.over()
    j.next("s2"); j.gone(True); j.unstick("fresh"); _say(j, "stop", 2, seat=old, quota=True); _say(j, "start", 3, seat=old); j.gone(False); _all(j)
    yield "裁判回来一批办，换启动号以后那几条还是旧启动号的：额度不记，不算在忙", (j.launch, j.quota, _busy(j)), (2, False, ("idle", None))
def _reclosed(model):
    for alive in (True, False):
        j = _begin(model); _say(j, "start", 6, now=True); j.line("s1", "start", 6, None); j.look(); _say(j, "stop", 6, now=True); _say(j, "start", 6, alive=alive, now=True); j.act("merge")
        yield "停了以后同一个号又来一条，钩子还等着=%s：合并先留着" % alive, (j.done, j.session), (False, "idle")
        j.line("s1", "start", 7, None); j.tick(); yield "记录里写出了下一轮：在忙，不收", (j.done, _busy(j)), (False, ("busy", ("s1", 7)))
    j = _begin(model); _say(j, "start", 6, now=True); _say(j, "stop", 6, now=True); _say(j, "start", 6, now=True); j.act("merge"); j.tick(); yield "隔一眼没有下一轮：还等着安静", (j.done, j.asked), (False, False); yield "安静满了还没有下一轮：不办，问人", _owed(j), (True, False); yield "再按就办", j.act("merge"), True
def _queued(model):
    for missing in ("path", "size"):
        # 前一轮没有开始钩子，停下也坏了。后面缺长度的消息不能盖掉前面报过的分界。
        j = _begin(model)
        j.line("s1", "start", 6, None)
        _say(j, "stop", 6, lack="turn")
        _say(j, "start", 7)
        j.line("s1", "end", 6, "done")
        j.line("s1", "start", 7, None)
        _say(j, "session", src="compact", lack=missing)
        _all(j)
        yield "后面还有一条缺 %s：还在忙第 7 轮" % missing, _busy(j), ("busy", ("s1", 7))
        yield "不能合并", j.act("merge"), False
    j = _begin(model, "fail"); _say(j, "start", 3, now=True); j.line("s1", "start", 3, None); j.look(); _say(j, "start", 3, now=True); j.check(True); _say(j, "stop", 3, now=True)
    yield "忙时又打一句，检查没过，停下一到：不当场换启动号", j.launch, 1; j.line("s1", "start", 4, None); j.tick(); yield "那一句自己开了一轮：在忙，还是不换", (j.launch, _busy(j)), (1, ("busy", ("s1", 4)))
    _say(j, "start", 4, now=True); _say(j, "stop", 4, now=True); yield "没有自己的开始的那一轮里又打一句，停了：还是不当场换", j.launch, 1
    j.tick(); j.calm(); yield "安静满了没有下一轮：照规矩换，不问人", (j.launch, j.asked), (2, False)
    j = _begin(model); _say(j, "start", 6, now=True); j.line("s1", "start", 6, None); j.look(); _say(j, "stop", 6, now=True); j.act("merge"); yield "平常的一轮刚停下就按：先留着", (j.done, j.asked), (False, False); j.tick(model_quiet()); yield "安静满了：自己办，不用再按，不问人", (j.done, j.asked), (True, False)
    j = _begin(model); yield "交付页早摆着：按了当场收", j.act("merge"), True
    for what in ("钩子报过的", "已经结了又来的"):
        j = _begin(model, "fail"); _say(j, "start", 3, now=True); j.line("s1", "start", 3, None); j.look()
        if what == "钩子报过的": _say(j, "start", 3, now=True); j.reborn(True); j.check(True); _say(j, "stop", 3, now=True)
        else: _say(j, "stop", 3, now=True); j.reborn(True); _say(j, "start", 3, now=True); j.check(True)
        yield "忙时又打一句，%s，裁判重起过：停下也不当场换启动号" % what, j.launch, 1; j.line("s1", "start", 4, None); j.tick(); yield "另开的一轮写出来了：在忙", (j.launch, _busy(j)), (1, ("busy", ("s1", 4)))
def _codeidle(model):
    for what in ("merge", "rework"): j = _begin(model); j.code(); j.act(what); yield "闲着时代码变了，裁判还没看就按 %s：不收" % what, (j.done, j.reworks), (False, 0)
def _moneylate(model):
    j = _begin(model); a, b = j.now(), j.now(); _say(j, "stop", 9, born=b, quota=True, now=True); j.money(False, a); yield "早说的恢复，比更晚的额度用完后到：照旧等额度", j.quota, True
    j = _begin(model); a, b = j.now(), j.now(); j.money(False, b); j.money(True, a); yield "早说的用完后到：不改", j.quota, False; j.money(True); yield "现在说用完：等额度", j.quota, True
def _unseen(model):
    j = _begin(model); at = j.now(); j.rewrite("s1", [["start", 21, None]]); j.look(); j.resume([], at); j.look(); yield "记录换内容以前按的继续，换了以后才到：你没看过，照旧停着", (j.paused, j.odd), (True, True)
    j.resume([]); j.look(); yield "看过再按：接着走", (j.paused, j.odd), (False, False)
    j = _begin(model); j.rewrite("s1", [["start", 21, None]]); j.look(); at = j.now(); j.rewrite("s1", [["start", 22, None], ["start", 23, None]]); j.look(); j.resume([], at); j.look(); yield "停着时按了继续，还没到，内容又换了一回：照旧停着", (j.paused, j.odd), (True, True)
    j = _begin(model); at = j.now(); j.rewrite("s1", [["start", 21, None]]); j.look(); j.reborn(True); j.resume([], at); j.look(); yield "停着时裁判重起，停以前按的继续才到：照旧停着", (j.paused, j.odd), (True, True)
def _hint(model):
    j = _begin(model); _say(j, "start", 8, now=True); j.line("s1", "start", 8, None); j.look(); j.rewrite("s1", [["start", 8, None], ["end", 8, "interrupted"]]); yield "停着的时候还没有这句提醒", j.hint, False
    j.resume([]); j.look(); yield "按了继续，它停没停看不出来了：还算在忙，说一句怎么办", (_busy(j), j.hint), (("busy", ("s1", 8)), True)
    _say(j, "start", 9, now=True); yield "又说了一句：提醒撤了", (_busy(j), j.hint), (("busy", ("s1", 9)), False)
    j = _begin(model); j.rewrite("s1", [["start", 21, None]]); j.resume([]); j.look(); yield "没有开着的一轮：不说这一句", j.hint, False
def _after(model):
    j = _begin(model); j.exited(); born, seen = j.now(), j.length("s1"); j.line("s1", "start", 52, None); j.look(); _say(j, "session", src="resume", born=born, length=seen, now=True)
    yield "接回来的会话消息晚到，那一轮的开始写在它看见的长度以后：不是历史，还在忙", _busy(j), ("busy", ("s1", 52)); j.tick(); yield "过一秒，合并还是不收", j.act("merge"), False
    j = _begin(model); away, back, seen = j.now(), j.now(), j.length("s1"); j.line("s1", "start", 8, None); j.look(); _say(j, "session", sid="s2", src="clear", born=away, length=0, now=True); j.tick(); _say(j, "session", src="resume", born=back, length=seen, now=True)
    yield "切走、切回两条都晚到，回来以后那一轮先读过了：还在忙", _busy(j), ("busy", ("s1", 8)); j.tick(); yield "过一秒，合并还是不收", j.act("merge"), False
    for more in (1, 6):
        j = _begin(model); away, back, seen = j.now(), j.now(), j.length("s1"); j.line("s1", "start", 8, None); [j.line("s1", "more", None, None) for _ in range(more)]; j.limit("s1", 3); j.look(); _say(j, "session", sid="s2", src="clear", born=away, length=0, now=True); j.tick(); _say(j, "session", src="resume", born=back, length=seen, now=True); j.tick()
        yield "切走、切回都晚到，那一轮后面又写了 %d 行，最多往回看 3 行：不当没有" % more, (j.act("merge"), j.session, j.asked), (False, "busy", False) if more == 1 else (False, "idle", True)
def _squeeze(model):
    j = _begin(model); j.line("s2", "start", 1, None); _say(j, "session", sid="s2", src="compact", now=True); yield "压缩那条带来没听说过的会话，里面有一轮没写结束：在忙", _busy(j), ("busy", ("s2", 1)); j.tick(); yield "过一秒，合并也不收", j.act("merge"), False
    j = _begin(model); [j.line("s2", *l) for l in (("start", 1, None), ("end", 1, "done"))]; _say(j, "session", sid="s2", src="compact", now=True); j.calm(); yield "你闲着的时候自己压缩：最后一轮写了结束，不算在忙", (_busy(j), j.act("merge")), (("idle", None), True)
    j = _begin(model); j.line("s2", "start", 1, None); [j.line("s2", "more", None, None) for _ in range(5)]; j.limit("s2", 3); _say(j, "session", sid="s2", src="compact", now=True); yield "压缩了，可是往回翻够了还看不清：问人", (j.act("merge"), j.asked), (False, True)
    j = _begin(model); _say(j, "session", sid="s2", src="resume", now=True); j.line("s2", "start", 1, None); _say(j, "session", sid="s2", src="resume", now=True); j.tick(); yield "会话消息又来一遍，里面那一轮当了历史", j.session, "idle"
    _say(j, "session", sid="s2", src="compact", now=True); yield "它压缩了：在忙", _busy(j), ("busy", ("s2", 1))
    j = _begin(model); at = j.now(); j.rewrite("s1", [["start", 21, None]]); j.look(); j.resume([]); j.look(); _say(j, "session", src="compact", born=at, now=True); yield "换内容以前压缩的那条才到：说的是旧的一份，不拿它认新的", _busy(j), ("idle", None)
    j = _begin(model); squeezed = j.now(); j.line("s3", "start", 3, None); _say(j, "session", sid="s3", src="resume", now=True); _say(j, "session", sid="s3", src="compact", born=squeezed, length=0, now=True); yield "最近一次接回来以前压缩的那条才到：里面没写结束的还是历史", _busy(j), ("idle", None)
def _bybirth(model):
    for heard in (True, False):
        j = _begin(model)
        if heard: _say(j, "start", 51, alive=False, now=True)
        halt, born, seen = j.now(), j.now(), j.length("s1"); _say(j, "stop", 51, born=halt, now=True); j.line("s1", "start", 51, None); j.look(); _say(j, "start", 52, born=born, length=seen, now=True)
        yield "上一轮停了，它开始那一行才写；下一轮的开始比那一行还早起来，上一轮的开始报过=%s：在忙下一轮" % heard, _busy(j), ("busy", ("s1", 52)); j.over(); yield "合并不收", j.act("merge"), False
    for how in ("停下先到过", "它的开始等满走了"):
        j = _begin(model); _say(j, *(("stop", 51) if how == "停下先到过" else ("start", 51)), **({} if how == "停下先到过" else {"alive": False}), now=True); _say(j, "start", 52, now=True); j.line("s1", "start", 51, None); j.look()
        yield "下一轮的开始先到，上一轮那一行才写，%s：还在忙下一轮" % how, _busy(j), ("busy", ("s1", 52)); j.over(); yield "等够了，合并还是不收", (j.act("merge"), _busy(j)), (False, ("busy", ("s1", 52)))
        _say(j, "stop", 52, now=True); j.over(); j.calm(); yield "下一轮停了：收", j.act("merge"), True
    j = _begin(model); _say(j, "start", 51, alive=False, now=True); born, seen = j.now(), j.length("s1"); j.line("s1", "start", 51, None); j.look(); _say(j, "start", 52, born=born, length=seen, now=True); yield "上一轮没停，几时开的钩子报过：按出生比，在忙下一轮", _busy(j), ("busy", ("s1", 52))
def _each(model):
    j = _begin(model); _say(j, "start", 5, alive=False, now=True); j.tick(.6); _say(j, "start", 6, alive=False, now=True); j.tick(.6); j.act("merge"); yield "第 6 轮的开始才等了大半秒：先留着，不跟着第 5 轮一起放", j.done, False
    j.line("s1", "start", 6, None); j.tick(.6); yield "那一行写出来了：在忙，不收", (j.done, _busy(j)), (False, ("busy", ("s1", 6)))
def _oldwrite(model):
    j = _begin(model, "new")
    for n in (1, 2): k = j.letter(); _say(j, "start", n, knock=k, now=True); _say(j, "stop", n, now=True); j.look(); j.over()
    yield "摆成了：两次没回执", j.wait and j.wait[0], "stuck"; j.next("s2"); j.gone(True); j.unstick("fresh"); j.gone(False); j.receive(); j.line("s1", "start", 3, None); j.look(); yield "换了启动号、旧的还没收掉，它又往记录里写了一轮：不算在忙", (j.launch, _busy(j)), (2, ("idle", None))
def _both(model):
    j = _begin(model); j.dispute(); j.question(False, "题1@1"); j.look(); yield "交付页摆着时写了一道题、一份申诉：两份都说", j.unread, ["question", "dispute"]; yield "合并了：两份都记", (j.act("merge"), j.skipped), (True, ["question", "dispute"])
def _nostamp(model):
    for lack in ("born", "boot"): j = _begin(model); _say(j, "start", 6, lack=lack, now=True); yield "开始没写%s：是坏钩子，合并先问人" % ("几时出生" if lack == "born" else "哪一次开机"), (j.act("merge"), j.asked, j.session), (False, True, "idle")
def _gate(model):
    """最后一道关自己记的账。每一条都是别处看不出来的。"""
    j = _begin(model); late = j.now(); _say(j, "start", 6, now=True); _say(j, "stop", 6, now=True); _say(j, "start", 5, born=late, alive=False, now=True); j.act("merge"); j.calm(); j.look()
    yield "比最晚那条停下还早起来的开始，这才到：是过去的事，安静满了就办，不问人", (j.done, j.asked), (True, False)
    j = _begin(model); _say(j, "start", 5, now=True); halt = j.now(); _say(j, "start", 5, now=True); _say(j, "stop", 5, born=halt, now=True); j.act("merge"); j.tick()
    yield "停下比又来的那一句还早起来：那一句没有结束的凭据，不办，问人", _owed(j) + (j.done,), (True, False, False)
    j = _begin(model); _say(j, "start", 5, now=True); j.line("s1", "start", 5, None); j.look(); _say(j, "start", 5, now=True); j.line("s1", "end", 5, "done"); j.look(); j.over(); j.act("merge")
    yield "忙时又来过一句，停下没来，只见到结尾行：分不清，不办，问人", _owed(j) + (j.done,), (True, False, False)
    j = _begin(model); _say(j, "start", 5, now=True); j.line("s1", "start", 5, None); _say(j, "stop", 5, now=True); j.look(); j.act("merge"); j.tick(model_quiet() - 1); j.line("s1", "end", 5, "done"); j.look(); j.tick(model_quiet() - 1)
    yield "快安静满了，结尾行才写：从这一行重新等", (j.done, j.asked), (False, False); j.tick(1); yield "又安静满了：自己办", (j.done, j.asked), (True, False)
    j = _begin(model); _say(j, "start", 5, now=True); j.line("s1", "start", 5, None); _say(j, "stop", 5, now=True); j.line("s1", "end", 5, "done"); j.look(); j.act("merge"); j.tick(model_quiet() - 1); j.reborn(True); j.tick(model_quiet() - 1)
    yield "等了大半时裁判重起：不接着原来的数，从头等", (j.done, j.asked), (False, False); j.tick(1); yield "满了自己办", (j.done, j.asked), (True, False)
    j = _begin(model); _say(j, "start", 5, alive=False, now=True); _say(j, "stop", 9, sid="x1", now=True); j.act("merge"); j.tick()
    yield "没听说过的会话来的停下，不替这一轮作证：不办，问人", _owed(j) + (j.done,), (True, False, False)
    j = _begin(model); away = j.now(); _say(j, "start", 5, alive=False, now=True); _say(j, "session", sid="s2", src="clear", born=away, length=0, now=True); j.act("merge"); j.tick()
    yield "比这一轮的开始还早起来的切换，这才到：这一轮不算过去，不办，问人", _owed(j) + (j.done,), (True, False, False)
    j = _begin(model); _say(j, "start", 5, now=True); j.line("s1", "start", 5, None); j.look(); _say(j, "stop", 5, now=True); _say(j, "start", 5, alive=False, now=True); j.line("s1", "end", 5, "done"); j.look(); j.act("merge"); j.tick()
    yield "停了以后又来一句，拖后的结尾行这才写：它结束的是前一句，不办，问人", _owed(j) + (j.done,), (True, False, False)
    j = _begin(model); _say(j, "start", 5, now=True); j.line("s1", "start", 5, None); j.look(); _say(j, "start", 5, now=True); j.line("s1", "end", 5, "interrupted"); j.look(); j.over(); j.act("merge"); j.tick(); j.calm(); j.look()
    yield "忙时又来过一句，结尾行写的是被打断：算结束，安静满了自己办，不问", (j.done, j.asked), (True, False)
    j = _begin(model); _say(j, "start", 5, alive=False, now=True); j.act("merge"); j.tick(); j.calm(); j.look(); yield "没有结束的凭据，停着问人", (j.asked, j.paused), (True, True)
    _say(j, "stop", 5, now=True); j.look(); yield "停着的时候凭据来了：自己解开，不等你按", (j.asked, j.paused), (False, False); j.act("merge"); j.calm(); j.look(); yield "安静满了照办", (j.done, j.asked), (True, False)
    j = _begin(model); j.act("rework"); j.look(); _round(j, 2); _say(j, "start", 3, now=True); j.line("s1", "start", 3, None); j.look(); _say(j, "start", 3, now=True); _say(j, "stop", 3, now=True); was = j.reworks, j.acts; j.act("ack"); [j.tick() for _ in range(3)]
    yield "欠一条点头，忙时又打了一句，停下就按点头：先留着", (was[0], j.acts - was[1], j.session), (1, 0, "idle"); j.line("s1", "start", 4, None); j.look(); yield "写出了下一轮：在忙，点头没收", (j.acts - was[1], _busy(j)), (0, ("busy", ("s1", 4)))
    j = _begin(model); born = j.now(); _say(j, "start", 5, born=born, alive=False, now=True); j.act("merge"); j.tick(); yield "没有结束的凭据：问人", _owed(j), (True, False)
    _say(j, "start", 5, born=born, alive=False, now=True); j.act("merge"); j.tick(); j.calm(); j.look(); yield "你看过的那条开始，又来一份一模一样的：不再问", (j.done, j.asked), (True, False)
CASES = {"最后一道关自己的账": _gate, "开始早半拍起来": _halfbeat, "裁判重起要留下的": _kept, "压缩是在忙的凭据": _squeeze, "停了以后同一个号又来": _reclosed, "忙时又打一句": _queued, "闲着时代码变了": _codeidle, "额度迟到": _moneylate, "没看过就按的继续": _unseen, "换过内容以后停没停看不出来": _hint, "写在消息看见的长度以后": _after, "上一轮停了，那一行才写": _bybirth, "各等各的一秒": _each, "旧客户端还在写": _oldwrite, "题和申诉都写了": _both, "没写几时出生": _nostamp,
         "合并、返工最后按的作数": _asks, "先停下": _hold, "别处写过的": _elsewhere, "往回翻到头": _far, "没带长度": _nosize, "两条点头都留着": _acks, "换了启动号还没换代": _gap, "自己换启动号": _autolaunch, "坏开始以后别的一轮停了": _doubt, "行夹在两条钩子中间": _between, "行先读到、开始还没到": _peek, "电脑重启": _reboot, "按键迟到": _latekey, "裁判重起该留下的": _restart, "记录换了内容": _rewrite, "接回来换了记录、停下没来": _resumepath, "交付页摆着时写的题": _unread, "上限落在一行中间": _halfline,
         "合着盖子": _sleep, "干到一半裁判重起": _midway, "早先的切换迟到": _latemove, "回来以后点名的一轮": _named, "分界那里正干着的": _ownone, "继续晚到": _late_resume,
         "最后按的作数": _lastkey, "两条钩子倒了半拍": _flip, "旧启动号的话": _oldseat, "换了记录文件": _path, "接回来换了记录": _reopen, "旧记录里有同名的": _wrongfile, "两代同一个号": _reused, "切回来的都晚到": _missed, "头一句才知道换了记录": _stale, "只有记录的一轮": _lineat, "收件前重投": _pending_copy, "旧记录变了又换路径": _damaged_path, "暂停时按交付页": _paused_action, "放掉也算办过": _released, "退出以前先收完": _exitlast,
         "合并先留着": _keepreq, "压缩": _compact, "早生的后到": _older, "额度也排队": _order, "只从记录看见的随切走结": _unborn, "重起以后的第一眼": _view}


DUE = ["真忙着，看它说不说在忙", "真忙着、没停着：按合并、返工", "真忙着、没停着：检查出了结果", "真忙着、没停着，开始等满走了", "真忙着、没停着，没有自己的开始", "闲着时代码又变了，没等裁判看就按", "收场走到交付页，按了合并", "最后按的是继续", "留着不止一个合并、返工", "看它说不说在忙，在别处写过的会话"]
DUEIF = {"resume": ["最后按的是暂停、先停下", "后按的先到，早按的后到", "合并、返工：后按的先到，早按的后到", "额度：后说的先到，早说的后到", "额度最后是你说的"], "ask": ["摆出来的题", "收场时，这个启动号写过题", "交付页摆着时写的题，还没读"], "long": ["停下来问：看不清那一轮在不在"],
         "flip": ["真忙着、没停着，开始那条先起来", "真忙着、没停着，行夹在中间"], "rough": ["真忙着、没停着，重启过电脑"], "swap": ["看它说不说在忙，记录换过内容"]}
DUEALL = {("resume", "swap"): ["停在记录换了内容上，早按的继续才到"]}


def main():
    global JUDGE
    if ARGS[3:] == ["pipe"]: JUDGE, model, say = Pipe, None, sys.stderr
    else: import model; JUDGE, say = Judge, sys.stdout
    out = lambda x: print(x, file=say)
    a, n = int(ARGS[0]), int(ARGS[1]); flags = set((ARGS[2] if len(ARGS) > 2 else "").split(",")); bad, ends, hits = collections.defaultdict(list), collections.Counter(), collections.Counter(); waits = collections.defaultdict(list)
    if "cases" in flags:
        for what, scene in CASES.items():
            try:
                for begin, got, want in scene(model):
                    if got != want: bad[what + "：" + begin].append((0, 0, "是 %r，该是 %r" % (got, want)))
                    else: ends["对"] += 1
            except Hit as x: bad[what + "：没走完"].append((0, 0, str(x)))
        n = 0
    for seed in range(a, a + n):
        if "split" in flags:
            try: ev, d = split(model, seed)
            except Hit as x: bad[str(x)].append((0, seed)); continue
            if d: bad["攒着办不一样：" + "、".join(d)].append((len(ev), seed, ev, d))
        else:
            w, end, hit = play(model, seed, flags); hits.update(k for k, v in w.hits.items() if v)
            for what, secs in w.waits: waits[what].append(secs)
            if hit: bad[hit].append((len(w.trail), seed, " ".join(w.trail)))
            else: ends[end] += 1
    out("种子 %d–%d，设置 %s：不该有的 %d 串" % (a, a + n - 1, ",".join(sorted(flags)) or "平常", sum(map(len, bad.values()))))
    for k, v in ends.most_common(): out("  %6d  %s" % (v, k))
    if n and "split" not in flags:
        for k in DUE + [k for f, ks in DUEIF.items() if f in flags for k in ks] + [k for fs, ks in DUEALL.items() if set(fs) <= flags for k in ks]: hits[k] += 0
    for k, v in sorted(hits.items(), key=lambda x: -x[1]): out("  查到的串数 %6d  %s" % (v, k))
    if n >= 1500 and not all(hits.values()) and not os.environ.get("BREAK"):      # 改坏了再跑的时候不看：分母不够不等于抓到了
        bad["有一查一串都没查到，等于没查"].append((0, 0, "、".join(k for k, v in hits.items() if not v)))
    for k, v in sorted(waits.items()):
        some = sorted(x for x in v if x); out("  放行 %6d 次  %s：%d 次只为等安静多等了，中位 %.1f 秒，最多 %.1f 秒" % (len(v), k, len(some), some[len(some) // 2] if some else 0, some[-1] if some else 0))
    for k, v in sorted(bad.items(), key=lambda x: -len(x[1])): out("  %6d  %s；最短的一串：%s" % (len(v), k, min(v, key=lambda x: x[0])))
    sys.exit(bool(bad))


if __name__ == "__main__":
    ARGS, sys.argv = sys.argv[1:], ["model.py", "0", "0"]
    main()
