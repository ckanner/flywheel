#!/usr/bin/env python3
"""不带 Rex 的全量测试：分片跑，没料到的红单独再跑一次，最后合成一份汇总，和预期名单比。

  suite.py run <代码目录> <结果目录> <第几片> <共几片>
  suite.py sum <代码目录> <各片结果的上级目录> <汇总目录> <提交> <共几片>
  suite.py list <代码目录>        只列出要跑哪些，核对两张名单里的名字，不跑

两张名单，一行一条，# 后面是说明：
  expected.txt    <e2e|unit> <red|skip> <测试名>   预期没过、预期跳过的。别的都该过
  not-on-ci.txt   <e2e|unit> <测试名>              CI 上不跑的，要写原因
要测的那个提交自己带着名单就用它的，没带就用这个脚本旁边的。

名单里该红的，红了就算数。不该红却红了的、没有结果的，等别的都跑完，单独起一个进程再跑一次，保留两次结果。重跑才过、整批崩溃、清场失败都要查，不能作为通过。"""
import json, os, pathlib, re, subprocess, sys, time

HERE = pathlib.Path(__file__).resolve().parent
KINDS = {'e2e': '端到端', 'unit': '单元'}
BATCH, UNIT_BATCH = 6, 32  # 同批并行两个场地，下一批等进程清理完
DONE = re.compile(r'^--- (PASS|FAIL|SKIP): (Test\w*) \(([\d.]+)s\)', re.M)
# 不挂在哪一条测试名下的毛病：留下了进程、整批到点、程序崩了。整批退出不是 0 的时候才看
LOOSE = re.compile(r'^(?:FAIL 收场核对|FAIL：|panic: |fatal error: |signal: ).*', re.M)

def lists(src):
    at = src / '.github/fw-full'
    at = at if (at / 'expected.txt').exists() else HERE
    def rows(name, n):
        out = []
        for i, l in enumerate((at / name).read_text().splitlines(), 1):
            if w := l.split('#')[0].split():
                if len(w) != n or w[0] not in KINDS: sys.exit(f'{name} 第 {i} 行看不懂：{l}')
                out.append(w)
        return out
    want = {}
    for k, how, t in rows('expected.txt', 3):
        if how not in ('red', 'skip'): sys.exit(f'expected.txt：{t} 只能写 red 或 skip')
        if (k, t) in want: sys.exit(f'expected.txt：{t} 写了两遍')
        want[k, t] = {'red': 'FAIL', 'skip': 'SKIP'}[how]
    return want, {(k, t) for k, t in rows('not-on-ci.txt', 2)}

def env(kind):
    e = {k: v for k, v in os.environ.items() if not k.startswith(('FW_', 'REX_'))}
    e['FW_E2E_HOST' if kind == 'e2e' else 'FW_HOST'] = 'none'
    if os.environ.get('FW_HEARTBEAT'): e['FW_HEARTBEAT'] = os.environ['FW_HEARTBEAT']
    return e

PROGRAM = 'TestSessionFuzzesTheProgram'
PREFIX = PROGRAM + '/设置_'
SUBTEST = re.compile(r'^ +--- (PASS|FAIL|SKIP): (' + PREFIX + r'[a-z,]*) \(([\d.]+)s\)', re.M)

def expand_program(names, directory):
    """Keep the test's own set list authoritative, including the empty set."""
    path = pathlib.Path(directory) / 'testdata/session_sets.json'
    if PROGRAM not in names or not path.exists():  # Older commits use the unsplit parent.
        return names
    flags = json.loads(path.read_text())
    if (not isinstance(flags, list) or len(flags) < 13 or '' not in flags or
            any(not isinstance(f, str) or not re.fullmatch(r'(?:[a-z]+(?:,[a-z]+)*)?', f) for f in flags)
            or len(set(flags)) != len(flags)):
        sys.exit('Invalid session settings')
    pos = names.index(PROGRAM)
    return names[:pos] + [PREFIX + f for f in flags] + names[pos + 1:]

SUGGEST = 'TestEveryCommandWeSuggestWorks'
COLUMN = SUGGEST + '//'  # -run matches every scene, then just the named place.
CASE = re.compile(r'^ +--- (PASS|FAIL|SKIP): (' + SUGGEST + r'/\S+) \(([\d.]+)s\)', re.M)
START = re.compile(r'^=== RUN +(' + SUGGEST + r'/\S+)$', re.M)

