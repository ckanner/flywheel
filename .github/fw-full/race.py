"""Run every compiled race test once, with separate clocks for the long E2E groups."""
from collections import Counter
from hashlib import sha256
import json
import os
from pathlib import Path
import re
import subprocess
import sys

from check_parts import reference
import suite

E2E = "github.com/ckanner/flywheel/internal/e2e"
LONG = {
    "race-busy": ["TestBusyBothKilled", "TestBusyCheck", "TestBusyClientKilled", "TestBusyStop"],
    "race-short": ["TestKillEverywhere"],
    "race-long": ["TestKillLongWay"],
}
JOBS = ["race", "race-a", "race-b", *LONG]
SAMPLES = {"race-short": 9, "race-long": 31}
GO = ["go", "test", "-race", "-count=1", "-timeout", "180m"]


def require(ok, context):
    if not ok:
        raise ValueError(context)


def split(names):
    require(len(names) == len(set(names)), "duplicate test in inventory")
    rest = sorted(set(names) - {x for group in LONG.values() for x in group})
    groups = {"race-a": rest[::2], "race-b": rest[1::2], **LONG}
    require(all(groups.values()) and Counter(x for g in groups.values() for x in g) == Counter(names),
            "incomplete E2E race partition")
    return groups


def plan(job):
    fmt = '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}'
    all_pkgs = subprocess.check_output(["go", "list", "-race", "-f", fmt, "./..."], text=True).split()
    require(all_pkgs.count(E2E) == 1, "missing E2E package")
    packages = [x for x in all_pkgs if x != E2E] if job == "race" else [E2E]
    listing = subprocess.check_output(GO + ["-list", "."] + packages, text=True)
    names = sorted(re.findall(r"^(?:Test|Example|Fuzz)\w*$", listing, re.M))
    require(names and len(names) == len(set(names)), "missing or duplicate compiled test")
    return {"packages": packages, "inventory": names}


def expected(job, data):
    require(job in JOBS and bool(data["packages"]), "invalid race job")
    if job == "race":
        require(E2E not in data["packages"], "E2E in unit job")
        return data["inventory"]
    require(data["packages"] == [E2E], "invalid E2E selection")
    return split(data["inventory"])[job]


def skips():
    want, _ = suite.lists(Path("."))
    return {name for (_, name), status in want.items() if status == "SKIP"} | {
        "TestKilledJudgeLeavesNoRexQuery", "TestRuntimeMutants",
    }


def recordings(path):
    return {f.name: sha256(f.read_bytes()).hexdigest() for f in (path / "reference").glob("*.json")}


def sampled_tests(job, path, sha, digests):
    # The long route records its own short reference to identify shared probes.
    routes = [False, True] if job == "race-long" else [False]
    doors = ("claude", "codex")
    files = {f"{door}-{str(long).lower()}.json" for door in doors for long in routes}
    require(isinstance(digests, dict) and digests.keys() == files and digests == recordings(path),
            "missing or changed race reference")
    root = LONG[job][0]
    tests = {root}
    for door in doors:
        covered = set()
        if job == "race-long":
            reference(path, sha, door, False, covered)
        _, names = reference(path, sha, door, job == "race-long", covered, sample_interval=SAMPLES[job])
        base = f"{root}/{door}"
        require(names and len(set(names)) == len(names), "invalid race sample")
        tests.add(base)
        tests.update(f"{base}/{name}" for name in names)
    return tests


def verify(events, packages, selected, allowed, sample=None):
    began, ended, passed, skipped = Counter(), Counter(), Counter(), set()
    for event in events:
        action, test, pkg = event["Action"], event.get("Test"), event.get("Package")
        require(action != "fail", f"race failure in {pkg} {test}")
        if sample is not None:
            require(action != "skip", f"skipped interruption {test}")
        if not test:
            if action == "pass":
                passed[pkg] += 1
            continue
        if action == "run":
            began[pkg, test] += 1
        if action in ("pass", "skip"):
            ended[pkg, test] += 1
            if action == "skip" and "/" not in test:
                skipped.add(test)
    require(passed == Counter(packages), ("package results", passed))
    require(began == ended and all(v == 1 and p in passed for (p, _), v in began.items()),
            "unmatched or duplicate race subtest")
    if sample is not None:
        require(ended == Counter((E2E, test) for test in sample), "wrong interruption sample")
    actual = Counter(test for _, test in ended if "/" not in test)
    require(actual == Counter(selected), ("missing or extra race tests", Counter(selected)-actual,
                                          actual-Counter(selected)))
    require(skipped == allowed.intersection(selected), ("unexpected race skips", skipped))
    return len(ended), sorted(skipped)


def command(job, packages, selected):
    args = GO + ["-json"]
    # Replay a sampled interruption with the same number of active labs as
    # its recording. Other E2E jobs use the regular suite's two lab slots.
    # The judge, clients and workers inside a lab still run concurrently.
    if job != "race":
        args += ["-parallel", "1" if job in SAMPLES else "2"]
        args += ["-run", "^(" + "|".join(map(re.escape, selected)) + ")$"]
    return args + packages


def check(job, path, sha):
    data = json.loads((path / "race-plan.json").read_text())
    require(data["sha"] == sha and data["job"] == job and data["exit"] == 0, "wrong run or command failed")
    selected = expected(job, data)
    require(data.get("command") == command(job, data["packages"], selected), "wrong race command")
    sample = sampled_tests(job, path, sha, data.get("references")) if job in SAMPLES else None
    with (path / "race.jsonl").open() as f:
        total, skipped = verify(map(json.loads, f), data["packages"], selected, skips(), sample)
    print(job, len(selected), "tests,", total, "including subtests, skipped:", skipped)
    return data["inventory"], selected, skipped


def run(job, path, sha):
    data = plan(job)
    selected = expected(job, data)
    args = command(job, data["packages"], selected)
    print(job, len(selected), "top-level tests", flush=True)
    env = None
    if job in SAMPLES:
        directory = (path / "reference").resolve()
        directory.mkdir()
        env = dict(os.environ, FW_KILL_EXPORT=str(directory), FW_KILL_REV=sha)
    with (path / "race.jsonl").open("w") as f:
        rc = subprocess.run(args, stdout=f, env=env).returncode
    if job in SAMPLES:
        data["references"] = recordings(path)
    data.update(job=job, sha=sha, command=args, exit=rc)
    (path / "race-plan.json").write_text(json.dumps(data, indent=2) + "\n")
    check(job, path, sha)


def aggregate(root, sha):
    expected_names, actual, skipped = set(), Counter(), set()
    e2e = None
    for job in JOBS:
        inventory, selected, jump = check(job, root / job, sha)
        if job != "race":
            if e2e is None:
                e2e = inventory
            require(inventory == e2e, "E2E inventories differ")
        expected_names.update(inventory)
        actual.update(selected)
        skipped.update(jump)
    require(actual == Counter(expected_names) and skipped == skips(), "race coverage mismatch")
    print("Verified", len(actual), "unique top-level tests and", len(skipped), "expected skips")


if __name__ == "__main__":
    mode, directory, revision = sys.argv[1:]
    if mode == "check":
        aggregate(Path(directory), revision)
    else:
        run(mode, Path(directory), revision)
