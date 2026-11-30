import test from 'node:test';
import assert from 'node:assert/strict';
import { FlywheelRemoteClient, remoteContribution } from '../src/client/remote.ts';
import { validPlanningCommand } from '../src/planning-control.js';
import {
  annotatePlanSteps,
  buildChronologicalVerificationItems,
  buildMilestoneTimeline,
  buildPlanningScopeGroups,
  buildVerificationRounds,
  computeMilestoneStartTimestamps,
  computeSupersededTraceIds,
  extractMilestoneIdFromScope,
  formatLocalizedStepStatus,
  formatRetryPlanningLabel,
  groupPacketsIntoWaveLanes,
  inferMilestoneByTimestamp,
  isPacketEffectivelyRunning,
  isRemediationPacketId,
  resolvePlanGroupTone,
  resolveRetryPlanningTarget,
  resolveVerificationTraceStatus,
} from '../src/client/workflowTimeline.ts';
import { buildTraceRoundLabels } from '../src/client/planning.ts';

function makeTrace(overrides = {}) {
  return {
    id: overrides.id ?? 't-1',
    key: overrides.key ?? 'plan/planning:milestone/M-02',
    role: overrides.role ?? 'plan',
    scope: overrides.scope ?? 'planning:milestone/M-02',
    status: overrides.status ?? 'completed',
    running: overrides.running ?? false,
    startedAt: overrides.startedAt ?? '2026-11-27T11:03:50.000Z',
    updatedAt: overrides.updatedAt ?? '2026-11-27T11:12:34.000Z',
    durationMs: overrides.durationMs ?? 60000,
    preview: overrides.preview ?? '',
    ...overrides,
  };
}

test('PILLAR-1: resolveRetryPlanningTarget prefers engine projection and never hardcodes design for milestone M-02', () => {
  const projected = resolveRetryPlanningTarget({
    phase: 'budget-stopped',
    'start-authorized': true,
    projection: {
      kind: 'console-excerpt',
      'retry-target': {
        scope: 'milestone',
        'scope-id': 'M-02',
        'continue-execution': true,
        'failed-request-id': 'engine-1-14',
        'cancellable-request-id': 'plan-retry-mistake',
      },
    },
    requests: [{ id: 'plan-retry-mistake', scope: 'design', status: 'running' }],
  });
  assert.deepEqual(projected, {
    scope: 'milestone',
    scopeId: 'M-02',
    continueExecution: true,
    failedRequestId: 'engine-1-14',
    cancellableRequestId: 'plan-retry-mistake',
  });
  assert.equal(formatRetryPlanningLabel(projected, true), '重试 M-02 拆包规划');
  assert.equal(formatRetryPlanningLabel(projected, false), 'Retry M-02 Plan');

  // Legacy fallback without projection still derives milestone M-02 accurately
  const fallback = resolveRetryPlanningTarget({
    phase: 'budget-stopped',
    'start-authorized': true,
    requests: [
      { id: 'engine-1-14', scope: 'milestone', 'scope-id': 'M-02', status: 'budget-stopped' },
    ],
  });
  assert.equal(fallback.scope, 'milestone');
  assert.equal(fallback.scopeId, 'M-02');
  assert.equal(fallback.continueExecution, true);

  // Design failure before execution authorization targets design without continue-execution
  const designTarget = resolveRetryPlanningTarget({
    phase: 'blocked',
    'start-authorized': false,
    requests: [{ id: 'engine-1-1', scope: 'design', status: 'blocked' }],
  });
  assert.equal(designTarget.scope, 'design');
  assert.equal(designTarget.continueExecution, false);
  assert.equal(formatRetryPlanningLabel(designTarget, true), '重新尝试架构设计');
});

