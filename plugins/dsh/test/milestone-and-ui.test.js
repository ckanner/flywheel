import assert from 'node:assert/strict';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test, { after } from 'node:test';
import { Context } from '@deepseek-ai/cordis';
import { apply } from '../src/index.js';
import {
  validMilestoneTriageCommand,
  validMilestoneUserAction,
  milestoneUserAction,
  milestoneUserProjection,
} from '../src/milestone-control.js';
import { readTaskTraceDetail } from '../src/trace-parser.js';
import { act, closeClientHarness, envelope, mountWorkbench } from './support/client-harness.js';

after(closeClientHarness);

test('milestone-control validates retry/accept commands, projection, host proofs, and blocks LLM tool invocation', async () => {
  const retryCmd = {
    action: 'retry',
    'milestone-id': 'M-01',
    revision: 15,
    reason: 'Re-run L2 after npm ci',
    guidance: 'Ignore synthetic preload fuzzing edge cases.',
  };
  assert.equal(validMilestoneTriageCommand(retryCmd), true);
  assert.equal(validMilestoneTriageCommand({ ...retryCmd, action: 'remediate' }), true);
  assert.equal(validMilestoneTriageCommand({ ...retryCmd, action: 'accept' }), true);
  assert.equal(validMilestoneTriageCommand({ ...retryCmd, action: 'replan' }), false);
  assert.equal(validMilestoneTriageCommand({ ...retryCmd, revision: 0 }), false);
  assert.equal(validMilestoneTriageCommand({ ...retryCmd, reason: '   ' }), false);
  assert.equal(validMilestoneTriageCommand({ ...retryCmd, extra: 1 }), false);

  const rawInput = JSON.stringify({ action: 'milestone', taskDir: '/repo/docs/t', milestone: retryCmd });
  let proj = milestoneUserProjection.init({}, 0);
  proj = milestoneUserProjection.apply(proj, {
    seq: 1,
    type: 'command/run',
    data: { name: 'flywheel', commandId: 'cmd-m1', args: rawInput, source: { kind: 'user' } },
  });
  const proof = milestoneUserAction(JSON.parse(rawInput), { id: 'sess-m' }, 'cmd-m1', rawInput, proj);
  assert.equal(validMilestoneUserAction(proof, retryCmd, '/repo/docs/t'), true);
  assert.equal(validMilestoneUserAction({ ...proof, milestoneId: 'M-99' }, retryCmd, '/repo/docs/t'), false);

  // Verify model tool rejects action === 'milestone'
  const home = await mkdtemp(join(tmpdir(), 'fw-ms-tool-'));
  const origHome = process.env.HOME;
  try {
    process.env.HOME = home;
    const cordis = new Context();
    let mountedPromise = null;
    const registeredTools = new Map();
    const ctx = {
      sessionProjections: { register() {}, stateOf() { return null; } },
      commands: { register() {} },
      tools: { register(def) { registeredTools.set(def.name, def); } },
      workingDirectory: { get() { return home; } },
      on() {},
      inject(_deps, cb) { mountedPromise = cb(cordis); },
    };
    apply(ctx, {});
    await mountedPromise;
    const tool = registeredTools.get('flywheel_control');
    await assert.rejects(
      () => tool.execute({ action: 'milestone', taskDir: home, milestone: retryCmd }, { agent: {}, callId: 'c1' }),
      /model tools cannot triage escalated milestones/i,
    );
  } finally {
    process.env.HOME = origHome;
    await rm(home, { recursive: true, force: true });
  }
});

