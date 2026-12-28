#!/usr/bin/env python3
"""验证 tech-design.md 第 5.1、5.4、5.5、5.9 节规则的小模型。不是引擎代码。

分三块，互相不借用对方的结论：
  Judge  只看落了盘的现状决定下一步，就是 5.1 那张表
  World  捣乱的环境：开发、评审、你、崩溃、丢掉的敲门、迟到和重复的通知、额度
  Truth  独立记账，只从 World 里真的发生过的事记：欠着开发哪些事、哪一份真的查过、
         哪些意见还开着、你点过头没有、有没有进展

  python3 next_step.py [次数]     随机捣乱，再换成正常环境看能不能走到交付
  python3 next_step.py --mutate   逐条改坏规则，确认抓得住
"""
import random
import sys

SEGMENTS = 2                 # 分几段；之后还有一次整体检查，记作 SEGMENTS + 1
RULES = """wait_means_wait grace confirm_first stale_letter todo_kept receipt receipt_resets tries_by_turn lost_in_a_row key_segment
 pause_stops_check revive withdraw_own kept_asks same_fail no_close recur upgrade_remembers one_upgrade carry_open
 page_bound page_number ack_needed ack_bound question_number decision_number contract_clears letter_version dropped_gone
 user_resets quota_apart dispute_checked turn_id knock_code attempt_id appeal_new_id latest_only old_check_stops told_once
 pass_counts ruling_told ruled_once ruling_expires ruling_closes receipt_by_id
 late_ok void_new turn_once wait_sticks quota_stops_check void_exhausted""".split()
ON = dict.fromkeys(RULES, True)
RARE = ("receipt_resets", "recur", "pass_counts")           # 要很巧才撞上的，多跑十倍
SCRIPTS = [                                  # 评审时找出来的几串动作，每次先照着走一遍，再走到交付
    (9182, "收到 只解释 查完 收到 申诉 你来解围 收到 只改对应表 查完 收到 只改对应表 查完 收到 只改对应表 查完 收到 申诉"),
    (38, "收到 只解释 查完 收到 申诉 评审回复 你来解围 收到 暂停 改约定 办完 继续 收到"),
    (16, "收到 只解释 查完 收到 申诉 评审回复 你来解围 收到 提问 答题 收到 申诉"),
    (52, "收到 只解释 查完 收到 申诉 评审回复 你来解围 改约定 收到 只解释 收到 申诉 评审回复 你来解围 收到"),
    # 迟到的敲门：裁判以为没送到、又敲了一次，前一次后来才到
    (1, "卡在路上 迟到的到了 暂停 办完 继续"),                  # 正办着的时候暂停，回执要认，不能再派一遍
    (0, "收到 没交回执 卡在路上 迟到的到了 没交回执 收到 办完"),  # 原来第三次会拿到有效的信
    (1, "卡在路上 收到 提问 迟到的到了 办完 答题")]              # 等你答题的时候，迟到的那次不能把信办了


class Broken(Exception):
    pass


