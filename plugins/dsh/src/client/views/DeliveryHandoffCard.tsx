import { useEffect, useState } from 'react';
import { styles } from 'virtual:flywheel-styles';
import {
  IconCheck,
  IconCopy,
  IconExternalLink,
  IconFolder,
  IconGitCompare,
  IconGlobe,
  IconImage,
  IconMessageSquare,
  IconPlay,
  IconRefresh,
  IconSparkles,
  IconSquare,
  IconTerminal,
  IconTrash,
  IconUpload,
} from '../components/Icons.tsx';
import type { ClientRuntime, UIWorkspaceService } from '../context.ts';
import type { FlywheelSnapshot, FlywheelStore } from '../store.ts';
import type { DeliveryHandoffSessionRecord, Translate } from '../types.ts';

type HandoffIntent = 'preview' | 'merge-local' | 'push-pr' | 'custom';

function formatScreenshotLabel(relPath: string, idx: number, isZh: boolean): string {
  const base = relPath.split('/').pop() || relPath;
  const stem = base.replace(/\.[^.]+$/, '');
  if (/^[0-9a-f]{20,}$/i.test(stem) || stem.length > 26) {
    return isZh ? `截图 ${idx + 1}` : `Shot ${idx + 1}`;
  }
  return base;
}

function buildHandoffPrompt(
  snap: FlywheelSnapshot,
  intent: HandoffIntent,
  customInstructions: string,
  conflicts: string[] | null,
): string {
  const delivery = snap.delivery;
  const handoff = delivery?.handoff;
  const cwd = handoff?.cwd || snap.selectedCwd || '';
  const workspaceCwd = handoff?.workspaceCwd || cwd;
  const branch = handoff?.localBranch || delivery?.localBranch || delivery?.branch || '';
  const baseBranch = handoff?.baseBranch || delivery?.defaultBase || 'main';
  const head = delivery?.head || '';
  const slug = snap.state?.slug || 'task';
  const kind = handoff?.runbook?.kind || 'cli-or-lib';
  const commands = handoff?.runbook?.commands ?? [];
  const cmdBlock =
    commands.length > 0
      ? commands.map(c => `- ${c.label}: \`${c.command}\``).join('\n')
      : `- 请先在 \`${cwd}\` 中检查项目配置确认启动或验证方式`;

  const previewIntent =
    kind === 'service'
      ? `请进入工作副本目录 \`${cwd}\`，启动本地后端服务并检查健康接口/日志确认就绪，把访问地址与联调方式告诉我，随后待命配合我排查或微调。`
      : kind === 'cli-or-lib' || kind === 'docs-or-config'
        ? `请进入工作副本目录 \`${cwd}\`，运行项目自动化验证/测试命令确认全部通过，并帮我汇总本次变更的使用说明与收尾建议。`
        : `请进入工作副本目录 \`${cwd}\`，执行项目的开发/预览启动命令，等待本地服务就绪并把可访问 URL（如 ${handoff?.runbook?.previewUrl || 'http://localhost:5173'}）告诉我；随后保持待命，配合我一边试玩一边按需微调。`;

  const intentText: Record<HandoffIntent, string> = {
    preview: previewIntent,
    'merge-local': `请将任务分支 \`${branch}\`（HEAD: \`${head.slice(0, 12)}\`）合并到主仓库 \`${workspaceCwd}\` 的 \`${baseBranch}\` 分支。${
      conflicts && conflicts.length > 0
        ? `此前预检发现以下冲突文件：${conflicts.join(', ')}。请智能解决冲突，确保测试/验证命令通过后再完成提交。`
        : '若遇合并冲突，请先智能解决冲突并重跑全量验证确认通过，再完成合并并向我汇报结果。'
    }`,
    'push-pr': `请检查工作副本 \`${cwd}\` 的 Git 状态与远端 \`origin\` 配置：如有未整理的收尾提交请先说明确认，然后推送分支 \`${branch}\` 到远端，并创建包含需求摘要与验收结果的 Pull Request（如尚未配置远端请先询问我远端地址）。`,
    custom: customInstructions.trim() || `请先核对工作副本 \`${cwd}\`（分支 \`${branch}\`）的交付状态，然后按我的要求完成交付收尾。`,
  };

  return [
    `# Flywheel 阶段 4 交付接管任务 (${slug})`,
    '',
    '## 确定性交付上下文',
    `- **主仓库目录 (workspace)**: \`${workspaceCwd}\``,
    `- **任务工作副本目录 (worktree/cwd)**: \`${cwd}\``,
    `- **任务分支 / 基线分支**: \`${branch}\` ← \`${baseBranch}\``,
    `- **已验收 HEAD**: \`${head}\``,
    handoff
      ? `- **代码变更体量**: ${handoff.aheadCount} commits · ${handoff.filesChanged} 个业务文件 · +${handoff.insertions} / -${handoff.deletions}`
      : '',
    '',
    '## 启动与验证命令',
    cmdBlock,
    '',
    '## 本次交付目标',
    intentText[intent],
    customInstructions.trim() && intent !== 'custom' ? `\n## 补充要求\n${customInstructions.trim()}` : '',
    '',
    '## 执行纪律',
    `- 请先 \`cd '${cwd.replace(/'/g, `'\\''`)}'\` 并核对 \`git rev-parse HEAD\` 与 \`${head.slice(0, 12)}\` 一致后再操作。`,
    '- 严禁执行 `git push --force` 或强制删除尚未合入的分支；如遇不可逆操作或缺少远端地址，先向我说明确认。',
  ]
    .filter(Boolean)
    .join('\n');
}

function defaultHandoffFromConfig(snap: FlywheelSnapshot) {
  const values = (snap.configEditor?.values ?? {}) as Record<string, unknown>;
  const del = (values.delivery ?? {}) as Record<string, unknown>;
  const ho = (del.handoff ?? {}) as Record<string, unknown>;
  return {
    mergeStrategy: (['squash', 'merge', 'ff-only'].includes(String(del['local-merge-strategy'] || ''))
      ? String(del['local-merge-strategy'])
      : 'squash') as 'squash' | 'merge' | 'ff-only',
    provider: typeof ho.provider === 'string' && ho.provider ? ho.provider : 'chatgpt',
    model: typeof ho.model === 'string' && ho.model ? ho.model : 'gpt-6.2-sol',
    reasoningEffort: typeof ho['reasoning-effort'] === 'string' && ho['reasoning-effort'] ? ho['reasoning-effort'] : 'high',
    agentPreset: typeof ho['agent-preset'] === 'string' && ho['agent-preset'] ? ho['agent-preset'] : 'heavy',
    permissionMode: typeof ho['permission-mode'] === 'string' && ho['permission-mode'] ? ho['permission-mode'] : 'default',
    agentTeam: Boolean(ho['agent-team'] ?? false),
  };
}

