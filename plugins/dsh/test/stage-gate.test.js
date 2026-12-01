import assert from 'node:assert/strict';
import test from 'node:test';
import { resolvePlanningView } from '../src/client/planning.ts';
import { resolvePipelineRoadmap, resolveStageGate } from '../src/client/stageGate.ts';
import { normalizeRuns, resolveAuthoritativeTaskCwd } from '../src/client/store.ts';
import { resolveRetryPlanningTarget } from '../src/client/workflowTimeline.ts';

const EMPTY_RETRY = {
  scope: 'design',
  scopeId: '',
  continueExecution: false,
  failedRequestId: '',
  cancellableRequestId: '',
};

test('resolvePipelineRoadmap surfaces Stage 1.5 UI Prototype and Tier 3 upfront before they start', () => {
  const planning = {
    phase: 'approved',
    brief: {
      goal: 'Upgrade Pixel Tetris',
      'ui-prototype-mode': 'auto',
      constraints: ['Must pass Tier 3 system-journeys and L4 live-acceptance'],
    },
    clarification: {
      status: 'confirmed',
      'is-frontend-ui': true,
      'ui-prototype-mode': 'auto',
    },
    'current-design': { revision: 3, digest: 'abc123' },
    designs: [
      {
        ref: { revision: 3, digest: 'abc123' },
        document: '# Design Rev 3 with live-acceptance and system-journeys',
        requirements: [{ id: 'R-01' }, { id: 'R-02' }],
        milestones: [
          { id: 'M-01', title: 'Themes & Audio' },
          { id: 'M-02', title: 'Modes & Save' },
        ],
      },
    ],
    reviews: [
      {
        id: 'rev-3',
        kind: 'design',
        target: { revision: 3, digest: 'abc123' },
        verdict: 'pass',
        summary: 'Design Rev 3 passed all checks.',
      },
    ],
  };

  const resolvedPlanning = resolvePlanningView(planning);
  const roadmap = resolvePipelineRoadmap({
    state: { status: 'paused', planning },
    planning,
    resolvedPlanning,
    running: false,
    isZh: true,
  });

  assert.equal(roadmap.willRunUIPrototype, true);
  assert.equal(roadmap.uiPrototypeStatus, 'pending');
  assert.equal(roadmap.willRunTier3, true);
  assert.equal(roadmap.tier3Status, 'pending');
  assert.equal(roadmap.nextStageAfterDesign.id, 'ui-prototype');
  assert.match(roadmap.nextStageAfterDesign.ctaLabel, /阶段 1\.5/);
  assert.equal(roadmap.requirementCount, 2);
  assert.equal(roadmap.milestoneCount, 2);

  // G4: Design Approved & Paused Before Next Stage (OBS-14)
  const gate = resolveStageGate({
    state: { status: 'paused', planning },
    planning,
    resolvedPlanning,
    latestCandidate: null,
    running: false,
    packets: [],
    retryTarget: EMPTY_RETRY,
    isZh: true,
  });

  assert.ok(gate);
  assert.equal(gate.kind, 'design-approved-ready');
  assert.equal(gate.tone, 'ok');
  assert.equal(gate.designRevision, 3);
  assert.equal(gate.supportsInlineFeedback, true);
  assert.match(gate.primaryCtaLabel, /阶段 1\.5/);
  assert.match(gate.secondaryCtaLabel ?? '', /跳过 UI 原型/);
  assert.match(gate.attentionText ?? '', /Rev #3/);
});

test('resolveStageGate uses state.planning["partial-draft"] without requiring designCandidates RPC (OBS-13)', () => {
  const planning = {
    phase: 'awaiting-input',
    reason: 'dual-draft partial completion requires user decision',
    'partial-draft': {
      revision: 1,
      'input-revision': 1,
      'completed-side': 'primary',
      'failed-side': 'secondary',
      'primary-model': 'gemini-4-carbon-high',
      'secondary-model': 'claude-opus-5-5',
      'failure-code': 'QUOTA',
      'failure-error': "QUOTA: You've hit your 5-hour limit · resets 12:10am",
    },
  };
  const resolvedPlanning = resolvePlanningView(planning);
  const gate = resolveStageGate({
    state: { status: 'paused', planning },
    planning,
    resolvedPlanning,
    latestCandidate: null, // No async design-candidates RPC result yet!
    running: false,
    packets: [],
    retryTarget: EMPTY_RETRY,
    isZh: true,
  });

  assert.ok(gate);
  assert.equal(gate.kind, 'partial-draft');
  assert.equal(gate.isQuotaError, true);
  assert.equal(gate.partialMeta?.completedSide, 'primary');
  assert.equal(gate.partialMeta?.primaryModel, 'gemini-4-carbon-high');
  assert.match(gate.badge, /配额限额/);
});

test('resolveStageGate covers G3 design-approval, G5 prototype-approval, G6 blocked, G7 execution-paused, G9 completed', () => {
  // G3: awaiting-design-approval (non-frontend -> next is M-01)
  const pG3 = {
    phase: 'awaiting-design-approval',
    brief: { goal: 'CLI tool', 'ui-prototype-mode': 'off' },
    'current-design': { revision: 1, digest: 'd1' },
    designs: [{ ref: { revision: 1, digest: 'd1' }, milestones: [{ id: 'M-01', title: 'Core CLI' }] }],
    reviews: [{ id: 'r1', kind: 'design', target: { revision: 1, digest: 'd1' }, verdict: 'pass', summary: 'Looks solid' }],
  };
  const g3 = resolveStageGate({
    state: { status: 'paused', planning: pG3 },
    planning: pG3,
    resolvedPlanning: resolvePlanningView(pG3),
    latestCandidate: null,
    running: false,
    packets: [],
    retryTarget: EMPTY_RETRY,
    isZh: true,
  });
  assert.equal(g3?.kind, 'design-approval');
  assert.equal(g3?.supportsInlineFeedback, true);
  assert.match(g3?.primaryCtaLabel ?? '', /M-01/);

  // G5: awaiting-prototype-approval
  const pG5 = {
    phase: 'awaiting-prototype-approval',
    'ui-prototype': { revision: 1, status: 'awaiting-approval', summary: 'Warm arcade layout' },
  };
  const g5 = resolveStageGate({
    state: { status: 'paused', planning: pG5 },
    planning: pG5,
    resolvedPlanning: resolvePlanningView(pG5),
    latestCandidate: null,
    running: false,
    packets: [],
    retryTarget: EMPTY_RETRY,
    isZh: true,
  });
  assert.equal(g5?.kind, 'prototype-approval');
  assert.match(g5?.attentionText ?? '', /阶段 1\.5/);

  // G6: planning-blocked with quota error
  const pG6 = { phase: 'blocked', reason: "QUOTA: You've hit your 5-hour limit" };
  const g6 = resolveStageGate({
    state: { status: 'paused', planning: pG6 },
    planning: pG6,
    resolvedPlanning: resolvePlanningView(pG6),
    latestCandidate: null,
    running: false,
    packets: [],
    retryTarget: resolveRetryPlanningTarget(pG6, null),
    isZh: true,
  });
  assert.equal(g6?.kind, 'planning-blocked');
  assert.equal(g6?.isQuotaError, true);
  assert.equal(g6?.supportsInlineFeedback, true);

  // G7: execution-paused
  const g7 = resolveStageGate({
    state: { status: 'paused', 'current-milestone': 'M-02' },
    planning: { phase: 'ready', active: { design: { revision: 1, digest: 'd1' } } },
    resolvedPlanning: resolvePlanningView({ phase: 'ready' }),
    latestCandidate: null,
    running: false,
    packets: [{ id: 'M01-T01', status: 'completed' }, { id: 'M02-T01', status: 'pending' }],
    retryTarget: EMPTY_RETRY,
    isZh: true,
  });
  assert.equal(g7?.kind, 'execution-paused');
  assert.match(g7?.title ?? '', /M-02/);

  // G9: completed
  const g9 = resolveStageGate({
    state: { status: 'completed' },
    planning: { phase: 'ready' },
    resolvedPlanning: resolvePlanningView({ phase: 'ready' }),
    latestCandidate: null,
    running: false,
    packets: [{ id: 'M01-T01', status: 'completed' }],
    retryTarget: EMPTY_RETRY,
    isZh: true,
  });
  assert.equal(g9?.kind, 'completed');
  assert.equal(g9?.tone, 'ok');
});

test('OBS-15: normalizeRuns and resolveAuthoritativeTaskCwd preserve worktree cwd over parent workspaceCwd and host defaultCwd', () => {
  const runs = normalizeRuns([
    {
      taskDir: '/Users/dev/tetris-v2-upgrade/docs/pixel-tetris-v2-upgrade',
      cwd: '/Users/dev/tetris-v2-upgrade',
      workspaceCwd: '/Users/dev/tetris',
      slug: 'pixel-tetris-v2-upgrade',
      status: 'paused',
    },
  ]);
  assert.equal(runs.length, 1);
  assert.equal(runs[0].cwd, '/Users/dev/tetris-v2-upgrade');

  // Recorded state.project.cwd always wins over host defaultCwd or stale fallbackCwd.
  assert.equal(
    resolveAuthoritativeTaskCwd(
      { project: { cwd: '/Users/dev/tetris-v2-upgrade', 'workspace-cwd': '/Users/dev/tetris' } },
      runs[0],
      '/Users/dev/tetris',
    ),
    '/Users/dev/tetris-v2-upgrade',
  );
  // Before state loads, run.cwd wins over host defaultCwd.
  assert.equal(
    resolveAuthoritativeTaskCwd(null, runs[0], '/Users/dev/tetris'),
    '/Users/dev/tetris-v2-upgrade',
  );
});

test('OBS-63 UI truthfulness: completed task without final-acceptance reports tier3Status=skipped (never fabricated passed)', () => {
  const planning = {
    phase: 'ready',
    brief: { goal: 'Upgrade', constraints: ['Tier 3 live-acceptance'] },
  };
  const skipped = resolvePipelineRoadmap({
    state: { status: 'completed', planning },
    planning,
    resolvedPlanning: resolvePlanningView(planning),
    running: false,
    isZh: true,
  });
  assert.equal(skipped.willRunTier3, true);
  assert.equal(skipped.tier3Status, 'skipped');

  const passed = resolvePipelineRoadmap({
    state: { status: 'completed', 'final-acceptance': { tier: 'tier-system-final', status: 'passed' }, planning },
    planning,
    resolvedPlanning: resolvePlanningView(planning),
    running: false,
    isZh: true,
  });
  assert.equal(passed.tier3Status, 'passed');

  const failed = resolvePipelineRoadmap({
    state: { status: 'escalated', 'final-acceptance': { tier: 'tier-system-final', status: 'escalated' }, planning },
    planning,
    resolvedPlanning: resolvePlanningView(planning),
    running: false,
    isZh: true,
  });
  assert.equal(failed.tier3Status, 'failed');
});