class Judge:
    """裁判。除了正在跑的进程，字段都落了盘。"""

    def __init__(s, w):
        s.w = w
        s.paused = s.quota = s.done = False      # 暂停、等额度、等别的，三样分开记，互不覆盖
        s.wait = None                            # (哪一种, 编号, 别的)：question、appeal 意见、dispute 意见、stuck 原因、deliver 份
        s.seg = s.contract = s.launch = 1
        s.todo = [("start", 1)]                  # 还没办的事。有回执才划掉
        s.letter = None                          # dict(id, items, key, launch, state, knock, knocks, used, turn, turns, tries, lost)
        s.last = None                            # 最近查完的一次：dict(key, stage, fails, open, judged)。更早的只留记录，不拿来判断
        s.old = {}                               # 只在改坏 latest_only 时用
        s.check = None                           # 正在查的那一次：(第几次, 份)
        s.open = set(); s.fails = set()          # 还开着的评审意见；最近一次没过的检查
        s.base = None, set(), set()              # 判进展用：上次没过的检查、上次开着的意见、关掉过的意见
        s.meters = {}
        s.upgraded = False; s.rework = {}        # 返工：编号 -> 你是对着哪一份点的头
        s.ruled = set()                          # 各执一词、你已经定了听评审的
        s.n = 0

    def num(s): s.n += 1; return s.n
    def key(s): return (s.seg if ON["key_segment"] else 0, s.w.code, s.w.table, s.contract)

    def add(s, *items):
        for i in items:
            if i not in s.todo: s.todo.append(i)

    def item(s, p): return ("ruled" if p in s.ruled and ON["ruling_told"] else "fix", p)      # 你定过的，标在这条意见上一起送
    def tell(s, problems): s.add(*[s.item(p) for p in sorted(problems)])
    def retag(s): s.todo = [s.item(i[1]) if i[0] in ("fix", "ruled") else i for i in s.todo]

    def new_version(s):
        """约定换版：答题也好，改约定也好，都走这里。上一版里你的裁定跟着失效。"""
        s.contract += 1; s.from_scratch()
        if ON["ruling_expires"]: s.ruled = set(); s.retag()
    def stop_check(s):
        if s.check: s.check = None; s.w.check_stopped()

    def ask(s, *wait): s.stop_check(); s.wait = wait; return "ask"

    def from_scratch(s):                         # 你插了手，从头比、从头数
        if not ON["user_resets"]: return
        s.meters = {}
        s.base = None, set(), set(); s.upgraded = False
        if s.letter: s.letter["tries"] = s.letter["lost"] = 0

    # ---- 5.1 那张表 ----
    def step(s):
        w = s.w
        if s.done: return None
        if not ON["wait_sticks"] and s.wait and s.wait[0] == "question": s.wait = None      # 题只有你答了、或者约定换版了才收
        s.read_receipt()
        L = s.letter; waiting = s.paused or s.quota or s.wait
        # 0 没在办的信（敲过没收到的，收到过没办完的），只要在等、或者过期了，马上作废。作废不算送，什么时候都能做
        if L and ON["stale_letter"] and (L["state"] == "knocked" or L["state"] == "new" and ON["void_new"]) and (
                waiting or L["items"] != s.todo or L["key"] != s.key() or L["launch"] != s.launch or
                ON["void_exhausted"] and w.session != "busy" and L["tries"] >= 2):
            L["state"] = "void"
            if not ON["todo_kept"]: s.todo = [i for i in s.todo if i not in L["items"]]
        # 1 在等。交付页只对摆出来的那一份有效，变了就撤下来
        if s.wait and s.wait[0] == "deliver" and s.wait[2] != s.key() and ON["page_bound"]: s.wait = None; return "unpage"
        if waiting and ON["wait_means_wait"]: return None
        # 2 会话在忙，或者刚按了 Esc、还在那一分钟里
        if w.session == "busy" or (w.session == "grace" and ON["grace"]): return None
        # 3 有没处理的问题。旧约定下提的作废：信没回执，它还会再看一遍
        if w.question:
            ver, w.question = w.question, None
            if ver != s.contract and ON["contract_clears"]: return "drop"
            return s.ask("question", s.num(), None)
        # 4 有申诉
        if w.dispute:
            (p, proof, ver), w.dispute = w.dispute, None
            if ON["dispute_checked"] and (p not in s.open or ver != s.contract) or ON["ruled_once"] and p in s.ruled or proof == "不成立":
                if L and L["state"] == "new": L["tries"] += 1               # 不成立的申诉不算理由
                return "reject"
            if proof == "核对不了": return s.ask("dispute", s.num(), p)
            s.ask("appeal", s.num(), p); w.appeal_started(*s.wait[1:]); return "appeal"
        # 5 敲过门，还没确认收到
        if L and L["state"] == "knocked":
            if ON["confirm_first"] and not w.lost(L): return None
            L["lost"] += 1; L["state"] = "new"
            if L["lost"] >= 3: return s.ask("stuck", s.num(), "nodoor")
        # 6 还有事要交给它
        if s.todo:
            same = L and L["items"] == s.todo and L["launch"] == s.launch
            if same and L["tries"] >= 2: return s.ask("stuck", s.num(), "noreceipt")
            if not (same and L["state"] == "new" and L["key"] == s.key()):      # 过期的在第 0 条已经作废；这里换一封，次数照样接着数
                if L and L["state"] != "done": L["state"] = "void"
                s.letter = dict(id=s.num(), items=list(s.todo), launch=s.launch, turn=None, turns=[], knocks=[], used=[], tries=L["tries"] if same else 0, lost=L["lost"] if same else 0)
                L = s.letter
            L.update(key=s.key(), state="knocked", knock=s.num()); L["knocks"].append(L["knock"])
            if not ON["tries_by_turn"]: L["tries"] += 1
            w.knock(L); return "knock"
        # 7 最近查完的不是这一份
        k = s.key(); r = s.last if s.last and s.last["key"] == k else None if ON["latest_only"] else s.old.get(k)
        if s.check and s.check[1] != k and ON["old_check_stops"]: s.stop_check()       # 在查的是旧的一份
        if r is None:
            if s.check: return None
            s.check = (s.num(), k); w.check_started(s.check[0]); return "check"
        # 8、9 没过
        if r["stage"] != "pass":
            if r["judged"]: w.truth.unchanged(); stuck = True
            else: r["judged"] = True; stuck = s.no_better(r); w.truth.judged(stuck)
            s.tell(r["fails"] | r["open"] if ON["told_once"] else s.fails | s.open)
            return s.no_progress() if stuck else "return"
        # 10 全过了
        cleared(s.meters)
        if ON["pass_counts"]: s.base = None, set(), s.base[1] | s.base[2]      # 全过也是一轮：开着的都算关了，再冒出来就是复发
        s.open = set(); s.fails = set()
        if ON["ruling_closes"]: s.ruled = set()
        if s.seg <= SEGMENTS:
            s.meters = {}
            s.seg += 1; s.base = None, set(), set(); s.upgraded = False
            if s.seg <= SEGMENTS: s.launch += 1; w.new_session(); s.add(("start", s.seg))
            return "segment"
        s.wait = ("deliver", s.num(), k); return "deliver"

    def no_better(s, r):
        """5.4。检查和评审分开比。"""
        checks, left, closed = s.base
        if r["stage"] == "checks":
            s.fails = set(r["fails"]); s.base = set(r["fails"]), left, closed
            improved, relapsed = measure_step(s.meters, r.get("readings", []), checks or set())
            if relapsed: return True
            if improved: return False
            return ON["same_fail"] and checks is not None and checks <= r["fails"]
        cleared(s.meters)
        s.fails = set(); s.open = set(r["open"])
        if ON["ruling_closes"]: s.ruled &= s.open                       # 评审说解决了的，你的裁定也跟着撕掉
        gone = left - r["open"]; back = r["open"] & closed
        s.base = None, set(r["open"]), (closed | gone) - r["open"]
        return bool(ON["no_close"] and left and not gone or ON["recur"] and back)

    def no_progress(s):
        # 只有批准时明确列出的同一家高档可以自动启用。
        if getattr(s.w, "no_upgrade", False) is True:
            return s.ask("stuck", s.num(), "noprogress")
        if not s.upgraded or not ON["one_upgrade"]:
            s.upgraded = True; s.launch += 1; s.w.new_session()
            if ON["carry_open"]: s.tell(s.open | s.fails)                  # 新会话什么都没见过，没关的全给它
            if not ON["upgrade_remembers"]: s.base = None, set(), set()
            return "upgrade"
        return s.ask("stuck", s.num(), "noprogress")

    def drop(s, p):
        """这条不用改了：评审撤回、你说听开发的、或者新约定里删掉了。"""
        s.open.discard(p); s.base[1].discard(p); s.base[2].discard(p)
        s.todo = [i for i in s.todo if i not in (("fix", p), ("ruled", p))]; s.ruled.discard(p)

    def withdraw(s, p):
        """只关这一条。它针对的那一份要是没别的意见了，从没做完的步骤接着查，不是直接算过。"""
        s.drop(p)
        if not ON["withdraw_own"]: s.last = dict(key=s.key(), stage="pass", fails=set(), open=set(), judged=False); return
        if s.last and p in s.last["open"]:
            s.last["open"] = s.last["open"] - {p}
            if not s.last["open"]: s.last = None

    # ---- 外面来的事。只改现状，下一步由上面的表定 ----
    def read_receipt(s):
        L = s.letter
        if L and L["state"] in ("knocked", "received", "new") and s.w.session != "busy" and (L["id"] in s.w.receipts or not ON["receipt"] and L["state"] == "new"):
            L["state"] = "done"; handled = {i[1] for i in L["items"] if i[0] in ("fix", "ruled")}      # 意见按编号划，不管标没标裁定
            s.todo = [i for i in s.todo if i not in L["items"] and not (ON["receipt_by_id"] and i[0] in ("fix", "ruled") and i[1] in handled)]
            if ON["receipt_resets"]: L["tries"] = L["lost"] = 0

    def turn_started(s, turn, letter, knock):
        """一轮开始，原文里有这封信的敲门。这封信敲过的哪一次都算：以为没送到、又敲了一次，前一次后来才到，办的还是这封信。"""
        L = s.letter
        if not (L and L["id"] == letter): return
        if ON["late_ok"]: ok = L["state"] in ("knocked", "new") and (knock in L["knocks"] or not ON["knock_code"])
        else: ok = L["state"] == "knocked" and (knock == L["knock"] or not ON["knock_code"])
        if ok and turn in L["turns"] and ON["turn_once"]: ok = False            # 同一轮的通知又来一次
        if ok:
            L.update(state="received", turn=turn); L["turns"].append(turn); L["used"].append(knock)
            if ON["lost_in_a_row"]: L["lost"] = 0

    def turn_stopped(s, turn, excused):
        L = s.letter
        if L and L["state"] == "received" and (L["turn"] == turn or not ON["turn_id"]):
            L["state"] = "knocked" if ON["late_ok"] and L["knock"] not in L["used"] else "new"      # 这一轮是迟到的那次敲出来的：最新敲的那次还在路上，接着等它，不再敲
            if not excused and L["id"] not in s.w.receipts and ON["tries_by_turn"]: L["tries"] += 1

    def check_done(s, n, out):
        if s.check and (s.check[0] == n or not ON["attempt_id"]): s.last = s.old[s.check[1]] = dict(out, key=s.check[1], judged=False); s.check = None

    def appeal_reply(s, n, kept):
        if not s.wait or s.wait[:2] != ("appeal", n): return
        p, s.wait = s.wait[2], None
        if not kept: s.withdraw(p)
        elif ON["kept_asks"]: s.wait = ("dispute", s.num(), p)

    def quota_out(s):
        if ON["quota_apart"] or not (s.wait or s.paused): s.quota = True
        if s.quota and ON["quota_stops_check"]: s.stop_check()                # 等额度也是等：正在查的停掉，恢复了重查

    def pause(s):
        s.paused = True
        if ON["pause_stops_check"]: s.stop_check()

    def resume(s):
        s.paused = False
        if s.wait and s.wait[0] == "question": s.wait = ("question", s.num(), None)      # 没定的题换号重摆

    def answer(s, qid, how):
        if not s.wait or s.wait[0] != "question" or s.paused or (ON["question_number"] and s.wait[1] != qid): return False
        if how == "hold": s.pause(); return True
        s.new_version(); s.wait = None; s.add(("answer", qid)); return True

    def contract_changed(s, dropped):
        """你批准了新的一版。旧题、旧申诉、旧交付页、旧的进展记录一次清掉；没关的意见带过来，删掉的作废。"""
        s.new_version(); s.stop_check(); s.add(("contract", s.contract))
        if ON["dropped_gone"]:
            for p in dropped: s.drop(p)
        if s.wait and ON["contract_clears"]:
            if s.wait[0] == "appeal": s.w.appeal_stopped()
            s.wait = None

    def unstick(s, qid, how, word):
        """卡住了、或者各执一词，你来定。一样认题号。"""
        if not s.wait or s.wait[0] not in ("stuck", "dispute") or s.paused or (ON["decision_number"] and s.wait[1] != qid): return False
        (why, _, arg), s.wait = s.wait, None
        s.from_scratch()
        if why == "dispute":
            if how == "dev": s.withdraw(arg)
            else: s.ruled.add(arg); s.retag(); s.tell({arg})
            return True
        if how == "fresh": s.launch += 1; s.w.new_session(); s.tell(s.open | s.fails)
        s.add(("word", word)); return True       # 原来没办完的一件不少，都还在

    def on_page(s, page): return bool(s.wait and s.wait[0] == "deliver" and not s.paused and (s.wait[1] == page or not ON["page_number"]) and (s.wait[2] == s.key() or not ON["page_bound"]))

    def ack(s, page, rid):
        if not s.on_page(page): return False
        s.rework[rid] = s.key(); return True

    def ask_rework(s, page, rid):
        if not s.on_page(page): return False
        s.wait = None; s.rework[rid] = None; s.from_scratch(); s.add(("rework", rid)); return True

    def repage(s, page):
        """合入目标分支以后有了新内容，先前在交付页上点的头不再算。"""
        if not s.on_page(page): return False
        s.rework = dict.fromkeys(s.rework)
        s.wait = ("deliver", s.num(), s.key())
        return True

    def merge(s, page):
        if not s.on_page(page) or (ON["ack_needed"] and any(k != s.key() if ON["ack_bound"] else not k for k in s.rework.values())): return False
        s.wait = None; s.done = True; return True

    def restart(s):
        """进程全没了，落盘的还在。"""
        if not ON["revive"]: return
        s.check = None
        if s.wait and s.wait[0] == "appeal":     # 重新问一次评审，是新的一次，旧的那次再有回复也不收
            if ON["appeal_new_id"]: s.wait = ("appeal", s.num(), s.wait[2])
            s.w.appeal_started(*s.wait[1:])


