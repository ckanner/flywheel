#!/usr/bin/env python3
"""手推的场面，摆在小模型上，每一处写明该是什么。对拍（outer.py）排不出或者不比的都在这里。跑法同 model.py，不带参数。"""
import collections
import os
import sys

sys.argv = ["model.py", "0", "0"]
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import model  # noqa: E402

wrong = 0


def new():
    o = model.Outer("s1"); o.text = collections.defaultdict(str); o.settle(); return o


def kn(o): L = o.j.letter; return L["id"], L["knocks"][-1]


def page():
    """走到交付页：信办完，检查和评审都过。"""
    o = new(); o.post("start", 1, knock=kn(o), alive=True); o.code = 1; o.receipts.add(o.j.letter["id"]); o.post("stop", 1); o.settle()
    while o.j.check: o.j.check_done(o.j.check[0], dict(stage="pass", fails=set(), open=set())); o.settle()
    return calm(o)


def calm(o):
    """早就安静满了。"""
    if o.quieting(): o.tick(model.QUIET / 1000)
    return o


def res(o, **k): o.j.check_done(o.j.check[0], dict(dict(stage="pass", fails=set(), open=set()), **k)); o.settle()


def q(o, n=1): o.put("question", dict(ID="q%d" % n, Contract=o.j.contract, Question="题"))


def kept(o): return [x for x in o.inbox if "page" in x[1]]       # 还留着的合并、点头、返工


def eq(what, got, want):
    global wrong
    if got != want: wrong += 1
    print("对  " if got == want else "不对", what, "" if got == want else "：是 %r，该是 %r" % (got, want))


# 1 开始是好的，停下坏了，记录里没有结束：一直算忙，没人来叫；再说一句就好（已知限制，总控定了不加规矩）
o = new(); o.post("start", 1, knock=kn(o), alive=True); o.post("stop", 1, lack="turn")
for _ in range(1000): o.settle(); o.missed = True; o.settle()
eq("1 看一千眼还在忙，没人来叫，提醒在", (o.session(), o.j.wait, o.notes), ("busy", None, ["stop"]))
o.post("start", 2, alive=True); o.post("stop", 2); o.settle()
eq("1 再说一句，停了就好", o.session(), "idle")

# 2 会话换了，钩子全坏：信当丢了，三回以后规格来叫人
o = new(); o.phys = "s2"
for i in range(1, 9):
    if o.j.wait: break
    o.post("start", i, lack="session", knock=kn(o), alive=True); o.line("start", i, kn(o)); o.settle(); o.missed = True; o.settle()
eq("2 三回没送到，来叫人", (o.j.wait[0], o.j.wait[2], bool(o.notes)), ("stuck", "nodoor", True))

# 3 切换那条开始所见的记录里，写着同号的一轮已经结束、别的一轮没结束：都是历史。开始的钩子起来时，它自己那一轮不可能已经写了结束
o = new(); o.phys = "s2"
o.line("start", 1); o.line("end", 1, "done"); o.line("start", 2)
o.post("start", 1, alive=True); o.settle()
eq("3 写着结束的是以前同号的，这一轮在忙", (o.turn and o.turn["no"], o.turn and o.turn["end"], o.session()), (1, None, "busy"))
o.post("stop", 1); o.settle(); o.over(); eq("3 结了以后，别的也不冒出来", o.session(), "idle")

# 4 切回见过的会话，它在别处多了一轮没写完的：历史，不算忙
o = new(); o.post("start", 1, alive=True); o.post("stop", 1); o.settle(); o.phys = "s2"; o.post("session"); o.settle()
o.phys = "s1"; o.line("start", 7); o.post("session"); o.settle()
eq("4 切回来，别处没写完的不算忙", o.session(), "idle")

# 5 出生先后：活着的切，除非明确更早；已退的，明确更晚才切；相同、更早的当没来；停下永远不切
for what, alive, born, want in (("活着，更晚", True, 9, "s2"), ("活着，相同", True, 5, "s2"), ("活着，更早", True, 1, "s1"), ("已退，更晚", False, 9, "s2"), ("已退，相同", False, 5, "s1"), ("已退，更早", False, 1, "s1")):
    o = new(); o.base = o.last = 5; o.hook("session", sid="s2", alive=alive, born=born)
    eq("5 换会话，那条钩子" + what, o.sid, want)
o = new(); o.hook("stop", 1, sid="s2", alive=True, born=9); eq("5 停下不切会话", o.sid, "s1")

# 6 开始字段齐全、已经没人等，记录里还没有：收不回来的事都放一放，不问人；隔一眼重读，有就在忙，没有就办
for wrote in (True, False):
    o = page(); eq("6 摆成了交付页", o.j.wait and o.j.wait[0], "deliver"); wait = o.j.wait[1]
    o.hook("start", 5, sid="s1", alive=False, born=9)
    eq("6 这一眼先留着，不问人", (o.page(lambda: o.j.merge(wait)), o.asked, o.j.paused), (None, False, False)); o.settle()
    eq("6 不到一秒又看一眼，还留着", (o.j.done, len(kept(o))), (False, 1))
    if wrote: o.line("start", 5)
    o.tick()
    if wrote: eq("6 不用再按，隔一眼，记录里有这一轮，不合并", (o.j.done, o.session()), (False, "busy")); continue
    eq("6 隔一眼，记录里没有：说在等什么，还不问人", (o.j.done, o.asked, o.last_.lacks(o.ticks())), (False, False, "安静")); calm(o)
    eq("6 安静满了，那一轮有没有不知道：不合并，问人", (o.j.done, o.asked, o.j.paused), (False, True, True)); o.press(); eq("6 你看过，按了继续，再按就办", (bool(o.page(lambda: o.j.merge(wait))), o.asked), (True, False))
