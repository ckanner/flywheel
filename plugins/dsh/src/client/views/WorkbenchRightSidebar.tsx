import { useEffect, useMemo, useState } from 'react';
import { styles } from 'virtual:flywheel-styles';
import { HtmlPreviewFrame } from '../components/HtmlPreviewFrame.tsx';
import {
  IconCheck,
  IconChevronDown,
  IconChevronRight,
  IconClose,
  IconCollapseAll,
  IconCopy,
  IconExternalLink,
  IconFileCode,
  IconFileText,
  IconFolder,
  IconGlobe,
  IconImage,
  IconMaximize,
  IconMessageSquare,
  IconMinimize,
  IconPlay,
  IconRefresh,
  IconSparkles,
  IconSquare,
  IconTerminal,
} from '../components/Icons.tsx';
import { MarkdownView } from '../components/MarkdownView.tsx';
import type { FlywheelSnapshot, FlywheelStore } from '../store.ts';
import type { DeliveryDiffFile, DeliveryTreeEntry, RightSidebarTab } from '../types.ts';

const LOOPBACK_URL_RE = /^https?:\/\/(?:localhost|127\.0\.0\.1|\[::1\])(?::\d{1,5})?(?:\/[^\s]*)?$/;

function TreeEntryIcon({ entry }: { entry: DeliveryTreeEntry }) {
  if (entry.kind === 'dir') return <IconFolder size={13} style={{ color: 'var(--fw-text-subtle)' }} />;
  const lower = entry.name.toLowerCase();
  if (lower.endsWith('.html') || lower.endsWith('.htm')) return <IconGlobe size={13} style={{ color: 'var(--fw-accent)' }} />;
  if (/\.(png|jpe?g|webp|gif|svg)$/.test(lower)) return <IconImage size={13} style={{ color: 'var(--fw-purple, #7c3aed)' }} />;
  if (/\.(ts|tsx|js|jsx|mjs|go|py|rs|css|scss|sh)$/.test(lower)) return <IconFileCode size={13} style={{ color: 'var(--fw-text-muted)' }} />;
  return <IconFileText size={13} style={{ color: 'var(--fw-text-subtle)' }} />;
}

function diffStatusColor(status: string): string {
  if (status === 'A') return 'var(--fw-success, #16a34a)';
  if (status === 'D') return 'var(--fw-danger, #dc2626)';
  if (status === 'R') return 'var(--fw-purple, #7c3aed)';
  return 'var(--fw-accent, #2563eb)';
}

function renderUnifiedDiffLines(diffText: string) {
  const lines = diffText.split('\n');
  return (
    <pre
      className={styles.monoPre}
      style={{
        margin: 0,
        border: 'none',
        borderRadius: 0,
        padding: '10px 0',
        fontSize: 11.5,
        lineHeight: 1.5,
        overflow: 'auto',
      }}
    >
      {lines.map((line, idx) => {
        let bg = 'transparent';
        let color = 'var(--fw-text)';
        if (line.startsWith('@@')) {
          bg = 'rgba(37, 99, 235, 0.08)';
          color = 'var(--fw-accent)';
        } else if (line.startsWith('+') && !line.startsWith('+++')) {
          bg = 'rgba(22, 163, 74, 0.11)';
          color = 'var(--fw-success, #15803d)';
        } else if (line.startsWith('-') && !line.startsWith('---')) {
          bg = 'rgba(220, 38, 38, 0.10)';
          color = 'var(--fw-danger, #b91c1c)';
        } else if (line.startsWith('diff ') || line.startsWith('index ') || line.startsWith('---') || line.startsWith('+++')) {
          color = 'var(--fw-text-subtle)';
        }
        return (
          <div
            key={idx}
            style={{
              background: bg,
              color,
              padding: '0 12px',
              whiteSpace: 'pre',
              minHeight: 16,
            }}
          >
            {line || ' '}
          </div>
        );
      })}
    </pre>
  );
}