class Truth:
    """独立记账。只记 World 里真的发生过的事，不读裁判的待办、意见和进展。"""

    def __init__(t, w):
        t.w = w
        t.due = {("start", 1)}                   # 欠着开发、还没办的
        t.last = None, None                      # 真的查完的最近一次：哪一份，结果
        t.open = set(); t.fails = set(); t.dead = set()
        t.rounds = []; t.checks = None; t.upgrades = 0
        t.acked = {}; t.pages = {}; t.must_ask = None; t.ruled = set()
        t.pending = None                         # 摆出来、还没人答的：question dispute stuck appeal deliver。只在真的答了、撤了的时候清

    def real(t): return (t.w.seg, t.w.code, t.w.table, t.w.contract)
    def latest(t): return t.last[1] if t.last[0] == t.real() else None
    def passed(t): return (t.latest() or {}).get("stage") == "pass"
    def unacked(t): return [i for i, k in t.acked.items() if k != t.real()]
    def waiting(t): return t.w.paused or t.w.quota or t.pending

    def free(t, what):
        w = t.w
        if t.waiting(): raise Broken("在等的时候" + what)
        if t.must_ask: raise Broken("评审坚持原来的意见，没问你就" + what)
        if w.session == "grace": raise Broken("刚按了 Esc，还没等你说话就" + what)
        if w.session == "busy": raise Broken("它正忙就" + what)

    def tag(t, p): return ("ruled" if p in t.ruled else "fix", p)
    def handled(t, items):
        """开发真的办完了一封信：里面的每件事都不再欠，意见换没换标都算。"""
        for i in items: t.due -= {i} if i[0] not in ("fix", "ruled") else {("fix", i[1]), ("ruled", i[1])}

    def retag(t): t.due = {t.tag(i[1]) if i[0] in ("fix", "ruled") else i for i in t.due}
    def new_version(t): t.w.contract += 1; t.ruled = set(); t.retag(); t.user()
    def user(t): t.rounds = []; t.checks = None; t.upgrades = 0; t.w.unanswered = t.w.lost_run = 0
    def all_open(t): t.due |= {t.tag(p) for p in t.open | t.fails}            # 新会话：没关的全要给它
    def found(t, out): t.due |= {t.tag(p) for p in out["fails"] | out["open"] - t.dead}
    def kill(t, p): t.dead.add(p); t.open.discard(p); t.due -= {("fix", p), ("ruled", p)}; t.ruled.discard(p)

    def letter_read(t, x):
        if t.w.unanswered >= 2 and x["batch"] == t.w.batch: raise Broken("两次都没回执，迟到的敲门又给了第三次机会")
        if t.waiting() or x["real"] != t.real(): raise Broken("开发读到了过期的信")
        got = set(x["items"])
        if got - t.due: raise Broken("信里有不该再办的事：" + str(sorted(got - t.due, key=str)[0][0]))
        if t.due - got: raise Broken("信里漏了事：" + str(sorted(t.due - got, key=str)[0][0]))

    def judged(t, stuck):
        out = t.latest()
        if not out or out["stage"] == "pass": raise Broken("拿别的一份的结果来判进展")
        if out["stage"] == "checks":
            want = t.checks is not None and not (t.checks - out["fails"])
            t.checks = out["fails"]; t.fails = set(out["fails"])
        else:
            cur = out["open"] - t.dead; prev = t.rounds[-1] - t.dead if t.rounds else set()
            want = bool(prev and prev <= cur) or any(p in r for p in cur - prev for r in t.rounds)
            t.rounds.append(cur); t.checks = None; t.fails = set(); t.open = set(cur)
            t.ruled = {p for p in t.ruled if p in cur}
        if want and not stuck: raise Broken("没进展，却当成有进展")
        if stuck and not want: raise Broken("有进展，却当成卡住")
        t.found(out)

    def unchanged(t):
        if t.due: raise Broken("还有事没办完，就判了没进展")
        if not t.latest() or t.passed(): raise Broken("和最近查的那次不是同一份，却判了没进展")
        t.found(t.latest())

    def saw(t, a):
        """裁判刚走了一步 a。"""
        w = t.w; j = w.j
        if a == "upgrade":
            t.upgrades += 1
            if t.upgrades > 1: raise Broken("没问你就升了两次档")
            t.all_open()
        if a in ("segment", "deliver"):
            if not t.passed(): raise Broken("没查过的当成过了")
            if t.must_ask: raise Broken("评审坚持原来的意见，没问你就当成过了")
            if t.due: raise Broken("还有事没办完，就当成过了")
            t.open = set(); t.fails = set(); t.ruled = set(); t.rounds.append(set()); t.checks = None
        if a == "segment":
            w.seg += 1; t.rounds = []; t.checks = None; t.upgrades = 0
            if w.seg <= SEGMENTS: t.due.add(("start", w.seg))
        if a == "deliver": t.pages[j.wait[1]] = t.real()
        if a in ("ask", "appeal", "deliver"): t.pending = j.wait[0]           # 裁判摆出来的那张卡片
        if a == "unpage": t.pending = None
        if a == "drop" and w.asked == w.contract: raise Broken("现在这版的问题没问你")
        if a == "reject":
            p, proof, ver = w.claimed
            if p in t.open and p not in t.ruled and ver == w.contract and proof != "不成立": raise Broken("该受理的申诉没受理")
        if a == "appeal" and w.claimed[0] in t.ruled: raise Broken("你已经定过的，又去问评审")
        if a == "ask":
            kind, _, arg = j.wait
            if kind == "dispute" and arg not in t.open: raise Broken("拿已经关掉的意见来问你")
            if kind == "dispute" and arg in t.ruled: raise Broken("你已经定过的，又来问你")
            if kind in ("question", "dispute") and w.asked != w.contract: raise Broken("拿旧约定下的问题来问你")
            if arg == "noreceipt" and w.unanswered < 2: raise Broken("没给够两次机会，就说它不交回执")
            if arg == "nodoor" and w.lost_run < 3: raise Broken("没有连着三次送不到，就说没门可敲")

    def merged(t, page):
        if t.pages.get(page) != t.real(): raise Broken("你确认的是旧的一份，交付了新的")
        if not t.passed(): raise Broken("交付了没查过的")
        if t.due: raise Broken("交付时还有事没办：" + sorted(t.due, key=str)[0][0])
        if t.unacked(): raise Broken("返工你还没对着这一份点头就交付了")