def suggestions(directory):
    data = json.loads((pathlib.Path(directory) / 'testdata/suggestions.json').read_text())
    def labels(field, least):
        names = data[field]
        if not isinstance(names, list) or len(names) < least or not all(isinstance(s, str) for s in names):
            sys.exit(f'Invalid suggestion {field}')
        names = [s.replace(' ', '_') for s in names]
        if len(set(names)) != len(names) or any(not s or re.search(r'[/\s#]', s) for s in names):
            sys.exit(f'Invalid suggestion {field}')
        return names
    places, scenes = labels('places', 5), labels('scenes', 29)
    if not all(re.fullmatch(r'\w+', p) for p in places):
        sys.exit('Invalid suggestion place selector')
    return {COLUMN + p: sorted(f'{SUGGEST}/{s}/{p}' for s in scenes) for p in places}

def expand_suggestions(names, directory):
    if SUGGEST not in names or not (pathlib.Path(directory) / 'testdata/suggestions.json').exists():
        return names  # Pre-matrix commits run the whole parent.
    pos = names.index(SUGGEST)
    return names[:pos] + list(suggestions(directory)) + names[pos + 1:]

def batches(names, size):
    # Independent processes keep the same twenty-minute budget and two
    # workers. Do not mix a parent selection with ordinary top-level tests.
    for t in names:
        if t.startswith(COLUMN):
            yield [t]
    names = [t for t in names if not t.startswith(COLUMN)]
    for is_program, width in ((True, 2), (False, size)):
        group = [t for t in names if t.startswith(PREFIX) == is_program]
        for b in range(0, len(group), width):
            yield group[b:b + width]

def build(src, bins):
    """每个测试包编成一个程序，返回 [(类, 包, 目录, 程序, [测试名])]。"""
    subprocess.run(['go', 'build', '-tags', 'fwtest', '-o', os.devnull, './cmd/fw'], cwd=src, check=True)
    fmt = '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}\t{{.Dir}}{{end}}'
    out = []
    for l in subprocess.run(['go', 'list', '-f', fmt, './...'], cwd=src, check=True, capture_output=True, text=True).stdout.splitlines():
        if not l: continue
        path, dir = l.split('\t')
        pkg = '-'.join(path.split('/')[-2:]); kind = 'e2e' if pkg == 'internal-e2e' else 'unit'
        exe = bins / (pkg + '.test')
        subprocess.run(['go', 'test', '-c', '-o', exe, path], cwd=src, check=True)
        said = subprocess.run([exe, '-test.list', '.'], cwd=dir, env=env(kind), check=True, capture_output=True, text=True).stdout
        names = re.findall(r'^Test\w*$', said, re.M)
        out.append((kind, pkg, dir, exe, expand_suggestions(expand_program(names, dir), dir)))
    seen = set()
    for kind, _, _, _, names in out:
        for t in names:
            if (kind, t) in seen: sys.exit(f'{t}：两个包里同名，汇总分不开')
            seen.add((kind, t))
    return out

def go(kind, dir, exe, names, out):
    """一个进程跑这几条。返回 {名字: (结果, 秒)}、不挂在测试名下的毛病。"""
    program = all(t.startswith(PREFIX) for t in names)
    column = len(names) == 1 and names[0].startswith(COLUMN)
    pattern = '^(' + '|'.join(names) + ')$'
    if column:
        expected = suggestions(dir)[names[0]]
        pattern = '^' + SUGGEST + '$//^' + names[0][len(COLUMN):] + '$'
    if program:
        pattern = '^' + PROGRAM + '$/^(' + '|'.join(t.split('/')[1] for t in names) + ')$'
    with open(out, 'w') as f:
        code = subprocess.run(['nice', exe, '-test.run', pattern, '-test.v', '-test.parallel', '2', '-test.timeout', '20m'],
                              cwd=dir, env=env(kind), stdin=subprocess.DEVNULL, stdout=f, stderr=subprocess.STDOUT).returncode
    text = out.read_text(errors='replace')
    got = {t: (r, float(s)) for r, t, s in DONE.findall(text) if t in names}
    loose = [m[0][:200] for m in LOOSE.finditer(text)] if code else []
    if column:
        rows = CASE.findall(text)
        if sorted(START.findall(text)) != expected or sorted(t for _, t, _ in rows) != expected:
            loose.append('提示命令的场景缺失、重复或超出指定范围')
        if [r for r, t, _ in DONE.findall(text) if t == SUGGEST] != ['PASS']:
            loose.append('提示命令整组未通过')
        if any(r != 'PASS' for r, _, _ in rows):
            loose.append('提示命令有未通过或跳过的场景')
        status = 'FAIL' if code or loose else 'PASS'
        got = {names[0]: (status, sum(float(s) for _, _, s in rows))}
    if program:
        rows = SUBTEST.findall(text)
        got = {t: (r, float(s)) for r, t, s in rows if t in names}
        if sorted(t for _, t, _ in rows) != sorted(names):
            loose.append('会话程序的设置缺失、重复或超出指定范围')
        if [r for r,t,_ in DONE.findall(text) if t == PROGRAM] != ['PASS']:
            loose.append('会话程序整组未通过')
    if code and not loose and len(got) == len(names) and all(r != 'FAIL' for r, _ in got.values()): loose = [f'每一条都没说不过，整批却退出 {code}']
    return got, loose

