/* happy · 前端共享状态 Store、DOM 引用表、图标与通用 UI 辅助 */
import I18N, { t } from '../i18n.js';
import { esc, render, renderStreaming, sealStreaming, highlight } from './markdown/renderer.js';

export { I18N, t, esc };

export const $ = (sel, root = document) => root.querySelector(sel);
export const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

export const MD = { esc, render, renderStreaming, sealStreaming, highlight };
window.MD = MD;

export const MAX_DOM_MSGS = 120;
export const THEMES = ['light', 'dark', 'slate'];

export const thinkLabel = (k) => t('think.' + (k || 'off'));
export const permLabel = (k) => t(k === 'global' ? 'perm.global' : 'perm.workspace');
export const approvalShortLabel = (k) => {
  if (k === 'read-only') return t('perm.roShort');
  if (k === 'full') return t('perm.fullShort');
  if (k === 'auto') return t('perm.autoShort');
  return t('perm.askShort');
};

// 单一可变运行时 Store，供各 ES Module 共享
export const store = {
  appState: {
    mode: 'build',
    approval: 'ask',
    savedApproval: 'ask',
    legacyGoal: false,
    loopRounds: 5,
    loopCheck: '',
    usage: null,
    boundary: 'workspace',
    grantedDirs: [],
    thinking: 'off',
    lang: 'zh',
    pojia: false,
    running: false,
    workspace: '',
    workspaceName: '',
    branch: '',
    provider: '',
    model: '',
    contextTokens: 0,
    contextSize: 0,
    tokPerSec: 0,
    cacheHitPct: -1,
    lastCacheRead: 0,
    lastInputTokens: 0,
  },
  expandedProjects: new Set(),
  archived: [],
  trimmedEl: null,
  streamGenStart: 0,
  streamGenTokens: 0,
  curTurn: null,
  rafPending: false,
  autoScroll: true,
  approvals: [],
  activeModalKind: '',
  historyLoaded: false,
  toolTimer: null,
  sentHistory: [],
  histIdx: -1,
  draftBeforeHist: '',
  lastSnapErr: '',
  lastRecErr: '',
  baseDocTitle: document.title || 'happy-agent',
  activeNotification: null,
};

export const el = {
  ver: $('#ver'),
  btnCollapse: $('#btn-collapse'),
  btnSidebar: $('#btn-sidebar'),
  btnOpenProj: $('#btn-open-proj'),
  btnNew: $('#btn-new'),
  btnRefreshProjects: $('#btn-refresh-projects'),
  projectTree: $('#project-tree'),
  btnTrash: $('#btn-trash'),
  trashBadge: $('#trash-badge'),
  btnSettings: $('#btn-settings'),
  btnMcp: $('#btn-mcp'),
  mcpDot: $('#mcp-dot'),
  btnChanges: $('#btn-changes'),
  btnHelp: $('#btn-help'),
  crumbWs: $('#crumb-ws'),
  crumbBranch: $('#crumb-branch'),
  boundaryBtn: $('#boundary-btn'),
  boundaryLabel: $('#boundary-label'),
  speedPill: $('#speed-pill'),
  speedText: $('#speed-text'),
  cachePill: $('#cache-pill'),
  cacheText: $('#cache-text'),
  costPill: $('#cost-pill'),
  costText: $('#cost-text'),
  ctxRing: $('#ctx-ring'),
  ctxFill: $('#ctx-fill'),
  ctxText: $('#ctx-text'),
  btnExport: $('#btn-export'),
  themeSwitch: $('#theme-switch'),
  connBanner: $('#conn-banner'),
  envBanner: $('#env-banner'),
  scroller: $('#scroller'),
  stream: $('#stream'),
  welcomeWs: $('#welcome-ws'),
  suggests: $('#suggests'),
  jumpBottom: $('#jump-bottom'),
  cmdPop: $('#cmd-pop'),
  composer: $('#composer'),
  attachBar: $('#attach-bar'),
  btnAttach: $('#btn-attach'),
  modelChip: $('#model-chip'),
  modelProvider: $('#model-provider'),
  modelName: $('#model-name'),
  modeSeg: $('#mode-seg'),
  loopAnchor: $('#loop-anchor'),
  loopRoundsBtn: $('#loop-rounds-btn'),
  loopMenu: $('#loop-menu'),
  loopRoundsSeg: $('#loop-rounds-seg'),
  loopRoundsInput: $('#loop-rounds-input'),
  loopRoundsSave: $('#loop-rounds-save'),
  loopCheckInput: $('#loop-check-input'),
  loopCheckSave: $('#loop-check-save'),
  permBtn: $('#perm-btn'),
  permLabel: $('#perm-label'),
  permMenu: $('#perm-menu'),
  permEnvWarn: $('#perm-env-warn'),
  permPlanNote: $('#perm-plan-note'),
  permInfoPop: $('#perm-info-pop'),
  permInfoTitle: $('#perm-info-title'),
  permInfoBody: $('#perm-info-body'),
  permInfoClose: $('#perm-info-close'),
  permGranted: $('#perm-granted'),
  thinkBtn: $('#think-btn'),
  thinkLabel: $('#think-label'),
  thinkMenu: $('#think-menu'),
  pojiaBtn: $('#pojia-btn'),
  input: $('#input'),
  btnSend: $('#btn-send'),
  fileInput: $('#file-input'),
  dropOverlay: $('#drop-overlay'),
  modalRoot: $('#modal-root'),
  toasts: $('#toasts'),
};

