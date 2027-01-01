"""Exercise selection and accounting for the real-program session batches."""
import json
import tempfile
import unittest
from pathlib import Path
from unittest import mock

import suite


class SessionSelection(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.settings = self.root / 'testdata/session_sets.json'
        self.settings.parent.mkdir()
        self.flags = ['', 'resume,expired'] + list('abcdefghijk')
        self.settings.write_text(json.dumps(self.flags))
        self.names = suite.expand_program([suite.PROGRAM], self.root)

    def test_each_setting_runs_exactly_once(self):
        cases = ['TestA'] + self.names + ['TestB']
        groups = [g for i in range(5) for g in suite.batches(cases[i::5], 32)]
        self.assertEqual(sorted(t for g in groups for t in g), sorted(cases))
        for group in groups:
            if group[0].startswith(suite.PREFIX):
                self.assertLessEqual(len(group), 2)
                self.assertTrue(all(t.startswith(suite.PREFIX) for t in group))
            else:
                self.assertTrue(all(t in ('TestA', 'TestB') for t in group))

    def test_invalid_settings(self):
        for flags in ([], self.flags[1:], self.flags + ['a'], self.flags + ['something/.*']):
            self.settings.write_text(json.dumps(flags))
            with self.assertRaises(SystemExit):
                suite.expand_program([suite.PROGRAM], self.root)
        self.settings.unlink()
        self.assertEqual(suite.expand_program([suite.PROGRAM], self.root), [suite.PROGRAM])

    def program(self, rows, parent='PASS', code=0):
        def invoke(args, **kw):
            self.assertIn('^TestSessionFuzzesTheProgram$/^(设置_|设置_resume,expired)$', args)
            self.assertEqual(args[args.index('-test.timeout') + 1], '20m')
            self.assertNotIn('FW_FUZZ', kw['env'])
            log = kw['stdout']
            if parent:
                log.write(f'--- {parent}: {suite.PROGRAM} (3.10s)\n')
            for status, n in rows:
                log.write(f'    --- {status}: {self.names[n]} (6.25s)\n')
            return mock.Mock(returncode=code)

        with mock.patch.object(suite.subprocess, 'run', invoke):
            return suite.go('unit', self.root, 'test', self.names[:2], self.root/'out')

    def test_parent_success_cannot_hide_absent_skipped_or_duplicate_settings(self):
        good = [('PASS', 0), ('PASS', 1)]
        got, loose = self.program(good)
        self.assertEqual(got, {name: ('PASS', 6.25) for name in self.names[:2]})
        self.assertFalse(loose)
        for rows in (good[:1], good + [good[0]], good + [('PASS', 2)]):
            self.assertTrue(self.program(rows)[1])
        self.assertEqual(self.program(good[:1] + [('SKIP', 1)])[0][self.names[1]][0], 'SKIP')
        self.assertTrue(self.program(good, parent=None)[1])
        self.assertTrue(self.program(good, parent='FAIL', code=1)[1])
        self.assertTrue(self.program(good, code=1)[1])


if __name__ == '__main__':
    unittest.main()
