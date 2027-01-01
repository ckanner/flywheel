import os
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import boot


class TestReviewSnapshot(unittest.TestCase):
    def setUp(self):
        workspace = tempfile.TemporaryDirectory()
        self.addCleanup(workspace.cleanup)
        self.root = Path(workspace.name)
        self.bundle = self.root / "task.tgz"
        self.home = self.root / "home"
        self.home.mkdir()
        self.events = self.home / "events.jsonl"
        self.events.write_bytes(b"review")
        self.state = self.home / "state.json"
        self.state.write_bytes(b"earlier")

    def capture(self, on_add):
        add = tarfile.TarFile.add

        def observed(tar, path, *args, **kwargs):
            on_add(path)
            return add(tar, path, *args, **kwargs)

        with patch.object(tarfile.TarFile, "add", observed), patch.object(boot.time, "sleep"):
            boot.capture(self.root, self.bundle, (self.home,), self.events, b"review")

    def test_atomic_replace_and_same_name_change(self):
        pending = self.home / "state.json.write.tmp"
        pending.write_bytes(b"current")
        seen = []

        def progress(path):
            if path == self.home:
                seen.append(path)
                if len(seen) == 1:
                    pending.replace(self.state)
                elif len(seen) == 2:
                    # This time the set of file names does not change.
                    other = self.root / "next"
                    other.write_bytes(b"updated")
                    other.replace(self.state)

        self.capture(progress)
        self.assertEqual(len(seen), 3)
        with tarfile.open(self.bundle) as tar:
            self.assertCountEqual(tar.getnames(), ["home", "home/events.jsonl", "home/state.json"])
            self.assertEqual(tar.extractfile("home/state.json").read(), b"updated")
            self.assertEqual(tar.extractfile("home/events.jsonl").read(), b"review")

    def test_never_accept_a_different_ledger(self):
        def append(path):
            if path == self.home:
                self.events.write_bytes(b"review completed")

        with self.assertRaisesRegex(RuntimeError, "ledger changed"):
            self.capture(append)
        self.assertFalse(self.bundle.exists())

    def test_reject_special_files_and_swapped_links(self):
        extra = self.home / "extra"
        os.mkfifo(extra)
        with self.assertRaisesRegex(RuntimeError, "unexpected file type at home/extra"):
            self.capture(lambda path: None)
        extra.unlink()
        extra.symlink_to(self.state)
        with self.assertRaisesRegex(RuntimeError, "unexpected file type"):
            self.capture(lambda path: None)
        extra.unlink()

        def replace(path):
            if path == self.state:
                self.state.unlink()
                self.state.symlink_to(self.events)

        with self.assertRaisesRegex(RuntimeError, "unexpected archive member"):
            self.capture(replace)
        self.assertFalse(self.bundle.exists())

    def test_unstable_source_does_not_publish_partial_archive(self):
        def churn(path):
            if path == self.home:
                with self.state.open("ab") as f:
                    f.write(b"!")

        with self.assertRaisesRegex(RuntimeError, "stable review snapshot"):
            self.capture(churn)
        self.assertFalse(self.bundle.exists())
        self.assertEqual(list(self.root.iterdir()), [self.home])