test('SPEC-09: trace-parser reliably extracts ACP usage_update contextUsage in top-level and nested forms', async () => {
  const root = await mkdtemp(join(tmpdir(), 'fw-acp-usage-'));
  const taskDir = join(root, 'task');
  try {
    await mkdir(join(taskDir, '.traces'), { recursive: true });
    const lines = [
      JSON.stringify({
        kind: 'start',
        invocationId: 'call-agy-1',
        key: 'execute/M01-T01',
        role: 'execute',
        scope: 'M01-T01',
        harness: 'antigravity',
        model: 'gemini-4-neon',
        cwd: root,
        workspaceCwd: root,
        ts: '2026-11-27T01:00:00.000Z',
      }),
      JSON.stringify({
        kind: 'event',
        ts: '2026-11-27T01:00:05.000Z',
        line: JSON.stringify({ sessionUpdate: 'usage_update', used: 42000, size: 1000000 }),
      }),
      JSON.stringify({
        kind: 'event',
        ts: '2026-11-27T01:00:10.000Z',
        line: JSON.stringify({ type: 'usage_update', data: { contextUsed: 84000, contextSize: 1000000 } }),
      }),
      JSON.stringify({
        kind: 'end',
        ts: '2026-11-27T01:00:15.000Z',
        exitCode: 0,
        harness: 'antigravity',
        model: 'gemini-4-neon',
        text: 'Done',
      }),
    ].join('\n');
    await writeFile(join(taskDir, '.traces', 'live-call-agy-1.jsonl'), lines, 'utf8');
    const detail = await readTaskTraceDetail(taskDir, 'call-agy-1');
    assert.deepEqual(detail.trace?.contextUsage, { used: 84000, size: 1000000 });
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test('SPEC-10 to SPEC-14: Stage 1 blocked separation, bottom Milestone triage & blocked details, collapsed plan revision, running highlight, and 1-based turn counter', async t => {
  const actCalls = [];
  const taskDir = '/repo/docs/sample-app';
  const ui = await mountWorkbench(t, {
    query: async input => {
      if (input.action === 'runs') {
        return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [{ taskDir, cwd: '/repo', slug: 'sample-app', status: 'escalated', running: false }] });
      }
      if (input.action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: false,
          state: {
            slug: 'sample-app',
            status: 'escalated',
            revision: 88,
            planning: {
              phase: 'approved',
              requests: [
                { id: 'rev-1', scope: 'milestone', 'scope-id': 'M-01', status: 'passed', feedback: 'Returned packet M01-T01: fix lint' },
              ],
            },
            sessions: {
              records: {
                'review/M01-T02': {
                  reason: 'output-limit truncated before terminal receipt',
                  quality: { 'confirmed-turns': 0 },
                  last: { id: 'call-blocked-rev', status: 'blocked' },
                },
              },
            },
            milestones: {
              'M-01': {
                status: 'in-progress',
                gate: {
                  pass: true,
                  identity: 'sha-head-1',
                  judge: {
                    verdict: 'return',
                    score: 0.78,
                    reasons: ['Synthetic preload edge case in helper script'],
                  },
                },
              },
            },
            packets: {
              'M01-T01': { id: 'M01-T01', goal: 'Done unit', status: 'completed', milestone: 'M-01' },
              'M01-T02': { id: 'M01-T02', goal: 'Reviewing unit', status: 'l1-passed', milestone: 'M-01' },
            },
            inbox: [
              { at: '2026-11-27T01:00:00Z', milestone: 'M-01', reason: 'milestone M-01 judge verdict: return — Synthetic preload edge case' },
            ],
          },
        });
      }
      if (input.action === 'traces') {
        return envelope({
          protocol: 1,
          ok: true,
          taskDir,
          traces: [
            {
              id: 'call-plan-rev-1',
              key: 'plan/planning:rev-1',
              role: 'plan',
              scope: 'planning:rev-1',
              harness: 'antigravity',
              model: 'gemini-4-neon',
              status: 'completed',
              running: false,
              startedAt: '2026-11-27T00:05:00Z',
            },
            {
              id: 'call-rev-running',
              key: 'review/M01-T02',
              role: 'review',
              scope: 'M01-T02',
              harness: 'codex-pro',
              model: 'gpt-6.2-astra',
              status: 'running',
              running: true,
              startedAt: '2026-11-27T00:01:00Z',
            },
          ],
        });
      }
      if (input.action === 'trace-detail') {
        return envelope({
          protocol: 1,
          ok: true,
          taskDir,
          trace: {
            id: 'call-rev-running',
            key: 'review/M01-T02',
            role: 'review',
            scope: 'M01-T02',
            harness: 'codex-pro',
            model: 'gpt-6.2-astra',
            status: 'running',
            running: true,
            blocks: [{ kind: 'thinking', text: 'Inspecting diff' }],
          },
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir });
    },
    act: async input => {
      actCalls.push(input);
      if (input.action === 'milestone') {
        return envelope({
          protocol: 1,
          ok: true,
          taskDir,
          state: { slug: 'sample-app', status: 'completed', revision: 89, milestones: { 'M-01': { status: 'closed' } }, packets: {} },
          'milestone-control': { 'milestone-id': 'M-01', action: input.milestone.action, applied: true, revision: 89, status: 'closed' },
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir });
    },
  });

  // SPEC-10: review/M01-T02 blocked session must NOT appear inside Stage 1 inline red banner
  assert.equal(ui.container.querySelector('[data-testid="main-blocked-sessions"]'), null);

  // SPEC-11 / OBS-58: review/M01-T02 blocked session is co-located directly inside packet-wrapper-M01-T02
  // (NOT dumped at the bottom of the page), while Milestone triage card stays co-located inside milestone-block-M-01
  assert.equal(ui.container.querySelector('[data-testid="bottom-blocked-sessions"]'), null);
  const pktWrapperM01T02 = ui.container.querySelector('[data-testid="packet-wrapper-M01-T02"]');
  const pktBlocked = ui.container.querySelector('[data-testid="packet-blocked-slot-M01-T02"]');
  assert.ok(pktWrapperM01T02 && pktBlocked, 'expected review/M01-T02 blocked session co-located under packet M01-T02');
  assert.ok(pktWrapperM01T02.contains(pktBlocked), 'packet-blocked-slot-M01-T02 must be inside packet-wrapper-M01-T02');
  assert.match(pktBlocked.textContent, /output-limit truncated/);
  assert.ok(pktBlocked.querySelector('[data-testid="blocked-details-call-blocked-rev"]'));
  assert.ok(pktBlocked.querySelector('[data-testid="abandon-reason-call-blocked-rev"]'));
  assert.ok(pktBlocked.querySelector('[data-testid="abandon-submit-call-blocked-rev"]'));

  const msBlock = ui.container.querySelector('[data-testid="milestone-block-M-01"]');
  const msCard = ui.container.querySelector('[data-testid="milestone-triage-card-M-01"]');
  assert.ok(msBlock && msCard, 'expected co-located milestone triage card inside milestone block M-01');
  assert.ok(msBlock.contains(msCard), 'expected milestone triage card co-located inside milestone-block-M-01');
  assert.match(msCard.textContent, /0\.78/);
  assert.ok(ui.container.querySelector('[data-testid="milestone-triage-retry-M-01"]'));
  const acceptBtn = ui.container.querySelector('[data-testid="milestone-triage-accept-M-01"]');
  assert.ok(acceptBtn, 'expected conditional Accept Milestone button when gate.pass === true');

  // SPEC-12: Completed mid-execution plan revision is collapsed by default
  const revCard = ui.container.querySelector('[data-testid="plan-revision-card-rev-1"]');
  assert.ok(revCard, 'expected completed plan revision card');
  assert.equal(revCard.hasAttribute('open'), false, 'completed plan revision must default to collapsed');

  // SPEC-13: l1-passed packet with running review trace wraps BOTH header and timeline inside unified runningFlowCard shell
  const pktShell = ui.container.querySelector('[data-testid="packet-shell-M01-T02"]');
  const pktCard = ui.container.querySelector('[data-testid="packet-card-M01-T02"]');
  const pktTimeline = ui.container.querySelector('[data-testid="packet-timeline-M01-T02"]');
  assert.ok(pktShell, 'expected unified packet shell M01-T02');
  assert.ok(pktCard, 'expected packet card M01-T02');
  assert.ok(pktTimeline, 'expected packet timeline M01-T02');
  assert.ok(pktShell.contains(pktCard) && pktShell.contains(pktTimeline), 'packet shell must wrap both header button and timeline strip');
  assert.match(pktShell.className, /runningFlowCard/);

  // Click Accept Milestone and verify milestone act payload
  await act(async () => {
    acceptBtn.click();
  });
  const msCall = actCalls.find(c => c.action === 'milestone');
  assert.ok(msCall, 'expected milestone act call');
  assert.equal(msCall.milestone.action, 'accept');
  assert.equal(msCall.milestone['milestone-id'], 'M-01');
  assert.equal(msCall.milestone.revision, 88);

  // SPEC-14: Drill into running sub-session with confirmed-turns = 0 -> must show Turn 1 / 第 1 轮, NEVER 0 轮
  await act(async () => {
    pktCard.click();
  });
  const dockText = ui.container.textContent;
  assert.doesNotMatch(dockText, /\b0\s*轮|\b0t\b/);
  assert.match(dockText, /第 1 轮|Turn 1/);
});

test('SPEC-14: running sub-session without confirmed-turns record shows Turn 1 (never Turn 2 or 0 轮)', async t => {
  const taskDir = '/repo/docs/first-turn';
  const ui = await mountWorkbench(t, {
    query: async input => {
      if (input.action === 'runs') {
        return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [{ taskDir, cwd: '/repo', slug: 'first-turn', status: 'running', running: true }] });
      }
      if (input.action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: true,
          state: {
            slug: 'first-turn',
            status: 'running',
            revision: 3,
            packets: { 'M01-T01': { id: 'M01-T01', goal: 'Init', status: 'executing', milestone: 'M-01' } },
          },
        });
      }
      if (input.action === 'traces') {
        return envelope({
          protocol: 1,
          ok: true,
          taskDir,
          traces: [
            {
              id: 'call-exec-1',
              key: 'execute/M01-T01',
              role: 'execute',
              scope: 'M01-T01',
              harness: 'antigravity',
              model: 'gemini-4-neon',
              status: 'running',
              running: true,
              startedAt: '2026-11-27T01:00:00Z',
            },
          ],
        });
      }
      if (input.action === 'trace-detail') {
        return envelope({
          protocol: 1,
          ok: true,
          taskDir,
          trace: {
            id: 'call-exec-1',
            key: 'execute/M01-T01',
            role: 'execute',
            scope: 'M01-T01',
            harness: 'antigravity',
            model: 'gemini-4-neon',
            status: 'running',
            running: true,
            blocks: [{ kind: 'thinking', text: 'Working' }],
          },
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir });
    },
    act: async () => envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir }),
  });

  const pktShell = ui.container.querySelector('[data-testid="packet-shell-M01-T01"]');
  const pktCard = ui.container.querySelector('[data-testid="packet-card-M01-T01"]');
  assert.ok(pktShell);
  assert.ok(pktCard);
  assert.match(pktShell.className, /runningFlowCard/);
  await act(async () => {
    pktCard.click();
  });
  const dockText = ui.container.textContent;
  assert.doesNotMatch(dockText, /\b0\s*轮|\b0t\b|第 2 轮|Turn 2/);
  assert.match(dockText, /第 1 轮|Turn 1/);
});