export function DeliveryHandoffCard({
  snap,
  store,
  t,
  runtime,
  onFocusFollowUpInput,
  initialHandoffModalIntent,
  onClearInitialModalIntent,
}: {
  snap: FlywheelSnapshot;
  store: FlywheelStore;
  t: Translate;
  runtime?: ClientRuntime;
  onFocusFollowUpInput?: () => void;
  initialHandoffModalIntent?: HandoffIntent | null;
  onClearInitialModalIntent?: () => void;
}) {
  const isZh = t('tab.traces') === '运行记录';
  const cfgDefaults = defaultHandoffFromConfig(snap);
  const [mergeStrategy, setMergeStrategy] = useState<'squash' | 'merge' | 'ff-only'>(cfgDefaults.mergeStrategy);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [showServerLogs, setShowServerLogs] = useState(false);
  const [confirmAction, setConfirmAction] = useState<
    | { kind: 'merge-local'; strategy: 'squash' | 'merge' | 'ff-only' }
    | { kind: 'cleanup-worktree' }
    | { kind: 'push' }
    | { kind: 'create-pr'; draft: boolean }
    | { kind: 'merge-pr'; number: number }
    | null
  >(null);
  const [acceptSkippedTier3, setAcceptSkippedTier3] = useState(false);

  const [handoffModalOpen, setHandoffModalOpen] = useState(false);
  const [handoffIntent, setHandoffIntent] = useState<HandoffIntent>('preview');
  const [handoffCustom, setHandoffCustom] = useState('');
  const [handoffError, setHandoffError] = useState<string | null>(null);
  const [handoffSubmitting, setHandoffSubmitting] = useState(false);
  const [showAdvancedHandoff, setShowAdvancedHandoff] = useState(false);
  const [hoProvider, setHoProvider] = useState(cfgDefaults.provider);
  const [hoModel, setHoModel] = useState(cfgDefaults.model);
  const [hoEffort, setHoEffort] = useState(cfgDefaults.reasoningEffort);
  const [hoPreset, setHoPreset] = useState(cfgDefaults.agentPreset);
  const [hoPerm, setHoPerm] = useState(cfgDefaults.permissionMode);
  const [hoTeam, setHoTeam] = useState(cfgDefaults.agentTeam);

  useEffect(() => {
    if (initialHandoffModalIntent) {
      setHandoffIntent(initialHandoffModalIntent);
      setHandoffError(null);
      setHandoffModalOpen(true);
      void store.loadDeliveryRuntimeMeta();
      onClearInitialModalIntent?.();
    }
  }, [initialHandoffModalIntent]);

  const delivery = snap.delivery;
  const handoff = delivery?.handoff;
  const runbook = handoff?.runbook;
  const runbookKind = runbook?.kind ?? (runbook?.previewUrl ? 'web-app' : (runbook?.commands?.length ?? 0) > 0 ? 'cli-or-lib' : 'docs-or-config');
  const runbookCommands = runbook?.commands ?? [];
  const serverCmd = runbookCommands.find(c => c.serverCapable);
  const screenshots = handoff?.verification?.screenshots ?? [];
  const stateDelivery = snap.state?.delivery;
  const handoffSessions: DeliveryHandoffSessionRecord[] = Array.isArray(stateDelivery?.['handoff-sessions'])
    ? stateDelivery!['handoff-sessions']!
    : [];
  const isGithub =
    delivery?.mode === 'github' ||
    (delivery?.mode !== 'local' && delivery?.mode !== 'remote' && (Boolean(delivery?.repo) || (delivery?.pulls?.length ?? 0) > 0));
  const hasOrigin = delivery?.remoteStatus !== 'no-origin' && (isGithub || delivery?.mode === 'remote');
  const endpoint = delivery?.endpoint ?? stateDelivery?.endpoint;
  const pulls = delivery?.pulls ?? [];
  const cwd = handoff?.cwd || snap.selectedCwd || '';
  const workspaceCwd = handoff?.workspaceCwd || cwd;
  const baseBranch = handoff?.baseBranch || delivery?.defaultBase || 'main';
  const localBranch = handoff?.localBranch || delivery?.localBranch || delivery?.branch || '—';
  const previewServer = snap.previewServer;
  const previewUrl = previewServer?.url || runbook?.previewUrl || '';
  const tier3Blocked = Boolean(handoff?.verification?.tier3Blocked);
  const isWebApp = runbookKind === 'web-app';
  const isService = runbookKind === 'service';
  const isCompact =
    runbook?.scale === 'compact' &&
    !isWebApp &&
    !serverCmd &&
    screenshots.length === 0 &&
    !isGithub;
  const showRunbookSection =
    isWebApp || isService || runbookCommands.length > 0 || screenshots.length > 0;

  const copyText = (key: string, text: string) => {
    if (!text) return;
    void navigator.clipboard?.writeText(text).then(() => {
      setCopiedKey(key);
      setTimeout(() => setCopiedKey(null), 1600);
    });
  };

  const openHandoffModal = (intent: HandoffIntent) => {
    setHandoffIntent(intent);
    setHandoffError(null);
    setHandoffModalOpen(true);
    void store.loadDeliveryRuntimeMeta();
  };

  const openDshSession = (sessionId: string) => {
    const workspace = runtime?.getService<UIWorkspaceService>('uiWorkspace');
    workspace?.openSession?.(sessionId);
  };

  const handleLaunchHandoff = async () => {
    const slug = snap.state?.slug || 'task';
    const intentLabels: Record<HandoffIntent, string> = {
      preview: isWebApp ? (isZh ? '启动本地试玩' : 'Local Preview') : isService ? (isZh ? '启动服务联调' : 'Launch Service') : (isZh ? '验证与收尾' : 'Verify & Wrap Up'),
      'merge-local': isZh ? '合并到主分支' : 'Merge Local',
      'push-pr': isZh ? '推送并创建 PR' : 'Push & PR',
      custom: isZh ? '自定义收尾' : 'Custom Handoff',
    };
    const title = `Flywheel 交付 · ${slug} (${intentLabels[handoffIntent]})`;
    const prompt = buildHandoffPrompt(snap, handoffIntent, handoffCustom, snap.deliveryMergeConflicts);
    setHandoffSubmitting(true);
    setHandoffError(null);
    const res = await store.launchDeliveryHandoff({
      intent: handoffIntent,
      title,
      prompt,
      agentPreset: hoPreset,
      provider: hoProvider,
      model: hoModel,
      reasoningEffort: hoEffort,
      permissionMode: hoPerm,
      agentTeam: hoTeam,
    });
    setHandoffSubmitting(false);
    if (!res) {
      setHandoffError(store.getSnapshot().error?.message || (isZh ? '启动 DSH 会话失败，请查看错误提示或重试。' : 'Failed to launch DSH session.'));
      return;
    }
    setHandoffModalOpen(false);
    if (res.launched && res.sessionId) {
      openDshSession(res.sessionId);
    }
  };

  const runtimePresets = (() => {
    const roster = snap.deliveryRuntimeMeta?.presetRoster;
    return Array.isArray(roster)
      ? roster
      : Array.isArray(roster?.presets)
        ? roster!.presets!
        : Array.isArray(roster?.items)
          ? roster!.items!
          : [];
  })();

  const runtimeModelGroups = snap.deliveryRuntimeMeta?.modelCatalog?.groups ?? [];

  const isMergedArchive = handoff?.diffMode === 'merged-commit' && Boolean(handoff?.diffCommit);
  const isWorktreeCleaned = Boolean(handoff?.worktreeCleaned || stateDelivery?.['worktree-cleaned']);
  const mergedSha = handoff?.diffCommit || stateDelivery?.['merge-sha'] || '';
  const alreadyMerged = Boolean(handoff?.localMerge?.alreadyMerged || isMergedArchive || mergedSha);

  const deliveryBadge = isWorktreeCleaned
    ? { label: isZh ? '已合并归档 · Worktree 已清理' : 'Merged & Archived', cls: styles.pillSuccess }
    : alreadyMerged
      ? { label: isZh ? `已合并到 ${baseBranch}` : `Merged to ${baseBranch}`, cls: styles.pillSuccess }
      : pulls.some(p => p.state === 'MERGED')
        ? { label: isZh ? 'PR 已合并' : 'PR Merged', cls: styles.pillSuccess }
        : pulls.length > 0
          ? { label: `PR #${pulls[0].number} ${pulls[0].state || 'OPEN'}`, cls: styles.pillPurple }
          : { label: isZh ? '已完成 · 待审阅交付' : 'Completed · Ready', cls: styles.pillSuccess };

  const renderDeterministicActions = () => (
    <>
      {/* Upfront Tier 3 Gate Notice (Single Source of Truth with Go deliveredCandidate) */}
      {tier3Blocked && (
        <div className={styles.blockedBanner} data-testid="delivery-tier3-banner">
          <div style={{ fontSize: 12, lineHeight: 1.55 }}>
            <strong>{isZh ? '该任务尚未通过 Tier 3 系统最终验收' : 'Tier 3 system final acceptance has not passed'}</strong>
            {' · '}
            {isZh
              ? 'spec.md 声明了跨里程碑系统终验（例如历史任务在 v0.46 前跳过终验）。你可以先补跑 Tier 3 终验，或在确认交付弹窗中勾选人工实机验收确认后继续。'
              : 'Run Tier 3 final acceptance first, or explicitly confirm your manual verification inside the delivery modal.'}
          </div>
          <button
            type="button"
            className={`${styles.btn} ${styles.btnSm}`}
            data-testid="delivery-run-tier3-btn"
            disabled={snap.busyAction !== null || snap.running}
            onClick={() => {
              void store.stepFinal().then(() => {
                document.querySelector('[data-testid="flywheel-stage-tier3"]')?.scrollIntoView({ behavior: 'smooth', block: 'center' });
              });
            }}
          >
            <IconPlay size={12} />
            <span>{snap.running ? (isZh ? 'Tier 3 终验运行中…' : 'Tier 3 Running…') : (isZh ? '补跑 Tier 3 最终验收' : 'Run Tier 3 Acceptance')}</span>
          </button>
        </div>
      )}

      {/* Conflict alert with 1-click Agent escalation */}
      {(snap.deliveryMergeConflicts?.length || handoff?.localMerge?.conflictDetected) && (
        <div className={styles.blockedBanner} data-testid="delivery-conflict-banner">
          <div style={{ fontSize: 12, lineHeight: 1.55 }}>
            <strong>{isZh ? '检测到本地合并冲突' : 'Local merge conflicts detected'}</strong>:{' '}
            {(snap.deliveryMergeConflicts || handoff?.localMerge?.conflictFiles || []).join(', ')}
          </div>
          <button
            type="button"
            className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
            onClick={() => openHandoffModal('merge-local')}
          >
            <IconSparkles size={13} />
            <span>{isZh ? '转交 DSH Agent 解冲突并合并' : 'Resolve Conflicts in DSH Agent'}</span>
          </button>
        </div>
      )}

      {alreadyMerged && !handoff?.isWorktree && !hasOrigin && (
        <div
          data-testid="delivery-archived-summary"
          style={{
            fontSize: 12,
            color: 'var(--fw-text-muted)',
            background: 'var(--fw-bg-subtle)',
            border: '1px solid var(--fw-border)',
            borderRadius: 8,
            padding: '8px 12px',
            lineHeight: 1.55,
          }}
        >
          {isZh
            ? `代码已合并到本地 ${baseBranch}${mergedSha ? ` (${mergedSha.slice(0, 8)})` : ''}${isWorktreeCleaned ? '，临时 Worktree 已清理，完整任务台账已归档至主仓' : ''}。如需继续迭代，可直接在底部留言或交给 DSH Agent 处理。`
            : `Changes are merged into ${baseBranch}${mergedSha ? ` (${mergedSha.slice(0, 8)})` : ''}${isWorktreeCleaned ? ', worktree cleaned, and ledger archived in the main repository' : ''}.`}
        </div>
      )}

      <div className={styles.deliveryActionRow}>
        {handoff && !handoff.localMerge.alreadyMerged && (
          <>
            <select
              className={styles.select}
              data-testid="delivery-merge-strategy"
              value={mergeStrategy}
              onChange={e => setMergeStrategy(e.target.value as 'squash' | 'merge' | 'ff-only')}
              style={{ height: 30, fontSize: 12, maxWidth: '100%' }}
            >
              <option value="squash">{isZh ? 'Squash 压缩合并（推荐）' : 'Squash Merge (Recommended)'}</option>
              <option value="merge">{isZh ? 'Merge 保留历史' : 'Merge Commit'}</option>
              <option value="ff-only">{isZh ? 'Fast-Forward 仅快进' : 'Fast-Forward Only'}</option>
            </select>
            <button
              type="button"
              className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
              data-testid="delivery-merge-local-btn"
              disabled={snap.busyAction !== null || !handoff.localMerge.eligible}
              title={handoff.localMerge.blockedReason || ''}
              onClick={() => setConfirmAction({ kind: 'merge-local', strategy: mergeStrategy })}
            >
              {isZh ? `合并到本地 ${baseBranch}` : `Merge into ${baseBranch}`}
            </button>
          </>
        )}

        {handoff?.isWorktree && (
          <button
            type="button"
            className={`${styles.btn} ${styles.btnSm}`}
            data-testid="delivery-cleanup-worktree-btn"
            disabled={snap.busyAction !== null || !handoff.worktreeCleanup.eligible}
            title={handoff.worktreeCleanup.blockedReason || ''}
            onClick={() => setConfirmAction({ kind: 'cleanup-worktree' })}
          >
            <IconTrash size={13} />
            <span>{isZh ? '清理 Worktree（自动迁移台账）' : 'Clean Up Worktree'}</span>
          </button>
        )}

        {hasOrigin && (
          <button
            type="button"
            className={`${styles.btn} ${styles.btnSm}`}
            data-testid="delivery-push-btn"
            disabled={snap.busyAction !== null}
            onClick={() => setConfirmAction({ kind: 'push' })}
          >
            <IconUpload size={13} />
            <span>{isZh ? '推送分支到远端' : 'Push Branch'}</span>
          </button>
        )}

        {isGithub && (
          <>
            <button
              type="button"
              className={`${styles.btn} ${styles.btnSm}`}
              disabled={snap.busyAction !== null}
              onClick={() => setConfirmAction({ kind: 'create-pr', draft: true })}
            >
              {t('delivery.createDraftPr')}
            </button>
            <button
              type="button"
              className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
              disabled={snap.busyAction !== null}
              onClick={() => setConfirmAction({ kind: 'create-pr', draft: false })}
            >
              {t('delivery.createPr')}
            </button>
          </>
        )}
      </div>

      {handoff?.localMerge?.blockedReason && !handoff.localMerge.alreadyMerged && !handoff.localMerge.conflictDetected && (
        <div style={{ fontSize: 11.5, color: 'var(--fw-text-subtle)', lineHeight: 1.5, wordBreak: 'break-word' }}>
          {handoff.localMerge.blockedReason}
        </div>
      )}

      {(handoff?.localMerge?.ignoredMainLedgerCount ?? 0) > 0 && handoff?.localMerge?.targetBranchClean && !handoff?.localMerge?.alreadyMerged && (
        <div style={{ fontSize: 11.5, color: 'var(--fw-text-subtle)', lineHeight: 1.5 }}>
          {isZh
            ? `已自动忽略主仓库内 ${handoff!.localMerge.ignoredMainLedgerCount} 项历史 Flywheel 台账文件，不影响安全合并。`
            : `Ignored ${handoff!.localMerge.ignoredMainLedgerCount} historical Flywheel ledger file(s) in main repo.`}
        </div>
      )}
    </>
  );

  return (
    <div className={styles.deliveryCardStack} data-testid="delivery-handoff-card" data-delivery-kind={runbookKind} data-delivery-scale={isCompact ? 'compact' : 'full'}>
      {/* COMPACT MODE: Small Quick tasks / CLI / Docs — single clean unified card */}
      {isCompact ? (
        <div className={styles.card} style={{ gap: 10 }} data-testid="delivery-compact-card">
          <div className={styles.cardHeader}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', minWidth: 0 }}>
              <strong style={{ fontSize: 13 }}>{isZh ? '交付与代码审阅' : 'Delivery & Review'}</strong>
              <span className={`${styles.pill} ${deliveryBadge.cls}`}>{deliveryBadge.label}</span>
              {endpoint && (
                <span className={`${styles.pill} ${styles.pillPurple}`}>
                  {t('delivery.endpoint')}: {endpoint}
                </span>
              )}
              {delivery?.workingTreeClean !== undefined && (
                <span className={`${styles.pill} ${delivery.workingTreeClean ? styles.pillSuccess : styles.pillWarn}`}>
                  {delivery.workingTreeClean
                    ? isZh ? '业务代码已提交' : 'Clean'
                    : isZh ? `${delivery.changedFiles?.length ?? 0} 处未提交` : `${delivery.changedFiles?.length ?? 0} dirty`}
                </span>
              )}
            </div>
            <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
              <button type="button" className={`${styles.btn} ${styles.btnSm}`} onClick={() => void store.loadDelivery()}>
                <IconRefresh size={13} />
                <span>{t('delivery.refresh')}</span>
              </button>
              <button type="button" className={`${styles.btn} ${styles.btnSm}`} onClick={() => void store.revealPath()}>
                <IconExternalLink size={13} />
                <span>{isZh ? 'Finder' : 'Reveal'}</span>
              </button>
            </div>
          </div>

          <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12, color: 'var(--fw-text-muted)' }}>
            <div style={{ wordBreak: 'break-all' }}>
              <strong>{isZh ? '目录' : 'Dir'}:</strong> <code>{cwd || '—'}</code>
              {handoff?.isWorktree && (
                <span className={styles.pill} style={{ marginLeft: 8 }}>
                  {isZh ? `隔离 Worktree` : `Worktree`}
                </span>
              )}
            </div>
            <div style={{ display: 'flex', gap: 12, flexWrap: 'wrap' }}>
              <span><code>{localBranch}</code> ← <code>{baseBranch}</code></span>
              <span>HEAD <code>{delivery?.head ? delivery.head.slice(0, 10) : '—'}</code></span>
              {handoff && (
                <span>
                  {isZh
                    ? `${handoff.aheadCount} 提交 · ${handoff.filesChanged} 文件 · +${handoff.insertions}/-${handoff.deletions}`
                    : `${handoff.aheadCount} commits · ${handoff.filesChanged} files · +${handoff.insertions}/-${handoff.deletions}`}
                </span>
              )}
            </div>
          </div>

          {runbookCommands.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              {runbookCommands.map(cmd => (
                <div key={cmd.kind} className={styles.deliveryCmdRow}>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 2, minWidth: 0, flex: 1 }}>
                    <span style={{ fontSize: 11, fontWeight: 600, color: 'var(--fw-text-muted)' }}>{cmd.label}</span>
                    <code className={styles.deliveryCmdCode} title={cmd.command}>
                      {cmd.displayCommand || cmd.rawCommand || cmd.command}
                    </code>
                  </div>
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnSm}`}
                    data-testid={`copy-runbook-${cmd.kind}`}
                    onClick={() => copyText(`cmd-${cmd.kind}`, cmd.command)}
                  >
                    {copiedKey === `cmd-${cmd.kind}` ? <IconCheck size={13} /> : <IconCopy size={13} />}
                    <span>{copiedKey === `cmd-${cmd.kind}` ? (isZh ? '已复制' : 'Copied') : (isZh ? '复制' : 'Copy')}</span>
                  </button>
                </div>
              ))}
            </div>
          )}

          <div className={styles.deliveryActionRow}>
            <button
              type="button"
              className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
              data-testid="delivery-open-git-diff"
              onClick={() => store.openRightSidebarTab('git')}
            >
              <IconGitCompare size={13} />
              <span>
                {isMergedArchive
                  ? isZh ? `查看本次变更 (${handoff?.filesChanged ?? 0})` : `Delivered (${handoff?.filesChanged ?? 0})`
                  : isZh ? `审阅变更 (${handoff?.filesChanged ?? 0})` : `Diff (${handoff?.filesChanged ?? 0})`}
              </span>
            </button>
            <button
              type="button"
              className={`${styles.btn} ${styles.btnSm}`}
              data-testid="delivery-open-files-tree"
              onClick={() => store.openRightSidebarTab('files')}
            >
              <IconFolder size={13} />
              <span>{handoff?.isWorktree ? (isZh ? '浏览 Worktree' : 'Worktree') : (isZh ? '浏览主仓文件' : 'Repo Files')}</span>
            </button>
            {onFocusFollowUpInput && (
              <button
                type="button"
                className={`${styles.btn} ${styles.btnSm}`}
                data-testid="delivery-request-tweaks-btn"
                onClick={onFocusFollowUpInput}
              >
                <IconMessageSquare size={13} />
                <span>{isZh ? '提修改意见' : 'Request Tweaks'}</span>
              </button>
            )}
            <button
              type="button"
              className={`${styles.btn} ${styles.btnSm}`}
              data-testid="delivery-open-agent-handoff"
              disabled={snap.busyAction !== null}
              onClick={() => openHandoffModal(hasOrigin ? 'push-pr' : 'merge-local')}
            >
              <IconSparkles size={13} />
              <span>{isZh ? '交给 DSH Agent' : 'DSH Agent'}</span>
            </button>
          </div>

          {renderDeterministicActions()}
        </div>
      ) : (
        <>
          {/* FULL MODE · Section 0: Delivery Location & Volume */}
          <div className={styles.card} style={{ gap: 10 }}>
            <div className={styles.cardHeader}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', minWidth: 0 }}>
                <strong style={{ fontSize: 13 }}>{isZh ? '交付定位与变更摘要' : 'Delivery Summary'}</strong>
                <span className={`${styles.pill} ${deliveryBadge.cls}`}>{deliveryBadge.label}</span>
                {endpoint && (
                  <span className={`${styles.pill} ${styles.pillPurple}`}>
                    {t('delivery.endpoint')}: {endpoint}
                  </span>
                )}
                {delivery?.workingTreeClean !== undefined && (
                  <span className={`${styles.pill} ${delivery.workingTreeClean ? styles.pillSuccess : styles.pillWarn}`}>
                    {delivery.workingTreeClean
                      ? isZh ? '业务代码已全部提交' : 'Business tree clean'
                      : isZh ? `${delivery.changedFiles?.length ?? 0} 处未提交业务改动` : `${delivery.changedFiles?.length ?? 0} dirty`}
                  </span>
                )}
              </div>
              <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                <button type="button" className={`${styles.btn} ${styles.btnSm}`} onClick={() => void store.loadDelivery()}>
                  <IconRefresh size={13} />
                  <span>{t('delivery.refresh')}</span>
                </button>
                {cwd && (
                  <button type="button" className={`${styles.btn} ${styles.btnSm}`} onClick={() => copyText('cwd', cwd)}>
                    {copiedKey === 'cwd' ? <IconCheck size={13} /> : <IconCopy size={13} />}
                    <span>{copiedKey === 'cwd' ? (isZh ? '已复制' : 'Copied') : (isZh ? '复制目录' : 'Copy path')}</span>
                  </button>
                )}
                <button type="button" className={`${styles.btn} ${styles.btnSm}`} onClick={() => void store.revealPath()}>
                  <IconExternalLink size={13} />
                  <span>{isZh ? 'Finder 打开' : 'Reveal'}</span>
                </button>
              </div>
            </div>

            <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12, color: 'var(--fw-text-muted)' }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', wordBreak: 'break-all' }}>
                <strong>{isZh ? '代码位置' : 'Directory'}:</strong>
                <code>{cwd || '—'}</code>
                {handoff?.isWorktree ? (
                  <span className={styles.pill}>
                    {alreadyMerged
                      ? isZh ? `隔离 Worktree · 已合并到 ${baseBranch}` : `Worktree · Merged`
                      : isZh ? `隔离 Worktree · 主仓 ${baseBranch} 未改动` : `Worktree · ${baseBranch} untouched`}
                  </span>
                ) : isWorktreeCleaned ? (
                  <span className={`${styles.pill} ${styles.pillSuccess}`}>
                    {isZh ? `主仓归档 · 台账已迁回` : `Main Repo · Archived`}
                  </span>
                ) : null}
              </div>
              {handoff?.isWorktree && workspaceCwd && (
                <div style={{ fontSize: 11.5, color: 'var(--fw-text-subtle)', wordBreak: 'break-all' }}>
                  {isZh ? '原主仓库目录：' : 'Main repository: '}
                  <code>{workspaceCwd}</code>
                </div>
              )}
              <div style={{ display: 'flex', gap: 12, flexWrap: 'wrap' }}>
                {isMergedArchive ? (
                  <span>
                    {isZh ? '已合并提交' : 'Merged commit'}: <code>{mergedSha.slice(0, 10)}</code> → <code>{baseBranch}</code>
                  </span>
                ) : (
                  <span>
                    {isZh ? '分支' : 'Branch'}: <code>{localBranch}</code> ← <code>{baseBranch}</code>
                  </span>
                )}
                <span>
                  HEAD: <code>{delivery?.head ? delivery.head.slice(0, 10) : '—'}</code>
                </span>
                {handoff && (
                  <span>
                    {isMergedArchive
                      ? isZh
                        ? `${handoff.filesChanged} 个业务文件 · +${handoff.insertions} / -${handoff.deletions}`
                        : `${handoff.filesChanged} files · +${handoff.insertions}/-${handoff.deletions}`
                      : isZh
                        ? `${handoff.aheadCount} 个提交 · ${handoff.filesChanged} 个业务文件 · +${handoff.insertions} / -${handoff.deletions}`
                        : `${handoff.aheadCount} commits · ${handoff.filesChanged} files · +${handoff.insertions}/-${handoff.deletions}`}
                  </span>
                )}
              </div>
            </div>
          </div>

          {/* FULL MODE · Section 1: Adaptive Launch / Verification Runbook */}
          {showRunbookSection && (
            <div className={styles.card} style={{ gap: 10 }} data-testid="delivery-runbook-card">
              <div className={styles.cardHeader}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', minWidth: 0 }}>
                  <span className={styles.pill}>1</span>
                  <strong style={{ fontSize: 13 }}>
                    {isWebApp
                      ? isZh ? '启动与浏览器预览' : 'Launch & Browser Preview'
                      : isService
                        ? isZh ? '启动服务与接口验证' : 'Launch Service & Verify'
                        : isZh ? '构建与自动化验证' : 'Build & Verification'}
                  </strong>
                  {previewUrl && (isWebApp || isService) && (
                    <code style={{ fontSize: 11.5, color: 'var(--fw-accent)' }}>{previewUrl}</code>
                  )}
                  {previewServer?.running && (
                    <span className={`${styles.pill} ${previewServer.reachable ? styles.pillSuccess : styles.pillWarn}`}>
                      {previewServer.reachable ? (isZh ? '服务运行中' : 'Running') : (isZh ? '启动中…' : 'Starting…')}
                    </span>
                  )}
                </div>
              </div>

              {/* Action Row (cleanly below header so split-screen never overlaps!) */}
              {(isWebApp || isService) && (
                <div className={styles.deliveryActionRow}>
                  {serverCmd && !previewServer?.running && (
                    <button
                      type="button"
                      className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                      data-testid="delivery-start-preview-server"
                      disabled={snap.previewServerBusy}
                      onClick={() => void store.startPreviewServer(serverCmd.kind, isWebApp)}
                    >
                      <IconPlay size={12} />
                      <span>
                        {snap.previewServerBusy
                          ? isZh ? '正在启动服务…' : 'Starting…'
                          : isWebApp
                            ? isZh ? '启动本地服务并预览' : 'Start & Preview'
                            : isZh ? '启动本地服务' : 'Start Service'}
                      </span>
                    </button>
                  )}
                  {previewServer?.running && (
                    <button
                      type="button"
                      className={`${styles.btn} ${styles.btnSm}`}
                      data-testid="delivery-stop-preview-server"
                      disabled={snap.previewServerBusy}
                      onClick={() => void store.stopPreviewServer()}
                    >
                      <IconSquare size={11} />
                      <span>{isZh ? '停止服务' : 'Stop Server'}</span>
                    </button>
                  )}
                  {previewUrl && isWebApp && (
                    <button
                      type="button"
                      className={`${styles.btn} ${styles.btnSm}`}
                      data-testid="delivery-open-browser-preview"
                      onClick={() => store.openBrowserPreview(previewUrl, previewUrl)}
                    >
                      <IconGlobe size={13} />
                      <span>{isZh ? '右侧浏览器预览' : 'Browser Preview'}</span>
                    </button>
                  )}
                  {previewServer && previewServer.logs.length > 0 && (
                    <button
                      type="button"
                      className={`${styles.btn} ${styles.btnSm}`}
                      data-testid="delivery-preview-logs-toggle"
                      onClick={() => setShowServerLogs(v => !v)}
                    >
                      <IconTerminal size={13} />
                      <span>{showServerLogs ? (isZh ? '收起日志' : 'Hide Logs') : (isZh ? '服务日志' : 'Logs')}</span>
                    </button>
                  )}
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnSm}`}
                    data-testid="delivery-agent-preview-btn"
                    disabled={snap.busyAction !== null}
                    onClick={() => openHandoffModal('preview')}
                  >
                    <IconSparkles size={13} />
                    <span>
                      {isWebApp
                        ? isZh ? '让 DSH Agent 拉起试玩' : 'Launch via Agent'
                        : isZh ? '让 DSH Agent 启动联调' : 'Debug via Agent'}
                    </span>
                  </button>
                </div>
              )}

              {previewServer?.error && (
                <div className={styles.bannerError} style={{ fontSize: 11.5 }}>
                  <span>{previewServer.error}</span>
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnGhost} ${styles.btnSm}`}
                    aria-label={isZh ? '关闭提示' : 'Dismiss'}
                    onClick={() => store.clearPreviewServerError()}
                  >
                    ×
                  </button>
                </div>
              )}

              {showServerLogs && previewServer && previewServer.logs.length > 0 && (
                <pre className={styles.monoPre} style={{ maxHeight: 150, overflow: 'auto', fontSize: 11, margin: 0 }}>
                  {previewServer.logs.slice(-40).join('\n')}
                </pre>
              )}

              {runbookCommands.length > 0 && (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                  {runbookCommands.map(cmd => (
                    <div key={cmd.kind} className={styles.deliveryCmdRow}>
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 2, minWidth: 0, flex: 1 }}>
                        <span style={{ fontSize: 11, fontWeight: 600, color: 'var(--fw-text-muted)' }}>{cmd.label}</span>
                        <code className={styles.deliveryCmdCode} title={cmd.command}>
                          {cmd.displayCommand || cmd.rawCommand || cmd.command}
                        </code>
                      </div>
                      <button
                        type="button"
                        className={`${styles.btn} ${styles.btnSm}`}
                        data-testid={`copy-runbook-${cmd.kind}`}
                        title={isZh ? `复制完整命令：${cmd.command}` : `Copy: ${cmd.command}`}
                        onClick={() => copyText(`cmd-${cmd.kind}`, cmd.command)}
                      >
                        {copiedKey === `cmd-${cmd.kind}` ? <IconCheck size={13} /> : <IconCopy size={13} />}
                        <span>{copiedKey === `cmd-${cmd.kind}` ? (isZh ? '已复制' : 'Copied') : (isZh ? '复制命令' : 'Copy')}</span>
                      </button>
                    </div>
                  ))}
                </div>
              )}

              {/* Verification Receipt & Compact Screenshot Chips (never overflow!) */}
              {handoff?.verification && (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', fontSize: 11.5, color: 'var(--fw-text-muted)' }}>
                    <span>
                      {isZh
                        ? `需求覆盖：${handoff.verification.requirementsTotal} 项 · 里程碑：${handoff.verification.milestonesPassed}/${handoff.verification.milestonesTotal} 通过`
                        : `Requirements: ${handoff.verification.requirementsTotal} · Milestones: ${handoff.verification.milestonesPassed}/${handoff.verification.milestonesTotal}`}
                    </span>
                    <span className={`${styles.pill} ${handoff.verification.tier3Status === 'passed' ? styles.pillSuccess : ''}`}>
                      Tier 3: {handoff.verification.tier3Status}
                    </span>
                  </div>
                  {screenshots.length > 0 && (
                    <div className={styles.deliveryScreenshotGrid}>
                      {screenshots.slice(0, 6).map((shot, idx) => (
                        <button
                          key={shot}
                          type="button"
                          className={styles.artifactLinkChip}
                          title={shot}
                          onClick={() =>
                            void store.openArtifactPreview(shot, {
                              title: formatScreenshotLabel(shot, idx, isZh),
                            })
                          }
                        >
                          <IconImage size={13} />
                          <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
                            {formatScreenshotLabel(shot, idx, isZh)}
                          </span>
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              )}
            </div>
          )}

          {/* FULL MODE · Section 2: Code Review & Follow-Up */}
          <div className={styles.card} style={{ gap: 10 }}>
            <div className={styles.cardHeader}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                <span className={styles.pill}>{showRunbookSection ? '2' : '1'}</span>
                <strong style={{ fontSize: 13 }}>
                  {isMergedArchive
                    ? isZh ? '本次已合并交付变更' : 'Delivered Changes (Merged)'
                    : isZh ? '审阅代码变更（Code Review）' : 'Review Code Changes'}
                </strong>
              </div>
            </div>
            <div className={styles.deliveryActionRow}>
              <button
                type="button"
                className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                data-testid="delivery-open-git-diff"
                onClick={() => store.openRightSidebarTab('git')}
              >
                <IconGitCompare size={13} />
                <span>
                  {isMergedArchive
                    ? isZh
                      ? `查看本次变更${handoff ? ` (${handoff.filesChanged} 文件 · +${handoff.insertions}/-${handoff.deletions})` : ''}`
                      : `View Delivered Changes${handoff ? ` (${handoff.filesChanged} files)` : ''}`
                    : isZh
                      ? `审阅分支变更${handoff ? ` (${handoff.filesChanged} 文件 · +${handoff.insertions}/-${handoff.deletions})` : ''}`
                      : `Review Branch Diff${handoff ? ` (${handoff.filesChanged} files)` : ''}`}
                </span>
              </button>
              <button
                type="button"
                className={`${styles.btn} ${styles.btnSm}`}
                data-testid="delivery-open-files-tree"
                onClick={() => store.openRightSidebarTab('files')}
              >
                <IconFolder size={13} />
                <span>
                  {handoff?.isWorktree
                    ? isZh ? '浏览 Worktree 文件' : 'Browse Worktree Files'
                    : isZh ? '浏览主仓文件' : 'Browse Repo Files'}
                </span>
              </button>
              {onFocusFollowUpInput && (
                <button
                  type="button"
                  className={`${styles.btn} ${styles.btnSm}`}
                  data-testid="delivery-request-tweaks-btn"
                  onClick={onFocusFollowUpInput}
                >
                  <IconMessageSquare size={13} />
                  <span>{isZh ? '提修改意见继续迭代' : 'Request Tweaks'}</span>
                </button>
              )}
            </div>
          </div>

          {/* FULL MODE · Section 3: Dual-Track Human-Triggered Delivery Actions */}
          <div className={styles.card} style={{ gap: 10 }} data-testid="delivery-actions-card">
            <div className={styles.cardHeader}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                <span className={styles.pill}>{showRunbookSection ? '3' : '2'}</span>
                <strong style={{ fontSize: 13 }}>
                  {alreadyMerged && !handoff?.isWorktree && !hasOrigin
                    ? isZh ? '交付已归档' : 'Delivery Archived'
                    : isZh ? '确认无误后触发交付' : 'Trigger Delivery'}
                </strong>
              </div>
              <button
                type="button"
                className={`${styles.btn} ${styles.btnSm}`}
                data-testid="delivery-open-agent-handoff"
                disabled={snap.busyAction !== null}
                onClick={() =>
                  openHandoffModal(
                    alreadyMerged && !handoff?.isWorktree && !hasOrigin
                      ? 'custom'
                      : handoff?.localMerge?.conflictDetected
                        ? 'merge-local'
                        : hasOrigin
                          ? 'push-pr'
                          : 'merge-local',
                  )
                }
              >
                <IconSparkles size={13} />
                <span>
                  {alreadyMerged && !handoff?.isWorktree && !hasOrigin
                    ? isZh ? '交给 DSH Agent 后续处理' : 'Follow Up with DSH Agent'
                    : isZh ? '交给 DSH Agent 自动交付' : 'Hand off to DSH Agent'}
                </span>
              </button>
            </div>

            {renderDeterministicActions()}

            {/* Pull Request list when GitHub mode */}
            {isGithub && pulls.length > 0 && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 4 }}>
                {pulls.map(pr => (
                  <div key={pr.number} className={styles.findingItem}>
                    <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                        <strong>#{pr.number} {pr.title ?? ''}</strong>
                        {pr.draft && <span className={styles.pill}>Draft</span>}
                        <span className={`${styles.pill} ${pr.state === 'OPEN' ? styles.pillSuccess : ''}`}>
                          {pr.state ?? 'OPEN'}
                        </span>
                      </div>
                      <div style={{ display: 'flex', gap: 6 }}>
                        {pr.url && (
                          <button type="button" className={`${styles.btn} ${styles.btnSm}`} onClick={() => void store.openExternalUrl(pr.url!)}>
                            <IconExternalLink size={12} />
                            <span>GitHub</span>
                          </button>
                        )}
                        {pr.state !== 'MERGED' && (
                          <button
                            type="button"
                            className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                            disabled={snap.busyAction !== null}
                            onClick={() => setConfirmAction({ kind: 'merge-pr', number: pr.number })}
                          >
                            {t('delivery.mergePr', { num: pr.number })}
                          </button>
                        )}
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            )}

            {/* Fallback prompt card when sessionController is absent */}
            {snap.deliveryHandoffFallbackPrompt && (
              <div className={styles.blockedBanner} data-testid="delivery-handoff-fallback">
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                  <strong style={{ fontSize: 12 }}>
                    {isZh ? '当前环境未挂载 DSH 会话控制器，可一键复制交接指令：' : 'DSH sessionController unavailable — copy handoff prompt:'}
                  </strong>
                  <div style={{ display: 'flex', gap: 6 }}>
                    <button
                      type="button"
                      className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                      onClick={() => copyText('fallback', snap.deliveryHandoffFallbackPrompt!)}
                    >
                      {copiedKey === 'fallback' ? <IconCheck size={13} /> : <IconCopy size={13} />}
                      <span>{copiedKey === 'fallback' ? (isZh ? '已复制' : 'Copied') : (isZh ? '复制交接指令' : 'Copy prompt')}</span>
                    </button>
                    <button type="button" className={`${styles.btn} ${styles.btnSm}`} onClick={() => store.clearDeliveryHandoffFallback()}>
                      {isZh ? '关闭' : 'Dismiss'}
                    </button>
                  </div>
                </div>
                <pre className={styles.monoPre} style={{ maxHeight: 160, overflow: 'auto', fontSize: 11 }}>
                  {snap.deliveryHandoffFallbackPrompt}
                </pre>
              </div>
            )}
          </div>
        </>
      )}

      {/* Stage 4 First-Class Delivery Handoff Session Nodes */}
      {handoffSessions.length > 0 && (
        <div className={styles.card} style={{ gap: 8 }} data-testid="delivery-handoff-sessions">
          <strong style={{ fontSize: 12.5 }}>
            {isZh ? `交付会话节点（${handoffSessions.length}）` : `Delivery Handoff Sessions (${handoffSessions.length})`}
          </strong>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            {handoffSessions.map(hs => (
              <div
                key={hs['session-id']}
                data-testid={`delivery-handoff-node-${hs['session-id']}`}
                className={styles.findingItem}
                style={{ flexDirection: 'row', justifyContent: 'space-between', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}
              >
                <div style={{ display: 'flex', flexDirection: 'column', gap: 3, minWidth: 0, flex: 1 }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                    <span className={`${styles.statusDot} ${styles.statusDotSuccess}`} />
                    <strong style={{ fontSize: 12.5 }}>{hs.title}</strong>
                    {hs.model && (
                      <span className={styles.pill}>
                        {hs.model}{hs['reasoning-effort'] ? ` · ${hs['reasoning-effort']}` : ''}
                      </span>
                    )}
                    {hs['agent-preset'] && <span className={styles.pill}>Preset: {hs['agent-preset']}</span>}
                    {hs['agent-team'] && <span className={styles.pill}>Team</span>}
                  </div>
                  <div style={{ fontSize: 11, color: 'var(--fw-text-subtle)' }}>
                    {hs['created-at']?.slice(0, 19).replace('T', ' ')} · {isZh ? '权限' : 'Perm'}: {hs['permission-mode'] || 'default'}
                  </div>
                </div>
                <button
                  type="button"
                  className={`${styles.btn} ${styles.btnSm}`}
                  onClick={() => openDshSession(hs['session-id'])}
                >
                  <span>{isZh ? '打开会话' : 'Open Session'}</span>
                  <IconExternalLink size={12} />
                </button>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Deterministic Write Confirmation Modal */}
      {confirmAction && (
        <div className={styles.modalBackdrop} role="dialog" aria-modal="true" data-testid="delivery-confirm-modal">
          <div className={styles.modal} style={{ width: 460 }}>
            <h3 className={styles.cardTitle}>
              {confirmAction.kind === 'merge-local'
                ? isZh ? `确认合并到本地 ${baseBranch}` : `Confirm Local Merge to ${baseBranch}`
                : confirmAction.kind === 'cleanup-worktree'
                  ? isZh ? '确认清理临时 Worktree' : 'Confirm Worktree Cleanup'
                  : confirmAction.kind === 'push'
                    ? isZh ? '确认推送分支到远端' : 'Confirm Branch Push'
                    : confirmAction.kind === 'create-pr'
                      ? confirmAction.draft ? t('delivery.createDraftPr') : t('delivery.createPr')
                      : t('delivery.mergePr', { num: confirmAction.number })}
            </h3>
            <div style={{ color: 'var(--fw-text-muted)', fontSize: 12.5, lineHeight: 1.6 }}>
              {confirmAction.kind === 'merge-local' && (
                <>
                  {isZh
                    ? `将把分支 \`${localBranch}\` (${delivery?.head?.slice(0, 10) || 'HEAD'}) 以 ${confirmAction.strategy} 方式合并到主仓 \`${workspaceCwd}\` 的 \`${baseBranch}\` 分支。`
                    : `Merge \`${localBranch}\` into \`${baseBranch}\` using ${confirmAction.strategy}.`}
                </>
              )}
              {confirmAction.kind === 'cleanup-worktree' && (
                <>
                  {isZh
                    ? `将先自动把完整任务台账（含 .traces、截图、视觉原型、state.json）原子迁移到 \`${handoff?.worktreeCleanup?.ledgerTargetDir || workspaceCwd}\` 并更新运行索引，确认无误后再删除临时 Worktree \`${cwd}\` 与分支 \`${localBranch}\`。`
                    : `Task ledger will be migrated to \`${handoff?.worktreeCleanup?.ledgerTargetDir || workspaceCwd}\` before removing worktree \`${cwd}\`.`}
                </>
              )}
              {confirmAction.kind === 'push' && (
                <>
                  {isZh
                    ? `将把已验提交 \`${delivery?.head?.slice(0, 10) || 'HEAD'}\` 推送至远端分支 \`${localBranch}\`（禁用隐式 tags/mirror/submodules）。`
                    : `Push verified commit \`${delivery?.head?.slice(0, 10) || 'HEAD'}\` to origin/\`${localBranch}\`.`}
                </>
              )}
              {confirmAction.kind === 'create-pr' && t('delivery.confirmCreate')}
              {confirmAction.kind === 'merge-pr' &&
                t('delivery.confirmMerge', { num: confirmAction.number, sha: (delivery?.head ?? 'HEAD').slice(0, 10) })}
            </div>
            {tier3Blocked && (
              <label
                style={{
                  display: 'flex',
                  alignItems: 'flex-start',
                  gap: 8,
                  padding: '8px 10px',
                  borderRadius: 8,
                  background: 'var(--fw-warn-bg, rgba(245, 158, 11, 0.1))',
                  border: '1px solid var(--fw-border)',
                  fontSize: 12,
                  lineHeight: 1.5,
                  cursor: 'pointer',
                }}
              >
                <input
                  type="checkbox"
                  data-testid="delivery-accept-skipped-tier3"
                  checked={acceptSkippedTier3}
                  onChange={e => setAcceptSkippedTier3(e.target.checked)}
                  style={{ marginTop: 3 }}
                />
                <span>
                  {isZh
                    ? '我已完成人工实机验收，确认跳过未执行的 Tier 3 系统终验并继续交付（将写入人工审计记录）。'
                    : 'I have manually verified this build and confirm skipping Tier 3 final acceptance (audited in state).'}
                </span>
              </label>
            )}
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button
                type="button"
                className={styles.btn}
                onClick={() => {
                  setConfirmAction(null);
                  setAcceptSkippedTier3(false);
                }}
              >
                {t('design.cancel')}
              </button>
              <button
                type="button"
                className={`${styles.btn} ${styles.btnPrimary}`}
                data-testid="delivery-confirm-submit"
                disabled={snap.busyAction !== null || (tier3Blocked && !acceptSkippedTier3)}
                onClick={async () => {
                  const act = confirmAction;
                  const skipTier3 = tier3Blocked && acceptSkippedTier3;
                  setConfirmAction(null);
                  setAcceptSkippedTier3(false);
                  if (act.kind === 'merge-local') {
                    await store.mergeLocalDelivery(act.strategy, { acceptSkippedTier3: skipTier3 });
                  } else if (act.kind === 'cleanup-worktree') {
                    await store.cleanupDeliveryWorktree({ acceptSkippedTier3: skipTier3 });
                  } else if (act.kind === 'push') {
                    await store.pushDeliveryBranch({ acceptSkippedTier3: skipTier3 });
                  } else if (act.kind === 'create-pr') {
                    const summaryBody = handoff
                      ? `## Summary\n- Branch: \`${localBranch}\` → \`${baseBranch}\`\n- Changes: ${handoff.aheadCount} commits, ${handoff.filesChanged} files (+${handoff.insertions} / -${handoff.deletions})\n- Requirements: ${handoff.verification.requirementsTotal} · Milestones: ${handoff.verification.milestonesPassed}/${handoff.verification.milestonesTotal} · Tier 3: ${handoff.verification.tier3Status}`
                      : '';
                    await store.createPullRequest(act.draft, { body: summaryBody, acceptSkippedTier3: skipTier3 });
                  } else {
                    await store.mergePullRequest(act.number, { acceptSkippedTier3: skipTier3 });
                  }
                }}
              >
                {t('delivery.confirmBtn')}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* DSH Agent Handoff Launch Modal */}
      {handoffModalOpen && (
        <div className={styles.modalBackdrop} role="dialog" aria-modal="true" data-testid="delivery-handoff-modal">
          <div className={styles.modal} style={{ width: 520, gap: 12 }}>
            <h3 className={styles.cardTitle} style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
              <IconSparkles size={15} />
              <span>{isZh ? '在 DSH 会话中交给 Agent 自动交付' : 'Launch DSH Agent Delivery Session'}</span>
            </h3>
            <div style={{ fontSize: 12, color: 'var(--fw-text-muted)', lineHeight: 1.5 }}>
              {isZh
                ? `会话将归属在原主仓工作区（保持左侧工作区列表干净），确认后立即发出结构化交接指令开跑并自动跳转对话页。`
                : `Session joins the main repository workspace (keeping left sidebar clean) and immediately runs the handoff prompt.`}
            </div>

            {handoffError && (
              <div className={styles.bannerError} style={{ fontSize: 12 }}>
                {handoffError}
              </div>
            )}

            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              <label style={{ fontSize: 12, fontWeight: 600 }}>{isZh ? '交付意图' : 'Delivery Intent'}</label>
              <div className={styles.segmented} style={{ flexWrap: 'wrap' }}>
                {(
                  [
                    ['preview', isWebApp ? (isZh ? '拉起本地试玩' : 'Local Preview') : isService ? (isZh ? '启动服务联调' : 'Launch Service') : (isZh ? '运行验证与收尾' : 'Verify')],
                    ['merge-local', isZh ? '合并到主分支（含解冲突）' : 'Merge Local'],
                    ['push-pr', isZh ? '推送并建 PR' : 'Push & PR'],
                    ['custom', isZh ? '自定义收尾' : 'Custom'],
                  ] as const
                ).map(([id, label]) => (
                  <button
                    key={id}
                    type="button"
                    data-testid={`handoff-intent-${id}`}
                    className={`${styles.segmentedBtn} ${handoffIntent === id ? styles.segmentedBtnActive : ''}`}
                    onClick={() => setHandoffIntent(id)}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>

            <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
              <label style={{ fontSize: 12, fontWeight: 600 }}>
                {isZh ? '补充指令（可选）' : 'Additional Instructions (optional)'}
              </label>
              <textarea
                className={styles.textarea}
                rows={3}
                value={handoffCustom}
                onChange={e => setHandoffCustom(e.target.value)}
                placeholder={isZh ? '例如：合并后顺便更新一下 README 启动说明…' : 'Optional extra guidance…'}
              />
            </div>

            {/* Compact Runtime Parameters Summary + Expandable Override */}
            <div
              style={{
                padding: '8px 10px',
                borderRadius: 8,
                background: 'var(--fw-bg-subtle)',
                border: '1px solid var(--fw-border)',
                display: 'flex',
                flexDirection: 'column',
                gap: 8,
              }}
            >
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 11.5, gap: 8, flexWrap: 'wrap' }}>
                <span style={{ color: 'var(--fw-text-muted)' }}>
                  {isZh ? '会话参数' : 'Session'}: <code>{hoModel === 'auto' ? 'DSH 默认' : `${hoModel} · ${hoEffort}`}</code> · Preset <code>{hoPreset}</code> · {isZh ? '权限' : 'Perm'} <code>{hoPerm}</code> · Team <code>{hoTeam ? 'ON' : 'OFF'}</code>
                </span>
                <button type="button" className={styles.linkBtn} onClick={() => setShowAdvancedHandoff(v => !v)}>
                  {showAdvancedHandoff ? (isZh ? '收起参数' : 'Hide') : (isZh ? '临时调整' : 'Customize')}
                </button>
              </div>

              {showAdvancedHandoff && (
                <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8, fontSize: 12 }}>
                  <label style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
                    <span>{isZh ? '模型' : 'Model'}</span>
                    <select
                      className={styles.select}
                      value={hoModel === 'auto' ? 'auto' : `${hoProvider}/${hoModel}`}
                      onChange={e => {
                        const v = e.target.value;
                        if (v === 'auto') {
                          setHoProvider('auto');
                          setHoModel('auto');
                        } else {
                          const [p, m] = v.split('/');
                          setHoProvider(p);
                          setHoModel(m);
                        }
                      }}
                    >
                      <option value="chatgpt/gpt-6.2-sol">GPT-6.2 Sol (ChatGPT · 推荐主力)</option>
                      <option value="chatgpt/gpt-6.2-astra">GPT-6.2 Astra (ChatGPT · 复杂冲突攻坚)</option>
                      <option value="auto">{isZh ? '跟随 DSH 默认模型' : 'Follow DSH Default'}</option>
                      {runtimeModelGroups.map(g =>
                        g.models.map(m => {
                          const val = `${g.id}/${m.id}`;
                          if (val === 'chatgpt/gpt-6.2-sol' || val === 'chatgpt/gpt-6.2-astra') return null;
                          return (
                            <option key={val} value={val}>
                              {m.name || m.id} ({g.name || g.id})
                            </option>
                          );
                        }),
                      )}
                    </select>
                  </label>
                  <label style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
                    <span>{isZh ? '思考等级' : 'Reasoning Effort'}</span>
                    <select className={styles.select} value={hoEffort} onChange={e => setHoEffort(e.target.value)}>
                      <option value="high">high（推荐）</option>
                      <option value="medium">medium（快速试玩）</option>
                      <option value="low">low</option>
                      <option value="xhigh">xhigh</option>
                      <option value="auto">{isZh ? '跟随默认' : 'auto'}</option>
                    </select>
                  </label>
                  <label style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
                    <span>Agent Preset</span>
                    <select className={styles.select} value={hoPreset} onChange={e => setHoPreset(e.target.value)}>
                      <option value="heavy">heavy（重活 · PTC + LCU + Codex）</option>
                      <option value="daily">daily（日常）</option>
                      <option value="auto">{isZh ? '跟随 DSH 默认 Preset' : 'Follow DSH Default'}</option>
                      {runtimePresets
                        .filter(p => p.id && !['heavy', 'daily'].includes(p.id))
                        .map(p => (
                          <option key={p.id} value={p.id}>
                            {p.name ? `${p.name} (${p.id})` : p.id}
                          </option>
                        ))}
                    </select>
                  </label>
                  <label style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
                    <span>{isZh ? '权限模式' : 'Permission Mode'}</span>
                    <select className={styles.select} value={hoPerm} onChange={e => setHoPerm(e.target.value)}>
                      <option value="default">{isZh ? '跟随 DSH 默认（免审批直跑）' : 'Follow DSH Default'}</option>
                      <option value="workspace-write">{isZh ? '工作区 + Worktree 可写 (ask)' : 'Workspace + Worktree Write'}</option>
                      <option value="danger-full-access">{isZh ? '完全访问 (无沙箱)' : 'Full Access'}</option>
                      <option value="read-only">{isZh ? '只读审阅' : 'Read Only'}</option>
                    </select>
                  </label>
                  <label style={{ display: 'flex', alignItems: 'center', gap: 6, gridColumn: '1 / -1', cursor: 'pointer' }}>
                    <input type="checkbox" checked={hoTeam} onChange={e => setHoTeam(e.target.checked)} />
                    <span>{isZh ? '开启智能体团队（Agent Team · 默认关闭以防 Git 索引竞争）' : 'Enable Agent Team (off by default)'}</span>
                  </label>
                </div>
              )}
            </div>

            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button type="button" className={styles.btn} disabled={handoffSubmitting} onClick={() => setHandoffModalOpen(false)}>
                {t('design.cancel')}
              </button>
              <button
                type="button"
                className={`${styles.btn} ${styles.btnPrimary}`}
                data-testid="delivery-handoff-launch-submit"
                disabled={handoffSubmitting || snap.busyAction !== null}
                onClick={() => void handleLaunchHandoff()}
              >
                {handoffSubmitting
                  ? isZh ? '正在创建会话…' : 'Launching…'
                  : isZh ? '确认并立即启动交付会话' : 'Launch Delivery Session'}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
