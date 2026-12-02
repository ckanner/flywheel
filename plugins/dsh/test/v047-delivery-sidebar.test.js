import test, { after } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Context } from '@deepseek-ai/cordis';
import { act, closeClientHarness, envelope, mountWorkbench } from './support/client-harness.js';
import { ConsoleReadService } from '../src/console-read.js';
import { runControl } from '../src/control.js';

after(closeClientHarness);

test('v0.47 Stage 1.5 visible feedback, unified 3-tab right sidebar, Stage 4 handoff card, and DSH Agent handoff', async t => {
  const openedSessions = [];
  const taskDir = '/repo-wt/docs/tetris-v2';
  const worktreeCwd = '/repo-wt';
  const mainCwd = '/repo';
  const stateObj = {
    slug: 'tetris-v2',
    title: 'Pixel Tetris V2',
    status: 'completed',
    revision: 42,
    project: { cwd: worktreeCwd, 'workspace-cwd': mainCwd },
    planning: {
      phase: 'active',
      'ui-prototype': {
        status: 'approved',
        revision: 2,
        'html-file': 'ui-prototypes/ui-prototype-000002.html',
        summary: 'Retro pixel art UI prototype v2',
        feedback: ['底部的那些内置的方块，也需要跟正常的方块一样，也要有颜色的形状的'],
      },
    },
    packets: {
      'M01-T01': { milestone: 'M-01', status: 'completed', attempts: 1, 'failed-attempts': 0 },
    },
    milestones: {
      'M-01': { status: 'completed' },
    },
    'final-acceptance': {
      status: 'completed',
      verdict: 'pass',
    },
    delivery: {
      endpoint: 'local',
      branch: 'feat/tetris-v2',
      base: 'main',
      'handoff-sessions': [
        {
          'session-id': 'ses-existing-1',
          intent: 'preview',
          title: 'Flywheel 交付 · tetris-v2 (启动本地试玩)',
          'agent-preset': 'heavy',
          provider: 'chatgpt',
          model: 'gpt-6.2-sol',
          'reasoning-effort': 'high',
          'permission-mode': 'default',
          'agent-team': false,
          'created-at': '2026-12-01T00:00:00.000Z',
        },
      ],
    },
  };

  const deliverySnap = {
    mode: 'local',
    remoteStatus: 'no-origin',
    endpoint: 'local',
    localBranch: 'feat/tetris-v2',
    branch: 'feat/tetris-v2',
    defaultBase: 'main',
    head: '5a7e887edc52',
    workingTreeClean: true,
    changedFiles: [],
    ledgerChangesCount: 2,
    recentCommits: [{ sha: '5a7e887e', subject: 'feat: pixel tetris complete', at: '2026-12-01T00:00:00Z' }],
    diffFiles: [{ path: 'src/game.ts', status: 'M', insertions: 120, deletions: 12 }],
    pulls: [],
    handoff: {
      cwd: worktreeCwd,
      workspaceCwd: mainCwd,
      isWorktree: true,
      baseBranch: 'main',
      localBranch: 'feat/tetris-v2',
      aheadCount: 4,
      filesChanged: 1,
      insertions: 120,
      deletions: 12,
      runbook: {
        source: 'package.json',
        previewUrl: 'http://localhost:5173',
        commands: [
          { kind: 'dev', label: '启动开发试玩', command: "cd '/repo-wt' && npm run dev", workdir: worktreeCwd },
          { kind: 'verify', label: '全量自动化验证', command: "cd '/repo-wt' && npm run verify", workdir: worktreeCwd },
        ],
      },
      verification: {
        requirementsTotal: 12,
        milestonesPassed: 1,
        milestonesTotal: 1,
        tier3Status: 'passed',
        screenshots: ['reports/l4/screen-1.png'],
      },
      localMerge: {
        eligible: true,
        alreadyMerged: false,
        targetBranchClean: true,
        targetCheckedOutBranch: 'main',
        conflictDetected: false,
      },
      worktreeCleanup: {
        eligible: false,
        willMigrateLedger: true,
        ledgerTargetDir: '/repo/docs/tetris-v2',
        blockedReason: '任务分支尚未合入目标分支',
      },
    },
  };

  const ui = await mountWorkbench(
    t,
    {
      query: async input => {
      if (input.action === 'runs') {
        return envelope({
          protocol: 1,
          ok: true,
          cwd: worktreeCwd,
          runs: [{ taskDir, cwd: worktreeCwd, slug: 'tetris-v2', title: 'Pixel Tetris V2', status: 'completed' }],
        });
      }
      if (input.action === 'status') {
        return envelope({ protocol: 1, ok: true, cwd: worktreeCwd, taskDir, running: false, state: stateObj });
      }
      if (input.action === 'ui-prototype') {
        const rev = input.htmlFile?.includes('000001') ? 1 : 2;
        return envelope({
          protocol: 1,
          ok: true,
          taskDir,
          html: `<html><body>Proto Rev ${rev}</body></html>`,
          htmlFile: `ui-prototypes/ui-prototype-00000${rev}.html`,
          availableRevisions: [
            { revision: 1, htmlFile: 'ui-prototypes/ui-prototype-000001.html' },
            { revision: 2, htmlFile: 'ui-prototypes/ui-prototype-000002.html' },
          ],
        });
      }
      if (input.action === 'delivery') {
        if (input.delivery?.action === 'file-diff') {
          return envelope({
            protocol: 1,
            ok: true,
            delivery: {
              fileDiff: {
                path: input.delivery.path,
                base: 'main',
                diff: '@@ -1,2 +1,3 @@\n export const a = 1;\n+export const b = 2;\n',
              },
            },
          });
        }
        if (input.delivery?.action === 'tree') {
          const entries =
            input.delivery.dir === 'src'
              ? [{ name: 'game.ts', path: 'src/game.ts', kind: 'file', size: 1200, status: 'M' }]
              : [
                  { name: 'src', path: 'src', kind: 'dir' },
                  { name: 'package.json', path: 'package.json', kind: 'file', size: 420 },
                ];
          return envelope({
            protocol: 1,
            ok: true,
            delivery: {
              tree: {
                root: input.delivery.root || 'worktree',
                baseDir: worktreeCwd,
                dir: input.delivery.dir || '',
                entries,
              },
            },
          });
        }
        return envelope({ protocol: 1, ok: true, delivery: deliverySnap });
      }
      if (input.action === 'read-artifact') {
        return envelope({
          protocol: 1,
          ok: true,
          relPath: input.relPath,
          absPath: `${worktreeCwd}/${input.relPath}`,
          kind: input.relPath.endsWith('.png') ? 'image' : 'code',
          content: input.relPath.endsWith('.png') ? '' : 'export const b = 2;\n',
          ...(input.relPath.endsWith('.png') ? { dataUrl: 'data:image/png;base64,iVBORw0KGgo=' } : {}),
        });
      }
      if (input.action === 'delivery-runtime-meta') {
        return envelope({
          protocol: 1,
          ok: true,
          hasSessionController: true,
          hasAgentTeams: true,
          hasSandboxPolicy: true,
          modelCatalog: {
            default: { provider: 'chatgpt', model: 'gpt-6.2-sol', reasoningEffort: 'high' },
            groups: [
              { id: 'chatgpt', name: 'ChatGPT', models: [{ id: 'gpt-6.2-sol', name: 'GPT-6.2 Sol' }] },
            ],
          },
          presetRoster: {
            presets: [{ id: 'heavy', name: '重活' }, { id: 'daily', name: '日常' }],
          },
        });
      }
      if (input.action === 'config-edit') {
        return envelope({
          protocol: 1,
          ok: true,
          editor: {
            scope: 'global',
            revision: 'rev-1',
            values: {
              delivery: {
                endpoint: 'local',
                'local-merge-strategy': 'squash',
                'migrate-ledger-on-cleanup': true,
                handoff: {
                  provider: 'chatgpt',
                  model: 'gpt-6.2-sol',
                  'reasoning-effort': 'high',
                  'agent-preset': 'heavy',
                  'permission-mode': 'default',
                  'agent-team': false,
                },
              },
            },
            defaults: {},
          },
        });
      }
      return envelope({ protocol: 1, ok: true });
    },
    act: async input => {
      if (input.action === 'launch-delivery-handoff') {
        return envelope({
          protocol: 1,
          ok: true,
          launched: true,
          sessionId: 'ses-new-handoff-99',
          title: input.title,
        });
      }
      return envelope({ protocol: 1, ok: true, state: stateObj, delivery: deliverySnap });
    },
  }, {
    services: {
      uiWorkspace: { openSession: id => openedSessions.push(id) },
    },
  });

  // 1. Stage 1.5 visible human feedback panel rendered in card body (not hover-only).
  const fbPanel = ui.container.querySelector('[data-testid="uiproto-feedback-panel"]');
  assert.ok(fbPanel, 'Stage 1.5 human feedback panel must be visibly rendered');
  assert.match(fbPanel.textContent, /底部的那些内置的方块/);

  // 2. Stage 4 inline Delivery Handoff Card rendered directly inside main flow (displaying clean short command).
  const handoffCard = ui.container.querySelector('[data-testid="delivery-handoff-card"]');
  assert.ok(handoffCard, 'Stage 4 inline DeliveryHandoffCard must be rendered');
  assert.match(handoffCard.textContent, /npm run dev/);
  assert.ok(ui.container.querySelector('[data-testid="delivery-handoff-node-ses-existing-1"]'));

  // 3. Toggle unified right sidebar, test universal expand/restore on Git tab, & click file to view unified diff.
  await act(async () => {
    ui.container.querySelector('[data-testid="delivery-open-git-diff"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  const sidebarEl = ui.container.querySelector('[data-testid="flywheel-right-sidebar"]');
  assert.ok(sidebarEl);
  assert.equal(sidebarEl.getAttribute('data-expanded'), 'false');
  await act(async () => {
    ui.container.querySelector('[data-testid="preview-toggle-fullscreen"]').click();
    await Promise.resolve();
  });
  assert.equal(ui.container.querySelector('[data-testid="flywheel-right-sidebar"]').getAttribute('data-expanded'), 'true');
  await act(async () => {
    ui.container.querySelector('[data-testid="preview-toggle-fullscreen"]').click();
    await Promise.resolve();
  });
  assert.equal(ui.container.querySelector('[data-testid="flywheel-right-sidebar"]').getAttribute('data-expanded'), 'false');
  assert.ok(ui.container.querySelector('[data-testid="right-sidebar-git-pane"]'));
  await act(async () => {
    ui.container.querySelector('[data-testid="git-diff-file-src/game.ts"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  const diffViewer = ui.container.querySelector('[data-testid="git-diff-viewer"]');
  assert.ok(diffViewer);
  assert.match(diffViewer.textContent, /\+export const b = 2;/);

  // 4. Switch to Files tab, expand src/, click game.ts -> opens in Preview tab.
  await act(async () => {
    ui.container.querySelector('[data-testid="right-sidebar-tab-files"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  assert.ok(ui.container.querySelector('[data-testid="right-sidebar-files-pane"]'));
  await act(async () => {
    ui.container.querySelector('[data-testid="tree-entry-src"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  await act(async () => {
    ui.container.querySelector('[data-testid="tree-entry-src/game.ts"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  assert.ok(ui.container.querySelector('[data-testid="right-sidebar-preview-pane"]'));
  assert.match(ui.container.querySelector('[data-testid="right-sidebar-preview-pane"]').textContent, /export const b = 2;/);

  // 5. Open local browser preview from Stage 4 Runbook -> renders loopback iframe.
  await act(async () => {
    ui.container.querySelector('[data-testid="delivery-open-browser-preview"]').click();
    await Promise.resolve();
  });
  const browserIframe = ui.container.querySelector('[data-testid="sidebar-browser-iframe"]');
  assert.ok(browserIframe);
  assert.equal(browserIframe.getAttribute('src'), 'http://localhost:5173');

  // 6. Trigger deterministic merge-local (default squash) with confirmation modal.
  await act(async () => {
    ui.container.querySelector('[data-testid="delivery-merge-local-btn"]').click();
    await Promise.resolve();
  });
  assert.ok(ui.container.querySelector('[data-testid="delivery-confirm-modal"]'));
  await act(async () => {
    ui.container.querySelector('[data-testid="delivery-confirm-submit"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  const mergeAct = ui.actCalls.at(-1);
  assert.equal(mergeAct.action, 'deliver');
  assert.equal(mergeAct.delivery.action, 'merge-local');
  assert.equal(mergeAct.delivery.strategy, 'squash');
  assert.equal(mergeAct.delivery.confirmed, true);

  // 7. Launch DSH Agent Handoff -> uses heavy + gpt-6.2-sol high + default perm + agentTeam false + opens session!
  await act(async () => {
    ui.container.querySelector('[data-testid="delivery-open-agent-handoff"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  assert.ok(ui.container.querySelector('[data-testid="delivery-handoff-modal"]'));
  await act(async () => {
    ui.container.querySelector('[data-testid="delivery-handoff-launch-submit"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  const handoffAct = ui.actCalls.at(-1);
  assert.equal(handoffAct.action, 'launch-delivery-handoff');
  assert.equal(handoffAct.agentPreset, 'heavy');
  assert.equal(handoffAct.provider, 'chatgpt');
  assert.equal(handoffAct.model, 'gpt-6.2-sol');
  assert.equal(handoffAct.reasoningEffort, 'high');
  assert.equal(handoffAct.permissionMode, 'default');
  assert.equal(handoffAct.agentTeam, false);
  assert.deepEqual(openedSessions, ['ses-new-handoff-99']);

  // 8. Open Settings -> verify new Delivery & DSH Handoff card renders cleanly.
  await act(async () => {
    ui.container.querySelector('[data-testid="flywheel-settings-tab"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  const deliverySettings = ui.container.querySelector('[data-testid="settings-delivery"]');
  assert.ok(deliverySettings, 'Settings page must render settings-delivery card');
  assert.match(deliverySettings.textContent, /交付与 DSH 交接配置/);
});

test('ConsoleReadService host bridge: UI prototype revisions, image preview, URL whitelist, and DSH handoff orchestration', async t => {
  const dir = await mkdtemp(join(tmpdir(), 'fw-v047-host-'));
  try {
    const mainRepo = join(dir, 'main-repo');
    const wtRepo = join(dir, 'wt-repo');
    const taskDir = join(wtRepo, 'docs', 'demo');
    await mkdir(mainRepo, { recursive: true });
    await mkdir(join(taskDir, 'ui-prototypes'), { recursive: true });
    await writeFile(join(taskDir, 'ui-prototypes', 'ui-prototype-000001.html'), '<h1>v1</h1>');
    await writeFile(join(taskDir, 'ui-prototypes', 'ui-prototype-000002.html'), '<h1>v2</h1>');
    const pngBytes = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 1]);
    await writeFile(join(taskDir, 'shot.png'), pngBytes);

    const calls = [];
    const liveSessionEvents = [];
    const fakeSession = { append: (type, data) => liveSessionEvents.push({ type, data }) };
    const fakeAgent = { id: 'ses-host-1', session: fakeSession };
    const ctx = new Context();
    t.after(() => ctx.fiber.dispose());
    ctx.provide('workspaceRegistry', {
      list: () => [{ id: 'ws-main-repo', path: mainRepo }],
    });
    ctx.provide('sessionController', {
      modelCatalog: async () => ({
        default: { provider: 'openai', model: 'gpt-6.2-sol' },
        groups: [{ id: 'openai', name: 'OpenAI', models: [{ id: 'gpt-6.2-sol', name: 'GPT-6.2 Sol' }] }],
      }),
      create: async req => {
        calls.push(['create', req]);
        return { sessionId: 'ses-host-1' };
      },
      selectModel: async req => {
        calls.push(['selectModel', req]);
      },
      rename: async req => {
        calls.push(['rename', req]);
      },
      // Enforces real @deepseek-ai/dsh-api-session-controller contract: signal.throwIfAborted() MUST NOT throw TypeError!
      prompt: async (req, sig) => {
        sig.throwIfAborted();
        calls.push(['prompt', req, Boolean(sig)]);
        return { accepted: true };
      },
    });
    ctx.provide('agentPresets', {
      list: async () => [{ id: 'heavy', name: '重活' }, { id: 'daily', name: '日常' }],
    });
    ctx.provide('sessions', {
      get: id => (id === 'ses-host-1' ? fakeSession : null),
    });
    ctx.provide('agents', {
      get: id => (id === 'ses-host-1' ? fakeAgent : null),
    });
    ctx.provide('sandboxPolicy', {
      registerWritableRoot: (sess, root) => {
        calls.push(['registerWritableRoot', sess === fakeSession, root]);
        return () => {};
      },
    });
    ctx.provide('agentTeams', {
      setEnabled: async (agent, enabled, sig) => {
        calls.push(['agentTeams.setEnabled', agent === fakeAgent, enabled, Boolean(sig)]);
      },
    });
    const controlCalls = [];
    const previewPort = 19000 + Math.floor(Math.random() * 10000);
    const fakeControl = async payload => {
      controlCalls.push(payload);
      if (payload.action === 'delivery' && payload.delivery?.action === 'inspect') {
        return {
          protocol: 1,
          ok: true,
          delivery: {
            pulls: [],
            handoff: {
              runbook: {
                kind: 'web-app',
                scale: 'full',
                previewUrl: `http://127.0.0.1:${previewPort}`,
                commands: [
                  {
                    kind: 'preview',
                    label: 'Local server',
                    displayCommand: `node -e "require('http').createServer((q,r)=>r.end('ok')).listen(${previewPort},'127.0.0.1')"`,
                    rawCommand: `node -e "require('http').createServer((q,r)=>r.end('ok')).listen(${previewPort},'127.0.0.1')"`,
                    command: `node -e "..."`,
                    workdir: wtRepo,
                    serverCapable: true,
                  },
                ],
              },
            },
          },
        };
      }
      return { protocol: 1, ok: true, state: { status: 'completed' } };
    };
    const svc = new ConsoleReadService(ctx, fakeControl, (_i, err) => ({ ok: false, message: err.message }), wtRepo);

    // 1. UI prototype returns availableRevisions.
    const protoRes = JSON.parse((await svc.query({ action: 'ui-prototype', taskDir })).result.text);
    assert.equal(protoRes.ok, true);
    assert.equal(protoRes.availableRevisions.length, 2);
    assert.equal(protoRes.html, '<h1>v2</h1>');

    // 2. Image artifact returns dataUrl.
    const imgRes = JSON.parse((await svc.query({ action: 'read-artifact', taskDir, cwd: wtRepo, relPath: 'shot.png' })).result.text);
    assert.equal(imgRes.ok, true);
    assert.equal(imgRes.kind, 'image');
    assert.ok(imgRes.dataUrl.startsWith('data:image/png;base64,'));

    // 3. open-url rejects unsafe schemes / external hosts.
    const badUrlRes = await svc.act({ action: 'open-url', url: 'javascript:alert(1)' });
    assert.equal(badUrlRes.result.kind, 'error');
    const badHostRes = await svc.act({ action: 'open-url', url: 'https://evil.example.com/phish' });
    assert.equal(badHostRes.result.kind, 'error');

    // 4. launch-delivery-handoff orchestrates Option B workspaceId + heavy + registerWritableRoot + modelCatalog alias resolution + live Agent agentTeam=false + prompt(req, signal) + record-handoff!
    const launchRes = JSON.parse(
      (
        await svc.act({
          action: 'launch-delivery-handoff',
          taskDir,
          cwd: wtRepo,
          workspaceCwd: mainRepo,
          revision: 5,
          intent: 'merge-local',
          title: 'Flywheel 交付 · demo',
          prompt: 'Merge feat/demo into main',
          agentPreset: 'heavy',
          provider: 'chatgpt',
          model: 'gpt-6.2-sol',
          reasoningEffort: 'high',
          permissionMode: 'workspace-write',
          agentTeam: false,
        })
      ).result.text,
    );
    assert.equal(launchRes.ok, true);
    assert.equal(launchRes.launched, true);
    assert.equal(launchRes.sessionId, 'ses-host-1');
    assert.equal(launchRes.worktreeGranted, true);
    assert.deepEqual(calls[0], ['create', { workspaceId: 'ws-main-repo', agentPreset: 'heavy' }]);
    assert.equal(calls[1][0], 'registerWritableRoot');
    assert.equal(calls[1][1], true);
    assert.deepEqual(liveSessionEvents, [{ type: 'sandbox/mode', data: { mode: 'workspace-write' } }]);
    const selectCall = calls.find(c => c[0] === 'selectModel');
    assert.equal(selectCall[1].provider, 'openai', 'modelCatalog must resolve chatgpt alias to live provider openai');
    const teamCall = calls.find(c => c[0] === 'agentTeams.setEnabled');
    assert.deepEqual(teamCall, ['agentTeams.setEnabled', true, false, true]);
    const promptCall = calls.find(c => c[0] === 'prompt');
    assert.equal(promptCall[2], true, 'sessionController.prompt must receive AbortSignal');
    assert.equal(controlCalls[0].action, 'deliver');
    assert.equal(controlCalls[0].delivery.action, 'record-handoff');

    // 5. Managed PreviewServerManager real start -> reachable probe -> clean stop!
    const startRes = JSON.parse(
      (await svc.act({ action: 'preview-server', op: 'start', taskDir, cwd: wtRepo, commandKind: 'preview' })).result.text,
    );
    assert.equal(startRes.ok, true);
    assert.equal(startRes.previewServer.running, true);
    assert.equal(startRes.previewServer.reachable, true);
    assert.equal(startRes.previewServer.url, `http://127.0.0.1:${previewPort}`);

    const statusRes = JSON.parse((await svc.query({ action: 'preview-server-status', taskDir })).result.text);
    assert.equal(statusRes.previewServer.running, true);
    assert.equal(statusRes.previewServer.reachable, true);

    const stopRes = JSON.parse((await svc.act({ action: 'preview-server', op: 'stop', taskDir })).result.text);
    assert.equal(stopRes.previewServer.running, false);
    assert.equal(stopRes.previewServer.reachable, false);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test('runControl accepts delivery file-diff and tree responses cleanly without requiring pulls array', async () => {
  const dir = await mkdtemp(join(tmpdir(), 'fw-v047-ctrl-'));
  try {
    const taskDir = join(dir, 'docs', 'demo');
    await mkdir(taskDir, { recursive: true });
    const fakeBin = join(dir, 'fake-flywheel.mjs');
    await writeFile(
      fakeBin,
      `#!/usr/bin/env node
import { readFileSync } from 'node:fs';
const args = process.argv.slice(2);
const taskDir = args[args.indexOf('--task-dir') + 1];
const cwd = args[args.indexOf('--cwd') + 1];
const req = JSON.parse(readFileSync(0, 'utf8'));
let delivery;
if (req.action === 'file-diff') {
  delivery = { pulls: [], fileDiff: { path: req.path, base: 'main', diff: '+hello' } };
} else if (req.action === 'tree') {
  delivery = { pulls: [], tree: { root: 'worktree', baseDir: cwd, dir: '', entries: [] } };
} else {
  delivery = { pulls: [] };
}
process.stdout.write(JSON.stringify({ protocol: 1, ok: true, taskDir, cwd, delivery }));
`,
      { mode: 0o755 },
    );
    const diffRes = await runControl(
      { action: 'delivery', taskDir, cwd: dir, delivery: { action: 'file-diff', path: 'README.md' } },
      { binary: fakeBin },
    );
    assert.equal(diffRes.delivery.fileDiff.diff, '+hello');
    const treeRes = await runControl(
      { action: 'delivery', taskDir, cwd: dir, delivery: { action: 'tree', root: 'worktree' } },
      { binary: fakeBin },
    );
    assert.equal(treeRes.delivery.tree.root, 'worktree');
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test('v0.45.1 post-merge archive UX and dismissible runsError/treeError banners', async t => {
  const seenFileDiffCommits = [];
  let failTreeOnce = true;
  const mainRepo = '/tmp/repo-main-archived';
  const taskDir = `${mainRepo}/docs/demo-archived`;
  const mergedSha = 'da8a85aa82f059ca642bfe5635be1fb1e551c088';
  const archivedDelivery = {
    mode: 'local',
    remoteStatus: 'no-origin',
    localBranch: 'main',
    branch: 'main',
    defaultBase: 'main',
    head: mergedSha,
    workingTreeClean: true,
    changedFiles: [],
    diffFiles: [{ path: 'src/app.ts', status: 'M', insertions: 12, deletions: 3 }],
    recentCommits: [{ sha: 'da8a85aa', subject: 'feat(demo-archived): merge', at: '2026-12-01T13:32:54Z' }],
    handoff: {
      cwd: mainRepo,
      workspaceCwd: mainRepo,
      isWorktree: false,
      worktreeCleaned: true,
      baseBranch: 'main',
      localBranch: 'main',
      diffMode: 'merged-commit',
      diffCommit: mergedSha,
      aheadCount: 1,
      filesChanged: 1,
      insertions: 12,
      deletions: 3,
      runbook: { kind: 'web-app', scale: 'full', source: 'package.json', previewUrl: 'http://127.0.0.1:5173', commands: [] },
      verification: { requirementsTotal: 3, milestonesPassed: 1, milestonesTotal: 1, tier3Status: 'passed', screenshots: [] },
      localMerge: { eligible: false, alreadyMerged: true, targetBranchClean: true, conflictDetected: false },
      worktreeCleanup: { eligible: false, willMigrateLedger: false },
    },
  };
  const stateObj = {
    version: 1,
    slug: 'demo-archived',
    status: 'completed',
    revision: 1685,
    project: { cwd: mainRepo, 'workspace-cwd': mainRepo },
    delivery: { action: 'cleanup-worktree', 'worktree-cleaned': true, 'merge-sha': mergedSha, base: 'main', status: 'confirmed' },
    milestones: { 'M-01': { status: 'closed' } },
    packets: { 'M01-T01': { status: 'completed', milestone: 'M-01' } },
  };
  const ui = await mountWorkbench(t, {
    query: async input => {
      if (input.action === 'runs') {
        return envelope({ protocol: 1, ok: true, runs: [{ id: 'r1', slug: 'demo-archived', taskDir, cwd: mainRepo, status: 'completed' }] });
      }
      if (input.action === 'status' || input.action === 'planning') {
        return envelope({ protocol: 1, ok: true, running: false, taskDir, cwd: mainRepo, state: stateObj, traces: [] });
      }
      if (input.action === 'delivery') {
        if (input.delivery?.action === 'file-diff') {
          seenFileDiffCommits.push(input.delivery.commit || '');
          return envelope({
            protocol: 1,
            ok: true,
            delivery: { pulls: [], fileDiff: { path: input.delivery.path, commit: input.delivery.commit, diff: '@@ -1 +1 @@\n-old\n+new\n' } },
          });
        }
        if (input.delivery?.action === 'tree') {
          if (failTreeOnce) {
            failTreeOnce = false;
            throw new Error('ENOENT: no such file or directory');
          }
          return envelope({
            protocol: 1,
            ok: true,
            delivery: { pulls: [], tree: { root: input.delivery.root, baseDir: mainRepo, dir: '', entries: [{ name: 'src', path: 'src', kind: 'dir', size: 0 }] } },
          });
        }
        return envelope({ protocol: 1, ok: true, delivery: archivedDelivery });
      }
      return envelope({ protocol: 1, ok: true });
    },
    act: async () => envelope({ protocol: 1, ok: true, state: stateObj, delivery: archivedDelivery }),
  });

  // 1. Verify archived delivery card renders post-merge summary, follow-up handoff copy & archived diff link.
  const archivedSummary = ui.container.querySelector('[data-testid="delivery-archived-summary"]');
  assert.ok(archivedSummary, 'post-merge archived summary should render');
  assert.match(archivedSummary.textContent || '', /da8a85aa/);
  const deliveryStage = ui.container.querySelector('[data-testid="flywheel-stage-delivery"]');
  assert.match(deliveryStage?.textContent || '', /右侧审阅本次变更|Review Changes in Sidebar/);
  const archivedHandoffBtn = ui.container.querySelector('[data-testid="delivery-open-agent-handoff"]');
  assert.match(archivedHandoffBtn?.textContent || '', /交给 DSH Agent 后续处理|Follow Up with DSH Agent/);

  // 2. Open merged diff tab: verify merged-commit label and merge-sha file-diff lookup.
  await act(async () => {
    ui.container.querySelector('[data-testid="delivery-open-git-diff"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  const gitTab = ui.container.querySelector('[data-testid="right-sidebar-tab-git"]');
  assert.match(gitTab?.textContent || '', /本次变更|Delivered/);
  await act(async () => {
    ui.container.querySelector('[data-testid="git-diff-file-src/app.ts"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  assert.equal(seenFileDiffCommits[0], mergedSha);

  // 3. Open files tab: verify main-repo label and dismissible treeError banner (not duplicated into top banner).
  await act(async () => {
    ui.container.querySelector('[data-testid="right-sidebar-tab-files"]').click();
    await Promise.resolve();
    await Promise.resolve();
  });
  const rootBtn = ui.container.querySelector('[data-testid="files-root-worktree"]');
  assert.match(rootBtn?.textContent || '', /主仓文件|Repo Files/);
  const treeBanner = ui.container.querySelector('[data-testid="files-tree-error-banner"]');
  assert.ok(treeBanner, 'treeError banner should render with helpful hint and dismiss button');
  assert.equal(ui.container.querySelector('[data-testid="flywheel-error-banner"]'), null, 'treeError must not duplicate into global error banner');
  await act(async () => {
    treeBanner.querySelector('button[aria-label]').click();
    await Promise.resolve();
  });
  assert.equal(ui.container.querySelector('[data-testid="files-tree-error-banner"]'), null);
});