def run(src, out, i, n):
    out.mkdir(parents=True, exist_ok=True); (out / f'shard-{i}').write_text('起来过\n'); bins = out.parent / 'bins'; bins.mkdir(exist_ok=True)
    began = time.time()
    def say(*a):
        s = os.statvfs(out); print(f'{int(time.time() - began):5d}s  盘 {s.f_bavail * s.f_frsize >> 30}GB  负载 {os.getloadavg()[0]:.1f} ', *a, flush=True)
    want, off = lists(src); pkgs = build(src, bins); say('编好了')
    tests, notes, turn = {}, [], 0
    todo = []
    for kind, pkg, dir, exe, names in pkgs:
        mine = []
        for t in names:  # 一条一条轮着发给各片：挨着的多半一样慢，这样就摊开了
            if (kind, t) in off: continue
            if turn % n == i - 1: mine.append(t)
            turn += 1
        size = BATCH if kind == 'e2e' else UNIT_BATCH
        todo += [(kind, pkg, dir, exe, group, f'{pkg}-{b:02d}') for b, group in enumerate(batches(mine, size), 1)]
    def batch(kind, pkg, dir, exe, names, tag):
        say(tag, '开始', ' '.join(names))
        at = time.time(); got, loose = go(kind, dir, exe, names, out / (tag + '.out'))
        for t in names:
            tests[t] = dict(kind=kind, pkg=pkg, batch=tag, first=got.get(t, ('NONE', 0))[0], secs=got.get(t, ('', 0))[1])
            if tests[t]['first'] == 'NONE' or tests[t]['first'] == 'FAIL' != want.get((kind, t)): again.append((kind, dir, exe, t))
        notes.extend(f'{tag}：{x}' for x in loose)
        say(tag, f'{len(names)} 条，{int(time.time() - at)} 秒，没过或者没结果 {sum(tests[t]["first"] in ("FAIL", "NONE") for t in names)}')
    again = []
    for row in todo:
        batch(*row)
    for kind, dir, exe, t in sorted(again, key=lambda x: x[3]):
        got, loose = go(kind, dir, exe, [t], out / f'again-{t.replace("/", "-")}.out')
        tests[t]['again'], tests[t]['again_secs'] = got.get(t, ('NONE', 0)); tests[t]['loose'] = loose
        notes.extend(f'单独再跑 {t}：{x}' for x in loose)
        say('单独再跑', t, tests[t]['first'], '→', tests[t]['again'])
    say('跑完了')
    listed = {k: [t for kind, *_, names in pkgs if kind == k for t in names] for k in KINDS}
    (out / f'result-{i}.json').write_text(json.dumps(dict(shard=i, listed=listed, tests=tests, notes=notes, secs=int(time.time() - began)), ensure_ascii=False, indent=1))

def strange(want, off, listed):
    return [f'{name}：{t} 代码里没有（{KINDS[k]}）' for name, rows in (('expected.txt', want), ('not-on-ci.txt', off)) for k, t in sorted(rows) if t not in listed[k]] \
         + [f'{t} 两张名单里都有' for k, t in sorted(set(want) & off)]

