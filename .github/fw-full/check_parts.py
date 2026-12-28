"""Require one full disjoint kill plan per client at a single revision."""
import json
import os
from pathlib import Path
import re
import sys


def check(root, revision, parts=5):
    if type(parts) is not int or parts < 2:
        raise ValueError("invalid partition count")
    wanted = {f"kill-long-{door}-{i}" for door in ("codex", "claude") for i in range(1, parts + 1)}
    files = {p.parent.name: p for p in Path(root).glob("*/part.json")}
    if files.keys() != wanted:
        raise ValueError(f"missing or unexpected reports {wanted ^ files.keys()}")
    for door in ("claude", "codex"):
        plan = None
        total = None
        ran = 0
        for n in range(1, parts + 1):
            r = json.loads(files[f"kill-long-{door}-{n}"].read_text())
            if any(type(r[k]) is not int for k in ("Part", "Parts", "Total", "Run", "Missed", "Spared")):
                raise ValueError("invalid count")
            if (r["Revision"], r["Door"], r["Part"], r["Parts"]) != (revision, door, n, parts):
                raise ValueError("wrong identity")
            if n == 1:
                plan, total = r["Plan"], r["Total"]
                if not re.fullmatch("[0-9a-f]{64}", plan) or total < parts:
                    raise ValueError("incomplete reference")
            if (r["Plan"], r["Total"]) != (plan, total):
                raise ValueError("different references")
            if r["Run"] != len(range(n-1, total, parts)) or r["Missed"] != 0 or not 0 <= r["Spared"] <= r["Run"]:
                raise ValueError("missing targets")
            ran += r["Run"]
        if ran != total:
            raise ValueError("incomplete coverage")
        print(f"{door} {ran}/{total} planned interruption points accounted for")


if __name__ == "__main__":
    check(*sys.argv[1:], parts=int(os.getenv("FW_LONG_PARTS", "5")))