test('PILLAR-5: annotatePlanSteps distinguishes rounds, schema retries, and localized verdicts', () => {
  const steps = annotatePlanSteps(
    [
      makeTrace({ id: 'r1-p', role: 'plan', startedAt: '2026-11-27T11:03:50Z' }),
      makeTrace({ id: 'r1-r', role: 'plan-review', startedAt: '2026-11-27T11:12:34Z', preview: '审查结论：revise · 5 项缺陷' }),
      makeTrace({ id: 'r2-p1', role: 'plan', startedAt: '2026-11-27T11:15:18Z' }),
      makeTrace({ id: 'r2-p2', role: 'plan', startedAt: '2026-11-27T11:22:29Z' }),
      makeTrace({ id: 'r2-r', role: 'plan-review', startedAt: '2026-11-27T11:23:48Z', preview: '{"verdict":"pass"}' }),
    ],
    true,
  );
  assert.deepEqual(
    steps.map(s => [s.title, s.statusLabel, s.tone]),
    [
      ['第 1 轮 · 实施计划拆解', '已完成', 'ok'],
      ['第 1 轮 · 实施计划审查', '退回修订', 'neutral'],
      ['第 2 轮 · 实施计划拆解', '校验重试', 'warn'],
      ['第 2 轮 · 实施计划拆解（校验重试 #1）', '已完成', 'ok'],
      ['第 2 轮 · 实施计划审查', '审查通过', 'ok'],
    ],
  );

  assert.deepEqual(resolvePlanGroupTone(steps, 'completed', false, true), { tone: 'ok', statusLabel: '已完成' });
  assert.deepEqual(resolvePlanGroupTone(steps, 'budget-stopped', false, true), { tone: 'danger', statusLabel: '已达轮次上限' });
  assert.deepEqual(resolvePlanGroupTone(steps, 'running', true, true), { tone: 'running', statusLabel: '进行中' });
});

test('PILLAR-5: buildMilestoneTimeline orders M-01 closed -> M-02 active -> M-03 pending chronologically', () => {
  const m02PlanTrace = makeTrace({ id: 'm02-live', role: 'plan', scope: 'planning:milestone/M-02', running: true });
  const m01JudgeTrace = makeTrace({ id: 'm01-judge', role: 'judge', scope: 'M-01', running: false });
  const res = buildMilestoneTimeline({
    milestonesMap: {
      'M-01': { status: 'closed' },
      'M-02': { status: 'in-progress' },
      'M-03': { status: 'pending' },
    },
    designMilestones: [
      { id: 'M-01', title: 'Scaffold' },
      { id: 'M-02', title: 'Core Engine' },
      { id: 'M-03', title: 'Canvas Renderer' },
    ],
    currentMilestone: 'M-02',
    packets: [
      { id: 'M01-T01', status: 'completed' },
      { id: 'M01-T02', status: 'completed' },
    ],
    planGroups: [
      {
        scope: 'planning:milestone/M-02',
        requestId: 'milestone/M-02',
        milestoneId: 'M-02',
        isMilestonePlan: true,
        label: '里程碑拆包规划 · M-02',
        triggerPacketId: null,
        triggerSummary: null,
        items: [m02PlanTrace],
        steps: annotatePlanSteps([m02PlanTrace], true),
        running: true,
        tone: 'running',
        statusLabel: '进行中',
        totalDurationMs: 60000,
      },
    ],
    traces: [m01JudgeTrace, m02PlanTrace],
    taskStatus: 'running',
    planningPhase: 'drafting',
  });

  assert.deepEqual(res.milestones.map(m => m.id), ['M-01', 'M-02', 'M-03']);
  assert.equal(res.milestones[0].isClosed, true);
  assert.equal(res.milestones[0].completedPackets, 2);
  assert.equal(res.milestones[0].verificationTraces.length, 1);
  assert.equal(res.milestones[1].isRunning, true);
  assert.equal(res.milestones[1].planningGroups.length, 1);
  assert.equal(res.milestones[2].isPending, true);
});

test('PILLAR-5: remoteContribution accepts milestone action and translates HTTP 404 to installation.json guidance', async () => {
  const contribution = remoteContribution();
  const actDesc = contribution.descriptors.find(d => d.method === 'act');
  const codec = actDesc.parameters[0].codec.create();
  assert.doesNotThrow(() => codec.parse({ action: 'milestone' }));

  const ctx = {
    get: () => ({
      query: async () => {
        throw new Error('transport failure for /api/flywheelConsole/query: HTTP 404');
      },
      act: async () => ({}),
      listRepoImages: async () => ({}),
    }),
  };
  const client = new FlywheelRemoteClient(ctx, Promise.resolve(undefined));
  await assert.rejects(() => client.query({ action: 'runs' }), /installation\.json/);
});