test('OBS-31: milestone triage card separates actionable defects from verification-gaps and dispatches remediate action', async t => {
  const taskDir = '/repo/docs/obs31-remediate';
  const actCalls = [];
  const ui = await mountWorkbench(t, {
    query: async input => {
      if (input.action === 'runs') {
        return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [{ taskDir, cwd: '/repo', slug: 'obs31-remediate', status: 'escalated', running: false }] });
      }
      if (input.action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: false,
          state: {
            slug: 'obs31-remediate',
            status: 'escalated',
            revision: 614,
            'current-milestone': 'M-01',
            packets: { 'M01-T01': { id: 'M01-T01', goal: 'Audio', status: 'completed', milestone: 'M-01' } },
            milestones: {
              'M-01': {
                status: 'in-progress',
                gate: {
                  pass: true,
                  judge: {
                    verdict: 'return',
                    score: 0.84,
                    reasons: ['F-02 still open'],
                    findings: [
                      { id: 'F-01', severity: 'major', category: 'verification-gap', status: 'resolved' },
                      { id: 'M-01-L4J-01', severity: 'blocker', category: 'verification-gap', target: 'L4', evidence: 'AudioContext unavailable in sandbox', status: 'open' },
                      { id: 'F-02', severity: 'major', category: 'behavior-mismatch', target: 'src/app/bootstrap.ts:772', evidence: 'mute click skips unlock', fix: 'call unlockAudioWithSync', status: 'open' },
                    ],
                  },
                },
                remediation: {
                  status: 'escalated',
                  rounds: 2,
                  'open-findings': [
                    { id: 'F-01', severity: 'major', category: 'behavior-mismatch', status: 'open' },
                    { id: 'F-02', severity: 'major', category: 'behavior-mismatch', target: 'src/app/bootstrap.ts:772', evidence: 'mute click skips unlock', fix: 'call unlockAudioWithSync', status: 'open' },
                  ],
                },
              },
            },
          },
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir, traces: [] });
    },
    act: async input => {
      actCalls.push(input);
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir, 'milestone-control': { applied: true } });
    },
  });

  const findingsEl = ui.container.querySelector('[data-testid="milestone-actionable-findings-M-01"]');
  assert.ok(findingsEl, 'expected structured actionable code defects list');
  assert.match(findingsEl.textContent, /F-02/);
  assert.doesNotMatch(findingsEl.textContent, /F-01/, 'Judge-resolved finding F-01 must not appear as open code defect');
  assert.doesNotMatch(findingsEl.textContent, /M-01-L4J-01/, 'verification-gap must be separated from code defects');

  const gapsEl = ui.container.querySelector('[data-testid="milestone-verification-gaps-M-01"]');
  assert.ok(gapsEl, 'expected separate verification-gap disclosure');
  assert.match(gapsEl.textContent, /M-01-L4J-01/);

  const remediateBtn = ui.container.querySelector('[data-testid="milestone-triage-remediate-M-01"]');
  const retryBtn = ui.container.querySelector('[data-testid="milestone-triage-retry-M-01"]');
  const acceptBtn = ui.container.querySelector('[data-testid="milestone-triage-accept-M-01"]');
  assert.ok(remediateBtn && retryBtn && acceptBtn, 'expected orthogonal remediate / retry / accept actions');

  await act(async () => {
    remediateBtn.click();
  });
  const remCall = actCalls.find(c => c.action === 'milestone');
  assert.ok(remCall, 'expected milestone act call');
  assert.equal(remCall.milestone.action, 'remediate');
  assert.equal(remCall.milestone['milestone-id'], 'M-01');
  assert.equal(remCall.milestone.revision, 614);
});

