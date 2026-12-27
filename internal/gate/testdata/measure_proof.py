"""量数值与红线复发的独立剧本。"""
from next_step import measure_step, cleared
import json
from random import Random
import sys

book = {}
emit = "--emit" in sys.argv
seen = [0]*4


def step(xs, prior=(), reset="", want=None):
    keys = [key+"\x00metric" for key in prior]
    if reset == "user":
        book.clear()
    elif reset == "checked":
        cleared(book)
    got = measure_step(book, xs, keys)
    if want is not None:
        assert want == got, (xs, got, book)
    seen[got[0]+2*got[1]] += 1
    if emit:
        print(json.dumps([xs, keys, reset, *got], separators=(",", ":")))


def record(score, name="A1", missed=(), below=True):
    return dict(ID=name, Baseline=30, Score=score, Noise=3,
                Missed=list(missed), Below=below)


step([record(30)], want=(False, False))
step([record(33)], ["A1"], want=(False, False))
step([record(34)], ["A1"], want=(True, False))
step([record(31)], ["A1"], want=(False, False))
step([record(35)], ["A1"], want=(False, False))
step([record(36), record(40, "A2")], ["A1"], want=(False, False))
step([record(38), record(42, "A2")], ["A1", "A2"], want=(True, False))
step([record(40, missed=["x"])], ["A1"], want=(False, False))
step([record(41, missed=["x"])], ["A1"], want=(False, False))
step([record(41)], ["A1"], want=(False, False))
step([record(43, missed=["x"])], ["A1"], want=(True, True))
step([record(30, missed=["x"])], reset="checked", want=(False, True))
step([record(30, missed=["x"])], reset="user", want=(False, False))

rng = Random(715)
for i in range(3000):
    names = ["A1", "A2", "A3"]
    rows = [record(rng.randrange(10,70), name,
                   [p for p in ("r1", "r2") if rng.randrange(4) == 0],
                   bool(rng.randrange(2))) for name in names if rng.randrange(4)]
    step(rows, rng.sample(names, rng.randint(0, 3)),
         rng.choice(["user","checked"]+[""]*12))

assert sum(seen) == 3013 and all(seen)
if not emit:
    print("3013 measurement decisions", seen)
