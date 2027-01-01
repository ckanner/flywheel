#!/usr/bin/env python3
"""让小模型自己捣乱，把每一次问裁判的话、它的回答、答完以后的现状原样写出来，给 Go 那边逐步对照。

  python3 lockstep.py <从第几个种子> <几个> [分几段]     写到标准输出

分几段默认和小模型一样是 2。0 是不分段：没有“整体再查一遍”，过了就交付。小的事都走这一种。

不改 next_step.py，只在外面包一层。每行一个 JSON：
  ["W", 种子, 分几段]                          新的一串
  [方法, 参数, 裁判看得到的, 返回, 选择, 整个现状]
                                               回执给的是开发真写过的全部编号，问哪封查哪封
  ["E", 种子]                                  这一串真的走完了
  ["T", 串数]                                  全写完了。没有这一行就是中途断了
"""
import json
import random
import sys

import next_step as m

out = []
depth = 0
items = lambda L: " ".join("%s:%s" % i for i in L)
key = lambda k: "-" if k is None else "%d/c%d/t%d/%d" % k
group = lambda s: "nil" if s is None else "{%s}" % " ".join(sorted(s))


def wait(w):
    if not w: return "-"
    kind, n, arg = w
    return "%s#%d %s" % (kind, n, key(arg) if kind == "deliver" else arg or "")


MAILBOX = dict(knocked="有效", received="有效", new="有效", void="作废", done="已办")


def choice(j):
    """看得见的：等什么、信箱里那封信写着什么、敲的是哪一次、在查哪一份、第几次启动。"""
    L, c = j.letter, j.check
    letter = "-" if not L else "%d[%s]%s k%s" % (L["id"], items(L["items"]), MAILBOX[L["state"]], L.get("knock", ""))
    return "wait=%s letter=%s check=%s launch=%d seg=%d done=%d" % (wait(j.wait), letter, "%d@%s" % (c[0], key(c[1])) if c else "-", j.launch, j.seg, j.done)


def state(j):
    L, r = j.letter, j.last
    nums = lambda xs: ",".join(map(str, xs))
    letter = "-" if not L else "%s %s l%d t%s %d %d knocks=%s used=%s turns=%s" % (L["state"], key(L["key"]), L["launch"], L["turn"] or "", L["tries"], L["lost"],
                                                                         nums(L["knocks"]), nums(L["used"]), nums(L["turns"]))
    last = "-" if not r else "%s %s %s %s %d" % (key(r["key"]), r["stage"], group(r["fails"]), group(r["open"]), r["judged"])
    return "p%d q%d c%d todo=[%s] letter=%s last=%s open=%s fails=%s base=%s %s %s up=%d rework={%s} ruled=%s n=%d" % (
        j.paused, j.quota, j.contract, items(j.todo), letter, last, group(j.open), group(j.fails), *map(group, j.base), j.upgraded,
        " ".join("%s=%s" % (k, key(v)) for k, v in sorted(j.rework.items(), key=lambda x: str(x[0]))), group(j.ruled), j.n)


def seen(j):
    w, L = j.w, j.letter
    return dict(code="c%d" % w.code, table="t%d" % w.table, session=w.session, question=w.question or 0,
                dispute=[w.dispute[0], w.dispute[1], w.dispute[2]] if w.dispute else None,
                receipts=sorted(w.receipts), lost=bool(L and L["state"] == "knocked" and w.lost(L)))


def emit(j, op, args, before, ret):
    if isinstance(ret, bool) or op == "step": pass
    else: ret = None
    args = [a if isinstance(a, (int, str, bool, list, dict)) or a is None else str(a) for a in args]
    out.append(json.dumps([op, args, before, ret, choice(j), state(j)], ensure_ascii=False))


class Recorder(m.Judge):
    def __setattr__(s, name, value):
        outside = depth == 0 and name == "quota" and "n" in s.__dict__ and "base" in s.__dict__
        before = seen(s) if outside else None
        object.__setattr__(s, name, value)
        if outside: emit(s, "quota_back", [], before, None)


def wrap(name):
    real = getattr(m.Judge, name)

    def call(s, *args):
        global depth
        if depth: return real(s, *args)
        before = seen(s); depth += 1
        try: ret = real(s, *args)
        finally: depth -= 1
        if name == "check_done": args = (args[0], args[1]["stage"], sorted(args[1]["fails"]), sorted(args[1]["open"]))
        emit(s, name, args, before, ret)
        return ret
    setattr(Recorder, name, call)


for name in "step turn_started turn_stopped check_done appeal_reply quota_out pause resume answer contract_changed unstick ack ask_rework repage merge restart".split():
    wrap(name)


def main(first, n, segments):
    m.Judge = Recorder; m.SEGMENTS = segments
    done = 0
    plans = [(seed, 0, text.split()) for seed, text in m.SCRIPTS] if first == 0 else []
    plans += [(seed, random.Random(seed).randint(5, 150), ()) for seed in range(first, first + n)]
    for seed, steps, script in plans:
        out.append('["W", %d, %d]' % (seed, segments))
        m.World(seed, steps).run(script)
        out.append('["E", %d]' % seed); done += 1
        if len(out) > 5000: sys.stdout.write("\n".join(out) + "\n"); out.clear()
    out.append('["T", %d]' % done)
    sys.stdout.write("\n".join(out) + "\n")


if __name__ == "__main__":
    main(int(sys.argv[1]), int(sys.argv[2]), int(sys.argv[3]) if len(sys.argv) > 3 else m.SEGMENTS)