class World:
    def __init__(w, seed, steps):
        w.r = random.Random(seed); w.steps = steps; w.good = False; w.trace = []
        w.code = w.table = 0; w.codes = [0]; w.contract = w.seg = 1; w.paused = w.quota = False
        w.session = "idle"; w.turn = None; w.door = []; w.n = 0; w.epoch = 0
        w.receipts = set(); w.question = None; w.dispute = None       # 开发写在文件夹里的
        w.running = None; w.appealing = None; w.late = []; w.hooks = []; w.questions = set(); w.decided = []; w.asked = w.claimed = None
        w.unanswered = w.lost_run = 0; w.batch = None; w.letters = {}
        w.truth = Truth(w); w.j = Judge(w)

    def num(w): w.n += 1; return w.n

    # ---- 裁判叫得到的 ----
    def knock(w, L):
        t = w.truth; t.free("敲了门")
        batch = (frozenset(L["items"]), L["launch"])
        if batch != w.batch: w.batch = batch; w.unanswered = w.lost_run = 0
        if w.letters.setdefault(L["id"], t.real()) != t.real(): raise Broken("同一封信，换了一份代码又送")
        if w.unanswered >= 2: raise Broken("两次都没回执，还接着敲")
        x = dict(L=L, code=L["knock"], items=list(L["items"]), batch=batch, real=t.real(), epoch=w.epoch, lost=not w.good and w.r.random() < .2, slow=False)
        # 前一次还在路上、它那封信也还有效，就不该再敲。信已经作废或办完的不算：到了只会读到“不用做”
        if any((y["batch"], y["real"], y["epoch"]) == (batch, x["real"], w.epoch) and not (y["lost"] or y["slow"]) and y["L"]["state"] not in ("void", "done") for y in w.door): raise Broken("上一次敲门还没确认，同一批事又敲了一次")
        w.lost_run = w.lost_run + 1 if x["lost"] else w.lost_run; w.door.append(x)

    def lost(w, L): return all(x["lost"] or x["slow"] for x in w.door if x["code"] == L["knock"])      # 卡在路上的，裁判等到点也只能当它丢了
    def waiting_at_door(w, slow): return [x for x in w.door if not x["lost"] and x["slow"] == slow]
    def check_started(w, n): w.truth.free("开了检查"); w.running = dict(n=n, real=w.truth.real())
    def check_stopped(w):
        if w.running: w.late.append(("check", w.running["n"])); w.running = None
    def appeal_started(w, n, p):
        if p not in w.truth.open: raise Broken("拿已经关掉的意见又去问评审")
        if w.asked != w.contract: raise Broken("拿旧约定下的申诉去问评审")
        w.appealing = (n, p)
    def appeal_stopped(w):
        if w.appealing: w.late.append(("appeal", w.appealing[0])); w.appealing = None
    def new_session(w): w.door = []; w.session = "idle"; w.turn = None; w.question = None; w.dispute = None

    def settle(w):
        snap = lambda: repr({k: v for k, v in vars(w.j).items() if k != "w"})
        for _ in range(60):
            a = w.j.step()
            if a is None: break
            w.trace.append("→" + a); w.truth.saw(a)
            if a == "reject" and w.j.letter["state"] == "new": w.unanswered += 1
        else: raise Broken("停不下来")
        before = snap()
        if w.j.step() is not None or snap() != before: raise Broken("同一个现状，算两遍不一样")
        if w.j.wait and w.j.wait[0] == "question": w.questions.add(w.j.wait[1])
        if w.truth.must_ask and w.j.wait and w.j.wait[::2] == ("dispute", w.truth.must_ask): w.truth.must_ask = None; w.truth.pending = "dispute"
        w.epoch += bool(w.truth.waiting())

    def edit(w):
        """改代码。有时候是把内容完全退回以前的某一份。"""
        old = [c for c in w.codes if c != w.code]
        w.code = w.r.choice(old[-3:]) if old and w.r.random() < .25 else max(w.codes) + 1
        if w.code not in w.codes: w.codes.append(w.code)
        w.epoch += 1

    # ---- 开发的一轮 ----
    def begin(w, slow=False):
        x = w.waiting_at_door(slow)[0]; w.door.remove(x)
        valid = x["L"]["state"] not in ("void", "done")   # 读到的是信，还是“作废”“已办”
        if valid: w.lost_run = 0; w.truth.letter_read(x)
        w.session = "busy"; w.turn = dict(id=w.num(), letter=x["L"]["id"], items=x["items"] if valid else [], valid=valid, ver=x["real"][3])
        h = ("turn_started", w.turn["id"], x["L"]["id"], x["code"]); w.hooks.append(h); getattr(w.j, h[0])(*h[1:])

    def stop(w, receipt=False, code=False, table=False, to="idle", excused=False):
        T, w.turn = w.turn, None
        if T["valid"]:                                    # 读到作废的，什么都不做
            if code: w.edit()
            w.table += table
            if receipt: w.receipts.add(T["letter"]); w.truth.handled(T["items"]); w.unanswered = 0
            elif not excused: w.unanswered += 1
        w.session = to
        h = ("turn_stopped", T["id"], excused); w.hooks.append(h); getattr(w.j, h[0])(*h[1:])

    def outcome(w):
        """这次查出什么。意见有固定编号，下一次逐条说解决没有。"""
        r, t = w.r, w.truth; none = set()
        if not w.good and r.random() < .6:
            if r.random() < .4: return dict(stage="checks", fails={"检查" + c + r.choice("xy") for c in r.sample("ab", r.choice([1, 1, 2]))}, open=none)
            was = set().union(*t.rounds) - t.dead - t.open if t.rounds else none
            found = {p for p in sorted(t.open) if r.random() < .6} | {p for p in sorted(was) if r.random() < .35}
            if r.random() < .5 or not t.open: found.add("意见%d" % w.num())
            if found: return dict(stage="review", fails=none, open=found)
        return dict(stage="pass", fails=none, open=none)

    # ---- 捣乱 ----
    def chaos(w):
        r, j, t = w.r, w.j, w.truth; c = []
        if w.session == "busy":
            c += ["办完"] * 6 + ["只解释"] * 2 + ["只改对应表", "没交回执", "没交回执但改了代码", "提问", "提问", "Esc", "额度用完"]
            if w.turn["valid"] and [i for i in w.turn["items"] if i[0] in ("fix", "ruled") and i[1] in t.open]: c += ["申诉"] * 3
            if w.turn["valid"] and t.dead: c += ["拿旧编号申诉"]
        else:
            if w.session == "idle" and w.waiting_at_door(False): c += ["收到"] * 8 + ["卡在路上"] * 2
            if w.session == "idle" and w.waiting_at_door(True): c += ["迟到的到了"] * 4
            c += ["聊天", "聊天改了代码", "聊天提到了信的编号"] + ["一分钟到"] * 4 * (w.session == "grace")
        if w.running: c += ["查完"] * 8
        if w.appealing: c += ["评审回复"] * 5
        if j.wait and not w.paused:
            c += {"question": ["答题"] * 5 + ["先停下"], "stuck": ["你来解围"] * 5, "dispute": ["你来解围"] * 5,
                  "deliver": ["合并"] * 2 + ["目标改动"] + ["返工"] * 3 + ["点头"] * 3 * bool(t.unacked())}.get(j.wait[0], [])
        if w.quota: c += ["额度恢复"] * 4
        if w.questions: c += ["旧题的回答"]
        if w.decided: c += ["解围的答复又来一次"]
        if t.pages: c += ["旧交付页的确认"]
        if w.late: c += ["停掉的那次才出结果"] * 2
        if w.hooks: c += ["旧通知又来一次"] * 2
        c += ["改约定"] + (["继续"] * 5 if w.paused else ["暂停"]) + ["裁判崩"]
        e = r.choice(c); w.trace.append(e); w.do(e)

    def unmoved(w, why, f, *a):
        """迟到的、重复的，裁判收到以后现状不该变。"""
        snap = lambda: repr({k: v for k, v in vars(w.j).items() if k != "w"})
        before = snap(); f(*a)
        if snap() != before: raise Broken(why)

    def do(w, e):
        r, j, t = w.r, w.j, w.truth
        if e == "收到": w.begin()
        elif e == "卡在路上": w.waiting_at_door(False)[0]["slow"] = True; w.lost_run += 1
        elif e == "迟到的到了": w.begin(slow=True)
        elif e == "聊天提到了信的编号":
            w.session = "idle"; L = j.letter; tid = w.num()
            if L: w.unmoved("你自己提到信的编号，被当成了敲门", lambda: (j.turn_started(tid, L["id"], -1), j.turn_stopped(tid, False)))
        elif e == "办完": w.stop(True, code=r.random() < .8)
        elif e == "只解释": w.stop(True)
        elif e == "只改对应表": w.stop(True, table=True)
        elif e == "没交回执": w.stop()
        elif e == "没交回执但改了代码": w.stop(code=True)
        elif e == "Esc": w.stop(code=r.random() < .4, to="grace")
        elif e == "一分钟到": w.session = "idle"
        elif e == "提问":
            if w.turn["valid"]: w.asked = w.turn["ver"]; w.question = w.asked if ON["letter_version"] else w.contract
            w.stop(excused=True)
        elif e == "额度用完": w.stop(excused=True); w.quota = True; j.quota_out()
        elif e == "额度恢复": w.quota = False; j.quota = False
        elif e in ("申诉", "拿旧编号申诉"):
            fixes = [i[1] for i in w.turn["items"] if i[0] in ("fix", "ruled") and i[1] in t.open]
            p = r.choice(fixes if e == "申诉" else sorted(t.dead))
            w.asked = w.turn["ver"]; w.dispute = (p, r.choice(["成立", "成立", "不成立", "核对不了"]), w.asked if ON["letter_version"] else w.contract); w.claimed = (*w.dispute[:2], w.asked); w.stop(r.random() < .5, excused=True)
        elif e == "评审回复":
            (n, p), w.appealing = w.appealing, None; t.pending = None
            kept = not w.good and r.random() < .5
            if kept: t.must_ask = p
            else: t.kill(p)
            j.appeal_reply(n, kept)
        elif e in ("聊天", "聊天改了代码"): w.session = "idle"; e != "聊天" and w.edit()
        elif e == "查完":
            R, w.running = w.running, None; out = w.outcome(); t.last = R["real"], out
            if t.waiting(): raise Broken("在等的时候还在查，结果也收下了")
            j.check_done(R["n"], dict(out))
        elif e == "停掉的那次才出结果":
            kind, n = w.late.pop(r.randrange(len(w.late)))
            if kind == "check": w.unmoved("收下了停掉的那次检查的结果", j.check_done, n, dict(stage="checks", fails={"检查ax"}, open=set()))
            else: w.unmoved("收下了作废的申诉的回复", j.appeal_reply, n, True)
        elif e == "旧通知又来一次":
            h = r.choice(w.hooks[:-1] or w.hooks) if w.turn else r.choice(w.hooks)
            w.unmoved("重复的通知改变了现状", getattr(j, h[0]), *h[1:])
        elif e == "答题":
            q = j.wait[1]; t.new_version(); t.due.add(("answer", q))
            if not j.answer(q, "ok"): raise Broken("你答的题没收下")
            t.pending = None
        elif e == "先停下": j.answer(j.wait[1], "hold"); w.paused = True
        elif e == "旧题的回答":
            old = sorted(w.questions - ({j.wait[1]} if j.wait and j.wait[0] == "question" else set()))
            if old and j.answer(r.choice(old), "ok"): raise Broken("旧题的回答被当成了新题的")
        elif e == "你来解围":
            why, q, p = j.wait; how = r.choice(["dev", "review"] if why == "dispute" else ["keep", "fresh"]); n = w.num(); t.user()
            if why == "dispute": t.kill(p) if how == "dev" else (t.ruled.add(p), t.retag(), t.due.add(t.tag(p)))
            else:
                t.due.add(("word", n))
                if how == "fresh": t.all_open()
            if not j.unstick(q, how, n): raise Broken("你定的没收下")
            t.pending = None
            w.decided.append((q, how, n))
        elif e == "解围的答复又来一次": w.unmoved("上一道题的答复，被拿去定了下一道", j.unstick, *r.choice(w.decided))
        elif e == "点头":
            rid = r.choice(t.unacked())
            if not j.ack(j.wait[1], rid): raise Broken("你点的头没收下")
            t.acked[rid] = t.real()
        elif e == "返工":
            rid = w.num()
            if not j.ask_rework(j.wait[1], rid): raise Broken("你要的返工没收下")
            t.acked[rid] = None; t.due.add(("rework", rid)); t.user(); t.pending = None
        elif e == "目标改动":
            page = j.wait[1]
            if not j.repage(page) or j.wait[1] in t.pages: raise Broken("新内容沿用了旧页")
            t.pages[j.wait[1]] = t.real()
            t.acked = dict.fromkeys(t.acked)
        elif e == "合并":
            page = j.wait[1]
            if j.merge(page): t.merged(page); t.pending = None
            elif not t.unacked(): raise Broken("能合并却不让合并")
        elif e == "旧交付页的确认":
            old = sorted(set(t.pages) - ({j.wait[1]} if j.wait and j.wait[0] == "deliver" else set()))
            if old: w.unmoved("旧交付页上的确认被当成了新页的", r.choice([lambda p: j.merge(p), lambda p: j.repage(p), lambda p: j.ask_rework(p, -1), lambda p: j.ack(p, next(iter(t.acked), -1))]), r.choice(old))
        elif e == "改约定":
            gone = [p for p in sorted(t.open) if r.random() < .4]
            t.new_version(); t.due.add(("contract", w.contract)); t.must_ask = None; t.pending = None
            for p in gone: t.kill(p)
            j.contract_changed(gone)
        elif e == "暂停": w.paused = True; j.pause()
        elif e == "继续": w.paused = False; j.resume()
        elif e == "裁判崩": w.check_stopped(); w.appeal_stopped(); j.restart()

    def run(w, script=()):
        w.settle()
        for e in script: w.trace.append(e); w.do(e); w.settle()
        for _ in range(w.steps):
            if w.j.done: return
            w.chaos(); w.settle()
        w.good = True; w.trace.append("‖正常‖")
        for _ in range(200):
            j = w.j
            if j.done: return
            if w.paused: w.do("继续")
            elif w.quota: w.do("额度恢复")
            elif w.session == "busy": w.do("办完")
            elif w.session == "grace": w.do("一分钟到")
            elif w.appealing: w.do("评审回复")
            elif w.running: w.do("查完")
            elif j.wait: w.do({"question": "答题", "deliver": "点头" if w.truth.unacked() else "合并"}.get(j.wait[0], "你来解围"))
            elif w.waiting_at_door(False): w.do("收到")
            elif w.waiting_at_door(True): w.do("迟到的到了")
            w.settle()
        raise Broken("卡死了，走不到交付")