def fail_ready():
    """k1 没过一次；信办完，检查在跑；再没过就换启动号。"""
    o = new(); o.post("start", 1, knock=kn(o), alive=True); o.code = 1; o.receipts.add(o.j.letter["id"]); o.post("stop", 1); o.settle(); res(o, stage="checks", fails={"k1"})
    o.post("start", 2, knock=kn(o), alive=True); o.code = 2; o.receipts.add(o.j.letter["id"]); o.post("stop", 2); o.settle(); return o
for sid in ("s1", "s2"):
    o = fail_ready(); o.phys = sid; o.post("start", 3, alive=False); res(o, stage="checks", fails={"k1"})
    eq("6 同一眼里检查没过（在 %s）：先不换启动号，也不问人" % sid, (o.j.launch, o.gen, o.asked), (1, 1, False)); o.line("start", 3); o.tick(); eq("6 记录写出来了：在忙", (o.session(), o.j.launch), ("busy", 1))
o = fail_ready(); o.post("start", 3, alive=False); res(o, stage="checks", fails={"k1"}); o.tick(); o.settle(); eq("6 一直没写：隔一眼还不换", (o.j.launch, o.asked), (1, False)); calm(o); eq("6 安静满了：不换，问人", (o.j.launch, o.asked), (1, True)); o.press(); o.settle(); eq("6 你看过，按了继续：当场换", (o.j.launch, o.asked), (2, False))

# 7 坏的开始来过，这时按合并、点头、返工：先问人。按了继续，再按才办。后来看着像停了，不算人看过
for act in ("merge", "ack", "ask_rework"):
    for how in ("继续", "停了", "记录写完又等够了", "又坏了一条停下", "换了会话"):
        o = page(); wait = o.j.wait[1]; o.post("start", 5, lack="prompt", alive=True)
        if act == "ack": o.j.rework[1] = None
        do = (lambda: o.j.merge(wait)) if act == "merge" else lambda: getattr(o.j, act)(wait, 1)
        did = o.page(do); eq("7 坏开始以后按 %s：先问人" % act, (did, o.asked, o.j.paused, o.j.wait[0]), (False, True, True, "deliver"))
        if how == "停了": o.line("start", 5); o.post("stop", 5); o.settle()
        elif how == "又坏了一条停下": o.post("stop", 5, lack="turn"); o.settle()
        elif how == "换了会话": o.phys = "s2"; o.post("session", src="clear"); o.settle()
        elif how == "记录写完又等够了": o.line("start", 5); o.line("end", 5, "done"); o.over(); o.settle()
        eq("7 %s：闸还落着，提醒还在" % how, (o.asked, o.j.paused, "start" in o.reminds()), (True, True, True))
        if how == "继续":
            o.press(); eq("7 你看过，按了继续：开", (o.asked, o.j.paused, o.doubt, o.reminds()), (False, False, [], []))
            calm(o); eq("7 再按 %s 就办" % act, bool(o.page(do)), True)

# 8 盘上搁着半份：收不了的时候看多少眼都不管；收得了，三眼停下；改好、挪走只解它自己的停，你按的暂停还在
o = page(); o.put("question", None, True); [o.settle() for _ in range(5)]
eq("8 在等你的时候，坏文件不碍事", (o.j.paused, o.bad_), (False, 0))
for user in (False, True):
    for how in ("改好", "挪走"):
        o = new(); o.put("question", None, True); [o.settle() for _ in range(3)]
        eq("8 收得了，三眼停下", (o.j.paused, bool(o.held)), (True, True))
        if user: o.j.pause(); o.user = True
        if how == "改好": q(o)
        else: del o.file["question"]
        o.settle()
        eq("8 %s，你按过暂停=%s" % (how, user), (o.held, o.j.paused, o.notes.count("readable")), (None, user, 1))
        if how == "改好" and not user: eq("8 改好的题摆出来了", o.j.wait and o.j.wait[0], "question")

# 9 结轮时查不出文件身份：停下留着，状态不动；查得出了只结一次，有没办的题算有交代
o = new(); o.post("start", 1, knock=kn(o), alive=True); q(o); o.blind = True; o.post("stop", 1); [o.settle() for _ in range(4)]
eq("9 先放着", (o.session(), len(o.inbox), o.j.letter["tries"]), ("busy", 1, 0))
o.blind = False; o.settle()
eq("9 查得出了就结，算有交代，题摆出来", (o.session(), o.inbox, o.j.letter["tries"], o.j.wait and o.j.wait[0]), ("idle", [], 0, "question"))

# 10 停下带着额度用完：完整的照记，坏的不认，已结那一轮迟到的也不认
o = new(); o.post("stop", 9, quota=True); eq("10 没见过的一轮，额度照记", o.j.quota, True)
o = new(); o.post("stop", 9, quota=True, lack="turn"); eq("10 坏的不认", o.j.quota, False)
o = new(); o.post("start", 1, alive=True); o.post("stop", 1); o.post("stop", 1, quota=True); eq("10 迟到的不认", o.j.quota, False)

# 11 一轮中间写好的回执、改的代码，停了才看得到；中途又来一句也不换
o = new(); o.post("start", 1, knock=kn(o), alive=True); o.code = 5; o.receipts.add(1); o.settle(); o.post("start", 1, alive=True); o.settle()
eq("11 还没停，看的是开头那一份", (o.w.code, set(o.w.receipts), o.j.letter["state"]), (0, set(), "received"))
o.post("stop", 1); o.settle(); eq("11 停了才看到", (o.w.code, o.j.letter["state"]), (5, "done"))




