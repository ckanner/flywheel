import type {
  DesignCandidateRevision,
  PacketNode,
  PlanningPartialDraft,
  PlanningState,
  TaskState,
} from './types.ts';
import type { ResolvedPlanningView } from './planning.ts';
import type { ResolvedRetryTarget } from './workflowTimeline.ts';

export type UIPrototypeStageStatus =
  | 'pending'
  | 'running'
  | 'awaiting-approval'
  | 'approved'
  | 'skipped'
  | 'paused';

export type Tier3StageStatus = 'pending' | 'running' | 'passed' | 'failed' | 'skipped';

export interface NextStagePreview {
  id: 'ui-prototype' | 'milestone';
  label: string;
  detail: string;
  ctaLabel: string;
  approveCtaLabel: string;
  milestoneId?: string;
}

export interface PipelineRoadmap {
  willRunUIPrototype: boolean;
  uiPrototypeStatus: UIPrototypeStageStatus;
  uiPrototypePlannedDesc: string;
  willRunTier3: boolean;
  tier3Status: Tier3StageStatus;
  nextStageAfterDesign: NextStagePreview;
  firstMilestoneId: string;
  milestoneCount: number;
  requirementCount: number;
}

export type StageGateKind =
  | 'partial-draft'
  | 'design-approval'
  | 'design-approved-ready'
  | 'prototype-approval'
  | 'planning-blocked'
  | 'execution-paused'
  | 'completed';

export interface ResolvedPartialDraftMeta {
  completedSide: string;
  failedSide: string;
  primaryModel: string;
  secondaryModel: string;
  failureCode: string;
  failureError: string;
  isQuotaError: boolean;
}

export interface StageGateModel {
  kind: StageGateKind;
  tone: 'ok' | 'warn' | 'danger';
  badge: string;
  title: string;
  summary: string;
  deliverables: string[];
  nextStepLabel: string;
  nextStepDetail: string;
  primaryCtaLabel: string;
  secondaryCtaLabel?: string;
  supportsInlineFeedback: boolean;
  feedbackPlaceholder?: string;
  feedbackSubmitLabel?: string;
  designRevision?: number;
  partialMeta?: ResolvedPartialDraftMeta;
  isQuotaError?: boolean;
  attentionText?: string;
}

export function isQuotaLikeError(code?: string | null, message?: string | null): boolean {
  const c = (code ?? '').toUpperCase();
  if (c === 'QUOTA' || c === 'RATE_LIMIT') return true;
  const text = (message ?? '').toLowerCase();
  return /5-hour limit|weekly limit|usage limit|hit your .*limit|out of extra usage|spending cap|quota|429|rate.?limit/.test(text);
}

function readFinalAcceptanceState(state?: TaskState | null): Record<string, unknown> | null {
  if (!state || typeof state !== 'object') return null;
  const raw = (state as Record<string, unknown>)['final-acceptance'];
  if (raw && typeof raw === 'object' && !Array.isArray(raw)) {
    return raw as Record<string, unknown>;
  }
  return null;
}