test('PILLAR-1: host planning-control validates cancel-plan and plan continue-execution boundaries', () => {
  assert.equal(validPlanningCommand({
    action: 'cancel-plan',
    revision: 12,
    'request-id': 'cancel-1',
    'target-request-id': 'plan-retry-123',
    start: false,
  }), true);
  assert.equal(validPlanningCommand({
    action: 'cancel-plan',
    revision: 12,
    'request-id': 'cancel-2',
    'target-request-id': 'bad id!',
  }), false);
  assert.equal(validPlanningCommand({
    action: 'plan',
    revision: 12,
    'request-id': 'retry-m02',
    scope: 'milestone',
    'scope-id': 'M-02',
    'continue-execution': true,
    start: true,
  }), true);
  assert.equal(validPlanningCommand({
    action: 'plan',
    revision: 12,
    'request-id': 'retry-design-bad',
    scope: 'design',
    'continue-execution': true,
  }), false);
});

test('v0.43.1 invariants: compact milestone IDs, chronological attribution, supersession retry target, and effective packet liveness', () => {
  assert.equal(extractMilestoneIdFromScope('planning:strengthen-m01t01-l1'), 'M-01');
  assert.equal(extractMilestoneIdFromScope('planning:resume-m01-after-budget-300'), 'M-01');

  const starts = computeMilestoneStartTimestamps(
    ['M-01', 'M-02'],
    [
      makeTrace({ id: 'm1', role: 'execute', scope: 'M01-T01', startedAt: '2026-11-25T12:00:00Z' }),
      makeTrace({ id: 'm2', role: 'plan', scope: 'planning:milestone/M-02', startedAt: '2026-11-27T06:00:00Z' }),
    ],
  );
  assert.equal(inferMilestoneByTimestamp(Date.parse('2026-11-25T10:00:00Z'), ['M-01', 'M-02'], starts), 'M-01');
  assert.equal(inferMilestoneByTimestamp(Date.parse('2026-11-25T14:00:00Z'), ['M-01', 'M-02'], starts), 'M-01');
  assert.equal(inferMilestoneByTimestamp(Date.parse('2026-11-27T07:00:00Z'), ['M-01', 'M-02'], starts), 'M-02');

  // Cancelled design request + newer completed M-02 request must resolve to M-02, never cancelled design.
  const superseded = resolveRetryPlanningTarget(
    {
      phase: 'ready',
      'start-authorized': true,
      requests: [
        { id: 'engine-1-14', scope: 'milestone', 'scope-id': 'M-02', status: 'budget-stopped' },
        { id: 'plan-retry-mistake', scope: 'design', status: 'cancelled' },
        { id: 'retry-m02', scope: 'milestone', 'scope-id': 'M-02', status: 'completed' },
      ],
    },
    { 'current-milestone': 'M-02' },
  );
  assert.equal(superseded.scope, 'milestone');
  assert.equal(superseded.scopeId, 'M-02');
  assert.equal(superseded.continueExecution, true);
  assert.equal(superseded.failedRequestId, '');

  // Packet in executing state during L1 check (no active model trace) still reports running when taskRunning=true.
  assert.equal(isPacketEffectivelyRunning({ id: 'M02-T01', status: 'executing' }, [], true), true);
  assert.equal(isPacketEffectivelyRunning({ id: 'M02-T01', status: 'executing' }, [], false), false);
});

