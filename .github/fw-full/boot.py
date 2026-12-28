#!/usr/bin/env python3
"""Carry a review across two macOS boots, without a Rex service or credentials."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import stat
import sys
import tarfile
import tempfile
import time


def require(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def journal(file):
    return [json.loads(line) for line in file.read_bytes().splitlines()]


def wait(check):
    until = time.monotonic() + 120
    while time.monotonic() < until:
        if check():
            return
        time.sleep(.2)
    raise TimeoutError("did not reach the requested stage")


def inventory(root, paths):
    entries = {}
    for path in paths:
        for p in [path, *sorted(path.rglob("*"))]:
            s = p.lstat()
            require(stat.S_ISDIR(s.st_mode) or stat.S_ISREG(s.st_mode),
                    f"unexpected file type at {p.relative_to(root)}")
            identity = (s.st_dev, s.st_ino, s.st_mode)
            if stat.S_ISREG(s.st_mode):
                identity += (s.st_size, s.st_mtime_ns, s.st_ctime_ns)
            entries[p] = identity
    return entries


def checked_member(member):
    require(member.isfile() or member.isdir(), f"unexpected archive member {member.name}")
    return member


def capture(root, archive, paths, events, header):
    # A running judge can atomically replace state between listing and
    # reading it. Never skip a vanished path or carry a partial archive over
    # to the next boot. Each attempt must still observe the original ledger.
    with tempfile.TemporaryDirectory(dir=archive.parent) as temp:
        candidate = Path(temp) / "task.tgz"
        for attempt in range(8):
            if attempt:
                time.sleep(.2)
            require(events.read_bytes() == header, "ledger changed while taking snapshot")
            try:
                before = inventory(root, paths)
                with tarfile.open(candidate, "w:gz") as tar:
                    for p in before:
                        tar.add(p, p.relative_to(root), recursive=False, filter=checked_member)
                after = inventory(root, paths)
            except FileNotFoundError as e:
                print(f"Snapshot path vanished on attempt {attempt + 1}: {e.filename}", flush=True)
                continue
            require(events.read_bytes() == header, "ledger changed while taking snapshot")
            if before == after:
                candidate.replace(archive)
                return
            print(f"Snapshot inventory changed on attempt {attempt + 1}", flush=True)
        raise RuntimeError("could not capture a stable review snapshot")


def snapshot(root, archive, fw, fake):
    data, dev, tree = root / "home", root / "client", root / "project"
    task = data / "tasks" / "T1"
    events, log = task / "events.jsonl", dev / "log.jsonl"
    for d in [data, dev / "go", tree, root / "user"]:
        d.mkdir(parents=True, mode=0o700)
    (tree / "code.txt").write_text("before")
    for args in [["init", "-q", "-b", "main"], ["add", "code.txt"],
                 ["-c", "user.name=lab", "-c", "user.email=test@example.invalid",
                  "-c", "commit.gpgSign=false", "commit", "-qm", "seed"]]:
        run("git", *args, cwd=tree)
    (dev / "turn.json").write_text(json.dumps([
        {"when": "start 1", "code": "first"}, {"when": "fix revise", "code": "second"}]))
    (dev / "review.json").write_text(json.dumps([
        {"when": "first|", "hold": "boot", "open": ["revise"]}]))
    jobs = {kind: [str(fake), "job", kind, "--lab", str(dev)]
            for kind in ("check", "review", "appeal", "verify")}
    spec = dict(tree=str(tree), name="Review recovery", segments=1, **jobs,
                dev=dict(door="codex", command=[str(fake), "client", "--lab", str(dev), "--door", "codex"]))
    (root / "spec.json").write_text(json.dumps(spec))
    run(fw, "ctl", "open", "T1", root / "spec.json")
    wait(lambda: log.is_file() and any(row["ev"] == "holding" and row.get("name") == "boot"
                                      for row in journal(log)))
    require((tree / "code.txt").read_text() == "first", "first edit missing")
    wait(lambda: any(row["kind"] == "healthy" for row in journal(events)))
    header = events.read_bytes()
    require(boot.encode() in header, "no current boot identity in the ledger")
    require(any(row["kind"] == "check.result" for row in journal(events)), "check did not complete")
    require(all(row["kind"] != "review.result" for row in journal(events)), "review already finished")
    capture(root, archive, (data, tree, dev), events, header)
    print("Captured a completed check with its first review in flight", flush=True)


def resume(root, archive, fw):
    with tarfile.open(archive, "r:gz") as tar:
        for member in tar:
            checked_member(member)
            require(member.name.split("/")[0] in ("home", "client", "project"), "invalid root")
        tar.extractall(root, filter="data")
    task = root / "home" / "tasks" / "T1"
    events = task / "events.jsonl"
    header = events.read_bytes()
    host = json.loads((task / "host.json").read_bytes())
    require(host["Home"] == str(root / "home") and host["Mode"] == "none", "wrong host")
    require(boot.encode() not in header, "restore must use a different macOS boot")
    (root / "restore-started").touch()
    (root / "client" / "go" / "boot").touch()
    run(fw, "ctl", "find", "T1")

    def state():
        return json.loads(run(fw, "ctl", "state", "T1"))

    wait(lambda: (state()["gate"].get("Wait") or {}).get("Kind") == "deliver")
    wait_id = state()["gate"]["Wait"]["ID"]
    run(fw, "ctl", "merge", "T1", str(wait_id))
    require(state()["gate"]["Done"], "merge not accepted")
    require((root / "project" / "code.txt").read_text() == "second", "wrong final edit")
    require(events.read_bytes().startswith(header), "original history was not preserved")
    require(boot.encode() in events.read_bytes()[len(header):], "new events lack this boot identity")
    log = journal(root / "client" / "log.jsonl")
    letters = [row["letter"] for row in log if row["ev"] == "did"]
    require(len(set(letters)) == len(letters) == 2, "lost or repeated work")
    require(not any(row["ev"] == "broken" or row.get("leaked") for row in log), "broken client")
    # next_step.py restart clears the in-flight check. The original
    # review never finished. The first edit must be checked again.
    results = [(row["kind"], row["code"]) for row in log if row["ev"] == "result"]
    require(results == [("check", "first"), ("check", "first"), ("review", "first"),
                        ("check", "second"), ("review", "second")], "wrong recovery order")
    recorded = [r["kind"] for r in journal(events) if r["kind"] in {"check.result", "review.result"}]
    require(recorded == [kind + ".result" for kind, _ in results], "unmatched job result")
    print("Distinct boots, one ledger, two letters, three checks, two review results, merged", flush=True)


def run(*args, cwd=None):
    return subprocess.check_output(args, cwd=cwd or root, timeout=75, env=env)


if __name__ == "__main__":
    mode, location, bundle, fw_file, fake_file = sys.argv[1:]
    root, archive = Path(location), Path(bundle).absolute()
    require(root.is_absolute() and root == root.resolve() and mode in ("snapshot", "resume"), "invalid invocation")
    os.umask(0o077)
    root.mkdir()
    env = dict(PATH="/usr/bin:/bin:/usr/sbin:/sbin", LANG="en_US.UTF-8", HOME=str(root / "user"),
               FW_HOME=str(root / "home"), FW_HOST="none", GIT_CONFIG_NOSYSTEM="1")
    boot = run("sysctl", "-n", "kern.bootsessionuuid").decode().strip()
    require(len(boot) == 36, "cannot determine boot identity")
    print(mode, hashlib.sha256(boot.encode()).hexdigest()[:12], flush=True)
    fw = root / "fw"
    fake = root / "fake"
    shutil.copy(fw_file, fw)
    shutil.copy(fake_file, fake)
    try:
        if mode == "snapshot":
            snapshot(root, archive, fw, fake)
        else:
            (root / "user").mkdir()
            resume(root, archive, fw)
    finally:
        started = mode == "snapshot" or (root / "restore-started").exists()
        if started and (root / "home" / "tasks" / "T1" / "run.json").exists():
            run(fw, "ctl", "stop", "T1")