def part(a): return campaign(a[1], first=a[0])


def merge_bad(bad, more):
    for m, (tr, seed, c) in more.items():
        b = bad.get(m)
        bad[m] = (tr, seed, c) if not b else ((tr, seed) if len(tr) < len(b[0]) else b[:2]) + (b[2] + c,)


def scripts():
    bad = {}
    for seed, script in SCRIPTS:
        w = World(seed, 0)
        try: w.run(script.split())
        except Broken as e: merge_bad(bad, {str(e): (w.trace, seed, 1)})
        except Exception as e:                             # 规则改坏以后剧本可能接不下去，这不算抓到
            if all(ON.values()): raise RuntimeError("小模型自己写错了") from e
    return bad


def campaign(n, first=0):
    bad = {}; seen = {}
    for seed in range(first, first + n):
        w = World(seed, random.Random(seed).randint(5, 150))
        try: w.run()
        except Broken as e: merge_bad(bad, {str(e): (w.trace, seed, 1)})
        except Exception as e:
            if all(ON.values()): raise RuntimeError("小模型自己写错了") from e
        for x in set(w.trace): seen[x] = seen.get(x, 0) + 1
        if "‖正常‖" not in w.trace: seen["乱着就走到了交付"] = seen.get("乱着就走到了交付", 0) + 1
    return bad, seen