export function resolvePipelineRoadmap(opts: {
  state?: TaskState | null;
  planning?: PlanningState | null;
  resolvedPlanning?: ResolvedPlanningView | null;
  running: boolean;
  isZh: boolean;
}): PipelineRoadmap {
  const { state, planning, resolvedPlanning, running, isZh } = opts;
  const proto = planning?.['ui-prototype'] ?? null;
  const protoMode = (
    planning?.clarification?.['ui-prototype-mode'] ||
    planning?.brief?.['ui-prototype-mode'] ||
    'auto'
  ).toLowerCase();
  const isFrontendUI = Boolean(planning?.clarification?.['is-frontend-ui']);
  const phase = (resolvedPlanning?.phase ?? planning?.phase ?? '').toLowerCase();

  const willRunUIPrototype = Boolean(
    proto ||
      phase === 'prototyping' ||
      phase === 'awaiting-prototype-approval' ||
      protoMode === 'always' ||
      (protoMode !== 'off' && isFrontendUI),
  );

  let uiPrototypeStatus: UIPrototypeStageStatus = 'pending';
  if (proto?.status === 'approved') {
    uiPrototypeStatus = 'approved';
  } else if (proto?.status === 'awaiting-approval' || phase === 'awaiting-prototype-approval') {
    uiPrototypeStatus = 'awaiting-approval';
  } else if (proto?.status === 'skipped') {
    uiPrototypeStatus = 'skipped';
  } else if (phase === 'prototyping') {
    uiPrototypeStatus = running ? 'running' : 'paused';
  }

  const uiPrototypePlannedDesc = isZh
    ? '架构方案定稿后，将先生成离线可交互 HTML/CSS/SVG 视觉原型并暂停供你预览拍板，批准后再拆解里程碑并开始编码。'
    : 'After architecture design is finalized, an interactive HTML/CSS/SVG visual prototype will be generated for your approval before milestone coding.';

  const designMilestones = Array.isArray(resolvedPlanning?.design?.milestones)
    ? resolvedPlanning!.design!.milestones!
    : [];
  const designReqs = Array.isArray(resolvedPlanning?.design?.requirements)
    ? resolvedPlanning!.design!.requirements!
    : [];
  const firstMilestoneId = designMilestones[0]?.id || 'M-01';
  const firstMilestoneTitle = designMilestones[0]?.title ? ` · ${designMilestones[0]!.title}` : '';

  const needsProtoNext =
    willRunUIPrototype && uiPrototypeStatus !== 'approved' && uiPrototypeStatus !== 'skipped';

  const nextStageAfterDesign: NextStagePreview = needsProtoNext
    ? {
        id: 'ui-prototype',
        label: isZh ? '阶段 1.5 · UI/UX 交互与视觉原型' : 'Stage 1.5 · UI/UX Visual Prototype',
        detail: isZh
          ? '先生成可交互前端视觉原型，完成后会暂停供你在线预览、提视觉修改意见或直接拍板，再进入里程碑编码。'
          : 'Generates an interactive frontend prototype and pauses for your visual review before milestone implementation.',
        ctaLabel: isZh ? '启动阶段 1.5 · 生成 UI 原型' : 'Start Stage 1.5 · UI Prototype',
        approveCtaLabel: isZh ? '批准方案并生成 UI 原型' : 'Approve & Generate UI Prototype',
      }
    : {
        id: 'milestone',
        milestoneId: firstMilestoneId,
        label: isZh
          ? `阶段 2 · 里程碑拆包与实施 (${firstMilestoneId}${firstMilestoneTitle})`
          : `Stage 2 · Milestone Implementation (${firstMilestoneId}${firstMilestoneTitle})`,
        detail: isZh
          ? `基于已批准的最终方案拆解 ${firstMilestoneId} 任务包，依次执行编码、独立审查与实测验收。`
          : `Refines ${firstMilestoneId} task packets from the approved design and starts execution & verification.`,
        ctaLabel: isZh ? `启动 ${firstMilestoneId} 实施与编码` : `Start ${firstMilestoneId} Implementation`,
        approveCtaLabel: isZh ? `批准方案并启动 ${firstMilestoneId}` : `Approve & Start ${firstMilestoneId}`,
      };

  const finalAcc = readFinalAcceptanceState(state);
  const constraintsText = (planning?.brief?.constraints ?? []).join(' ');
  const designDoc = resolvedPlanning?.design?.document ?? '';
  const willRunTier3 = Boolean(
    finalAcc ||
      /tier\s*3|system-journeys|live-acceptance/i.test(constraintsText) ||
      /system-journeys|live-acceptance/i.test(designDoc),
  );
  let tier3Status: Tier3StageStatus = 'pending';
  const controlStage = String((state as Record<string, unknown> | null)?.control && typeof (state as Record<string, unknown>).control === 'object'
    ? ((state as Record<string, unknown>).control as Record<string, unknown>).stage ?? ''
    : '').toLowerCase();
  if (finalAcc) {
    const fStatus = String(finalAcc.status ?? '').toLowerCase();
    if (fStatus === 'passed' || fStatus === 'pass' || finalAcc.passed === true) {
      tier3Status = 'passed';
    } else if (fStatus === 'failed' || fStatus === 'fail' || fStatus === 'escalated') {
      tier3Status = 'failed';
    } else if (running || fStatus === 'in-progress' || fStatus === 'running') {
      tier3Status = 'running';
    }
  } else if (running && controlStage === 'final') {
    tier3Status = 'running';
  } else if ((state?.status ?? '').toLowerCase() === 'completed') {
    // Never fabricate a green Tier 3 pass when final-acceptance has no record.
    tier3Status = 'skipped';
  }

  return {
    willRunUIPrototype,
    uiPrototypeStatus,
    uiPrototypePlannedDesc,
    willRunTier3,
    tier3Status,
    nextStageAfterDesign,
    firstMilestoneId,
    milestoneCount: designMilestones.length,
    requirementCount: designReqs.length,
  };
}