test('OBS-35..OBS-39: unified status badges, live frontier ordering, TopBar remediation labeling, fresh packet review hints, and startup routing badge', async t => {
  const taskDir = '/repo/docs/obs35-39-unified';
  const ui = await mountWorkbench(t, {
    query: async input => {
      if (input.action === 'runs') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          runs: [{ taskDir, cwd: '/repo', slug: 'obs35-39-unified', status: 'running', running: true }],
        });
      }
      if (input.action === 'config') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          // Real `flywheel control config` wire shape uses `bindings[]` with `.channel`
          configuration: {
            bindings: [
              { role: 'design-plan', channel: 'google-subscription', harness: 'antigravity' },
              { role: 'execute', channel: 'claude-native', harness: 'claude-code-pro' },
              { role: 'design-review', channel: 'chatgpt-subscription', harness: 'codex-pro' },
            ],
          },
        });
      }
      if (input.action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: true,
          state: {
            slug: 'obs35-39-unified',
            status: 'running',
            revision: 651,
            'current-milestone': 'M-01',
            packets: {
              'M01-T01': { id: 'M01-T01', title: 'Themes', status: 'completed', milestone: 'M-01' },
              'M01-FIX-01': { id: 'M01-FIX-01', title: 'Audio Fix', status: 'executing', milestone: 'M-01' },
            },
            milestones: {
              'M-01': { status: 'in-progress', remediation: { status: 'remediating', 'last-packet-id': 'M01-FIX-01' } },
              'M-02': { status: 'pending' },
            },
          },
        });
      }
      if (input.action === 'traces') {
        return envelope({
          protocol: 1,
          ok: true,
          taskDir,
          traces: [
            {
              id: 'tr-fix-exec-2',
              key: 'execute/M01-FIX-01',
              role: 'execute',
              scope: 'M01-FIX-01',
              status: 'running',
              running: true,
              startedAt: '2026-11-29T02:30:00Z',
              preview: '[antigravity] 正在修复 F-02',
            },
            {
              id: 'tr-judge-r2',
              key: 'judge/M-01',
              role: 'judge',
              scope: 'M-01',
              status: 'completed',
              running: false,
              startedAt: '2026-11-29T02:22:41Z',
              preview: '审查结论: verification-gap · 评分: 0.8',
            },
            {
              id: 'tr-l4-r2',
              key: 'live-verify/M-01',
              role: 'live-verify',
              scope: 'M-01',
              status: 'completed',
              running: false,
              startedAt: '2026-11-29T02:19:28Z',
              preview: '实测结论: fail · 截图 1 张 · GUI resource has unconfirmed cleanup',
            },
            {
              id: 'tr-fix-rev-1',
              key: 'review/M01-FIX-01',
              role: 'review',
              scope: 'M01-FIX-01',
              status: 'completed',
              running: false,
              startedAt: '2026-11-29T02:15:00Z',
              preview: '审查结论: pass · 评分: 0.95 审查意见 (5 项) - 本轮按空的变更清单评审',
            },
            {
              id: 'tr-fix-exec-1',
              key: 'execute/M01-FIX-01',
              role: 'execute',
              scope: 'M01-FIX-01',
              status: 'completed',
              running: false,
              startedAt: '2026-11-29T02:12:00Z',
              preview: 'Round 1 exec complete',
            },
            {
              id: 'tr-design-rev-1',
              key: 'design-review/planning:design',
              role: 'design-review',
              scope: 'planning:design',
              status: 'completed',
              running: false,
              startedAt: '2026-11-28T21:31:00Z',
              preview: '审查结论: revise · 范围判定: within-envelope',
            },
          ],
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir });
    },
    act: async () => envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir }),
  });

  // OBS-36: Startup config preload immediately shows accurate 3-subscription label (not fallback "多订阅路由")
  assert.match(ui.container.textContent, /三订阅路由/, 'expected preloaded 3-subscription routing label on startup');

  // OBS-35 + OBS-51: Verification cards show past-tense factual labels ("未通过" / "验证缺口") rather than green "已完成"
  const l4Card = ui.container.querySelector('[data-testid="agent-card-tr-l4-r2"]');
  const judgeCard = ui.container.querySelector('[data-testid="agent-card-tr-judge-r2"]');
  assert.ok(l4Card && judgeCard);
  assert.equal(l4Card.getAttribute('data-verification-tone'), 'warn');
  assert.equal(judgeCard.getAttribute('data-verification-tone'), 'warn');
  assert.match(l4Card.textContent, /未通过/);
  assert.match(judgeCard.textContent, /验证缺口/);

  // OBS-37: Running M01-FIX-01 Execution #2 must NOT show stale Round 1 "审查结论: pass" hint
  assert.equal(
    ui.container.querySelector('[data-testid="packet-review-hint-M01-FIX-01"]'),
    null,
    'stale Round 1 review hint must be hidden while Execution #2 is running',
  );

  // OBS-38: Inside milestone verification section, running M01-FIX-01 must come AFTER historical L4 and Judge
  const verifySection = ui.container.querySelector('[data-testid="milestone-verification-M-01"]');
  assert.ok(verifySection);
  const orderedIds = [...verifySection.querySelectorAll('[data-testid^="agent-card-"], [data-testid^="packet-wrapper-"]')].map(el =>
    el.getAttribute('data-testid'),
  );
  assert.deepEqual(orderedIds, ['agent-card-tr-l4-r2', 'agent-card-tr-judge-r2', 'packet-wrapper-M01-FIX-01']);

  // OBS-39 + OBS-38 + OBS-35 in TopBar node switcher dropdown
  await act(async () => {
    ui.container.querySelector('[data-testid="flywheel-agent-switcher"]').click();
  });
  const pop = ui.container.querySelector('[data-testid="flywheel-agent-popover"]');
  assert.ok(pop);
  const popText = pop.textContent || '';
  assert.doesNotMatch(popText, /Wave 1 · M01-FIX-01/, 'M01-FIX-01 must NEVER be labeled Wave 1 in TopBar dropdown');
  assert.match(popText, /验收补漏 · M01-FIX-01/, 'M01-FIX-01 must be labeled 验收补漏 in TopBar dropdown');
  const popButtons = [...pop.querySelectorAll('button')].map(b => b.textContent || '');
  // Button 0 is main flow; button 1 is pinned running shortcut (must ALSO say 验收补漏, never Wave 1);
  // buttons 2..end are the chronological milestone group items.
  assert.match(popButtons[1], /验收补漏 · M01-FIX-01/, 'pinned running shortcut must label remediation packet as 验收补漏');
  const milestoneButtons = popButtons.slice(2);
  const idxT01 = milestoneButtons.findIndex(t => t.includes('Wave 1 · M01-T01'));
  const idxL4 = milestoneButtons.findIndex(t => t.includes('L4 实机验收'));
  const idxJudge = milestoneButtons.findIndex(t => t.includes('里程碑裁决'));
  const idxFix = milestoneButtons.findIndex(t => t.includes('验收补漏 · M01-FIX-01'));
  assert.ok(
    idxT01 >= 0 && idxL4 > idxT01 && idxJudge > idxL4 && idxFix > idxJudge,
    `expected T01 < L4 < Judge < running M01-FIX-01, got ${JSON.stringify({ idxT01, idxL4, idxJudge, idxFix, milestoneButtons })}`,
  );
  assert.match(milestoneButtons[idxJudge], /验证缺口/, 'TopBar Judge row must share factual 验证缺口 verdict badge');
  assert.match(milestoneButtons[idxL4], /未通过/, 'TopBar L4 row must share factual 未通过 verdict badge');
  const designRevBtn = popButtons.find(t => t.includes('设计架构审查'));
  assert.ok(designRevBtn, 'expected design-review item in TopBar dropdown');
  assert.match(designRevBtn, /退回修订/, 'TopBar design-review revise round must show past-tense 退回修订, not green 已完成');
});

