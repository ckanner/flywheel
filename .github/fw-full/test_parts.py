import json
from pathlib import Path
import tempfile
import unittest

from check_parts import check


class PartCheck(unittest.TestCase):
    def test_all(self):
        with tempfile.TemporaryDirectory() as tmp:
            for door in ("claude", "codex"):
                for n in range(1, 4):
                    f = Path(tmp) / f"kill-long-{door}-{n}" / "part.json"
                    f.parent.mkdir()
                    row = dict(Plan="a"*64, Revision="rev", Parts=3, Part=n, Door=door,
                               Total=14, Run=len(range(n-1, 14, 3)), Spared=0, Missed=0)
                    f.write_text(json.dumps(row))
            check(tmp, "rev")
            for field, bad in dict(Plan="b"*64, Revision="old", Part=1, Parts=4, Door="claude",
                                   Run=5, Missed=1, Total=15, Spared=-1).items():
                with self.subTest(field=field), self.assertRaises(ValueError):
                    f.write_text(json.dumps({**row, field: bad}))
                    check(tmp, "rev")
            f.unlink()
            with self.assertRaises(ValueError):
                check(tmp, "rev")


if __name__ == "__main__":
    unittest.main()
