"""对汇总门禁做反例检查，不把重跑、崩溃、漏报说成通过。"""
import contextlib
import io
import json
import os
import tempfile
import unittest
from pathlib import Path

import suite


class Summary(unittest.TestCase):
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        self.path = Path(scratch.name)
        lists = self.path / '.github/fw-full'
        lists.mkdir(parents=True)
        (lists / 'expected.txt').write_text('unit skip TestReserved\n')
        (lists / 'not-on-ci.txt').write_text('')
        self.report = dict(shard=1, listed=dict(unit=['TestA', 'TestReserved'], e2e=[]),
                           tests=dict(TestA=dict(kind='unit', first='PASS', batch='unit-1'),
                                      TestReserved=dict(kind='unit', first='SKIP', batch='unit-1')),
                           notes=[], secs=1)

    def status(self, count=1):
        (self.path / 'result-1.json').write_text(json.dumps(self.report))
        with contextlib.redirect_stdout(io.StringIO()):
            return suite.total(self.path, self.path, self.path / 'out', 'abc', count)

    def test_complete(self):
        self.assertEqual(self.status(), 0)
        self.assertNotEqual(self.status(2), 0)
        self.report['tests'].pop('TestA')
        self.assertNotEqual(self.status(), 0)

    def test_flaky(self):
        self.report['tests']['TestA'].update(first='FAIL', again='PASS')
        self.assertNotEqual(self.status(), 0)

    def test_loose(self):
        self.report['notes'].append('panic: broken')
        self.assertNotEqual(self.status(), 0)

    def test_duplicates(self):
        (self.path / 'result-2.json').write_text(json.dumps(self.report))
        self.assertNotEqual(self.status(), 0)
        self.report['shard'] = 2
        self.assertNotEqual(self.status(2), 0)


if __name__ == '__main__':
    os.environ.pop('GITHUB_STEP_SUMMARY', None)
    unittest.main()