# 12 场面甲（评审 E4b）：检查在跑，你 /clear 后又交代一件事，两条钩子都坏；检查没过要升档。以前直接收掉正在干活的客户端
def jia(bad, chat):
    o = new(); o.post("start", 1, knock=kn(o), alive=True); o.code = 1; o.receipts.add(o.j.letter["id"]); o.post("stop", 1); o.settle(); res(o, stage="checks", fails={"k1"})
    o.post("start", 2, knock=kn(o), alive=True); o.code = 2; o.receipts.add(o.j.letter["id"]); o.post("stop", 2); o.settle()
    lk = dict(lack="path") if bad else {}; o.phys = "s2"
    o.post("session", src="clear", **lk); o.post("start", 1, alive=True, **lk)
    if chat: o.line("start", 1)
    o.code = 3; o.settle()
    if o.j.check: res(o, stage="checks", fails={"k1"})
    return o


for chat in (True, False):
    o = jia(False, chat); eq("12 甲，钩子都好，记录%s：在忙，不升档" % chat, (o.session(), o.j.launch, o.asked), ("busy", 1, False))
    o = jia(True, chat); eq("12 甲，钩子都坏，记录%s：停下来问，没收客户端" % chat, (o.gen, o.j.launch, o.asked, o.j.paused), (1, 1, True, True))
    o.settle(); o.look(); eq("12 甲，不按时间放行", (o.gen, o.asked), (1, True))
    o.code = 4; o.post("stop", 1); o.settle(); eq("12 甲，它停了：还等你看一眼", (o.asked, o.gen), (True, 1)); o.press(); o.settle(); eq("12 甲，按了继续：按它留下的重查", (o.asked, o.j.paused, o.gen, bool(o.j.check)), (False, False, 1, True))
    o = jia(True, chat); o.press(); o.settle(); calm(o); eq("12 甲，你看过按了继续：照升", (o.j.launch, o.asked), (2, False))

# 13 场面乙（评审 E5）：摆着交付页，/clear 后两条都坏，半截代码：不许成为新的一页，更不许合并
for bad in (False, True):
    o = page(); lk = dict(lack="path") if bad else {}; o.phys = "s2"
    o.post("session", src="clear", **lk); o.post("start", 1, alive=True, **lk); o.line("start", 1); o.code = 7; o.settle()
    while o.j.check: res(o)
    if not bad: eq("13 乙，钩子都好：在忙，旧页还是旧页，合并不收", (o.session(), o.page(lambda: o.j.merge(o.j.wait[1])), o.j.done), ("busy", False, False)); continue
    eq("13 乙：没有新的交付页，停下来问", (o.j.wait, o.asked, o.j.paused), (None, True, True))
    o.code = 8; o.post("stop", 1); o.press(); o.settle(); eq("13 乙，停了、你按了继续：查它最后留下的那一份", (o.asked, o.j.check and o.j.check[1][1]), (False, 8))

# 14 闸挡在哪几件事前面：别的照常。坏开始挂着，敲门、查、收回执、摆题、答题都走
o = new(); o.post("start", 1, lack="turn", alive=True); eq("14 提醒挂着，信照敲", (o.j.letter["state"], bool(o.doubt)), ("knocked", True))
o.missed = True; o.settle(); eq("14 丢了照样再敲", (o.j.letter["state"], o.j.letter["lost"], o.asked), ("knocked", 1, False))
o.receipts.add(o.j.letter["id"]); o.settle(); eq("14 回执照收，照查", (o.j.letter["state"], bool(o.j.check), o.asked), ("done", True, False))
q(o); o.settle(); eq("14 题照摆", (o.j.wait[0], o.asked), ("question", False))
o.human(lambda: o.j.answer(o.j.wait[1], "ok")); o.settle(); eq("14 答题照收", (o.j.contract, o.asked), (2, False))

# 15 坏的开始一来就落闸，不管它说的是哪一轮；只有人看过按了继续、客户端换了，才开
def doubted(**k):
    o = new(); o.post("start", 1, alive=True); o.post("stop", 1); o.settle(); o.post("start", 2, alive=True, **dict(dict(lack="prompt"), **k)); return o
for what, f in (("它那一轮完整停下", lambda o: o.post("stop", 2)), ("清空报的会话消息", lambda o: o.post("session", src="clear")), ("压缩报的会话消息", lambda o: o.post("session", src="compact")),
                ("记录里结束又等够了", lambda o: (o.line("start", 2), o.line("end", 2, "done"), o.over())), ("你按了继续，可是还没问过你", lambda o: o.press())):
    o = doubted(); f(o); o.settle(); eq("15 %s：闸还在" % what, (bool(o.doubt), o.reminds().count("start")), (True, 1))
o = doubted(); o.exited(); eq("15 客户端退了，换了一代：开", (o.doubt, o.reminds()), ([], []))
o = new(); o.post("start", 1, alive=True); o.post("stop", 1); o.settle(); o.hook("start", 1, sid="s1", lack="prompt", alive=False, born=0); eq("15 说的是早就结了的那一轮，也落", bool(o.doubt), True)

# 16 AD01：会话消息所见的记录里，已经有自己第一轮
for src in ("clear", "resume"):
    o = page(); o.phys = "s2"
    if src == "resume": o.line("start", 7)
    o.line("start", 8); o.post("session", src=src); o.settle(); o.post("start", 8, alive=True); o.settle()
    eq("16 %s：t8 在忙，合并不收" % src, (o.session(), o.turn and o.turn["no"], o.page(lambda: o.j.merge(o.j.wait[1]))), ("busy", 8, False))
    o.post("stop", 8); o.settle(); eq("16 %s：停了就闲，早先那轮不冒出来" % src, o.session(), "idle")