test('v0.43.3 invariants: chronological episode segmentation for shared planning:milestone/M-02 scope', () => {
  const traces = [
    makeTrace({ id: 'p0', role: 'plan', scope: 'planning:milestone/M-02', startedAt: '2026-11-27T11:00:00Z' }),
    makeTrace({ id: 'r0', role: 'plan-review', scope: 'planning:milestone/M-02', startedAt: '2026-11-27T11:05:00Z', preview: '{"verdict":"pass"}' }),
    makeTrace({ id: 'e1', role: 'execute', scope: 'M02-T01', startedAt: '2026-11-27T11:10:00Z' }),
    makeTrace({ id: 'p1', role: 'plan', scope: 'planning:milestone/M-02', startedAt: '2026-11-27T11:20:00Z' }),
    makeTrace({ id: 'r1', role: 'plan-review', scope: 'planning:milestone/M-02', startedAt: '2026-11-27T11:25:00Z', preview: '{"verdict":"pass"}' }),
    makeTrace({ id: 'e2', role: 'execute', scope: 'M02-T02', startedAt: '2026-11-27T11:30:00Z' }),
    makeTrace({ id: 'e3', role: 'execute', scope: 'M02-T03', startedAt: '2026-11-27T11:40:00Z' }),
    makeTrace({ id: 'p2', role: 'plan', scope: 'planning:milestone/M-02', startedAt: '2026-11-27T11:50:00Z', status: 'running', running: true }),
  ];
  const requests = [
    { id: 'retry-m02', scope: 'milestone', 'scope-id': 'M-02', status: 'completed', 'created-at': '2026-11-27T10:59:00Z' },
    { id: 'engine-1-17', scope: 'milestone', 'scope-id': 'M-02', status: 'completed', 'created-at': '2026-11-27T11:19:00Z', feedback: 'packet M02-T01 verification-gap' },
    { id: 'engine-1-19', scope: 'milestone', 'scope-id': 'M-02', status: 'running', 'created-at': '2026-11-27T11:49:00Z', feedback: 'packet M02-T03 failed L1' },
  ];
  const planTraces = traces.filter(t => t.role === 'plan' || t.role === 'plan-review');
  const groups = buildPlanningScopeGroups({ traces: planTraces, allTraces: traces, requests, isZh: true });

  assert.equal(groups.length, 3, 'shared planning:milestone/M-02 scope must segment into 3 chronological episodes');
  assert.equal(groups[0].isMilestonePlan, true);
  assert.equal(groups[0].triggerPacketId, null);
  assert.equal(groups[0].requestId, 'retry-m02');

  assert.equal(groups[1].isMilestonePlan, false);
  assert.equal(groups[1].triggerPacketId, 'M02-T01');
  assert.equal(groups[1].requestId, 'engine-1-17');

  assert.equal(groups[2].isMilestonePlan, false);
  assert.equal(groups[2].triggerPacketId, 'M02-T03');
  assert.equal(groups[2].requestId, 'engine-1-19');
  assert.equal(groups[2].running, true);
  assert.equal(groups[2].tone, 'running');
});

test('v0.43.3 invariants: blocked M-03 planning never renders gray 进行中 or green 已完成 (parent-child invariant)', () => {
  const m03Traces = [
    makeTrace({ id: 'm3-p1', role: 'plan', scope: 'planning:milestone/M-03', startedAt: '2026-11-27T19:00:00Z', status: 'completed', running: false }),
    makeTrace({ id: 'm3-r1', role: 'plan-review', scope: 'planning:milestone/M-03', startedAt: '2026-11-27T19:05:00Z', status: 'completed', running: false, preview: '{"verdict":"revise"}' }),
    makeTrace({ id: 'm3-p2', role: 'plan', scope: 'planning:milestone/M-03', startedAt: '2026-11-27T19:10:00Z', status: 'completed', running: false, preview: '⚠ failed to construct executor: unknown model key MODEL_PLACEHOLDER_M532' }),
  ];
  const requests = [
    { id: 'engine-1-20', scope: 'milestone', 'scope-id': 'M-03', status: 'blocked', 'created-at': '2026-11-27T18:59:00Z', feedback: 'failed to construct executor' },
  ];
  const groups = buildPlanningScopeGroups({ traces: m03Traces, allTraces: m03Traces, requests, isZh: true });
  assert.equal(groups.length, 1);
  assert.equal(groups[0].requestId, 'engine-1-20');
  assert.equal(groups[0].tone, 'danger', 'blocked milestone planning request must map to danger tone, never ok');
  assert.equal(groups[0].statusLabel, '规划阻塞');

  const timeline = buildMilestoneTimeline({
    milestonesMap: {
      'M-01': { status: 'closed' },
      'M-02': { status: 'closed' },
      'M-03': { status: 'in-progress' },
      'M-04': { status: 'pending' },
    },
    designMilestones: [
      { id: 'M-01', title: 'Scaffold' },
      { id: 'M-02', title: 'Core' },
      { id: 'M-03', title: 'Canvas' },
      { id: 'M-04', title: 'HUD' },
    ],
    currentMilestone: 'M-03',
    packets: [],
    planGroups: groups,
    traces: m03Traces,
    requests,
    taskStatus: 'paused',
    taskRunning: false,
    planningPhase: 'blocked',
    isZh: true,
  });

  const m03 = timeline.milestones.find(m => m.id === 'M-03');
  const m04 = timeline.milestones.find(m => m.id === 'M-04');
  assert.ok(m03 && m04);
  assert.equal(m03.status, 'blocked');
  assert.equal(m03.tone, 'danger', 'M-03 must render red danger, NEVER gray neutral');
  assert.equal(m03.statusLabel, '规划阻塞', 'M-03 must render 规划阻塞, NEVER 进行中');
  assert.equal(m03.isRunning, false);
  assert.equal(m03.hasBlockedPlanning, true);
  assert.equal(m04.status, 'pending');
  assert.equal(m04.statusLabel, '待开始');
  assert.equal(m04.totalDurationMs, 0);
});