test('OBS-49..OBS-51: multi-round verification auto-collapses superseded history with neutral tone, numbers L4/Judge rounds, and shows live deterministic gate row', async t => {
  const taskDir = '/repo/docs/obs49-51-rounds';
  const ui = await mountWorkbench(t, {
    query: async input => {
      if (input.action === 'runs') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          runs: [{ taskDir, cwd: '/repo', slug: 'obs49-51-rounds', status: 'running', running: true }],
        });
      }
      if (input.action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: true,
          state: {
            slug: 'obs49-51-rounds',
            status: 'running',
            revision: 710,
            'current-milestone': 'M-01',
            packets: {
              'M01-T01': { id: 'M01-T01', title: 'Themes', status: 'completed', milestone: 'M-01' },
            },
            milestones: {
              'M-01': { status: 'in-progress' },
            },
          },
        });
      }
      if (input.action === 'traces') {
        return envelope({
          protocol: 1,
          ok: true,
          taskDir,
          traces: [
            { id: 'judge-2', key: 'judge/M-01', role: 'judge', scope: 'M-01', status: 'completed', running: false, startedAt: '2026-11-29T02:22:00Z', preview: '审查结论: verification-gap' },
            { id: 'l4-2', key: 'live-verify/M-01', role: 'live-verify', scope: 'M-01', status: 'completed', running: false, startedAt: '2026-11-29T02:19:00Z', preview: '实测结论: fail' },
            { id: 'judge-1', key: 'judge/M-01', role: 'judge', scope: 'M-01', status: 'completed', running: false, startedAt: '2026-11-29T02:11:00Z', preview: '审查结论: verification-gap' },
            { id: 'l4-1', key: 'live-verify/M-01', role: 'live-verify', scope: 'M-01', status: 'completed', running: false, startedAt: '2026-11-29T02:10:00Z', preview: '实测结论: fail' },
          ],
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir });
    },
    act: async () => envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir }),
  });

  // OBS-51: Round 1 is superseded -> collapsed + neutral gray; Round 2 is latest -> expanded + warn
  const r1 = ui.container.querySelector('[data-testid="verify-round-M-01-1"]');
  const r2 = ui.container.querySelector('[data-testid="verify-round-M-01-2"]');
  assert.ok(r1 && r2, 'expected multi-round verification <details> cards');
  assert.equal(r1.hasAttribute('open'), false, 'superseded Round 1 must default collapsed');
  assert.equal(r1.getAttribute('data-round-superseded'), 'true');
  assert.equal(r1.getAttribute('data-round-tone'), 'neutral');
  assert.match(r1.querySelector('summary').textContent, /第 1 轮 · 里程碑终验/);
  assert.match(r1.querySelector('summary').textContent, /已接续 · 验证缺口/);
  assert.equal(r2.hasAttribute('open'), true, 'latest Round 2 must default expanded');
  assert.equal(r2.getAttribute('data-round-superseded'), 'false');

  // OBS-50: Inner trace cards carry explicit round numbers
  assert.match(ui.container.querySelector('[data-testid="agent-card-l4-1"]').textContent, /第 1 轮 · L4 实机验收/);
  assert.match(ui.container.querySelector('[data-testid="agent-card-judge-2"]').textContent, /第 2 轮 · 里程碑裁决/);

  // OBS-49: Outer M-01 is running with all packets completed and no active LLM trace -> shows live deterministic gate row!
  const gateRow = ui.container.querySelector('[data-testid="milestone-gate-running-M-01"]');
  assert.ok(gateRow, 'expected live deterministic L2/L3 gate row while outer milestone spins without an active LLM trace');
  assert.match(gateRow.textContent, /确定性门禁验证/);
});

test('OBS-41: Milestone Triage classifies LCU verifier runtime-error into verification-gaps and hides misleading code-fix button', async t => {
  const taskDir = '/repo/docs/obs41-lcu-gap';
  const ui = await mountWorkbench(t, {
    query: async input => {
      if (input.action === 'runs') {
        return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [{ taskDir, cwd: '/repo', slug: 'obs41-lcu-gap', status: 'escalated', running: false }] });
      }
      if (input.action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: false,
          state: {
            slug: 'obs41-lcu-gap',
            status: 'escalated',
            revision: 680,
            'current-milestone': 'M-01',
            packets: { 'M01-T01': { id: 'M01-T01', status: 'completed', milestone: 'M-01' } },
            milestones: {
              'M-01': {
                status: 'in-progress',
                gate: {
                  pass: true,
                  judge: {
                    verdict: 'verification-gap',
                    score: 0.85,
                    reasons: ['F-02 resolved; L4 GUI cleanup blocked'],
                    findings: [
                      { id: 'F-02', severity: 'major', category: 'behavior-mismatch', status: 'resolved' },
                      {
                        id: 'L4-01',
                        severity: 'blocker',
                        category: 'runtime-error',
                        target: 'L4 验证器 / Chrome GUI 会话',
                        evidence: '随后访问标签页和重置会话均返回 GUI resource has unconfirmed cleanup。故障发生在游戏收到点击之前。',
                        status: 'open',
                      },
                    ],
                  },
                },
                remediation: {
                  status: 'escalated',
                  rounds: 2,
                  'open-findings': [
                    {
                      id: 'L4-01',
                      severity: 'blocker',
                      category: 'runtime-error',
                      target: 'L4 验证器 / Chrome GUI 会话',
                      evidence: 'GUI resource has unconfirmed cleanup',
                      status: 'open',
                    },
                  ],
                },
              },
            },
          },
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir, traces: [] });
    },
    act: async () => envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir }),
  });

  assert.equal(
    ui.container.querySelector('[data-testid="milestone-actionable-findings-M-01"]'),
    null,
    'LCU verifier fault must NEVER appear under actionable code defects',
  );
  assert.equal(
    ui.container.querySelector('[data-testid="milestone-triage-remediate-M-01"]'),
    null,
    'remediate code-fix button must be hidden when only LCU verification gaps remain',
  );
  const gapsEl = ui.container.querySelector('[data-testid="milestone-verification-gaps-M-01"]');
  assert.ok(gapsEl, 'L4-01 must be placed in verification-gaps disclosure');
  assert.match(gapsEl.textContent, /L4-01/);
  assert.ok(ui.container.querySelector('[data-testid="milestone-triage-retry-M-01"]'));
  assert.ok(ui.container.querySelector('[data-testid="milestone-triage-accept-M-01"]'));
});