o = new(); k = kn(o); o.phys = "s2"; o.line("start", 1, k); o.post("session", src="clear"); o.post("start", 1, knock=k, alive=True); o.settle()
eq("16 带敲门开场：信算收到", o.j.letter["state"], "received")
# 恢复一个会话，开始那条钩子又坏了：记录里自己那一轮被当成历史，只能靠提醒和闸
o = page(); o.phys = "s2"; o.line("start", 7); o.line("start", 8); o.post("session", src="resume"); o.settle(); o.post("start", 8, lack="prompt", alive=True); o.settle()
eq("16 恢复、开始又坏：看着是闲的，闸挡着", (o.session(), o.page(lambda: o.j.merge(o.j.wait[1])), o.asked), ("idle", False, True))

# 17 AD02：裁判晚到，上一轮的停下、新一轮的开始和半截代码一眼看见
for how in ("钩子都好，已退", "开始坏了"):
    o = new(); k = kn(o); o.post("start", 1, alive=True); o.line("start", 1); o.line("end", 1, "done"); o.line("start", 2, k); o.code = 5
    if how[0] == "钩": o.post("stop", 1); o.post("start", 2, knock=k, alive=False)
    o.settle(); eq("17 %s：信算收到，没作废" % how, (o.j.letter["id"], o.j.letter["state"], o.session()), (k[0], "received", "busy"))
    o.code = 6; o.receipts.add(k[0]); o.line("end", 2, "done"); o.post("stop", 2); o.settle(); eq("17 %s：停下以后回执认，照查" % how, (o.j.letter["state"], bool(o.j.check)), ("done", True))

# 18 别的会话来的停下：没见过的，提醒、额度照记；见过的旧会话，切走以后才生的照记，切走以前的丢；会话都不切
o = new(); o.phys = "s2"; o.post("stop", 1, quota=True); eq("18 没见过的", (o.j.quota, o.notes, o.sid), (True, ["stop"], "s1"))
for born, want in ((99, (True, ["stop"], "s2")), (1, (False, [], "s2"))):
    o = new(); o.phys = "s2"; o.post("session", src="clear"); o.hook("stop", 9, sid="s1", alive=True, born=born, quota=True); eq("18 见过的旧会话，生于 %d" % born, (o.j.quota, o.notes, o.sid), want)
# 回到见过的旧会话，两条都坏；它完整停下，说额度用完
o = page(); o.phys = "s2"; o.post("session", src="clear"); o.settle(); o.phys = "s1"; o.post("session", src="resume", lack="path"); o.post("start", 9, lack="path", alive=True); o.page(lambda: o.j.merge(o.j.wait[1])); o.post("stop", 9, quota=True); o.settle()
eq("18 回到旧会话、两条都坏：额度照记，闸等人看", (o.j.quota, o.asked), (True, True)); o.press(); eq("18 按了继续就开", (o.asked, o.j.paused), (False, False))

# 19 AD05：同一轮里又送来当前这封信的敲门，只有记录写着：留到结轮时认
o = new(); k = kn(o); o.post("start", 1, alive=True); o.line("start", 1); o.line("start", 1, k); o.settle(); eq("19 先不认", o.j.letter["state"], "knocked")
o.post("stop", 1); o.settle(); eq("19 结轮时认，算办过一次", (o.j.letter["tries"], o.j.letter["lost"]), (1, 0))

# 20 AD06：停下先到，记录后来只有开始
o = page(); o.post("start", 5, lack="prompt", alive=True); o.post("stop", 5); o.line("start", 5); o.settle(); eq("20 直接进等停下", o.session(), "grace"); o.over(); eq("20 到时候就闲", o.session(), "idle")

# 21 AD07：活着，但明确比上次切换早：不切，提醒
o = new(); o.phys = "s2"; o.post("session", src="clear"); o.hook("start", 9, sid="s1", alive=True, born=1); o.settle(); eq("21 不切回去", (o.sid, o.session(), o.notes), ("s2", "idle", ["older"]))

# 22 AD08：查不出文件身份，留着开始；人的改约定、答题排在后面，暂停不排
o = new(); k = kn(o); o.blind = True; o.post("start", 1, knock=k, alive=True); o.human(lambda: o.j.contract_changed([])); o.settle()
eq("22 都先留着", (o.j.contract, o.j.letter["state"], len(o.inbox)), (1, "knocked", 2)); o.j.pause(); o.user = True; eq("22 暂停马上办", o.j.paused, True)
o.press(); eq("22 继续也排队", o.j.paused, True)
o.blind = False; o.settle(); eq("22 查得出了，先开始、后改约定、再继续", (o.j.contract, o.j.letter["state"], o.session(), o.j.paused), (2, "void", "busy", False))      # 信还没收到就暂停了，按规格作废

# 23 AD10：读不懂停住，按继续重新数三眼
o = new(); o.put("question", None, True); [o.look() for _ in range(3)]; eq("23 停", o.j.paused, True)
o.resume(); o.look(); eq("23 继续以后一眼，不停", (o.j.paused, o.bad_), (False, 1)); o.look(); o.look(); eq("23 又三眼，停", o.j.paused, True)

# 24 AD17：忙着的时候按 fresh：先结这一轮，再换启动号，再隔离
o = new()
for i in (1, 2): o.post("start", i, knock=kn(o), alive=True); o.post("stop", i); o.settle()
eq("24 两次没回执，来问你", o.j.wait[2], "noreceipt")
o.post("start", 3, alive=True); o.code = 4; o.close(); o.j.unstick(o.j.wait[1], "fresh", 9); o.leaving()
eq("24 当场：没有没结的轮，隔离着", (o.turn, o.isolated, o.j.launch), (None, True, 2)); o.settle(); eq("24 之后：新座位，闲，信敲了", (o.gen, o.session(), o.j.letter["state"], o.w.code), (2, "idle", "knocked", 4))