export const ICONS = {
  agent: '<svg viewBox="0 0 24 24"><path d="M7 6v12M7 12.5c0-2.2 1.7-3.5 3.8-3.5s3.7 1.3 3.7 3.5V18"/><circle cx="18.5" cy="17" r="1.7" fill="var(--accent)" stroke="none"/></svg>',
  folder: '<svg class="proj-folder" viewBox="0 0 24 24"><path d="M3 7.5A2.5 2.5 0 0 1 5.5 5H9l2 2.2h7.5A2.5 2.5 0 0 1 21 9.7v7.8a2.5 2.5 0 0 1-2.5 2.5h-13A2.5 2.5 0 0 1 3 17.5z"/></svg>',
  projChev: '<svg class="proj-chev" viewBox="0 0 24 24"><path d="m9 6 6 6-6 6"/></svg>',
  plus: '<svg viewBox="0 0 24 24"><path d="M12 5v14M5 12h14"/></svg>',
  bash: '<svg viewBox="0 0 24 24"><path d="m7 8 4 4-4 4M13 16h4"/><rect x="3" y="4" width="18" height="16" rx="2.5"/></svg>',
  read: '<svg viewBox="0 0 24 24"><path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5M9 13h6M9 17h4"/></svg>',
  edit: '<svg viewBox="0 0 24 24"><path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z"/></svg>',
  write: '<svg viewBox="0 0 24 24"><path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M12 11v6M9 14h6"/></svg>',
  search: '<svg viewBox="0 0 24 24"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg>',
  mcp: '<svg viewBox="0 0 24 24"><path d="M9 7V3M15 7V3M7 7h10v4a5 5 0 0 1-10 0zM12 16v5"/></svg>',
  tool: '<svg viewBox="0 0 24 24"><path d="M14.7 6.3a4 4 0 0 0-5.4 5.4L4 17l3 3 5.3-5.3a4 4 0 0 0 5.4-5.4l-2.6 2.6-2-2z"/></svg>',
  chev: '<svg class="tool-chev" viewBox="0 0 24 24"><path d="m9 6 6 6-6 6"/></svg>',
  trash: '<svg viewBox="0 0 24 24"><path d="M4 7h16M10 11v6M14 11v6M6 7l1 12a2 2 0 0 0 2 2h6a2 2 0 0 0 2-2l1-12M9 7V4h6v3"/></svg>',
  check: '<svg class="check" viewBox="0 0 24 24"><path d="m5 12 5 5L20 7"/></svg>',
  miniCheck: '<svg viewBox="0 0 24 24"><path d="m5 12 5 5L20 7"/></svg>',
  shield: '<svg viewBox="0 0 24 24"><path d="M12 3 4 7v5c0 5 3.5 8.5 8 9 4.5-.5 8-4 8-9V7z"/><path d="M12 8v4M12 16h.01"/></svg>',
  loop: '<svg viewBox="0 0 24 24"><path d="M17 2l4 4-4 4"/><path d="M3 11v-1a4 4 0 0 1 4-4h14"/><path d="M7 22l-4-4 4-4"/><path d="M21 13v1a4 4 0 0 1-4 4H3"/></svg>',
  close: '<svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6 6 18"/></svg>',
};

export function toolKind(name) {
  const n = String(name || '').toLowerCase();
  if (n.includes('__')) return 'mcp';
  if (n === 'bash') return 'bash';
  if (n === 'edit') return 'edit';
  if (n === 'write') return 'write';
  if (n === 'read') return 'read';
  if (n === 'grep' || n === 'glob') return 'search';
  return 'tool';
}