test('OBS-54: milestone-scoped blocked planning session renders ONE unified card inside milestone section and suppresses duplicate Stage 1 main-blocked-sessions', async t => {
  const taskDir = '/repo/docs/obs54-dedupe';
  const actions = [];
  const ui = await mountWorkbench(t, {
    query: async ({ action }) => {
      if (action === 'runs') {
        return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [{ slug: 'obs54-dedupe', taskDir, cwd: '/repo', status: 'escalated', running: false }] });
      }
      if (action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: false,
          state: {
            slug: 'obs54-dedupe',
            status: 'escalated',
            'current-milestone': 'M-02',
            planning: {
              phase: 'ready',
              'start-authorized': true,
              design: {
                revision: 1,
                status: 'approved',
                milestones: [{ id: 'M-02', title: 'Core Engine' }],
              },
              requests: [
                { id: 'engine-1-6', scope: 'milestone', 'scope-id': 'M-02', status: 'completed', stage: 'finished' },
                { id: 'engine-1-7', scope: 'milestone', 'scope-id': 'M-02', status: 'running', stage: 'planner', feedback: 'Returned packet M02-T01: TRANSPORT' },
              ],
            },
            milestones: {
              'M-02': { status: 'in-progress', plan: { status: 'passed' } },
            },
            packets: {
              'M02-T01': { milestone: 'M-02', status: 'executing', route: 'complex', attempts: 3 },
            },
            sessions: {
              records: {
                'plan/planning:milestone/M-02': {
                  reason: 'session plan/planning:milestone/M-02 requires reconciliation',
                  last: { id: 'call-obs54-blocked', status: 'blocked' },
                },
              },
            },
          },
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir, traces: [] });
    },
    act: async ({ action, args }) => {
      actions.push({ action, args });
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir, 'session-control': { applied: true } });
    },
  });

  assert.equal(
    ui.container.querySelector('[data-testid="main-blocked-sessions"]'),
    null,
    'Stage 1 main-blocked-sessions must NOT duplicate milestone-scoped plan/planning:milestone/M-02',
  );
  const msCard = ui.container.querySelector('[data-testid="milestone-plan-triage-M-02"]');
  assert.ok(msCard, 'expected single unified triage card inside M-02 planning section');
  const cancelAndRunBtn = ui.container.querySelector('[data-testid="milestone-plan-cancel-and-run-M-02"]');
  assert.ok(cancelAndRunBtn, 'expected one-click cancel-interrupted-revision-and-resume-packets button');

  await act(async () => {
    cancelAndRunBtn.click();
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
  });
  assert.deepEqual(
    actions.map(a => a.action),
    ['session', 'planning', 'start'],
    'unified recovery button must atomically abandon blocked session, cancel interrupted replan request, and start execution',
  );
});

test('OBS-56: packet-owned local revisions render inline inside packet shell (no indented outer card), show plan+review counts, and mute cancelled revisions across Main Stream and TopBar', async t => {
  const taskDir = '/repo/docs/obs56-inline-revisions';
  const ui = await mountWorkbench(t, {
    query: async ({ action }) => {
      if (action === 'runs') {
        return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [{ slug: 'obs56-inline-revisions', taskDir, cwd: '/repo', status: 'running', running: false }] });
      }
      if (action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: false,
          state: {
            slug: 'obs56-inline-revisions',
            status: 'running',
            'current-milestone': 'M-02',
            planning: {
              phase: 'ready',
              brief: { constraints: ['Tier 3 live-acceptance'] },
              design: {
                revision: 1,
                status: 'approved',
                milestones: [{ id: 'M-02', title: 'Core Engine' }],
              },
              requests: [
                { id: 'engine-1-6', scope: 'milestone', 'scope-id': 'M-02', status: 'completed', stage: 'finished' },
                { id: 'engine-1-7', scope: 'milestone', 'scope-id': 'M-02', status: 'cancelled', stage: 'planner', feedback: 'Returned packet M02-T01: TRANSPORT' },
              ],
            },
            milestones: {
              'M-02': { status: 'in-progress', plan: { status: 'passed' } },
            },
            packets: {
              'M02-T01': { milestone: 'M-02', status: 'completed', route: 'complex', attempts: 4, model: 'claude-fable-5-2' },
            },
          },
        });
      }
      if (action === 'traces') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          traces: [
            { id: 'call-plan-init', role: 'plan', scope: 'planning:milestone/M-02', key: 'plan/planning:milestone/M-02', status: 'completed', exitCode: 0, startedAt: '2026-11-30T05:31:00Z', updatedAt: '2026-11-30T05:35:00Z' },
            { id: 'call-plan-rev-init', role: 'plan-review', scope: 'planning:milestone/M-02', key: 'plan-review/planning:milestone/M-02', status: 'completed', exitCode: 0, startedAt: '2026-11-30T05:36:00Z', updatedAt: '2026-11-30T05:37:00Z', preview: '{"verdict":"pass"}' },
            { id: 'call-exec-1', role: 'execute', scope: 'M02-T01', key: 'execute/M02-T01', status: 'failed', exitCode: 1, startedAt: '2026-11-30T06:08:00Z', updatedAt: '2026-11-30T06:09:00Z' },
            { id: 'call-plan-cancel', role: 'plan', scope: 'planning:milestone/M-02', key: 'plan/planning:milestone/M-02', status: 'failed', exitCode: 1, startedAt: '2026-11-30T06:10:00Z', updatedAt: '2026-11-30T06:10:02Z', errorSummary: 'MODEL_PLACEHOLDER_M532' },
            { id: 'call-exec-2', role: 'execute', scope: 'M02-T01', key: 'execute/M02-T01', status: 'completed', exitCode: 0, startedAt: '2026-11-30T08:42:00Z', updatedAt: '2026-11-30T09:15:00Z', model: 'claude-fable-5-2' },
          ],
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir, traces: [] });
    },
    act: async () => envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir }),
  });

  const shell = ui.container.querySelector('[data-testid="packet-shell-M02-T01"]');
  const revSlot = ui.container.querySelector('[data-testid="packet-revisions-M02-T01"]');
  assert.ok(shell && revSlot, 'expected packet shell and inline packet revisions');
  assert.ok(shell.contains(revSlot), 'packet-owned local revisions must render INSIDE packet-shell rather than as an indented sibling outside');
  const revCard = revSlot.querySelector('[data-testid="plan-revision-card-engine-1-7"]');
  assert.ok(revCard, 'expected cancelled revision card inside packet shell');
  assert.equal(revCard.getAttribute('data-inline-in-packet'), 'true');
  assert.equal(revCard.getAttribute('data-revision-tone'), 'neutral', 'cancelled revision must use calm neutral gray tone, not amber warn or red danger');
  assert.match(revCard.textContent, /1 规划 · 未审查/);
  assert.match(revCard.textContent, /已取消/);

  const initPlanCard = ui.container.querySelector('[data-testid="plan-revision-card-engine-1-6"]');
  assert.ok(initPlanCard);
  assert.match(initPlanCard.textContent, /1 规划 \+ 1 审查/, 'completed planning card must clearly show plan + review loop counts');
});