# 25 继续只算人看过的那几条
o = page(); o.j.pause(); o.user = True; o.settle(); o.post("start", 5, lack="prompt", alive=True); o.settle(); eq("25 你自己按的暂停，坏开始还没问过你", (o.j.paused, o.asked), (True, False))
o.press(); o.settle(); eq("25 按继续：你的暂停解了，没看过的不算看过", (o.j.paused, bool(o.doubt)), (False, True)); eq("25 到合并时再问", (o.page(lambda: o.j.merge(o.j.wait[1])), o.asked), (False, True))
o.press(); eq("25 看过了，开", (o.doubt, o.j.paused), ([], False))
# 裁判不在：坏开始和继续落在同一批
o = page(); w = o.j.wait[1]; o.j.pause(); o.user = True; o.settle(); seen = list(o.seen); o.add(("start", 5), dict(sid="s1", born=50, length=0, lack="prompt", alive=True)); o.add(lambda: o.resume(seen), {}, 51); o.settle(); o.code = 9; o.settle()
while o.j.check: res(o)
eq("25 同一批里坏开始、继续：半截代码不成页，停下来问", (o.j.wait, o.asked, o.j.done), (None, True, False))
# 问过一条，人还没按，又来一条：写给人看了就一起算；按的时候还没写出来的，留着
o = page(); o.post("start", 5, lack="prompt", alive=True); o.page(lambda: 1); o.post("start", 6, lack="prompt", alive=True); o.settle(); o.press(); eq("25 停着的时候又来一条，也写出来了：一起算看过", o.doubt, [])
o = page(); o.post("start", 5, lack="prompt", alive=True); o.page(lambda: 1); seen = list(o.seen); o.add(("start", 6), dict(sid="s1", born=70, length=0, lack="prompt", alive=True)); o.add(lambda: o.resume(seen), {}, 71); o.settle(); eq("25 按的时候还没写出来的：留着", (len(o.doubt), o.j.paused), (1, False))
o = page(); o.post("start", 5, lack="prompt", alive=True); o.page(lambda: 1); o.j.pause(); o.user = True; o.exited(); o.settle(); eq("25 客户端换了只开闸，你的暂停还在", (o.asked, o.j.paused), (False, True))
# 原件没删成，又收到一遍
o = page(); m = lambda op="start", **k: o.hook(op, 5, id="同一份", born=200, alive=True, **k); m(sid="s1", lack="prompt"); o.page(lambda: 1); o.press(); m(sid="s1", lack="prompt"); eq("25 同一份坏开始又收到：不重办", (o.doubt, o.reminds()), ([], []))
o = page(); m("stop", sid="别处", quota=True); o.j.quota = False; m("stop", sid="别处", quota=True); eq("25 同一份陌生停下又收到：额度不重记", (o.j.quota, o.notes), (False, ["stop"]))

o = page(); m("stop", sid="s1"); o.line("start", 5); o.settle(); eq("25 停下先到，记录后来写出开始：刚停下", o.session(), "grace"); m("stop", sid="s1"); o.settle(); eq("25 同一份停下又收到：不提前结轮", (o.session(), o.page(lambda: o.j.merge(o.j.wait[1]))), ("grace", False))
o = page(); o.hook("start", 5, sid="s1", alive=False, born=9); o.blind = True; o.tick(); o.blind = False; eq("25 隔的那一眼没读成记录：不算等过", (o.page(lambda: o.j.merge(o.j.wait[1])), o.j.done), (None, False)); o.settle(); o.tick(); eq("25 读成了，还是没有：等安静", (o.j.done, o.last_.lacks(o.ticks())), (False, "安静")); calm(o); eq("25 安静满了：问人", (o.j.done, o.asked), (False, True))

# 26 GPT 找到的：切回来以后已经开过新的一轮，历史里那一轮的开始才迟到。不能拿它结掉正干着的
for ended in (True, False):
    for born, what in ((1, "比切换早"), (99, "比切换晚")):
        o = page(); o.phys = "s2"; o.line("start", 7); ended and o.line("end", 7, "done"); o.post("session", src="resume"); o.post("start", 8, alive=True); o.settle()
        o.hook("start", 7, sid="s2", alive=False, born=born, length=9); o.settle(); o.over(); o.settle()
        eq("26 历史第 7 轮（写了结束=%s）的开始迟到，%s：第 8 轮还在忙，合并不收" % (ended, what), (o.session(), o.turn and o.turn["no"], o.page(lambda: o.j.merge(o.j.wait[1]))), ("busy", 8, False))
        o.post("stop", 8); o.settle(); eq("26 第 8 轮停了就闲", o.session(), "idle")
o = page(); o.phys = "s2"; o.line("start", 7); o.post("session", src="resume"); o.settle(); o.hook("start", 7, sid="s2", alive=False, born=1, length=1); o.settle(); eq("26 还没开过别的轮，可是明确比切换早：是历史", o.session(), "idle")
o = page(); o.phys = "s2"; o.line("start", 7); o.post("session", src="resume"); o.settle(); o.post("start", 7, alive=False); o.settle(); eq("26 切换那一刻正干着的，钩子等满走了：认", (o.session(), o.turn and o.turn["no"]), ("busy", 7))
# 裁判晚到：切换那条开始已经没人等，后面又写了它的结束和下一轮。它带的敲门要认，正干着的是下一轮
for src in (None, "resume"):
    o = new(); k = kn(o); o.phys = "s2"; o.line("start", 5); o.line("end", 5, "done"); o.line("start", 6, k); ln = len(o.log["s2"])
    if src: o.clock += 1; o.add(("session",), dict(sid="s2", born=o.clock, length=ln, src=src))
    o.clock += 1; o.add(("start", 6), dict(sid="s2", born=o.clock, length=ln, knock=k))
    o.line("end", 6, "done"); o.line("start", 7); o.settle()
    eq("26 晚到的裁判，切换靠%s：信算收到，第 7 轮在忙" % (src or "开始"), (o.j.letter["tries"], o.j.letter["lost"], o.turn and o.turn["no"], o.session()), (1, 0, 7, "busy"))

