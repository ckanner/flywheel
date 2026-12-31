"""A passing process is insufficient if a race partition lost a test."""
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
                if job in ("race-a", "race-b", "race-busy"):
                    want.extend(["-parallel", "2"])
                if not unit:
                    want.extend(["-run", "^(" + "|".join(selected) + ")$"])
                want.extend(packages)

                def execute(args, *, stdout):
                    self.assertEqual(args, want)
                    for name in selected:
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
                    for wrong in (want + ["-parallel", "4"], want[1:], None):
                        saved["command"] = wrong
                        manifest.write_text(json.dumps(saved))
                        with self.assertRaisesRegex(ValueError, "race command"):
                            race.check(job, path, "commit")

    def test_distinct_inventories(self):
        def read(job, path, revision):
            if job == "race":
                return ["TestUnit"], ["TestUnit"], []
            inv = sorted(self.names) + (["TestExtra"] if job == "race-a" else [])
            return inv, race.split(inv)[job], []

        with patch.object(race, "check", read), self.assertRaisesRegex(ValueError, "inventories differ"):
            race.aggregate(Path("."), "same")