// 与 core.estimateText 对齐的轻量 token 估算，供流式输出期间实时显示 ~tok/s
export function estimateTokens(s) {
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    n += s.charCodeAt(i) < 128 ? 1 : 6;
  }
  return Math.max(1, Math.round(n / 4));
}

export function formatNum(n) {
  n = Number(n) || 0;
  if (n >= 1000000) return (n / 1000000).toFixed(1) + 'M';
  if (n >= 1000) return (n / 1000).toFixed(1) + 'k';
  return String(n);
}

export function formatUSD(v) {
  const n = Number(v) || 0;
  if (n === 0) return '$0.00';
  if (n < 0.01) return '$' + n.toFixed(4);
  if (n < 1) return '$' + n.toFixed(3);
  return '$' + n.toFixed(2);
}

export function calcCachePct(inTok, cacheTok) {
  const inp = Number(inTok) || 0;
  if (inp <= 0) return -1;
  const cached = Number(cacheTok) || 0;
  if (cached <= 0) return 0;
  return Math.min(100, Math.round((cached / inp) * 100));
}

export function renderCachePill(isLive = false) {
  if (!el.cachePill || !el.cacheText) return;
  const usage = store.appState.usage;
  const sessIn = usage ? Number(usage.input_tokens) || 0 : 0;
  const sessCache = usage ? Number(usage.cache_read_tokens) || 0 : 0;
  const sessPct = calcCachePct(sessIn, sessCache);
  const stepPct = typeof store.appState.cacheHitPct === 'number' ? store.appState.cacheHitPct : -1;
  const pct = stepPct >= 0 ? stepPct : sessPct;
  if (pct < 0) {
    el.cachePill.classList.add('hidden');
    return;
  }
  el.cachePill.classList.remove('hidden');
  el.cacheText.textContent = t('tb.cacheVal', { pct });
  el.cachePill.classList.toggle('good', pct >= 50);
  el.cachePill.classList.toggle('mid', pct > 0 && pct < 50);
  el.cachePill.classList.toggle('live', isLive && pct >= 0);
  const tips = [];
  if (store.appState.lastInputTokens > 0) {
    tips.push(t('tb.cacheStepDetail', {
      pct: stepPct >= 0 ? stepPct : calcCachePct(store.appState.lastInputTokens, store.appState.lastCacheRead),
      cache: formatNum(store.appState.lastCacheRead),
      in: formatNum(store.appState.lastInputTokens),
    }));
  }
  if (sessIn > 0) {
    tips.push(t('tb.cacheSessDetail', {
      pct: sessPct,
      cache: formatNum(sessCache),
      in: formatNum(sessIn),
    }));
  }
  tips.push(t('tb.cacheTip'));
  el.cachePill.title = tips.join(' · ');
}

export function updateCostPill(usage) {
  if (!el.costPill || !el.costText) return;
  const calls = usage ? Number(usage.calls) || 0 : 0;
  if (calls <= 0) {
    el.costPill.classList.add('hidden');
    return;
  }
  el.costPill.classList.remove('hidden');
  const actual = Number(usage.actual_cost_usd) || 0;
  const unkCost = Number(usage.unknown_cost_calls) || 0;
  const hasKnownCost = actual > 0 || unkCost < calls;
  el.costPill.classList.toggle('known', hasKnownCost && unkCost === 0);
  if (hasKnownCost) {
    el.costText.textContent = formatUSD(actual) + (unkCost > 0 ? '+' : '');
  } else {
    el.costText.textContent = t('tb.costUnknown', { n: calls });
  }
  const inTok = usage.input_tokens || 0;
  const cacheTok = usage.cache_read_tokens || 0;
  const detail = t('tb.costDetail', {
    calls,
    in: formatNum(inTok),
    out: formatNum(usage.output_tokens || 0),
    cache: formatNum(cacheTok),
    cachePct: inTok > 0 ? calcCachePct(inTok, cacheTok) : 0,
  });
  el.costPill.title = detail + ' · ' + t('tb.costTip');
}

export function toast(text, level = 'info', ms = 3200, action = null) {
  if (!text) return;
  const d = document.createElement('div');
  d.className = 'toast ' + level;
  const span = document.createElement('span');
  span.className = 'toast-msg';
  span.textContent = text;
  d.appendChild(span);
  const dismiss = () => {
    if (d.dataset.out) return;
    d.dataset.out = '1';
    d.classList.add('out');
    setTimeout(() => d.remove(), 220);
  };
  if (action && action.label && typeof action.onClick === 'function') {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'toast-action';
    btn.textContent = action.label;
    btn.onclick = async () => {
      btn.disabled = true;
      try { await action.onClick(); } finally { dismiss(); }
    };
    d.appendChild(btn);
  }
  el.toasts.appendChild(d);
  setTimeout(dismiss, ms);
}