test('v0.43.3 invariants: unified status vocabulary eliminates 待执行/实时流 and enforces paused executing truth', () => {
  assert.deepEqual(formatLocalizedStepStatus('l1-failed', false, true, false), { label: '测试未通过', tone: 'warn' });
  assert.deepEqual(formatLocalizedStepStatus('l1-failed', false, true, true), { label: '修订中', tone: 'running' });
  assert.deepEqual(formatLocalizedStepStatus('l1-passed', false, true, false), { label: '测试已通过', tone: 'ok' });
  assert.deepEqual(formatLocalizedStepStatus('review-failed', false, true, false), { label: '待返修', tone: 'warn' });
  assert.deepEqual(formatLocalizedStepStatus('executing', false, true, false), { label: '已暂停', tone: 'warn' });
  assert.deepEqual(formatLocalizedStepStatus('executing', true, true, false), { label: '进行中', tone: 'running' });
  assert.deepEqual(formatLocalizedStepStatus('pending', false, true, false), { label: '待开始', tone: 'neutral' });
  assert.deepEqual(formatLocalizedStepStatus('', false, true, false), { label: '待开始', tone: 'neutral' });
});

test('OBS-26 invariants: remediation packets separate from Wave 1 regularPackets and FINAL routes to Tier 3', () => {
  assert.equal(isRemediationPacketId('M01-FIX-01'), true);
  assert.equal(isRemediationPacketId('FINAL-FIX-02'), true);
  assert.equal(isRemediationPacketId('M01-T01'), false);

  const finalTrace = makeTrace({ id: 'final-l4', role: 'live-verify', scope: 'FINAL', startedAt: '2026-11-29T10:00:00Z' });
  const tl = buildMilestoneTimeline({
    milestonesMap: { 'M-01': { status: 'in-progress' }, 'M-02': { status: 'pending' } },
    designMilestones: [{ id: 'M-01', title: 'Theme & Audio' }, { id: 'M-02', title: 'Modes' }],
    currentMilestone: 'M-01',
    packets: [
      { id: 'M01-FIX-01', status: 'completed' },
      { id: 'M01-T01', status: 'completed' },
      { id: 'M01-T02', status: 'completed' },
      { id: 'FINAL-FIX-01', status: 'running' },
    ],
    planGroups: [],
    traces: [finalTrace],
    taskStatus: 'running',
    taskRunning: true,
    isZh: true,
  });

  assert.deepEqual(tl.milestones.map(m => m.id), ['M-01', 'M-02'], 'FINAL must never spawn a fake milestone card');
  assert.deepEqual(tl.milestones[0].regularPackets.map(p => p.id), ['M01-T01', 'M01-T02']);
  assert.deepEqual(tl.milestones[0].remediationPackets.map(p => p.id), ['M01-FIX-01']);
  assert.deepEqual(tl.finalRemediationPackets.map(p => p.id), ['FINAL-FIX-01']);
  assert.deepEqual(tl.finalVerificationTraces.map(t => t.id), ['final-l4']);
});

