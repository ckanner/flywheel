import { type ClipboardEvent, type DragEvent, useMemo, useRef, useState } from 'react';
import { styles } from 'virtual:flywheel-styles';
import { MainStreamTelemetryDock } from '../components/ComposerTelemetryDock.tsx';
import { HtmlPreviewFrame } from '../components/HtmlPreviewFrame.tsx';
import { TriageCard } from '../components/TriageCard.tsx';
import type { ClientRuntime } from '../context.ts';
import { formatModelBadge, normalizePackets, resolveCandidateLabels, resolvePlanningView } from '../planning.ts';
import { DeliveryHandoffCard } from './DeliveryHandoffCard.tsx';
import { resolvePipelineRoadmap, resolveStageGate } from '../stageGate.ts';
import {
  buildMilestoneTimeline,
  buildPlanningScopeGroups,
  buildVerificationRounds,
  extractMilestoneIdFromPacket,
  formatLocalizedStepStatus,
  formatRetryPlanningLabel,
  groupPacketsIntoWaveLanes,
  isPacketEffectivelyRunning,
  isRemediationPacketId,
  isVerificationGapFindingRecord,
  type PlanScopeGroup,
  resolveRetryPlanningTarget,
  resolveVerificationTraceStatus,
  type SemanticTone,
  type VerificationRoundGroup,
  type WaveLane,
} from '../workflowTimeline.ts';
import { useSmartAutoScroll } from '../scroll.ts';
import type { FlywheelSnapshot, FlywheelStore } from '../store.ts';
import type { PacketNode, TraceSummary, Translate } from '../types.ts';

type NewTaskIntent = 'build' | 'quick' | 'investigate';
interface AttachedImage {
  path: string;
  previewUrl?: string;
}

interface MentionTarget {
  id: string;
  group: 'packets' | 'sessions';
  label: string;
  subtitle: string;
  dotClass: string;
  sessionKey: string;
  traceId?: string | null;
  packetId?: string | null;
  pillText: string;
  searchKey: string;
}

const ROLE_LABELS_ZH: Record<string, string> = {
  clarify: 'Stage 0 需求澄清',
  'design-plan': '架构设计主稿',
  'design-review': '设计架构审查',
  'ui-prototype': 'UI/UX 交互原型',
  'ui-prototype-review': 'UI/UX 原型审查',
  plan: '实施计划拆解',
  'plan-review': '实施计划审查',
  execute: '节点执行',
  review: '代码审查',
  'live-verify': 'L4 实机验收',
  judge: '里程碑裁决',
  investigate: '只读根因调查',
};

function roleLabel(role: string, isZh: boolean, scope?: string, sessionTitle?: string, roundIdx?: number): string {
  if (role === 'design-plan') {
    if (scope?.endsWith(':secondary')) return isZh ? '架构设计对照稿' : 'Secondary Design Draft';
    if (scope?.endsWith(':synthesize') || sessionTitle?.includes(':synthesize')) return isZh ? '双稿统稿合并' : 'Design Synthesis';
    if (scope?.endsWith(':primary')) return isZh ? '架构设计主稿' : 'Primary Design Draft';
    if (typeof roundIdx === 'number' && roundIdx > 1) return isZh ? '按审修订设计稿' : 'Design Revision';
  }
  if (!isZh) return role;
  return ROLE_LABELS_ZH[role] ?? role;
}

function formatClock(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso.slice(11, 19);
  return d.toTimeString().slice(0, 8);
}

function formatDurationShort(ms?: number | null): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return '';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const s = Math.round(ms / 1000);
  if (s < 60) return `${s}s`;
  return `${Math.floor(s / 60)}m${String(s % 60).padStart(2, '0')}s`;
}

function humanizeBlockedKey(key: string, isZh: boolean): string {
  if (key.startsWith('design-plan/')) return isZh ? '架构方案设计' : 'Architecture Design';
  if (key.startsWith('design-review/')) return isZh ? '设计独立审查' : 'Design Review';
  if (key.startsWith('plan/')) return isZh ? '里程碑实施计划拆解' : 'Milestone Plan Refinement';
  if (key.startsWith('plan-review/')) return isZh ? '实施计划独立审查' : 'Plan Review';
  if (key.startsWith('execute/')) return isZh ? `执行节点 ${key.slice(8)}` : `Execution ${key.slice(8)}`;
  if (key.startsWith('review/')) return isZh ? `代码审查 ${key.slice(7)}` : `Code Review ${key.slice(7)}`;
  return key;
}

interface TimelineRound {
  round: number;
  label: string;
  items: TraceSummary[];
  running: boolean;
  totalDurationMs: number;
}

function parseReviewStepSignal(
  tr: TraceSummary,
  isZh = true,
  opts?: { execDidNotAdvance?: boolean },
): {
  tone: 'pass' | 'fail' | 'warn' | 'running' | 'neutral';
  icon: string;
  scoreLabel: string;
  verdictLabel: string;
} {
  if (tr.running || tr.status === 'running') {
    return { tone: 'running', icon: '●', scoreLabel: '', verdictLabel: '' };
  }
  const preview = tr.preview || '';
  const verdictMatch = /(?:\*\*)?审查结论(?:\*\*)?:\s*`?([a-z_-]+)`?|"verdict"\s*:\s*"([^"]+)"/i.exec(preview);
  const verdict = (verdictMatch?.[1] || verdictMatch?.[2] || '').toLowerCase();
  const scoreMatch = /(?:\*\*)?评分(?:\*\*)?:\s*`?([0-9.]+)`?|"score"\s*:\s*([0-9.]+)/.exec(preview);
  const score = scoreMatch?.[1] || scoreMatch?.[2] || '';
  const isReviewRole =
    tr.role === 'review' ||
    tr.role === 'live-verify' ||
    tr.role === 'design-review' ||
    tr.role === 'plan-review' ||
    tr.role === 'ui-prototype-review';
  // True invocation/harness errors stay red ✗; normal review loop-back verdicts
  // (`return` / `revise` / `needs_polish` / `verification-gap`) use amber ↺ so
  // users never confuse "reviewer caught defects & requested revision" with a crash.
  if (tr.status === 'failed' || tr.status === 'blocked') {
    return { tone: 'fail', icon: '✗', scoreLabel: score, verdictLabel: isZh ? '异常' : 'Error' };
  }
  if (isReviewRole) {
    if (verdict === 'pass') return { tone: 'pass', icon: '✓', scoreLabel: score, verdictLabel: '' };
    if (verdict === 'verification-gap') {
      return { tone: 'warn', icon: '↺', scoreLabel: score, verdictLabel: isZh ? '验证缺口' : 'Gap' };
    }
    if (verdict === 'return' || verdict === 'revise' || verdict === 'needs_polish' || verdict === 'fail') {
      return { tone: 'warn', icon: '↺', scoreLabel: score, verdictLabel: isZh ? '返修' : 'Revise' };
    }
  }
  if (tr.role === 'execute' && tr.status === 'completed' && opts?.execDidNotAdvance) {
    return { tone: 'warn', icon: '↺', scoreLabel: '', verdictLabel: isZh ? '未过L1' : 'L1 retry' };
  }
  if (tr.status === 'completed') return { tone: 'pass', icon: '✓', scoreLabel: score, verdictLabel: '' };
  if (tr.status === 'cancelled') return { tone: 'warn', icon: '⊘', scoreLabel: score, verdictLabel: '' };
  return { tone: 'neutral', icon: '·', scoreLabel: score, verdictLabel: '' };
}

function groupPlanningTracesIntoRounds(traces: TraceSummary[], isZh: boolean): TimelineRound[] {
  const chronological = [...traces].sort((a, b) => {
    const ta = Date.parse(a.startedAt || a.updatedAt || '') || 0;
    const tb = Date.parse(b.startedAt || b.updatedAt || '') || 0;
    return ta - tb;
  });
  const rounds: TimelineRound[] = [];
  let current: TimelineRound | null = null;
  let seenReviewInCurrent = false;
  let protoRevCount = 0;
  let currentProtoScope = '';
  for (const tr of chronological) {
    const isPlanPhase = tr.role === 'plan' || tr.role === 'plan-review';
    const isProtoPhase = tr.role === 'ui-prototype' || tr.role === 'ui-prototype-review';
    const isClarify = tr.role === 'clarify';
    const startsNewDesignRound =
      !isPlanPhase &&
      !isProtoPhase &&
      !isClarify &&
      tr.role === 'design-plan' &&
      !tr.scope?.endsWith(':secondary') &&
      !tr.scope?.endsWith(':synthesize') &&
      !tr.sessionTitle?.includes(':synthesize') &&
      seenReviewInCurrent;

    const protoScopeNorm = isProtoPhase ? (tr.scope || '').replace(/^rev-?/i, '') : '';
    const startsNewProtoRound =
      isProtoPhase &&
      current !== null &&
      current.items[0]?.role?.startsWith('ui-prototype') &&
      ((tr.role === 'ui-prototype' && (seenReviewInCurrent || current.items.some(it => it.role === 'ui-prototype'))) ||
        (protoScopeNorm !== '' && currentProtoScope !== '' && protoScopeNorm !== currentProtoScope));

    const bucketKind = isClarify ? 'clarify' : isProtoPhase ? 'proto' : isPlanPhase ? 'plan' : 'design';
    const prevKind = current
      ? (current.items[0]?.role === 'clarify'
          ? 'clarify'
          : current.items[0]?.role?.startsWith('ui-prototype')
            ? 'proto'
            : current.items[0]?.role === 'plan' || current.items[0]?.role === 'plan-review'
              ? 'plan'
              : 'design')
      : null;

    if (!current || startsNewDesignRound || startsNewProtoRound || prevKind !== bucketKind) {
      const roundNum = rounds.filter(r => r.label.includes('架构设计') || r.label.includes('Design & Review')).length + 1;
      if (isProtoPhase) {
        protoRevCount += 1;
        currentProtoScope = protoScopeNorm;
      } else {
        currentProtoScope = '';
      }
      const label = isClarify
        ? (isZh ? 'Stage 0 · 需求澄清与质量指标' : 'Stage 0 · Clarification')
        : isProtoPhase
          ? (isZh
              ? (protoRevCount > 1
                  ? `Stage 1.5 · UI/UX 交互原型 Rev #${protoRevCount}（人工意见修订）`
                  : `Stage 1.5 · UI/UX 交互原型 Rev #${protoRevCount}`)
              : (protoRevCount > 1
                  ? `Stage 1.5 · UI/UX Prototype Rev #${protoRevCount} (Revision)`
                  : `Stage 1.5 · UI/UX Prototype Rev #${protoRevCount}`))
          : isPlanPhase
            ? (isZh ? '里程碑拆包与计划审查' : 'Milestone Plan & Review')
            : (isZh ? `第 ${roundNum} 轮 · 架构设计与审查` : `Round ${roundNum} · Design & Review`);
      current = { round: rounds.length + 1, label, items: [], running: false, totalDurationMs: 0 };
      rounds.push(current);
      seenReviewInCurrent = false;
    }
    current.items.push(tr);
    if (tr.running) current.running = true;
    if (typeof tr.durationMs === 'number' && Number.isFinite(tr.durationMs)) {
      current.totalDurationMs += tr.durationMs;
    }
    if (tr.role === 'design-review' || tr.role === 'plan-review' || tr.role === 'ui-prototype-review') {
      seenReviewInCurrent = true;
    }
  }
  return rounds;
}

function packetTone(
  status?: string,
  hasRunningTrace?: boolean,
  isRevising?: boolean,
): { dot: string; pill: string; shellExtra: string } {
  const loc = formatLocalizedStepStatus(status, Boolean(hasRunningTrace), true, Boolean(isRevising));
  const dot =
    loc.tone === 'running'
      ? styles.statusDotRunning
      : loc.tone === 'ok'
        ? styles.statusDotSuccess
        : loc.tone === 'danger'
          ? styles.statusDotDanger
          : loc.tone === 'warn'
            ? styles.statusDotWarn
            : '';
  const pill =
    loc.tone === 'running'
      ? styles.pillRunning
      : loc.tone === 'ok'
        ? styles.pillSuccess
        : loc.tone === 'danger'
          ? styles.pillDanger
          : loc.tone === 'warn'
            ? styles.pillWarn
            : '';
  const shellExtra = hasRunningTrace
    ? styles.runningFlowCard
    : loc.tone === 'danger'
      ? styles.packetCardShellDanger
      : loc.tone === 'warn'
        ? styles.packetCardShellWarn
        : '';
  return { dot, pill, shellExtra };
}

function traceTone(status: string, running: boolean): { dot: string; pill: string } {
  if (running || status === 'running') return { dot: styles.statusDotRunning, pill: styles.pillRunning };
  if (status === 'completed') return { dot: styles.statusDotSuccess, pill: styles.pillSuccess };
  if (status === 'failed' || status === 'blocked') return { dot: styles.statusDotDanger, pill: styles.pillDanger };
  if (status === 'cancelled') return { dot: styles.statusDotWarn, pill: styles.pillWarn };
  return { dot: '', pill: '' };
}

function semanticDotClass(tone: SemanticTone): string {
  if (tone === 'running') return styles.statusDotRunning;
  if (tone === 'ok') return styles.statusDotSuccess;
  if (tone === 'danger') return styles.statusDotDanger;
  if (tone === 'warn') return styles.statusDotWarn;
  return '';
}

function semanticPillClass(tone: SemanticTone): string {
  if (tone === 'running') return styles.pillRunning;
  if (tone === 'ok') return styles.pillSuccess;
  if (tone === 'danger') return styles.pillDanger;
  if (tone === 'warn') return styles.pillWarn;
  return '';
}

function formatRoutingLinkLabel(snap: FlywheelSnapshot, isZh: boolean, fallback: string): string {
  const subKeys = ['google-subscription', 'claude-native', 'chatgpt-subscription', 'kimi-subscription'];
  const cfg =
    (snap.effectiveConfig as { config?: { channels?: Record<string, unknown> } } | null)?.config ??
    (snap.configEditor as { config?: { channels?: Record<string, unknown> } } | null)?.config ??
    null;
  const channels = cfg?.channels;
  let activeCount = 0;
  if (channels && typeof channels === 'object') {
    activeCount = subKeys.filter(k => Boolean((channels as Record<string, unknown>)[k])).length;
  } else {
    // Real `flywheel control config` returns effective `bindings[]` with `.channel`.
    const bindings = (snap.effectiveConfig as { bindings?: Array<{ channel?: unknown }> } | null)?.bindings;
    if (Array.isArray(bindings) && bindings.length > 0) {
      const seen = new Set<string>();
      for (const b of bindings) {
        const ch = typeof b?.channel === 'string' ? b.channel.trim() : '';
        if (ch && subKeys.includes(ch)) seen.add(ch);
      }
      activeCount = seen.size;
    }
  }
  if (activeCount <= 0) return fallback;
  if (isZh) {
    const zhNum: Record<number, string> = { 1: '单', 2: '双', 3: '三', 4: '四' };
    return `${zhNum[activeCount] ?? activeCount}订阅路由 ⚙`;
  }
  return `${activeCount}-Sub Routing ⚙`;
}

function generateSlug(goal: string): string {
  const ascii = goal
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 36);
  const stamp = new Date().toISOString().replace(/[-:T.Z]/g, '').slice(4, 12);
  return ascii ? `${ascii}-${stamp}` : `task-${stamp}`;
}