def main(n):
    class Top:
        no_upgrade = True
    top = Judge(Top())
    assert top.no_progress() == "ask" and top.wait[0] == "stuck" and top.launch == 1
    from multiprocessing import Pool, cpu_count
    bad = scripts(); seen = {}; size = 2000
    with Pool(max(1, cpu_count() - 2)) as pool:            # 多核一起跑
        for b, s in pool.imap_unordered(part, [(i, min(size, n - i)) for i in range(0, n, size)]):
            merge_bad(bad, b)
            for k, v in s.items(): seen[k] = seen.get(k, 0) + v
    print(f"{len(SCRIPTS)} 串剧本加 {n} 次随机捣乱，" + ("没有出错" if not bad else "出错："))
    for m, (tr, seed, c) in sorted(bad.items(), key=lambda x: -x[1][2]): print(f"✗ {m}  {c} 次，最短的一例 seed {seed}：\n   {' '.join(tr)}")
    print("每种情况各有多少次走到过：", "，".join(f"{k} {v}" for k, v in sorted(seen.items(), key=lambda x: x[1])))
    return bool(bad)


def break_one(rule):
    ON[rule] = False
    try:
        bad = scripts(); merge_bad(bad, campaign(60000 if rule in RARE else 6000)[0])
        return rule, bad
    finally: ON[rule] = True


