"""Reconstruct each interruption plan from its recorded, unbroken execution."""
from collections import defaultdict
from hashlib import sha256
import json
import os
from pathlib import Path
import sys


def reference(root, revision, door, long, covered, *, sample_interval=None):
    """Use instance/index for full campaigns and Go subtest names for the race sample."""
    if sample_interval is not None and (type(sample_interval) is not int or sample_interval < 1):
        raise ValueError("invalid sample interval")
    raw = json.loads((Path(root) / "reference" / f"{door}-{str(long).lower()}.json").read_text())
    if (raw["Revision"], raw["Door"], raw["Host"]) != (revision, door, "none") or raw["Long"] is not long:
        raise ValueError("wrong reference")
    if not raw["Happened"] or not raw["Points"]:
        raise ValueError("empty reference")
    fingerprint = sha256()
    by_instance = defaultdict(list)
    for point in raw["Points"]:
        if len(point) != 5 or any(not isinstance(v, str) or not v for v in point):
            raise ValueError("invalid reference point")
        fingerprint.update((" ".join(point) + "\n").encode())
        by_instance[point[1]].append((point[3], point[4]))

    targets, probes = [], []
    # Keep repeated actions. Probe polling alone is deduplicated by program
    # location within a role, first on the short path and then on the long one.
    for instance, places in sorted(by_instance.items()):
        for index, (action, place) in enumerate(places, 1):
            target = f"{instance}/{index}"
            if sample_interval is not None:
                target = f"{instance}-{index}-{action.replace('/', '_')}"
            if "<probe.go:" not in place:
                targets.append(target)
                continue
            site = place.rsplit("<", 1)[0] if instance.startswith("judge#") else place
            key = instance.split("#", 1)[0], site
            if key not in covered:
                probes.append(target)
                covered.add(key)
    # Only ordinary points are sampled. Every distinct probe is mandatory.
    if sample_interval is not None:
        targets = targets[::sample_interval]
    return fingerprint.hexdigest(), targets + probes


def check(root, revision, parts=5, short_parts=2):
    routes = (("short", short_parts), ("long", parts))
    if any(type(n) is not int or n < 2 for _, n in routes):
        raise ValueError("invalid partition count")
    doors = ("claude", "codex")
    wanted = {f"kill-{route}-{door}-{i}" for route, count in routes
              for door in doors for i in range(1, count + 1)}
    files = {p.parent.name: p for p in Path(root).glob("*/part.json")}
    if files.keys() != wanted:
        raise ValueError(f"missing or unexpected reports {wanted ^ files.keys()}")
    for door in doors:
        covered = set()
        for route, count in routes:
            long = route == "long"
            plan, targets = reference(root, revision, door, long, covered)
            total = len(targets)
            if total < count:
                raise ValueError("incomplete reference")
            ran = 0
            for n in range(1, count + 1):
                r = json.loads(files[f"kill-{route}-{door}-{n}"].read_text())
                if any(type(r[k]) is not int for k in ("Part", "Parts", "Total", "Run", "Missed", "Spared")):
                    raise ValueError("invalid count")
                if (r["Revision"], r["Door"], r["Part"], r["Parts"]) != (revision, door, n, count) or r["Long"] is not long:
                    raise ValueError("wrong identity")
                if (r["Plan"], r["Total"]) != (plan, total):
                    raise ValueError("different references")
                expected = targets[n-1::count]
                if r["Run"] != len(expected) or r["Missed"] != 0 or not 0 <= r["Spared"] <= r["Run"]:
                    raise ValueError("missing targets")
                if sorted(r["Targets"]) != sorted(expected):
                    raise ValueError("substituted, repeated or missing targets")
                ran += r["Run"]
            if ran != total:
                raise ValueError("incomplete coverage")
            print(f"{door} {route} {ran}/{total} planned interruption points accounted for")


if __name__ == "__main__":
    check(*sys.argv[1:], parts=int(os.getenv("FW_LONG_PARTS", "5")),
          short_parts=int(os.getenv("FW_SHORT_PARTS", "2")))
