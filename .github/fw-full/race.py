"""Run every compiled race test once, with separate clocks for the long E2E groups."""
from collections import Counter
import json
from pathlib import Path
import re
import subprocess
import sys

import suite

E2E = "github.com/ckanner/flywheel/internal/e2e"
LONG = {
    "race-busy": ["TestBusyBothKilled", "TestBusyCheck", "TestBusyClientKilled", "TestBusyStop"],
    "race-short": ["TestKillEverywhere"],
    "race-long": ["TestKillLongWay"],
}
JOBS = ["race", "race-a", "race-b", *LONG]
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


def verify(events, packages, selected, allowed):
    began, ended, passed, skipped = Counter(), Counter(), Counter(), set()
    for event in events:
        action, test, pkg = event["Action"], event.get("Test"), event.get("Package")
        require(action != "fail", f"race failure in {pkg} {test}")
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
    actual = Counter(test for _, test in ended if "/" not in test)
    require(actual == Counter(selected), ("missing or extra race tests", Counter(selected)-actual,
                                          actual-Counter(selected)))
    require(skipped == allowed.intersection(selected), ("unexpected race skips", skipped))
    return len(ended), sorted(skipped)


def command(job, packages, selected):
    args = GO + ["-json"]
    # Independent labs launch many race-instrumented processes. Match the
    # regular suite's two slots without changing concurrency inside a lab.
    if job in ("race-a", "race-b", "race-busy"):
        args += ["-parallel", "2"]
    if job != "race":
        args += ["-run", "^(" + "|".join(map(re.escape, selected)) + ")$"]
    return args + packages


def check(job, path, sha):
    data = json.loads((path / "race-plan.json").read_text())
    require(data["sha"] == sha and data["job"] == job and data["exit"] == 0, "wrong run or command failed")
    selected = expected(job, data)
    require(data.get("command") == command(job, data["packages"], selected), "wrong race command")
    with (path / "race.jsonl").open() as f:
        total, skipped = verify(map(json.loads, f), data["packages"], selected, skips())
    print(job, len(selected), "tests,", total, "including subtests, skipped:", skipped)
    return data["inventory"], selected, skipped


def run(job, path, sha):
    data = plan(job)
    selected = expected(job, data)
    args = command(job, data["packages"], selected)
    print(job, len(selected), "top-level tests", flush=True)
    with (path / "race.jsonl").open("w") as f:
        rc = subprocess.run(args, stdout=f).returncode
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