export async function copyText(text, btn, okLabel = t('turn.copied')) {
  try {
    await navigator.clipboard.writeText(text);
  } catch (_) {
    const ta = document.createElement('textarea');
    ta.value = text;
    document.body.appendChild(ta);
    ta.select();
    document.execCommand('copy');
    ta.remove();
  }
  if (btn) {
    const span = $('span', btn) || btn;
    const old = span.textContent;
    span.textContent = okLabel;
    btn.classList.add('ok');
    setTimeout(() => { span.textContent = old; btn.classList.remove('ok'); }, 1500);
  }
}

export function applyTheme(theme) {
  if (!THEMES.includes(theme)) theme = 'light';
  document.documentElement.dataset.theme = theme;
  $$('button[data-theme-opt]', el.themeSwitch).forEach((b) => {
    b.classList.toggle('active', b.dataset.themeOpt === theme);
  });
  try { localStorage.setItem('happy_ui_theme', theme); } catch (_) {}
}

export function cycleTheme() {
  const cur = document.documentElement.dataset.theme || 'light';
  applyTheme(THEMES[(THEMES.indexOf(cur) + 1) % THEMES.length]);
}

export function setSidebarCollapsed(collapsed) {
  document.body.classList.toggle('sidebar-collapsed', collapsed);
  try { localStorage.setItem('happy_sidebar', collapsed ? '1' : '0'); } catch (_) {}
}

export function renderSpeed(tps, isLive = false) {
  tps = Number(tps) || 0;
  el.speedPill.classList.toggle('live', isLive && tps > 0);
  el.speedPill.classList.toggle('active', tps > 0);
  if (tps > 0) {
    const disp = tps >= 100 ? Math.round(tps) : tps.toFixed(1).replace(/\.0$/, '');
    el.speedText.textContent = `${isLive ? '~' : ''}${disp} tok/s`;
  } else if (!isLive) {
    el.speedText.textContent = '— tok/s';
  }
  const tips = [];
  if (tps > 0) tips.push(t('tb.speedDetail', { tps: tps.toFixed(1) }));
  if (store.appState.ttftMs > 0) tips.push(t('tb.ttftDetail', { ms: store.appState.ttftMs }));
  if (store.appState.turns > 0) tips.push(t('tb.statsDetail', { turns: store.appState.turns, steps: store.appState.steps }));
  el.speedPill.title = tips.length ? tips.join(' · ') : t('tb.speedTip');
}

export function updateContextPill(tokens, capRaw) {
  const used = Number(tokens) || 0;
  const cap = Number(capRaw !== undefined ? capRaw : store.appState.contextSize) || 0;
  const pct = cap > 0 ? Math.min(100, Math.round((used / cap) * 100)) : 0;
  el.ctxFill.style.width = (cap > 0 ? Math.max(pct, used > 0 ? 3 : 0) : 0) + '%';
  el.ctxText.textContent = cap > 0 ? `${formatNum(used)} / ${formatNum(cap)}` : `${formatNum(used)} tok`;
  el.ctxRing.classList.toggle('warn', pct >= 70 && pct < 88);
  el.ctxRing.classList.toggle('hot', pct >= 88);
  el.ctxRing.title = cap > 0
    ? t('tb.ctxUsedCap', { used: used.toLocaleString(), cap: cap.toLocaleString(), pct })
    : t('tb.ctxUsed', { used: used.toLocaleString() });
}

export function syncSendDisabled() {
  el.btnSend.disabled = store.appState.running ? false : !el.input.value.trim();
}

export function setBusy(running) {
  store.appState.running = running;
  document.body.classList.toggle('busy', running);
  el.btnSend.title = running ? t('input.stopTip') : t('input.sendTip');
  syncSendDisabled();
}

export function closePermInfo() {
  if (el.permInfoPop) {
    el.permInfoPop.classList.add('hidden');
    delete el.permInfoPop.dataset.key;
  }
  if (el.permMenu) {
    $$('.perm-info-btn.open', el.permMenu).forEach((b) => b.classList.remove('open'));
  }
}

export function closeAllPopMenus() {
  el.thinkMenu.classList.add('hidden');
  el.permMenu.classList.add('hidden');
  closePermInfo();
  if (el.loopMenu) el.loopMenu.classList.add('hidden');
}
