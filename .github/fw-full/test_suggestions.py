"""Run each of the suggested commands in all five original environments."""
import json
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import suite


class Suggestions(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.file = self.root / 'testdata/suggestions.json'
        self.file.parent.mkdir()
        self.places = ['普通终端', '客户端里', '其他任务', 'HOME 不同', '目录不同']
        self.scenes = [f'场景 {i}' for i in range(29)]
        self.save()
        self.columns = suite.expand_suggestions([suite.SUGGEST], self.root)
        self.case = self.columns[3]
        self.rows = [suite.SUGGEST + f'/场景_{i}/HOME_不同' for i in range(29)]

    def save(self):
        self.file.write_text(json.dumps(dict(places=self.places, scenes=self.scenes)))

    def test_schedule(self):
        names = ['TestA', suite.SUGGEST, 'TestB', suite.PREFIX]
        tests = suite.expand_suggestions(names, self.root)
        groups = [list(suite.batches(tests[i::5], 6)) for i in range(5)]
        self.assertEqual(sorted(t for g in groups for b in g for t in b), sorted(tests))
        self.assertEqual(len(self.columns), 5)
        for i, name in enumerate(self.columns):
            self.assertIn([name], groups[(i + 1) % 5])
        self.file.unlink()
        self.assertEqual(suite.expand_suggestions(names, self.root), names)

    def test_bad_manifest(self):
        for scene in ('场景_0', 'a/b', '', 'a#1'):
            self.scenes[-1] = scene
            self.save()
            with self.assertRaises(SystemExit):
                suite.suggestions(self.root)
        self.scenes.pop()
        self.save()
        with self.assertRaises(SystemExit):
            suite.suggestions(self.root)

    def simulate(self, starts=None, rows=None, status='PASS', parent='PASS', code=0):
        def invoke(args, **kw):
            self.assertIn('^TestEveryCommandWeSuggestWorks$//^HOME_不同$', args)
            self.assertEqual(args[args.index('-test.parallel') + 1], '2')
            self.assertEqual(args[args.index('-test.timeout') + 1], '20m')
            log = kw['stdout']
            for t in self.rows if starts is None else starts:
                log.write(f'=== RUN   {t}\n')
            if parent:
                log.write(f'--- {parent}: {suite.SUGGEST} (0.00s)\n')
            for t in self.rows if rows is None else rows:
                log.write(f'    --- {status}: {t} (4.00s)\n')
            return mock.Mock(returncode=code)
        with mock.patch('suite.subprocess.run', side_effect=invoke):
            return suite.go('e2e', self.root, 'test', [self.case], self.root / 'log')

    def test_receipts(self):
        self.assertEqual(self.simulate(), ({self.case: ('PASS', 116)}, []))
        for kwargs in (dict(rows=[]), dict(starts=self.rows[:-1]),
                       dict(rows=self.rows + self.rows[:1]), dict(rows=self.rows[:-1] + self.rows[:1]),
                       dict(rows=self.rows[:-1] + [self.rows[-1].replace('HOME_不同', '其他任务')]),
                       dict(status='SKIP'), dict(status='FAIL'), dict(parent='FAIL'),
                       dict(parent=None), dict(code=1)):
            with self.subTest(kwargs=kwargs):
                result, _ = self.simulate(**kwargs)
                self.assertEqual(result[self.case][0], 'FAIL')


if __name__ == '__main__':
    unittest.main()