# 27 一条时间线：裁判离开时攒了一批，切走、又切回、开了第 8 轮。办第一条时不许把第 8 轮先读进来、跟着切走结掉
def put(o, op, no=None, **k): o.clock += 1; o.add((op, no), dict(k, sid=o.phys, born=o.clock, length=len(o.log.get(o.phys, []))))
for early in (False, True):                                             # early：回来那条会话消息来的时候，记录里已经写着第 8 轮
    for what, k in (("还活着", dict(alive=True)), ("等满走了", dict(alive=False)), ("缺 prompt", dict(alive=True, lack="prompt"))):
        o = page(); o.phys = "s2"; put(o, "session", src="clear"); o.phys = "s1"
        if early: o.line("start", 8)
        put(o, "session", src="resume")
        if not early: o.line("start", 8)
        put(o, "start", 8, **k); o.settle()
        eq("27 攒一批，第 8 轮的开始%s，记录%s：合并不收" % (what, "先写" if early else "后写"), (o.sid, o.page(lambda: o.j.merge(o.j.wait[1])), o.session() == "busy" or o.asked), ("s1", False, True))
# 同一个会话里，早生的活开始后到
o = page(); o.post("start", 8, alive=True); o.hook("start", 7, sid="s1", alive=True, born=1); eq("27 早生的后到：第 8 轮还是第 8 轮", (o.turn["no"], o.notes), (8, ["older"]))
o.hook("stop", 7, sid="s1", born=2); eq("27 早生的那一轮停了，第 8 轮还在忙", o.session(), "busy"); o.post("stop", 8); o.settle(); eq("27 第 8 轮停了就闲", o.session(), "idle")
# 回来那条会话消息坏了，s1 自己的开始是好的；早先切走的那条消息迟到
o = page(); o.phys = "s1"; o.hook("session", sid="s1", lack="path", src="resume", born=20); o.hook("start", 6, sid="s1", alive=True, born=21); o.hook("session", sid="s2", src="clear", born=11); eq("27 迟到的旧切换，不把人从 s1 带走", (o.sid, o.session()), ("s1", "busy"))
# 第 5 轮只有记录看见，迟到的切换把它结了；它自己的开始随后才到，比切换晚生
o = page(); o.line("start", 5); o.settle(); o.hook("session", sid="s3", src="clear", born=30); eq("27 只从记录看见的，随切走结了", (o.sid, o.session()), ("s3", "idle"))
o.hook("start", 5, sid="s1", alive=True, born=40, length=1); eq("27 它自己的开始更晚：在忙", (o.sid, o.session()), ("s1", "busy"))
# 压缩报的会话消息先到，同一轮的开始后到：压缩不是刚切过来，那条开始不算过去的事
o = page(); o.hook("session", sid="s2", src="compact", born=24, length=0); o.hook("start", 2, sid="s2", alive=True, born=22); eq("27 压缩先到、开始后到：在忙", (o.sid, o.session()), ("s2", "busy"))

# 28 提醒什么时候撤。坏的停下、会话消息：有一轮结掉，或者换了客户端。坏的开始：和闸一起
o = new(); o.post("start", 1, alive=True); o.post("stop", 1, lack="turn"); o.settle(); eq("28 坏的停下，提醒挂着", o.reminds(), ["stop"])
o.post("start", 2, alive=True); eq("28 又开一轮，前一轮结了：撤", o.reminds(), [])
o = page(); o.post("start", 6, lack="prompt", alive=True); o.post("session", lack="path"); o.press(); eq("28 没问过就按继续：都还在", o.reminds(), ["start", "session"])
o.page(lambda: 1); o.press(); eq("28 问过再按：只撤开始那一条", o.reminds(), ["session"])
o = page(); o.post("start", 6, lack="prompt", alive=True); o.post("start", 7, alive=True); o.post("stop", 7); o.settle(); eq("28 别的轮结了，坏开始的提醒还在", o.reminds(), ["start"])

# 29 最后按的作数。别的场面在 fuzz.py 的“定好的几串”里，这里只有模型摆得出的
o = page(); o.pause(); o.blind = True; o.press(); o.pause(); o.blind = False; o.settle(); eq("29 查不出文件身份时按继续、再按暂停：停着", (o.user, o.j.paused), (True, True))
o = page(); o.post("start", 5, lack="prompt", alive=True); o.page(lambda: 1); o.blind = True; o.press(); o.pause(); o.blind = False; o.settle(); eq("29 早按的继续照样消掉看过的坏开始，只是解不开晚按的暂停", (o.doubt, o.asked, o.user, o.j.paused), ([], False, True, True))
o.press(); eq("29 再按继续就开", o.j.paused, False)
# 30 继续说得出这一回消掉了哪几条；停着的时候又来的一条，写出来了也在里面
o = page(); o.post("start", 5, lack="prompt", alive=True); o.page(lambda: 1); o.post("start", 6, lack="prompt", alive=True); o.settle(); want = list(o.doubt); o.press(); eq("30 消掉的两条都说出来", (len(want), o.told), (2, want)); o.press(); eq("30 再按，没有可消的", o.told, [])
# 31 往回翻有上限。翻够了还什么都没碰到，是看不清：照坏开始落闸问人，不放行，也不留到下一眼。碰到了它自己的一行，就是在忙
def far(limit, lines, no=8, alive=False):
    o = page(); o.phys = "s2"; [o.line(*l) for l in lines]; o.far = limit; o.post("session", src="resume"); o.post("start", no, alive=alive); o.settle(); return o
long = [("start", 7)] + [("more", None)] * 9
for limit, want in ((None, False), (10, False), (3, True)):
    o = far(limit, long); eq("31 前一轮没写结束、翻不到头，上限 %s：问不问人" % limit, bool(o.doubt), want)