def total(src, inp, out, commit, n):
    out.mkdir(parents=True, exist_ok=True); want, off = lists(src)
    reports = [json.loads(f.read_text()) for f in inp.rglob('result-*.json')]
    parts = {d['shard']: d for d in reports}
    lost = [i for i in range(1, n + 1) if i not in parts]
    tests = {t: v for d in parts.values() for t, v in d['tests'].items()}
    listed = next(iter(parts.values()))['listed'] if parts else {k: [] for k in KINDS}
    end = lambda v: v.get('again', v['first'])
    L, bad = [f'最后一趟 · 程序 {commit[:8]} · 不带 Rex · GitHub', ''], []
    for k, name in KINDS.items():
        due = [t for t in listed[k] if (k, t) not in off]
        now = {t: end(tests[t]) if t in tests else 'NONE' for t in due}
        num = lambda s: sum(v == s for v in now.values())
        L.append(f'{name}：{len(due)} 条，{num("PASS")} 过、{num("FAIL")} 没过、{num("SKIP")} 跳过' + (f'、{num("NONE")} 没结果' if num('NONE') else ''))
        L += ['没过的：'] + [f'  {t}' for t in sorted(now) if now[t] == 'FAIL'] + ['']
        for t in sorted(now):
            exp = want.get((k, t), 'PASS')
            if t not in tests and lost: continue  # 那一片没交结果，下面说一句就够，不一条一条列
            if now[t] != exp: bad.append((exp, now[t], f'  {t}（{name}，{tests[t]["batch"] if t in tests else "哪一片都没跑到"}）'))
    D = ['和预期名单比：']
    def group(title, f):
        if rows := [x for e, r, x in bad if f(e, r)]: D.append(f'{title} {len(rows)} 条'); D.extend(rows)
    group('多出来的红', lambda e, r: r == 'FAIL')
    group('没有结果', lambda e, r: r == 'NONE')
    group('该红的变绿了（从 expected.txt 删掉）', lambda e, r: e == 'FAIL' and r == 'PASS')
    group('没料到的跳过', lambda e, r: r == 'SKIP')
    group('该跳过的跑了', lambda e, r: e == 'SKIP' and r == 'PASS')
    wrong = [f'第 {i} 片没交结果，它那些测试没跑，这一趟不算数（上面的数不全）' for i in lost] + strange(want, off, listed)
    if len(parts) != len(reports) or not set(parts).issubset(range(1, n + 1)):
        wrong.append('分片编号重复或越界')
    if any(d['listed'] != listed for d in reports):
        wrong.append('分片所列的测试不一致')
    if not tests or len(tests) != sum(len(d['tests']) for d in reports):
        wrong.append('测试为空，或跨片重复')
    due = {(k, t) for k in KINDS for t in listed[k] if (k, t) not in off}
    if {(v['kind'], t) for t, v in tests.items()} != due:
        wrong.append('实交的测试名和应跑的名单不一致')
    D += wrong
    if not bad and not wrong: D.append('名单一致')
    L += D + ['']
    flaky = [f'  {t}（{KINDS[v["kind"]]}）' for t, v in sorted(tests.items()) if v['first'] in ('FAIL', 'NONE') and end(v) == 'PASS']
    L += [f'头一遍没过、单独再跑过了：{len(flaky)} 条'] + flaky + ['']
    notes = [f'第 {i} 片 {x}' for i, d in sorted(parts.items()) for x in d['notes']]
    same = not (bad or wrong or notes or flaky)
    L += [f'不挂在哪一条名下的毛病：{len(notes)} 条'] + ['  ' + x for x in notes] + ['']
    L += ['各片用时：' + '，'.join(f'{i} 片 {d["secs"] // 60} 分 {d["secs"] % 60} 秒' for i, d in sorted(parts.items()))]
    text = '\n'.join(L) + '\n'
    (out / 'summary.txt').write_text(text)
    (out / 'tests.json').write_text(json.dumps(tests, ensure_ascii=False, indent=1, sort_keys=True))
    print(text)
    if at := os.environ.get('GITHUB_STEP_SUMMARY'):
        with open(at, 'a') as f: f.write(f'## {"符合预期（跳过和已知失败见下）" if same else "需要核查"}\n\n```\n{text}```\n')
    return 0 if same else 1

if __name__ == '__main__':
    a = sys.argv[1:]; P = lambda x: pathlib.Path(x).resolve()
    if a[0] == 'run': run(P(a[1]), P(a[2]), int(a[3]), int(a[4]))
    elif a[0] == 'sum': sys.exit(total(P(a[1]), P(a[2]), P(a[3]), a[4], int(a[5])))
    elif a[0] == 'list':
        import tempfile
        want, off = lists(P(a[1]))
        with tempfile.TemporaryDirectory() as d: listed = {k: [t for kind, *_, names in b if kind == k for t in names] for b in [build(P(a[1]), pathlib.Path(d))] for k in KINDS}
        for k in KINDS: print(KINDS[k], len([t for t in listed[k] if (k, t) not in off]), '条')
        s = strange(want, off, listed); print('\n'.join(s) or '名单里的名字都对得上'); sys.exit(bool(s))
