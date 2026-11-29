import test, { after } from 'node:test';
import assert from 'node:assert/strict';
import { act, closeClientHarness, envelope, mountWorkbench } from './support/client-harness.js';

after(closeClientHarness);

function setControlValue(el, value) {
  const proto = el.tagName === 'SELECT'
    ? el.ownerDocument.defaultView.HTMLSelectElement.prototype
    : el.ownerDocument.defaultView.HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
  setter.call(el, value);
  el.dispatchEvent(new el.ownerDocument.defaultView.Event('input', { bubbles: true }));
  el.dispatchEvent(new el.ownerDocument.defaultView.Event('change', { bubbles: true }));
}

test('SettingsPage edits real Go-resolved inline loops, routes, planning refs, session reuse policy, model catalogs, and reset', async t => {
  // Matches exact resolved shape returned by `flywheel control config-edit`
  const baseValues = {
    sessions: { mode: 'scoped', 'policy-version': 1 },
    planning: {
      clarify: { mode: 'auto' },
      'dual-draft': { enabled: true, 'secondary-profile': 'opus-plan', 'synthesizer-profile': 'opus-plan' },
      compact: { 'design-plan': 'hydrogen-local', 'design-review': 'sol-plan' },
    },
    acceptance: { 'final-tier': 'auto', 'live-mode': 'auto', viewports: ['1280x800', '840x848', '375x667'] },
    delivery: { endpoint: 'local' },
    guardrails: { 'max-packet-attempts': 5, 'max-review-rounds': 3, 'max-task-calls': 500, 'convergence-fuse': 8 },
    budget: { enforce: 'off' },
    'native-profiles': {
      'dsh-lcu-verifier': { harness: 'dsh', options: { version: 1, lcu: { enabled: true } } },
    },
    loops: {
      'design-plan': { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-carbon-high', thinking: 'high' },
      'design-review': { harness: 'codex-pro', channel: 'chatgpt-subscription', model: 'gpt-6.2-astra', thinking: 'high' },
      plan: { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-neon-high', thinking: 'high' },
      'plan-review': { harness: 'codex-pro', channel: 'chatgpt-subscription', model: 'gpt-6.2-sol', thinking: 'medium' },
      review: { harness: 'codex-pro', channel: 'chatgpt-subscription', model: 'gpt-6.2-sol', thinking: 'high' },
      judge: { harness: 'codex-pro', channel: 'chatgpt-subscription', model: 'gpt-6.2-astra', thinking: 'high' },
      'live-verify': { harness: 'dsh', channel: 'chatgpt', model: 'gpt-6.2-astra', thinking: 'high', 'native-profile': 'dsh-lcu-verifier' },
      investigate: { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-neon-high', thinking: 'high' },
      intake: { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-hydrogen-medium', thinking: 'medium' },
      garden: { harness: 'kimi', channel: 'kimi-subscription', model: 'kimi-code/k3.1-pro', thinking: 'high' },
    },
    routes: {
      default: { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-hydrogen-medium', thinking: 'medium' },
      complex: { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-neon-high', thinking: 'high' },
      frontend: { harness: 'claude-code-pro', channel: 'claude-native', model: 'claude-opus-5-5', thinking: 'high' },
      multimodal: { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-neon-high', thinking: 'high' },
      backend: { harness: 'codex-pro', channel: 'chatgpt-subscription', model: 'gpt-6.2-sol', thinking: 'high' },
      batch: { harness: 'kimi', channel: 'kimi-subscription', model: 'kimi-code/k3.1-pro', thinking: 'high' },
      hard: { harness: 'codex-pro', channel: 'chatgpt-subscription', model: 'gpt-6.2-astra', thinking: 'high' },
    },
    profiles: {
      carbon: { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-carbon-high', thinking: 'high' },
      neon: { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-neon-high', thinking: 'high' },
      'hydrogen-local': { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-hydrogen-medium', thinking: 'medium' },
      'opus-plan': { harness: 'claude-code-pro', channel: 'claude-native', model: 'claude-opus-5-5', thinking: 'high' },
      sol: { harness: 'codex-pro', channel: 'chatgpt-subscription', model: 'gpt-6.2-sol', thinking: 'high' },
      'sol-plan': { harness: 'codex-pro', channel: 'chatgpt-subscription', model: 'gpt-6.2-sol', thinking: 'medium' },
      astra: { harness: 'codex-pro', channel: 'chatgpt-subscription', model: 'gpt-6.2-astra', thinking: 'high' },
      kimi: { harness: 'kimi', channel: 'kimi-subscription', model: 'kimi-code/k3.1-pro', thinking: 'high' },
    },
    'execution-policy': {
      version: 1,
      bindings: {
        'hydrogen-local': { harness: 'antigravity', provider: '', channel: 'google-subscription', model: 'gemini-4-hydrogen-medium', thinking: 'medium', permission: 'danger-full-access', 'session-mode': 'scoped' },
        sol: { harness: 'codex-pro', provider: '', channel: 'chatgpt-subscription', model: 'gpt-6.2-sol', thinking: 'high', permission: 'danger-full-access', 'session-mode': 'scoped' },
        astra: { harness: 'codex-pro', provider: '', channel: 'chatgpt-subscription', model: 'gpt-6.2-astra', thinking: 'high', permission: 'danger-full-access', 'session-mode': 'scoped' },
      },
      routes: {
        default: { initial: 'hydrogen-local', allowed: ['hydrogen-local'], 'quality-order': [], 'after-stalled-attempts': 1, 'max-switches': 2 },
        backend: { initial: 'sol', allowed: ['sol', 'astra'], 'quality-order': [], 'after-stalled-attempts': 1, 'max-switches': 2 },
      },
    },
  };

  const ui = await mountWorkbench(
    t,
    {
      query: async input => {
        if (input.action === 'runs') {
          return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [] });
        }
        if (input.action === 'config-edit') {
          return envelope({
            protocol: 1,
            ok: true,
            cwd: '/repo',
            editor: {
              scope: input.editor.scope,
              target: input.editor.scope === 'global' ? '/home/.flywheel/config.json' : '/repo/flywheel.config.json',
              revision: `rev-${input.editor.scope}`,
              values: baseValues,
              defaults: {},
            },
          });
        }
        if (input.action === 'config') {
          return envelope({
            protocol: 1,
            ok: true,
            cwd: '/repo',
            configuration: {
              source: '/home/.flywheel/config.json',
              scope: 'global',
              bindings: [
                { id: 'loops.review', role: 'review', harness: 'codex-pro', profile: 'sol', model: 'gpt-6.2-sol', permissionMode: 'read-only' },
              ],
            },
          });
        }
        if (input.action === 'models') {
          return envelope({
            protocol: 1,
            ok: true,
            cwd: '/repo',
            modelCatalog: {
              version: 1,
              harness: input.models.harness,
              channel: input.models.channel,
              status: 'ok',
              models: [{ id: `${input.models.harness}-live-model` }],
              truncated: false,
              inferencePerformed: false,
            },
          });
        }
        if (input.action === 'doctor') {
          return envelope({
            protocol: 1,
            ok: true,
            cwd: '/repo',
            doctor: {
              kind: 'doctor',
              ok: true,
              cwd: '/repo',
              taskDir: '',
              probeRequested: false,
              inferenceTested: false,
              checks: [
                { id: 'antigravity-acp', status: 'pass', summary: 'ACP ready' },
                { id: 'claude-code-pro', status: 'pass', summary: '0.7.1 ready' },
                { id: 'codex-pro', status: 'pass', summary: '0.10.2 ready' },
                { id: 'kimi-native', status: 'pass', summary: 'Kimi ready' },
              ],
            },
          });
        }
        return envelope({ protocol: 1, ok: true, cwd: '/repo' });
      },
    },
    { slot: 'main' },
  );
  await ui.click('设置');

  // 1. Auto-matches Go-resolved inline loops to profiles and displays read-only badges
  const profileSel = ui.container.querySelector('[data-testid="role-profile-loops.design-plan"]');
  const harnessSel = ui.container.querySelector('[data-testid="role-harness-loops.design-plan"]');
  const modelInput = ui.container.querySelector('[data-testid="role-model-loops.design-plan"]');
  const thinkingSel = ui.container.querySelector('[data-testid="role-thinking-loops.design-plan"]');
  assert.equal(profileSel.value, 'carbon');
  assert.equal(harnessSel.value, 'antigravity');
  assert.equal(modelInput.value, 'gemini-4-carbon-high');
  assert.equal(thinkingSel.value, 'high');

  const health = ui.container.querySelector('[data-testid="settings-health-strip"]');
  const tier2 = ui.container.querySelector('[data-testid="settings-tier2"]');
  assert.match(tier2.textContent, /只读锁定/);

  // 2. Refresh live model catalogs & run offline Doctor preflight
  await ui.click('刷新实时模型目录');
  await act(async () => {
    await new Promise(resolve => setTimeout(resolve, 10));
  });
  assert.match(health.textContent, /1 models/);
  await ui.click('运行无推理自检 (Doctor)');
  assert.match(health.textContent, /Ready/);

  // 3. Switch loops.design-plan profile -> opus-plan, then override model & thinking inline (without mutating other stages)
  // Also verify per-harness thinking choices (carbon has no xhigh/max; codex-pro & claude-code-pro include xhigh; neon auto-syncs -xhigh suffix; kimi omits xhigh)
  const carbonThinkingOpts = [...thinkingSel.querySelectorAll('option')].map(o => o.value);
  assert.deepEqual(carbonThinkingOpts, ['low', 'medium', 'high']);

  const designReviewThinking = ui.container.querySelector('[data-testid="role-thinking-loops.design-review"]');
  assert.ok([...designReviewThinking.querySelectorAll('option')].map(o => o.value).includes('xhigh'));
  await act(async () => {
    setControlValue(designReviewThinking, 'xhigh');
  });
  assert.equal(designReviewThinking.value, 'xhigh');

  const planThinking = ui.container.querySelector('[data-testid="role-thinking-loops.plan"]');
  const planModel = ui.container.querySelector('[data-testid="role-model-loops.plan"]');
  await act(async () => {
    setControlValue(planThinking, 'xhigh');
  });
  assert.equal(planModel.value, 'gemini-4-neon-xhigh');

  const gardenThinking = ui.container.querySelector('[data-testid="role-thinking-loops.garden"]');
  assert.deepEqual([...gardenThinking.querySelectorAll('option')].map(o => o.value), ['', 'low', 'high', 'max']);

  await act(async () => {
    setControlValue(profileSel, 'opus-plan');
  });
  assert.equal(harnessSel.value, 'claude-code-pro');
  assert.equal(modelInput.value, 'claude-opus-5-5');

  await act(async () => {
    setControlValue(modelInput, 'claude-opus-5-5-custom');
    setControlValue(thinkingSel, 'max');
  });

  // 4. Switch to Execution Routes tab and change routes.default profile -> sol (syncs execution-policy)
  await ui.click('执行路由 (Routes)');
  const routeDefaultSel = ui.container.querySelector('[data-testid="role-profile-routes.default"]');
  assert.equal(routeDefaultSel.value, 'hydrogen-local');
  await act(async () => {
    setControlValue(routeDefaultSel, 'sol');
  });

  // 5. Switch Session Reuse Policy from scoped -> fresh
  await ui.click('每次新建 (fresh)');

  // 6. Save global configuration and verify full Go-compatible payload
  await ui.click('保存配置');
  const saveAct = ui.actCalls.at(-1);
  assert.equal(saveAct.action, 'config-save');
  assert.equal(saveAct.editor.scope, 'global');
  assert.equal(saveAct.editor.revision, 'rev-global');
  assert.equal(saveAct.editor.values.loops['design-plan'].harness, 'claude-code-pro');
  assert.equal(saveAct.editor.values.loops['design-plan'].channel, 'claude-native');
  assert.equal(saveAct.editor.values.loops['design-plan'].model, 'claude-opus-5-5-custom');
  assert.equal(saveAct.editor.values.loops['design-plan'].thinking, 'max');
  assert.equal(saveAct.editor.values.loops['design-review'].thinking, 'xhigh');
  assert.equal(saveAct.editor.values.loops.plan.model, 'gemini-4-neon-xhigh');
  assert.equal(saveAct.editor.values.loops.plan.thinking, 'xhigh');
  assert.equal(saveAct.editor.values.routes.default.harness, 'codex-pro');
  assert.equal(saveAct.editor.values.routes.default.model, 'gpt-6.2-sol');
  assert.equal(saveAct.editor.values['execution-policy'].routes.default.initial, 'sol');
  assert.equal(saveAct.editor.values.sessions.mode, 'fresh');
  assert.equal(saveAct.editor.values['execution-policy'].bindings.sol['session-mode'], 'fresh');

  // 7. Switch to project scope and test reset button
  await ui.click('项目配置');
  assert.match(ui.container.querySelector('[data-testid="settings-scope-bar"]').textContent, /\/repo\/flywheel\.config\.json/);
  await ui.click('恢复默认配置');
  const resetAct = ui.actCalls.at(-1);
  assert.equal(resetAct.action, 'config-save');
  assert.equal(resetAct.editor.scope, 'project');
  assert.equal(resetAct.editor.reset, true);
});

test('SettingsPage edits JEV switch, subscription/http mutual exclusion, budgets, allowed-data, and validation', async t => {
  const baseValues = {
    subscription: { version: 1, mode: 'subscription-only' },
    jev: {
      enabled: false,
      backend: 'subscription',
      profile: 'hydrogen-summary',
      'timeout-ms': 30000,
      'max-calls': 8,
      'min-applicability': 0.8,
      'min-choice': 0.6,
      'allowed-data': ['task-summary', 'diagnostic-facts', 'source'],
    },
    profiles: {
      'hydrogen-summary': { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-hydrogen-low', thinking: 'low' },
      'hydrogen-local': { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-hydrogen-medium', thinking: 'medium' },
      'orchestrator-neon': { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-pro-orchestrator-neon', thinking: '' },
      'ag-with-child': { harness: 'antigravity', channel: 'google-subscription', model: 'gemini-4-neon-high', thinking: 'high', 'native-profile': 'antigravity-subagents' },
      sol: { harness: 'codex-pro', channel: 'chatgpt-subscription', model: 'gpt-6.2-sol', thinking: 'high' },
    },
  };

  let currentScopeMode = 'subscription-only';

  const ui = await mountWorkbench(
    t,
    {
      query: async input => {
        if (input.action === 'runs') {
          return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [] });
        }
        if (input.action === 'config-edit') {
          const vals = structuredClone(baseValues);
          vals.subscription = currentScopeMode ? { version: 1, mode: currentScopeMode } : undefined;
          if (!currentScopeMode) delete vals.subscription;
          return envelope({
            protocol: 1,
            ok: true,
            cwd: '/repo',
            editor: {
              scope: input.editor.scope,
              target: input.editor.scope === 'global' ? '/home/.flywheel/config.json' : '/repo/flywheel.config.json',
              revision: `rev-jev-${input.editor.scope}`,
              values: vals,
              defaults: { jev: baseValues.jev },
            },
          });
        }
        if (input.action === 'config') {
          return envelope({
            protocol: 1,
            ok: true,
            cwd: '/repo',
            configuration: {
              source: '/home/.flywheel/config.json',
              scope: 'global',
              bindings: [],
              jev: { enabled: false, backend: 'subscription', profile: 'hydrogen-summary' },
              jevBinding: {
                id: 'jev',
                role: 'jev',
                harness: 'antigravity',
                profile: 'hydrogen-summary',
                model: 'gemini-4-hydrogen-low',
                thinking: 'low',
                permissionMode: 'read-only',
              },
            },
          });
        }
        return envelope({ protocol: 1, ok: true, cwd: '/repo' });
      },
    },
    { slot: 'main' },
  );
  await ui.click('设置');

  // 1. Effective JEV bar displays runtime state and profile dropdown filters to eligible tool-free Antigravity profiles
  const effectiveBar = ui.container.querySelector('[data-testid="jev-effective-bar"]');
  assert.ok(effectiveBar);
  assert.match(effectiveBar.textContent, /已关闭/);
  assert.match(effectiveBar.textContent, /Gemini 4 Hydrogen 低/);
  assert.match(effectiveBar.innerHTML, /gemini-4-hydrogen-low/);

  const profileSel = ui.container.querySelector('[data-testid="jev-profile-select"]');
  const optionValues = [...profileSel.querySelectorAll('option')].map(o => o.value);
  assert.deepEqual(optionValues, ['hydrogen-local', 'hydrogen-summary']);

  // 2. Toggle JEV ON -> auto-opens budgets & allowed-data panel, edit profile, limits, and data categories
  const toggleBtn = ui.container.querySelector('[data-testid="jev-enabled-toggle"]');
  assert.equal(toggleBtn.getAttribute('aria-checked'), 'false');
  await act(async () => {
    toggleBtn.click();
  });
  assert.equal(toggleBtn.getAttribute('aria-checked'), 'true');
  assert.ok(ui.container.querySelector('[data-testid="jev-advanced-panel"]'));

  await act(async () => {
    setControlValue(profileSel, 'hydrogen-local');
    setControlValue(ui.container.querySelector('[data-testid="jev-max-calls-input"]'), '12');
    setControlValue(ui.container.querySelector('[data-testid="jev-timeout-ms-input"]'), '15000');
    setControlValue(ui.container.querySelector('[data-testid="jev-min-applicability-input"]'), '0.85');
    setControlValue(ui.container.querySelector('[data-testid="jev-min-choice-input"]'), '0.65');
  });

  // Toggle diff ON and source OFF
  await act(async () => {
    ui.container.querySelector('[data-testid="jev-data-diff"]').click();
    ui.container.querySelector('[data-testid="jev-data-source"]').click();
  });

  // 3. Switching to HTTP while subscription-only is active is allowed once a valid /v1/systemone endpoint is entered
  await act(async () => {
    ui.container.querySelector('[data-testid="jev-backend-http"]').click();
  });
  const saveBtn = [...ui.container.querySelectorAll('button')].find(b => b.textContent.trim() === '保存配置');
  // Empty endpoint still blocks save
  assert.equal(saveBtn.disabled, true);
  assert.equal(ui.container.querySelector('[data-testid="jev-model-input"]').value, 'jev');

  // 4. Switching back to subscription clears HTTP fields and allows saving valid subscription JEV config
  await act(async () => {
    ui.container.querySelector('[data-testid="jev-backend-subscription"]').click();
  });
  assert.equal(saveBtn.disabled, false);

  await ui.click('保存配置');
  const saveSub = ui.actCalls.at(-1);
  assert.equal(saveSub.action, 'config-save');
  assert.deepEqual(saveSub.editor.values.jev, {
    enabled: true,
    backend: 'subscription',
    profile: 'hydrogen-summary',
    'timeout-ms': 15000,
    'max-calls': 12,
    'min-applicability': 0.85,
    'min-choice': 0.65,
    'allowed-data': ['task-summary', 'diagnostic-facts', 'diff'],
  });
  assert.equal('endpoint' in saveSub.editor.values.jev, false);
  assert.equal('model' in saveSub.editor.values.jev, false);
  assert.equal('key-env' in saveSub.editor.values.jev, false);

  // 5. Even under subscription-only, HTTP backend accepts /v1/systemone + gateway route "jev" (or pinned "jev-1.14.0") and omits profile
  await ui.click('项目配置');
  await act(async () => {
    ui.container.querySelector('[data-testid="jev-enabled-toggle"]').click();
    ui.container.querySelector('[data-testid="jev-backend-http"]').click();
  });
  assert.equal(saveBtn.disabled, true);

  await act(async () => {
    setControlValue(ui.container.querySelector('[data-testid="jev-endpoint-input"]'), 'https://merouter.play.one2x.ai/v1/chat');
    setControlValue(ui.container.querySelector('[data-testid="jev-model-input"]'), 'jev-latest');
  });
  assert.equal(saveBtn.disabled, true);

  await act(async () => {
    setControlValue(ui.container.querySelector('[data-testid="jev-endpoint-input"]'), 'https://merouter.play.one2x.ai/v1/systemone');
    setControlValue(ui.container.querySelector('[data-testid="jev-model-input"]'), 'jev');
    setControlValue(ui.container.querySelector('[data-testid="jev-key-env-input"]'), 'MEROUTER_API_KEY');
  });
  assert.equal(saveBtn.disabled, false);

  await ui.click('保存配置');
  const saveHttp = ui.actCalls.at(-1);
  assert.equal(saveHttp.editor.values.jev.enabled, true);
  assert.equal(saveHttp.editor.values.jev.backend, 'http');
  assert.equal(saveHttp.editor.values.jev.endpoint, 'https://merouter.play.one2x.ai/v1/systemone');
  assert.equal(saveHttp.editor.values.jev.model, 'jev');
  assert.equal(saveHttp.editor.values.jev['key-env'], 'MEROUTER_API_KEY');
  assert.equal('profile' in saveHttp.editor.values.jev, false);
});

test('SettingsPage edits scheduler concurrency, worktree, watchdog timeouts, and transport retries with validation', async t => {
  const baseValues = {
    scheduler: { mode: 'parallel', 'max-parallel': 2, dispatch: 'batch' },
    worktree: { enabled: true },
    watchdog: {
      'idle-timeout-ms': 300_000,
      'wall-timeout-ms': 3_600_000,
      'kill-grace-ms': 5_000,
      roles: {
        'design-plan': { 'idle-timeout-ms': 900_000 },
        'design-review': { 'idle-timeout-ms': 900_000 },
        plan: { 'idle-timeout-ms': 900_000 },
        'plan-review': { 'idle-timeout-ms': 900_000 },
      },
    },
    retry: {
      'base-delay-ms': 500,
      'max-delay-ms': 10_000,
      jitter: 0.1,
      'max-transport-retries': 5,
    },
  };

  const ui = await mountWorkbench(
    t,
    {
      query: async input => {
        if (input.action === 'runs') {
          return envelope({ protocol: 1, ok: true, cwd: '/repo', runs: [] });
        }
        if (input.action === 'config-edit') {
          return envelope({
            protocol: 1,
            ok: true,
            cwd: '/repo',
            editor: {
              scope: input.editor.scope,
              target: '/home/.flywheel/config.json',
              revision: 'rev-runtime',
              values: structuredClone(baseValues),
              defaults: {},
            },
          });
        }
        if (input.action === 'config') {
          return envelope({
            protocol: 1,
            ok: true,
            cwd: '/repo',
            configuration: { source: '/home/.flywheel/config.json', scope: 'global', bindings: [] },
          });
        }
        return envelope({ protocol: 1, ok: true, cwd: '/repo' });
      },
    },
    { slot: 'main' },
  );
  await ui.click('设置');

  const saveBtn = [...ui.container.querySelectorAll('button')].find(b => b.textContent.trim() === '保存配置');
  const maxParallelInput = ui.container.querySelector('[data-testid="runtime-max-parallel-input"]');
  const dispatchSelect = ui.container.querySelector('[data-testid="runtime-dispatch-select"]');
  const idleInput = ui.container.querySelector('[data-testid="runtime-idle-timeout-input"]');
  const planIdleInput = ui.container.querySelector('[data-testid="runtime-plan-idle-timeout-input"]');
  const wallInput = ui.container.querySelector('[data-testid="runtime-wall-timeout-input"]');
  const graceInput = ui.container.querySelector('[data-testid="runtime-kill-grace-input"]');

  // Initial values converted from ms -> seconds cleanly
  assert.equal(maxParallelInput.value, '2');
  assert.equal(idleInput.value, '300');
  assert.equal(planIdleInput.value, '900');
  assert.equal(wallInput.value, '3600');
  assert.equal(graceInput.value, '5');

  // Out-of-range max-parallel blocks save
  await act(async () => {
    setControlValue(maxParallelInput, '12');
  });
  assert.equal(saveBtn.disabled, true);

  // Edit valid concurrency, dispatch, prewarm, worktree, and watchdog timeouts
  await act(async () => {
    setControlValue(maxParallelInput, '4');
    setControlValue(dispatchSelect, 'ready-queue');
    ui.container.querySelector('[data-testid="runtime-prewarm-toggle"]').click();
    ui.container.querySelector('[data-testid="runtime-worktree-toggle"]').click();
    setControlValue(idleInput, '600');
    setControlValue(planIdleInput, '1200');
    setControlValue(wallInput, '7200');
    setControlValue(graceInput, '10');
  });

  // Expand transport retries and verify validation + valid update
  await act(async () => {
    ui.container.querySelector('[data-testid="runtime-retry-toggle"]').click();
  });
  const retryMaxInput = ui.container.querySelector('[data-testid="runtime-retry-max-input"]');
  const retryBaseInput = ui.container.querySelector('[data-testid="runtime-retry-base-input"]');
  const retryMaxDelayInput = ui.container.querySelector('[data-testid="runtime-retry-max-delay-input"]');
  const retryJitterInput = ui.container.querySelector('[data-testid="runtime-retry-jitter-input"]');

  await act(async () => {
    setControlValue(retryBaseInput, '2000');
    setControlValue(retryMaxDelayInput, '1000');
  });
  assert.equal(saveBtn.disabled, true);

  await act(async () => {
    setControlValue(retryMaxInput, '8');
    setControlValue(retryBaseInput, '1000');
    setControlValue(retryMaxDelayInput, '20000');
    setControlValue(retryJitterInput, '0.25');
  });
  assert.equal(saveBtn.disabled, false);

  await ui.click('保存配置');
  const saved = ui.actCalls.at(-1);
  assert.equal(saved.action, 'config-save');
  assert.deepEqual(saved.editor.values.scheduler, {
    mode: 'parallel',
    'max-parallel': 4,
    dispatch: 'ready-queue',
    prewarm: true,
  });
  assert.deepEqual(saved.editor.values.worktree, { enabled: false });
  assert.deepEqual(saved.editor.values.watchdog, {
    'idle-timeout-ms': 600_000,
    'wall-timeout-ms': 7_200_000,
    'kill-grace-ms': 10_000,
    roles: {
      'design-plan': { 'idle-timeout-ms': 1_200_000 },
      'design-review': { 'idle-timeout-ms': 1_200_000 },
      plan: { 'idle-timeout-ms': 1_200_000 },
      'plan-review': { 'idle-timeout-ms': 1_200_000 },
    },
  });
  assert.deepEqual(saved.editor.values.retry, {
    'base-delay-ms': 1000,
    'max-delay-ms': 20_000,
    jitter: 0.25,
    'max-transport-retries': 8,
  });
});