test('OBS-58: packet, milestone-verify, Tier-3 and orphan blocked sessions co-locate directly under their owning nodes', async t => {
  const taskDir = '/repo/docs/obs58-colocated-blocked';
  const actCalls = [];
  const ui = await mountWorkbench(t, {
    query: async ({ action }) => {
      if (action === 'runs') {
        return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [{ slug: 'obs58-colocated-blocked', taskDir, cwd: '/repo', status: 'escalated', running: false }] });
      }
      if (action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: false,
          state: {
            slug: 'obs58-colocated-blocked',
            status: 'escalated',
            revision: 1123,
            'current-milestone': 'M-02',
            planning: {
              phase: 'ready',
              brief: { constraints: ['Tier 3 live-acceptance'] },
              design: {
                revision: 1,
                status: 'approved',
                milestones: [
                  { id: 'M-02', title: 'Core Engine & Audio' },
                  { id: 'M-03', title: 'Modes & Persistence' },
                ],
              },
              requests: [
                { id: 'engine-1-6', scope: 'milestone', 'scope-id': 'M-02', status: 'completed', stage: 'finished' },
              ],
            },
            milestones: {
              'M-02': { status: 'in-progress', plan: { status: 'passed' } },
              'M-03': { status: 'pending' },
            },
            packets: {
              'M02-T01': { milestone: 'M-02', status: 'completed', route: 'complex', model: 'claude-fable-5-2' },
              'M02-FIX-01': { milestone: 'M-02', status: 'blocked', route: 'default', model: 'gemini-4-neon-high', 'remediation-of': 'M-02' },
            },
            sessions: {
              records: {
                'execute/M02-FIX-01': {
                  reason: 'execute/M02-FIX-01 invocation call-HFJHWUPK requires reconciliation before retry',
                  last: { id: 'call-HFJHWUPK', status: 'blocked' },
                },
                'live-verify/M-02': {
                  reason: 'live-verify/M-02 interrupted before terminal receipt',
                  last: { id: 'call-LV-M02', status: 'blocked' },
                },
                'live-verify/FINAL': {
                  reason: 'live-verify/FINAL interrupted before terminal receipt',
                  last: { id: 'call-LV-FINAL', status: 'blocked' },
                },
              },
            },
          },
        });
      }
      if (action === 'traces') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          traces: [
            { id: 'call-HFJHWUPK', role: 'execute', scope: 'M02-FIX-01', key: 'execute/M02-FIX-01', status: 'failed', exitCode: 1, model: 'gemini-4-neon-high' },
            { id: 'call-LV-FINAL', role: 'live-verify', scope: 'FINAL', key: 'live-verify/FINAL', status: 'failed', exitCode: 1, model: 'gpt-6.2-astra' },
          ],
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir, traces: [] });
    },
    act: async input => {
      actCalls.push(input);
      if (input.action === 'session') {
        return envelope({
          protocol: 1,
          ok: true,
          taskDir,
          'session-control': { applied: true, action: input.session?.action },
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir });
    },
  });

  // 1. Packet remediation blocked session renders INSIDE packet-wrapper-M02-FIX-01 (under M-02), NOT at page bottom
  const ms02Block = ui.container.querySelector('[data-testid="milestone-block-M-02"]');
  const fixWrapper = ui.container.querySelector('[data-testid="packet-wrapper-M02-FIX-01"]');
  const fixBlocked = ui.container.querySelector('[data-testid="packet-blocked-slot-M02-FIX-01"]');
  assert.ok(ms02Block && fixWrapper && fixBlocked, 'expected M02-FIX-01 blocked card inside M-02');
  assert.ok(ms02Block.contains(fixBlocked), 'M02-FIX-01 blocked card must sit inside milestone-block-M-02');
  assert.ok(fixWrapper.contains(fixBlocked), 'M02-FIX-01 blocked card must sit inside packet-wrapper-M02-FIX-01');
  assert.ok(fixBlocked.querySelector('[data-testid="abandon-reason-call-HFJHWUPK"]'), 'co-located blocked card must include note input');
  assert.ok(fixBlocked.querySelector('[data-testid="abandon-submit-call-HFJHWUPK"]'), 'co-located blocked card must include confirm & retry button');

  // 2. Milestone verification blocked session renders INSIDE milestone-verification-M-02
  const ms02Verify = ui.container.querySelector('[data-testid="milestone-verification-M-02"]');
  const ms02VerifyBlocked = ui.container.querySelector('[data-testid="milestone-blocked-slot-M-02"]');
  assert.ok(ms02Verify && ms02VerifyBlocked, 'expected live-verify/M-02 blocked card inside milestone-verification-M-02');
  assert.ok(ms02Verify.contains(ms02VerifyBlocked));

  // 3. Stage 3 Tier 3 blocked session renders INSIDE flywheel-stage-tier3
  const tier3Block = ui.container.querySelector('[data-testid="flywheel-stage-tier3"]');
  const tier3Blocked = ui.container.querySelector('[data-testid="tier3-blocked-slot"]');
  assert.ok(tier3Block && tier3Blocked, 'expected live-verify/FINAL blocked card inside flywheel-stage-tier3');
  assert.ok(tier3Block.contains(tier3Blocked));

  // 4. Bottom fallback MUST NOT render when all blocked sessions are co-located under their owning nodes
  assert.equal(ui.container.querySelector('[data-testid="bottom-blocked-sessions"]'), null, 'bottom-blocked-sessions must be absent when all blocked sessions are co-located');
  assert.equal(ui.container.querySelector('[data-testid="main-escalation-summary"]'), null, 'main-escalation-summary must be absent when all blocked sessions are co-located');

  // 5. Clicking co-located confirm & retry invokes session abandon + start
  const submitBtn = fixBlocked.querySelector('[data-testid="abandon-submit-call-HFJHWUPK"]');
  await act(async () => {
    submitBtn.click();
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
  });
  assert.ok(
    actCalls.some(c => c.action === 'session' && c.session?.key === 'execute/M02-FIX-01' && c.session?.invocation === 'call-HFJHWUPK'),
    'expected co-located Confirm Safe & Retry to call session abandon for execute/M02-FIX-01',
  );
  assert.ok(
    actCalls.some(c => c.action === 'start'),
    'expected co-located Confirm Safe & Retry to restart the task after clearing blocked session',
  );
});