export function resolvePartialDraftMeta(
  planning?: PlanningState | null,
  latestCandidate?: DesignCandidateRevision | null,
): ResolvedPartialDraftMeta | null {
  const fromState: PlanningPartialDraft | null = planning?.['partial-draft'] ?? null;
  if (fromState && fromState['completed-side']) {
    const failureCode = fromState['failure-code'] ?? '';
    const failureError = fromState['failure-error'] ?? '';
    return {
      completedSide: fromState['completed-side'],
      failedSide: fromState['failed-side'] || (fromState['completed-side'] === 'primary' ? 'secondary' : 'primary'),
      primaryModel: fromState['primary-model'] ?? latestCandidate?.meta?.primary?.model ?? '',
      secondaryModel: fromState['secondary-model'] ?? latestCandidate?.meta?.secondary?.model ?? '',
      failureCode,
      failureError,
      isQuotaError: isQuotaLikeError(failureCode, failureError),
    };
  }
  const meta = latestCandidate?.meta;
  if (meta?.partial) {
    const completedSide = String(meta.completedSide || 'primary');
    const failedSide = String(meta.failedSide || (completedSide === 'primary' ? 'secondary' : 'primary'));
    const failureCode = String(meta.failureCode || '');
    const failureError = String(meta.failureError || '');
    return {
      completedSide,
      failedSide,
      primaryModel: meta.primary?.model || meta.primaryModel || '',
      secondaryModel: meta.secondary?.model || meta.secondaryModel || '',
      failureCode,
      failureError,
      isQuotaError: isQuotaLikeError(failureCode, failureError),
    };
  }
  return null;
}

