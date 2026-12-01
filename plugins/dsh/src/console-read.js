import { randomUUID } from 'node:crypto';
import { execFile, spawn } from 'node:child_process';
import { watch } from 'node:fs';
import { access, lstat, mkdir, readdir, readFile, realpath, stat, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { extname, isAbsolute, join, relative, sep } from 'node:path';
import { Service } from '@deepseek-ai/cordis';
import { Remote, bindTypertRemote } from '@deepseek-ai/dsh-typert-protocol';
import { ControlNotDispatchedError } from './control.js';
import { validPlanningCommand } from './planning-control.js';
import { validSessionAbandonCommand } from './session-control.js';
import { validPacketTriageCommand } from './packet-control.js';
import { validMilestoneTriageCommand } from './milestone-control.js';
import { buildResumeInfo, readTaskTraceDetail, readTaskTraces, unwrapStreamingContractMarkdown } from './trace-parser.js';

export const consoleReadActions = new Set([
  'models', 'images', 'runs', 'status', 'config', 'config-edit',
  'metrics', 'history', 'node', 'delivery', 'doctor', 'planning',
  'design-candidates', 'ux-review', 'ui-prototype', 'read-artifact', 'traces', 'trace-detail',
  'delivery-runtime-meta', 'preview-server-status',
]);

export const consoleActActions = new Set([
  'planning', 'investigate', 'launch', 'start', 'stop', 'step',
  'config-save', 'session', 'packet', 'milestone', 'deliver', 'open-terminal', 'open-artifact', 'save-attachment',
  'open-url', 'reveal-path', 'launch-delivery-handoff', 'preview-server',
]);

const IMAGE_EXTENSIONS = new Set(['.png', '.jpg', '.jpeg', '.webp', '.gif']);
const PREVIEW_IMAGE_MIMES = {
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.webp': 'image/webp',
  '.gif': 'image/gif',
  '.svg': 'image/svg+xml',
};
const MAX_PREVIEW_IMAGE_BYTES = 8 * 1024 * 1024;
const SKIP_DIRS = new Set(['.git', 'node_modules', 'dist', 'dist-npm', '.next', 'build', 'coverage', '.cache']);
const MAX_IMAGE_RESULTS = 100;
const MAX_IMAGE_DEPTH = 6;
const MAX_ATTACHMENT_BYTES = 4 * 1024 * 1024;
const MAX_CANDIDATE_FILE_BYTES = 1024 * 1024;
const MAX_UX_FILE_BYTES = 512 * 1024;

function detectImageType(buf) {
  if (!Buffer.isBuffer(buf) || buf.length < 12) return null;
  if (buf[0] === 0x89 && buf[1] === 0x50 && buf[2] === 0x4e && buf[3] === 0x47) {
    return { mimeType: 'image/png', ext: '.png' };
  }
  if (buf[0] === 0xff && buf[1] === 0xd8 && buf[2] === 0xff) {
    return { mimeType: 'image/jpeg', ext: '.jpg' };
  }
  if (buf[0] === 0x47 && buf[1] === 0x49 && buf[2] === 0x46 && buf[3] === 0x38) {
    return { mimeType: 'image/gif', ext: '.gif' };
  }
  if (
    buf[0] === 0x52 && buf[1] === 0x49 && buf[2] === 0x46 && buf[3] === 0x46 &&
    buf[8] === 0x57 && buf[9] === 0x45 && buf[10] === 0x42 && buf[11] === 0x50
  ) {
    return { mimeType: 'image/webp', ext: '.webp' };
  }
  return null;
}

async function saveLocalAttachment(rootCwd, name, dataBase64) {
  if (typeof rootCwd !== 'string' || !isAbsolute(rootCwd) || rootCwd.includes('\0')) {
    throw new ControlNotDispatchedError('save-attachment requires an absolute cwd');
  }
  if (typeof dataBase64 !== 'string' || !dataBase64.trim()) {
    throw new ControlNotDispatchedError('save-attachment requires base64 image data');
  }
  const cleanB64 = dataBase64.replace(/^data:[^;]+;base64,/, '').replace(/\s+/g, '');
  if (cleanB64.length > Math.ceil(MAX_ATTACHMENT_BYTES / 3) * 4 + 16) {
    throw new ControlNotDispatchedError('Image attachment exceeds 4 MiB limit');
  }
  const bytes = Buffer.from(cleanB64, 'base64');
  if (bytes.length === 0 || bytes.length > MAX_ATTACHMENT_BYTES) {
    throw new ControlNotDispatchedError('Image attachment exceeds 4 MiB limit');
  }
  const detected = detectImageType(bytes);
  if (!detected) {
    throw new ControlNotDispatchedError('Unsupported image format; only PNG, JPEG, GIF, and WebP are allowed');
  }
  const root = await realpath(rootCwd);
  if (!(await stat(root)).isDirectory()) {
    throw new ControlNotDispatchedError('save-attachment target cwd must be a directory');
  }
  const attachDir = join(root, '.flywheel-attachments');
  await mkdir(attachDir, { recursive: true, mode: 0o755 });
  const resolvedAttachDir = await realpath(attachDir);
  if (!insideDir(root, resolvedAttachDir)) {
    throw new ControlNotDispatchedError('Attachment directory escapes workspace root');
  }
  const rawStem = typeof name === 'string' ? name.replace(/\.[^.]+$/, '') : 'image';
  const safeStem = rawStem.replace(/[^A-Za-z0-9_.-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 48) || 'image';
  const stamp = new Date().toISOString().replace(/[-:T.Z]/g, '').slice(0, 14);
  const fileName = `${stamp}-${randomUUID().slice(0, 6)}-${safeStem}${detected.ext}`;
  const fullPath = join(resolvedAttachDir, fileName);
  await writeFile(fullPath, bytes, { mode: 0o644 });
  const rel = relative(root, fullPath).split(sep).join('/');
  return { protocol: 1, ok: true, cwd: root, path: rel, bytes: bytes.length, mimeType: detected.mimeType };
}

function validHostSessionId(value) {
  return typeof value === 'string' && /^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$/.test(value) ? value : 'flywheel-ui';
}

function insideDir(parent, child) {
  return child === parent || child.startsWith(parent + sep);
}

async function readDesignCandidates(taskDir) {
  if (typeof taskDir !== 'string' || !isAbsolute(taskDir) || taskDir.includes('\0')) {
    throw new ControlNotDispatchedError('design-candidates requires an absolute taskDir');
  }
  const resolvedTask = await realpath(taskDir);
  if (!(await stat(resolvedTask)).isDirectory()) {
    throw new ControlNotDispatchedError('taskDir must be an existing directory');
  }
  const candidatesPath = join(resolvedTask, 'design-candidates');
  let resolvedDir;
  try {
    resolvedDir = await realpath(candidatesPath);
  } catch {
    return { protocol: 1, ok: true, taskDir: resolvedTask, revisions: [] };
  }
  if (!insideDir(resolvedTask, resolvedDir) || !(await stat(resolvedDir)).isDirectory()) {
    return { protocol: 1, ok: true, taskDir: resolvedTask, revisions: [] };
  }
  const entries = (await readdir(resolvedDir)).sort();
  const byRev = new Map();
  let count = 0;
  for (const name of entries) {
    const match = /^rev-(\d{6})-(primary\.md|secondary\.md|meta\.json)$/.exec(name);
    if (!match || count >= 30) continue;
    const filePath = await realpath(join(resolvedDir, name));
    if (!insideDir(resolvedDir, filePath)) continue;
    const info = await stat(filePath);
    if (!info.isFile() || info.size > MAX_CANDIDATE_FILE_BYTES) continue;
    count++;
    const rev = Number.parseInt(match[1], 10);
    const kind = match[2];
    const bucket = byRev.get(rev) ?? { revision: rev, primary: '', secondary: '', meta: null };
    const text = await readFile(filePath, 'utf8');
    if (kind === 'primary.md') bucket.primary = unwrapStreamingContractMarkdown(text)?.markdown ?? text;
    else if (kind === 'secondary.md') bucket.secondary = unwrapStreamingContractMarkdown(text)?.markdown ?? text;
    else if (kind === 'meta.json') {
      try { bucket.meta = JSON.parse(text); } catch { bucket.meta = null; }
    }
    byRev.set(rev, bucket);
  }
  const revisions = [...byRev.values()].sort((a, b) => a.revision - b.revision);
  return { protocol: 1, ok: true, taskDir: resolvedTask, revisions };
}

function runGitQuiet(cwd, args) {
  return new Promise((resolve, reject) => {
    execFile('git', args, { cwd, timeout: 5000, maxBuffer: 512 * 1024 }, (err, stdout) => {
      if (err) reject(err);
      else resolve(String(stdout ?? '').trim());
    });
  });
}

async function readLocalDeliveryFallback(rootCwd, taskDir, remoteError) {
  const cwd = await realpath(rootCwd).catch(() => null);
  if (!cwd) throw remoteError;
  const head = await runGitQuiet(cwd, ['rev-parse', 'HEAD']).catch(() => '');
  if (!head) throw remoteError;
  const localBranch = await runGitQuiet(cwd, ['symbolic-ref', '--quiet', '--short', 'HEAD']).catch(() => 'HEAD');
  const origin = await runGitQuiet(cwd, ['remote', 'get-url', 'origin']).catch(() => '');
  const statusOut = await runGitQuiet(cwd, ['status', '--porcelain']).catch(() => '');
  const changedFiles = statusOut ? statusOut.split('\n').map(l => l.trim()).filter(Boolean) : [];
  const logOut = await runGitQuiet(cwd, ['log', '-n', '8', '--pretty=format:%h\t%s\t%cI']).catch(() => '');
  const recentCommits = logOut
    ? logOut.split('\n').filter(Boolean).map(line => {
        const [sha, subject, at] = line.split('\t');
        return { sha: sha || '', subject: subject || '', ...(at ? { at } : {}) };
      })
    : [];
  const remoteStatus = !origin ? 'no-origin' : 'gh-unavailable';
  const remoteMessage = !origin
    ? '当前为纯本地 Git 仓库，未配置 GitHub 远程地址（origin）；以下展示本地交付清单。'
    : '无法连接 GitHub 远程或 gh CLI 未登录；以下展示本地交付清单。';
  return {
    protocol: 1,
    ok: true,
    taskDir,
    cwd,
    delivery: {
      mode: 'local',
      remoteStatus,
      remoteMessage,
      endpoint: 'local',
      localBranch,
      branch: localBranch,
      head,
      workingTreeClean: changedFiles.length === 0,
      recentCommits,
      changedFiles,
      pulls: [],
    },
  };
}

async function readUIPrototype(taskDir, htmlFile) {
  if (typeof taskDir !== 'string' || !isAbsolute(taskDir) || taskDir.includes('\0')) {
    throw new ControlNotDispatchedError('ui-prototype requires an absolute taskDir');
  }
  const resolvedTask = await realpath(taskDir);
  const protoDir = await realpath(join(resolvedTask, 'ui-prototypes')).catch(() => null);
  if (!protoDir || !insideDir(resolvedTask, protoDir)) {
    return { protocol: 1, ok: true, taskDir: resolvedTask, html: '', htmlFile: '', availableRevisions: [] };
  }
  const names = (await readdir(protoDir).catch(() => [])).filter(n => /^ui-prototype-\d{6}\.html$/.test(n)).sort();
  const availableRevisions = names.map(name => ({
    revision: Number.parseInt(name.slice('ui-prototype-'.length, -'.html'.length), 10),
    htmlFile: `ui-prototypes/${name}`,
  }));
  let targetRel = typeof htmlFile === 'string' && htmlFile.trim() ? htmlFile.trim() : '';
  if (!targetRel) {
    if (names.length === 0) {
      return { protocol: 1, ok: true, taskDir: resolvedTask, html: '', htmlFile: '', availableRevisions };
    }
    targetRel = `ui-prototypes/${names[names.length - 1]}`;
  }
  if (!/^ui-prototypes\/ui-prototype-\d{6}\.html$/.test(targetRel)) {
    throw new ControlNotDispatchedError('ui-prototype htmlFile must reference a ui-prototypes HTML file');
  }
  const resolvedFile = await realpath(join(resolvedTask, targetRel)).catch(() => null);
  if (!resolvedFile || !insideDir(protoDir, resolvedFile)) {
    return { protocol: 1, ok: true, taskDir: resolvedTask, html: '', htmlFile: targetRel, availableRevisions };
  }
  const info = await stat(resolvedFile).catch(() => null);
  if (!info || !info.isFile() || info.size > MAX_UX_FILE_BYTES) {
    return { protocol: 1, ok: true, taskDir: resolvedTask, html: '', htmlFile: targetRel, availableRevisions };
  }
  const html = await readFile(resolvedFile, 'utf8');
  return { protocol: 1, ok: true, taskDir: resolvedTask, html, htmlFile: targetRel, availableRevisions };
}

function classifyArtifactKind(relPath) {
  const ext = extname(relPath).toLowerCase();
  if (ext === '.html' || ext === '.htm') return 'html';
  if (ext === '.md' || ext === '.markdown') return 'markdown';
  if (ext === '.json' || ext === '.jsonl') return 'json';
  if (Object.prototype.hasOwnProperty.call(PREVIEW_IMAGE_MIMES, ext)) return 'image';
  if (['.ts', '.tsx', '.js', '.jsx', '.mjs', '.css', '.go', '.py', '.sh', '.yml', '.yaml', '.toml'].includes(ext)) return 'code';
  return 'text';
}

async function resolveConfinedArtifact(taskDir, relPath, cwd) {
  if (typeof relPath !== 'string' || !relPath.trim() || relPath.includes('\0') || isAbsolute(relPath)) {
    throw new ControlNotDispatchedError('artifact path must be a non-empty relative path');
  }
  const cleanRel = relPath.trim().replace(/^\/+/, '');
  const roots = [];
  if (typeof taskDir === 'string' && isAbsolute(taskDir) && !taskDir.includes('\0')) {
    const resolvedTask = await realpath(taskDir).catch(() => null);
    if (resolvedTask) roots.push(resolvedTask);
  }
  if (typeof cwd === 'string' && isAbsolute(cwd) && !cwd.includes('\0')) {
    const resolvedCwd = await realpath(cwd).catch(() => null);
    if (resolvedCwd && !roots.includes(resolvedCwd)) roots.push(resolvedCwd);
  }
  if (roots.length === 0) {
    throw new ControlNotDispatchedError('artifact access requires an existing taskDir or cwd');
  }
  for (const root of roots) {
    const candidate = await realpath(join(root, cleanRel)).catch(() => null);
    if (candidate && insideDir(root, candidate)) {
      const info = await stat(candidate).catch(() => null);
      if (info?.isFile()) {
        return { resolvedFile: candidate, root, relPath: cleanRel, size: info.size };
      }
    }
  }
  throw new ControlNotDispatchedError(`artifact not found within task or workspace: ${cleanRel}`);
}

async function readArtifactFile(taskDir, relPath, cwd) {
  const { resolvedFile, relPath: cleanRel, size } = await resolveConfinedArtifact(taskDir, relPath, cwd);
  const kind = classifyArtifactKind(cleanRel);
  if (kind === 'image') {
    const ext = extname(cleanRel).toLowerCase();
    const limit = ext === '.svg' ? MAX_CANDIDATE_FILE_BYTES : MAX_PREVIEW_IMAGE_BYTES;
    if (size > limit) {
      throw new ControlNotDispatchedError(`image artifact exceeds ${limit} byte preview limit`);
    }
    const buf = await readFile(resolvedFile);
    const mimeType = PREVIEW_IMAGE_MIMES[ext] || 'image/png';
    return {
      protocol: 1,
      ok: true,
      relPath: cleanRel,
      absPath: resolvedFile,
      kind: 'image',
      mimeType,
      dataUrl: `data:${mimeType};base64,${buf.toString('base64')}`,
      content: ext === '.svg' ? buf.toString('utf8') : '',
      bytes: size,
    };
  }
  if (size > MAX_CANDIDATE_FILE_BYTES) {
    throw new ControlNotDispatchedError(`artifact exceeds ${MAX_CANDIDATE_FILE_BYTES} byte preview limit`);
  }
  const content = await readFile(resolvedFile, 'utf8');
  return {
    protocol: 1,
    ok: true,
    relPath: cleanRel,
    absPath: resolvedFile,
    kind,
    content,
    bytes: size,
  };
}

const ALLOWED_EXTERNAL_URL_RE = /^(?:https?:\/\/(?:localhost|127\.0\.0\.1|\[::1\])(?::\d{1,5})?(?:\/[^\s]*)?|https:\/\/github\.com\/[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+(?:\/[^\s]*)?)$/;

async function openAllowedExternalUrl(rawUrl) {
  const url = typeof rawUrl === 'string' ? rawUrl.trim() : '';
  if (!url || !ALLOWED_EXTERNAL_URL_RE.test(url)) {
    throw new ControlNotDispatchedError('open-url only allows localhost/127.0.0.1 or GitHub repository URLs');
  }
  const opener = process.platform === 'darwin' ? 'open' : process.platform === 'linux' ? 'xdg-open' : '';
  if (!opener) {
    return { protocol: 1, ok: true, opened: false, url };
  }
  await new Promise((resolve, reject) => {
    execFile(opener, [url], { timeout: 10000 }, error => (error ? reject(error) : resolve()));
  });
  return { protocol: 1, ok: true, opened: true, url };
}

async function revealConfinedPath(taskDir, cwd, relPath) {
  const roots = [];
  if (typeof cwd === 'string' && isAbsolute(cwd) && !cwd.includes('\0')) {
    const r = await realpath(cwd).catch(() => null);
    if (r) roots.push(r);
  }
  if (typeof taskDir === 'string' && isAbsolute(taskDir) && !taskDir.includes('\0')) {
    const r = await realpath(taskDir).catch(() => null);
    if (r && !roots.includes(r)) roots.push(r);
  }
  if (roots.length === 0) {
    throw new ControlNotDispatchedError('reveal-path requires an existing taskDir or cwd');
  }
  let target = roots[0];
  let revealFile = false;
  if (typeof relPath === 'string' && relPath.trim()) {
    const cleanRel = relPath.trim().replace(/^\/+/, '');
    if (isAbsolute(relPath) || relPath.includes('\0')) {
      throw new ControlNotDispatchedError('reveal-path relPath must be relative');
    }
    let found = null;
    for (const root of roots) {
      const candidate = await realpath(join(root, cleanRel)).catch(() => null);
      if (candidate && insideDir(root, candidate)) {
        found = candidate;
        break;
      }
    }
    if (!found) {
      throw new ControlNotDispatchedError(`path not found within workspace or task: ${cleanRel}`);
    }
    target = found;
    revealFile = Boolean((await stat(target).catch(() => null))?.isFile());
  }
  const opener = process.platform === 'darwin' ? 'open' : process.platform === 'linux' ? 'xdg-open' : '';
  if (!opener) {
    return { protocol: 1, ok: true, opened: false, absPath: target };
  }
  const args = process.platform === 'darwin' && revealFile ? ['-R', target] : [target];
  await new Promise((resolve, reject) => {
    execFile(opener, args, { timeout: 10000 }, error => (error ? reject(error) : resolve()));
  });
  return { protocol: 1, ok: true, opened: true, absPath: target };
}

async function readDeliveryRuntimeMeta(ctx) {
  const sessionController = ctx.get?.('sessionController');
  const agentPresets = ctx.get?.('agentPresets');
  const agentTeams = ctx.get?.('agentTeams');
  const sandboxPolicy = ctx.get?.('sandboxPolicy');
  let modelCatalog = null;
  if (typeof sessionController?.modelCatalog === 'function') {
    try {
      modelCatalog = await sessionController.modelCatalog();
    } catch {
      modelCatalog = null;
    }
  }
  let presetRoster = null;
  if (typeof agentPresets?.list === 'function') {
    try {
      presetRoster = await agentPresets.list();
    } catch {
      presetRoster = null;
    }
  }
  return {
    protocol: 1,
    ok: true,
    hasSessionController: Boolean(sessionController),
    hasAgentTeams: Boolean(agentTeams),
    hasSandboxPolicy: Boolean(sandboxPolicy),
    modelCatalog,
    presetRoster,
  };
}

function unwrapRemoteOrDirect(value) {
  if (value && typeof value === 'object' && 'ok' in value && 'value' in value) {
    return value.ok ? value.value : null;
  }
  return value;
}

const LOOPBACK_ONLY_URL_RE = /^https?:\/\/(?:localhost|127\.0\.0\.1|\[::1\])(?::\d{1,5})?(?:\/[^\s]*)?$/;
const ANSI_ESCAPE_RE = /\x1b\[[0-9;]*[A-Za-z]/g;

async function probeLoopbackUrl(url, timeoutMs = 600) {
  if (!url || !LOOPBACK_ONLY_URL_RE.test(url)) return false;
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeoutMs);
  try {
    const res = await fetch(url, { method: 'GET', signal: ctrl.signal, redirect: 'manual' });
    return res.status > 0 && res.status < 500;
  } catch {
    return false;
  } finally {
    clearTimeout(timer);
  }
}

function killProcessGroup(pid, sig) {
  if (!pid || !Number.isInteger(pid) || pid <= 0) return;
  try {
    process.kill(-pid, sig);
  } catch {
    try {
      process.kill(pid, sig);
    } catch {
      // Process already exited.
    }
  }
}

class PreviewServerManager {
  constructor() {
    this.servers = new Map();
  }

  _serialize(entry, reachable) {
    if (!entry) {
      return {
        running: false,
        starting: false,
        reachable: Boolean(reachable),
        url: '',
        command: '',
        pid: null,
        logs: [],
        exitCode: null,
        error: null,
      };
    }
    return {
      running: entry.running,
      starting: entry.starting,
      reachable: Boolean(reachable),
      taskDir: entry.taskDir,
      cwd: entry.cwd,
      url: entry.url,
      command: entry.command,
      pid: entry.running ? entry.pid : null,
      logs: entry.logs.slice(-120),
      exitCode: entry.exitCode,
      error: entry.error,
    };
  }

  async status(taskDir, fallbackUrl) {
    const entry = taskDir ? this.servers.get(taskDir) : null;
    const probeUrl = entry?.url || (typeof fallbackUrl === 'string' && LOOPBACK_ONLY_URL_RE.test(fallbackUrl.trim()) ? fallbackUrl.trim() : '');
    const reachable = probeUrl ? await probeLoopbackUrl(probeUrl, 500) : false;
    return { protocol: 1, ok: true, previewServer: this._serialize(entry, reachable) };
  }

  async stop(taskDir) {
    const entry = taskDir ? this.servers.get(taskDir) : null;
    if (!entry) {
      return { protocol: 1, ok: true, previewServer: this._serialize(null, false) };
    }
    const child = entry.child;
    entry.running = false;
    entry.starting = false;
    entry.child = null;
    if (child && child.exitCode === null && !child.killed) {
      await new Promise(resolve => {
        let done = false;
        const finish = () => {
          if (done) return;
          done = true;
          clearTimeout(forceTimer);
          resolve();
        };
        child.once('exit', finish);
        killProcessGroup(child.pid, 'SIGTERM');
        const forceTimer = setTimeout(() => {
          killProcessGroup(child.pid, 'SIGKILL');
          finish();
        }, 2000);
      });
    }
    this.servers.delete(taskDir);
    return { protocol: 1, ok: true, previewServer: this._serialize(null, false) };
  }

  stopAll() {
    for (const [taskDir, entry] of this.servers.entries()) {
      if (entry.child && entry.child.exitCode === null && !entry.child.killed) {
        killProcessGroup(entry.child.pid, 'SIGTERM');
      }
      this.servers.delete(taskDir);
    }
  }

  async start(control, { taskDir, cwd, commandKind }, signal) {
    if (typeof taskDir !== 'string' || !isAbsolute(taskDir) || taskDir.includes('\0')) {
      throw new ControlNotDispatchedError('preview-server start requires an absolute taskDir');
    }
    if (typeof cwd !== 'string' || !isAbsolute(cwd) || cwd.includes('\0')) {
      throw new ControlNotDispatchedError('preview-server start requires an absolute cwd');
    }
    const resolvedCwd = await realpath(cwd);
    if (!(await stat(resolvedCwd)).isDirectory()) {
      throw new ControlNotDispatchedError('preview-server cwd must be an existing directory');
    }
    // Security invariant: only execute a command verified by the Go engine's deterministic Runbook.
    const inspectRes = await control(
      { action: 'delivery', taskDir, cwd: resolvedCwd, delivery: { action: 'inspect' } },
      undefined,
      signal,
    );
    const runbook = inspectRes?.delivery?.handoff?.runbook;
    const commands = Array.isArray(runbook?.commands) ? runbook.commands : [];
    const serverCmds = commands.filter(c => c && c.serverCapable && typeof (c.rawCommand || c.displayCommand) === 'string');
    const selected =
      (commandKind ? serverCmds.find(c => c.kind === commandKind) : null) ||
      serverCmds[0];
    if (!selected) {
      throw new ControlNotDispatchedError('当前项目未检测到可托管启动的本地服务命令（CLI/库或纯文档任务无需启动服务）。');
    }
    const rawCommand = String(selected.rawCommand || selected.displayCommand || '').trim();
    const initialUrl = typeof runbook?.previewUrl === 'string' && LOOPBACK_ONLY_URL_RE.test(runbook.previewUrl.trim())
      ? runbook.previewUrl.trim()
      : 'http://127.0.0.1:5173';

    await this.stop(taskDir);
    // Stop any other task's managed server bound to the exact same URL to avoid port collision.
    for (const [otherTask, otherEntry] of this.servers.entries()) {
      if (otherTask !== taskDir && otherEntry.url === initialUrl) {
        await this.stop(otherTask);
      }
    }

    const entry = {
      taskDir,
      cwd: resolvedCwd,
      url: initialUrl,
      command: rawCommand,
      child: null,
      pid: null,
      running: true,
      starting: true,
      exitCode: null,
      error: null,
      logs: [`$ ${rawCommand}`],
    };
    this.servers.set(taskDir, entry);

    const pushLog = chunk => {
      const cleaned = String(chunk).replace(ANSI_ESCAPE_RE, '');
      for (const rawLine of cleaned.split(/\r?\n/)) {
        const line = rawLine.trimEnd();
        if (!line) continue;
        entry.logs.push(line);
        if (entry.logs.length > 200) entry.logs.splice(0, entry.logs.length - 200);
        const urlMatch = line.match(/https?:\/\/(?:localhost|127\.0\.0\.1|\[::1\]):\d{2,5}(?:\/[^\s]*)?/);
        if (urlMatch && LOOPBACK_ONLY_URL_RE.test(urlMatch[0])) {
          entry.url = urlMatch[0].replace(/\/$/, '');
        }
      }
    };

    const child = spawn('/bin/sh', ['-lc', rawCommand], {
      cwd: resolvedCwd,
      detached: true,
      stdio: ['ignore', 'pipe', 'pipe'],
      env: { ...process.env, FORCE_COLOR: '0', CI: 'false' },
    });
    entry.child = child;
    entry.pid = child.pid ?? null;
    child.stdout?.setEncoding('utf8');
    child.stderr?.setEncoding('utf8');
    child.stdout?.on('data', pushLog);
    child.stderr?.on('data', pushLog);
    child.on('error', err => {
      entry.running = false;
      entry.starting = false;
      entry.error = err instanceof Error ? err.message : String(err);
    });
    child.on('exit', (code, sig) => {
      entry.running = false;
      entry.starting = false;
      entry.exitCode = code;
      if (code !== 0 && !entry.error) {
        entry.error = sig ? `预览服务因信号 ${sig} 退出` : `预览服务异常退出（exit ${code}）`;
      }
    });

    // Wait up to 15s for the loopback server to respond.
    const deadline = Date.now() + 15000;
    let reachable = false;
    while (Date.now() < deadline && entry.running && !signal?.aborted) {
      if (await probeLoopbackUrl(entry.url, 400)) {
        reachable = true;
        break;
      }
      await new Promise(r => setTimeout(r, 300));
    }
    entry.starting = false;
    if (!reachable && entry.running && !entry.error) {
      entry.error = `服务进程已启动（PID ${entry.pid}），但 15s 内未在 ${entry.url} 收到响应，请展开日志查看实际端口或报错。`;
    }
    return {
      protocol: 1,
      ok: true,
      previewServer: this._serialize(entry, reachable),
    };
  }
}

async function launchDeliveryHandoff(ctx, control, input, signal) {
  const effectiveSignal = signal ?? new AbortController().signal;
  const taskDir = typeof input.taskDir === 'string' ? input.taskDir : '';
  const worktreeCwd = typeof input.cwd === 'string' ? input.cwd : '';
  const workspaceCwd = typeof input.workspaceCwd === 'string' && isAbsolute(input.workspaceCwd)
    ? input.workspaceCwd
    : worktreeCwd;
  const intent = ['preview', 'merge-local', 'push-pr', 'custom'].includes(input.intent) ? input.intent : 'custom';
  const title = typeof input.title === 'string' && input.title.trim()
    ? input.title.trim().slice(0, 120)
    : `Flywheel 交付 · ${intent}`;
  const prompt = typeof input.prompt === 'string' ? input.prompt.trim() : '';
  if (!prompt || prompt.length > 65536) {
    throw new ControlNotDispatchedError('launch-delivery-handoff requires a bounded handoff prompt');
  }
  if (!workspaceCwd || !isAbsolute(workspaceCwd)) {
    throw new ControlNotDispatchedError('launch-delivery-handoff requires an absolute workspaceCwd');
  }
  const sessionController = ctx.get?.('sessionController');
  if (!sessionController || typeof sessionController.create !== 'function' || typeof sessionController.prompt !== 'function') {
    return {
      protocol: 1,
      ok: true,
      launched: false,
      fallbackPrompt: prompt,
      reason: '当前 DSH 运行环境未挂载 sessionController，已提供交接指令供复制。',
    };
  }

  // 1. Resolve Agent Preset: default "heavy", gracefully fall back to "daily" -> host default if unavailable.
  const requestedPreset = typeof input.agentPreset === 'string' && input.agentPreset.trim()
    ? input.agentPreset.trim()
    : 'heavy';
  let resolvedPreset = requestedPreset === 'auto' ? '' : requestedPreset;
  let presetFallbackReason = '';
  const agentPresets = ctx.get?.('agentPresets');
  if (resolvedPreset && typeof agentPresets?.list === 'function') {
    try {
      const roster = unwrapRemoteOrDirect(await agentPresets.list());
      const items = Array.isArray(roster?.presets)
        ? roster.presets
        : Array.isArray(roster?.items)
          ? roster.items
          : Array.isArray(roster)
            ? roster
            : [];
      const ids = new Set(items.map(p => p?.id).filter(Boolean));
      if (ids.size > 0 && !ids.has(resolvedPreset)) {
        if (ids.has('daily')) {
          presetFallbackReason = `Preset "${resolvedPreset}" unavailable; fell back to "daily"`;
          resolvedPreset = 'daily';
        } else {
          presetFallbackReason = `Preset "${resolvedPreset}" unavailable; fell back to DSH default`;
          resolvedPreset = '';
        }
      }
    } catch {
      // Keep requested preset if roster lookup fails; create() will handle it.
    }
  }

  // 2. Create session under Option B (main repo workspace — attaching via workspaceId when registered
  // so DSH automatically mounts the session under the project workspace in the left sidebar).
  const resolvedWorkspace = await realpath(workspaceCwd).catch(() => workspaceCwd);
  let matchedWorkspaceId = '';
  try {
    const registry = ctx.get?.('workspaceRegistry');
    const workspaces = typeof registry?.list === 'function' ? registry.list() : [];
    for (const ws of workspaces) {
      if (!ws?.id || !ws?.path) continue;
      const wsReal = await realpath(ws.path).catch(() => ws.path);
      if (wsReal === resolvedWorkspace || ws.path === workspaceCwd) {
        matchedWorkspaceId = ws.id;
        break;
      }
    }
  } catch {
    matchedWorkspaceId = '';
  }
  const baseLocation = matchedWorkspaceId ? { workspaceId: matchedWorkspaceId } : { cwd: workspaceCwd };
  const createPayload = { ...baseLocation, ...(resolvedPreset ? { agentPreset: resolvedPreset } : {}) };
  let created;
  try {
    created = unwrapRemoteOrDirect(await sessionController.create(createPayload));
  } catch (err) {
    if (resolvedPreset) {
      presetFallbackReason = `Preset "${resolvedPreset}" rejected; fell back to DSH default`;
      resolvedPreset = '';
      created = unwrapRemoteOrDirect(await sessionController.create(baseLocation));
    } else {
      throw err;
    }
  }
  const sessionId = created?.sessionId;
  if (typeof sessionId !== 'string' || !sessionId) {
    throw new ControlNotDispatchedError('DSH sessionController.create did not return a sessionId');
  }

  // 3. Permission mode + cross-worktree sandbox writable root registration (Option B safeguard).
  const permissionMode = ['default', 'workspace-write', 'danger-full-access', 'read-only'].includes(input.permissionMode)
    ? input.permissionMode
    : 'default';
  const liveSession = ctx.get?.('sessions')?.get?.(sessionId);
  if (permissionMode !== 'default' && typeof liveSession?.append === 'function') {
    try {
      liveSession.append('sandbox/mode', { mode: permissionMode });
    } catch {
      // Non-fatal if host uses a different sandbox event handler.
    }
  }
  let worktreeGranted = false;
  const resolvedWorktree = worktreeCwd ? await realpath(worktreeCwd).catch(() => '') : '';
  if (resolvedWorktree && resolvedWorktree !== resolvedWorkspace) {
    const sandboxPolicy = ctx.get?.('sandboxPolicy');
    if (liveSession && typeof sandboxPolicy?.registerWritableRoot === 'function') {
      try {
        sandboxPolicy.registerWritableRoot(liveSession, resolvedWorktree);
        worktreeGranted = true;
      } catch {
        worktreeGranted = false;
      }
    }
  }

  // 4. Select model: match against live modelCatalog groups so provider aliases (e.g. chatgpt vs openai) resolve cleanly.
  let resolvedProvider = typeof input.provider === 'string' && input.provider.trim() && input.provider !== 'auto'
    ? input.provider.trim()
    : '';
  let resolvedModel = typeof input.model === 'string' && input.model.trim() && input.model !== 'auto'
    ? input.model.trim()
    : '';
  let resolvedEffort = typeof input.reasoningEffort === 'string' && input.reasoningEffort.trim() && input.reasoningEffort !== 'auto'
    ? input.reasoningEffort.trim()
    : '';
  if (resolvedModel && typeof sessionController.modelCatalog === 'function') {
    try {
      const catalog = unwrapRemoteOrDirect(await sessionController.modelCatalog());
      const groups = Array.isArray(catalog?.groups) ? catalog.groups : [];
      const exactGroup = groups.find(g => g?.id === resolvedProvider && Array.isArray(g.models) && g.models.some(m => m?.id === resolvedModel));
      if (!exactGroup) {
        const byModel = groups.find(g => Array.isArray(g?.models) && g.models.some(m => m?.id === resolvedModel));
        if (byModel?.id) resolvedProvider = byModel.id;
      }
    } catch {
      // Proceed with configured provider/model.
    }
  }
  if (resolvedProvider && resolvedModel && typeof sessionController.selectModel === 'function') {
    try {
      await sessionController.selectModel({
        sessionId,
        provider: resolvedProvider,
        model: resolvedModel,
        ...(resolvedEffort ? { reasoningEffort: resolvedEffort } : {}),
      });
    } catch {
      // Gracefully keep DSH host default model if requested provider/model is not logged in.
      resolvedProvider = '';
      resolvedModel = '';
      resolvedEffort = '';
    }
  }

  // 5. Agent Team (default OFF to avoid .git/index.lock contention during serial delivery).
  // Host ctx.agentTeams.setEnabled expects the live Agent instance (dsh-agent-team/lib/types/index.d.ts:45).
  const agentTeam = Boolean(input.agentTeam);
  const agentTeams = ctx.get?.('agentTeams');
  if (typeof agentTeams?.setEnabled === 'function') {
    try {
      const liveAgent = ctx.get?.('agents')?.get?.(sessionId);
      await agentTeams.setEnabled(liveAgent ?? sessionId, agentTeam, effectiveSignal);
    } catch {
      // Non-fatal if agent-team plugin is not mounted.
    }
  }

  // 6. Rename & immediately dispatch the handoff prompt (MUST pass AbortSignal to SessionController.prompt!).
  if (typeof sessionController.rename === 'function') {
    try {
      await sessionController.rename({ sessionId, title });
    } catch {
      // Non-fatal.
    }
  }
  await sessionController.prompt(
    {
      requestId: randomUUID(),
      sessionId,
      mode: 'queue',
      content: [{ type: 'text', text: prompt }],
    },
    effectiveSignal,
  );

  // 7. Record Stage 4 Delivery Session Node into state.json via Go control engine.
  let recorded = null;
  if (taskDir && worktreeCwd) {
    try {
      recorded = await control(
        {
          action: 'deliver',
          taskDir,
          cwd: worktreeCwd,
          delivery: {
            action: 'record-handoff',
            ...(typeof input.revision === 'number' && input.revision >= 1 ? { revision: input.revision } : {}),
            ...(typeof input.headBranch === 'string' && input.headBranch ? { headBranch: input.headBranch } : {}),
            handoffSession: {
              'session-id': sessionId,
              intent,
              title,
              ...(resolvedPreset ? { 'agent-preset': resolvedPreset } : {}),
              ...(resolvedProvider ? { provider: resolvedProvider } : {}),
              ...(resolvedModel ? { model: resolvedModel } : {}),
              ...(resolvedEffort ? { 'reasoning-effort': resolvedEffort } : {}),
              'permission-mode': permissionMode,
              'agent-team': agentTeam,
              'created-at': new Date().toISOString(),
            },
          },
        },
        undefined,
        signal,
        'ui:handoff-' + randomUUID(),
      );
    } catch {
      // Session already started; do not lose the sessionId even if ledger write races.
    }
  }

  return {
    protocol: 1,
    ok: true,
    launched: true,
    sessionId,
    title,
    intent,
    agentPreset: resolvedPreset || 'default',
    ...(presetFallbackReason ? { presetFallbackReason } : {}),
    provider: resolvedProvider,
    model: resolvedModel,
    reasoningEffort: resolvedEffort,
    permissionMode,
    agentTeam,
    worktreeGranted,
    ...(recorded?.state ? { state: recorded.state } : {}),
    ...(recorded?.delivery ? { delivery: recorded.delivery } : {}),
  };
}

async function openArtifactFile(taskDir, relPath, cwd) {
  const { resolvedFile, relPath: cleanRel } = await resolveConfinedArtifact(taskDir, relPath, cwd);
  const opener = process.platform === 'darwin' ? 'open' : process.platform === 'linux' ? 'xdg-open' : '';
  if (!opener) {
    return { protocol: 1, ok: true, opened: false, absPath: resolvedFile, relPath: cleanRel };
  }
  await new Promise((resolve, reject) => {
    execFile(opener, [resolvedFile], { timeout: 10000 }, error => (error ? reject(error) : resolve()));
  });
  return { protocol: 1, ok: true, opened: true, absPath: resolvedFile, relPath: cleanRel };
}

async function readUXReview(taskDir, packet) {
  if (typeof taskDir !== 'string' || !isAbsolute(taskDir) || taskDir.includes('\0')) {
    throw new ControlNotDispatchedError('ux-review requires an absolute taskDir');
  }
  if (typeof packet !== 'string' || !/^(?:M\d{2,}-(?:T|FIX-)\d{2,}|FINAL-FIX-\d{2,})$/.test(packet)) {
    throw new ControlNotDispatchedError('ux-review requires an exact packet ID');
  }
  const resolvedTask = await realpath(taskDir);
  const reportsPath = join(resolvedTask, 'reports');
  let resolvedReports;
  try {
    resolvedReports = await realpath(reportsPath);
  } catch {
    return { protocol: 1, ok: true, taskDir: resolvedTask, packet, uxReview: null };
  }
  if (!insideDir(resolvedTask, resolvedReports)) {
    return { protocol: 1, ok: true, taskDir: resolvedTask, packet, uxReview: null };
  }
  const filePath = join(resolvedReports, `${packet}.ux-review.json`);
  let resolvedFile;
  try {
    resolvedFile = await realpath(filePath);
  } catch {
    return { protocol: 1, ok: true, taskDir: resolvedTask, packet, uxReview: null };
  }
  if (!insideDir(resolvedReports, resolvedFile)) {
    return { protocol: 1, ok: true, taskDir: resolvedTask, packet, uxReview: null };
  }
  const info = await stat(resolvedFile);
  if (!info.isFile() || info.size > MAX_UX_FILE_BYTES) {
    return { protocol: 1, ok: true, taskDir: resolvedTask, packet, uxReview: null };
  }
  const parsed = JSON.parse(await readFile(resolvedFile, 'utf8'));
  return { protocol: 1, ok: true, taskDir: resolvedTask, packet, uxReview: parsed };
}

function yamlString(value) {
  return JSON.stringify(String(value ?? ''));
}

async function hasWarpApp() {
  try {
    await access('/Applications/Warp.app');
    return true;
  } catch {
    return false;
  }
}

async function openResumeInTerminal(harness, sessionId, cwd, sessionTitle, preferredTerminal) {
  const info = buildResumeInfo(harness, sessionId, cwd);
  if (!info || info.kind !== 'cli' || !info.command) {
    throw new ControlNotDispatchedError('open-terminal requires a valid CLI harness and sessionId');
  }
  let resolvedCwd = info.cwd || '';
  if (resolvedCwd) {
    resolvedCwd = await realpath(resolvedCwd).catch(() => '');
    if (!resolvedCwd || !(await stat(resolvedCwd).catch(() => null))?.isDirectory()) {
      throw new ControlNotDispatchedError('open-terminal cwd must be an existing directory');
    }
  }
  if (process.platform !== 'darwin') {
    return { protocol: 1, ok: true, launched: false, terminal: 'none', command: info.command, providerLabel: info.providerLabel };
  }
  const useWarp =
    preferredTerminal === 'warp' ||
    (preferredTerminal !== 'terminal' && (await hasWarpApp()));
  if (useWarp) {
    const cleanTitle =
      typeof sessionTitle === 'string' && sessionTitle.trim()
        ? sessionTitle.trim().slice(0, 80)
        : `Flywheel · ${info.providerLabel}`;
    // Strip leading `cd '...' && ` when Warp sets tab cwd natively; keep full command if no cwd.
    const execCmd = resolvedCwd && info.command.includes(' && ')
      ? info.command.slice(info.command.indexOf(' && ') + 4)
      : info.command;
    const launchFile = join(tmpdir(), `flywheel-warp-resume-${randomUUID().slice(0, 8)}.yaml`);
    const yaml = [
      '---',
      `name: ${yamlString(cleanTitle)}`,
      'active_window_index: 0',
      'windows:',
      '  - tabs:',
      `      - title: ${yamlString(cleanTitle)}`,
      '        layout:',
      `          cwd: ${yamlString(resolvedCwd || process.cwd())}`,
      '          commands:',
      `            - exec: ${yamlString(execCmd)}`,
      '',
    ].join('\n');
    await writeFile(launchFile, yaml, { mode: 0o600 });
    await new Promise((resolve, reject) => {
      execFile('open', [`warp://launch/${encodeURI(launchFile)}`], { timeout: 10000 }, error =>
        error ? reject(error) : resolve(),
      );
    });
    return { protocol: 1, ok: true, launched: true, terminal: 'warp', command: info.command, providerLabel: info.providerLabel };
  }
  await new Promise((resolve, reject) => {
    execFile(
      'osascript',
      [
        '-e', 'on run argv',
        '-e', 'tell application "Terminal"',
        '-e', 'do script (item 1 of argv)',
        '-e', 'activate',
        '-e', 'end tell',
        '-e', 'end run',
        '--',
        info.command,
      ],
      { timeout: 10000 },
      error => (error ? reject(error) : resolve()),
    );
  });
  return { protocol: 1, ok: true, launched: true, terminal: 'terminal', command: info.command, providerLabel: info.providerLabel };
}

async function waitForLiveTraceGrowth(taskDir, traceId, sinceBytes, signal) {
  if (typeof sinceBytes !== 'number' || !Number.isFinite(sinceBytes) || sinceBytes < 0) return;
  if (typeof taskDir !== 'string' || !isAbsolute(taskDir) || typeof traceId !== 'string' || !/^[A-Za-z0-9_.-]{1,200}$/.test(traceId)) {
    return;
  }
  const resolvedTask = await realpath(taskDir).catch(() => null);
  if (!resolvedTask) return;
  const tracesDir = join(resolvedTask, '.traces');
  const fileName = `live-${traceId}.jsonl`;
  const filePath = join(tracesDir, fileName);
  const current = await stat(filePath).catch(() => null);
  if (!current || current.size !== sinceBytes) return;

  await new Promise(resolve => {
    let settled = false;
    let watcher = null;
    const finish = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      signal?.removeEventListener('abort', finish);
      try { watcher?.close(); } catch { /* ignore */ }
      resolve();
    };
    const timer = setTimeout(finish, 1500);
    signal?.addEventListener('abort', finish, { once: true });
    try {
      watcher = watch(tracesDir, (_event, changed) => {
        if (changed && changed !== fileName) return;
        void stat(filePath).then(
          info => {
            if (info.size !== sinceBytes) finish();
          },
          () => finish(),
        );
      });
      watcher.on('error', finish);
    } catch {
      finish();
    }
  });
}

async function walkRepoImages(rootCwd, signal) {
  if (typeof rootCwd !== 'string' || !isAbsolute(rootCwd) || rootCwd.includes('\0')) {
    throw new ControlNotDispatchedError('listRepoImages requires an absolute directory path');
  }
  const root = await realpath(rootCwd);
  if (!(await stat(root)).isDirectory()) {
    throw new ControlNotDispatchedError('listRepoImages target must be a directory');
  }
  const files = [];
  const walk = async (dir, depth) => {
    if (signal?.aborted || depth > MAX_IMAGE_DEPTH || files.length >= MAX_IMAGE_RESULTS) return;
    let entries;
    try { entries = await readdir(dir, { withFileTypes: true }); } catch { return; }
    entries.sort((a, b) => a.name.localeCompare(b.name));
    for (const entry of entries) {
      if (signal?.aborted || files.length >= MAX_IMAGE_RESULTS) break;
      if (entry.name.startsWith('.') && entry.name !== '.github' && entry.name !== '.flywheel-attachments') continue;
      if (SKIP_DIRS.has(entry.name)) continue;
      const full = join(dir, entry.name);
      let info;
      try { info = await lstat(full); } catch { continue; }
      if (info.isSymbolicLink()) continue;
      if (info.isDirectory()) {
        await walk(full, depth + 1);
      } else if (info.isFile()) {
        const ext = extname(entry.name).toLowerCase();
        if (IMAGE_EXTENSIONS.has(ext)) {
          const rel = relative(root, full).split(sep).join('/');
          files.push({ path: rel, bytes: info.size, ext: ext.slice(1) });
        }
      }
    }
  };
  await walk(root, 0);
  return { protocol: 1, ok: true, cwd: root, files };
}

const initializers = [];

// Direct Typert Remote service powering Flywheel UI v2 across all 4 native DSH
// slots without requiring an active chat conversation or LLM agent session.
// Model tools (flywheel_launch / flywheel_control) never have access to act().
export class ConsoleReadService extends Service {
  constructor(ctx, control, failure, defaultCwd) {
    super(ctx, 'flywheelConsole');
    this.typertRemote = bindTypertRemote(this, 'flywheelConsole');
    this.control = control;
    this.failure = failure;
    this.defaultCwd = defaultCwd;
    this.previewServers = new PreviewServerManager();
    ctx.on?.('dispose', () => this.previewServers.stopAll());
    for (const initialize of initializers) initialize.call(this);
  }

  _signal(signal) {
    return signal ?? this.ctx.invocation?.peer?.signal;
  }

  async query(input, signal) {
    try {
      if (!input || typeof input !== 'object' || Array.isArray(input) || !consoleReadActions.has(input.action)) {
        throw new ControlNotDispatchedError('Unsupported Flywheel console query action');
      }
      if (input.action === 'planning' && (input.planning?.action !== 'status' || !validPlanningCommand(input.planning))) {
        throw new ControlNotDispatchedError('Console planning queries accept status only');
      }
      if (input.action === 'design-candidates') {
        const value = await readDesignCandidates(input.taskDir);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'ux-review') {
        const value = await readUXReview(input.taskDir, input.packet);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'ui-prototype') {
        const value = await readUIPrototype(input.taskDir, input.htmlFile);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'read-artifact') {
        const value = await readArtifactFile(input.taskDir, input.relPath, input.cwd ?? this.defaultCwd);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'traces') {
        const value = await readTaskTraces(input.taskDir);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'trace-detail') {
        if (typeof input.waitSinceBytes === 'number') {
          await waitForLiveTraceGrowth(input.taskDir, input.traceId, input.waitSinceBytes, this._signal(signal));
        }
        const value = await readTaskTraceDetail(input.taskDir, input.traceId);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'delivery-runtime-meta') {
        const value = await readDeliveryRuntimeMeta(this.ctx);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'preview-server-status') {
        const value = await this.previewServers.status(input.taskDir, input.url);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      const { hostSessionId, ...payload } = input;
      if (payload.cwd == null) payload.cwd = this.defaultCwd ?? process.cwd();
      try {
        const value = await this.control(payload, undefined, this._signal(signal), undefined, undefined, undefined, validHostSessionId(hostSessionId));
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      } catch (controlErr) {
        if (payload.action === 'delivery' && payload.delivery?.action === 'inspect') {
          try {
            const localValue = await readLocalDeliveryFallback(payload.cwd, payload.taskDir, controlErr);
            return { result: { kind: 'success', text: JSON.stringify(localValue) } };
          } catch {
            // Fall through to original control error.
          }
        }
        throw controlErr;
      }
    } catch (error) {
      return { result: { kind: 'error', text: JSON.stringify(this.failure(input, error)) } };
    }
  }

  async act(input, signal) {
    try {
      if (!input || typeof input !== 'object' || Array.isArray(input) || !consoleActActions.has(input.action)) {
        throw new ControlNotDispatchedError('Unsupported Flywheel console mutation action');
      }
      if (input.action === 'open-terminal') {
        const value = await openResumeInTerminal(input.harness, input.sessionId, input.cwd, input.sessionTitle, input.terminal);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'open-artifact') {
        const value = await openArtifactFile(input.taskDir, input.relPath, input.cwd ?? this.defaultCwd);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'save-attachment') {
        const value = await saveLocalAttachment(input.cwd ?? this.defaultCwd ?? process.cwd(), input.name, input.dataBase64);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'open-url') {
        const value = await openAllowedExternalUrl(input.url);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'reveal-path') {
        const value = await revealConfinedPath(input.taskDir, input.cwd ?? this.defaultCwd, input.relPath);
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'launch-delivery-handoff') {
        const value = await launchDeliveryHandoff(this.ctx, this.control, input, this._signal(signal));
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      if (input.action === 'preview-server') {
        const op = input.op === 'stop' ? 'stop' : 'start';
        const value = op === 'stop'
          ? await this.previewServers.stop(input.taskDir)
          : await this.previewServers.start(
              this.control,
              { taskDir: input.taskDir, cwd: input.cwd ?? this.defaultCwd, commandKind: input.commandKind },
              this._signal(signal),
            );
        return { result: { kind: 'success', text: JSON.stringify(value) } };
      }
      const { hostSessionId: rawSessionId, ...payload } = input;
      if (payload.cwd == null) payload.cwd = this.defaultCwd ?? process.cwd();
      const sessionId = validHostSessionId(rawSessionId);
      const commandId = 'ui-' + randomUUID();
      let humanPlanningAction;
      let humanSessionAction;
      let humanPacketAction;
      if (payload.action === 'planning' && payload.planning?.action === 'approve') {
        if (!validPlanningCommand(payload.planning)) {
          throw new ControlNotDispatchedError('Design approval requires a valid planning command');
        }
        humanPlanningAction = {
          kind: 'dsh',
          sessionId,
          commandId,
          'request-id': payload.planning['request-id'],
          revision: payload.planning.revision,
          design: { ...payload.planning.design },
          start: payload.planning.start ?? false,
        };
      }
      if (payload.action === 'session' && payload.session?.action === 'abandon') {
        if (!validSessionAbandonCommand(payload.session) || typeof payload.taskDir !== 'string' || !payload.taskDir) {
          throw new ControlNotDispatchedError('Session abandonment requires a valid session command and taskDir');
        }
        humanSessionAction = {
          kind: 'dsh',
          sessionId,
          commandId,
          taskDir: payload.taskDir,
          key: payload.session.key,
          invocation: payload.session.invocation,
          revision: payload.session.revision,
          action: 'abandon',
          reason: payload.session.reason,
        };
      }
      if (payload.action === 'packet') {
        if (!validPacketTriageCommand(payload.packet) || typeof payload.taskDir !== 'string' || !payload.taskDir) {
          throw new ControlNotDispatchedError('Packet triage requires a valid packet command and taskDir');
        }
        humanPacketAction = {
          kind: 'dsh',
          sessionId,
          commandId,
          taskDir: payload.taskDir,
          packetId: payload.packet['packet-id'],
          revision: payload.packet.revision,
          action: payload.packet.action,
          reason: payload.packet.reason,
          ...(payload.packet.guidance ? { guidance: payload.packet.guidance } : {}),
        };
      }
      let humanMilestoneAction;
      if (payload.action === 'milestone') {
        if (!validMilestoneTriageCommand(payload.milestone) || typeof payload.taskDir !== 'string' || !payload.taskDir) {
          throw new ControlNotDispatchedError('Milestone triage requires a valid milestone command and taskDir');
        }
        humanMilestoneAction = {
          kind: 'dsh',
          sessionId,
          commandId,
          taskDir: payload.taskDir,
          milestoneId: payload.milestone['milestone-id'],
          revision: payload.milestone.revision,
          action: payload.milestone.action,
          reason: payload.milestone.reason,
          ...(payload.milestone.guidance ? { guidance: payload.milestone.guidance } : {}),
        };
      }
      const value = await this.control(payload, undefined, this._signal(signal), 'ui:' + commandId, humanPlanningAction, humanSessionAction, sessionId, humanPacketAction, humanMilestoneAction);
      return { result: { kind: 'success', text: JSON.stringify(value) } };
    } catch (error) {
      return { result: { kind: 'error', text: JSON.stringify(this.failure(input, error)) } };
    }
  }

  async listRepoImages(cwd, signal) {
    try {
      const value = await walkRepoImages(cwd ?? this.defaultCwd ?? process.cwd(), this._signal(signal));
      return { result: { kind: 'success', text: JSON.stringify(value) } };
    } catch (error) {
      return { result: { kind: 'error', text: JSON.stringify(this.failure({ action: 'images' }, error)) } };
    }
  }
}

for (const name of ['query', 'act', 'listRepoImages']) {
  Remote(ConsoleReadService.prototype[name], {
    kind: 'method',
    name,
    static: false,
    private: false,
    addInitializer: initialize => initializers.push(initialize),
  });
}
