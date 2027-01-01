import json
from pathlib import Path
import tempfile
import unittest

from check_parts import check, reference


class PartCheck(unittest.TestCase):
    def test_all(self):
        for count in (3, 5):
            with self.subTest(count=count):
                self.exercise(count)
        for bad in (0, 1, -1, "5", True):
            with self.assertRaises(ValueError):
                check(".", "rev", bad)
            with self.assertRaises(ValueError):
                check(".", "rev", short_parts=bad)

    def exercise(self, count):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "reference").mkdir()
            for door in ("claude", "codex"):
                covered = set()
                for route, parts in (("short", 2), ("long", count)):
                    long = route == "long"
                    places = ["remove"] * 12 + ["ping<probe.go:9<start", "ping<probe.go:9<idle",
                                               f"reply<probe.go:{1 + int(long)}<idle"]
                    recording = dict(Revision="rev", Door=door, Host="none", Long=long, Happened="ok",
                                     Points=[["judge", "judge#1", "71", "remove", x] for x in places])
                    source = root / "reference" / f"{door}-{str(long).lower()}.json"
                    source.write_text(json.dumps(recording))
                    plan, targets = reference(tmp, "rev", door, long, covered)
                    expected = list(range(1, 13)) + ([15] if long else [13, 15])
                    self.assertEqual(targets, [f"judge#1/{i}" for i in expected])
                    for n in range(1, parts + 1):
                        f = root / f"kill-{route}-{door}-{n}" / "part.json"
                        f.parent.mkdir()
                        selected = targets[n-1::parts]
                        row = dict(Plan=plan, Revision="rev", Parts=parts, Part=n, Door=door, Long=long,
                                   Total=len(targets), Run=len(selected), Spared=0, Missed=0, Targets=selected)
                        f.write_text(json.dumps(row))
            if count == 5:
                check(tmp, "rev")
            check(tmp, "rev", count)
            for field, bad in dict(Plan="b"*64, Revision="old", Part=1, Parts=4, Door="claude",
                                   Run=5, Missed=1, Total=15, Spared=-1, Long=False,
                                   Targets=[selected[0]]*len(selected)).items():
                with self.subTest(field=field), self.assertRaises(ValueError):
                    f.write_text(json.dumps({**row, field: bad}))
                    check(tmp, "rev", count)
            f.write_text(json.dumps(row))
            recording["Points"][-1][4] += "changed"
            source.write_text(json.dumps(recording))
            with self.assertRaisesRegex(ValueError, "different references"):
                check(tmp, "rev", count)
            f.unlink()
            with self.assertRaisesRegex(ValueError, "missing or unexpected"):
                check(tmp, "rev", count)


if __name__ == "__main__":
    unittest.main()
