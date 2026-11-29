"use strict";

const assert = require('node:assert/strict');

// Candidate and public-registry installs enforce the same release expectation.
// Keeping it here makes an outdated smoke expectation fail before publication.
function assertSubscriptionCLIProfiles(template) {
  assert.deepEqual(template.subscription, { version: 1, mode: 'subscription-only' });
  assert.equal(template.profiles.hydrogen.harness, 'antigravity');
  assert.equal(template.profiles.hydrogen.model, 'gemini-4-hydrogen-high');
  assert.equal(template.routes.default.profile, 'hydrogen-local');
  assert.equal(template.loops.plan.profile, 'neon');
  assert.equal(template.loops.investigate.profile, 'neon');
  assert.equal(template.routes.backend.profile, 'sol');
  assert.equal(template.routes.complex.profile, 'orchestrator-neon');
  assert.equal(template.routes.multimodal.profile, 'neon');
  assert.equal(template.routes.batch.profile, 'kimi');
  assert.equal(template.profiles.kimi['native-profile'], 'kimi-subscription-agent');
  assert.equal(template['native-profiles']['kimi-subscription-agent'].options.mode, 'agent');
  assert.equal(template['native-profiles']['kimi-subscription-agent'].options.agents.enabled, true);
  assert.deepEqual(template.planning.compact, { 'design-plan': 'hydrogen-local', 'design-review': 'sol-plan' });
  assert.equal(template.planning['dual-draft'].enabled, true);
  assert.equal(template['frontend-ux-review'], undefined);
  assert.equal(template.loops['live-verify'].profile, 'lcu-verifier');
  assert.equal(template.acceptance['final-tier'], 'auto');
  assert.equal(template.acceptance['live-mode'], 'auto');
  assert.equal(template.budget.enforce, 'off');
  assert.equal(template.guardrails['max-packet-attempts'], 5);
  assert.equal(template.guardrails['max-review-rounds'], 3);
  assert.equal(template.guardrails['max-task-calls'], 500);
  assert.equal(template.guardrails['convergence-fuse'], 8);
  assert.equal(template.guardrails['max-plan-revisions'], 3);
  assert.equal(template.delivery.endpoint, 'local');
  assert.equal(template.jev.enabled, false);
  assert.equal(template.jev.backend, 'subscription');
  assert.equal(template.jev['max-calls'], 100);
  assert.equal(template.jev['min-applicability'], 0.65);
  assert.equal(template.jev['min-choice'], 0.55);
  for (const channel of Object.values(template.channels)) {
    if (!channel || typeof channel !== 'object') continue;
    assert.equal(channel['env-key'] ?? null, null);
    assert.ok(!channel.fallback);
  }
}

module.exports = { assertSubscriptionCLIProfiles };