o = far(3, long); eq("31 看不清：合并不收，停下问人", (o.page(lambda: o.j.merge(o.j.wait[1])), o.asked, o.j.done), (False, True, False)); o.press(); calm(o); eq("31 你看过，按了继续：收", (o.page(lambda: o.j.merge(o.j.wait[1])), o.asked), (True, False))
o = far(3, long, alive=True); eq("31 看不清可是钩子还活着：在忙，不用问", (o.session(), o.turn["no"], o.doubt), ("busy", 8, []))
o = far(3, [("start", 8)] + [("more", None)] * 2); eq("31 碰到了它自己的一行：在忙，不用翻到头", (o.session(), o.turn["no"], o.doubt), ("busy", 8, []))
o = far(3, [(k, i, "done") for i in range(1, 6) for k in ("start", "end")]); eq("31 前面写着结束：没有它，等过一秒", (len(o.unheard), o.doubt), (1, [])); o.tick(); eq("31 放掉", (o.unheard, o.session()), ({}, "idle"))
# 31 看不清以后又开了别的轮、又换了记录：不崩，问过一次就开
o = far(1, long); o.post("start", 6, alive=True); o.line("start", 6); o.line("end", 6, "done"); o.post("stop", 6); o.settle(); eq("31 又开了一轮、停了：还问这一次", (o.page(lambda: 1), o.asked), (False, True)); o.press(); calm(o); eq("31 问过就开", o.page(lambda: o.j.merge(o.j.wait[1])), True)
o = far(1, long); o.files["s2"] = "s2'"; o.post("start", 9, alive=False); o.settle(); o.tick(); o.tick(); eq("31 又换了记录：不崩，还问这一次", (o.page(lambda: 1), o.asked), (False, True)); o.press(); calm(o); eq("31 换了记录，问过就开", o.page(lambda: o.j.merge(o.j.wait[1])), True)
# 32 缺会话号、可是报了记录路径的坏钩子：照它看见的长度截，和报了会话号的一样
for lack in ("session", "prompt"):
    o = page(); o.add(("start", 6), dict(sid="s1", born=90, length=0, lack=lack, alive=True)); o.line("start", 6); o.add(("session",), dict(sid="s1", born=91, length=1, src="compact")); eq("32 缺 %s：读到它看见的地方" % lack, o.upto(), 0)
# 33 隔离着的时候旧客户端的话、记录都不算；换代以后没有它留下的一轮
o = new()
for i in (1, 2): o.post("start", i, knock=kn(o), alive=True); o.post("stop", i); o.settle()
o.next = "s2"; o.j.unstick(o.j.wait[1], "fresh", 9); o.leaving(); o.post("start", 3, alive=True); o.line("start", 3); eq("33 隔离着：没有一轮", o.turn, None); o.settle(); eq("33 换代以后闲着，信敲了", (o.gen, o.session(), o.j.letter["state"]), (2, "idle", "knocked"))
# 34 留着的合并、返工，只办最后按的那一个，前面的说一声；点头一条一条攒着，都办
def do(o, what, rid=9):
    w = o.j.wait[1]; return o.page(dict(merge=lambda: o.j.merge(w), rework=lambda: o.j.ask_rework(w, rid), ack=lambda: o.j.ack(w, rid))[what], adds=what == "ack")
def waiting(how):
    o = page(); o.j.rework = {1: None, 2: None} if how == "欠两条点头" else {}
    if how == "查不出身份": o.blind = True
    elif how != "没写进记录": o.post("start", 5, alive=True); o.line("start", 5); o.post("stop", 5); o.line("end", 5, "done"); o.settle()
    else: o.post("start", 5, alive=False)
    return o
def through(o): o.blind = False; o.settle(); o.tick(); return calm(o)
for how in ("刚停下，还没安静满", "查不出身份"):
    for keys, want in ((("merge", "rework"), (False, [9], 1)), (("rework", "merge"), (True, [], 1)), (("merge", "rework", "merge"), (True, [], 2)), (("merge",), (True, [], 0))):
        o = waiting(how); got = [do(o, k) for k in keys]; through(o); eq("34 %s时按 %s：最后按的作数" % (how, "、".join(keys)), (o.j.done, list(o.j.rework), o.notes.count("replaced"), set(got), kept(o)), want + ({None}, []))
o = waiting("欠两条点头"); [do(o, "ack", n) for n in (1, 2)]; do(o, "merge"); through(o); eq("34 两条点头、再合并：都办，合并收下", (o.j.done, None in o.j.rework.values(), o.notes), (True, False, []))
o = waiting("没写进记录"); do(o, "merge"); through(o); eq("34 没写进记录时按 merge：安静满了还没写，不留了，停下问人", (o.j.done, kept(o), o.asked), (False, [], True))
o = waiting("刚停下，还没安静满"); do(o, "merge"); o.pause(); through(o); eq("34 留着的时候你按了暂停：不合并", (o.j.done, kept(o)), (False, []))
o = waiting("刚停下，还没安静满"); do(o, "merge"); o.code = 9; through(o); eq("34 留着的时候那一页换了：不合并", (o.j.done, kept(o)), (False, []))
o = waiting("没写进记录"); do(o, "merge"); o.post("start", 6, lack="prompt", alive=True); o.settle(); eq("34 留着的时候又来一条坏开始：不留了，停下问人", (o.j.done, kept(o), o.asked), (False, [], True))
# 35 答题选“先停下”：照答题排队，停算在按键那一刻，收下了才停
def asked(): o = new(); q(o); o.settle(); return o
for tail in (False, True):
    o = asked(); w = o.j.wait[1]; o.blind = True; h = o.hold(w); o.press(); tail and o.post("session", src="compact"); o.blind = False; o.settle(); eq("35 先停下、继续，后面又来消息=%s：不停着" % tail, (h["did"], o.user, o.j.paused), (True, False, False))
