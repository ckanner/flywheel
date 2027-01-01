"""A passing process is insufficient if a race partition lost a test."""
from hashlib import sha256
import json
import unittest
from collections import Counter
from pathlib import Path
from subprocess import CompletedProcess
from tempfile import TemporaryDirectory
from unittest.mock import patch

import race


def event(action, name=None):
    return dict(Package=race.E2E, Action=action, Test=name)


class RaceTests(unittest.TestCase):
    def setUp(self):
        self.names = ["TestZ", "TestA", "TestB", *sum(race.LONG.values(), [])]
        self.log = [event("run", "TestA"), event("run", "TestA/one"), event("pass", "TestA/one"),
                    event("pass", "TestA"), event("run", "TestB"), event("skip", "TestB"), event("pass")]

    def test_disjoint(self):
        groups = race.split(self.names)
        self.assertEqual(set(groups), set(race.JOBS) - {"race"})
        self.assertEqual(groups, race.split(list(reversed(self.names))))
        self.assertEqual(Counter(sum(groups.values(), [])), Counter(self.names))
        self.assertEqual(groups["race-long"], ["TestKillLongWay"])
        self.assertRaises(ValueError, race.split, self.names[:-1])
        self.assertRaises(ValueError, race.split, self.names + ["TestA"])

    def test_accounting(self):
        def read(rows):
            return race.verify(rows, [race.E2E], ["TestA", "TestB"], {"TestB"})

        self.assertEqual(read(self.log), (3, ["TestB"]))
        for i in range(len(self.log)):
            with self.subTest(index=i):
                self.assertRaises(ValueError, read, self.log[:i] + self.log[i+1:])
        for extra in (self.log[:4], [event("fail")], [event("run", "TestC"), event("pass", "TestC")]):
            self.assertRaises(ValueError, read, self.log + extra)
        self.assertRaises(ValueError, read, self.log[:-2] + [event("pass", "TestB"), event("pass")])
        self.assertRaises(ValueError, read, self.log[:3] + [event("skip", "TestA")] + self.log[4:])

    def test_race_invocations(self):
        for job in race.JOBS:
            with self.subTest(job=job), TemporaryDirectory() as directory:
                path = Path(directory)
                unit = job == "race"
                packages = ["internal/foo"] if unit else [race.E2E]
                inventory = ["TestOne"] if unit else self.names
                data = dict(packages=packages, inventory=inventory)
                selected = race.expected(job, data)
                want = ["go", "test", "-race", "-count=1", "-timeout", "180m", "-json"]
                if not unit:
                    workers = "1" if job in ("race-short", "race-long") else "2"
                    want.extend(["-parallel", workers])
                    want.extend(["-run", "^(" + "|".join(selected) + ")$"])
                want.extend(packages)

                samples = job in ("race-short", "race-long")

                def execute(args, *, stdout, env=None):
                    self.assertEqual(args, want)
                    names = selected.copy()
                    if samples:
                        self.assertEqual(env["FW_KILL_REV"], "commit")
                        self.assertEqual(Path(env["FW_KILL_EXPORT"]), (path / "reference").resolve())
                        for door in ("claude", "codex"):
                            self.record(path, door, False)
                            if job == "race-long":
                                self.record(path, door, True)
                            base = selected[0] + "/" + door
                            names.append(base)
                            cases = ["1-write_1", "10-write_10", "13-query", "15-write"] if job == "race-short" else [
                                "1-write_1", "15-write"]
                            names.extend(base + "/judge#1-" + case for case in cases)
                    for name in names:
                        for action in ("run", "pass"):
                            print(json.dumps(dict(Package=packages[0], Action=action, Test=name)), file=stdout)
                    print(json.dumps(dict(Package=packages[0], Action="pass")), file=stdout)
                    return CompletedProcess(args, 0)

                with patch.object(race, "plan", return_value=data), patch.object(race, "skips", return_value=set()), \
                        patch.object(race.subprocess, "run", side_effect=execute) as run:
                    race.run(job, path, "commit")
                    run.assert_called_once()
                    manifest = path / "race-plan.json"
                    saved = json.loads(manifest.read_text())
                    self.assertEqual(saved.get("command"), want)
                    if samples:
                        self.check_samples(path, job)
                    for wrong in (want + ["-parallel", "4"], want[1:], None):
                        saved["command"] = wrong
                        manifest.write_text(json.dumps(saved))
                        with self.assertRaisesRegex(ValueError, "race command"):
                            race.check(job, path, "commit")

    def record(self, path, door, long):
        points = [[f"write/{i}", "store"] for i in range(1, 13)]
        points += [["query", "read<probe.go:17<restart"], ["query", "read<probe.go:17<step"],
                   ["write", "out<probe.go:" + ("19" if long else "18") + "<step"]]
        data = dict(Revision="commit", Host="none", Door=door, Long=long, Happened="ok",
                    Points=[["judge", "judge#1", "53", action, place] for action, place in points])
        (path / "reference" / f"{door}-{str(long).lower()}.json").write_text(json.dumps(data))

    def check_samples(self, path, job):
        def reject():
            with self.assertRaises(ValueError):
                race.check(job, path, "commit")

        log = path / "race.jsonl"
        original = log.read_text()
        for wrong in ("judge#1-2-write_1", "judge#1-1-other", "judge#2-1-write_1"):
            log.write_text(original.replace("judge#1-1-write_1", wrong))
            reject()
        rows = [json.loads(line) for line in original.splitlines()]
        rows[-2]["Action"] = "skip"
        log.write_text("".join(json.dumps(row) + "\n" for row in rows))
        reject()
        log.write_text(original)
        folder = path / "reference"
        source = folder / "claude-false.json"
        raw = source.read_bytes()
        source.unlink()
        reject()
        source.write_bytes(raw.replace(b"restart", b"end"))
        reject()
        source.write_bytes(raw)
        (folder / "unexpected.json").write_bytes(raw)
        reject()
        (folder / "unexpected.json").unlink()
        race.check(job, path, "commit")

    def test_malformed_recording(self):
        for job in ("race-short", "race-long"):
            with self.subTest(job=job), TemporaryDirectory() as directory:
                path = Path(directory)
                folder = path / "reference"
                folder.mkdir()
                for door in ("claude", "codex"):
                    self.record(path, door, False)
                    if job == "race-long":
                        self.record(path, door, True)

                def check():
                    hashes = {p.name: sha256(p.read_bytes()).hexdigest() for p in folder.iterdir()}
                    race.sampled_tests(job, path, "commit", hashes)

                check()
                for digests in (None, [], ["codex"], True, {}, {"claude-false.json": "old"}):
                    with self.assertRaises(ValueError):
                        race.sampled_tests(job, path, "commit", digests)
                for source in folder.iterdir():
                    original = json.loads(source.read_text())
                    for key, value in dict(Revision="other", Host="rex", Door="other", Long=int(original["Long"]),
                                           Happened="", Points=[]).items():
                        with self.subTest(file=source.name, field=key), self.assertRaises(ValueError):
                            source.write_text(json.dumps(dict(original, **{key: value})))
                            check()
                    source.write_text(json.dumps(original))
                check()
        for bad in (True, 0, "9", -1):
            with self.assertRaisesRegex(ValueError, "invalid sample interval"):
                race.reference(".", "abc", "codex", True, set(), sample_interval=bad)

    def test_distinct_inventories(self):
        def read(job, path, revision):
            if job == "race":
                return ["TestUnit"], ["TestUnit"], []
            inv = sorted(self.names) + (["TestExtra"] if job == "race-a" else [])
            return inv, race.split(inv)[job], []

        with patch.object(race, "check", read), self.assertRaisesRegex(ValueError, "inventories differ"):
            race.aggregate(Path("."), "same")