export function resolveStageGate(opts: {
  state?: TaskState | null;
  planning?: PlanningState | null;
  resolvedPlanning?: ResolvedPlanningView | null;
  latestCandidate?: DesignCandidateRevision | null;
  running: boolean;
  packets: PacketNode[];
  retryTarget: ResolvedRetryTarget;
  isZh: boolean;
}): StageGateModel | null {
  const { state, planning, resolvedPlanning, latestCandidate, running, packets, retryTarget, isZh } = opts;
  const roadmap = resolvePipelineRoadmap({ state, planning, resolvedPlanning, running, isZh });
  const status = (state?.status ?? '').toLowerCase();
  const phase = (resolvedPlanning?.phase ?? planning?.phase ?? '').toLowerCase();

  // G9: Completed
  if (!running && (status === 'completed' || status === 'done')) {
    const completedPkts = packets.filter(p => (p.status ?? '').toLowerCase() === 'completed').length;
    return {
      kind: 'completed',
      tone: 'ok',
      badge: isZh ? '✅ 任务已全部完成' : '✅ Task Completed',
      title: isZh ? '所有里程碑与验收门禁均已通过' : 'All milestones and acceptance gates passed',
      summary: isZh
        ? `已完成 ${completedPkts}/${packets.length || completedPkts} 个任务包交付，可打开交付面板查看提交清单、测试与实机验收证据。`
        : `Delivered ${completedPkts}/${packets.length || completedPkts} packets. Open Delivery to inspect commits and verification evidence.`,
      deliverables: [],
      nextStepLabel: isZh ? '交付就绪' : 'Ready for Delivery',
      nextStepDetail: isZh ? '可在交付面板查看变更摘要、分支与验收产物。' : 'Inspect diff, branch, and verification artifacts in Delivery.',
      primaryCtaLabel: isZh ? '查看交付与验收证据' : 'Open Delivery & Evidence',
      supportsInlineFeedback: false,
    };
  }

  if (running) return null;

  // G2: Dual-Draft Partial Completion (Single source of truth from state.planning['partial-draft'], with meta fallback)
  const partialMeta = resolvePartialDraftMeta(planning, latestCandidate);
  if (
    resolvedPlanning &&
    !resolvedPlanning.isApproved &&
    !resolvedPlanning.design &&
    (phase === 'awaiting-input' || resolvedPlanning.isBlocked) &&
    partialMeta
  ) {
    return {
      kind: 'partial-draft',
      tone: 'warn',
      badge: partialMeta.isQuotaError
        ? (isZh ? '双稿部分完成 · 另一侧触发配额限额' : 'Partial Dual-Draft · Quota Limit')
        : (isZh ? '双稿部分完成 · 待决策' : 'Partial Dual-Draft · Action Needed'),
      title: isZh
        ? '一侧草稿已高质量完稿，另一侧失败——引擎不会静默降级，由你决定下一步'
        : 'One draft succeeded while the other failed — choose how to proceed',
      summary: partialMeta.failureError || resolvedPlanning.reason || '',
      deliverables: [],
      nextStepLabel: isZh ? '推荐选择：仅用已完成单稿进入独立审查' : 'Recommended: Proceed to Independent Review with Completed Draft',
      nextStepDetail: isZh
        ? '零额外草稿消耗，立即采纳已落盘草稿进入独立 Design Review；或等待限额恢复后重试完整双稿。'
        : 'Adopts the persisted draft immediately for independent review with zero extra draft tokens, or retry full dual-draft later.',
      primaryCtaLabel: isZh ? '仅用已完成单稿继续审查' : 'Proceed with Completed Draft',
      secondaryCtaLabel: isZh ? '重试完整双稿' : 'Retry Full Dual-Draft',
      supportsInlineFeedback: false,
      partialMeta,
      isQuotaError: partialMeta.isQuotaError,
      attentionText: isZh
        ? '双稿一侧已完稿、另一侧失败：请选择「仅用已完成单稿继续审查」或「重试完整双稿」'
        : 'Partial dual-draft ready: proceed with the completed draft or retry full dual-draft.',
    };
  }

  const designRev = resolvedPlanning?.design?.revision;
  const deliverables: string[] = [];
  if (roadmap.requirementCount > 0) {
    deliverables.push(isZh ? `${roadmap.requirementCount} 条需求全映射` : `${roadmap.requirementCount} requirements`);
  }
  if (roadmap.milestoneCount > 0) {
    const msNames = (resolvedPlanning?.design?.milestones ?? []).map(m => m.id).join(' → ');
    deliverables.push(isZh ? `${roadmap.milestoneCount} 个里程碑 (${msNames})` : `${roadmap.milestoneCount} milestones (${msNames})`);
  }
  if (resolvedPlanning?.review?.verdict === 'pass') {
    deliverables.push(isZh ? '独立审查通过 (PASS)' : 'Independent Review PASS');
  }

  // G3: Stage 1 Design Awaiting Human Approval
  if (resolvedPlanning?.needsHumanApproval && designRev) {
    return {
      kind: 'design-approval',
      tone: 'warn',
      badge: isZh ? `阶段 1 终审通过 · 待你审批 (Rev #${designRev})` : `Stage 1 Passed · Approval Needed (Rev #${designRev})`,
      title: isZh
        ? `设计方案 Rev #${designRev} 已完成独立审查，请审阅并决定是否进入下一步`
        : `Design Rev #${designRev} passed independent review — review & confirm next step`,
      summary: resolvedPlanning.review?.summary || resolvedPlanning.reason || (isZh ? '可先查看最终设计稿，或直接在下方输入修改意见退回修订。' : 'Inspect the final design or submit revision feedback below.'),
      deliverables,
      nextStepLabel: roadmap.nextStageAfterDesign.label,
      nextStepDetail: roadmap.nextStageAfterDesign.detail,
      primaryCtaLabel: roadmap.nextStageAfterDesign.approveCtaLabel,
      secondaryCtaLabel: isZh ? '仅批准方案（暂不启动）' : 'Approve Only',
      supportsInlineFeedback: true,
      feedbackPlaceholder: isZh ? '对当前设计方案有修改意见？直接输入并提交，引擎将按你的意见修订设计…' : 'Need changes to this design? Enter feedback to revise…',
      feedbackSubmitLabel: isZh ? '提交意见并修订设计' : 'Submit Feedback & Revise',
      designRevision: designRev,
      attentionText: isZh
        ? `设计方案 Rev #${designRev} 已通过审查，等待你审批后进入「${roadmap.nextStageAfterDesign.label}」`
        : `Design Rev #${designRev} passed review — approve to start ${roadmap.nextStageAfterDesign.label}`,
    };
  }

  // G4: Stage 1 Design Approved & Paused Before Next Stage (e.g., planning-only or approveOnly — OBS-14!)
  const hasActiveExecution = Boolean(planning?.active || packets.length > 0);
  if (
    resolvedPlanning?.isApproved &&
    designRev &&
    !hasActiveExecution &&
    phase !== 'prototyping' &&
    phase !== 'awaiting-prototype-approval'
  ) {
    return {
      kind: 'design-approved-ready',
      tone: 'ok',
      badge: isZh ? `✅ 阶段 1 已通过终审并批准 (Rev #${designRev})` : `✅ Stage 1 Approved (Rev #${designRev})`,
      title: isZh
        ? `最终设计方案 Rev #${designRev} 已定稿，准备进入下一阶段`
        : `Final Design Rev #${designRev} is approved and ready for the next stage`,
      summary:
        resolvedPlanning.review?.summary ||
        (isZh
          ? `设计方案 Rev #${designRev} 已通过独立审查并批准。确认无误后点击下方按钮启动下一阶段，或直接输入补充意见重新修订设计。`
          : `Design Rev #${designRev} passed review and is approved. Start the next stage below or provide revision feedback.`),
      deliverables,
      nextStepLabel: roadmap.nextStageAfterDesign.label,
      nextStepDetail: roadmap.nextStageAfterDesign.detail,
      primaryCtaLabel: roadmap.nextStageAfterDesign.ctaLabel,
      secondaryCtaLabel:
        roadmap.nextStageAfterDesign.id === 'ui-prototype'
          ? (isZh ? `跳过 UI 原型，直接进入 ${roadmap.firstMilestoneId}` : `Skip Prototype & Start ${roadmap.firstMilestoneId}`)
          : undefined,
      supportsInlineFeedback: true,
      feedbackPlaceholder: isZh ? '启动前想调整最终设计方案？输入修改意见，引擎将按你的意见重新修订并复审…' : 'Want to adjust the design before starting? Submit feedback to revise…',
      feedbackSubmitLabel: isZh ? '提交意见并修订设计' : 'Revise Design',
      designRevision: designRev,
      attentionText: isZh
        ? `设计方案 Rev #${designRev} 已通过终审 · 下一步：${roadmap.nextStageAfterDesign.label}`
        : `Design Rev #${designRev} approved · Next: ${roadmap.nextStageAfterDesign.label}`,
    };
  }

  // G5: Stage 1.5 UI Prototype Awaiting Visual Approval
  if (phase === 'awaiting-prototype-approval' || planning?.['ui-prototype']?.status === 'awaiting-approval') {
    const rev = planning?.['ui-prototype']?.revision ?? 1;
    return {
      kind: 'prototype-approval',
      tone: 'warn',
      badge: isZh ? `阶段 1.5 UI 原型已就绪 · 待拍板 (Rev #${rev})` : `Stage 1.5 Prototype Ready (Rev #${rev})`,
      title: isZh
        ? `交互式 UI/UX 视觉原型 Rev #${rev} 已生成，请预览确认或提出视觉调整意见`
        : `Interactive UI/UX Prototype Rev #${rev} is ready for visual approval`,
      summary: planning?.['ui-prototype']?.summary || '',
      deliverables: [],
      nextStepLabel: isZh ? `阶段 2 · ${roadmap.firstMilestoneId} 实施计划拆解与编码` : `Stage 2 · ${roadmap.firstMilestoneId} Planning & Coding`,
      nextStepDetail: isZh
        ? `批准视觉原型后，将自动锁定视觉 Token 并进入 ${roadmap.firstMilestoneId} 任务拆解与实现。`
        : `Approving locks visual tokens and launches ${roadmap.firstMilestoneId} task planning & coding.`,
      primaryCtaLabel: isZh ? `批准视觉原型并开始 ${roadmap.firstMilestoneId}` : `Approve Prototype & Start ${roadmap.firstMilestoneId}`,
      secondaryCtaLabel: isZh ? '跳过原型直接编码' : 'Skip Prototype',
      supportsInlineFeedback: false, // Stage 1.5 card already renders dedicated visual feedback box inline
      attentionText: isZh
        ? `阶段 1.5 UI/UX 交互原型 Rev #${rev} 已就绪，请预览拍板（批准后进入 ${roadmap.firstMilestoneId} 编码）`
        : `Stage 1.5 UI Prototype Rev #${rev} ready for preview & approval`,
    };
  }

  // G6: Planning Blocked / Interrupted Request
  if (resolvedPlanning?.isBlocked || Boolean(retryTarget.cancellableRequestId)) {
    const reasonText = resolvedPlanning?.reason || '';
    const isQuota = isQuotaLikeError('', reasonText);
    return {
      kind: 'planning-blocked',
      tone: 'danger',
      badge: isQuota
        ? (isZh ? '配额限额暂停 (QUOTA)' : 'Quota Limit Paused (QUOTA)')
        : resolvedPlanning?.isBlocked
          ? (isZh ? '规划已阻塞' : 'Planning Blocked')
          : (isZh ? '规划已中断' : 'Planning Interrupted'),
      title: isQuota
        ? (isZh ? '模型订阅额度达到窗口上限，任务已安全保存现场并暂停' : 'Subscription quota window reached — state preserved')
        : resolvedPlanning?.isBlocked
          ? (isZh ? '规划阶段遇到阻塞，需要你确认或补充约束后重试' : 'Planning blocked — confirm or add guidance to retry')
          : (isZh ? `检测到未完成的规划请求 (${retryTarget.cancellableRequestId})` : `Interrupted planning request (${retryTarget.cancellableRequestId})`),
      summary: reasonText,
      deliverables: [],
      nextStepLabel: isZh ? '恢复规划流程' : 'Resume Planning',
      nextStepDetail: isZh ? '可直接重试当前阶段，或在下方补充约束意见后重新规划。' : 'Retry directly or provide additional constraints below.',
      primaryCtaLabel: isZh ? '重新尝试当前阶段' : 'Retry Current Stage',
      supportsInlineFeedback: true,
      feedbackPlaceholder: isZh ? '需要补充约束或调整方向？输入意见并提交后将带意见重新规划…' : 'Add constraints or guidance and submit to replan…',
      feedbackSubmitLabel: isZh ? '附带意见重新规划' : 'Replan with Guidance',
      isQuotaError: isQuota,
    };
  }

  // G7: Execution Mid-Run Paused / Stopped (has active milestone or packets, no open inbox blocker)
  const hasInbox = packets.some(p => (p.status ?? '').toLowerCase() === 'inbox');
  if (hasActiveExecution && !hasInbox && (status === 'paused' || status === 'stopped')) {
    const curMs =
      (state as { 'current-milestone'?: string | null } | null)?.['current-milestone'] ??
      state?.currentMilestone ??
      roadmap.firstMilestoneId;
    const doneCount = packets.filter(p => (p.status ?? '').toLowerCase() === 'completed').length;
    return {
      kind: 'execution-paused',
      tone: 'warn',
      badge: isZh ? '执行已暂停' : 'Execution Paused',
      title: isZh
        ? `当前停在 ${curMs}（已完成 ${doneCount}/${packets.length} 个任务包）`
        : `Paused at ${curMs} (${doneCount}/${packets.length} packets completed)`,
      summary: isZh
        ? '所有已完成进度与会话检查点均已安全保存。点击「继续执行」从断点无缝恢复，或在下方输入框 @指定节点 补充指导。'
        : 'All completed progress and checkpoints are saved. Click Resume to continue, or @mention any node below to guide it.',
      deliverables: [],
      nextStepLabel: isZh ? `继续推进 ${curMs}` : `Resume ${curMs}`,
      nextStepDetail: isZh ? '将从当前未完成任务包继续执行、审查与验收。' : 'Continues executing, reviewing, and verifying remaining packets.',
      primaryCtaLabel: isZh ? '继续执行' : 'Resume Run',
      supportsInlineFeedback: false,
      attentionText: isZh
        ? `任务暂停于 ${curMs}（${doneCount}/${packets.length} 完成）· 点击「继续执行」无缝恢复`
        : `Paused at ${curMs} (${doneCount}/${packets.length}) · Click Resume to continue`,
    };
  }

  return null;
}