test('OBS-58 fallback: genuinely orphaned blocked session still renders in bottom-blocked-sessions', async t => {
  const taskDir = '/repo/docs/obs58-orphan-blocked';
  const ui = await mountWorkbench(t, {
    query: async ({ action }) => {
      if (action === 'runs') {
        return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [{ slug: 'obs58-orphan-blocked', taskDir, cwd: '/repo', status: 'escalated', running: false }] });
      }
      if (action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: false,
          state: {
            slug: 'obs58-orphan-blocked',
            status: 'escalated',
            revision: 12,
            packets: {},
            sessions: {
              records: {
                'execute/ORPHAN-99': {
                  reason: 'orphan session with no rendered packet card',
                  last: { id: 'call-orphan-99', status: 'blocked' },
                },
              },
            },
          },
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir, traces: [] });
    },
    act: async () => envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir }),
  });

  const bottomBlocked = ui.container.querySelector('[data-testid="bottom-blocked-sessions"]');
  assert.ok(bottomBlocked, 'genuinely orphaned blocked session must fall back to bottom-blocked-sessions');
  assert.match(bottomBlocked.textContent, /orphan session with no rendered packet card/);
  assert.ok(bottomBlocked.querySelector('[data-testid="bottom-abandon-reason-call-orphan-99"]'));
  assert.ok(bottomBlocked.querySelector('[data-testid="bottom-abandon-submit-call-orphan-99"]'));
});

test('OBS-61b & Stage 3 FINAL triage: awaiting-reverify after merged fix packet prioritizes Re-verify Only and FINAL triage co-locates in Stage 3', async t => {
  const taskDir = '/repo/docs/obs61-final-triage';
  const actCalls = [];
  const ui = await mountWorkbench(t, {
    query: async ({ action }) => {
      if (action === 'runs') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          runs: [{ slug: 'obs61-final-triage', taskDir, cwd: '/repo', status: 'escalated', running: false }],
        });
      }
      if (action === 'status') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: '/repo',
          taskDir,
          running: false,
          state: {
            slug: 'obs61-final-triage',
            status: 'escalated',
            revision: 42,
            'current-milestone': 'M-02',
            planning: {
              phase: 'ready',
              brief: { goal: 'Verify OBS-61b and Stage 3 FINAL triage', constraints: ['Tier 3 live-acceptance'] },
            },
            packets: {
              'M02-T01': { id: 'M02-T01', title: 'Core', status: 'completed', milestone: 'M-02' },
              'M02-FIX-02': { id: 'M02-FIX-02', title: 'Fix clipping', status: 'completed', milestone: 'M-02' },
            },
            milestones: {
              'M-02': {
                status: 'in-progress',
                gate: {
                  pass: true,
                  identity: 'cand-new',
                  'live-acceptance': {
                    pass: false,
                    'error-code': 'SERVER',
                    error: 'The ChatGPT user is temporarily unavailable',
                  },
                },
                remediation: {
                  rounds: 1,
                  status: 'pending-reverify',
                  'last-packet-id': 'M02-FIX-02',
                  'open-findings': [
                    { id: 'M-02-L4J-01', severity: 'major', category: 'visual-clipping', evidence: 'badge clipped in 375x667' },
                  ],
                },
              },
            },
            'final-acceptance': {
              tier: 'tier-system-final',
              status: 'escalated',
              gate: { pass: true, identity: 'cand-new' },
              judge: { verdict: 'verification-gap', score: 0.9, reasons: ['SJ-01 environment hiccup'] },
            },
            inbox: [
              { at: '2026-11-30T18:00:00Z', milestone: 'M-02', reason: 'milestone M-02 L4 live acceptance error (SERVER): The ChatGPT user is temporarily unavailable' },
              { at: '2026-11-30T18:10:00Z', reason: 'system final acceptance judge verdict: verification-gap' },
            ],
          },
        });
      }
      return envelope({ protocol: 1, ok: true, cwd: '/repo', taskDir, traces: [] });
    },
    act: async input => {
      actCalls.push(input);
      return envelope({
        protocol: 1,
        ok: true,
        cwd: '/repo',
        taskDir,
        state: { status: 'completed', revision: 43 },
        'milestone-control': { applied: true, milestoneId: input.milestone?.milestoneId, action: input.milestone?.action },
      });
    },
  });

  // 1. OBS-61b: M-02 shows real SERVER error and awaiting-reverify group (NOT active code defect), with Re-verify Only as primary CTA
  const m2Card = ui.container.querySelector('[data-testid="milestone-triage-card-M-02"]');
  assert.ok(m2Card, 'expected M-02 triage card');
  const l4Err = m2Card.querySelector('[data-testid="milestone-live-verify-error-M-02"]');
  assert.ok(l4Err);
  assert.match(l4Err.textContent, /SERVER: The ChatGPT user is temporarily unavailable/);
  const reverifyBlock = m2Card.querySelector('[data-testid="milestone-awaiting-reverify-M-02"]');
  assert.ok(reverifyBlock, 'expected merged Round-1 findings in awaiting-reverify section');
  assert.match(reverifyBlock.textContent, /M02-FIX-02/);
  assert.equal(m2Card.querySelector('[data-testid="milestone-actionable-findings-M-02"]'), null);
  assert.equal(m2Card.querySelector('[data-testid="milestone-triage-remediate-M-02"]'), null, 'must not show Fix Defects primary button when M02-FIX-02 already merged');
  assert.ok(m2Card.querySelector('[data-testid="milestone-triage-retry-M-02"]'), 'expected Re-verify Only primary CTA');

  // 2. Stage 3 FINAL symmetric triage card renders INSIDE flywheel-stage-tier3 (not duplicated at bottom)
  const tier3Block = ui.container.querySelector('[data-testid="flywheel-stage-tier3"]');
  const finalCard = ui.container.querySelector('[data-testid="milestone-triage-card-FINAL"]');
  assert.ok(tier3Block && finalCard, 'expected FINAL triage card inside Stage 3');
  assert.ok(tier3Block.contains(finalCard));
  assert.equal(ui.container.querySelector('[data-testid="main-escalation-summary"]'), null, 'FINAL triage must not duplicate into bottom fallback');

  const finalAcceptBtn = finalCard.querySelector('[data-testid="milestone-triage-accept-FINAL"]');
  assert.ok(finalAcceptBtn);
  assert.match(finalAcceptBtn.textContent, /直接通过系统终验/);
  await act(async () => {
    finalAcceptBtn.click();
    await Promise.resolve();
    await Promise.resolve();
  });
  assert.ok(
    actCalls.some(c => c.action === 'milestone' && c.milestone?.['milestone-id'] === 'FINAL' && c.milestone?.action === 'accept'),
    'expected Stage 3 Accept button to dispatch milestone-accept for FINAL',
  );
});