o = asked(); w = o.j.wait[1]; o.blind = True; o.press(); h = o.hold(o.j.wait[1]); eq("35 查不出身份时先不停", o.j.paused, False); o.blind = False; o.settle(); eq("35 继续把题换了号，对着旧题按的先停下没收下：不停，答复里说", (h["did"], o.j.paused), (False, False))
o = asked(); h = o.hold(o.j.wait[1]); eq("35 平常按：收下就停", (h["did"], o.user, o.j.paused), (True, True, True))
o = asked(); w = o.j.wait[1]; o.human(lambda: o.j.answer(w, "ok")); h = o.hold(w); eq("35 题早答完了：没收下，不停", (h["did"], o.j.paused), (False, False))
# 36 裁判重起、上一眼的样子取不到，一轮又正干着：等它停了再看
o = new(); k = kn(o); o.post("start", 1, knock=k, alive=True); o.settle(); o.code = 5; o.receipts.add(k[0]); o.reborn(False); o.settle(); eq("36 不把写了一半的给规格", (o.w.code, o.session(), o.j.letter["state"], bool(o.j.check)), (0, "busy", "received", False))
o.post("start", 1, alive=True); o.settle(); eq("36 中途又来一句，也不看", (o.w.code, o.j.letter["state"]), (0, "received")); o.code = 6; o.post("stop", 1); o.settle(); eq("36 停了：看最后留下的，信办完，照查", (o.w.code, o.j.letter["state"], bool(o.j.check)), (6, "done", True))
o = new(); o.post("start", 1, knock=kn(o), alive=True); o.settle(); o.reborn(False); o.post("start", 2, alive=True); o.settle(); eq("36 又开了一轮：前一轮结了，从这一轮开头看起", (o.view is None, o.turn["no"]), (False, 2))
# 37 记录在，可是读不了，钩子不知道多长：照坏钩子办，不当成 0，不崩
o = page(); o.phys = "s2"; o.line("start", 7); o.post("session", src="resume", lack="size"); o.settle(); eq("37 会话消息没带长度：没来，提醒一句", (o.sid, o.session(), o.notes), ("s1", "idle", ["session"]))
o.post("start", 8, alive=True, lack="size"); eq("37 开始没带长度：落闸，合并先问人", (o.session(), o.page(lambda: 1), o.asked), ("idle", False, True))
o = page(); o.phys = "s2"; o.post("session", src="startup"); o.post("start", 1, alive=True); eq("37 记录还不存在，长度写着 0：照常", (o.session(), o.notes), ("busy", []))

# 38 查不出文件身份的时候客户端退了：不当场换代，查得出了，先收它留下的话、再结、再换。电脑重启、按键的先后，见 fuzz.py 定好的几串
o = page(); o.post("start", 5, alive=True); o.blind = True; o.post("stop", 5, quota=True); o.exited(); eq("38 查不出的那一眼：不换代", (o.gen, o.j.quota), (1, False))
o.blind = False; o.settle(); eq("38 查得出了：额度记上，换了代", (o.gen, o.j.quota, o.session()), (2, True, "idle"))
# 39 记录先写，同一轮同一敲门只报到一次。第二次报到、不同的敲门或普通插话仍要单独认。
for mode in ("same", "twice", "other", "plain"):
    o = new(); door = kn(o) if mode != "plain" else None
    o.line("start", 7, door)
    o.post("start", 7, knock=None if mode == "other" else door, alive=True)
    if mode == "twice": o.post("start", 7, knock=door, alive=True)
    o.line("end", 7, "done"); o.records()
    eq("39 只有一次报到，停下通知丢了 " + mode, bool(o.last_.asks()), mode != "same")

# 40 stop 钩子确认仍在等待，上一轮插话已经改了代码。下一次敲门在记录里先出现。
for edit in (True, False):
    o = new()
    old = kn(o)
    o.post("start", 1, alive=True)
    if edit: o.code = 5
    o.post("stop", 1, barrier=True)
    eq("40 停下放行前，先核对旧信 " + str(edit), o.j.letter["state"], "void" if edit else "knocked")
    o.line("start", 2, old)
    o.records()
    eq("40 记录先到不复活旧信 " + str(edit), o.j.letter["state"], "void" if edit else "received")

# 41 信在停下前已经收了，计数仍是一次。只在确认停下时立刻淘汰已经改过的版本。
for edit in (True, False):
    for barrier in (True, False):
        o = new()
        o.post("start", 1, knock=kn(o), alive=True)
        if edit: o.code = 5
        o.post("stop", 1, barrier=barrier)
        eq("41 已接信 %s %s" % (edit, barrier), (o.j.letter["state"], o.j.letter["tries"]),
           ("void" if barrier and edit else "new", 1))

# 42 高档启动后改约定，比较进度从头算，实际档位没降。即使有可疑的开始，
# 下一步只是等人解围，不会收走客户端。明说另开一代才回原档。
o = fail_ready(); res(o, stage="checks", fails={"k1"}); calm(o)
eq("42 确实升过一档", (o.j.launch, o.j.upgraded), (2, True))
o.j.contract_changed([])
o.j.todo.clear(); o.j.letter = None
o.j.last = dict(key=o.j.key(), stage="checks", judged=True, fails={"k1"}, open=set())
eq("42 改约定后没有再次换代的风险", (o.j.upgraded, o.risky()), (False, False))
a = o.j.step()
eq("42 高档再卡住时等人", (a, o.j.launch, o.j.wait and o.j.wait[2]), ("ask", 2, "noprogress"))
if o.j.wait:
    o.j.unstick(o.j.wait[1], "fresh", "重开")
    eq("42 主动重开才回原档", (o.j.launch, o.w.no_upgrade), (3, False))

print("不对的 %d 处" % wrong); sys.exit(wrong > 0)