def mutate():
    from multiprocessing import Pool, cpu_count
    caught = []
    with Pool(max(1, cpu_count() - 2)) as pool:
        for rule, bad in pool.imap_unordered(break_one, sorted(RULES, key=lambda x: x not in RARE), 1):
            if bad: caught.append(rule)
            print("抓到了  " if bad else "没抓到 ", rule, "：", "；".join(bad) or "-", flush=True)
    print(f"故意改坏 {len(RULES)} 条，抓到 {len(caught)} 条")
    return sorted(caught) != sorted(RULES)


def measure_step(book, readings, prior):
    """5.4 统一成越大越好。只更新实际跑过的项。小步可以累积，波动以内不移起点。"""
    better = relapse = False
    for r in readings:
        name = r["ID"]
        old, active, seen = book.get(name, (r["Baseline"], set(), set()))
        bad = set(r.get("Missed") or [])
        if (seen - active) & bad: relapse = True
        if r["Score"] > old + r["Noise"]:
            old = r["Score"]
            if r["Below"] and name+"\x00metric" in prior: better = True
        book[name] = old, bad, seen | bad
    return better, relapse


def cleared(book):
    """检查全部通过后才会出现评审结果。已修好的红线还要记得。"""
    for name, (old, _, seen) in book.items():
        book[name] = old, set(), seen