export function ChatStreamView({
  snap,
  store,
  t,
  runtime,
  initialHandoffModalIntent,
  onClearInitialModalIntent,
}: {
  snap: FlywheelSnapshot;
  store: FlywheelStore;
  t: Translate;
  runtime?: ClientRuntime;
  initialHandoffModalIntent?: 'preview' | 'merge-local' | 'push-pr' | 'custom' | null;
  onClearInitialModalIntent?: () => void;
}) {
  const isNewTaskMode = snap.workbenchView === 'new-task' || !snap.selectedTaskDir;
  const isZh = t('tab.traces') === '运行记录';

  // New-task chat state
  const [intent, setIntent] = useState<NewTaskIntent>('build');
  const [planMode, setPlanMode] = useState<'auto' | 'full' | 'quick'>('auto');
  const [clarifyMode, setClarifyMode] = useState<'auto' | 'always' | 'off'>('auto');
  const [uiPrototypeMode, setUiPrototypeMode] = useState<'auto' | 'always' | 'off'>('auto');
  const [cwdOverride, setCwdOverride] = useState('');
  const [editingCwd, setEditingCwd] = useState(false);
  const [customSlug, setCustomSlug] = useState('');
  const [readPathsText, setReadPathsText] = useState('');
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [selectedImages, setSelectedImages] = useState<AttachedImage[]>([]);
  const [attachMenuOpen, setAttachMenuOpen] = useState(false);
  const [showImages, setShowImages] = useState(false);
  const [dragging, setDragging] = useState(false);
  const [newGoal, setNewGoal] = useState('');
  const newFileInputRef = useRef<HTMLInputElement | null>(null);

  // Stage 0 Clarification & Stage 1.5 UI Prototype local state
  const [clarifyAnswers, setClarifyAnswers] = useState<Record<string, string>>({});
  const [selectedGates, setSelectedGates] = useState<Record<string, boolean>>({});
  const [customGateInput, setCustomGateInput] = useState('');
  const [clarifyNote, setClarifyNote] = useState('');
  const [clarifyProtoMode, setClarifyProtoMode] = useState<'auto' | 'always' | 'off'>('auto');
  const [protoFeedback, setProtoFeedback] = useState('');
  const [stageGateFeedback, setStageGateFeedback] = useState('');

  // Main stream composer state
  const [mainInput, setMainInput] = useState('');
  const [selectedMention, setSelectedMention] = useState<MentionTarget | null>(null);
  const [mentionQuery, setMentionQuery] = useState<string | null>(null);
  const [mentionActiveIdx, setMentionActiveIdx] = useState(0);
  const [mainAttachMenuOpen, setMainAttachMenuOpen] = useState(false);
  const [abandonReasons, setAbandonReasons] = useState<Record<string, string>>({});
  const [abandonErrors, setAbandonErrors] = useState<Record<string, string>>({});
  const [triageGuidance, setTriageGuidance] = useState<Record<string, string>>({});
  const [triageErrors, setTriageErrors] = useState<Record<string, string>>({});
  const [milestoneGuidance, setMilestoneGuidance] = useState<Record<string, string>>({});
  const [milestoneErrors, setMilestoneErrors] = useState<Record<string, string>>({});
  const mainFileInputRef = useRef<HTMLInputElement | null>(null);
  const mainTextareaRef = useRef<HTMLTextAreaElement | null>(null);

  const blockedSessions = useMemo(() => {
    const raw = (snap.state as { sessions?: { records?: Record<string, { reason?: string; last?: { id?: string; status?: string } }> } } | null)?.sessions?.records;
    if (!raw || typeof raw !== 'object') return [];
    return Object.entries(raw)
      .filter(([, rec]) => rec?.last?.status === 'blocked' && typeof rec.last.id === 'string' && rec.last.id)
      .map(([key, rec]) => ({
        key,
        invocation: rec.last!.id!,
        reason: rec.reason || 'dispatch, outcome, cleanup or terminal candidate is unconfirmed',
      }));
  }, [snap.state]);

  const isPlanningBlockedKey = (key: string) =>
    key.startsWith('clarify/') ||
    key.startsWith('design-plan/') ||
    key.startsWith('design-review/') ||
    key.startsWith('ui-prototype/') ||
    key.startsWith('ui-prototype-review/') ||
    key.startsWith('plan/') ||
    key.startsWith('plan-review/');

  const effectiveCwd = cwdOverride.trim() || snap.selectedCwd || '';

  const readDataUrl = (file: File) =>
    new Promise<string>(resolve => {
      const reader = new FileReader();
      reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : '');
      reader.onerror = () => resolve('');
      reader.readAsDataURL(file);
    });

  const handleUploadNewImages = async (files: FileList | File[]) => {
    if (!effectiveCwd) return;
    for (const file of Array.from(files)) {
      if (!file.type.startsWith('image/')) continue;
      if (selectedImages.length >= 4) break;
      const dataUrl = await readDataUrl(file);
      if (!dataUrl) continue;
      const saved = await store.uploadAttachment(effectiveCwd, {
        name: file.name || 'image.png',
        mimeType: file.type,
        dataBase64: dataUrl,
      });
      if (saved?.path) {
        setSelectedImages(prev =>
          prev.some(item => item.path === saved.path) || prev.length >= 4
            ? prev
            : [...prev, { path: saved.path, previewUrl: dataUrl }],
        );
      }
    }
    setAttachMenuOpen(false);
  };

  const handleUploadMainImages = async (files: FileList | File[]) => {
    if (!effectiveCwd) return;
    for (const file of Array.from(files)) {
      if (!file.type.startsWith('image/')) continue;
      const dataUrl = await readDataUrl(file);
      if (!dataUrl) continue;
      const saved = await store.uploadAttachment(effectiveCwd, {
        name: file.name || 'image.png',
        mimeType: file.type,
        dataBase64: dataUrl,
      });
      if (saved?.path) {
        setMainInput(prev => (prev.trim() ? `${prev.trim()} [${saved.path}]` : `[${saved.path}] `));
      }
    }
    setMainAttachMenuOpen(false);
  };

  const handlePickDirectory = async () => {
    const picker = (
      window as unknown as {
        __DSH_DIRECTORY_PICKER__?: { pick?: () => Promise<string | null> };
      }
    ).__DSH_DIRECTORY_PICKER__;
    if (picker && typeof picker.pick === 'function') {
      try {
        const picked = await picker.pick();
        if (typeof picked === 'string' && picked.trim()) {
          setCwdOverride(picked.trim());
          setEditingCwd(false);
        }
        return;
      } catch {
        // Fallback to inline path editor.
      }
    }
    setEditingCwd(v => !v);
  };

  const planning = snap.planning ?? snap.state?.planning ?? null;
  const resolvedPlanning = useMemo(() => resolvePlanningView(planning), [planning]);
  const latestCandidate = snap.designCandidates.at(-1) ?? null;
  const candidateLabels = useMemo(() => resolveCandidateLabels(latestCandidate), [latestCandidate]);
  const investigation = snap.state?.investigation ?? null;

  const packets = useMemo<PacketNode[]>(() => normalizePackets(snap.state?.packets), [snap.state?.packets]);
  const retryTarget = useMemo(
    () => resolveRetryPlanningTarget(planning, snap.state),
    [planning, snap.state],
  );
  const pipelineRoadmap = useMemo(
    () =>
      resolvePipelineRoadmap({
        state: snap.state,
        planning,
        resolvedPlanning,
        running: snap.running,
        isZh,
      }),
    [snap.state, planning, resolvedPlanning, snap.running, isZh],
  );
  const stageGate = useMemo(
    () =>
      resolveStageGate({
        state: snap.state,
        planning,
        resolvedPlanning,
        latestCandidate,
        running: snap.running,
        packets,
        retryTarget,
        isZh,
      }),
    [snap.state, planning, resolvedPlanning, latestCandidate, snap.running, packets, retryTarget, isZh],
  );
  const isPartialDualDraft = stageGate?.kind === 'partial-draft';

  const inboxTriagePackets = useMemo(() => {
    const rawPackets = (snap.state?.packets ?? {}) as Record<string, Record<string, unknown>>;
    const inboxList = Array.isArray((snap.state as { inbox?: unknown } | null)?.inbox)
      ? ((snap.state as { inbox?: Array<{ 'packet-id'?: string; reason?: string; at?: string; action?: string }> }).inbox ?? [])
      : [];
    return packets
      .filter(p => (p.status ?? '').toLowerCase() === 'inbox')
      .map(p => {
        const raw = rawPackets[p.id] ?? {};
        const evidence = (raw.evidence && typeof raw.evidence === 'object' ? raw.evidence : {}) as Record<string, unknown>;
        const l1 = (evidence.l1 && typeof evidence.l1 === 'object' ? evidence.l1 : null) as Record<string, unknown> | null;
        const review = (evidence.review && typeof evidence.review === 'object' ? evidence.review : null) as Record<string, unknown> | null;
        const rawFindings = Array.isArray(review?.findings) ? (review!.findings as Array<Record<string, unknown>>) : [];
        const openFindings = rawFindings.filter(f => f && f.status !== 'resolved' && f.severity !== 'minor');
        const resolvedFindings = rawFindings.filter(f => f && f.status === 'resolved');
        const reasons = Array.isArray(review?.reasons)
          ? (review!.reasons as unknown[]).filter((r): r is string => typeof r === 'string' && r.trim() !== '')
          : [];
        const advisory = Array.isArray(review?.advisory)
          ? (review!.advisory as unknown[]).filter((r): r is string => typeof r === 'string' && r.trim() !== '')
          : [];
        const rawLastFeedback = (raw['last-feedback'] && typeof raw['last-feedback'] === 'object'
          ? raw['last-feedback']
          : null) as Record<string, unknown> | null;
        const failedCommands = Array.isArray(rawLastFeedback?.['failed-commands'])
          ? (rawLastFeedback!['failed-commands'] as unknown[]).filter((c): c is string => typeof c === 'string' && c.trim() !== '')
          : [];
        const failedL1Details = Array.isArray(rawLastFeedback?.['failed-l1-details'])
          ? (rawLastFeedback!['failed-l1-details'] as Array<Record<string, unknown>>)
              .filter(item => item && typeof item === 'object')
              .map(item => ({
                cmd: typeof item.cmd === 'string' ? item.cmd : '',
                exitCode: typeof item.exitCode === 'number' ? item.exitCode : null,
                output: typeof item.output === 'string' ? item.output : '',
              }))
              .filter(item => item.cmd || item.output)
          : [];
        const latestInbox = [...inboxList].reverse().find(item => item?.['packet-id'] === p.id && !item.action) ?? null;
        return {
          packet: p,
          reason:
            (typeof latestInbox?.reason === 'string' && latestInbox.reason) ||
            p.lastError ||
            (isZh ? '该单元已升级到人工收件箱，等待人工处置决策。' : 'Packet escalated to human inbox.'),
          l1Passed: l1?.pass === true,
          existingGuidance: typeof raw['human-guidance'] === 'string' ? raw['human-guidance'] : '',
          openFindings,
          resolvedFindings,
          reasons,
          advisory,
          failedCommands,
          failedL1Details,
        };
      });
  }, [packets, snap.state, isZh]);

  const escalatedMilestones = useMemo(() => {
    const stateRec = snap.state as Record<string, unknown> | null;
    const rawMilestones = (stateRec?.milestones as Record<string, Record<string, unknown>> | undefined) ?? null;
    const rawFinalAcc =
      stateRec?.['final-acceptance'] && typeof stateRec['final-acceptance'] === 'object' && !Array.isArray(stateRec['final-acceptance'])
        ? (stateRec['final-acceptance'] as Record<string, unknown>)
        : null;
    if ((!rawMilestones || typeof rawMilestones !== 'object') && !rawFinalAcc) return [];
    const inboxList = Array.isArray(stateRec?.inbox)
      ? ((stateRec!.inbox as Array<{ milestone?: string; 'packet-id'?: string | null; reason?: string; action?: string }>) ?? [])
      : [];
    const packetStatusById = new Map(packets.map(p => [p.id, (p.status ?? '').toLowerCase()]));
    const items: Array<{
      id: string;
      isFinal: boolean;
      gatePassed: boolean;
      identityError: string;
      liveVerifyError: string;
      judgeVerdict: string;
      judgeScore: number | null;
      judgeReasons: string[];
      judgeError: string;
      actionableFindings: Array<Record<string, unknown>>;
      awaitingReverifyFindings: Array<Record<string, unknown>>;
      patchedPacketId: string;
      verificationGapFindings: Array<Record<string, unknown>>;
      resolvedFindings: Array<Record<string, unknown>>;
      hasActionableDefects: boolean;
      failedCommands: Array<{ level: string; cmd: string; exitCode: number | null; outputTail: string }>;
      inboxReason: string;
      existingGuidance: string;
    }> = [];

    const collectAcceptanceTriageItem = (
      id: string,
      opts: {
        isFinal: boolean;
        closed: boolean;
        gate: Record<string, unknown> | null;
        judge: Record<string, unknown> | null;
        liveAcc: Record<string, unknown> | null;
        remObj: Record<string, unknown> | null;
        existingGuidance: string;
        forceEscalated?: boolean;
      },
    ) => {
      if (opts.closed) return;
      const { isFinal, gate, judge, liveAcc, remObj } = opts;
      const judgeVerdict = typeof judge?.verdict === 'string' ? judge.verdict : '';
      const judgeScore = typeof judge?.score === 'number' && Number.isFinite(judge.score) ? judge.score : null;
      const judgeReasons = Array.isArray(judge?.reasons)
        ? (judge!.reasons as unknown[]).filter((r): r is string => typeof r === 'string' && r.trim() !== '')
        : [];
      const judgeError = typeof judge?.error === 'string' ? judge.error : '';
      const rawJudgeFindings = Array.isArray(judge?.findings)
        ? (judge!.findings as Array<Record<string, unknown>>).filter(f => f && typeof f === 'object')
        : [];
      const rawLiveErr = typeof liveAcc?.error === 'string' ? liveAcc.error.trim() : '';
      const rawLiveErrCode = typeof liveAcc?.['error-code'] === 'string' ? liveAcc['error-code'].trim() : '';
      const liveVerifyError = rawLiveErr
        ? (rawLiveErrCode && !rawLiveErr.toUpperCase().includes(rawLiveErrCode.toUpperCase())
            ? `${rawLiveErrCode}: ${rawLiveErr}`
            : rawLiveErr)
        : '';
      const hasPendingRemediationPacket =
        String(remObj?.status ?? '').toLowerCase() === 'remediating' &&
        packets.some(
          p =>
            isRemediationPacketId(p.id) &&
            extractMilestoneIdFromPacket(p.id) === id &&
            !['completed', 'done', 'passed'].includes((p.status ?? '').toLowerCase()),
        );
      if (hasPendingRemediationPacket) return;

      const lastPacketId = typeof remObj?.['last-packet-id'] === 'string' ? remObj['last-packet-id'].trim() : '';
      const lastPacketStatus = lastPacketId ? (packetStatusById.get(lastPacketId) ?? '') : '';
      const lastPacketCompleted = ['completed', 'done', 'passed'].includes(lastPacketStatus);
      const remStatus = String(remObj?.status ?? '').toLowerCase();
      const awaitingReverifyAfterFix =
        lastPacketCompleted && !judge && (remStatus === 'pending-reverify' || liveVerifyError !== '');

      const rawRemFindings = Array.isArray(remObj?.['open-findings'])
        ? (remObj!['open-findings'] as Array<Record<string, unknown>>).filter(f => f && typeof f === 'object')
        : [];
      const resolvedIds = new Set<string>();
      const gapIds = new Set<string>();
      const resolvedFindings: Array<Record<string, unknown>> = [];
      for (const f of rawJudgeFindings) {
        const fid = typeof f.id === 'string' ? f.id.trim() : '';
        const st = String(f.status ?? '').toLowerCase();
        if (st === 'resolved') {
          if (fid) resolvedIds.add(fid);
          resolvedFindings.push(f);
        } else if (isVerificationGapFindingRecord(f) && fid) {
          gapIds.add(fid);
        }
      }
      const seenActionable = new Map<string, Record<string, unknown>>();
      const seenAwaitingReverify = new Map<string, Record<string, unknown>>();
      const seenGaps = new Map<string, Record<string, unknown>>();
      let anonIdx = 0;
      const remSourceList = awaitingReverifyAfterFix ? [] : rawRemFindings;
      if (awaitingReverifyAfterFix) {
        for (const f of rawRemFindings) {
          const fid = typeof f.id === 'string' ? f.id.trim() : '';
          const st = String(f.status ?? '').toLowerCase();
          const sev = String(f.severity ?? '').toLowerCase();
          if (st === 'resolved' || sev === 'minor' || isVerificationGapFindingRecord(f)) continue;
          seenAwaitingReverify.set(fid || `reverify-${++anonIdx}`, f);
        }
      }
      for (const f of [...remSourceList, ...rawJudgeFindings]) {
        const fid = typeof f.id === 'string' ? f.id.trim() : '';
        const st = String(f.status ?? '').toLowerCase();
        const sev = String(f.severity ?? '').toLowerCase();
        if (st === 'resolved' || (fid && resolvedIds.has(fid)) || sev === 'minor') continue;
        const key = fid || `anon-${++anonIdx}`;
        if (isVerificationGapFindingRecord(f) || (fid && gapIds.has(fid))) {
          seenGaps.set(key, f);
        } else {
          seenActionable.set(key, f);
        }
      }
      const actionableFindings = [...seenActionable.values()];
      const awaitingReverifyFindings = [...seenAwaitingReverify.values()];
      const verificationGapFindings = [...seenGaps.values()];
      const latestInbox =
        [...inboxList]
          .reverse()
          .find(e => (isFinal ? !e?.milestone && !e?.['packet-id'] && !e?.action : e?.milestone === id && !e?.['packet-id'] && !e?.action)) ??
        null;
      const gateFailed = gate !== null && gate.pass === false;
      const judgeFailed = Boolean(judgeVerdict && judgeVerdict !== 'pass') || Boolean(judgeError);
      const liveFailed = Boolean(liveVerifyError);
      if (!gateFailed && !judgeFailed && !liveFailed && !opts.forceEscalated && !latestInbox) return;

      const failedCommands: Array<{ level: string; cmd: string; exitCode: number | null; outputTail: string }> = [];
      const levels = gate?.levels && typeof gate.levels === 'object' ? (gate.levels as Record<string, unknown>) : null;
      if (levels) {
        for (const lvl of ['prepare', 'L2', 'L3']) {
          const lvlObj = levels[lvl] && typeof levels[lvl] === 'object' ? (levels[lvl] as Record<string, unknown>) : null;
          const results = Array.isArray(lvlObj?.results) ? (lvlObj!.results as Array<Record<string, unknown>>) : [];
          for (const res of results) {
            if (res && res.pass === false) {
              const stderr = typeof res.stderr === 'string' ? res.stderr.trim() : '';
              const stdout = typeof res.stdout === 'string' ? res.stdout.trim() : '';
              const rawOut = stderr || stdout;
              const tail = rawOut.length > 360 ? `…${rawOut.slice(-360)}` : rawOut;
              failedCommands.push({
                level: lvl,
                cmd: typeof res.cmd === 'string' ? res.cmd : lvl,
                exitCode: typeof res.exitCode === 'number' ? res.exitCode : typeof res['exit-code'] === 'number' ? Number(res['exit-code']) : null,
                outputTail: tail,
              });
            }
          }
        }
      }
      const hasActionableDefects =
        actionableFindings.length > 0 ||
        failedCommands.length > 0 ||
        (judgeVerdict === 'return' && verificationGapFindings.length === 0);
      items.push({
        id,
        isFinal,
        gatePassed: gate?.pass === true,
        identityError: typeof gate?.['identity-error'] === 'string' ? String(gate['identity-error']) : '',
        liveVerifyError,
        judgeVerdict,
        judgeScore,
        judgeReasons,
        judgeError,
        actionableFindings,
        awaitingReverifyFindings,
        patchedPacketId: awaitingReverifyAfterFix ? lastPacketId : '',
        verificationGapFindings,
        resolvedFindings,
        hasActionableDefects,
        failedCommands,
        inboxReason: typeof latestInbox?.reason === 'string' ? latestInbox.reason : '',
        existingGuidance: opts.existingGuidance,
      });
    };

    if (rawMilestones && typeof rawMilestones === 'object') {
      for (const id of Object.keys(rawMilestones).sort()) {
        const ms = rawMilestones[id];
        if (!ms || typeof ms !== 'object') continue;
        const gate = ms.gate && typeof ms.gate === 'object' ? (ms.gate as Record<string, unknown>) : null;
        const judge = gate?.judge && typeof gate.judge === 'object' ? (gate.judge as Record<string, unknown>) : null;
        const liveAcc =
          gate?.['live-acceptance'] && typeof gate['live-acceptance'] === 'object'
            ? (gate['live-acceptance'] as Record<string, unknown>)
            : null;
        const remObj = ms.remediation && typeof ms.remediation === 'object' ? (ms.remediation as Record<string, unknown>) : null;
        collectAcceptanceTriageItem(id, {
          isFinal: false,
          closed: ms.status === 'closed',
          gate,
          judge,
          liveAcc,
          remObj,
          existingGuidance: typeof ms['human-guidance'] === 'string' ? String(ms['human-guidance']) : '',
        });
      }
    }

    if (rawFinalAcc) {
      const faStatus = String(rawFinalAcc.status ?? '').toLowerCase();
      const gate = rawFinalAcc.gate && typeof rawFinalAcc.gate === 'object' ? (rawFinalAcc.gate as Record<string, unknown>) : null;
      const judge = rawFinalAcc.judge && typeof rawFinalAcc.judge === 'object' ? (rawFinalAcc.judge as Record<string, unknown>) : null;
      const liveAcc =
        rawFinalAcc['live-acceptance'] && typeof rawFinalAcc['live-acceptance'] === 'object'
          ? (rawFinalAcc['live-acceptance'] as Record<string, unknown>)
          : null;
      const remObj =
        rawFinalAcc.remediation && typeof rawFinalAcc.remediation === 'object'
          ? (rawFinalAcc.remediation as Record<string, unknown>)
          : null;
      collectAcceptanceTriageItem('FINAL', {
        isFinal: true,
        closed: faStatus === 'passed',
        gate,
        judge,
        liveAcc,
        remObj,
        existingGuidance: typeof rawFinalAcc['human-guidance'] === 'string' ? String(rawFinalAcc['human-guidance']) : '',
        forceEscalated: faStatus === 'escalated',
      });
    }
    return items;
  }, [snap.state, packets]);

  const latestGeneralInboxReason = useMemo(() => {
    const inboxList = Array.isArray((snap.state as { inbox?: unknown } | null)?.inbox)
      ? ((snap.state as { inbox?: Array<{ reason?: string; action?: string }> }).inbox ?? [])
      : [];
    const hit = [...inboxList].reverse().find(item => typeof item?.reason === 'string' && item.reason.trim() !== '' && !item.action);
    return hit?.reason ?? '';
  }, [snap.state]);

  const mainScrollResetKey = isNewTaskMode ? 'new-task' : `main::${snap.selectedTaskDir || ''}`;
  const mainScrollContentKey = [
    snap.state?.revision ?? 0,
    snap.traces.length,
    packets.length,
    resolvedPlanning?.phase ?? '',
    snap.running ? 1 : 0,
    snap.delivery ? 1 : 0,
    snap.traces[0]?.updatedAt ?? '',
  ].join(':');
  const {
    scrollRef: mainScrollRef,
    jumpDirection: mainJumpDirection,
    showScrollToBottom: showMainScrollBottom,
    scrollToActive: scrollMainToActive,
    handleScroll: handleMainScroll,
  } = useSmartAutoScroll(mainScrollResetKey, mainScrollContentKey, {
    activeTargetSelector: '[data-fw-active-focus="true"]',
  });

  const waves = useMemo(() => groupPacketsIntoWaveLanes(packets, snap.state?.waves), [packets, snap.state?.waves]);

  const firstExecTs = useMemo(() => {
    let minTs = Number.POSITIVE_INFINITY;
    for (const tr of snap.traces) {
      if (['execute', 'review', 'live-verify', 'judge'].includes(tr.role)) {
        const ts = Date.parse(tr.startedAt || tr.updatedAt || '');
        if (Number.isFinite(ts) && ts < minTs) minTs = ts;
      }
    }
    return minTs;
  }, [snap.traces]);

  const { initialPlanningTraces, midExecPlanRevisions } = useMemo(() => {
    const initial: TraceSummary[] = [];
    const midExec: TraceSummary[] = [];
    for (const tr of snap.traces) {
      if (['clarify', 'design-plan', 'design-review', 'ui-prototype', 'ui-prototype-review'].includes(tr.role)) {
        initial.push(tr);
      } else if (tr.role === 'plan' || tr.role === 'plan-review') {
        const ts = Date.parse(tr.startedAt || tr.updatedAt || '');
        if ((Number.isFinite(firstExecTs) && Number.isFinite(ts) && ts >= firstExecTs) || (tr.scope ?? '').includes('milestone/')) {
          midExec.push(tr);
        } else {
          initial.push(tr);
        }
      }
    }
    const requests = Array.isArray(planning?.requests) ? planning.requests : [];
    const groups = buildPlanningScopeGroups({
      traces: midExec,
      allTraces: snap.traces,
      requests,
      isZh,
    });
    return { initialPlanningTraces: initial, midExecPlanRevisions: groups };
  }, [snap.traces, firstExecTs, planning?.requests, isZh]);


  const milestoneTimeline = useMemo(() => {
    const designMilestones = resolvedPlanning?.design?.milestones ?? null;
    const rawMilestones = (snap.state as { milestones?: Record<string, { status?: string; gate?: unknown; 'human-signoff'?: unknown }> } | null)?.milestones ?? null;
    const rawCurMs =
      (snap.state as { 'current-milestone'?: unknown; currentMilestone?: unknown } | null)?.['current-milestone'] ??
      (snap.state as { currentMilestone?: unknown } | null)?.currentMilestone ??
      null;
    const curMs = typeof rawCurMs === 'string' && rawCurMs.trim() ? rawCurMs : null;
    return buildMilestoneTimeline({
      milestonesMap: rawMilestones,
      designMilestones,
      currentMilestone: curMs,
      packets,
      planGroups: midExecPlanRevisions,
      traces: snap.traces,
      requests: Array.isArray(planning?.requests) ? planning.requests : [],
      taskStatus: snap.state?.status ?? null,
      taskRunning: snap.running,
      planningPhase: planning?.phase ?? null,
      isZh,
    });
  }, [resolvedPlanning?.design?.milestones, snap.state, snap.running, packets, midExecPlanRevisions, snap.traces, planning?.requests, planning?.phase, isZh]);

  const {
    stage1PlanningBlockedSessions,
    milestoneBlockedSessionsById,
    packetBlockedSessionsById,
    milestoneVerifyBlockedSessionsById,
    tier3VerifyBlockedSessions,
    investigationBlockedSessions,
    unattachedExecutionBlockedSessions,
  } = useMemo(() => {
    const renderedMilestoneIds = new Set(milestoneTimeline.milestones.map(m => m.id));
    const renderedPacketIds = new Set(packets.map(p => p.id));
    const stage1: typeof blockedSessions = [];
    const byMsPlan = new Map<string, typeof blockedSessions>();
    const byPacket = new Map<string, typeof blockedSessions>();
    const byMsVerify = new Map<string, typeof blockedSessions>();
    const tier3: typeof blockedSessions = [];
    const inv: typeof blockedSessions = [];
    const unattached: typeof blockedSessions = [];

    const pushTo = (map: Map<string, typeof blockedSessions>, id: string, item: (typeof blockedSessions)[number]) => {
      const list = map.get(id) ?? [];
      list.push(item);
      map.set(id, list);
    };

    for (const item of blockedSessions) {
      // 1. Packet-scoped planning revision (e.g. plan/planning:packet/M02-T01)
      const pktPlanMatch = /^(?:plan|plan-review)\/planning:packet\/([^/]+)$/.exec(item.key);
      if (pktPlanMatch && renderedPacketIds.has(pktPlanMatch[1])) {
        pushTo(byPacket, pktPlanMatch[1], item);
        continue;
      }
      // 2. Milestone-scoped planning (e.g. plan/planning:milestone/M-02 or legacy plan/M-02)
      const msPlanMatch = /^(?:plan|plan-review)\/(?:planning:milestone\/)?(M-\d+)$/.exec(item.key);
      if (msPlanMatch && renderedMilestoneIds.has(msPlanMatch[1])) {
        pushTo(byMsPlan, msPlanMatch[1], item);
        continue;
      }
      // 3. Stage 1 root planning (clarify / design / ui-prototype / root plan)
      if (isPlanningBlockedKey(item.key)) {
        stage1.push(item);
        continue;
      }
      // 4. Packet execution / review (regular, milestone remediation, Tier 3 FINAL-FIX, flat)
      const pktExecMatch = /^(?:execute|review)\/(?:final:)?([^/]+)$/.exec(item.key);
      if (pktExecMatch && renderedPacketIds.has(pktExecMatch[1])) {
        pushTo(byPacket, pktExecMatch[1], item);
        continue;
      }
      // 5. Milestone verification / judge (Section ③)
      const msVerifyMatch = /^(?:live-verify|judge)\/(M-\d+)$/.exec(item.key);
      if (msVerifyMatch && renderedMilestoneIds.has(msVerifyMatch[1])) {
        pushTo(byMsVerify, msVerifyMatch[1], item);
        continue;
      }
      // 6. Stage 3 Tier 3 verification / judge
      if (/^(?:live-verify|judge)\/FINAL$/.test(item.key) && pipelineRoadmap.willRunTier3) {
        tier3.push(item);
        continue;
      }
      // 7. Investigation block
      if (item.key.startsWith('investigate/') && investigation) {
        inv.push(item);
        continue;
      }
      // 8. Genuine orphan / unattached fallback
      unattached.push(item);
    }

    return {
      stage1PlanningBlockedSessions: stage1,
      milestoneBlockedSessionsById: byMsPlan,
      packetBlockedSessionsById: byPacket,
      milestoneVerifyBlockedSessionsById: byMsVerify,
      tier3VerifyBlockedSessions: tier3,
      investigationBlockedSessions: inv,
      unattachedExecutionBlockedSessions: unattached,
    };
  }, [blockedSessions, packets, milestoneTimeline.milestones, pipelineRoadmap.willRunTier3, investigation]);

  const escalatedMilestoneById = useMemo(
    () => new Map(escalatedMilestones.map(item => [item.id, item])),
    [escalatedMilestones],
  );

  const renderMilestoneTriageCard = (msItem: (typeof escalatedMilestones)[number]) => {
    const guidanceVal = milestoneGuidance[msItem.id] ?? msItem.existingGuidance;
    const errText = milestoneErrors[msItem.id] ?? '';
    const latestJudgeTrace = [...snap.traces]
      .reverse()
      .find(tr => tr.role === 'judge' && tr.scope === msItem.id) ?? null;

    const runMilestoneTriage = async (action: 'remediate' | 'retry' | 'accept') => {
      const defaultReasons: Record<'remediate' | 'retry' | 'accept', string> = {
        remediate: isZh
          ? '人工授权跳过冗余复验，直接针对已定位代码缺陷生成补漏包修复后再终验'
          : 'Human authorized direct remediation packet for located defects before re-verification',
        retry: isZh
          ? (msItem.isFinal
              ? '人工确认后仅重新执行系统终验 L3、L4 与 Judge'
              : '人工确认后仅重新执行里程碑 L2/L3、L4 与 Judge 终验')
          : (msItem.isFinal
              ? 'Human requested system final L3, L4, and Judge re-verification'
              : 'Human requested milestone gate, L4, and Judge re-verification'),
        accept: isZh
          ? (msItem.isFinal
              ? '系统终验确定性 L3 门禁已通过当前 HEAD，人工签核完成任务'
              : '里程碑确定性 L2/L3 门禁已通过当前 HEAD，人工签核关闭里程碑')
          : (msItem.isFinal
              ? 'System final deterministic L3 gate passed on current HEAD; human signed off to accept'
              : 'Milestone deterministic L2/L3 gate passed on current HEAD; human signed off to accept'),
      };
      const reasonText =
        action === 'accept'
          ? (guidanceVal.trim() || defaultReasons.accept)
          : defaultReasons[action];
      setMilestoneErrors(prev => {
        const next = { ...prev };
        delete next[msItem.id];
        return next;
      });
      const res = await store.triageMilestone(action, msItem.id, reasonText, guidanceVal);
      const ctrl = res?.['milestone-control'] ?? res?.milestoneControl;
      if (res?.ok && (ctrl ? ctrl.applied !== false : true)) {
        if (action === 'remediate' || action === 'retry' || res?.state?.status !== 'completed') {
          await store.startRun();
        }
      } else {
        const msg =
          ctrl?.message ||
          (typeof res?.error === 'string' ? res.error : '') ||
          (isZh ? '处置请求未生效，请刷新状态后重试。' : 'Acceptance triage action was not applied.');
        setMilestoneErrors(prev => ({ ...prev, [msItem.id]: msg }));
      }
    };

    return (
      <TriageCard
        key={`milestone-${msItem.id}`}
        testId={`milestone-triage-card-${msItem.id}`}
        tone="warn"
        headerLeft={
          <>
            <span className={styles.packetId}>{msItem.id}</span>
            <strong style={{ fontSize: 13 }}>
              {msItem.isFinal
                ? (isZh ? '系统终验待处置' : 'System Final Acceptance Triage')
                : (isZh ? '里程碑终验待处置' : 'Milestone Verification Triage')}
            </strong>
            <span className={`${styles.pill} ${msItem.gatePassed ? styles.pillSuccess : styles.pillDanger}`}>
              {msItem.gatePassed
                ? (isZh ? '门禁已通过' : 'Gate Passed')
                : (isZh ? '门禁未通过' : 'Gate Failed')}
            </span>
            {msItem.judgeVerdict && (
              <span className={`${styles.pill} ${styles.pillWarn}`}>
                {`Judge: ${msItem.judgeVerdict}${msItem.judgeScore !== null ? ` · ${msItem.judgeScore.toFixed(2)}` : ''}`}
              </span>
            )}
            {msItem.resolvedFindings.length > 0 && (
              <span className={`${styles.pill} ${styles.pillSuccess}`}>
                {isZh ? `已闭合 ${msItem.resolvedFindings.length} 项` : `${msItem.resolvedFindings.length} resolved`}
              </span>
            )}
          </>
        }
        headerRight={
          latestJudgeTrace ? (
            <button
              type="button"
              className={styles.linkBtn}
              onClick={() =>
                store.drillIntoNode(msItem.id, {
                  traceId: latestJudgeTrace.id,
                  sessionKey: latestJudgeTrace.key,
                })
              }
            >
              {isZh ? '查看裁决记录 →' : 'Inspect Judge trace →'}
            </button>
          ) : null
        }
        body={
          <>
            {msItem.inboxReason && msItem.judgeReasons.length === 0 && msItem.actionableFindings.length === 0 && (
              <div style={{ fontSize: 12.5, color: 'var(--fw-text)', lineHeight: 1.55 }}>
                {msItem.inboxReason}
              </div>
            )}

            {msItem.identityError && (
              <div style={{ fontSize: 12, color: 'var(--fw-danger)', lineHeight: 1.5 }}>
                {msItem.identityError}
              </div>
            )}

            {msItem.liveVerifyError && (
              <div
                data-testid={`milestone-live-verify-error-${msItem.id}`}
                style={{ fontSize: 12, color: 'var(--fw-danger)', lineHeight: 1.5 }}
              >
                {isZh ? `L4 实机验收错误：${msItem.liveVerifyError}` : `L4 live verification error: ${msItem.liveVerifyError}`}
              </div>
            )}

            {msItem.failedCommands.length > 0 && (
              <div data-testid={`milestone-failed-cmds-${msItem.id}`} style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                {msItem.failedCommands.map((fc, idx) => (
                  <div key={`${fc.level}-${idx}`} className={styles.findingItem}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                      <span className={`${styles.pill} ${styles.pillDanger}`}>{fc.level}</span>
                      <code style={{ fontSize: 11 }}>{fc.cmd}</code>
                      {fc.exitCode !== null && (
                        <span style={{ fontSize: 11, color: 'var(--fw-danger)' }}>exit {fc.exitCode}</span>
                      )}
                    </div>
                    {fc.outputTail && (
                      <pre
                        style={{
                          margin: '4px 0 0',
                          fontSize: 11,
                          fontFamily: 'var(--fw-mono)',
                          whiteSpace: 'pre-wrap',
                          wordBreak: 'break-word',
                          color: 'var(--fw-text-muted)',
                        }}
                      >
                        {fc.outputTail}
                      </pre>
                    )}
                  </div>
                ))}
              </div>
            )}

            {msItem.actionableFindings.length > 0 && (
              <div data-testid={`milestone-actionable-findings-${msItem.id}`} style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12 }}>
                <strong style={{ fontSize: 12, color: 'var(--fw-danger)' }}>
                  {isZh
                    ? `未闭合代码缺陷 (${msItem.actionableFindings.length} 项)`
                    : `Open code defects (${msItem.actionableFindings.length})`}
                </strong>
                {msItem.actionableFindings.map((f, idx) => (
                  <div key={String(f.id ?? idx)} className={styles.findingItem}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                      <span className={`${styles.pill} ${f.severity === 'blocker' ? styles.pillDanger : styles.pillWarn}`}>
                        {String(f.severity || 'major')}
                      </span>
                      {Boolean(f.id) && <code>{String(f.id)}</code>}
                      {Boolean(f.target) && <code style={{ fontSize: 11 }}>{String(f.target)}</code>}
                    </div>
                    {Boolean(f.evidence) && (
                      <div style={{ color: 'var(--fw-text)', marginTop: 2 }}>{String(f.evidence)}</div>
                    )}
                    {Boolean(f.fix) && (
                      <div style={{ color: 'var(--fw-text-muted)', fontSize: 11.5, marginTop: 2 }}>
                        {isZh ? '要求修复：' : 'Fix: '}
                        {String(f.fix)}
                      </div>
                    )}
                  </div>
                ))}
              </div>
            )}

            {msItem.awaitingReverifyFindings.length > 0 && (
              <details className={styles.recoveryDetails} data-testid={`milestone-awaiting-reverify-${msItem.id}`}>
                <summary>
                  {isZh
                    ? `待复验缺陷（修复包 ${msItem.patchedPacketId} 已合入，共 ${msItem.awaitingReverifyFindings.length} 项）`
                    : `Awaiting re-verification (${msItem.patchedPacketId} merged, ${msItem.awaitingReverifyFindings.length} item(s))`}
                </summary>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 6, fontSize: 12 }}>
                  {msItem.awaitingReverifyFindings.map((f, idx) => (
                    <div key={String(f.id ?? idx)} className={styles.findingItem}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                        <span className={`${styles.pill} ${styles.pillSuccess}`}>
                          {isZh ? '已修复待复验' : 'Patched · Re-verify'}
                        </span>
                        {Boolean(f.id) && <code>{String(f.id)}</code>}
                        {Boolean(f.target) && <code style={{ fontSize: 11 }}>{String(f.target)}</code>}
                      </div>
                      {Boolean(f.evidence) && (
                        <div style={{ color: 'var(--fw-text-muted)', marginTop: 2 }}>{String(f.evidence)}</div>
                      )}
                    </div>
                  ))}
                </div>
              </details>
            )}

            {msItem.verificationGapFindings.length > 0 && (
              <details className={styles.recoveryDetails} data-testid={`milestone-verification-gaps-${msItem.id}`}>
                <summary>
                  {isZh
                    ? `验证环境 / 沙箱缺口 (${msItem.verificationGapFindings.length} 项，非代码缺陷)`
                    : `Verification / environment gaps (${msItem.verificationGapFindings.length})`}
                </summary>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 6, fontSize: 12 }}>
                  {msItem.verificationGapFindings.map((f, idx) => (
                    <div key={String(f.id ?? idx)} className={styles.findingItem}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                        <span className={`${styles.pill} ${styles.pillWarn}`}>verification-gap</span>
                        {Boolean(f.id) && <code>{String(f.id)}</code>}
                        {Boolean(f.target) && <code style={{ fontSize: 11 }}>{String(f.target)}</code>}
                      </div>
                      {Boolean(f.evidence) && (
                        <div style={{ color: 'var(--fw-text-muted)', marginTop: 2 }}>{String(f.evidence)}</div>
                      )}
                    </div>
                  ))}
                </div>
              </details>
            )}

            {msItem.judgeError && msItem.judgeReasons.length === 0 && (
              <div style={{ fontSize: 12, color: 'var(--fw-danger)', lineHeight: 1.5 }}>
                {isZh ? `Judge 错误：${msItem.judgeError}` : `Judge error: ${msItem.judgeError}`}
              </div>
            )}

            {msItem.judgeReasons.length > 0 && (
              msItem.actionableFindings.length > 0 ? (
                <details className={styles.recoveryDetails} data-testid={`milestone-judge-reasons-${msItem.id}`}>
                  <summary>{isZh ? `查看完整 Judge 裁决说明 (${msItem.judgeReasons.length} 条)` : `View full Judge reasons (${msItem.judgeReasons.length})`}</summary>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 6, fontSize: 12 }}>
                    {msItem.judgeReasons.map((reason, idx) => (
                      <div key={idx} className={styles.findingItem}>
                        {reason}
                      </div>
                    ))}
                  </div>
                </details>
              ) : (
                <div data-testid={`milestone-judge-reasons-${msItem.id}`} style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12 }}>
                  <strong style={{ fontSize: 12, color: 'var(--fw-danger)' }}>
                    {isZh ? 'Judge 裁决理由' : 'Judge reasons'}
                  </strong>
                  {msItem.judgeReasons.map((reason, idx) => (
                    <div key={idx} className={styles.findingItem}>
                      {reason}
                    </div>
                  ))}
                </div>
              )
            )}
          </>
        }
        noteInput={
          <input
            type="text"
            className={styles.input}
            style={{ width: '100%' }}
            data-testid={`milestone-triage-guidance-${msItem.id}`}
            value={guidanceVal}
            onChange={e => setMilestoneGuidance(prev => ({ ...prev, [msItem.id]: e.target.value }))}
            placeholder={
              isZh
                ? '可选：补充修复要求（点「按缺陷修复并复验」时直接喂给补漏包），或给 Judge 的范围指导 / 签核说明…'
                : 'Optional: fix guidance for remediation packet, scope guidance for Judge, or sign-off note…'
            }
          />
        }
        actions={
          <>
            {msItem.hasActionableDefects ? (
              <>
                <button
                  type="button"
                  className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                  data-testid={`milestone-triage-remediate-${msItem.id}`}
                  title={
                    isZh
                      ? '跳过冗余复验，直接针对已定位代码缺陷生成补漏包修复后再重跑终验'
                      : 'Skip redundant verification and directly spawn a remediation packet for located defects before re-verifying'
                  }
                  disabled={snap.busyAction !== null}
                  onClick={() => void runMilestoneTriage('remediate')}
                >
                  {isZh ? '按缺陷修复并复验' : 'Fix Defects & Re-verify'}
                </button>
                <button
                  type="button"
                  className={`${styles.btn} ${styles.btnSm}`}
                  data-testid={`milestone-triage-retry-${msItem.id}`}
                  title={
                    isZh
                      ? '不生成补漏包，直接按当前代码与补充指导重跑 L2/L3、L4 与 Judge'
                      : 'Re-run L2/L3, L4, and Judge on current code without spawning a fix packet'
                  }
                  disabled={snap.busyAction !== null}
                  onClick={() => void runMilestoneTriage('retry')}
                >
                  {isZh ? '仅重新验证' : 'Re-verify Only'}
                </button>
              </>
            ) : (
              <>
                <button
                  type="button"
                  className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                  data-testid={`milestone-triage-retry-${msItem.id}`}
                  title={
                    isZh
                      ? '直接重跑 L2/L3、L4 与 Judge（适用于环境修复或补充范围指导后复验）'
                      : 'Re-run L2/L3, L4, and Judge verification'
                  }
                  disabled={snap.busyAction !== null}
                  onClick={() => void runMilestoneTriage('retry')}
                >
                  {isZh ? '仅重新验证' : 'Re-verify Only'}
                </button>
                {guidanceVal.trim() !== '' && (
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnSm}`}
                    data-testid={`milestone-triage-remediate-${msItem.id}`}
                    disabled={snap.busyAction !== null}
                    onClick={() => void runMilestoneTriage('remediate')}
                  >
                    {isZh ? '按指导修复并复验' : 'Fix per Guidance & Re-verify'}
                  </button>
                )}
              </>
            )}
            {msItem.gatePassed && (
              <button
                type="button"
                className={`${styles.btn} ${styles.btnSm}`}
                data-testid={`milestone-triage-accept-${msItem.id}`}
                disabled={snap.busyAction !== null}
                onClick={() => void runMilestoneTriage('accept')}
              >
                {msItem.isFinal
                  ? (isZh ? '直接通过系统终验' : 'Accept Final Acceptance')
                  : (isZh ? '直接通过里程碑' : 'Accept Milestone')}
              </button>
            )}
          </>
        }
        error={
          errText ? (
            <div data-testid={`milestone-triage-error-${msItem.id}`} style={{ fontSize: 12, color: 'var(--fw-danger)' }}>
              {errText}
            </div>
          ) : null
        }
      />
    );
  };

  const renderBlockedSessionItem = (
    item: (typeof blockedSessions)[number],
    opts?: { testIdPrefix?: string },
  ) => {
    const prefix = opts?.testIdPrefix ?? '';
    const val = abandonReasons[item.key] ?? '';
    const stageName = humanizeBlockedKey(item.key, isZh);
    const isReadOnlyRole =
      item.key.startsWith('design-plan/') ||
      item.key.startsWith('design-review/') ||
      item.key.startsWith('plan/') ||
      item.key.startsWith('plan-review/') ||
      item.key.startsWith('review/') ||
      item.key.startsWith('live-verify/') ||
      item.key.startsWith('judge/') ||
      item.key.startsWith('investigate/');
    return (
      <div key={`${prefix}${item.key}`} style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
        <div className={styles.blockedHeader}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            <span className={`${styles.pill} ${styles.pillDanger}`}>
              {isZh ? '执行中断' : t('status.blocked')}
            </span>
            <strong style={{ fontSize: 13 }}>
              {isZh
                ? `「${stageName}」意外中断，确认安全后可一键重试`
                : `${stageName} interrupted unexpectedly`}
            </strong>
          </div>
        </div>
        <div style={{ fontSize: 12.5, color: 'var(--fw-text-muted)', lineHeight: 1.55 }}>
          {isReadOnlyRole
            ? (isZh
                ? '上一次只读调用未能正常结束，引擎已自动暂停以防状态冲突（该阶段不修改业务代码）。点击右侧按钮即可清理此次中断记录并重新执行。'
                : 'The previous read-only call ended unexpectedly. Click below to clear the interrupted record and safely retry.')
            : (isZh
                ? '上一次执行调用未能正常结束，引擎已暂停保护工作区。请确认本地工作区无异常改动后，点击右侧按钮安全重试。'
                : 'The previous execution call ended unexpectedly. Confirm the workspace is safe and click below to retry.')}
        </div>
        <div
          data-testid={`${prefix}blocked-summary-${item.invocation}`}
          style={{ fontSize: 12, color: 'var(--fw-text-subtle)', lineHeight: 1.5 }}
        >
          {item.reason}
        </div>
        <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
          <input
            type="text"
            className={styles.input}
            style={{ flex: 1, minWidth: 200 }}
            data-testid={`${prefix}abandon-reason-${item.invocation}`}
            value={val}
            onChange={e => setAbandonReasons(prev => ({ ...prev, [item.key]: e.target.value }))}
            placeholder={isZh ? '备注原因（可选，留空将自动填充默认安全确认）…' : t('inspector.abandonPlaceholder')}
          />
          <button
            type="button"
            className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
            data-testid={`${prefix}abandon-submit-${item.invocation}`}
            disabled={snap.busyAction !== null}
            onClick={async () => {
              const reason =
                val.trim() ||
                'Human confirmed workspace safe and cleared interrupted invocation to retry';
              setAbandonErrors(prev => {
                const next = { ...prev };
                delete next[item.key];
                return next;
              });
              const res = await store.abandonSession(item.key, item.invocation, reason);
              const ctrl = (res?.['session-control'] ?? res?.sessionControl) as { applied?: boolean; message?: string } | undefined;
              if (res?.ok && (ctrl ? ctrl.applied !== false : true)) {
                setAbandonReasons(prev => ({ ...prev, [item.key]: '' }));
                await store.startRun();
              } else {
                const errMsg =
                  ctrl?.message ||
                  (typeof res?.error === 'string' ? res.error : '') ||
                  (isZh ? '未能清理阻塞会话，请查看引擎状态后重试。' : 'Failed to abandon blocked session.');
                setAbandonErrors(prev => ({ ...prev, [item.key]: errMsg }));
              }
            }}
          >
            {isZh ? '确认安全并重试' : 'Confirm Safe & Retry'}
          </button>
        </div>
        {abandonErrors[item.key] && (
          <div
            data-testid={`${prefix}abandon-error-${item.invocation}`}
            style={{ marginTop: 2, fontSize: 12, color: 'var(--fw-danger)', lineHeight: 1.5 }}
          >
            {abandonErrors[item.key]}
          </div>
        )}
        <details className={styles.recoveryDetails} data-testid={`${prefix}blocked-details-${item.invocation}`}>
          <summary>{isZh ? '查看技术详情' : 'Technical details'}</summary>
          <div className={styles.recoveryDetailsBody}>
            <div><strong>Session:</strong> {item.key}</div>
            <div><strong>Call ID:</strong> {item.invocation}</div>
            <div><strong>Engine:</strong> {item.reason}</div>
          </div>
        </details>
      </div>
    );
  };

  const timelineRounds = useMemo(
    () => groupPlanningTracesIntoRounds(initialPlanningTraces, isZh),
    [initialPlanningTraces, isZh],
  );

  const packetTracesMap = useMemo(() => {
    const map = new Map<string, TraceSummary[]>();
    const execRoles = new Set(['execute', 'review']);
    for (const tr of snap.traces) {
      if (!execRoles.has(tr.role) || !tr.scope) continue;
      const pktId = tr.scope.replace(/^final:/, '');
      const list = map.get(pktId) ?? [];
      list.push(tr);
      map.set(pktId, list);
    }
    for (const list of map.values()) {
      list.sort((a, b) => {
        const ta = Date.parse(a.startedAt || a.updatedAt || '') || 0;
        const tb = Date.parse(b.startedAt || b.updatedAt || '') || 0;
        return ta - tb;
      });
    }
    return map;
  }, [snap.traces]);

  const revisionsByPacket = useMemo(() => {
    const map = new Map<string, PlanScopeGroup[]>();
    for (const rev of midExecPlanRevisions) {
      if (!rev.triggerPacketId) continue;
      const list = map.get(rev.triggerPacketId) ?? [];
      list.push(rev);
      map.set(rev.triggerPacketId, list);
    }
    return map;
  }, [midExecPlanRevisions]);

  const investigationTraces = useMemo<TraceSummary[]>(() => {
    return snap.traces.filter(tr => tr.role === 'investigate');
  }, [snap.traces]);

  const traceByPacket = useMemo(() => {
    const map = new Map<string, TraceSummary>();
    for (const tr of snap.traces) {
      if (tr.scope && !map.has(tr.scope)) {
        map.set(tr.scope, tr);
      }
    }
    return map;
  }, [snap.traces]);

  const mentionTargets = useMemo<MentionTarget[]>(() => {
    const targets: MentionTarget[] = [];
    const seenKeys = new Set<string>();
    for (const p of packets) {
      const tr = traceByPacket.get(p.id) ?? null;
      const sessionKey = p.sessionKey || tr?.key || `execute/${p.id}`;
      seenKeys.add(sessionKey);
      seenKeys.add(`execute/${p.id}`);
      const pktThinking = typeof (p as Record<string, unknown>).thinking === 'string'
        ? String((p as Record<string, unknown>).thinking)
        : '';
      const modelTxt = formatModelBadge(p.model || tr?.model, pktThinking || tr?.thinking, isZh);
      const pktTraces = snap.traces.filter(item => item.scope === p.id);
      const tone = packetTone(p.status, isPacketEffectivelyRunning(p, pktTraces, snap.running));
      const titleTxt = p.title || p.goal || '';
      targets.push({
        id: p.id,
        group: 'packets',
        label: p.id,
        subtitle: [titleTxt, modelTxt].filter(Boolean).join(' · '),
        dotClass: tone.dot,
        sessionKey,
        traceId: tr?.id ?? null,
        packetId: p.id,
        pillText: `@${p.id}${isZh ? ' · 执行' : ' · Exec'}`,
        searchKey: `${p.id} ${titleTxt} ${modelTxt} execute`.toLowerCase(),
      });
    }
    for (const tr of snap.traces) {
      if (!tr.key || seenKeys.has(tr.key)) continue;
      seenKeys.add(tr.key);
      const rLabel = roleLabel(tr.role, isZh, tr.scope, tr.sessionTitle);
      const scopeTag = tr.scope ? tr.scope.replace(/^planning:/, '') : '';
      const modelTxt = formatModelBadge(tr.model, tr.thinking, isZh);
      const tone = traceTone(tr.status, tr.running);
      const shortName = scopeTag && scopeTag !== tr.role ? `${tr.role}/${scopeTag}` : tr.role;
      targets.push({
        id: tr.scope || tr.key,
        group: 'sessions',
        label: scopeTag ? `${rLabel} · ${scopeTag}` : rLabel,
        subtitle: [modelTxt || tr.harness, tr.status].filter(Boolean).join(' · '),
        dotClass: tone.dot,
        sessionKey: tr.key,
        traceId: tr.id,
        packetId: null,
        pillText: `@${shortName}`,
        searchKey: `${tr.key} ${tr.role} ${tr.scope} ${rLabel} ${modelTxt}`.toLowerCase(),
      });
    }
    return targets;
  }, [packets, traceByPacket, snap.traces, isZh]);

  const filteredMentions = useMemo(() => {
    if (mentionQuery === null) return [];
    const q = mentionQuery.trim().toLowerCase();
    if (!q) return mentionTargets;
    return mentionTargets.filter(item => item.searchKey.includes(q));
  }, [mentionQuery, mentionTargets]);

  const applyMentionTarget = (target: MentionTarget) => {
    setSelectedMention(target);
    setMainInput(prev => prev.replace(/(?:^|\s)@[^\s@]*$/, m => (m.startsWith(' ') ? ' ' : '')).trimStart());
    setMentionQuery(null);
    setMentionActiveIdx(0);
    setTimeout(() => mainTextareaRef.current?.focus(), 0);
  };

  const handleCreateFromChat = async () => {
    const goalText = newGoal.trim();
    if (!goalText || !effectiveCwd || snap.busyAction !== null) return;
    const slug = customSlug.trim() || generateSlug(goalText);
    const readPaths = readPathsText
      .split(/[\n,]+/)
      .map(s => s.trim())
      .filter(Boolean);
    const res =
      intent === 'investigate'
        ? await store.createInvestigationTask({ cwd: effectiveCwd, slug, goal: goalText, readPaths })
        : await store.createBuildTask({
            cwd: effectiveCwd,
            slug,
            goal: goalText,
            mode: intent === 'quick' ? 'quick' : planMode,
            clarifyMode: intent === 'quick' ? 'off' : clarifyMode,
            uiPrototypeMode: intent === 'quick' ? 'off' : uiPrototypeMode,
            images: selectedImages.map(item => item.path),
          });
    if (res) {
      setNewGoal('');
      setCustomSlug('');
      setReadPathsText('');
      setSelectedImages([]);
      setShowImages(false);
      setAttachMenuOpen(false);
      setAdvancedOpen(false);
    }
  };

  const handleMainSend = async () => {
    const text = mainInput.trim();
    if (!text || snap.busyAction !== null) return;

    // Structured atomic `@mention` pill routing takes highest priority
    if (selectedMention) {
      const target = selectedMention;
      setMainInput('');
      setSelectedMention(null);
      setMentionQuery(null);
      store.drillIntoNode(target.packetId || target.id, {
        traceId: target.traceId ?? null,
        sessionKey: target.sessionKey,
        packetId: target.packetId ?? null,
      });
      await store.sendSessionMessage(target.sessionKey, text);
      return;
    }

    // Legacy raw `@packetId message` direct routing fallback
    const mentionMatch = /^@([A-Za-z0-9_.:/-]+)\s+([\s\S]+)$/.exec(text);
    if (mentionMatch) {
      const targetId = mentionMatch[1]!;
      const body = mentionMatch[2]!.trim();
      const targetPacket = packets.find(p => p.id.toLowerCase() === targetId.toLowerCase());
      const targetTrace = targetPacket
        ? traceByPacket.get(targetPacket.id)
        : snap.traces.find(tr => tr.scope?.toLowerCase() === targetId.toLowerCase() || tr.key.toLowerCase() === targetId.toLowerCase() || tr.id === targetId);
      const sessionKey = targetPacket?.sessionKey || targetTrace?.key || (targetPacket ? `execute/${targetPacket.id}` : null);
      if (sessionKey) {
        setMainInput('');
        setMentionQuery(null);
        store.drillIntoNode(targetPacket?.id || targetId, {
          traceId: targetTrace?.id ?? null,
          sessionKey,
          packetId: targetPacket?.id ?? null,
        });
        await store.sendSessionMessage(sessionKey, body);
        return;
      }
    }

    setMainInput('');
    setMentionQuery(null);
    if (investigation && packets.length === 0) {
      await store.continueInvestigation(text, []);
      return;
    }
    await store.submitDesignFeedback(text);
  };

  const routingLinkLabel = useMemo(
    () => formatRoutingLinkLabel(snap, isZh, t('chat.composer.routingLink')),
    [snap, isZh, t],
  );

  // ---- Mode A: Clean DSH New-Task Chat ----
  if (isNewTaskMode) {
    const repoLabel = effectiveCwd ? effectiveCwd.replace(/\/+$/, '').split('/').pop() : t('create.cwd');

    return (
      <div className={styles.chatWorkspace} data-testid="flywheel-new-task-chat">
        <div className={styles.chatScrollArea}>
          <div className={styles.chatWelcome}>
            <div className={styles.chatWelcomeMark} aria-hidden="true">◎</div>
            <h2 style={{ margin: 0, fontSize: 20, fontWeight: 600, letterSpacing: '-0.02em' }}>
              {t('chat.newTaskTitle')}
            </h2>
            <p style={{ margin: 0, fontSize: 13, color: 'var(--fw-text-muted)', maxWidth: 520, lineHeight: 1.6 }}>
              {t('chat.newTaskSubtitle')}
            </p>

            <div className={styles.chatIntentGrid}>
              {(
                [
                  { id: 'build', title: t('create.intent.build'), desc: t('create.intent.buildDesc') },
                  { id: 'quick', title: t('create.intent.quick'), desc: t('create.intent.quickDesc') },
                  { id: 'investigate', title: t('create.intent.investigate'), desc: t('create.intent.investigateDesc') },
                ] as const
              ).map(item => (
                <button
                  key={item.id}
                  type="button"
                  className={`${styles.chatIntentBtn} ${intent === item.id ? styles.chatIntentBtnActive : ''}`}
                  onClick={() => {
                    setIntent(item.id);
                    if (item.id === 'quick') setPlanMode('quick');
                    else if (item.id === 'build' && planMode === 'quick') setPlanMode('auto');
                  }}
                >
                  <strong style={{ fontSize: 12.5 }}>{item.title}</strong>
                  <span style={{ fontSize: 11.5, color: 'var(--fw-text-muted)', lineHeight: 1.45 }}>{item.desc}</span>
                </button>
              ))}
            </div>
          </div>
        </div>

        <div className={styles.composerDock}>
          <input
            ref={newFileInputRef}
            type="file"
            accept="image/png,image/jpeg,image/webp,image/gif"
            multiple
            style={{ display: 'none' }}
            data-testid="flywheel-new-file-input"
            onChange={e => {
              if (e.target.files && e.target.files.length > 0) {
                void handleUploadNewImages(e.target.files);
                e.target.value = '';
              }
            }}
          />

          <div className={styles.composerMetaRow}>
            <div className={styles.composerMetaGroup}>
              <button
                type="button"
                className={styles.composerMetaBtn}
                onClick={() => void handlePickDirectory()}
                title={effectiveCwd || t('create.cwd')}
                data-testid="flywheel-pick-cwd"
              >
                📁 {repoLabel} ▾
              </button>
              <button
                type="button"
                className={styles.composerMetaBtn}
                onClick={() => setEditingCwd(v => !v)}
                title={t('chat.composer.manualDir')}
                aria-label={t('chat.composer.manualDir')}
              >
                ✎
              </button>
              {intent !== 'investigate' && (
                <>
                  <button
                    type="button"
                    className={styles.composerMetaBtn}
                    onClick={() =>
                      setPlanMode(m => (m === 'auto' ? 'full' : m === 'full' ? 'quick' : 'auto'))
                    }
                  >
                    ◎{' '}
                    {planMode === 'full'
                      ? t('create.mode.full')
                      : planMode === 'quick'
                        ? t('create.mode.quick')
                        : t('create.mode.auto')}{' '}
                    ▾
                  </button>
                  {intent !== 'quick' && (
                    <>
                      <button
                        type="button"
                        className={styles.composerMetaBtn}
                        data-testid="flywheel-clarify-toggle"
                        onClick={() =>
                          setClarifyMode(m => (m === 'auto' ? 'always' : m === 'always' ? 'off' : 'auto'))
                        }
                      >
                        {isZh
                          ? `需求澄清: ${clarifyMode === 'auto' ? 'JEV 智能' : clarifyMode === 'always' ? '总是开启' : '关闭'}`
                          : `Clarify: ${clarifyMode}`}
                      </button>
                      <button
                        type="button"
                        className={styles.composerMetaBtn}
                        data-testid="flywheel-uiproto-toggle"
                        onClick={() =>
                          setUiPrototypeMode(m => (m === 'auto' ? 'always' : m === 'always' ? 'off' : 'auto'))
                        }
                      >
                        {isZh
                          ? `UI 原型: ${uiPrototypeMode === 'auto' ? '前端自动' : uiPrototypeMode === 'always' ? '总是生成' : '关闭'}`
                          : `UI Mockup: ${uiPrototypeMode}`}
                      </button>
                    </>
                  )}
                </>
              )}
              <button
                type="button"
                className={styles.composerMetaBtn}
                data-testid="flywheel-new-advanced-toggle"
                onClick={() => setAdvancedOpen(v => !v)}
              >
                ⚙ {t('chat.composer.advanced')} {advancedOpen ? '▴' : '▾'}
              </button>
            </div>
            {selectedImages.length > 0 && (
              <span className={styles.pill}>🖼 {selectedImages.length}/4</span>
            )}
          </div>

          <div
            className={`${styles.composerBox}${dragging ? ` ${styles.composerBoxDrag}` : ''}`}
            onDragOver={(e: DragEvent<HTMLDivElement>) => {
              e.preventDefault();
              if (!dragging) setDragging(true);
            }}
            onDragLeave={() => setDragging(false)}
            onDrop={(e: DragEvent<HTMLDivElement>) => {
              e.preventDefault();
              setDragging(false);
              const imgs = Array.from(e.dataTransfer?.files ?? []).filter(f => f.type.startsWith('image/'));
              if (imgs.length > 0 && intent !== 'investigate') void handleUploadNewImages(imgs);
            }}
          >
            {dragging && (
              <div style={{ fontSize: 12, color: 'var(--fw-accent)', textAlign: 'center', padding: '4px 0' }}>
                {t('chat.composer.dropHint')}
              </div>
            )}

            {editingCwd && (
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, paddingBottom: 4 }}>
                <input
                  type="text"
                  className={styles.input}
                  value={cwdOverride || snap.selectedCwd}
                  onChange={e => setCwdOverride(e.target.value)}
                  placeholder="/path/to/repo"
                  data-testid="flywheel-chat-cwd-input"
                />
                <button type="button" className={`${styles.btn} ${styles.btnSm}`} onClick={() => setEditingCwd(false)}>
                  OK
                </button>
              </div>
            )}

            {advancedOpen && (
              <div className={styles.advancedPanel} data-testid="flywheel-new-advanced-panel">
                <div className={styles.advancedRow}>
                  <label className={styles.advancedField}>
                    <span>{t('create.slug')}</span>
                    <input
                      type="text"
                      className={styles.input}
                      value={customSlug}
                      onChange={e => setCustomSlug(e.target.value)}
                      placeholder="auto-generated"
                      data-testid="flywheel-new-slug-input"
                    />
                  </label>
                  {intent !== 'investigate' ? (
                    <label className={styles.advancedField}>
                      <span>{t('create.mode')}</span>
                      <select
                        className={styles.select}
                        value={planMode}
                        onChange={e => {
                          const v = e.target.value as 'auto' | 'full' | 'quick';
                          setPlanMode(v);
                          if (v === 'quick') setIntent('quick');
                          else setIntent('build');
                        }}
                      >
                        <option value="auto">{t('create.mode.auto')}</option>
                        <option value="full">{t('create.mode.full')}</option>
                        <option value="quick">{t('create.mode.quick')}</option>
                      </select>
                    </label>
                  ) : (
                    <label className={styles.advancedField}>
                      <span>{t('create.readPaths')}</span>
                      <input
                        type="text"
                        className={styles.input}
                        value={readPathsText}
                        onChange={e => setReadPathsText(e.target.value)}
                        placeholder="src/, internal/"
                        data-testid="flywheel-new-readpaths-input"
                      />
                    </label>
                  )}
                </div>
              </div>
            )}

            {selectedImages.length > 0 && (
              <div className={styles.attachThumbStrip} data-testid="flywheel-attach-strip">
                {selectedImages.map(item => (
                  <div key={item.path} className={styles.attachThumb}>
                    {item.previewUrl ? (
                      <img src={item.previewUrl} alt={item.path} className={styles.attachThumbImg} />
                    ) : (
                      <span className={styles.attachThumbIcon}>🖼</span>
                    )}
                    <span className={styles.attachThumbName} title={item.path}>
                      {item.path.split('/').pop()}
                    </span>
                    <button
                      type="button"
                      className={styles.attachThumbRemove}
                      aria-label={`remove ${item.path}`}
                      onClick={() => setSelectedImages(prev => prev.filter(p => p.path !== item.path))}
                    >
                      ×
                    </button>
                  </div>
                ))}
              </div>
            )}

            {showImages && (
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, paddingBottom: 6, borderBottom: '1px solid var(--fw-border)' }}>
                {snap.repoImages.length === 0 ? (
                  <span style={{ fontSize: 11.5, color: 'var(--fw-text-subtle)' }}>{t('create.imagesEmpty')}</span>
                ) : (
                  snap.repoImages.slice(0, 12).map(img => {
                    const active = selectedImages.some(item => item.path === img.path);
                    return (
                      <button
                        key={img.path}
                        type="button"
                        className={`${styles.jevDataChip} ${active ? styles.jevDataChipActive : ''}`}
                        onClick={() =>
                          setSelectedImages(prev =>
                            prev.some(p => p.path === img.path)
                              ? prev.filter(p => p.path !== img.path)
                              : prev.length < 4
                                ? [...prev, { path: img.path }]
                                : prev,
                          )
                        }
                      >
                        {img.path}
                      </button>
                    );
                  })
                )}
              </div>
            )}

            <textarea
              className={styles.composerTextarea}
              data-testid="flywheel-chat-input"
              rows={3}
              value={newGoal}
              onChange={e => setNewGoal(e.target.value)}
              onPaste={(e: ClipboardEvent<HTMLTextAreaElement>) => {
                if (intent === 'investigate') return;
                const imgs = Array.from(e.clipboardData?.files ?? []).filter(f => f.type.startsWith('image/'));
                if (imgs.length > 0) {
                  e.preventDefault();
                  void handleUploadNewImages(imgs);
                }
              }}
              onKeyDown={e => {
                if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  void handleCreateFromChat();
                }
              }}
              placeholder={t('chat.composer.newPlaceholder')}
            />

            <div className={styles.composerBar}>
              <div className={styles.composerTools} style={{ position: 'relative' }}>
                {intent !== 'investigate' && (
                  <>
                    <button
                      type="button"
                      className={styles.composerPlusBtn}
                      data-testid="flywheel-new-attach-btn"
                      title={t('chat.composer.imagesBtn')}
                      aria-label={t('chat.composer.imagesBtn')}
                      onClick={() => setAttachMenuOpen(v => !v)}
                    >
                      +
                    </button>
                    {attachMenuOpen && (
                      <div className={styles.attachMenu} data-testid="flywheel-attach-menu">
                        <button
                          type="button"
                          className={styles.attachMenuItem}
                          onClick={() => {
                            setAttachMenuOpen(false);
                            newFileInputRef.current?.click();
                          }}
                        >
                          🖼 {t('chat.composer.uploadLocal')}
                        </button>
                        <button
                          type="button"
                          className={styles.attachMenuItem}
                          onClick={() => {
                            setAttachMenuOpen(false);
                            setShowImages(v => !v);
                            void store.loadRepoImages(effectiveCwd || undefined);
                          }}
                        >
                          📁 {t('chat.composer.scanRepo')}
                        </button>
                      </div>
                    )}
                  </>
                )}
              </div>

              <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
                <button
                  type="button"
                  className={styles.composerMetaBtn}
                  onClick={() => store.openDrawer('settings')}
                >
                  {routingLinkLabel}
                </button>
                <button
                  type="button"
                  className={styles.composerSendBtn}
                  data-testid="flywheel-chat-send"
                  title={t('chat.composer.createSend')}
                  aria-label={t('chat.composer.createSend')}
                  disabled={!newGoal.trim() || !effectiveCwd || snap.busyAction !== null}
                  onClick={() => void handleCreateFromChat()}
                >
                  ↑
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>
    );
  }

  // ---- Mode B: Active Task Main Stream ----
  const activeRun = snap.runs.find(r => r.taskDir === snap.selectedTaskDir) ?? null;
  const userRequestText =
    resolvedPlanning?.briefOriginalRequest ||
    resolvedPlanning?.briefGoal ||
    investigation?.goal ||
    snap.state?.title ||
    snap.state?.slug ||
    activeRun?.title ||
    activeRun?.slug ||
    '';

  const mainPlaceholder =
    packets.length > 0
      ? t('chat.composer.execPlaceholder')
      : investigation
        ? t('chat.composer.invPlaceholder')
        : t('chat.composer.planPlaceholder');

  const allMilestonesClosed =
    milestoneTimeline.milestones.length > 0 &&
    milestoneTimeline.milestones.every(m => m.isClosed);
  const deliveryReady = Boolean(
    snap.delivery ||
      snap.state?.status === 'completed' ||
      snap.state?.status === 'done' ||
      (milestoneTimeline.milestones.length > 0
        ? allMilestonesClosed && (!pipelineRoadmap.willRunTier3 || pipelineRoadmap.tier3Status === 'passed')
        : packets.length > 0 && packets.every(p => ['done', 'completed', 'passed'].includes((p.status ?? '').toLowerCase()))),
  );
  const showDeliveryBlock = Boolean(deliveryReady || milestoneTimeline.milestones.length > 0);
  const deliveryStageNum = pipelineRoadmap.willRunTier3 ? 4 : 3;
  const deliveryStageTitle = isZh
    ? `阶段 ${deliveryStageNum} · 交付与 PR`
    : `Stage ${deliveryStageNum} · Delivery & Pull Requests`;

  return (
    <div className={styles.chatWorkspace} data-testid="flywheel-main-stream">
      <div className={styles.chatScrollArea} ref={mainScrollRef} onScroll={handleMainScroll}>
        <div className={styles.chatColumn}>
          {/* Right-aligned Original User Requirement Bubble */}
          {userRequestText && (
            <div className={styles.userBubbleRow} data-testid="flywheel-user-requirement">
              <div className={styles.userBubble}>
                <div>{userRequestText}</div>
                <div className={styles.userBubbleMeta}>
                  {activeRun?.repoName && <span className={styles.pill}>{activeRun.repoName}</span>}
                  {(snap.state?.mode || resolvedPlanning?.mode || activeRun?.mode) && (
                    <span className={`${styles.pill} ${styles.pillPurple}`}>
                      {snap.state?.mode || resolvedPlanning?.mode || activeRun?.mode}
                    </span>
                  )}
                  {snap.state?.slug && <span className={styles.pill}>{snap.state.slug}</span>}
                </div>
              </div>
            </div>
          )}

          {/* Stage 0: Requirements Clarification & Measurable Quality Gates */}
          {planning?.clarification && (
            <section className={styles.orchBlock} data-testid="flywheel-stage-clarify">
              <div className={styles.orchBlockHead}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                  <span className={styles.orchAvatar}>◎</span>
                  <strong style={{ fontSize: 13.5 }}>
                    {isZh ? '阶段 0 · 需求澄清与可量化质量门禁' : 'Stage 0 · Clarification & Quality Gates'}
                  </strong>
                  <span
                    className={`${styles.pill} ${
                      planning.clarification.status === 'confirmed' || planning.clarification.status === 'skipped'
                        ? styles.pillSuccess
                        : styles.pillWarn
                    }`}
                  >
                    {planning.clarification.status === 'awaiting-answers'
                      ? (isZh ? '等待你确认' : 'Awaiting Answers')
                      : planning.clarification.status === 'confirmed'
                        ? (isZh ? '已冻结约束' : 'Confirmed')
                        : (isZh ? `已跳过 (${planning.clarification['decided-by'] || 'auto'})` : 'Skipped')}
                  </span>
                </div>
              </div>

              <div className={styles.orchIndent}>
                {planning.clarification.status === 'awaiting-answers' ? (
                  <div className={styles.clarifyCard} data-testid="stage0-clarify-form" data-fw-active-focus="true">
                    {planning.clarification.summary && (
                      <div style={{ fontSize: 12.5, color: 'var(--fw-text-muted)', lineHeight: 1.55 }}>
                        {planning.clarification.summary}
                      </div>
                    )}

                    {(planning.clarification.questions ?? []).map(q => {
                      const currentVal = clarifyAnswers[q.id] ?? q.recommended ?? '';
                      return (
                        <div key={q.id} className={styles.clarifyQuestion}>
                          <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                            <strong style={{ fontSize: 12.5 }}>{q.title}</strong>
                            {q.required && <span className={styles.pill}>{isZh ? '必选' : 'Required'}</span>}
                          </div>
                          {q.rationale && (
                            <div style={{ fontSize: 11.5, color: 'var(--fw-text-subtle)' }}>{q.rationale}</div>
                          )}
                          {Array.isArray(q.options) && q.options.length > 0 ? (
                            <div className={styles.clarifyOptions}>
                              {q.options.map(opt => {
                                const active = currentVal === opt;
                                return (
                                  <button
                                    key={opt}
                                    type="button"
                                    className={`${styles.clarifyOption} ${active ? styles.clarifyOptionActive : ''}`}
                                    onClick={() => setClarifyAnswers(prev => ({ ...prev, [q.id]: opt }))}
                                  >
                                    {opt}
                                  </button>
                                );
                              })}
                            </div>
                          ) : (
                            <input
                              type="text"
                              className={styles.input}
                              value={currentVal}
                              onChange={e => setClarifyAnswers(prev => ({ ...prev, [q.id]: e.target.value }))}
                              placeholder={isZh ? '输入你的要求…' : 'Enter your answer…'}
                            />
                          )}
                        </div>
                      );
                    })}

                    {/* Measurable Objective Quality Gates */}
                    <div className={styles.clarifyQuestion}>
                      <strong style={{ fontSize: 12.5 }}>
                        {isZh ? '可量化工程质量门禁（反向驱动代码架构与可测性）' : 'Measurable Quality Gates'}
                      </strong>
                      <div className={styles.clarifyOptions}>
                        {(planning.clarification['suggested-gates'] ?? []).map(gate => {
                          const checked = selectedGates[gate] ?? true;
                          return (
                            <button
                              key={gate}
                              type="button"
                              className={`${styles.clarifyOption} ${checked ? styles.clarifyOptionActive : ''}`}
                              onClick={() => setSelectedGates(prev => ({ ...prev, [gate]: !checked }))}
                            >
                              {checked ? '✓ ' : '+ '}{gate}
                            </button>
                          );
                        })}
                      </div>
                      <input
                        type="text"
                        className={styles.input}
                        value={customGateInput}
                        onChange={e => setCustomGateInput(e.target.value)}
                        placeholder={isZh ? '追加自定义客观指标（例如：核心引擎单元测试覆盖率 100%）…' : 'Add custom objective gate…'}
                      />
                    </div>

                    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10, flexWrap: 'wrap' }}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', flex: 1 }}>
                        <input
                          type="text"
                          className={styles.input}
                          style={{ flex: 1, minWidth: 200 }}
                          value={clarifyNote}
                          onChange={e => setClarifyNote(e.target.value)}
                          placeholder={isZh ? '补充说明（可选）…' : 'Additional notes (optional)…'}
                        />
                        {planning.clarification['is-frontend-ui'] && (
                          <button
                            type="button"
                            className={styles.composerMetaBtn}
                            onClick={() =>
                              setClarifyProtoMode(m => (m === 'auto' ? 'always' : m === 'always' ? 'off' : 'auto'))
                            }
                          >
                            {isZh
                              ? `UI/UX 原型: ${clarifyProtoMode === 'off' ? '跳过' : '架构后生成交互原型'}`
                              : `UI Prototype: ${clarifyProtoMode}`}
                          </button>
                        )}
                      </div>
                      <button
                        type="button"
                        className={`${styles.btn} ${styles.btnPrimary}`}
                        data-testid="stage0-clarify-submit"
                        disabled={snap.busyAction !== null}
                        onClick={() => {
                          const finalAnswers: Record<string, string> = {};
                          for (const q of planning.clarification?.questions ?? []) {
                            const v = (clarifyAnswers[q.id] ?? q.recommended ?? '').trim();
                            if (v) finalAnswers[q.id] = v;
                          }
                          const gates = (planning.clarification?.['suggested-gates'] ?? []).filter(
                            g => (selectedGates[g] ?? true),
                          );
                          if (customGateInput.trim()) gates.push(customGateInput.trim());
                          void store.submitClarification({
                            answers: finalAnswers,
                            selectedGates: gates,
                            freeformNote: clarifyNote,
                            uiPrototypeMode: clarifyProtoMode,
                          });
                        }}
                      >
                        {isZh ? '确认需求与质量指标，开始架构设计 →' : 'Confirm & Start Design →'}
                      </button>
                    </div>
                  </div>
                ) : (
                  <details className={styles.roundGroup}>
                    <summary className={styles.roundGroupHead}>
                      <span>
                        {planning.clarification.summary ||
                          (isZh ? 'Stage 0 需求澄清已完成' : 'Stage 0 Clarification complete')}
                      </span>
                      {(planning.clarification['selected-gates']?.length ?? 0) > 0 && (
                        <span className={`${styles.pill} ${styles.pillSuccess}`}>
                          {isZh
                            ? `已锁定 ${planning.clarification['selected-gates']!.length} 条质量门禁`
                            : `${planning.clarification['selected-gates']!.length} Quality Gates`}
                        </span>
                      )}
                    </summary>
                    <div style={{ padding: '10px 14px', fontSize: 12, color: 'var(--fw-text-muted)', display: 'flex', flexDirection: 'column', gap: 6 }}>
                      {Object.entries(planning.clarification.answers ?? {}).map(([k, v]) => (
                        <div key={k}><strong>{k}:</strong> {v}</div>
                      ))}
                      {(planning.clarification['selected-gates'] ?? []).length > 0 && (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
                          {planning.clarification['selected-gates']!.map(g => (
                            <span key={g} className={`${styles.pill} ${styles.pillSuccess}`}>✓ {g}</span>
                          ))}
                        </div>
                      )}
                    </div>
                  </details>
                )}
              </div>
            </section>
          )}

          {/* Stage 1: Planning & Dual-Draft Review Block */}
          {(resolvedPlanning || initialPlanningTraces.length > 0) && (
            <section className={styles.orchBlock} data-testid="flywheel-stage-planning">
              <div className={styles.orchBlockHead}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                  <span className={styles.orchAvatar}>◎</span>
                  <strong style={{ fontSize: 13.5 }}>{t('chat.stage.planning')}</strong>
                  {resolvedPlanning?.isApproved ? (
                    <span className={`${styles.pill} ${styles.pillSuccess}`}>{t('design.approvedBadge')}</span>
                  ) : resolvedPlanning?.isBlocked ? (
                    <span className={`${styles.pill} ${styles.pillDanger}`}>{t('design.blockedBadge')}</span>
                  ) : resolvedPlanning?.needsHumanApproval ? (
                    <span className={`${styles.pill} ${styles.pillWarn}`}>{t('design.awaitingBadge')}</span>
                  ) : snap.running && packets.length === 0 ? (
                    <span className={`${styles.pill} ${styles.pillRunning}`}>{t('status.planning')}</span>
                  ) : null}
                </div>
                <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
                  {resolvedPlanning?.design?.revision && (
                    <button
                      type="button"
                      className={styles.artifactLinkChip}
                      onClick={() =>
                        void store.openArtifactPreview(
                          `planning/design-${String(resolvedPlanning.design!.revision).padStart(6, '0')}.md`,
                          { title: `design-rev${resolvedPlanning.design!.revision}.md` },
                        )
                      }
                    >
                      📄 {`planning/design-${String(resolvedPlanning.design.revision).padStart(6, '0')}.md`}
                    </button>
                  )}
                  <button
                    type="button"
                    className={styles.linkBtn}
                    onClick={() => store.openDrawer('design')}
                  >
                    {t('chat.openDesignDrawer')}
                  </button>
                </div>
              </div>

              <div className={styles.orchIndent}>
                {/* Human-Friendly Interrupted Session Recovery Card (Stage 1 root planning roles only; milestone/packet/verify sessions render inside their owning nodes) */}
                {stage1PlanningBlockedSessions.length > 0 && !snap.running && (
                  <div className={styles.blockedBanner} data-testid="main-blocked-sessions" data-fw-active-focus="true">
                    {stage1PlanningBlockedSessions.map(item => renderBlockedSessionItem(item))}
                  </div>
                )}

                {/* Unified Stage 1 Decision Card: Design Approval (G3) & Approved Ready for Next Stage (G4 — OBS-14) */}
                {(stageGate?.kind === 'design-approval' || stageGate?.kind === 'design-approved-ready') && (
                  <div
                    className={`${styles.stageGateCard} ${stageGate.tone === 'ok' ? styles.stageGateCardOk : ''}`}
                    data-testid={stageGate.kind === 'design-approval' ? 'main-approval-card' : 'main-design-approved-card'}
                  >
                    <div className={styles.blockedHeader}>
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                          <span className={`${styles.pill} ${stageGate.tone === 'ok' ? styles.pillSuccess : styles.pillWarn}`}>
                            {stageGate.badge}
                          </span>
                          <strong style={{ fontSize: 13.5 }}>{stageGate.title}</strong>
                        </div>
                        {stageGate.summary && (
                          <div style={{ fontSize: 12.5, color: 'var(--fw-text-muted)', lineHeight: 1.55 }}>
                            {stageGate.summary}
                          </div>
                        )}
                      </div>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnSm}`}
                          data-testid="stage-gate-open-design"
                          onClick={() => store.openDrawer('design')}
                        >
                          {isZh
                            ? `查看最终设计稿 (Rev #${stageGate.designRevision ?? 1})`
                            : `Inspect Final Design (Rev #${stageGate.designRevision ?? 1})`}
                        </button>
                      </div>
                    </div>

                    {stageGate.deliverables.length > 0 && (
                      <div className={styles.stageGatePills}>
                        {stageGate.deliverables.map(item => (
                          <span key={item} className={styles.pill}>{item}</span>
                        ))}
                      </div>
                    )}

                    <div className={styles.stageGateNextStrip} data-testid="stage-gate-next-step">
                      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 10, flexWrap: 'wrap' }}>
                        <div>
                          <div style={{ fontWeight: 600, color: 'var(--fw-text)' }}>
                            {isZh ? '下一步 → ' : 'Next Step → '}{stageGate.nextStepLabel}
                          </div>
                          <div style={{ color: 'var(--fw-text-muted)', marginTop: 2 }}>
                            {stageGate.nextStepDetail}
                          </div>
                        </div>
                        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                          {stageGate.kind === 'design-approval' ? (
                            <>
                              <button
                                type="button"
                                className={`${styles.btn} ${styles.btnSm}`}
                                disabled={snap.busyAction !== null}
                                onClick={() => void store.approveDesign(false)}
                              >
                                {stageGate.secondaryCtaLabel || t('design.approveOnly')}
                              </button>
                              <button
                                type="button"
                                className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                                data-testid="stage-gate-primary-cta"
                                disabled={snap.busyAction !== null}
                                onClick={() => void store.approveDesign(true)}
                              >
                                {stageGate.primaryCtaLabel} →
                              </button>
                            </>
                          ) : (
                            <>
                              {stageGate.secondaryCtaLabel && (
                                <button
                                  type="button"
                                  className={`${styles.btn} ${styles.btnSm}`}
                                  data-testid="stage-gate-skip-proto-cta"
                                  disabled={snap.busyAction !== null}
                                  onClick={() => void store.skipUIPrototype()}
                                >
                                  {stageGate.secondaryCtaLabel}
                                </button>
                              )}
                              <button
                                type="button"
                                className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                                data-testid="stage-gate-primary-cta"
                                disabled={snap.busyAction !== null}
                                onClick={() => void store.startRun('auto')}
                              >
                                {stageGate.primaryCtaLabel} →
                              </button>
                            </>
                          )}
                        </div>
                      </div>
                    </div>

                    {stageGate.supportsInlineFeedback && (
                      <div className={styles.stageGateFeedbackRow}>
                        <input
                          type="text"
                          className={styles.input}
                          style={{ flex: 1, minWidth: 220 }}
                          data-testid="stage-gate-feedback-input"
                          value={stageGateFeedback}
                          onChange={e => setStageGateFeedback(e.target.value)}
                          onKeyDown={async e => {
                            if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing && stageGateFeedback.trim()) {
                              e.preventDefault();
                              const text = stageGateFeedback.trim();
                              setStageGateFeedback('');
                              await store.submitDesignFeedback(text);
                            }
                          }}
                          placeholder={stageGate.feedbackPlaceholder}
                        />
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnSm}`}
                          data-testid="stage-gate-feedback-submit"
                          disabled={!stageGateFeedback.trim() || snap.busyAction !== null}
                          onClick={async () => {
                            const text = stageGateFeedback.trim();
                            if (!text) return;
                            setStageGateFeedback('');
                            await store.submitDesignFeedback(text);
                          }}
                        >
                          {stageGate.feedbackSubmitLabel}
                        </button>
                      </div>
                    )}
                  </div>
                )}

                {/* Explicit Dual-Draft Partial-Failure Decision Card (Single Source of Truth: state.planning['partial-draft'] — OBS-13) */}
                {stageGate?.kind === 'partial-draft' && stageGate.partialMeta && (
                  <div className={styles.partialBanner} data-testid="main-dual-draft-partial">
                    <div className={styles.blockedHeader}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                        <span className={`${styles.pill} ${stageGate.isQuotaError ? styles.pillDanger : styles.pillWarn}`}>
                          {stageGate.badge}
                        </span>
                        <strong style={{ fontSize: 13 }}>{stageGate.title}</strong>
                      </div>
                      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnSm}`}
                          onClick={() => {
                            store.setDesignView('side-by-side');
                            store.openDrawer('design');
                          }}
                        >
                          {t('design.partialInspectDraft')}
                        </button>
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                          data-testid="main-partial-proceed-single"
                          disabled={snap.busyAction !== null}
                          onClick={() => void store.retryPlanning({ draftMode: 'single' })}
                        >
                          {t('design.partialProceedSingle')}
                        </button>
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnSm}`}
                          data-testid="main-partial-retry-dual"
                          disabled={snap.busyAction !== null}
                          onClick={() => void store.retryPlanning({ draftMode: 'dual' })}
                        >
                          {t('design.partialRetryDual')}
                        </button>
                      </div>
                    </div>
                    <div className={styles.blockedMetaGrid}>
                      <span>
                        {t('design.partialCompleted')}:{' '}
                        <strong>
                          {stageGate.partialMeta.completedSide === 'secondary'
                            ? `${t('design.secondaryDraft')} (${stageGate.partialMeta.secondaryModel || candidateLabels.secondaryModel || 'secondary'})`
                            : `${t('design.primaryDraft')} (${stageGate.partialMeta.primaryModel || candidateLabels.primaryModel || 'primary'})`}
                        </strong>
                      </span>
                      <span>
                        {t('design.partialFailed')}:{' '}
                        <strong>
                          {stageGate.partialMeta.failedSide === 'primary'
                            ? `${t('design.primaryDraft')} (${stageGate.partialMeta.primaryModel || candidateLabels.primaryModel || 'primary'})`
                            : `${t('design.secondaryDraft')} (${stageGate.partialMeta.secondaryModel || candidateLabels.secondaryModel || 'secondary'})`}
                        </strong>
                      </span>
                    </div>
                    {stageGate.summary && (
                      <div className={styles.blockedReasonBox}>{stageGate.summary}</div>
                    )}
                  </div>
                )}

                {/* Planning Blocked or Interrupted Request Recovery Card (with QUOTA awareness & inline guidance input) */}
                {!isPartialDualDraft &&
                  (resolvedPlanning?.isBlocked || (!snap.running && Boolean(retryTarget.cancellableRequestId))) &&
                  !(
                    !snap.running &&
                    retryTarget.scope === 'milestone' &&
                    milestoneTimeline.milestones.some(m => m.hasBlockedPlanning && m.id === retryTarget.scopeId)
                  ) && (
                  <div className={styles.blockedBanner} data-testid="main-planning-blocked">
                    <div className={styles.blockedHeader}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                        <span className={`${styles.pill} ${styles.pillDanger}`}>
                          {stageGate?.kind === 'planning-blocked'
                            ? stageGate.badge
                            : resolvedPlanning?.isBlocked
                              ? t('design.blockedBadge')
                              : (isZh ? '规划已中断' : 'Planning Interrupted')}
                        </span>
                        <strong style={{ fontSize: 13 }}>
                          {stageGate?.kind === 'planning-blocked'
                            ? stageGate.title
                            : resolvedPlanning?.isBlocked
                              ? t('design.blockedTitle')
                              : (isZh ? `检测到未完成的规划请求 (${retryTarget.cancellableRequestId})` : `Interrupted planning request (${retryTarget.cancellableRequestId})`)}
                        </strong>
                      </div>
                      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                        {retryTarget.cancellableRequestId && (
                          <button
                            type="button"
                            className={`${styles.btn} ${styles.btnSm}`}
                            data-testid="main-planning-cancel-btn"
                            disabled={snap.busyAction !== null}
                            onClick={() => void store.cancelPlanningRequest(retryTarget.cancellableRequestId)}
                          >
                            {isZh ? '取消中断规划请求' : 'Cancel Interrupted Request'}
                          </button>
                        )}
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                          data-testid="main-planning-retry-btn"
                          disabled={snap.busyAction !== null}
                          onClick={() => void store.retryPlanning()}
                        >
                          {formatRetryPlanningLabel(retryTarget, isZh)}
                        </button>
                      </div>
                    </div>
                    {resolvedPlanning?.reason && (
                      <div className={styles.blockedReasonBox}>{resolvedPlanning.reason}</div>
                    )}
                    <div className={styles.stageGateFeedbackRow}>
                      <input
                        type="text"
                        className={styles.input}
                        style={{ flex: 1, minWidth: 220 }}
                        data-testid="main-planning-blocked-feedback"
                        value={stageGateFeedback}
                        onChange={e => setStageGateFeedback(e.target.value)}
                        placeholder={isZh ? '需要补充约束或调整方向？输入意见后将附带意见重新规划…' : 'Add constraints or guidance and replan…'}
                      />
                      <button
                        type="button"
                        className={`${styles.btn} ${styles.btnSm}`}
                        disabled={!stageGateFeedback.trim() || snap.busyAction !== null}
                        onClick={async () => {
                          const text = stageGateFeedback.trim();
                          if (!text) return;
                          setStageGateFeedback('');
                          await store.submitDesignFeedback(text);
                        }}
                      >
                        {isZh ? '附带意见重新规划' : 'Replan with Guidance'}
                      </button>
                    </div>
                  </div>
                )}

                {/* Chronological Round Timeline (Replaces flat card grid; auto-collapses past rounds) */}
                {timelineRounds.length > 0 && (
                  <div className={styles.roundTimeline} data-testid="planning-round-timeline">
                    {timelineRounds.map((group, gIdx) => {
                      const isLatest = gIdx === timelineRounds.length - 1;
                      const durStr = formatDurationShort(group.totalDurationMs);
                      return (
                        <details
                          key={`round-${group.round}-${group.label}`}
                          className={`${styles.roundGroup} ${group.running ? styles.runningFlowCard : ''}`}
                          open={group.running || (isLatest && milestoneTimeline.milestones.length === 0)}
                        >
                          <summary className={styles.roundGroupHead}>
                            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
                              <span
                                className={`${styles.statusDot} ${
                                  group.running ? styles.statusDotRunning : styles.statusDotSuccess
                                }`}
                              />
                              <strong>{group.label}</strong>
                              <span className={styles.pill}>
                                {isZh ? `${group.items.length} 个步骤` : `${group.items.length} steps`}
                              </span>
                            </span>
                            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, fontSize: 11.5, color: 'var(--fw-text-subtle)' }}>
                              {durStr && <span>{isZh ? `用时 ${durStr}` : durStr}</span>}
                              {group.running && (
                                <span className={`${styles.pill} ${styles.pillRunning}`}>{t('traces.liveBadge')}</span>
                              )}
                            </span>
                          </summary>
                          <div className={styles.roundStepsList}>
                            {group.items.map(tr => {
                              const baseTone = traceTone(tr.status, tr.running);
                              const revSig = parseReviewStepSignal(tr, isZh);
                              const isReviewRevision =
                                !tr.running &&
                                (tr.role === 'design-review' || tr.role === 'plan-review' || tr.role === 'ui-prototype-review') &&
                                revSig.tone === 'warn';
                              const tone = isReviewRevision
                                ? { dot: styles.statusDotWarn, pill: styles.pillWarn }
                                : baseTone;
                              const locStatus = formatLocalizedStepStatus(tr.status, tr.running, isZh);
                              const badgeText = tr.running
                                ? t('traces.liveBadge')
                                : isReviewRevision
                                  ? (isZh ? `↺ ${revSig.verdictLabel || '退回修订'}` : `↺ ${revSig.verdictLabel || 'Revised'}`)
                                  : locStatus.label;
                              const timeStr = formatClock(tr.startedAt || tr.updatedAt);
                              const stepDur = formatDurationShort(tr.durationMs);
                              return (
                                <button
                                  key={tr.id}
                                  type="button"
                                  className={`${styles.roundStepRow} ${tr.running ? styles.runningFlowCard : ''}`}
                                  data-testid={`agent-card-${tr.id}`}
                                  onClick={() =>
                                    store.drillIntoNode(tr.scope || tr.role, {
                                      traceId: tr.id,
                                      sessionKey: tr.key,
                                    })
                                  }
                                >
                                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                                    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 7, fontWeight: 600, fontSize: 12.5 }}>
                                      <span className={`${styles.statusDot} ${tone.dot}`} />
                                      <span>{roleLabel(tr.role, isZh, tr.scope, tr.sessionTitle, group.round)}</span>
                                      {tr.model && (
                                        <span className={styles.pill} title={tr.model}>
                                          {formatModelBadge(tr.model, tr.thinking, isZh)}
                                        </span>
                                      )}
                                    </span>
                                    <span className={`${styles.pill} ${tone.pill}`}>
                                      {badgeText}
                                    </span>
                                  </div>
                                  <div style={{ fontSize: 12, color: 'var(--fw-text-muted)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                    {tr.preview || tr.errorSummary || (tr.running ? t('design.liveWaiting') : '—')}
                                  </div>
                                  <div className={styles.roundStepMeta}>
                                    <span>
                                      {timeStr ? `${timeStr}` : ''}
                                      {timeStr && stepDur ? ' · ' : ''}
                                      {stepDur ? (isZh ? `耗时 ${stepDur}` : stepDur) : ''}
                                    </span>
                                    <span style={{ color: 'var(--fw-accent)', fontWeight: 500 }}>
                                      {t('chat.enterSession')} →
                                    </span>
                                  </div>
                                </button>
                              );
                            })}
                          </div>
                        </details>
                      );
                    })}
                  </div>
                )}
              </div>
            </section>
          )}

          {/* Stage 1.5: Independent UI/UX Visual & Interactive Prototype Preview (Always visible upfront in roadmap when enabled!) */}
          {(pipelineRoadmap.willRunUIPrototype || planning?.['ui-prototype'] || planning?.phase === 'prototyping') && (
            <section className={styles.orchBlock} data-testid="flywheel-stage-uiproto">
              <div className={styles.orchBlockHead}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                  <span className={styles.orchAvatar}>◎</span>
                  <strong style={{ fontSize: 13.5 }}>
                    {planning?.['ui-prototype']
                      ? planning.phase === 'prototyping'
                        ? (isZh
                            ? `阶段 1.5 · UI/UX 交互与视觉原型 (正在修订 Rev #${planning['ui-prototype'].revision + 1}…)`
                            : `Stage 1.5 · UI/UX Interactive Prototype (Revising Rev #${planning['ui-prototype'].revision + 1}…)`)
                        : (isZh
                            ? `阶段 1.5 · UI/UX 交互与视觉原型 (Rev #${planning['ui-prototype'].revision})`
                            : `Stage 1.5 · UI/UX Interactive Prototype (Rev #${planning['ui-prototype'].revision})`)
                      : (isZh ? '阶段 1.5 · UI/UX 交互与视觉原型' : 'Stage 1.5 · UI/UX Interactive Prototype')}
                  </strong>
                  <span
                    className={`${styles.pill} ${
                      pipelineRoadmap.uiPrototypeStatus === 'approved'
                        ? styles.pillSuccess
                        : pipelineRoadmap.uiPrototypeStatus === 'awaiting-approval'
                          ? styles.pillWarn
                          : pipelineRoadmap.uiPrototypeStatus === 'skipped' || pipelineRoadmap.uiPrototypeStatus === 'pending'
                            ? ''
                            : pipelineRoadmap.uiPrototypeStatus === 'paused'
                              ? styles.pillDanger
                              : styles.pillRunning
                    }`}
                  >
                    {pipelineRoadmap.uiPrototypeStatus === 'approved'
                      ? (isZh ? '视觉稿已批准' : 'Approved')
                      : pipelineRoadmap.uiPrototypeStatus === 'awaiting-approval'
                        ? (isZh ? '等待你预览拍板' : 'Awaiting Approval')
                        : pipelineRoadmap.uiPrototypeStatus === 'skipped'
                          ? (isZh ? '已跳过' : 'Skipped')
                          : pipelineRoadmap.uiPrototypeStatus === 'pending'
                            ? (isZh ? '待开始' : 'Pending')
                            : pipelineRoadmap.uiPrototypeStatus === 'paused'
                              ? (isZh ? '生成异常已暂停' : 'Paused')
                              : planning?.['ui-prototype']
                                ? (isZh ? `按人工意见修订 Rev #${planning['ui-prototype'].revision + 1}…` : `Revising Rev #${planning['ui-prototype'].revision + 1}…`)
                                : (isZh ? '生成原型中…' : 'Generating…')}
                  </span>
                  {Array.isArray(planning?.['ui-prototype']?.feedback) && planning['ui-prototype']!.feedback!.length > 0 && (
                    <button
                      type="button"
                      className={`${styles.pill} ${styles.pillWarn}`}
                      data-testid="uiproto-feedback-pill"
                      style={{ cursor: 'pointer', border: 'none' }}
                      title={planning['ui-prototype']!.feedback!.join(' / ')}
                      onClick={() => {
                        if (snap.uiPrototypeHtml) {
                          store.openInlineHtmlPreview(
                            isZh
                              ? `UI/UX 交互原型 (Rev #${planning?.['ui-prototype']?.revision ?? 1})`
                              : `UI/UX Prototype (Rev #${planning?.['ui-prototype']?.revision ?? 1})`,
                            planning?.['ui-prototype']?.['html-file'] || snap.uiPrototypeFile || 'ui-prototypes/ui-prototype-000001.html',
                            snap.uiPrototypeHtml,
                            false,
                            true,
                          );
                        } else {
                          store.openRightSidebarTab('preview');
                        }
                      }}
                    >
                      💬 {isZh ? `含 ${planning['ui-prototype']!.feedback!.length} 条人工修订意见` : `${planning['ui-prototype']!.feedback!.length} feedback item(s)`}
                    </button>
                  )}
                </div>
                {snap.uiPrototypeHtml && (
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                    <button
                      type="button"
                      className={styles.linkBtn}
                      data-testid="uiproto-open-right-pane"
                      onClick={() =>
                        store.openInlineHtmlPreview(
                          isZh
                            ? `UI/UX 交互原型 (Rev #${planning?.['ui-prototype']?.revision ?? 1})`
                            : `UI/UX Prototype (Rev #${planning?.['ui-prototype']?.revision ?? 1})`,
                          planning?.['ui-prototype']?.['html-file'] || snap.uiPrototypeFile || 'ui-prototypes/ui-prototype-000001.html',
                          snap.uiPrototypeHtml,
                          false,
                          true,
                        )
                      }
                    >
                      {isZh ? '右侧分栏预览 ◫' : 'Side preview ◫'}
                    </button>
                    <button
                      type="button"
                      className={styles.linkBtn}
                      data-testid="uiproto-expand-btn"
                      onClick={() =>
                        store.openInlineHtmlPreview(
                          isZh
                            ? `UI/UX 交互原型 (Rev #${planning?.['ui-prototype']?.revision ?? 1})`
                            : `UI/UX Prototype (Rev #${planning?.['ui-prototype']?.revision ?? 1})`,
                          planning?.['ui-prototype']?.['html-file'] || snap.uiPrototypeFile || 'ui-prototypes/ui-prototype-000001.html',
                          snap.uiPrototypeHtml,
                          true,
                          true,
                        )
                      }
                    >
                      {isZh ? '全屏放大预览 ⤢' : 'Fullscreen preview ⤢'}
                    </button>
                  </div>
                )}
              </div>

              <div className={styles.orchIndent}>
                {!planning?.['ui-prototype'] && pipelineRoadmap.uiPrototypeStatus === 'pending' ? (
                  <div className={styles.stagePlannedCard} data-testid="uiproto-pending-card">
                    <span>{pipelineRoadmap.uiPrototypePlannedDesc}</span>
                    {stageGate?.kind === 'design-approved-ready' && (
                      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnSm}`}
                          disabled={snap.busyAction !== null}
                          onClick={() => void store.skipUIPrototype()}
                        >
                          {isZh ? '跳过原型' : 'Skip'}
                        </button>
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                          disabled={snap.busyAction !== null}
                          onClick={() => void store.startRun('auto')}
                        >
                          {isZh ? '立即生成 UI 原型 →' : 'Generate Prototype →'}
                        </button>
                      </div>
                    )}
                  </div>
                ) : !planning?.['ui-prototype'] ? (
                  <div className={snap.running ? styles.protoCard : styles.blockedBanner} data-testid="uiproto-paused-card">
                    <div style={{ fontSize: 12.5, lineHeight: 1.55 }}>
                      {snap.running
                        ? (isZh
                            ? '正在根据已批准的架构设计生成离线可交互 HTML/CSS/SVG 视觉原型…'
                            : 'Generating self-contained interactive HTML/CSS/SVG UI prototype…')
                        : (planning?.reason ||
                            (isZh ? 'UI/UX 视觉原型生成未完成，请重试或跳过原型直接进入编码。' : 'UI/UX prototype paused; retry or skip to coding.'))}
                    </div>
                    {!snap.running && (
                      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', marginTop: 4 }}>
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                          data-testid="uiproto-retry-btn"
                          disabled={snap.busyAction !== null}
                          onClick={() => void store.startRun()}
                        >
                          {isZh ? '重试生成 UI 原型' : 'Retry UI Prototype'}
                        </button>
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnSm}`}
                          data-testid="uiproto-skip-btn"
                          disabled={snap.busyAction !== null}
                          onClick={() => void store.skipUIPrototype()}
                        >
                          {isZh ? '跳过原型直接编码' : 'Skip Prototype & Code'}
                        </button>
                      </div>
                    )}
                  </div>
                ) : (
                <div className={styles.protoCard}>
                  {planning['ui-prototype'].summary && (
                    <div style={{ fontSize: 12.5, color: 'var(--fw-text-muted)', lineHeight: 1.55 }}>
                      {planning['ui-prototype'].summary}
                    </div>
                  )}

                  {Array.isArray(planning['ui-prototype'].feedback) && planning['ui-prototype'].feedback!.length > 0 && (
                    <div
                      data-testid="uiproto-feedback-panel"
                      style={{
                        padding: '10px 12px',
                        borderRadius: 8,
                        background: 'var(--fw-warn-bg, rgba(245, 158, 11, 0.08))',
                        border: '1px solid var(--fw-warn-border, rgba(245, 158, 11, 0.35))',
                        display: 'flex',
                        flexDirection: 'column',
                        gap: 6,
                        fontSize: 12.5,
                      }}
                    >
                      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                        <strong>
                          💬{' '}
                          {isZh
                            ? `人工修订意见（${planning['ui-prototype'].feedback!.length} 条 · 已合入 Rev #${planning['ui-prototype'].revision}）`
                            : `Human Revision Feedback (${planning['ui-prototype'].feedback!.length} · Applied to Rev #${planning['ui-prototype'].revision})`}
                        </strong>
                        {snap.uiPrototypeRevisions.length > 1 && (
                          <div className={styles.segmented}>
                            {snap.uiPrototypeRevisions.map(rev => {
                              const active = (snap.uiPrototypeFile || planning['ui-prototype']?.['html-file']) === rev.htmlFile;
                              return (
                                <button
                                  key={rev.htmlFile}
                                  type="button"
                                  className={`${styles.segmentedBtn} ${active ? styles.segmentedBtnActive : ''}`}
                                  onClick={() => void store.loadUIPrototype(rev.htmlFile)}
                                >
                                  Rev #{rev.revision}
                                </button>
                              );
                            })}
                          </div>
                        )}
                      </div>
                      <ol style={{ margin: 0, paddingLeft: 18, display: 'flex', flexDirection: 'column', gap: 4, lineHeight: 1.55 }}>
                        {planning['ui-prototype'].feedback!.map((item, idx) => (
                          <li key={idx}>{item}</li>
                        ))}
                      </ol>
                    </div>
                  )}

                  {planning['ui-prototype']['design-tokens'] &&
                    Object.keys(planning['ui-prototype']['design-tokens']!).length > 0 && (
                      <div className={styles.protoTokensRow}>
                        {Object.entries(planning['ui-prototype']['design-tokens']!).slice(0, 12).map(([k, v]) => (
                          <span key={k} className={styles.protoTokenChip}>
                            {/^#([0-9a-f]{3,8})$|^rgb|^hsl/i.test(v) && (
                              <span className={styles.protoTokenSwatch} style={{ background: v }} />
                            )}
                            <span>{k}: {v}</span>
                          </span>
                        ))}
                      </div>
                    )}

                  {planning['ui-prototype']['html-file'] && (
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      <button
                        type="button"
                        className={styles.artifactLinkChip}
                        data-testid="uiproto-file-link"
                        onClick={() => {
                          const rel = planning['ui-prototype']!['html-file']!;
                          if (snap.uiPrototypeHtml) {
                            store.openInlineHtmlPreview(
                              rel.split('/').pop() || rel,
                              rel,
                              snap.uiPrototypeHtml,
                              false,
                              true,
                            );
                          } else {
                            void store.openArtifactPreview(rel);
                          }
                        }}
                      >
                        📄 {planning['ui-prototype']['html-file']} · {isZh ? '右侧交互预览' : 'Preview'}
                      </button>
                      <button
                        type="button"
                        className={styles.artifactLinkChip}
                        data-testid="uiproto-open-browser"
                        onClick={() => void store.openArtifactExternal(planning['ui-prototype']!['html-file']!)}
                      >
                        🌐 {isZh ? '在浏览器打开 ↗' : 'Open in browser ↗'}
                      </button>
                    </div>
                  )}

                  {snap.uiPrototypeHtml ? (
                    <div className={styles.protoFrameWrap}>
                      <HtmlPreviewFrame
                        title="UI/UX Interactive Prototype Preview"
                        html={snap.uiPrototypeHtml}
                        className={styles.protoFrame}
                        testId="uiproto-iframe"
                      />
                    </div>
                  ) : planning['ui-prototype'].status !== 'skipped' ? (
                    <div style={{ fontSize: 12, color: 'var(--fw-text-subtle)', padding: '12px 0' }}>
                      {isZh ? '正在加载交互式 HTML 视觉原型预览…' : 'Loading interactive HTML prototype preview…'}
                    </div>
                  ) : null}

                  {planning['ui-prototype'].review && (
                    <div
                      style={{
                        padding: '8px 10px',
                        borderRadius: 8,
                        background: 'var(--fw-bg)',
                        border: '1px solid var(--fw-border)',
                        fontSize: 12,
                        color: 'var(--fw-text-muted)',
                      }}
                    >
                      <strong>
                        {isZh ? '独立 UX 审查' : 'UX Review'} ({planning['ui-prototype'].review.verdict}):
                      </strong>{' '}
                      {planning['ui-prototype'].review.summary}
                    </div>
                  )}

                  {planning['ui-prototype'].status === 'awaiting-approval' && (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                      <div className={styles.stageGateNextStrip}>
                        <div style={{ fontWeight: 600, color: 'var(--fw-text)' }}>
                          {isZh
                            ? `批准后下一步 → 阶段 2 · ${pipelineRoadmap.firstMilestoneId} 实施计划拆解与编码`
                            : `Next After Approval → Stage 2 · ${pipelineRoadmap.firstMilestoneId} Implementation`}
                        </div>
                        <div style={{ color: 'var(--fw-text-muted)' }}>
                          {isZh
                            ? '批准此视觉原型后，设计 Token 与界面状态将自动注入编码契约并启动里程碑实施。'
                            : 'Approving locks visual tokens & UI states into implementation contracts and starts milestone coding.'}
                        </div>
                      </div>
                      <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
                        <input
                          type="text"
                          className={styles.input}
                          style={{ flex: 1, minWidth: 220 }}
                          value={protoFeedback}
                          onChange={e => setProtoFeedback(e.target.value)}
                          placeholder={isZh ? '对配色、布局或交互有意见？输入修改意见后重新生成原型…' : 'Request visual or layout changes…'}
                        />
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnSm}`}
                          disabled={!protoFeedback.trim() || snap.busyAction !== null}
                          onClick={async () => {
                            const text = protoFeedback.trim();
                            if (!text) return;
                            setProtoFeedback('');
                            await store.submitUIPrototypeFeedback(text);
                          }}
                        >
                          {isZh ? '提交视觉修改' : 'Revise Prototype'}
                        </button>
                      </div>
                      <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, flexWrap: 'wrap' }}>
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnSm}`}
                          disabled={snap.busyAction !== null}
                          onClick={() => void store.skipUIPrototype()}
                        >
                          {isZh ? '跳过原型直接编码' : 'Skip Prototype'}
                        </button>
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                          data-testid="uiproto-approve-btn"
                          disabled={snap.busyAction !== null}
                          onClick={() => void store.approveUIPrototype()}
                        >
                          {isZh ? '批准视觉原型并开始编码 →' : 'Approve Prototype & Code →'}
                        </button>
                      </div>
                    </div>
                  )}
                </div>
                )}
              </div>
            </section>
          )}

          {/* Investigation Block */}
          {investigation && (
            <section className={styles.orchBlock} data-testid="flywheel-stage-investigation">
              <div className={styles.orchBlockHead}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                  <span className={styles.orchAvatar}>◎</span>
                  <strong style={{ fontSize: 13.5 }}>{t('chat.stage.investigation')}</strong>
                  {investigation.status && <span className={styles.pill}>{investigation.status}</span>}
                </div>
                <div style={{ display: 'flex', gap: 6 }}>
                  {!snap.running && (
                    <button
                      type="button"
                      className={`${styles.btn} ${styles.btnSm}`}
                      disabled={snap.busyAction !== null}
                      onClick={() => void store.runInvestigation()}
                    >
                      {t('inv.run')}
                    </button>
                  )}
                </div>
              </div>

              <div className={styles.orchIndent}>
                {investigationTraces.length > 0 && (
                  <div className={styles.subAgentGrid}>
                    {investigationTraces.map(tr => {
                      const tone = traceTone(tr.status, tr.running);
                      return (
                        <button
                          key={tr.id}
                          type="button"
                          className={styles.subAgentCard}
                          onClick={() =>
                            store.drillIntoNode(tr.scope || 'investigate', { traceId: tr.id, sessionKey: tr.key })
                          }
                        >
                          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 6 }}>
                            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontWeight: 600, fontSize: 12.5 }}>
                              <span className={`${styles.statusDot} ${tone.dot}`} />
                              <span>{roleLabel(tr.role, isZh)}</span>
                            </span>
                            <span className={`${styles.pill} ${tone.pill}`}>{tr.status}</span>
                          </div>
                          <div style={{ fontSize: 11.5, color: 'var(--fw-text-muted)' }}>
                            {tr.preview || formatModelBadge(tr.model, tr.thinking, isZh) || tr.harness || '—'}
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}

                {investigation.hypotheses && investigation.hypotheses.length > 0 && (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                    {investigation.hypotheses.map((h, i) => (
                      <div key={h.id || i} className={styles.card} style={{ padding: '10px 12px' }}>
                        <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                          <strong style={{ fontSize: 12.5 }}>{h.title || h.statement || `H${i + 1}`}</strong>
                          {h.status && <span className={styles.pill}>{h.status}</span>}
                        </div>
                        {h.statement && h.title && (
                          <div style={{ fontSize: 12, color: 'var(--fw-text-muted)', marginTop: 4 }}>{h.statement}</div>
                        )}
                      </div>
                    ))}
                  </div>
                )}

                {investigation.report?.conclusion && (
                  <div className={styles.card} style={{ padding: '12px 14px' }}>
                    <strong style={{ fontSize: 12.5 }}>{t('inv.report')}</strong>
                    <div style={{ fontSize: 12.5, color: 'var(--fw-text-muted)', marginTop: 6, lineHeight: 1.6 }}>
                      {investigation.report.conclusion}
                    </div>
                  </div>
                )}

                {!snap.running && investigationBlockedSessions.length > 0 && (
                  <div
                    className={styles.blockedBanner}
                    data-testid="investigation-blocked-slot"
                    data-fw-active-focus="true"
                  >
                    {investigationBlockedSessions.map(item => renderBlockedSessionItem(item))}
                  </div>
                )}
              </div>
            </section>
          )}

          {/* Stage 2: Milestone-Nested Execution Timeline (or flat waves fallback for non-milestone tasks) */}
          {(() => {
            const renderPlanScopeCard = (rev: PlanScopeGroup, inlineInPacket = false) => {
              const durStr = formatDurationShort(rev.totalDurationMs);
              const planCount = rev.steps.filter(s => s.trace.role === 'plan').length;
              const reviewCount = rev.steps.filter(s => s.trace.role === 'plan-review').length;
              const stepBreakdownLabel =
                planCount > 0 && reviewCount > 0
                  ? (isZh ? `${planCount} 规划 + ${reviewCount} 审查` : `${planCount} plan + ${reviewCount} review`)
                  : planCount > 0
                    ? (isZh ? `${planCount} 规划 · 未审查` : `${planCount} plan · unreviewed`)
                    : (isZh ? `${rev.steps.length} 个步骤` : `${rev.steps.length} steps`);
              const cardBorderClass = rev.running
                ? styles.runningFlowCard
                : rev.tone === 'danger'
                  ? styles.planRevisionCardDanger
                  : rev.tone === 'warn'
                    ? styles.planRevisionCardWarn
                    : '';
              return (
                <details
                  key={rev.scope}
                  className={`${styles.planRevisionCard} ${cardBorderClass}`}
                  data-testid={`plan-revision-card-${rev.requestId}`}
                  data-inline-in-packet={inlineInPacket ? 'true' : undefined}
                  data-revision-tone={rev.tone}
                  open={rev.running}
                  style={inlineInPacket ? { margin: 0, background: 'var(--fw-bg-subtle)' } : undefined}
                >
                  <summary className={styles.roundGroupHead}>
                    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      <span className={`${styles.statusDot} ${semanticDotClass(rev.tone)}`} />
                      <strong>
                        {inlineInPacket
                          ? (isZh ? `局部契约修订 · ${rev.requestId}` : `Local Plan Revision · ${rev.requestId}`)
                          : rev.label}
                      </strong>
                      {rev.triggerPacketId && (
                        <span className={inlineInPacket || rev.tone === 'neutral' ? styles.pill : `${styles.pill} ${styles.pillWarn}`}>
                          {isZh ? `触发源 · ${rev.triggerPacketId}` : `From ${rev.triggerPacketId}`}
                        </span>
                      )}
                      <span className={styles.pill}>{stepBreakdownLabel}</span>
                    </span>
                    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, fontSize: 11.5, color: 'var(--fw-text-subtle)' }}>
                      {durStr && <span>{isZh ? `用时 ${durStr}` : durStr}</span>}
                      <span className={`${styles.pill} ${semanticPillClass(rev.tone)}`}>
                        {rev.running ? t('traces.liveBadge') : rev.statusLabel}
                      </span>
                    </span>
                  </summary>
                  {rev.triggerSummary && (
                    <div className={styles.planRevisionTrigger}>{rev.triggerSummary}</div>
                  )}
                  <div className={styles.roundStepsList}>
                    {rev.steps.map(step => {
                      const tr = step.trace;
                      const timeStr = formatClock(tr.startedAt || tr.updatedAt);
                      const stepDur = formatDurationShort(tr.durationMs);
                      return (
                        <button
                          key={tr.id}
                          type="button"
                          className={`${styles.roundStepRow} ${tr.running ? styles.runningFlowCard : ''}`}
                          data-testid={`agent-card-${tr.id}`}
                          data-fw-active-focus={tr.running ? 'true' : undefined}
                          onClick={() =>
                            store.drillIntoNode(tr.scope || tr.role, {
                              traceId: tr.id,
                              sessionKey: tr.key,
                            })
                          }
                        >
                          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 7, fontWeight: 600, fontSize: 12.5 }}>
                              <span className={`${styles.statusDot} ${semanticDotClass(step.tone)}`} />
                              <span>{step.title}</span>
                              {tr.model && (
                                <span className={styles.pill} title={tr.model}>
                                  {formatModelBadge(tr.model, tr.thinking, isZh)}
                                </span>
                              )}
                            </span>
                            <span className={`${styles.pill} ${semanticPillClass(step.tone)}`}>
                              {step.statusLabel}
                            </span>
                          </div>
                          <div style={{ fontSize: 12, color: 'var(--fw-text-muted)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                            {tr.preview || tr.errorSummary || (tr.running ? t('design.liveWaiting') : '—')}
                          </div>
                          <div className={styles.roundStepMeta}>
                            <span>
                              {timeStr ? `${timeStr}` : ''}
                              {timeStr && stepDur ? ' · ' : ''}
                              {stepDur ? (isZh ? `耗时 ${stepDur}` : stepDur) : ''}
                            </span>
                            <span style={{ color: 'var(--fw-accent)', fontWeight: 500 }}>
                              {t('chat.enterSession')} →
                            </span>
                          </div>
                        </button>
                      );
                    })}
                  </div>
                </details>
              );
            };

            const inboxTriageByPacketId = new Map(inboxTriagePackets.map(item => [item.packet.id, item]));

            const renderPacketTriageCard = (item: (typeof inboxTriagePackets)[number]) => {
              const pid = item.packet.id;
              const guidanceVal = triageGuidance[pid] ?? item.existingGuidance;
              const errText = triageErrors[pid] ?? '';
              const pktTraces = packetTracesMap.get(pid) ?? [];
              const latestReview = [...pktTraces].reverse().find(tr => tr.role === 'review') ?? pktTraces[pktTraces.length - 1] ?? null;

              const runTriage = async (action: 'retry' | 'replan' | 'accept') => {
                const defaultReasons: Record<'retry' | 'replan' | 'accept', string> = {
                  retry: isZh
                    ? '人工审阅后重新武装该单元重试'
                    : 'Human triaged inbox packet and re-armed for retry',
                  replan: isZh
                    ? '人工授权发起单包契约修订'
                    : 'Human authorized single-packet contract revision',
                  accept: isZh
                    ? 'L1 确定性门禁已绿，人工签核放行并提交合并'
                    : 'L1 deterministic gate green; human signed off to accept and merge',
                };
                const reasonText =
                  action === 'accept'
                    ? (guidanceVal.trim() || defaultReasons.accept)
                    : defaultReasons[action];
                setTriageErrors(prev => {
                  const next = { ...prev };
                  delete next[pid];
                  return next;
                });
                const res = await store.triagePacket(
                  action,
                  pid,
                  reasonText,
                  action === 'accept' ? undefined : guidanceVal,
                );
                const ctrl = res?.['packet-control'] ?? res?.packetControl;
                if (res?.ok && (ctrl ? ctrl.applied !== false : true)) {
                  if (action === 'retry' || action === 'accept') {
                    await store.startRun();
                  }
                } else {
                  const msg =
                    ctrl?.message ||
                    (typeof res?.error === 'string' ? res.error : '') ||
                    (isZh ? '处置请求未生效，请刷新状态后重试。' : 'Triage action was not applied.');
                  setTriageErrors(prev => ({ ...prev, [pid]: msg }));
                }
              };

              return (
                <TriageCard
                  key={pid}
                  testId={`triage-card-${pid}`}
                  tone="warn"
                  headerLeft={
                    <>
                      <span className={styles.packetId}>{pid}</span>
                      {(item.packet.title || item.packet.goal) && (item.packet.title || item.packet.goal) !== pid && (
                        <strong style={{ fontSize: 13 }}>
                          {item.packet.title || item.packet.goal}
                        </strong>
                      )}
                      <span className={`${styles.pill} ${item.l1Passed ? styles.pillSuccess : styles.pillDanger}`}>
                        {item.l1Passed
                          ? (isZh ? '测试已通过' : 'Tests Passed')
                          : (isZh ? '测试未通过' : 'Tests Failed')}
                      </span>
                      {item.resolvedFindings.length > 0 && (
                        <span className={`${styles.pill} ${styles.pillSuccess}`}>
                          {isZh ? `已闭合 ${item.resolvedFindings.length} 项` : `${item.resolvedFindings.length} resolved`}
                        </span>
                      )}
                    </>
                  }
                  headerRight={
                    latestReview ? (
                      <button
                        type="button"
                        className={styles.linkBtn}
                        onClick={() =>
                          store.drillIntoNode(pid, {
                            traceId: latestReview.id,
                            sessionKey: latestReview.key,
                            packetId: pid,
                          })
                        }
                      >
                        {isZh ? '查看最近审查记录 →' : 'Inspect latest review →'}
                      </button>
                    ) : null
                  }
                  body={
                    <>
                      <div style={{ fontSize: 12.5, color: 'var(--fw-text)', lineHeight: 1.55 }}>
                        {item.reason}
                      </div>

                      {!item.l1Passed && (item.failedL1Details.length > 0 || item.failedCommands.length > 0) && (
                        <div
                          data-testid={`triage-l1-failures-${pid}`}
                          style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12 }}
                        >
                          <strong style={{ fontSize: 12, color: 'var(--fw-danger)' }}>
                            {isZh ? 'L1 验收失败明细' : 'L1 Gate Failures'}
                          </strong>
                          {item.failedL1Details.length > 0
                            ? item.failedL1Details.map((f, idx) => (
                                <div key={idx} className={styles.findingItem}>
                                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                                    <code style={{ fontSize: 11.5 }}>{f.cmd || 'L1 check'}</code>
                                    {f.exitCode !== null && (
                                      <span className={`${styles.pill} ${styles.pillDanger}`}>exit {f.exitCode}</span>
                                    )}
                                  </div>
                                  {f.output && (
                                    <pre style={{ margin: '4px 0 0', fontSize: 11, whiteSpace: 'pre-wrap', wordBreak: 'break-word', color: 'var(--fw-text-muted)' }}>
                                      {f.output}
                                    </pre>
                                  )}
                                </div>
                              ))
                            : (
                                <div className={styles.findingItem}>
                                  <code>{item.failedCommands.join(' · ')}</code>
                                </div>
                              )}
                        </div>
                      )}

                      {item.openFindings.length > 0 ? (
                        <div
                          data-testid={`triage-findings-${pid}`}
                          style={{ display: 'flex', flexDirection: 'column', gap: 6, fontSize: 12 }}
                        >
                          <strong style={{ fontSize: 12, color: 'var(--fw-danger)' }}>
                            {isZh
                              ? `未闭合审查缺陷 (${item.openFindings.length} 项)`
                              : `Open review findings (${item.openFindings.length})`}
                          </strong>
                          {item.openFindings.map((f, idx) => (
                            <div key={String(f.id ?? idx)} className={styles.findingItem}>
                              <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                                <span className={`${styles.pill} ${f.severity === 'blocker' ? styles.pillDanger : styles.pillWarn}`}>
                                  {String(f.severity || 'major')}
                                </span>
                                {Boolean(f.id) && <code>{String(f.id)}</code>}
                                {Boolean(f.target) && <code style={{ fontSize: 11 }}>{String(f.target)}</code>}
                              </div>
                              {Boolean(f.evidence) && (
                                <div style={{ color: 'var(--fw-text)', marginTop: 2 }}>{String(f.evidence)}</div>
                              )}
                              {Boolean(f.fix) && (
                                <div style={{ color: 'var(--fw-text-muted)', fontSize: 11.5, marginTop: 2 }}>
                                  {isZh ? '要求修复：' : 'Fix: '}
                                  {String(f.fix)}
                                </div>
                              )}
                            </div>
                          ))}
                        </div>
                      ) : item.reasons.length > 0 ? (
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12 }}>
                          <strong style={{ fontSize: 12, color: 'var(--fw-danger)' }}>
                            {isZh ? '最近审查意见' : 'Latest review reasons'}
                          </strong>
                          <ul style={{ margin: 0, paddingLeft: 18, lineHeight: 1.5 }}>
                            {item.reasons.map((r, idx) => (
                              <li key={idx}>{r}</li>
                            ))}
                          </ul>
                        </div>
                      ) : null}

                      {item.advisory.length > 0 && (
                        <details className={styles.recoveryDetails}>
                          <summary>
                            {isZh ? `非阻塞建议 (${item.advisory.length} 项)` : `Non-blocking advisory (${item.advisory.length})`}
                          </summary>
                          <ul style={{ margin: '6px 0 0', paddingLeft: 18, fontSize: 12, lineHeight: 1.5 }}>
                            {item.advisory.map((a, idx) => (
                              <li key={idx}>{a}</li>
                            ))}
                          </ul>
                        </details>
                      )}
                    </>
                  }
                  noteInput={
                    <input
                      type="text"
                      className={styles.input}
                      style={{ width: '100%' }}
                      data-testid={`triage-guidance-${pid}`}
                      value={guidanceVal}
                      onChange={e => setTriageGuidance(prev => ({ ...prev, [pid]: e.target.value }))}
                      placeholder={
                        isZh
                          ? '可选：附一句给 AI 的说明或放行理由（不填可直接点下方按钮）'
                          : 'Optional: add a note for AI or sign-off reason (leave blank to click below)'
                      }
                    />
                  }
                  actions={
                    <>
                      <button
                        type="button"
                        className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                        data-testid={`triage-retry-${pid}`}
                        title={isZh ? '重新修改代码并再次审查' : 'Re-run implementation and review'}
                        disabled={snap.busyAction !== null}
                        onClick={() => void runTriage('retry')}
                      >
                        {isZh ? '重新执行' : 'Retry'}
                      </button>
                      <button
                        type="button"
                        className={`${styles.btn} ${styles.btnSm}`}
                        data-testid={`triage-replan-${pid}`}
                        title={isZh ? '交由规划师调整本步需求或验收标准' : 'Ask planner to revise this packet spec'}
                        disabled={snap.busyAction !== null}
                        onClick={() => void runTriage('replan')}
                      >
                        {isZh ? '修改要求' : 'Revise Spec'}
                      </button>
                      {item.l1Passed && (
                        <button
                          type="button"
                          className={`${styles.btn} ${styles.btnSm}`}
                          data-testid={`triage-accept-${pid}`}
                          title={isZh ? '测试已通过，跳过审查直接合并' : 'Tests passed — skip AI review and merge'}
                          disabled={snap.busyAction !== null}
                          onClick={() => void runTriage('accept')}
                        >
                          {isZh ? '直接通过' : 'Accept'}
                        </button>
                      )}
                    </>
                  }
                  error={
                    errText ? (
                      <div
                        data-testid={`triage-error-${pid}`}
                        style={{ fontSize: 12, color: 'var(--fw-danger)', lineHeight: 1.5 }}
                      >
                        {errText}
                      </div>
                    ) : null
                  }
                />
              );
            };

            const renderPacketCard = (packet: PacketNode, isRemediation = false) => {
              const tr = traceByPacket.get(packet.id) ?? null;
              const pktTraces = packetTracesMap.get(packet.id) ?? [];
              const pktRevisions = revisionsByPacket.get(packet.id) ?? [];
              const hasRunningPacketTrace = isPacketEffectivelyRunning(packet, pktTraces, snap.running);
              const hasRunningLocalRevision = pktRevisions.some(rev => rev.running);
              const tone = packetTone(packet.status, hasRunningPacketTrace, hasRunningLocalRevision);
              const locPktStatus = formatLocalizedStepStatus(packet.status, hasRunningPacketTrace, isZh, hasRunningLocalRevision);
              const needsAttention = ['failed', 'blocked', 'escalated', 'inbox'].includes((packet.status ?? '').toLowerCase());
              const pktThinking = typeof (packet as Record<string, unknown>).thinking === 'string'
                ? String((packet as Record<string, unknown>).thinking)
                : '';
              const pktModelLabel = formatModelBadge(packet.model || tr?.model, pktThinking || tr?.thinking, isZh) || packet.route;
              const inboxTriage = !snap.running ? inboxTriageByPacketId.get(packet.id) ?? null : null;
              const pktBlockedSessions = !snap.running ? packetBlockedSessionsById.get(packet.id) ?? [] : [];
              const latestReviewIdx = pktTraces.reduce((acc, item, idx) => (item.role === 'review' ? idx : acc), -1);
              const latestExecIdx = pktTraces.reduce((acc, item, idx) => (item.role === 'execute' ? idx : acc), -1);
              const latestReviewTrace = latestReviewIdx >= 0 ? pktTraces[latestReviewIdx]! : null;
              const isCompleted = ['done', 'completed', 'passed'].includes((packet.status ?? '').toLowerCase());
              const showLatestReviewHint = Boolean(
                !isCompleted &&
                !hasRunningPacketTrace &&
                latestReviewTrace &&
                latestReviewTrace.preview &&
                latestReviewIdx >= latestExecIdx,
              );
              const roleCounts: Record<string, number> = {};
              return (
                <div
                  key={packet.id}
                  data-testid={`packet-wrapper-${packet.id}`}
                  data-remediation-packet={isRemediation ? 'true' : undefined}
                  style={{ display: 'flex', flexDirection: 'column', gap: 0 }}
                >
                  <div
                    className={`${styles.packetCardShell} ${tone.shellExtra}`.trim()}
                    data-testid={`packet-shell-${packet.id}`}
                    data-fw-active-focus={hasRunningPacketTrace ? 'true' : undefined}
                  >
                    <button
                      type="button"
                      className={styles.packetCardHeadBtn}
                      data-testid={`packet-card-${packet.id}`}
                      onClick={() =>
                        store.drillIntoNode(packet.id, {
                          traceId: tr?.id ?? null,
                          sessionKey: packet.sessionKey || tr?.key || `execute/${packet.id}`,
                          packetId: packet.id,
                        })
                      }
                    >
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 4, minWidth: 0, flex: 1 }}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                          <span className={`${styles.statusDot} ${tone.dot}`} />
                          <span className={styles.packetId}>{packet.id}</span>
                          {isRemediation && (
                            <span className={`${styles.pill} ${styles.pillWarn}`}>
                              {isZh ? '验收补漏' : 'Remediation'}
                            </span>
                          )}
                          {(packet.title || packet.goal) && (packet.title || packet.goal) !== packet.id && (
                            <strong style={{ fontSize: 13, fontWeight: 500, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                              {packet.title || packet.goal}
                            </strong>
                          )}
                        </div>
                        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap', fontSize: 11.5, color: 'var(--fw-text-muted)' }}>
                          {pktModelLabel && <span title={packet.model || tr?.model || undefined}>{pktModelLabel}</span>}
                          {packet.lastError && (
                            <span style={{ color: 'var(--fw-danger)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                              {packet.lastError}
                            </span>
                          )}
                          {!packet.lastError && (tr?.preview || packet.summary) && (
                            <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                              {tr?.preview || packet.summary}
                            </span>
                          )}
                        </div>
                      </div>

                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexShrink: 0 }}>
                        <span className={`${styles.pill} ${tone.pill}`}>
                          {locPktStatus.label}
                        </span>
                        <span style={{ fontSize: 12, fontWeight: 500, color: needsAttention ? 'var(--fw-danger)' : 'var(--fw-accent)' }}>
                          {needsAttention ? t('chat.enterAction') : t('chat.enterSession')} →
                        </span>
                      </div>
                    </button>
                    {pktTraces.length > 0 && (() => {
                      // Chronologically interleave execution/review traces with mid-execution
                      // plan revisions so `计划修订` appears at its true causal slot (e.g.
                      // `执行 #3 → 计划修订 → 执行 #4`) instead of always appended at the end.
                      type StripItem =
                        | { kind: 'trace'; ts: number; order: number; tr: TraceSummary }
                        | { kind: 'revision'; ts: number; order: number; rev: PlanScopeGroup };
                      const merged: StripItem[] = [
                        ...pktTraces.map((stepTr, idx) => ({
                          kind: 'trace' as const,
                          ts: Date.parse(stepTr.startedAt || stepTr.updatedAt || '') || idx,
                          order: idx,
                          tr: stepTr,
                        })),
                        ...pktRevisions.map((rev, idx) => {
                          const firstTr = rev.items[0];
                          return {
                            kind: 'revision' as const,
                            ts: Date.parse(firstTr?.startedAt || firstTr?.updatedAt || '') || (pktTraces.length + idx),
                            order: pktTraces.length + idx,
                            rev,
                          };
                        }),
                      ].sort((a, b) => (a.ts - b.ts) || (a.order - b.order));
                      return (
                      <div className={styles.packetTimelineRow} data-testid={`packet-timeline-${packet.id}`}>
                        <div className={styles.packetTimelineStrip}>
                          {merged.map((entry, sIdx) => {
                            if (entry.kind === 'revision') {
                              const rev = entry.rev;
                              const latestRevTr = rev.items[rev.items.length - 1];
                              const revPlanCount = rev.steps.filter(s => s.trace.role === 'plan').length;
                              const revReviewCount = rev.steps.filter(s => s.trace.role === 'plan-review').length;
                              const revChipClass = rev.running
                                ? styles.packetStepChipRunning
                                : rev.tone === 'neutral'
                                  ? ''
                                  : rev.tone === 'danger'
                                    ? styles.packetStepChipFail
                                    : styles.packetStepChipWarn;
                              return (
                                <span key={rev.scope} style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                                  {sIdx > 0 && <span className={styles.packetStepArrow} aria-hidden="true">→</span>}
                                  <button
                                    type="button"
                                    className={`${styles.packetStepChip} ${revChipClass}`.trim()}
                                    data-testid={`packet-revision-link-${rev.requestId}`}
                                    title={`${rev.label} · ${revPlanCount} ${isZh ? '规划' : 'plan'} + ${revReviewCount} ${isZh ? '审查' : 'review'} · ${rev.statusLabel}`}
                                    onClick={() => {
                                      if (latestRevTr) {
                                        store.drillIntoNode(latestRevTr.scope || latestRevTr.role, {
                                          traceId: latestRevTr.id,
                                          sessionKey: latestRevTr.key,
                                        });
                                      }
                                    }}
                                  >
                                    <span>{rev.tone === 'neutral' ? '⊘' : '🔄'}</span>
                                    <span>
                                      {rev.tone === 'neutral'
                                        ? (isZh ? '计划修订 · 已取消' : 'Plan Rev · Cancelled')
                                        : (isZh ? '计划修订' : 'Plan Rev')}
                                    </span>
                                  </button>
                                </span>
                              );
                            }
                            const stepTr = entry.tr;
                            const nextEntry = merged[sIdx + 1];
                            const execDidNotAdvance =
                              stepTr.role === 'execute' &&
                              stepTr.status === 'completed' &&
                              nextEntry !== undefined &&
                              (nextEntry.kind === 'revision' ||
                                (nextEntry.kind === 'trace' && nextEntry.tr.role === 'execute'));
                            roleCounts[stepTr.role] = (roleCounts[stepTr.role] ?? 0) + 1;
                            const nth = roleCounts[stepTr.role];
                            const shortRole =
                              stepTr.role === 'execute'
                                ? (isZh ? `执行 #${nth}` : `Exec #${nth}`)
                                : (isZh ? `审查 #${nth}` : `Review #${nth}`);
                            const sig = parseReviewStepSignal(stepTr, isZh, { execDidNotAdvance });
                            const chipTone =
                              sig.tone === 'pass'
                                ? styles.packetStepChipPass
                                : sig.tone === 'fail'
                                  ? styles.packetStepChipFail
                                  : sig.tone === 'warn'
                                    ? styles.packetStepChipWarn
                                    : sig.tone === 'running'
                                      ? styles.packetStepChipRunning
                                      : '';
                            const dur = formatDurationShort(stepTr.durationMs);
                            return (
                              <span key={stepTr.id} style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                                {sIdx > 0 && <span className={styles.packetStepArrow} aria-hidden="true">→</span>}
                                <button
                                  type="button"
                                  className={`${styles.packetStepChip} ${chipTone}`}
                                  data-testid={`packet-step-${stepTr.id}`}
                                  title={`${shortRole}${sig.verdictLabel ? ` · ${sig.verdictLabel}` : ''}${stepTr.model ? ` · ${formatModelBadge(stepTr.model, stepTr.thinking, isZh)}` : ''}${dur ? ` · ${dur}` : ''}`}
                                  onClick={() =>
                                    store.drillIntoNode(packet.id, {
                                      traceId: stepTr.id,
                                      sessionKey: stepTr.key,
                                      packetId: packet.id,
                                    })
                                  }
                                >
                                  <span>{sig.icon}</span>
                                  <span>{shortRole}</span>
                                  {sig.scoreLabel && <span style={{ fontFamily: 'var(--fw-mono)', fontSize: 10.5 }}>{sig.scoreLabel}</span>}
                                  {sig.verdictLabel && <span style={{ fontSize: 10.5, fontWeight: 500 }}>{sig.verdictLabel}</span>}
                                  {dur && <span style={{ opacity: 0.72, fontSize: 10 }}>{dur}</span>}
                                </button>
                              </span>
                            );
                          })}
                        </div>
                        {showLatestReviewHint && latestReviewTrace && (
                          <div className={styles.packetLatestReviewHint} data-testid={`packet-review-hint-${packet.id}`}>
                            {latestReviewTrace.preview}
                          </div>
                        )}
                      </div>
                      );
                    })()}
                    {pktRevisions.length > 0 && (
                      <div
                        className={styles.roundTimeline}
                        data-testid={`packet-revisions-${packet.id}`}
                        style={{
                          borderTop: '1px solid var(--fw-border-subtle)',
                          padding: '8px 14px 10px',
                          gap: 6,
                        }}
                      >
                        {pktRevisions.map(rev => renderPlanScopeCard(rev, true))}
                      </div>
                    )}
                  </div>
                  {pktBlockedSessions.length > 0 && (
                    <div
                      className={styles.blockedBanner}
                      style={{ marginTop: 6 }}
                      data-testid={`packet-blocked-slot-${packet.id}`}
                      data-fw-active-focus="true"
                    >
                      {pktBlockedSessions.map(item => renderBlockedSessionItem(item))}
                    </div>
                  )}
                  {inboxTriage && (
                    <div style={{ marginTop: 6 }} data-testid={`packet-triage-slot-${packet.id}`} data-fw-active-focus="true">
                      {renderPacketTriageCard(inboxTriage)}
                    </div>
                  )}
                </div>
              );
            };

            const renderVerificationTraceRow = (
              tr: TraceSummary,
              fallbackScope: string,
              opts?: { label?: string; superseded?: boolean },
            ) => {
              const vStatus = resolveVerificationTraceStatus(tr, isZh, { superseded: opts?.superseded });
              const timeStr = formatClock(tr.startedAt || tr.updatedAt);
              const stepDur = formatDurationShort(tr.durationMs);
              const titleText = opts?.label || roleLabel(tr.role, isZh, tr.scope, tr.sessionTitle);
              return (
                <button
                  key={tr.id}
                  type="button"
                  className={`${styles.roundStepRow} ${tr.running ? styles.runningFlowCard : ''}`}
                  data-testid={`agent-card-${tr.id}`}
                  data-verification-tone={vStatus.tone}
                  data-superseded={opts?.superseded ? 'true' : undefined}
                  data-fw-active-focus={tr.running ? 'true' : undefined}
                  onClick={() =>
                    store.drillIntoNode(tr.scope || fallbackScope, {
                      traceId: tr.id,
                      sessionKey: tr.key,
                    })
                  }
                >
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 7, fontWeight: 600, fontSize: 12.5 }}>
                      <span className={`${styles.statusDot} ${semanticDotClass(vStatus.tone)}`} />
                      <span>{titleText}</span>
                      {tr.model && (
                        <span className={styles.pill} title={tr.model}>
                          {formatModelBadge(tr.model, tr.thinking, isZh)}
                        </span>
                      )}
                    </span>
                    <span className={`${styles.pill} ${semanticPillClass(vStatus.tone)}`}>
                      {tr.running ? t('traces.liveBadge') : vStatus.label}
                    </span>
                  </div>
                  <div style={{ fontSize: 12, color: 'var(--fw-text-muted)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                    {tr.preview || tr.errorSummary || (tr.running ? t('design.liveWaiting') : '—')}
                  </div>
                  <div className={styles.roundStepMeta}>
                    <span>
                      {timeStr ? `${timeStr}` : ''}
                      {timeStr && stepDur ? ' · ' : ''}
                      {stepDur ? (isZh ? `耗时 ${stepDur}` : stepDur) : ''}
                    </span>
                    <span style={{ color: 'var(--fw-accent)', fontWeight: 500 }}>
                      {t('chat.enterSession')} →
                    </span>
                  </div>
                </button>
              );
            };

            const renderVerificationRoundsList = (rounds: VerificationRoundGroup[], scopeId: string) => {
              if (rounds.length === 0) return null;
              if (rounds.length === 1) {
                const only = rounds[0]!;
                return (
                  <div className={styles.roundStepsList}>
                    {only.items.map(item =>
                      item.kind === 'trace'
                        ? renderVerificationTraceRow(item.tr, scopeId, {
                            label: only.traceLabels.get(item.tr.id),
                            superseded: only.supersededTraceIds.has(item.tr.id),
                          })
                        : renderPacketCard(item.pkt, true),
                    )}
                  </div>
                );
              }
              return (
                <div className={styles.roundTimeline} data-testid={`verify-rounds-${scopeId}`}>
                  {rounds.map(vr => {
                    const durStr = formatDurationShort(vr.totalDurationMs);
                    const cardBorderClass = vr.running
                      ? styles.runningFlowCard
                      : vr.tone === 'danger'
                        ? styles.planRevisionCardDanger
                        : vr.tone === 'warn'
                          ? styles.planRevisionCardWarn
                          : '';
                    const roundTitle =
                      scopeId === 'FINAL'
                        ? (isZh ? `第 ${vr.round} 轮 · 系统终验` : `Round ${vr.round} · System Final`)
                        : (isZh ? `第 ${vr.round} 轮 · 里程碑终验` : `Round ${vr.round} · Milestone Verification`);
                    return (
                      <details
                        key={`${scopeId}-vr-${vr.round}`}
                        className={`${styles.planRevisionCard} ${cardBorderClass}`}
                        data-testid={`verify-round-${scopeId}-${vr.round}`}
                        data-round-superseded={vr.isSuperseded ? 'true' : 'false'}
                        data-round-tone={vr.tone}
                        open={!vr.isSuperseded || vr.running}
                      >
                        <summary className={styles.roundGroupHead}>
                          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                            <span className={`${styles.statusDot} ${semanticDotClass(vr.tone)}`} />
                            <strong>{roundTitle}</strong>
                            <span className={styles.pill}>
                              {isZh ? `${vr.items.length} 个步骤` : `${vr.items.length} steps`}
                            </span>
                          </span>
                          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, fontSize: 11.5, color: 'var(--fw-text-subtle)' }}>
                            {durStr && <span>{isZh ? `用时 ${durStr}` : durStr}</span>}
                            <span className={`${styles.pill} ${semanticPillClass(vr.tone)}`}>
                              {vr.running ? t('traces.liveBadge') : vr.statusLabel}
                            </span>
                          </span>
                        </summary>
                        <div className={styles.roundStepsList}>
                          {vr.items.map(item =>
                            item.kind === 'trace'
                              ? renderVerificationTraceRow(item.tr, scopeId, {
                                  label: vr.traceLabels.get(item.tr.id),
                                  superseded: vr.supersededTraceIds.has(item.tr.id),
                                })
                              : renderPacketCard(item.pkt, true),
                          )}
                        </div>
                      </details>
                    );
                  })}
                </div>
              );
            };

            const renderWaveSection = (wave: WaveLane, keyPrefix: string, showDagButton: boolean) => {
              const doneCount = wave.items.filter(p =>
                ['done', 'completed', 'passed'].includes((p.status ?? '').toLowerCase()),
              ).length;
              const heading =
                wave.kind === 'remediation'
                  ? (isZh ? '验收补漏与修复' : 'Acceptance Remediation')
                  : t('chat.stage.execution', { n: wave.index });
              return (
                <section
                  key={`${keyPrefix}-${wave.kind}-${wave.index}`}
                  className={styles.orchBlock}
                  data-testid={wave.kind === 'remediation' ? 'flywheel-wave-remediation' : `flywheel-wave-${wave.index}`}
                >
                  <div className={styles.orchBlockHead}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                      <span className={styles.orchAvatar}>{wave.kind === 'remediation' ? '↺' : '◎'}</span>
                      <strong style={{ fontSize: 13.5 }}>{heading}</strong>
                      <span className={styles.pill}>{doneCount}/{wave.items.length}</span>
                    </div>
                    {showDagButton && (
                      <button
                        type="button"
                        className={styles.linkBtn}
                        onClick={() => store.openDrawer('dag')}
                      >
                        {t('chat.openDagDrawer')}
                      </button>
                    )}
                  </div>

                  <div className={styles.orchIndent}>
                    {wave.items.map(packet => renderPacketCard(packet, isRemediationPacketId(packet.id)))}
                  </div>
                </section>
              );
            };

            if (milestoneTimeline.milestones.length > 0) {
              return (
                <>
                  {milestoneTimeline.milestones.map((ms, msIdx) => {
                    const msWaves = groupPacketsIntoWaveLanes(ms.regularPackets, snap.state?.waves);
                    const msDur = formatDurationShort(ms.totalDurationMs);
                    const msTone: SemanticTone = ms.tone;
                    const msStatusLabel = ms.statusLabel;
                    const msPacketIds = new Set(ms.packets.map(p => p.id));
                    const standaloneLocalRevisions = ms.localRevisions.filter(
                      rev => !rev.triggerPacketId || !msPacketIds.has(rev.triggerPacketId),
                    );
                    const escalatedMsItem = !snap.running ? escalatedMilestoneById.get(ms.id) ?? null : null;
                    const msBlockedSessions = milestoneBlockedSessionsById.get(ms.id) ?? [];
                    const msVerifyBlockedSessions = !snap.running ? milestoneVerifyBlockedSessionsById.get(ms.id) ?? [] : [];
                    const msHasBlockedPacket = !snap.running && ms.packets.some(p => (packetBlockedSessionsById.get(p.id)?.length ?? 0) > 0);
                    const showPlanningSection =
                      ms.planningGroups.length > 0 || (!snap.running && (ms.hasBlockedPlanning || msBlockedSessions.length > 0));
                    const verifyRounds = buildVerificationRounds(
                      ms.verificationTraces,
                      ms.remediationPackets,
                      packetTracesMap,
                      snap.running,
                      isZh,
                    );
                    const hasActiveChildTrace =
                      ms.planningGroups.some(g => g.running) ||
                      ms.localRevisions.some(g => g.running) ||
                      ms.packets.some(p => isPacketEffectivelyRunning(p, packetTracesMap.get(p.id) ?? [], snap.running)) ||
                      ms.verificationTraces.some(t => t.running);
                    const showDeterministicGateRunning =
                      snap.running &&
                      ms.isRunning &&
                      !hasActiveChildTrace &&
                      ms.totalPackets > 0 &&
                      ms.completedPackets === ms.totalPackets;
                    const showVerificationSection =
                      verifyRounds.length > 0 ||
                      showDeterministicGateRunning ||
                      Boolean(escalatedMsItem) ||
                      msVerifyBlockedSessions.length > 0;
                    const msClass = [
                      styles.milestoneBlock,
                      ms.isRunning ? styles.runningFlowCard : '',
                      ms.isClosed ? styles.milestoneBlockClosed : '',
                      ms.tone === 'danger' && !ms.isRunning ? styles.milestoneBlockDanger : '',
                      ms.isAttention && ms.tone !== 'danger' && !ms.isRunning ? styles.milestoneBlockAttention : '',
                      ms.isPending ? styles.milestoneBlockPending : '',
                    ]
                      .filter(Boolean)
                      .join(' ');
                    const msHasInlineBlocked =
                      (!snap.running && (msBlockedSessions.length > 0 || msVerifyBlockedSessions.length > 0 || msHasBlockedPacket));
                    return (
                      <section key={`milestone-sec-${ms.id}`} className={styles.orchBlock} data-testid={`milestone-block-${ms.id}`}>
                        <details className={msClass} open={(!ms.isClosed && !ms.isPending) || msHasInlineBlocked}>
                          <summary className={styles.milestoneBlockHead}>
                            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                              <span className={`${styles.statusDot} ${semanticDotClass(msTone)}`} />
                              <span className={styles.packetId}>{ms.id}</span>
                              <strong style={{ fontSize: 13.5 }}>{ms.title}</strong>
                              {ms.totalPackets > 0 && (
                                <span className={styles.pill}>
                                  {isZh ? `${ms.completedPackets}/${ms.totalPackets} 任务包` : `${ms.completedPackets}/${ms.totalPackets} packets`}
                                </span>
                              )}
                            </span>
                            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, fontSize: 11.5, color: 'var(--fw-text-subtle)' }}>
                              {msDur && <span>{isZh ? `用时 ${msDur}` : msDur}</span>}
                              <span className={`${styles.pill} ${semanticPillClass(msTone)}`}>{msStatusLabel}</span>
                            </span>
                          </summary>
                          {(!ms.isPending || msHasInlineBlocked) && (
                            <div className={styles.milestoneBlockBody}>
                              {showPlanningSection && (
                                <div className={styles.milestoneSubSection}>
                                  <div className={styles.milestoneSubTitle}>
                                    {isZh ? '① 里程碑拆包规划与审查' : '1. Milestone Planning & Review'}
                                  </div>
                                  {ms.planningGroups.length > 0 && (
                                    <div className={styles.roundTimeline}>
                                      {ms.planningGroups.map(rev => renderPlanScopeCard(rev, false))}
                                    </div>
                                  )}
                                  {!snap.running && (ms.hasBlockedPlanning || msBlockedSessions.length > 0) && (() => {
                                    const hasCancellableMsReq =
                                      retryTarget.scope === 'milestone' &&
                                      retryTarget.scopeId === ms.id &&
                                      Boolean(retryTarget.cancellableRequestId);
                                    const canResumePacketsDirectly = hasCancellableMsReq && ms.packets.length > 0;
                                    const clearMsBlockedSessions = async (): Promise<boolean> => {
                                      for (const item of msBlockedSessions) {
                                        const res = await store.abandonSession(
                                          item.key,
                                          item.invocation,
                                          `Human confirmed read-only milestone planning recovery for ${ms.id}`,
                                        );
                                        const ctrl = (res?.['session-control'] ?? res?.sessionControl) as { applied?: boolean; message?: string } | undefined;
                                        if (!res?.ok || (ctrl && ctrl.applied === false)) {
                                          setAbandonErrors(prev => ({
                                            ...prev,
                                            [item.key]: ctrl?.message || res?.error || 'Failed to clear blocked session',
                                          }));
                                          return false;
                                        }
                                      }
                                      return true;
                                    };
                                    const msAbandonError = msBlockedSessions.map(s => abandonErrors[s.key]).find(Boolean);
                                    return (
                                      <TriageCard
                                        testId={`milestone-plan-triage-${ms.id}`}
                                        tone="danger"
                                        headerLeft={
                                          <>
                                            <span className={styles.packetId}>{ms.id}</span>
                                            <strong style={{ fontSize: 13 }}>
                                              {msBlockedSessions.length > 0
                                                ? (isZh ? '里程碑规划会话意外中断，可一键恢复' : 'Milestone Planning Session Interrupted')
                                                : ms.status === 'budget-stopped'
                                                  ? (isZh ? '里程碑拆包规划已达轮次上限' : 'Milestone Planning Round Limit')
                                                  : (isZh ? '里程碑拆包规划已阻塞' : 'Milestone Planning Blocked')}
                                            </strong>
                                            <span className={`${styles.pill} ${styles.pillDanger}`}>{ms.statusLabel}</span>
                                          </>
                                        }
                                        body={
                                          <div style={{ fontSize: 12.5, color: 'var(--fw-text)', lineHeight: 1.55, display: 'flex', flexDirection: 'column', gap: 6 }}>
                                            <div>
                                              {ms.planningBlockedDetail ||
                                                msBlockedSessions[0]?.reason ||
                                                (isZh
                                                  ? `${ms.id} 的拆包规划请求未完成并已暂停。点击下方按钮恢复并继续执行。`
                                                  : `${ms.id} planning request was blocked and paused. Recover below to continue.`)}
                                            </div>
                                            {msBlockedSessions.length > 0 && (
                                              <div style={{ fontSize: 12, color: 'var(--fw-text-muted)' }}>
                                                {isZh
                                                  ? '该阶段为只读规划调用（不修改业务代码），点击下方按钮将自动清理中断会话记录并继续。'
                                                  : 'This read-only planning call made no code edits. Click below to clear the interrupted session record and continue.'}
                                              </div>
                                            )}
                                            {msAbandonError && (
                                              <div style={{ fontSize: 12, color: 'var(--fw-danger)' }}>{msAbandonError}</div>
                                            )}
                                          </div>
                                        }
                                        actions={
                                          <>
                                            {canResumePacketsDirectly && (
                                              <button
                                                type="button"
                                                className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                                                data-testid={`milestone-plan-cancel-and-run-${ms.id}`}
                                                disabled={snap.busyAction !== null}
                                                onClick={async () => {
                                                  if (!(await clearMsBlockedSessions())) return;
                                                  await store.cancelPlanningRequest(retryTarget.cancellableRequestId);
                                                  await store.startRun();
                                                }}
                                              >
                                                {isZh ? '取消中断修订并继续执行任务包' : 'Cancel Interrupted Revision & Resume Packets'}
                                              </button>
                                            )}
                                            <button
                                              type="button"
                                              className={`${styles.btn} ${canResumePacketsDirectly ? '' : styles.btnPrimary} ${styles.btnSm}`}
                                              data-testid={`milestone-plan-retry-${ms.id}`}
                                              disabled={snap.busyAction !== null}
                                              onClick={async () => {
                                                if (!(await clearMsBlockedSessions())) return;
                                                await store.retryPlanning({
                                                  scope: 'milestone',
                                                  scopeId: ms.id,
                                                  continueExecution: Boolean(planning?.['start-authorized']),
                                                });
                                              }}
                                            >
                                              {formatRetryPlanningLabel(
                                                {
                                                  scope: 'milestone',
                                                  scopeId: ms.id,
                                                  continueExecution: Boolean(planning?.['start-authorized']),
                                                  failedRequestId: '',
                                                  cancellableRequestId: '',
                                                },
                                                isZh,
                                              )}
                                            </button>
                                            {hasCancellableMsReq && !canResumePacketsDirectly && (
                                              <button
                                                type="button"
                                                className={`${styles.btn} ${styles.btnSm}`}
                                                data-testid={`milestone-plan-cancel-${ms.id}`}
                                                disabled={snap.busyAction !== null}
                                                onClick={async () => {
                                                  if (!(await clearMsBlockedSessions())) return;
                                                  await store.cancelPlanningRequest(retryTarget.cancellableRequestId);
                                                }}
                                              >
                                                {isZh ? '取消中断规划请求' : 'Cancel Interrupted Request'}
                                              </button>
                                            )}
                                          </>
                                        }
                                      />
                                    );
                                  })()}
                                </div>
                              )}
                              {msWaves.length > 0 && (
                                <div className={styles.milestoneSubSection}>
                                  <div className={styles.milestoneSubTitle}>
                                    {isZh ? '② 并行执行与代码审查' : '2. Parallel Execution & Review'}
                                  </div>
                                  {msWaves.map(w => renderWaveSection(w, ms.id, msIdx === 0 && w.index === 1))}
                                </div>
                              )}
                              {standaloneLocalRevisions.length > 0 && (
                                <div className={styles.milestoneSubSection} data-testid="mid-exec-plan-revisions" data-milestone-revisions={ms.id}>
                                  <div className={styles.milestoneSubTitle}>
                                    {isZh ? '执行期局部修订与补强' : 'Local Plan Revisions'}
                                  </div>
                                  <div className={styles.roundTimeline}>
                                    {standaloneLocalRevisions.map(rev => renderPlanScopeCard(rev, false))}
                                  </div>
                                </div>
                              )}
                              {showVerificationSection && (
                                <div className={styles.milestoneSubSection} data-testid={`milestone-verification-${ms.id}`}>
                                  <div className={styles.milestoneSubTitle}>
                                    {ms.remediationPackets.length > 0
                                      ? (isZh ? '③ 里程碑终验与自动补漏' : '3. Milestone Verification & Remediation')
                                      : (isZh ? '③ 里程碑终验与裁决' : '3. Milestone Verification & Judge')}
                                  </div>
                                  {renderVerificationRoundsList(verifyRounds, ms.id)}
                                  {showDeterministicGateRunning && (
                                    <div
                                      className={`${styles.roundStepRow} ${styles.runningFlowCard}`}
                                      data-testid={`milestone-gate-running-${ms.id}`}
                                      data-fw-active-focus="true"
                                      style={{ marginTop: verifyRounds.length > 0 ? 8 : 0, cursor: 'default' }}
                                    >
                                      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 7, fontWeight: 600, fontSize: 12.5 }}>
                                          <span className={`${styles.statusDot} ${styles.statusDotRunning}`} />
                                          <span>{isZh ? '确定性门禁验证（L2 / L3 命令）' : 'Deterministic Gate Verification (L2 / L3)'}</span>
                                        </span>
                                        <span className={`${styles.pill} ${styles.pillRunning}`}>
                                          {isZh ? '执行中' : 'Running'}
                                        </span>
                                      </div>
                                      <div style={{ fontSize: 12, color: 'var(--fw-text-muted)' }}>
                                        {isZh
                                          ? '正在运行里程碑确定性测试与构建校验命令，通过后将自动启动 L4 实机验收与裁决…'
                                          : 'Running deterministic milestone test & verify commands before L4 live acceptance and judge…'}
                                      </div>
                                    </div>
                                  )}
                                  {msVerifyBlockedSessions.length > 0 && (
                                    <div
                                      className={styles.blockedBanner}
                                      style={{ marginTop: verifyRounds.length > 0 || showDeterministicGateRunning ? 8 : 0 }}
                                      data-testid={`milestone-blocked-slot-${ms.id}`}
                                      data-fw-active-focus="true"
                                    >
                                      {msVerifyBlockedSessions.map(item => renderBlockedSessionItem(item))}
                                    </div>
                                  )}
                                  {escalatedMsItem && (
                                    <div
                                      style={{ marginTop: verifyRounds.length > 0 || showDeterministicGateRunning || msVerifyBlockedSessions.length > 0 ? 8 : 0 }}
                                      data-fw-active-focus="true"
                                    >
                                      {renderMilestoneTriageCard(escalatedMsItem)}
                                    </div>
                                  )}
                                </div>
                              )}
                            </div>
                          )}
                        </details>
                      </section>
                    );
                  })}
                  {milestoneTimeline.unassignedPackets.length > 0 &&
                    groupPacketsIntoWaveLanes(milestoneTimeline.unassignedPackets, snap.state?.waves).map(w =>
                      renderWaveSection(w, 'unassigned', false),
                    )}
                  {milestoneTimeline.unassignedRevisions.length > 0 && (
                    <section className={styles.orchBlock} data-testid="mid-exec-plan-revisions">
                      <div className={styles.orchBlockHead}>
                        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                          <span className={styles.orchAvatar}>↻</span>
                          <strong style={{ fontSize: 13.5 }}>
                            {isZh ? '执行期计划修订与验收补强' : 'Mid-Execution Plan Revisions'}
                          </strong>
                          <span className={styles.pill}>
                            {isZh ? `共 ${milestoneTimeline.unassignedRevisions.length} 次修订` : `${milestoneTimeline.unassignedRevisions.length} revisions`}
                          </span>
                        </div>
                      </div>
                      <div className={styles.orchIndent}>
                        <div className={styles.roundTimeline}>
                          {milestoneTimeline.unassignedRevisions.map(rev => renderPlanScopeCard(rev, false))}
                        </div>
                      </div>
                    </section>
                  )}
                </>
              );
            }

            const renderedFlatPacketIds = new Set(packets.map(p => p.id));
            const standaloneFlatRevisions = midExecPlanRevisions.filter(
              rev => !rev.triggerPacketId || !renderedFlatPacketIds.has(rev.triggerPacketId),
            );
            return (
              <>
                {waves.map(w => renderWaveSection(w, 'flat', w.index === 1))}
                {standaloneFlatRevisions.length > 0 && (
                  <section className={styles.orchBlock} data-testid="mid-exec-plan-revisions">
                    <div className={styles.orchBlockHead}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                        <span className={styles.orchAvatar}>↻</span>
                        <strong style={{ fontSize: 13.5 }}>
                          {isZh ? '执行期计划修订与验收补强' : 'Mid-Execution Plan Revisions'}
                        </strong>
                        <span className={styles.pill}>
                          {isZh ? `共 ${standaloneFlatRevisions.length} 次修订` : `${standaloneFlatRevisions.length} revisions`}
                        </span>
                      </div>
                    </div>
                    <div className={styles.orchIndent}>
                      <div className={styles.roundTimeline}>
                        {standaloneFlatRevisions.map(rev => renderPlanScopeCard(rev, false))}
                      </div>
                    </div>
                  </section>
                )}
              </>
            );
          })()}

          {/* Stage 3: Tier 3 System-Level Final Acceptance Roadmap Node */}
          {pipelineRoadmap.willRunTier3 && (() => {
            const tier3AvatarClass =
              pipelineRoadmap.tier3Status === 'passed'
                ? styles.orchAvatarSuccess
                : pipelineRoadmap.tier3Status === 'failed'
                  ? styles.orchAvatarDanger
                  : pipelineRoadmap.tier3Status === 'running'
                    ? styles.orchAvatarRunning
                    : styles.orchAvatarPending;
            const tier3AvatarGlyph =
              pipelineRoadmap.tier3Status === 'passed'
                ? '✓'
                : pipelineRoadmap.tier3Status === 'failed'
                  ? '!'
                  : pipelineRoadmap.tier3Status === 'running'
                    ? '◎'
                    : '○';
            const finalRounds = buildVerificationRounds(
              milestoneTimeline.finalVerificationTraces,
              milestoneTimeline.finalRemediationPackets,
              packetTracesMap,
              snap.running,
              isZh,
            );
            return (
            <section
              className={styles.orchBlock}
              data-testid="flywheel-stage-tier3"
              data-stage-status={pipelineRoadmap.tier3Status}
            >
              <div className={styles.orchBlockHead}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                  <span
                    className={`${styles.orchAvatar} ${tier3AvatarClass}`}
                    data-testid="flywheel-stage-tier3-avatar"
                  >
                    {tier3AvatarGlyph}
                  </span>
                  <strong style={{ fontSize: 13.5 }}>
                    {isZh ? '阶段 3 · Tier 3 系统级终验与 L4 实机验收' : 'Stage 3 · Tier 3 System Final & L4 Live Acceptance'}
                  </strong>
                  <span
                    className={`${styles.pill} ${
                      pipelineRoadmap.tier3Status === 'passed'
                        ? styles.pillSuccess
                        : pipelineRoadmap.tier3Status === 'failed'
                          ? styles.pillDanger
                          : pipelineRoadmap.tier3Status === 'running'
                            ? styles.pillRunning
                            : ''
                    }`}
                  >
                    {pipelineRoadmap.tier3Status === 'passed'
                      ? (isZh ? '已通过' : 'Passed')
                      : pipelineRoadmap.tier3Status === 'failed'
                        ? (isZh ? '未通过' : 'Failed')
                        : pipelineRoadmap.tier3Status === 'running'
                          ? (isZh ? '终验中…' : 'Verifying…')
                          : pipelineRoadmap.tier3Status === 'skipped'
                            ? (isZh ? '未执行' : 'Skipped')
                            : (isZh ? '待开始' : 'Pending')}
                  </span>
                </div>
              </div>
              <div className={styles.orchIndent}>
                {finalRounds.length > 0 ? (
                  <div className={styles.roundTimeline} data-testid="flywheel-stage-tier3-items">
                    {finalRounds.map(vr => {
                      const renderItem = (item: VerificationRoundGroup['items'][number]) => {
                        if (item.kind === 'trace') {
                          const vStatus = resolveVerificationTraceStatus(item.tr, isZh, {
                            superseded: vr.supersededTraceIds.has(item.tr.id),
                          });
                          return (
                            <button
                              key={item.tr.id}
                              type="button"
                              className={`${styles.roundStepRow} ${item.tr.running ? styles.runningFlowCard : ''}`}
                              data-testid={`agent-card-${item.tr.id}`}
                              data-verification-tone={vStatus.tone}
                              data-superseded={vr.supersededTraceIds.has(item.tr.id) ? 'true' : undefined}
                              data-fw-active-focus={item.tr.running ? 'true' : undefined}
                              onClick={() =>
                                store.drillIntoNode(item.tr.scope || 'FINAL', {
                                  traceId: item.tr.id,
                                  sessionKey: item.tr.key,
                                })
                              }
                            >
                              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                                <span style={{ display: 'inline-flex', alignItems: 'center', gap: 7, fontWeight: 600, fontSize: 12.5 }}>
                                  <span className={`${styles.statusDot} ${semanticDotClass(vStatus.tone)}`} />
                                  <span>{vr.traceLabels.get(item.tr.id) || roleLabel(item.tr.role, isZh, item.tr.scope, item.tr.sessionTitle)}</span>
                                  {item.tr.model && (
                                    <span className={styles.pill} title={item.tr.model}>
                                      {formatModelBadge(item.tr.model, item.tr.thinking, isZh)}
                                    </span>
                                  )}
                                </span>
                                <span className={`${styles.pill} ${semanticPillClass(vStatus.tone)}`}>
                                  {item.tr.running ? t('traces.liveBadge') : vStatus.label}
                                </span>
                              </div>
                              <div style={{ fontSize: 12, color: 'var(--fw-text-muted)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                {item.tr.preview || item.tr.errorSummary || (item.tr.running ? t('design.liveWaiting') : '—')}
                              </div>
                            </button>
                          );
                        }
                        const remRunning = isPacketEffectivelyRunning(
                          item.pkt,
                          packetTracesMap.get(item.pkt.id) ?? [],
                          snap.running,
                        );
                        const remLoc = formatLocalizedStepStatus(item.pkt.status, remRunning, isZh);
                        const remBlocked = !snap.running ? packetBlockedSessionsById.get(item.pkt.id) ?? [] : [];
                        return (
                          <div
                            key={item.pkt.id}
                            data-testid={`packet-wrapper-${item.pkt.id}`}
                            data-remediation-packet="true"
                            style={{ display: 'flex', flexDirection: 'column', gap: 6 }}
                          >
                            <button
                              type="button"
                              className={`${styles.roundStepRow} ${remRunning ? styles.runningFlowCard : ''}`}
                              data-testid={`packet-card-${item.pkt.id}`}
                              data-remediation-packet="true"
                              data-fw-active-focus={remRunning ? 'true' : undefined}
                              onClick={() =>
                                store.drillIntoNode(item.pkt.id, {
                                  traceId: traceByPacket.get(item.pkt.id)?.id ?? null,
                                  sessionKey: item.pkt.sessionKey || `execute/${item.pkt.id}`,
                                  packetId: item.pkt.id,
                                })
                              }
                            >
                              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                                <span style={{ display: 'inline-flex', alignItems: 'center', gap: 7, fontWeight: 600, fontSize: 12.5 }}>
                                  <span className={`${styles.statusDot} ${semanticDotClass(remLoc.tone)}`} />
                                  <span className={styles.packetId}>{item.pkt.id}</span>
                                  <span className={`${styles.pill} ${styles.pillWarn}`}>{isZh ? '系统终验补漏' : 'Final Remediation'}</span>
                                  <span>{item.pkt.title || item.pkt.goal || item.pkt.id}</span>
                                </span>
                                <span className={`${styles.pill} ${semanticPillClass(remLoc.tone)}`}>
                                  {remLoc.label}
                                </span>
                              </div>
                            </button>
                            {remBlocked.length > 0 && (
                              <div
                                className={styles.blockedBanner}
                                data-testid={`packet-blocked-slot-${item.pkt.id}`}
                                data-fw-active-focus="true"
                              >
                                {remBlocked.map(b => renderBlockedSessionItem(b))}
                              </div>
                            )}
                          </div>
                        );
                      };
                      if (finalRounds.length === 1) {
                        return (
                          <div key="final-single" className={styles.roundStepsList}>
                            {vr.items.map(renderItem)}
                          </div>
                        );
                      }
                      const durStr = formatDurationShort(vr.totalDurationMs);
                      const cardBorderClass = vr.running
                        ? styles.runningFlowCard
                        : vr.tone === 'danger'
                          ? styles.planRevisionCardDanger
                          : vr.tone === 'warn'
                            ? styles.planRevisionCardWarn
                            : '';
                      return (
                        <details
                          key={`final-vr-${vr.round}`}
                          className={`${styles.planRevisionCard} ${cardBorderClass}`}
                          data-testid={`verify-round-FINAL-${vr.round}`}
                          data-round-superseded={vr.isSuperseded ? 'true' : 'false'}
                          open={!vr.isSuperseded || vr.running}
                        >
                          <summary className={styles.roundGroupHead}>
                            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                              <span className={`${styles.statusDot} ${semanticDotClass(vr.tone)}`} />
                              <strong>{isZh ? `第 ${vr.round} 轮 · 系统终验` : `Round ${vr.round} · System Final`}</strong>
                              <span className={styles.pill}>{isZh ? `${vr.items.length} 个步骤` : `${vr.items.length} steps`}</span>
                            </span>
                            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8, fontSize: 11.5, color: 'var(--fw-text-subtle)' }}>
                              {durStr && <span>{isZh ? `用时 ${durStr}` : durStr}</span>}
                              <span className={`${styles.pill} ${semanticPillClass(vr.tone)}`}>
                                {vr.running ? t('traces.liveBadge') : vr.statusLabel}
                              </span>
                            </span>
                          </summary>
                          <div className={styles.roundStepsList}>
                            {vr.items.map(renderItem)}
                          </div>
                        </details>
                      );
                    })}
                  </div>
                ) : pipelineRoadmap.tier3Status === 'running' ? (
                  <div
                    className={`${styles.roundStepRow} ${styles.runningFlowCard}`}
                    data-testid="flywheel-stage-tier3-running-card"
                    data-fw-active-focus="true"
                  >
                    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                      <span style={{ display: 'inline-flex', alignItems: 'center', gap: 7, fontWeight: 600, fontSize: 12.5 }}>
                        <span className={`${styles.statusDot} ${styles.statusDotRunning}`} />
                        <span>{isZh ? 'Tier 3 系统级终验（L3 全量门禁 → L4 实机验收 → 终审裁决）' : 'Tier 3 System Final Acceptance (L3 → L4 → Final Judge)'}</span>
                      </span>
                      <span className={`${styles.pill} ${styles.pillRunning}`}>
                        {t('traces.liveBadge')}
                      </span>
                    </div>
                    <div style={{ fontSize: 12, color: 'var(--fw-text-muted)' }}>
                      {isZh
                        ? '正在执行跨里程碑系统 L3 全量验证门禁，通过后将自动拉起 L4 真实浏览器系统旅程与终审节点…'
                        : 'Running full-system L3 gate; L4 live browser system journeys and final judge nodes will appear live below…'}
                    </div>
                  </div>
                ) : (
                  <div className={styles.stagePlannedCard}>
                    <span>
                      {pipelineRoadmap.tier3Status === 'passed'
                        ? (isZh ? '所有里程碑及跨模块端到端系统终验（含真实浏览器 L4 实测与截图取证）均已通过。' : 'All milestones and end-to-end Tier 3 / L4 live browser checks passed.')
                        : pipelineRoadmap.tier3Status === 'skipped'
                          ? (isZh ? '本次任务未记录 Tier 3 系统终验执行回执。' : 'No Tier 3 system final acceptance receipt was recorded for this task.')
                          : (isZh ? '全部里程碑闭环后，将自动启动真实浏览器（LCU 0.5.2）执行跨模块端到端系统旅程终验与多视口回归截图。' : 'After all milestones close, runs end-to-end system journeys & multi-viewport L4 live browser verification.')}
                    </span>
                  </div>
                )}
                {!snap.running && escalatedMilestoneById.get('FINAL') && (
                  <div style={{ marginTop: 8 }}>
                    {renderMilestoneTriageCard(escalatedMilestoneById.get('FINAL')!)}
                  </div>
                )}
                {!snap.running && tier3VerifyBlockedSessions.length > 0 && (
                  <div
                    className={styles.blockedBanner}
                    style={{ marginTop: 8 }}
                    data-testid="tier3-blocked-slot"
                    data-fw-active-focus="true"
                  >
                    {tier3VerifyBlockedSessions.map(item => renderBlockedSessionItem(item))}
                  </div>
                )}
              </div>
            </section>
            );
          })()}

          {/* Execution Paused Recovery Banner (G7) & Completed Delivery Summary Banner (G9) */}
          {stageGate?.kind === 'execution-paused' && (
            <section className={styles.orchBlock} data-testid="main-execution-paused">
              <div className={styles.stageGateCard}>
                <div className={styles.blockedHeader}>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      <span className={`${styles.pill} ${styles.pillWarn}`}>{stageGate.badge}</span>
                      <strong style={{ fontSize: 13.5 }}>{stageGate.title}</strong>
                    </div>
                    <div style={{ fontSize: 12.5, color: 'var(--fw-text-muted)' }}>{stageGate.summary}</div>
                  </div>
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                    data-testid="execution-paused-resume-btn"
                    disabled={snap.busyAction !== null}
                    onClick={() => void store.startRun('auto')}
                  >
                    {stageGate.primaryCtaLabel} →
                  </button>
                </div>
              </div>
            </section>
          )}

          {stageGate?.kind === 'completed' && (
            <section className={styles.orchBlock} data-testid="main-task-completed">
              <div className={`${styles.stageGateCard} ${styles.stageGateCardOk}`}>
                <div className={styles.blockedHeader}>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      <span className={`${styles.pill} ${styles.pillSuccess}`}>{stageGate.badge}</span>
                      <strong style={{ fontSize: 13.5 }}>{stageGate.title}</strong>
                    </div>
                    <div style={{ fontSize: 12.5, color: 'var(--fw-text-muted)' }}>{stageGate.summary}</div>
                  </div>
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                    onClick={() => {
                      store.openRightSidebarTab('git');
                      const el = document.querySelector('[data-testid="flywheel-stage-delivery"]');
                      if (el && typeof el.scrollIntoView === 'function') {
                        el.scrollIntoView({ behavior: 'smooth', block: 'start' });
                      }
                    }}
                  >
                    {stageGate.primaryCtaLabel} →
                  </button>
                </div>
              </div>
            </section>
          )}

          {/* Stage 4 (or 3 without Tier 3): Delivery Summary Card */}
          {showDeliveryBlock && (
            <section
              className={styles.orchBlock}
              data-testid="flywheel-stage-delivery"
              data-stage-status={deliveryReady ? 'ready' : 'pending'}
            >
              <div className={styles.orchBlockHead}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                  <span
                    className={`${styles.orchAvatar} ${deliveryReady ? styles.orchAvatarSuccess : styles.orchAvatarPending}`}
                    data-testid="flywheel-stage-delivery-avatar"
                  >
                    {deliveryReady ? '✓' : '○'}
                  </span>
                  <strong style={{ fontSize: 13.5 }}>{deliveryStageTitle}</strong>
                  {deliveryReady ? (
                    snap.delivery?.branch && <span className={styles.pill}>{snap.delivery.branch}</span>
                  ) : (
                    <span className={styles.pill}>{isZh ? '待开始' : 'Pending'}</span>
                  )}
                </div>
                {deliveryReady && (
                  <button
                    type="button"
                    className={styles.linkBtn}
                    onClick={() => store.openRightSidebarTab('git')}
                  >
                    {snap.delivery?.handoff?.diffMode === 'merged-commit'
                      ? isZh ? '右侧审阅本次变更 ◫' : 'Review Changes in Sidebar ◫'
                      : isZh ? '右侧审阅分支 Diff ◫' : 'Review Diff in Sidebar ◫'}
                  </button>
                )}
              </div>
              <div className={styles.orchIndent}>
                {deliveryReady ? (
                  <DeliveryHandoffCard
                    snap={snap}
                    store={store}
                    t={t}
                    runtime={runtime}
                    initialHandoffModalIntent={initialHandoffModalIntent}
                    onClearInitialModalIntent={onClearInitialModalIntent}
                    onFocusFollowUpInput={() => {
                      mainTextareaRef.current?.focus();
                    }}
                  />
                ) : (
                  <div className={styles.stagePlannedCard}>
                    <span>
                      {isZh
                        ? '全部里程碑与终验通过后，将生成分支交付说明书、启动试玩命令、代码变更审阅与一键交付入口。'
                        : 'After all milestones and verification gates pass, delivery handoff guide, launch commands, diff review, and delivery actions will appear here.'}
                    </span>
                  </div>
                )}
              </div>
            </section>
          )}

          {/* Global / Unattached Fallback Escalation Summary (node-owned triage cards are co-located under their owning packet/milestone) */}
          {(() => {
            if (snap.running) return null;
            const renderedPacketIds = new Set(packets.map(p => p.id));
            const renderedMilestoneIds = new Set(milestoneTimeline.milestones.map(m => m.id));
            if (pipelineRoadmap.willRunTier3) renderedMilestoneIds.add('FINAL');
            const remainingInboxPackets = inboxTriagePackets.filter(item => !renderedPacketIds.has(item.packet.id));
            const remainingEscalatedMilestones = escalatedMilestones.filter(ms => !renderedMilestoneIds.has(ms.id));
            const anyInlineTriageRendered =
              inboxTriagePackets.some(item => renderedPacketIds.has(item.packet.id)) ||
              escalatedMilestones.some(ms => renderedMilestoneIds.has(ms.id)) ||
              milestoneTimeline.milestones.some(ms => ms.hasBlockedPlanning) ||
              milestoneBlockedSessionsById.size > 0 ||
              stage1PlanningBlockedSessions.length > 0 ||
              packetBlockedSessionsById.size > 0 ||
              milestoneVerifyBlockedSessionsById.size > 0 ||
              tier3VerifyBlockedSessions.length > 0 ||
              investigationBlockedSessions.length > 0;
            const ctrl = (snap.state as { control?: { status?: string; message?: string } } | null)?.control;
            const hasControlFailure = ctrl?.status === 'failed' && typeof ctrl.message === 'string' && ctrl.message.trim() !== '';
            const showGlobalEscalation =
              remainingInboxPackets.length > 0 ||
              remainingEscalatedMilestones.length > 0 ||
              unattachedExecutionBlockedSessions.length > 0 ||
              hasControlFailure ||
              ((snap.state?.status === 'escalated' || snap.state?.status === 'budget-stopped') && !anyInlineTriageRendered);
            if (!showGlobalEscalation) return null;
            return (
              <section className={styles.orchBlock} data-testid="main-escalation-summary">
                <div className={styles.orchBlockHead}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                    <span className={styles.orchAvatar}>!</span>
                    <strong style={{ fontSize: 13.5 }}>
                      {isZh ? '任务已暂停 · 需要人工处置' : 'Task Paused · Human Triage Required'}
                    </strong>
                    <span className={`${styles.pill} ${styles.pillWarn}`}>
                      {unattachedExecutionBlockedSessions.length > 0
                        ? (isZh ? `${unattachedExecutionBlockedSessions.length} 个阻塞会话` : `${unattachedExecutionBlockedSessions.length} blocked session(s)`)
                        : remainingInboxPackets.length > 0
                          ? (isZh ? `${remainingInboxPackets.length} 个单元待裁决` : `${remainingInboxPackets.length} inbox packet(s)`)
                          : remainingEscalatedMilestones.length > 0
                            ? (isZh ? `${remainingEscalatedMilestones.length} 个里程碑待处置` : `${remainingEscalatedMilestones.length} milestone(s)`)
                            : snap.state?.status === 'budget-stopped'
                              ? (isZh ? '预算护栏暂停' : 'Budget guardrail')
                              : (isZh ? '已升级至人工' : 'Escalated')}
                    </span>
                  </div>
                </div>

                <div className={styles.orchIndent} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                  {unattachedExecutionBlockedSessions.length > 0 && (
                    <div
                      className={styles.blockedBanner}
                      data-testid="bottom-blocked-sessions"
                      data-fw-active-focus="true"
                    >
                      {unattachedExecutionBlockedSessions.map(item =>
                        renderBlockedSessionItem(item, { testIdPrefix: 'bottom-' }),
                      )}
                    </div>
                  )}

                  {hasControlFailure && (
                    <div
                      data-testid="main-escalation-control-error"
                      style={{ fontSize: 12, color: 'var(--fw-danger)', lineHeight: 1.5 }}
                    >
                      {isZh ? '最近一次控制命令失败：' : 'Latest control failure: '}
                      {ctrl!.message}
                    </div>
                  )}

                  {remainingInboxPackets.length === 0 &&
                    unattachedExecutionBlockedSessions.length === 0 &&
                    remainingEscalatedMilestones.length === 0 &&
                    !hasControlFailure && (
                      <div className={styles.decisionCard} style={{ borderColor: 'var(--fw-warn-border)' }}>
                        <div style={{ fontSize: 12.5, lineHeight: 1.55 }}>
                          {latestGeneralInboxReason ||
                            (isZh
                              ? '任务已按护栏暂停等待人工检查，查看上方阶段日志并确认后可继续运行。'
                              : 'Task paused by escalation guardrail; inspect stage logs above before resuming.')}
                        </div>
                      </div>
                    )}
                </div>
              </section>
            );
          })()}
        </div>
      </div>

      {showMainScrollBottom && (() => {
        const isUp = mainJumpDirection === 'up';
        const hasPendingHumanAction =
          !snap.running &&
          (escalatedMilestones.length > 0 ||
            inboxTriagePackets.length > 0 ||
            blockedSessions.length > 0 ||
            planning?.clarification?.status === 'awaiting-answers');
        const jumpText = snap.running
          ? (isUp
              ? (isZh ? '回到当前运行' : 'Back to active step')
              : (isZh ? '跳到当前运行' : 'Jump to active step'))
          : hasPendingHumanAction
            ? (isUp
                ? (isZh ? '回到待处理' : 'Back to action card')
                : (isZh ? '跳到待处理' : 'Jump to action card'))
            : (isUp
                ? (isZh ? '回到焦点' : 'Back to focus')
                : (isZh ? '跳到最新' : 'Jump to latest'));
        return (
          <div className={styles.scrollBottomAnchor}>
            <button
              type="button"
              className={styles.scrollBottomBtn}
              data-testid="flywheel-main-scroll-bottom"
              data-jump-direction={mainJumpDirection ?? 'down'}
              onClick={() => scrollMainToActive('smooth')}
            >
              {isUp ? '↑' : '↓'} {jumpText}
            </button>
          </div>
        );
      })()}

      {/* Floating Main Stream Composer (1:1 DSH Single-Button + Real Upload/Paste/Drop) */}
      <div className={styles.composerDock}>
        <input
          ref={mainFileInputRef}
          type="file"
          accept="image/png,image/jpeg,image/webp,image/gif"
          multiple
          style={{ display: 'none' }}
          onChange={e => {
            if (e.target.files && e.target.files.length > 0) {
              void handleUploadMainImages(e.target.files);
              e.target.value = '';
            }
          }}
        />
        <div
          className={`${styles.composerBox}${dragging ? ` ${styles.composerBoxDrag}` : ''}`}
          onDragOver={(e: DragEvent<HTMLDivElement>) => {
            e.preventDefault();
            if (!dragging) setDragging(true);
          }}
          onDragLeave={() => setDragging(false)}
          onDrop={(e: DragEvent<HTMLDivElement>) => {
            e.preventDefault();
            setDragging(false);
            const imgs = Array.from(e.dataTransfer?.files ?? []).filter(f => f.type.startsWith('image/'));
            if (imgs.length > 0) void handleUploadMainImages(imgs);
          }}
        >
          {showImages && (
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, paddingBottom: 6, borderBottom: '1px solid var(--fw-border)' }}>
              {snap.repoImages.length === 0 ? (
                <span style={{ fontSize: 11.5, color: 'var(--fw-text-subtle)' }}>{t('create.imagesEmpty')}</span>
              ) : (
                snap.repoImages.slice(0, 12).map(img => (
                  <button
                    key={img.path}
                    type="button"
                    className={styles.jevDataChip}
                    onClick={() => {
                      setMainInput(prev => (prev.trim() ? `${prev.trim()} [${img.path}]` : `[${img.path}] `));
                      setShowImages(false);
                    }}
                  >
                    🖼 {img.path}
                  </button>
                ))
              )}
            </div>
          )}

          {mentionQuery !== null && mentionTargets.length > 0 && (
            <div
              className={styles.mentionPopover}
              data-testid="flywheel-mention-popover"
              role="listbox"
              aria-label={isZh ? '选择要 @ 的节点或会话' : 'Select node or session to mention'}
            >
              <div className={styles.mentionPopoverHead}>
                <span>{isZh ? '指定节点或会话直接对话' : 'Route directly to a node or session'}</span>
                <span style={{ fontFamily: 'var(--fw-mono)', fontSize: 10.5 }}>↑↓ · Enter · Esc</span>
              </div>
              {filteredMentions.length === 0 ? (
                <div className={styles.mentionEmpty}>
                  {isZh ? `未找到匹配 "${mentionQuery}" 的节点` : `No node matching "${mentionQuery}"`}
                </div>
              ) : (
                <div className={styles.mentionList}>
                  {(() => {
                    let lastGroup: MentionTarget['group'] | null = null;
                    return filteredMentions.map((item, idx) => {
                      const showGroup = item.group !== lastGroup;
                      lastGroup = item.group;
                      const isActive = idx === mentionActiveIdx;
                      return (
                        <div key={`${item.group}-${item.sessionKey}`}>
                          {showGroup && (
                            <div className={styles.mentionGroupTitle}>
                              {item.group === 'packets'
                                ? (isZh ? '执行节点 (Packets)' : 'Execution Packets')
                                : (isZh ? '规划与审查会话 (Sessions)' : 'Active Sessions')}
                            </div>
                          )}
                          <button
                            type="button"
                            role="option"
                            aria-selected={isActive}
                            data-testid={`mention-option-${item.id}`}
                            className={`${styles.mentionOption}${isActive ? ` ${styles.mentionOptionActive}` : ''}`}
                            onMouseEnter={() => setMentionActiveIdx(idx)}
                            onMouseDown={e => {
                              e.preventDefault();
                              applyMentionTarget(item);
                            }}
                          >
                            <span className={`${styles.statusDot} ${item.dotClass}`} />
                            <span className={styles.mentionOptionLabel}>{item.label}</span>
                            {item.subtitle && (
                              <span className={styles.mentionOptionSub}>{item.subtitle}</span>
                            )}
                          </button>
                        </div>
                      );
                    });
                  })()}
                </div>
              )}
            </div>
          )}

          {selectedMention && (
            <div className={styles.mentionPillRow}>
              <span className={styles.mentionPill} data-testid="flywheel-mention-pill">
                <span>{selectedMention.pillText}</span>
                <button
                  type="button"
                  className={styles.mentionPillRemove}
                  data-testid="flywheel-mention-pill-remove"
                  aria-label={isZh ? '移除指定节点' : 'Remove mention'}
                  onClick={() => {
                    setSelectedMention(null);
                    mainTextareaRef.current?.focus();
                  }}
                >
                  ×
                </button>
              </span>
            </div>
          )}

          <textarea
            ref={mainTextareaRef}
            className={styles.composerTextarea}
            data-testid="flywheel-main-composer"
            rows={2}
            value={mainInput}
            onChange={e => {
              const val = e.target.value;
              setMainInput(val);
              const caret = e.target.selectionStart ?? val.length;
              const prefix = val.slice(0, caret);
              const m = /(?:^|\s)@([^\s@]*)$/.exec(prefix);
              if (m && mentionTargets.length > 0) {
                setMentionQuery(m[1]!);
                setMentionActiveIdx(0);
              } else if (mentionQuery !== null) {
                setMentionQuery(null);
              }
            }}
            onPaste={(e: ClipboardEvent<HTMLTextAreaElement>) => {
              const imgs = Array.from(e.clipboardData?.files ?? []).filter(f => f.type.startsWith('image/'));
              if (imgs.length > 0) {
                e.preventDefault();
                void handleUploadMainImages(imgs);
              }
            }}
            onKeyDown={e => {
              if (mentionQuery !== null && filteredMentions.length > 0) {
                if (e.key === 'ArrowDown') {
                  e.preventDefault();
                  setMentionActiveIdx(i => (i + 1) % filteredMentions.length);
                  return;
                }
                if (e.key === 'ArrowUp') {
                  e.preventDefault();
                  setMentionActiveIdx(i => (i - 1 + filteredMentions.length) % filteredMentions.length);
                  return;
                }
                if ((e.key === 'Enter' || e.key === 'Tab') && !e.shiftKey && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  const chosen = filteredMentions[Math.min(mentionActiveIdx, filteredMentions.length - 1)];
                  if (chosen) applyMentionTarget(chosen);
                  return;
                }
                if (e.key === 'Escape') {
                  e.preventDefault();
                  setMentionQuery(null);
                  return;
                }
              }
              if (
                e.key === 'Backspace' &&
                selectedMention &&
                e.currentTarget.selectionStart === 0 &&
                e.currentTarget.selectionEnd === 0
              ) {
                e.preventDefault();
                setSelectedMention(null);
                return;
              }
              if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault();
                void handleMainSend();
              }
            }}
            placeholder={
              selectedMention
                ? (isZh ? `直接向 ${selectedMention.pillText} 发送指令…` : `Send directly to ${selectedMention.pillText}…`)
                : mainPlaceholder
            }
          />
          <div className={styles.composerBar}>
            <div className={styles.composerTools} style={{ position: 'relative' }}>
              <button
                type="button"
                className={styles.composerPlusBtn}
                title={t('chat.composer.imagesBtn')}
                aria-label={t('chat.composer.imagesBtn')}
                onClick={() => setMainAttachMenuOpen(v => !v)}
              >
                +
              </button>
              {mainAttachMenuOpen && (
                <div className={styles.attachMenu}>
                  <button
                    type="button"
                    className={styles.attachMenuItem}
                    onClick={() => {
                      setMainAttachMenuOpen(false);
                      mainFileInputRef.current?.click();
                    }}
                  >
                    🖼 {t('chat.composer.uploadLocal')}
                  </button>
                  <button
                    type="button"
                    className={styles.attachMenuItem}
                    onClick={() => {
                      setMainAttachMenuOpen(false);
                      setShowImages(v => !v);
                      void store.loadRepoImages(effectiveCwd || undefined);
                    }}
                  >
                    📁 {t('chat.composer.scanRepo')}
                  </button>
                </div>
              )}
              {mentionTargets.length > 0 && (
                <button
                  type="button"
                  className={styles.composerMetaBtn}
                  data-testid="flywheel-mention-trigger"
                  onClick={() => {
                    setMentionQuery(prev => (prev === null ? '' : null));
                    setMentionActiveIdx(0);
                    mainTextareaRef.current?.focus();
                  }}
                >
                  {t('chat.composer.mentionNode')}
                </button>
              )}
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
              <button
                type="button"
                className={styles.composerMetaBtn}
                onClick={() => store.openDrawer('settings')}
              >
                {routingLinkLabel}
              </button>
              {snap.running && !mainInput.trim() ? (
                <button
                  type="button"
                  className={styles.composerStopBtn}
                  title={t('header.cta.stop')}
                  aria-label={t('header.cta.stop')}
                  disabled={snap.busyAction !== null}
                  onClick={() => void store.stopRun()}
                >
                  ■
                </button>
              ) : (
                <button
                  type="button"
                  className={styles.composerSendBtn}
                  data-testid="flywheel-main-send"
                  title={t('chat.composer.send')}
                  aria-label={t('chat.composer.send')}
                  disabled={!mainInput.trim() || snap.busyAction !== null}
                  onClick={() => void handleMainSend()}
                >
                  ↑
                </button>
              )}
            </div>
          </div>
        </div>
        <MainStreamTelemetryDock
          state={snap.state}
          traces={snap.traces}
          maxTaskCalls={
            typeof (snap.effectiveConfig as { config?: { guardrails?: { 'max-task-calls'?: number } } } | null)?.config?.guardrails?.['max-task-calls'] === 'number'
              ? (snap.effectiveConfig as { config?: { guardrails?: { 'max-task-calls'?: number } } }).config!.guardrails!['max-task-calls']
              : null
          }
          isZh={isZh}
        />
      </div>
    </div>
  );
}