test('OBS-35: resolveVerificationTraceStatus differentiates pass, verification-gap, return, L4 fail, running, and error', () => {
  assert.equal(
    resolveVerificationTraceStatus(
      makeTrace({ role: 'judge', status: 'completed', preview: '审查结论: pass · 评分: 0.96' }),
      true,
    ).tone,
    'ok',
  );
  const gap = resolveVerificationTraceStatus(
    makeTrace({ role: 'judge', status: 'completed', preview: '审查结论: verification-gap · 评分: 0.8' }),
    true,
  );
  assert.equal(gap.tone, 'warn');
  assert.equal(gap.label, '验证缺口');

  const gapSuperseded = resolveVerificationTraceStatus(
    makeTrace({ role: 'judge', status: 'completed', preview: '审查结论: verification-gap · 评分: 0.8' }),
    true,
    { superseded: true },
  );
  assert.equal(gapSuperseded.tone, 'neutral');
  assert.equal(gapSuperseded.label, '验证缺口');

  const ret = resolveVerificationTraceStatus(
    makeTrace({ role: 'judge', status: 'completed', preview: '审查结论: return · 评分: 0.72' }),
    true,
  );
  assert.equal(ret.tone, 'warn');
  assert.equal(ret.label, '退回返修');

  const designRev = resolveVerificationTraceStatus(
    makeTrace({ role: 'design-review', status: 'completed', preview: '审查结论: revise' }),
    true,
  );
  assert.equal(designRev.tone, 'warn');
  assert.equal(designRev.label, '退回修订');

  const l4Pass = resolveVerificationTraceStatus(
    makeTrace({ role: 'live-verify', status: 'completed', preview: '实测结论: pass · 截图 3 张' }),
    true,
  );
  assert.equal(l4Pass.tone, 'ok');
  assert.equal(l4Pass.label, '实测通过');

  const l4Fail = resolveVerificationTraceStatus(
    makeTrace({ role: 'live-verify', status: 'completed', preview: '实测结论: fail · GUI resource has unconfirmed cleanup' }),
    true,
  );
  assert.equal(l4Fail.tone, 'warn');
  assert.equal(l4Fail.label, '未通过');

  const l4ProseBlocked = resolveVerificationTraceStatus(
    makeTrace({ role: 'live-verify', status: 'completed', preview: 'M-01 L4 acceptance: blocked. Missing audio observation.' }),
    true,
  );
  assert.equal(l4ProseBlocked.tone, 'warn');
  assert.equal(l4ProseBlocked.label, '未通过');

  const running = resolveVerificationTraceStatus(
    makeTrace({ role: 'live-verify', status: 'running', running: true }),
    true,
  );
  assert.equal(running.tone, 'running');

  const crashed = resolveVerificationTraceStatus(
    makeTrace({ role: 'judge', status: 'failed', running: false }),
    true,
  );
  assert.equal(crashed.tone, 'danger');
});