def resegment(segments, current, launch, todo):
    """改版先照常保留没办完的信，再按新分段从头核实，工作树和旧意见都保留。"""
    if segments < 2:
        return current, launch, todo
    items = [("start", "1")] + [x for x in todo if x[0] != "start"]
    return 1, launch + 1, items


def project_step(m):
    """总图裁判。输入是持久记录和逐块观测。一次只发一个动作，再从头看。
    依赖表先在批准处核完整性和环。candidate 是过了检查、还没合的那一份；
    允许对照它写下一块，不允许在它上面开工。"""
    parts = m["Parts"]
    states = {p["ID"]: p["State"] for p in parts}
    if not m.get("Revision"):
        return ["map", ""]
    if m.get("Revision") != m.get("Applied"):
        return ["adopt", ""]
    def ready(p, preview=False):
        return all(states.get(k) == "done" or (preview and states.get(k) == "candidate") for k in p.get("After") or [])

    # 受影响的开发先停。用户按过暂停和总图按过暂停是两个标记。
    for p in parts:
        if p["State"] in ("running", "candidate") and not p.get("Held"):
            if m.get("Paused") or p.get("Changed") or not ready(p):
                return ["hold", p["ID"]]
    if m.get("Paused"):
        return ["wait", ""]
    # 保留已登记的身份。没能建出任务也只能补建这一个。
    for p in parts:
        if p.get("Manual") or p.get("Changed") or not ready(p):
            continue
        k, state = p["ID"], p["State"]
        if state == "approved":
            return ["reserve", k]
        if state == "reserved":
            return ["launch", k]
        if p.get("Held") and state in ("running", "candidate"):
            return ["recheck", k]

    # 到了约好的时间，只提醒一次。卡住的依赖不能妨碍无关的块。
    for p in parts:
        if p["State"] == "observe" and p.get("Due") and not p.get("Notified") and not p.get("Manual"):
            return ["remind", p["ID"]]
    if not m.get("Planning"):
        for p in parts:
            if p.get("Manual") or not ready(p, True):
                continue
            if p["State"] in ("done", "observe", "stopped", "cancelled"):
                continue
            if p.get("Changed"):
                if ready(p):
                    return ["revise", p["ID"]]
                # A candidate can inform a preview. Moving in-flight changes
                # needs a real base and must not block unrelated planning.
                continue
            if p["State"] == "empty":
                return ["plan", p["ID"]]
    for p in parts:
        if p["State"] in ("stopped", "cancelled"):
            return ["blocked", p["ID"]]
    if not parts or any(p["State"] != "done" for p in parts):
        return ["wait", ""]
    return [{"": "audit", "passed": "finish", "missing": "repair"}.get(m.get("Audit", ""), "wait"), ""]


def joint_valid(page, live):
    """联合批准。先核四个标识，所据候选、总图和下一份约定都不能跳版。"""
    return all(page.get(k) and page.get(k) == live.get(k)
               for k in ("Candidate", "Revision", "Next", "Agreement"))


def joint_start(page, live, baseline, touched):
    """合并后再核起点，命令失败、没拿到结果或范围变过都停下。"""
    return joint_valid(page, live) and baseline is True and touched is False


if __name__ == "__main__":
    sys.exit(mutate() if "--mutate" in sys.argv else main(int(sys.argv[1]) if len(sys.argv) > 1 else 20000))
