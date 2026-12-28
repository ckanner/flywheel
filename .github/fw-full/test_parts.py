import json
from pathlib import Path
import tempfile
import unittest

from check_parts import check


class PartCheck(unittest.TestCase):
    def test_all(self):
        for count in (3, 5):
            with self.subTest(count=count):
                self.exercise(count)
        for bad in (0, 1, -1, "5"):
            with self.assertRaises(ValueError):
                check(".", "rev", bad)

    def exercise(self, count):
        with tempfile.TemporaryDirectory() as tmp:
            for door in ("claude", "codex"):
                for n in range(1, count + 1):
                    f = Path(tmp) / f"kill-long-{door}-{n}" / "part.json"
                    f.parent.mkdir()
                    row = dict(Plan="a"*64, Revision="rev", Parts=count, Part=n, Door=door,
                               Total=14, Run=len(range(n-1, 14, count)), Spared=0, Missed=0)
                    f.write_text(json.dumps(row))
            if count == 5:
                check(tmp, "rev")
            check(tmp, "rev", count)
            for field, bad in dict(Plan="b"*64, Revision="old", Part=1, Parts=4, Door="claude",
                                   Run=5, Missed=1, Total=15, Spared=-1).items():
                with self.subTest(field=field), self.assertRaises(ValueError):
                    f.write_text(json.dumps({**row, field: bad}))
                    check(tmp, "rev", count)
            f.unlink()
            with self.assertRaises(ValueError):
                check(tmp, "rev", count)


if __name__ == "__main__":
    unittest.main()