test('OBS-38 & OBS-39: chronological verification pins running reopened remediation to bottom frontier and Wave lanes isolate remediation', () => {
  const verifyTraces = [
    makeTrace({ id: 'l4-r1', role: 'live-verify', scope: 'M-01', startedAt: '2026-11-29T02:10:36Z' }),
    makeTrace({ id: 'judge-r1', role: 'judge', scope: 'M-01', startedAt: '2026-11-29T02:11:41Z' }),
    makeTrace({ id: 'l4-r2', role: 'live-verify', scope: 'M-01', startedAt: '2026-11-29T02:19:28Z' }),
    makeTrace({ id: 'judge-r2', role: 'judge', scope: 'M-01', startedAt: '2026-11-29T02:22:41Z' }),
  ];
  const fixPacket = { id: 'M01-FIX-01', status: 'executing' };
  const packetTracesMap = new Map([
    [
      'M01-FIX-01',
      [
        makeTrace({ id: 'fix-exec-1', role: 'execute', scope: 'M01-FIX-01', status: 'completed', startedAt: '2026-11-29T02:12:00Z' }),
        makeTrace({ id: 'fix-rev-1', role: 'review', scope: 'M01-FIX-01', status: 'completed', startedAt: '2026-11-29T02:15:30Z' }),
        makeTrace({ id: 'fix-exec-2', role: 'execute', scope: 'M01-FIX-01', status: 'running', running: true, startedAt: '2026-11-29T02:30:00Z' }),
      ],
    ],
  ]);

  const ordered = buildChronologicalVerificationItems(verifyTraces, [fixPacket], packetTracesMap, true);
  assert.deepEqual(
    ordered.map(item => (item.kind === 'trace' ? item.tr.id : item.pkt.id)),
    ['l4-r1', 'judge-r1', 'l4-r2', 'judge-r2', 'M01-FIX-01'],
    'running reopened M01-FIX-01 must appear at the live bottom frontier, never trapped between round 1 and round 2',
  );

  // Wave lane grouping must isolate remediation packets from Wave 1..N
  const lanes = groupPacketsIntoWaveLanes([
    { id: 'M01-FIX-01', status: 'executing' },
    { id: 'M01-T01', status: 'completed' },
    { id: 'M01-T02', status: 'completed' },
    { id: 'M01-T03', status: 'completed', dependsOn: ['M01-T01'] },
  ]);
  assert.deepEqual(
    lanes.map(l => ({ kind: l.kind, ids: l.items.map(p => p.id) })),
    [
      { kind: 'wave', ids: ['M01-T01', 'M01-T02'] },
      { kind: 'wave', ids: ['M01-T03'] },
      { kind: 'remediation', ids: ['M01-FIX-01'] },
    ],
  );
});

test('OBS-50 & OBS-51: buildVerificationRounds, buildTraceRoundLabels, and computeSupersededTraceIds number multi-round L4/Judge and mute historical rounds', () => {
  const traces = [
    makeTrace({ id: 'l4-1', role: 'live-verify', scope: 'M-01', startedAt: '2026-11-29T02:10:00Z', preview: '实测结论: fail' }),
    makeTrace({ id: 'judge-1', role: 'judge', scope: 'M-01', startedAt: '2026-11-29T02:11:00Z', preview: '审查结论: verification-gap' }),
    makeTrace({ id: 'l4-2a', role: 'live-verify', scope: 'M-01', startedAt: '2026-11-29T02:20:00Z', preview: '实测结论: fail' }),
    makeTrace({ id: 'l4-2b', role: 'live-verify', scope: 'M-01', startedAt: '2026-11-29T02:22:00Z', preview: '实测结论: pass' }),
    makeTrace({ id: 'judge-2', role: 'judge', scope: 'M-01', startedAt: '2026-11-29T02:25:00Z', preview: '审查结论: pass' }),
  ];

  const labels = buildTraceRoundLabels(traces, true);
  assert.equal(labels.get('l4-1'), '第 1 轮 · L4 实机验收 · M-01');
  assert.equal(labels.get('judge-1'), '第 1 轮 · 里程碑裁决 · M-01');
  assert.equal(labels.get('l4-2a'), '第 2 轮 · L4 实机验收 · M-01');
  assert.equal(labels.get('l4-2b'), '第 2 轮 · L4 实机验收（重试 #1） · M-01');
  assert.equal(labels.get('judge-2'), '第 2 轮 · 里程碑裁决 · M-01');

  const superseded = computeSupersededTraceIds(traces);
  assert.equal(superseded.has('l4-1'), true);
  assert.equal(superseded.has('judge-1'), true);
  assert.equal(superseded.has('l4-2a'), true, 'earlier L4 retry in same round is superseded by l4-2b');
  assert.equal(superseded.has('l4-2b'), false);
  assert.equal(superseded.has('judge-2'), false);

  const rounds = buildVerificationRounds(traces, [], new Map(), false, true);
  assert.equal(rounds.length, 2);
  assert.equal(rounds[0].round, 1);
  assert.equal(rounds[0].isSuperseded, true);
  assert.equal(rounds[0].tone, 'neutral');
  assert.equal(rounds[0].statusLabel, '已接续 · 验证缺口');
  assert.equal(rounds[1].round, 2);
  assert.equal(rounds[1].isSuperseded, false);
  assert.equal(rounds[1].tone, 'ok');
  assert.equal(rounds[1].statusLabel, '已通过');
});