export function WorkbenchRightSidebar({
  snap,
  store,
  isZh,
  onRequestAgentPreview,
}: {
  snap: FlywheelSnapshot;
  store: FlywheelStore;
  isZh: boolean;
  onRequestAgentPreview?: () => void;
}) {
  const [showSource, setShowSource] = useState(false);
  const [copied, setCopied] = useState(false);
  const [browserInput, setBrowserInput] = useState('');
  const [browserError, setBrowserError] = useState<string | null>(null);
  const [forceLoadIframe, setForceLoadIframe] = useState(false);
  const [showServerLogs, setShowServerLogs] = useState(false);
  const [reloadKey, setReloadKey] = useState(0);
  const [feedbackExpanded, setFeedbackExpanded] = useState(true);
  const [gitView, setGitView] = useState<'diff' | 'commits' | 'uncommitted'>('diff');
  const [expandedDirs, setExpandedDirs] = useState<Record<string, boolean>>({});
  const [fileFilter, setFileFilter] = useState('');

  const art = snap.previewArtifact;
  const activeTab = snap.rightSidebarTab;
  const isExpanded = Boolean(snap.rightSidebarExpanded || art?.fullscreen);
  const delivery = snap.delivery;
  const handoff = delivery?.handoff;
  const runbook = handoff?.runbook;
  const serverCmd = runbook?.commands?.find(c => c.serverCapable);
  const previewServer = snap.previewServer;
  const planning = snap.planning ?? snap.state?.planning ?? null;
  const uiProto = planning?.['ui-prototype'] ?? null;
  const uiFeedback = Array.isArray(uiProto?.feedback) ? uiProto!.feedback!.filter(Boolean) : [];
  const defaultPreviewUrl = previewServer?.url || runbook?.previewUrl || 'http://localhost:5173';
  const showLocalBrowserEntry =
    runbook?.kind === 'web-app' || Boolean(runbook?.previewUrl) || Boolean(previewServer?.running);

  useEffect(() => {
    if (art?.kind === 'browser' && art.browserUrl) {
      setBrowserInput(art.browserUrl);
      setBrowserError(null);
      void store.loadPreviewServerStatus();
    } else if (!browserInput && defaultPreviewUrl) {
      setBrowserInput(defaultPreviewUrl);
    }
  }, [art?.kind, art?.browserUrl, defaultPreviewUrl]);

  // Auto-reload iframe as soon as the managed server becomes reachable.
  useEffect(() => {
    if (previewServer?.reachable && art?.kind === 'browser') {
      setReloadKey(k => k + 1);
    }
  }, [previewServer?.reachable, previewServer?.url]);

  // Reset tree expansion when switching task or root.
  useEffect(() => {
    setExpandedDirs({});
  }, [snap.selectedTaskDir, snap.treeRoot, snap.treeShowHidden]);

  const diffFiles = delivery?.diffFiles ?? [];
  const groupedDiffFiles = useMemo(() => {
    const groups = new Map<string, DeliveryDiffFile[]>();
    for (const file of diffFiles) {
      const slash = file.path.lastIndexOf('/');
      const dir = slash >= 0 ? file.path.slice(0, slash) : '.';
      const list = groups.get(dir) ?? [];
      list.push(file);
      groups.set(dir, list);
    }
    return [...groups.entries()].sort((a, b) => a[0].localeCompare(b[0]));
  }, [diffFiles]);

  const isMergedArchive = handoff?.diffMode === 'merged-commit' && Boolean(handoff?.diffCommit);
  const diffCachePrefix = isMergedArchive
    ? handoff!.diffCommit!
    : handoff?.baseBranch || delivery?.defaultBase || 'default';
  const selectedDiffKey = snap.selectedDiffFile
    ? `${diffCachePrefix}:${snap.selectedDiffFile}`
    : '';
  const selectedDiff = selectedDiffKey ? snap.diffFileCache[selectedDiffKey] : null;
  const commits = delivery?.recentCommits ?? [];
  const uncommitted = delivery?.changedFiles ?? [];

  if (!snap.rightSidebarOpen) return null;

  const copyText = (text: string) => {
    if (!text) return;
    void navigator.clipboard?.writeText(text).then(() => {
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    });
  };

  const handleBrowserGo = (rawUrl?: string) => {
    const target = (rawUrl ?? browserInput).trim();
    if (!LOOPBACK_URL_RE.test(target)) {
      setBrowserError(
        isZh
          ? '内置浏览器预览仅允许本地回环地址（http://localhost:* 或 http://127.0.0.1:*）。'
          : 'Inline browser preview only allows loopback URLs (http://localhost:* or http://127.0.0.1:*).',
      );
      return;
    }
    setBrowserError(null);
    setForceLoadIframe(true);
    setReloadKey(k => k + 1);
    store.openBrowserPreview(target, target);
  };

  const handleSwitchProtoRevision = async (htmlFile: string, revision: number) => {
    const html = await store.loadUIPrototype(htmlFile);
    if (html) {
      store.openInlineHtmlPreview(
        isZh ? `UI/UX 交互原型 (Rev #${revision})` : `UI/UX Prototype (Rev #${revision})`,
        htmlFile,
        html,
        isExpanded,
        true,
      );
    }
  };

  const toggleTreeDir = (dirPath: string) => {
    const nextOpen = !expandedDirs[dirPath];
    setExpandedDirs(prev => ({ ...prev, [dirPath]: nextOpen }));
    const key = `${snap.treeRoot}:${snap.treeShowHidden ? 1 : 0}:${dirPath}`;
    if (nextOpen && !snap.treeCache[key]) {
      void store.loadDeliveryTree(snap.treeRoot, dirPath, snap.treeShowHidden);
    }
  };

  const filterLower = fileFilter.trim().toLowerCase();
  const rootTreeKey = `${snap.treeRoot}:${snap.treeShowHidden ? 1 : 0}:`;
  const rootTree = snap.treeCache[rootTreeKey];

  const renderTreeNodes = (dirPath: string, depth: number): JSX.Element[] => {
    const key = `${snap.treeRoot}:${snap.treeShowHidden ? 1 : 0}:${dirPath}`;
    const tree = snap.treeCache[key];
    if (!tree) return [];
    const rows: JSX.Element[] = [];
    for (const entry of tree.entries) {
      const matches = !filterLower || entry.path.toLowerCase().includes(filterLower) || entry.name.toLowerCase().includes(filterLower);
      const isDir = entry.kind === 'dir';
      const isExpandedDir = Boolean(expandedDirs[entry.path]);
      const childRows = isDir && isExpandedDir ? renderTreeNodes(entry.path, depth + 1) : [];
      if (!matches && childRows.length === 0) continue;
      const isSelected = art?.relPath === entry.path;
      rows.push(
        <div key={entry.path}>
          <div
            data-testid={`tree-entry-${entry.path}`}
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 6,
              padding: `4px 10px 4px ${10 + depth * 14}px`,
              fontSize: 12,
              cursor: 'pointer',
              background: isSelected ? 'var(--fw-bg-subtle)' : 'transparent',
              borderRadius: 5,
            }}
            onClick={() => {
              if (isDir) {
                toggleTreeDir(entry.path);
              } else {
                void store.openArtifactPreview(entry.path, { title: entry.name });
              }
            }}
          >
            <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0, flex: 1 }}>
              <span style={{ width: 12, display: 'inline-flex', alignItems: 'center', justifyContent: 'center', color: 'var(--fw-text-subtle)', flexShrink: 0 }}>
                {isDir ? (isExpandedDir ? <IconChevronDown size={11} /> : <IconChevronRight size={11} />) : null}
              </span>
              <TreeEntryIcon entry={entry} />
              <span
                style={{
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                  fontWeight: isDir ? 500 : 400,
                }}
                title={entry.path}
              >
                {entry.name}
              </span>
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: 4, flexShrink: 0 }}>
              {entry.status && (
                <span
                  style={{
                    fontSize: 10.5,
                    fontWeight: 700,
                    color: diffStatusColor(entry.status),
                    padding: '0 4px',
                  }}
                  title={`Git: ${entry.status}`}
                >
                  {entry.status}
                </span>
              )}
              {!isDir && (
                <button
                  type="button"
                  className={styles.iconBtn}
                  style={{ width: 22, height: 22 }}
                  title={isZh ? '复制路径' : 'Copy path'}
                  aria-label={isZh ? '复制路径' : 'Copy path'}
                  onClick={e => {
                    e.stopPropagation();
                    copyText(entry.path);
                  }}
                >
                  <IconCopy size={12} />
                </button>
              )}
            </div>
          </div>
          {childRows}
        </div>,
      );
    }
    return rows;
  };

  const tabItems: Array<{ id: RightSidebarTab; label: string; badge?: string | number }> = [
    { id: 'preview', label: isZh ? '预览' : 'Preview' },
    {
      id: 'git',
      label: isMergedArchive
        ? isZh ? '本次变更' : 'Delivered'
        : isZh ? '分支变更' : 'Changes',
      badge: diffFiles.length > 0 ? diffFiles.length : undefined,
    },
    { id: 'files', label: isZh ? '文件' : 'Files' },
  ];

  const showLiveIframe =
    art?.kind === 'browser' &&
    Boolean(art.browserUrl) &&
    (Boolean(previewServer?.reachable) || forceLoadIframe || !serverCmd);

  return (
    <aside
      className={`${styles.previewPane} ${isExpanded ? styles.previewPaneFull : ''}`}
      data-testid="flywheel-right-sidebar"
      data-active-tab={activeTab}
      data-expanded={isExpanded ? 'true' : 'false'}
    >
      {/* Unified DSH-style Right Sidebar Header with universal Maximize/Restore & Close icons */}
      <header className={styles.previewPaneHead} style={{ gap: 8 }}>
        <div className={styles.segmented} role="tablist" aria-label={isZh ? '右侧工作栏' : 'Right sidebar'}>
          {tabItems.map(tab => (
            <button
              key={tab.id}
              type="button"
              role="tab"
              aria-selected={activeTab === tab.id}
              data-testid={`right-sidebar-tab-${tab.id}`}
              className={`${styles.segmentedBtn} ${activeTab === tab.id ? styles.segmentedBtnActive : ''}`}
              onClick={() => store.openRightSidebarTab(tab.id)}
            >
              {tab.label}
              {tab.badge !== undefined && (
                <span style={{ marginLeft: 5, fontSize: 10.5, opacity: 0.78 }}>{tab.badge}</span>
              )}
            </button>
          ))}
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: 2, flexShrink: 0 }}>
          <button
            type="button"
            className={styles.iconBtn}
            data-testid="preview-toggle-fullscreen"
            onClick={() => store.toggleRightSidebarExpanded()}
            title={isExpanded ? (isZh ? '还原分栏' : 'Restore split view') : (isZh ? '放大铺满' : 'Expand sidebar')}
            aria-label={isExpanded ? (isZh ? '还原分栏' : 'Restore split view') : (isZh ? '放大铺满' : 'Expand sidebar')}
          >
            {isExpanded ? <IconMinimize size={14} /> : <IconMaximize size={14} />}
          </button>
          <button
            type="button"
            className={styles.iconBtn}
            data-testid="right-sidebar-close"
            title={isZh ? '收起右侧工作栏' : 'Collapse sidebar'}
            aria-label={isZh ? '收起右侧工作栏' : 'Collapse sidebar'}
            onClick={() => store.toggleRightSidebar(false)}
          >
            <IconClose size={14} />
          </button>
        </div>
      </header>

      {/* TAB 1: BROWSER-STYLE PREVIEW */}
      {activeTab === 'preview' && (
        <div className={styles.previewPaneBody} data-testid="right-sidebar-preview-pane">
          {/* Browser / Artifact Address Bar */}
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: 6,
              padding: '7px 10px',
              borderBottom: '1px solid var(--fw-border)',
              background: 'var(--fw-bg-subtle)',
              flexWrap: 'wrap',
            }}
          >
            {art?.kind === 'browser' ? (
              <>
                <span className={`${styles.pill} ${previewServer?.reachable ? styles.pillSuccess : ''}`} style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                  <IconGlobe size={12} />
                  <span>{previewServer?.reachable ? (isZh ? '运行中' : 'Live') : (isZh ? '本地预览' : 'Local')}</span>
                </span>
                <form
                  style={{ display: 'flex', flex: 1, minWidth: 160, gap: 4 }}
                  onSubmit={e => {
                    e.preventDefault();
                    handleBrowserGo();
                  }}
                >
                  <input
                    type="text"
                    className={styles.input}
                    data-testid="sidebar-browser-url-input"
                    value={browserInput}
                    onChange={e => setBrowserInput(e.target.value)}
                    placeholder="http://localhost:5173"
                    style={{ flex: 1, height: 28, fontSize: 11.5, fontFamily: 'var(--fw-mono)' }}
                  />
                  <button type="submit" className={`${styles.btn} ${styles.btnSm}`}>
                    {isZh ? '访问' : 'Go'}
                  </button>
                </form>
                <button
                  type="button"
                  className={styles.iconBtn}
                  data-testid="sidebar-browser-reload"
                  onClick={() => {
                    setReloadKey(k => k + 1);
                    void store.loadPreviewServerStatus();
                  }}
                  title={isZh ? '刷新页面' : 'Reload'}
                  aria-label={isZh ? '刷新页面' : 'Reload'}
                >
                  <IconRefresh size={13} />
                </button>
                {serverCmd && !previewServer?.running && (
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnPrimary} ${styles.btnSm}`}
                    data-testid="sidebar-start-preview-server"
                    disabled={snap.previewServerBusy}
                    onClick={() => void store.startPreviewServer(serverCmd.kind, true)}
                  >
                    <IconPlay size={11} />
                    <span>{snap.previewServerBusy ? (isZh ? '启动中…' : 'Starting…') : (isZh ? '启动服务' : 'Start')}</span>
                  </button>
                )}
                {previewServer?.running && (
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnSm}`}
                    data-testid="sidebar-stop-preview-server"
                    disabled={snap.previewServerBusy}
                    onClick={() => void store.stopPreviewServer()}
                  >
                    <IconSquare size={10} />
                    <span>{isZh ? '停止' : 'Stop'}</span>
                  </button>
                )}
                {previewServer && previewServer.logs.length > 0 && (
                  <button
                    type="button"
                    className={styles.iconBtn}
                    onClick={() => setShowServerLogs(v => !v)}
                    title={isZh ? '服务日志' : 'Server logs'}
                    aria-label={isZh ? '服务日志' : 'Server logs'}
                  >
                    <IconTerminal size={13} />
                  </button>
                )}
                {art.browserUrl && (
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnSm}`}
                    data-testid="sidebar-browser-open-external"
                    onClick={() => void store.openExternalUrl(art.browserUrl!)}
                  >
                    <IconExternalLink size={12} />
                    <span>{isZh ? '外部打开' : 'External'}</span>
                  </button>
                )}
              </>
            ) : art ? (
              <>
                <span className={styles.pill}>
                  {art.kind === 'html'
                    ? 'HTML'
                    : art.kind === 'image'
                      ? 'IMG'
                      : art.kind === 'markdown'
                        ? 'MD'
                        : art.kind.toUpperCase()}
                </span>
                <strong
                  style={{
                    fontSize: 12,
                    flex: 1,
                    minWidth: 0,
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                  }}
                  title={art.absPath || art.relPath}
                >
                  {art.title || art.relPath}
                </strong>
                {(art.kind === 'html' || art.kind === 'markdown') && !art.loading && art.content && (
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnSm}`}
                    onClick={() => setShowSource(v => !v)}
                  >
                    {showSource ? (isZh ? '预览' : 'Preview') : (isZh ? '源码' : 'Source')}
                  </button>
                )}
                {art.kind === 'html' && (
                  <button
                    type="button"
                    className={styles.iconBtn}
                    onClick={() => setReloadKey(k => k + 1)}
                    title={isZh ? '刷新' : 'Reload'}
                    aria-label={isZh ? '刷新' : 'Reload'}
                  >
                    <IconRefresh size={13} />
                  </button>
                )}
                {art.relPath && (
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnSm}`}
                    data-testid="preview-open-external"
                    onClick={() => void store.openArtifactExternal(art.relPath)}
                  >
                    <IconExternalLink size={12} />
                    <span>{isZh ? (art.kind === 'html' ? '外部浏览器打开' : '系统打开') : 'Open'}</span>
                  </button>
                )}
                <button
                  type="button"
                  className={styles.iconBtn}
                  onClick={() => copyText(art.absPath || art.relPath)}
                  title={copied ? (isZh ? '已复制' : 'Copied') : (isZh ? '复制路径' : 'Copy path')}
                  aria-label={isZh ? '复制路径' : 'Copy path'}
                >
                  {copied ? <IconCheck size={13} /> : <IconCopy size={13} />}
                </button>
              </>
            ) : (
              <>
                <span style={{ fontSize: 12, color: 'var(--fw-text-muted)', flex: 1 }}>
                  {isZh ? '浏览器与产物预览' : 'Browser & Artifact Preview'}
                </span>
                {showLocalBrowserEntry && (
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnSm}`}
                    data-testid="sidebar-open-local-browser"
                    onClick={() => {
                      setForceLoadIframe(false);
                      store.openBrowserPreview(defaultPreviewUrl, defaultPreviewUrl);
                    }}
                  >
                    <IconGlobe size={13} />
                    <span>{isZh ? '打开本地预览' : 'Local Browser'}</span>
                  </button>
                )}
              </>
            )}
          </div>

          {browserError && (
            <div className={styles.bannerError} style={{ margin: '8px 10px 0', fontSize: 11.5 }}>
              <span>{browserError}</span>
              <button
                type="button"
                className={`${styles.btn} ${styles.btnGhost} ${styles.btnSm}`}
                aria-label={isZh ? '关闭提示' : 'Dismiss'}
                onClick={() => setBrowserError(null)}
              >
                ×
              </button>
            </div>
          )}

          {showServerLogs && previewServer && previewServer.logs.length > 0 && (
            <pre className={styles.monoPre} style={{ margin: '8px 10px 0', maxHeight: 140, overflow: 'auto', fontSize: 11 }}>
              {previewServer.logs.slice(-40).join('\n')}
            </pre>
          )}

          {/* Stage 1.5 UI Prototype Revision Switcher & Visible Human Feedback Strip */}
          {art?.isUIPrototype && (snap.uiPrototypeRevisions.length > 1 || uiFeedback.length > 0) && (
            <div
              data-testid="sidebar-uiproto-feedback-strip"
              style={{
                padding: '8px 12px',
                borderBottom: '1px solid var(--fw-border)',
                background: 'var(--fw-warn-bg, rgba(245, 158, 11, 0.08))',
                display: 'flex',
                flexDirection: 'column',
                gap: 6,
                fontSize: 12,
              }}
            >
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                  {snap.uiPrototypeRevisions.length > 1 && (
                    <div className={styles.segmented}>
                      {snap.uiPrototypeRevisions.map(rev => {
                        const isActive = art.relPath === rev.htmlFile;
                        return (
                          <button
                            key={rev.htmlFile}
                            type="button"
                            data-testid={`uiproto-rev-btn-${rev.revision}`}
                            className={`${styles.segmentedBtn} ${isActive ? styles.segmentedBtnActive : ''}`}
                            onClick={() => void handleSwitchProtoRevision(rev.htmlFile, rev.revision)}
                          >
                            Rev #{rev.revision}
                          </button>
                        );
                      })}
                    </div>
                  )}
                  {uiFeedback.length > 0 && (
                    <strong style={{ fontSize: 11.5, display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                      <IconMessageSquare size={12} />
                      <span>{isZh ? `人工修订意见（${uiFeedback.length} 条）` : `Human feedback (${uiFeedback.length})`}</span>
                    </strong>
                  )}
                </div>
                {uiFeedback.length > 0 && (
                  <button
                    type="button"
                    className={styles.linkBtn}
                    onClick={() => setFeedbackExpanded(v => !v)}
                  >
                    {feedbackExpanded ? (isZh ? '收起' : 'Hide') : (isZh ? '展开' : 'Show')}
                  </button>
                )}
              </div>
              {feedbackExpanded && uiFeedback.length > 0 && (
                <ol style={{ margin: 0, paddingLeft: 18, display: 'flex', flexDirection: 'column', gap: 3, lineHeight: 1.5 }}>
                  {uiFeedback.map((fb, idx) => (
                    <li key={idx}>{fb}</li>
                  ))}
                </ol>
              )}
            </div>
          )}

          {/* Main Preview Body */}
          <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
            {!art ? (
              <div style={{ padding: 20, display: 'flex', flexDirection: 'column', gap: 12 }}>
                <div style={{ fontSize: 12.5, color: 'var(--fw-text-muted)', lineHeight: 1.6 }}>
                  {isZh
                    ? '点击主流程或「文件」页中的任意 HTML 视觉稿、设计文档、验收截图或源码文件，都会在这里以分栏方式呈现。'
                    : 'Click any UI prototype, design doc, screenshot, or source file to preview it side-by-side here.'}
                </div>
                <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                  {uiProto?.['html-file'] && (
                    <button
                      type="button"
                      className={styles.btn}
                      onClick={() => {
                        if (snap.uiPrototypeHtml) {
                          store.openInlineHtmlPreview(
                            isZh ? `UI/UX 交互原型 (Rev #${uiProto.revision ?? 1})` : `UI/UX Prototype (Rev #${uiProto.revision ?? 1})`,
                            uiProto['html-file']!,
                            snap.uiPrototypeHtml,
                            isExpanded,
                            true,
                          );
                        } else {
                          void store.openArtifactPreview(uiProto['html-file']!);
                        }
                      }}
                    >
                      <IconGlobe size={13} />
                      <span>{isZh ? '打开 UI 视觉原型' : 'Open UI Prototype'}</span>
                    </button>
                  )}
                  {showLocalBrowserEntry && (
                    <button
                      type="button"
                      className={styles.btn}
                      onClick={() => {
                        setForceLoadIframe(false);
                        store.openBrowserPreview(defaultPreviewUrl, defaultPreviewUrl);
                      }}
                    >
                      <IconGlobe size={13} />
                      <span>{isZh ? `本地浏览器 (${defaultPreviewUrl})` : `Local Browser (${defaultPreviewUrl})`}</span>
                    </button>
                  )}
                  <button
                    type="button"
                    className={styles.btn}
                    onClick={() => void store.openArtifactPreview('design.md', { title: 'design.md' })}
                  >
                    <IconFileText size={13} />
                    <span>design.md</span>
                  </button>
                  <button
                    type="button"
                    className={styles.btn}
                    onClick={() => void store.openArtifactPreview('spec.md', { title: 'spec.md' })}
                  >
                    <IconFileText size={13} />
                    <span>spec.md</span>
                  </button>
                </div>
              </div>
            ) : art.loading ? (
              <div style={{ padding: 24, fontSize: 13, color: 'var(--fw-text-subtle)' }}>
                {isZh ? '正在加载预览内容…' : 'Loading preview…'}
              </div>
            ) : art.error ? (
              <div className={styles.bannerError} style={{ margin: 16 }}>
                {art.error}
              </div>
            ) : art.kind === 'browser' && art.browserUrl ? (
              showLiveIframe ? (
                <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
                  <iframe
                    key={`${art.browserUrl}-${reloadKey}`}
                    title={art.title || 'Local App Preview'}
                    src={art.browserUrl}
                    sandbox="allow-scripts allow-same-origin allow-forms allow-modals allow-popups"
                    className={styles.previewPaneIframe}
                    data-testid="sidebar-browser-iframe"
                  />
                </div>
              ) : (
                <div
                  data-testid="sidebar-browser-not-running"
                  style={{
                    flex: 1,
                    display: 'flex',
                    flexDirection: 'column',
                    alignItems: 'center',
                    justifyContent: 'center',
                    padding: 28,
                    textAlign: 'center',
                    gap: 12,
                  }}
                >
                  <IconGlobe size={28} style={{ color: 'var(--fw-text-subtle)' }} />
                  <div style={{ fontSize: 13.5, fontWeight: 600 }}>
                    {isZh ? '本地预览服务尚未启动' : 'Local preview server is not running'}
                  </div>
                  <div style={{ fontSize: 12, color: 'var(--fw-text-muted)', maxWidth: 340, lineHeight: 1.6 }}>
                    {isZh
                      ? `目标地址 ${art.browserUrl} 当前没有监听进程。可直接一键由 Flywheel 宿主托管启动并自动加载，或交由 DSH Agent 启动试玩。`
                      : `Nothing is listening on ${art.browserUrl} yet. Start the managed preview server here or hand off to DSH Agent.`}
                  </div>
                  {previewServer?.error && (
                    <div className={styles.bannerError} style={{ maxWidth: 380, textAlign: 'left', fontSize: 11.5 }}>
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
                  <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', justifyContent: 'center' }}>
                    {serverCmd && (
                      <button
                        type="button"
                        className={`${styles.btn} ${styles.btnPrimary}`}
                        data-testid="sidebar-browser-launch-server"
                        disabled={snap.previewServerBusy}
                        onClick={() => void store.startPreviewServer(serverCmd.kind, true)}
                      >
                        <IconPlay size={13} />
                        <span>
                          {snap.previewServerBusy
                            ? isZh ? '正在启动并等待就绪…' : 'Starting server…'
                            : isZh ? '一键启动本地服务并预览' : 'Start Local Server'}
                        </span>
                      </button>
                    )}
                    {onRequestAgentPreview && (
                      <button
                        type="button"
                        className={styles.btn}
                        onClick={onRequestAgentPreview}
                      >
                        <IconSparkles size={13} />
                        <span>{isZh ? '让 DSH Agent 拉起试玩' : 'Launch via Agent'}</span>
                      </button>
                    )}
                    <button
                      type="button"
                      className={styles.btn}
                      onClick={() => setForceLoadIframe(true)}
                    >
                      <span>{isZh ? '直接尝试加载页面' : 'Load Anyway'}</span>
                    </button>
                  </div>
                </div>
              )
            ) : art.kind === 'html' && !showSource ? (
              <HtmlPreviewFrame
                key={`${art.relPath}-${reloadKey}`}
                html={art.content}
                title={art.title || art.relPath}
                className={styles.previewPaneIframe}
                testId="preview-pane-iframe"
              />
            ) : art.kind === 'image' && art.dataUrl ? (
              <div
                style={{
                  flex: 1,
                  overflow: 'auto',
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                  padding: 16,
                  background: 'var(--fw-bg-subtle)',
                }}
              >
                <img
                  src={art.dataUrl}
                  alt={art.title || art.relPath}
                  data-testid="preview-pane-image"
                  style={{ maxWidth: '100%', maxHeight: '100%', objectFit: 'contain', borderRadius: 6, border: '1px solid var(--fw-border)' }}
                />
              </div>
            ) : art.kind === 'markdown' && !showSource ? (
              <div style={{ padding: '18px 22px', overflow: 'auto', flex: 1 }}>
                <MarkdownView content={art.content} />
              </div>
            ) : (
              <pre
                className={styles.monoPre}
                style={{ margin: 0, borderRadius: 0, border: 'none', flex: 1, overflow: 'auto', padding: '14px 18px' }}
              >
                {art.content}
              </pre>
            )}
          </div>
        </div>
      )}

      {/* TAB 2: GIT DIFF (base..HEAD) */}
      {activeTab === 'git' && (
        <div className={styles.previewPaneBody} data-testid="right-sidebar-git-pane">
          <div
            style={{
              padding: '10px 12px',
              borderBottom: '1px solid var(--fw-border)',
              background: 'var(--fw-bg-subtle)',
              display: 'flex',
              flexDirection: 'column',
              gap: 8,
            }}
          >
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap', fontSize: 12 }}>
                {isMergedArchive ? (
                  <>
                    <span className={`${styles.pill} ${styles.pillSuccess}`}>
                      {isZh ? `已合并至 ${handoff?.baseBranch || 'main'}` : `Merged to ${handoff?.baseBranch || 'main'}`}
                    </span>
                    <code style={{ fontWeight: 600 }}>{handoff!.diffCommit!.slice(0, 8)}</code>
                  </>
                ) : (
                  <>
                    <code style={{ fontWeight: 600 }}>{delivery?.localBranch || delivery?.branch || '—'}</code>
                    <span style={{ color: 'var(--fw-text-subtle)' }}>←</span>
                    <code>{handoff?.baseBranch || delivery?.defaultBase || 'main'}</code>
                  </>
                )}
                {handoff && (
                  <span className={styles.pill}>
                    {isMergedArchive
                      ? `${handoff.filesChanged} ${isZh ? '文件' : 'files'} · +${handoff.insertions}/-${handoff.deletions}`
                      : `${handoff.aheadCount} commits · ${handoff.filesChanged} ${isZh ? '文件' : 'files'} · +${handoff.insertions}/-${handoff.deletions}`}
                  </span>
                )}
              </div>
              <button
                type="button"
                className={`${styles.btn} ${styles.btnSm}`}
                onClick={() => void store.loadDelivery()}
              >
                <IconRefresh size={12} />
                <span>{isZh ? '刷新' : 'Refresh'}</span>
              </button>
            </div>

            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
              <div className={styles.segmented}>
                <button
                  type="button"
                  className={`${styles.segmentedBtn} ${gitView === 'diff' ? styles.segmentedBtnActive : ''}`}
                  onClick={() => setGitView('diff')}
                >
                  {isMergedArchive
                    ? isZh ? `本次变更 (${diffFiles.length})` : `Delivered (${diffFiles.length})`
                    : isZh ? `分支变更 (${diffFiles.length})` : `Branch Diff (${diffFiles.length})`}
                </button>
                <button
                  type="button"
                  className={`${styles.segmentedBtn} ${gitView === 'commits' ? styles.segmentedBtnActive : ''}`}
                  onClick={() => setGitView('commits')}
                >
                  {isZh ? `提交 (${commits.length})` : `Commits (${commits.length})`}
                </button>
                {uncommitted.length > 0 && (
                  <button
                    type="button"
                    className={`${styles.segmentedBtn} ${gitView === 'uncommitted' ? styles.segmentedBtnActive : ''}`}
                    onClick={() => setGitView('uncommitted')}
                  >
                    {isZh ? `未提交 (${uncommitted.length})` : `Dirty (${uncommitted.length})`}
                  </button>
                )}
              </div>
              {delivery?.workingTreeClean !== undefined && (
                <span className={`${styles.pill} ${delivery.workingTreeClean ? styles.pillSuccess : styles.pillWarn}`}>
                  {delivery.workingTreeClean
                    ? isZh ? '业务代码已全部提交' : 'Code clean'
                    : isZh ? `${uncommitted.length} 处未提交业务改动` : `${uncommitted.length} dirty`}
                </span>
              )}
            </div>
            {(delivery?.ledgerChangesCount ?? 0) > 0 && (
              <div style={{ fontSize: 11, color: 'var(--fw-text-subtle)' }}>
                {isZh
                  ? `已自动排除 ${delivery!.ledgerChangesCount} 项 Flywheel 台账文件（docs/<slug>/），不计入业务改动。`
                  : `Excluded ${delivery!.ledgerChangesCount} Flywheel ledger file(s) under docs/<slug>/.`}
              </div>
            )}
          </div>

          <div style={{ flex: 1, minHeight: 0, overflow: 'auto', display: 'flex', flexDirection: 'column' }}>
            {gitView === 'diff' && (
              <>
                {diffFiles.length === 0 ? (
                  <div style={{ padding: 20, fontSize: 12.5, color: 'var(--fw-text-muted)' }}>
                    {isZh
                      ? '当前分支相对基线暂无业务代码差异（可能已合并或尚未产生代码提交）。'
                      : 'No business code diff against base branch.'}
                  </div>
                ) : (
                  <div style={{ display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0 }}>
                    <div
                      style={{
                        maxHeight: selectedDiff || snap.diffFileError ? '40%' : '100%',
                        overflow: 'auto',
                        borderBottom: selectedDiff || snap.diffFileError ? '1px solid var(--fw-border-strong)' : 'none',
                        padding: '6px 8px',
                      }}
                    >
                      {groupedDiffFiles.map(([dir, files]) => (
                        <div key={dir} style={{ marginBottom: 8 }}>
                          <div style={{ fontSize: 11, color: 'var(--fw-text-subtle)', padding: '2px 6px', fontFamily: 'var(--fw-mono)' }}>
                            {dir}
                          </div>
                          {files.map(file => {
                            const active = snap.selectedDiffFile === file.path;
                            return (
                              <div
                                key={file.path}
                                data-testid={`git-diff-file-${file.path}`}
                                onClick={() =>
                                  void store.loadDeliveryFileDiff(
                                    file.path,
                                    isMergedArchive
                                      ? { commit: handoff!.diffCommit! }
                                      : { base: handoff?.baseBranch || delivery?.defaultBase || 'main' },
                                  )
                                }
                                style={{
                                  display: 'flex',
                                  alignItems: 'center',
                                  justifyContent: 'space-between',
                                  gap: 8,
                                  padding: '5px 8px',
                                  borderRadius: 6,
                                  cursor: 'pointer',
                                  fontSize: 12,
                                  background: active ? 'var(--fw-bg-subtle)' : 'transparent',
                                }}
                              >
                                <div style={{ display: 'flex', alignItems: 'center', gap: 6, minWidth: 0 }}>
                                  <span style={{ fontWeight: 700, fontSize: 11, color: diffStatusColor(file.status), width: 14 }}>
                                    {file.status}
                                  </span>
                                  <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                    {file.path.split('/').pop()}
                                  </span>
                                </div>
                                <span style={{ fontSize: 11, fontFamily: 'var(--fw-mono)', flexShrink: 0, color: 'var(--fw-text-muted)' }}>
                                  {file.binary ? 'BIN' : `+${file.insertions} -${file.deletions}`}
                                </span>
                              </div>
                            );
                          })}
                        </div>
                      ))}
                    </div>

                    {/* Selected File Unified Diff Panel */}
                    {snap.selectedDiffFile && (
                      <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', overflow: 'hidden' }} data-testid="git-diff-viewer">
                        <div
                          style={{
                            display: 'flex',
                            alignItems: 'center',
                            justifyContent: 'space-between',
                            gap: 8,
                            padding: '6px 10px',
                            background: 'var(--fw-bg-subtle)',
                            borderBottom: '1px solid var(--fw-border)',
                            fontSize: 11.5,
                          }}
                        >
                          <code style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                            {snap.selectedDiffFile}
                          </code>
                          <div style={{ display: 'flex', gap: 6, flexShrink: 0 }}>
                            <button
                              type="button"
                              className={`${styles.btn} ${styles.btnSm}`}
                              onClick={() => void store.openArtifactPreview(snap.selectedDiffFile!)}
                            >
                              {isZh ? '查看全文' : 'Open file'}
                            </button>
                            <button
                              type="button"
                              className={`${styles.btn} ${styles.btnSm}`}
                              onClick={() =>
                                copyText(
                                  isMergedArchive
                                    ? `git -C '${(handoff?.cwd || snap.selectedCwd).replace(/'/g, `'\\''`)}' show ${handoff!.diffCommit!} -- '${snap.selectedDiffFile}'`
                                    : `git -C '${(handoff?.cwd || snap.selectedCwd).replace(/'/g, `'\\''`)}' diff ${handoff?.baseBranch || 'main'}...HEAD -- '${snap.selectedDiffFile}'`,
                                )
                              }
                            >
                              <IconCopy size={12} />
                              <span>{isMergedArchive ? (isZh ? '复制 git show' : 'Copy show') : (isZh ? '复制 git diff' : 'Copy diff')}</span>
                            </button>
                          </div>
                        </div>
                        <div style={{ flex: 1, overflow: 'auto' }}>
                          {snap.diffFileLoading ? (
                            <div style={{ padding: 16, fontSize: 12, color: 'var(--fw-text-subtle)' }}>
                              {isZh ? '正在加载文件 Diff…' : 'Loading file diff…'}
                            </div>
                          ) : snap.diffFileError ? (
                            <div className={styles.bannerError} style={{ margin: 12, fontSize: 12 }} data-testid="git-diff-error-banner">
                              <span>{snap.diffFileError}</span>
                              <div style={{ display: 'flex', gap: 4, flexShrink: 0 }}>
                                <button
                                  type="button"
                                  className={`${styles.btn} ${styles.btnSm}`}
                                  onClick={() =>
                                    void store.loadDeliveryFileDiff(
                                      snap.selectedDiffFile!,
                                      isMergedArchive
                                        ? { commit: handoff!.diffCommit! }
                                        : { base: handoff?.baseBranch || delivery?.defaultBase || 'main' },
                                    )
                                  }
                                >
                                  {isZh ? '重试' : 'Retry'}
                                </button>
                                <button
                                  type="button"
                                  className={`${styles.btn} ${styles.btnGhost} ${styles.btnSm}`}
                                  aria-label={isZh ? '关闭提示' : 'Dismiss'}
                                  onClick={() => store.clearDiffFileError()}
                                >
                                  ×
                                </button>
                              </div>
                            </div>
                          ) : selectedDiff ? (
                            <>
                              {selectedDiff.truncated && (
                                <div className={styles.bannerError} style={{ margin: 8, fontSize: 11.5 }}>
                                  {isZh ? '文件 Diff 超过 256 KB，已截断展示。' : 'Diff truncated at 256 KB.'}
                                </div>
                              )}
                              {selectedDiff.binary ? (
                                <div style={{ padding: 16, fontSize: 12, color: 'var(--fw-text-muted)' }}>
                                  {isZh ? '二进制文件变更，不支持文本 Diff 展示。' : 'Binary file changed.'}
                                </div>
                              ) : (
                                renderUnifiedDiffLines(selectedDiff.diff)
                              )}
                            </>
                          ) : null}
                        </div>
                      </div>
                    )}
                  </div>
                )}
              </>
            )}

            {gitView === 'commits' && (
              <div style={{ padding: 10, display: 'flex', flexDirection: 'column', gap: 6 }}>
                {commits.length === 0 ? (
                  <div style={{ fontSize: 12, color: 'var(--fw-text-muted)', padding: 10 }}>
                    {isZh ? '暂无提交记录。' : 'No commits found.'}
                  </div>
                ) : (
                  commits.map(c => (
                    <div key={c.sha} className={styles.findingItem} style={{ flexDirection: 'row', justifyContent: 'space-between', alignItems: 'center' }}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
                        <code style={{ fontSize: 11.5, color: 'var(--fw-accent)' }}>{c.sha}</code>
                        <span style={{ fontSize: 12, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{c.subject}</span>
                      </div>
                      {c.at && <span style={{ fontSize: 10.5, color: 'var(--fw-text-subtle)', flexShrink: 0 }}>{c.at.slice(0, 16).replace('T', ' ')}</span>}
                    </div>
                  ))
                )}
              </div>
            )}

            {gitView === 'uncommitted' && (
              <div style={{ padding: 10 }}>
                <pre className={styles.monoPre}>{uncommitted.join('\n')}</pre>
              </div>
            )}
          </div>
        </div>
      )}

      {/* TAB 3: WORKTREE & LEDGER FILE TREE */}
      {activeTab === 'files' && (
        <div className={styles.previewPaneBody} data-testid="right-sidebar-files-pane">
          <div
            style={{
              padding: '8px 10px',
              borderBottom: '1px solid var(--fw-border)',
              background: 'var(--fw-bg-subtle)',
              display: 'flex',
              flexDirection: 'column',
              gap: 6,
            }}
          >
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 6, flexWrap: 'wrap' }}>
              <div className={styles.segmented}>
                <button
                  type="button"
                  data-testid="files-root-worktree"
                  className={`${styles.segmentedBtn} ${snap.treeRoot === 'worktree' ? styles.segmentedBtnActive : ''}`}
                  onClick={() => void store.loadDeliveryTree('worktree', '', snap.treeShowHidden)}
                >
                  {handoff?.isWorktree
                    ? isZh ? 'Worktree 文件' : 'Worktree'
                    : isZh ? '主仓文件' : 'Repo Files'}
                </button>
                <button
                  type="button"
                  data-testid="files-root-ledger"
                  className={`${styles.segmentedBtn} ${snap.treeRoot === 'ledger' ? styles.segmentedBtnActive : ''}`}
                  onClick={() => void store.loadDeliveryTree('ledger', '', snap.treeShowHidden)}
                >
                  {isZh ? '任务台账' : 'Ledger'}
                </button>
              </div>
              <div style={{ display: 'flex', gap: 2, alignItems: 'center' }}>
                <button
                  type="button"
                  className={styles.iconBtn}
                  onClick={() => setExpandedDirs({})}
                  title={isZh ? '全部折叠' : 'Collapse all'}
                  aria-label={isZh ? '全部折叠' : 'Collapse all'}
                >
                  <IconCollapseAll size={13} />
                </button>
                <button
                  type="button"
                  className={styles.iconBtn}
                  onClick={() => void store.loadDeliveryTree(snap.treeRoot, '', snap.treeShowHidden)}
                  title={isZh ? '刷新目录' : 'Refresh'}
                  aria-label={isZh ? '刷新目录' : 'Refresh'}
                >
                  <IconRefresh size={13} />
                </button>
                <button
                  type="button"
                  className={`${styles.btn} ${styles.btnSm}`}
                  data-testid="files-reveal-finder"
                  onClick={() => void store.revealPath()}
                >
                  <IconExternalLink size={12} />
                  <span>{isZh ? 'Finder' : 'Reveal'}</span>
                </button>
              </div>
            </div>

            <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
              <input
                type="text"
                className={styles.input}
                data-testid="files-filter-input"
                value={fileFilter}
                onChange={e => setFileFilter(e.target.value)}
                placeholder={isZh ? '按文件名筛选…' : 'Filter files…'}
                style={{ flex: 1, height: 26, fontSize: 11.5 }}
              />
              <label style={{ display: 'flex', alignItems: 'center', gap: 4, fontSize: 11, color: 'var(--fw-text-muted)', cursor: 'pointer', flexShrink: 0 }}>
                <input
                  type="checkbox"
                  checked={snap.treeShowHidden}
                  onChange={e => void store.loadDeliveryTree(snap.treeRoot, '', e.target.checked)}
                />
                {isZh ? '隐藏/构建' : 'Hidden'}
              </label>
            </div>
          </div>

          <div style={{ flex: 1, minHeight: 0, overflow: 'auto', padding: '6px 4px' }}>
            {snap.treeError ? (
              <div className={styles.bannerError} style={{ margin: 10, fontSize: 12, alignItems: 'flex-start' }} data-testid="files-tree-error-banner">
                <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                  <span>
                    {/ENOENT|no such file/i.test(snap.treeError)
                      ? isZh
                        ? '原工作目录已清理或迁移，请点击刷新以读取主仓最新路径。'
                        : 'Directory was moved or cleaned up. Refresh to load the migrated repository path.'
                      : snap.treeError}
                  </span>
                  <span style={{ fontSize: 11, opacity: 0.78, wordBreak: 'break-all' }}>{snap.treeError}</span>
                </div>
                <div style={{ display: 'flex', gap: 4, flexShrink: 0 }}>
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnSm}`}
                    onClick={() => {
                      void store.refreshRuns(true).then(() => store.loadDeliveryTree(snap.treeRoot, '', snap.treeShowHidden));
                    }}
                  >
                    {isZh ? '刷新' : 'Retry'}
                  </button>
                  <button
                    type="button"
                    className={`${styles.btn} ${styles.btnGhost} ${styles.btnSm}`}
                    aria-label={isZh ? '关闭提示' : 'Dismiss'}
                    onClick={() => store.clearTreeError()}
                  >
                    ×
                  </button>
                </div>
              </div>
            ) : snap.treeLoadingDir === '' && !rootTree ? (
              <div style={{ padding: 16, fontSize: 12, color: 'var(--fw-text-subtle)' }}>
                {isZh ? '正在读取目录树…' : 'Loading file tree…'}
              </div>
            ) : !rootTree || rootTree.entries.length === 0 ? (
              <div style={{ padding: 16, fontSize: 12, color: 'var(--fw-text-muted)' }}>
                {isZh ? '当前目录暂无可展示文件。' : 'No files to display.'}
              </div>
            ) : (
              renderTreeNodes('', 0)
            )}
          </div>
        </div>
      )}
    </aside>
  );
}
