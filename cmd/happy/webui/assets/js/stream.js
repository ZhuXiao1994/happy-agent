/* happy · 消息流引擎、状态同步、轮次上下文勾选与 SSE 事件分发 */
import {
  $, $$, esc, MD, ICONS, I18N, MAX_DOM_MSGS, store, el, t,
  thinkLabel, permLabel, approvalShortLabel, toolKind, estimateTokens, formatNum,
  toast, copyText, renderSpeed, renderCachePill, updateCostPill, updateContextPill, setBusy,
} from './state.js';
import { bridge } from './bridge.js';
import { reportWebNotifyReady, notifyBrowser } from './notify.js';
import { syncApprovalModal } from './modals.js';
import { refreshProjects, refreshTrashCount, refreshMcpDot } from './sidebar.js';

// ───────────── 状态与语言同步 ─────────────
export function applyLangUI(lang) {
  const normalized = I18N.setLang(lang);
  store.appState.lang = normalized;
  $$('[data-ctx-round]', el.stream).forEach((btn) => {
    syncMsgCtxBtnVisual(btn, btn.dataset.ctxTarget, btn.dataset.inCtx === '1');
  });
  if (store.trimmedEl && store.archived.length > 0) {
    store.trimmedEl.textContent = t('turn.trimmed', { n: store.archived.length });
  }
  applyState(store.appState);
  refreshProjects();
  return normalized;
}

export function applyState(s) {
  if (!s) return;
  const prevWs = store.appState.workspace;
  const prevLang = I18N.getLang();
  store.appState = Object.assign(store.appState, s);
  if (s.lang && s.lang !== prevLang) {
    I18N.setLang(s.lang);
    refreshProjects();
  }
  if (s.version) el.ver.textContent = 'v' + s.version;

  const wsTitle = s.workspaceName || s.workspace || '—';
  el.crumbWs.textContent = wsTitle;
  el.crumbWs.title = (s.workspace || '') + '\n' + t('tb.wsClickHint');
  el.crumbBranch.textContent = s.branch ? ('⎇ ' + s.branch) : '';
  el.welcomeWs.textContent = wsTitle + (s.branch ? ' · ' + s.branch : '');
  const title = (s.workspaceName ? s.workspaceName + ' · ' : '') + 'happy';
  store.baseDocTitle = title;
  if (!document.hidden) document.title = title;

  if (s.workspace) {
    store.expandedProjects.add(s.workspace.toLowerCase());
    if (prevWs && prevWs.toLowerCase() !== s.workspace.toLowerCase()) {
      refreshProjects();
    }
  }

  const bnd = s.boundary === 'global' ? 'global' : 'workspace';
  const isGlobal = bnd === 'global';
  const curMode = s.mode === 'plan' || s.mode === 'loop' ? s.mode : 'build';
  const effApproval = curMode === 'plan' ? 'read-only' : (s.approval || s.savedApproval || 'ask');
  const savedApp = s.savedApproval === 'full' ? 'full' : (s.savedApproval === 'auto' ? 'auto' : 'ask');
  const pName = permLabel(bnd);
  const aName = approvalShortLabel(effApproval);
  const combinedPerm = `${pName} · ${aName}`;
  el.boundaryLabel.textContent = t('tb.permPrefix') + combinedPerm;
  el.boundaryBtn.classList.toggle('global', isGlobal);
  el.permLabel.textContent = t('perm.prefix') + combinedPerm;
  const isFull = effApproval === 'full';
  el.permBtn.classList.toggle('full-pill', isFull);
  el.permBtn.classList.toggle('warn-pill', isGlobal && !isFull);
  const envW = s.envWrite || null;
  const envLow = !!(envW && envW.lowIntegrity);
  const envDirRO = !!(envW && !envLow && envW.workspaceProbed && !envW.workspaceWritable);
  const envBlocked = envLow || envDirRO;
  el.permBtn.classList.toggle('env-blocked', envBlocked);
  if (envBlocked) {
    const titleText = envLow ? t('env.lowIntegrityTitle') : t('env.dirReadOnlyTitle');
    el.permBtn.title = `${t('perm.tip')}\n⚠ ${titleText}`;
  } else {
    el.permBtn.title = t('perm.tip');
  }
  if (el.envBanner) {
    el.envBanner.classList.toggle('hidden', !envBlocked);
    if (envBlocked) {
      const titleText = envLow ? t('env.lowIntegrityTitle') : t('env.dirReadOnlyTitle');
      const descText = envLow ? t('env.lowIntegrityDesc') : t('env.dirReadOnlyDesc');
      const hint = envW.fixHint ? ` <code>${esc(envW.fixHint)}</code>` : '';
      el.envBanner.innerHTML = `<strong>⚠ ${esc(titleText)}</strong><span>${esc(descText)}</span>${hint}`;
    } else {
      el.envBanner.innerHTML = '';
    }
  }
  if (el.permEnvWarn) {
    el.permEnvWarn.classList.toggle('hidden', !envBlocked);
    if (envBlocked) {
      const warnText = envLow ? t('env.permWarnLow') : t('env.permWarnDir');
      const hint = envW.fixHint ? `<div><code>${esc(envW.fixHint)}</code></div>` : '';
      el.permEnvWarn.innerHTML = `<strong>⚠ ${esc(warnText)}</strong>${hint}`;
    } else {
      el.permEnvWarn.innerHTML = '';
    }
  }
  $$('button[data-perm]', el.permMenu).forEach((b) => {
    b.classList.toggle('active', b.dataset.perm === bnd);
  });
  $$('button[data-approval]', el.permMenu).forEach((b) => {
    b.classList.toggle('active', b.dataset.approval === savedApp);
  });
  if (el.permPlanNote) {
    el.permPlanNote.classList.toggle('hidden', curMode !== 'plan');
  }
  if (el.permInfoPop && !el.permInfoPop.classList.contains('hidden') && el.permInfoPop.dataset.key) {
    const infoKey = el.permInfoPop.dataset.key;
    const infoMap = {
      workspace: ['perm.wsOpt', 'perm.auditWorkspace'],
      global: ['perm.glOpt', 'perm.auditGlobal'],
      ask: ['perm.askOpt', 'perm.auditAsk'],
      auto: ['perm.autoOpt', 'perm.auditAuto'],
      full: ['perm.fullOpt', 'perm.auditFull'],
    };
    const pair = infoMap[infoKey];
    if (pair) {
      if (el.permInfoTitle) el.permInfoTitle.textContent = t(pair[0]);
      if (el.permInfoBody) {
        let body = t(pair[1]);
        if (curMode === 'plan' && (infoKey === 'ask' || infoKey === 'auto' || infoKey === 'full')) {
          body += '\n\n' + t('perm.auditPlan');
        }
        el.permInfoBody.textContent = body;
      }
    }
  }
  if (el.permGranted) {
    const gDirs = Array.isArray(s.grantedDirs) ? s.grantedDirs : [];
    el.permGranted.classList.toggle('hidden', gDirs.length === 0);
    if (gDirs.length > 0) {
      el.permGranted.textContent = t('perm.grantedPrefix') + gDirs.join(', ');
    }
  }

  el.modelProvider.textContent = s.provider || '';
  el.modelName.textContent = s.model || t('input.selectModel');
  $$('button[data-mode]', el.modeSeg).forEach((b) => {
    b.classList.toggle('active', b.dataset.mode === curMode);
  });
  if (el.loopAnchor && el.loopRoundsBtn) {
    const isLoop = curMode === 'loop';
    const rounds = Number(store.appState.loopRounds) || 5;
    const chk = String(store.appState.loopCheck || '').trim();
    el.loopAnchor.classList.toggle('hidden', !isLoop);
    el.loopRoundsBtn.textContent = chk ? `×${rounds}·✓` : `×${rounds}`;
    el.loopRoundsBtn.classList.toggle('has-check', !!chk);
    if (el.loopRoundsSeg) {
      $$('button[data-loop-rounds]', el.loopRoundsSeg).forEach((b) => {
        b.classList.toggle('active', Number(b.dataset.loopRounds) === rounds);
      });
    }
    if (el.loopRoundsInput && document.activeElement !== el.loopRoundsInput) {
      el.loopRoundsInput.value = String(rounds);
    }
    if (el.loopCheckInput && document.activeElement !== el.loopCheckInput) {
      el.loopCheckInput.value = chk;
    }
    if (!isLoop && el.loopMenu) el.loopMenu.classList.add('hidden');
  }

  const th = s.thinking || 'off';
  el.thinkLabel.textContent = t('think.prefix') + thinkLabel(th);
  $$('button[data-think]', el.thinkMenu).forEach((b) => {
    b.classList.toggle('active', b.dataset.think === th);
  });

  el.pojiaBtn.classList.toggle('active', !!s.pojia);

  setBusy(!!s.running);

  if (!s.running || s.tokPerSec > 0) {
    renderSpeed(s.tokPerSec, false);
  }

  renderCachePill(false);
  updateCostPill(store.appState.usage);
  updateContextPill(s.contextTokens, s.contextSize);

  if (s.snapshotErr && s.snapshotErr !== store.lastSnapErr) {
    store.lastSnapErr = s.snapshotErr;
    toast(t('toast.snapWarn', { msg: s.snapshotErr }), 'warn', 5000);
  }
  if (s.recordErr && s.recordErr !== store.lastRecErr) {
    store.lastRecErr = s.recordErr;
    toast(t('toast.recWarn', { msg: s.recordErr }), 'warn', 5000);
  }
}

// ───────────── 滚动与 DOM 节点封顶 ─────────────
export function isNearBottom() {
  return el.scroller.scrollHeight - el.scroller.scrollTop - el.scroller.clientHeight < 90;
}

export function maybeScroll(force = false) {
  if (force || store.autoScroll) {
    el.scroller.scrollTop = el.scroller.scrollHeight;
    el.jumpBottom.classList.add('hidden');
  } else {
    el.jumpBottom.classList.remove('hidden');
  }
}

export function syncHasMessages() {
  const has = el.stream.querySelector('.msg') !== null || store.archived.length > 0;
  document.body.classList.toggle('has-messages', has);
}

function updateTrimmedBanner() {
  if (store.archived.length === 0) {
    if (store.trimmedEl) { store.trimmedEl.remove(); store.trimmedEl = null; }
    return;
  }
  if (!store.trimmedEl) {
    store.trimmedEl = document.createElement('div');
    store.trimmedEl.className = 'trimmed';
    store.trimmedEl.style.cursor = 'pointer';
    store.trimmedEl.onclick = () => {
      const take = store.archived.splice(Math.max(0, store.archived.length - 30), 30);
      const anchor = store.trimmedEl.nextSibling;
      const prevH = el.scroller.scrollHeight;
      for (const node of take) el.stream.insertBefore(node, anchor);
      updateTrimmedBanner();
      el.scroller.scrollTop += el.scroller.scrollHeight - prevH;
    };
    el.stream.prepend(store.trimmedEl);
  }
  store.trimmedEl.textContent = t('turn.trimmed', { n: store.archived.length });
}

export function enforceDomCap() {
  const msgs = $$(':scope > .msg', el.stream);
  while (msgs.length > MAX_DOM_MSGS) {
    const first = msgs.shift();
    if (store.curTurn && first === store.curTurn.el) break;
    first.remove();
    store.archived.push(first);
  }
  updateTrimmedBanner();
}

export function clearStream() {
  store.curTurn = null;
  store.archived.length = 0;
  store.trimmedEl = null;
  el.stream.innerHTML = '';
  syncHasMessages();
}

// ───────────── 对话内「提问 / 回复」独立上下文勾选 ─────────────
function syncMsgCtxBtnVisual(btn, target, inCtx) {
  const role = t(target === 'user' ? 'ctx.roleUser' : 'ctx.roleAsst');
  btn.className = 'round-ctx-btn ' + (inCtx ? 'in' : 'out');
  btn.dataset.inCtx = inCtx ? '1' : '0';
  btn.title = t(inCtx ? 'ctx.tipIn' : 'ctx.tipOut', { role });
  btn.innerHTML = `<span class="rc-box">${ICONS.miniCheck}</span><span>${esc(t(inCtx ? 'ctx.in' : 'ctx.out'))}</span>`;
}

function makeMsgCtxBtn(roundId, target, inCtx) {
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.dataset.ctxRound = roundId;
  btn.dataset.ctxTarget = target;
  syncMsgCtxBtnVisual(btn, target, inCtx);
  btn.onclick = () => toggleMsgContext(roundId, target);
  return btn;
}

function applyMsgDomState(roundId, target, inCtx) {
  if (!roundId) return;
  const sel = `[data-round-id="${CSS.escape(roundId)}"][data-msg-role="${target}"]`;
  $$(sel, el.stream).forEach((node) => {
    node.classList.toggle('out-ctx', !inCtx);
  });
  const btnSel = `[data-ctx-round="${CSS.escape(roundId)}"][data-ctx-target="${target}"]`;
  $$(btnSel, el.stream).forEach((btn) => {
    syncMsgCtxBtnVisual(btn, target, inCtx);
  });
}

async function toggleMsgContext(roundId, target) {
  if (!roundId) return;
  if (store.appState.running) {
    toast(t('ctx.busy'), 'warn');
    return;
  }
  const btn = $(`[data-ctx-round="${CSS.escape(roundId)}"][data-ctx-target="${target}"]`, el.stream);
  const cur = btn ? btn.dataset.inCtx === '1' : true;
  const next = !cur;
  try {
    const r = await bridge.post('/api/context', { id: roundId, target, inContext: next });
    applyMsgDomState(roundId, target, next);
    if (typeof r.contextTokens === 'number') {
      store.appState.contextTokens = r.contextTokens;
      updateContextPill(r.contextTokens);
    }
    const key = target === 'user'
      ? (next ? 'ctx.includedUser' : 'ctx.excludedUser')
      : (next ? 'ctx.includedAsst' : 'ctx.excludedAsst');
    toast(t(key));
  } catch (e) {
    toast(e.message, 'err');
  }
}

function makeCopyMdBtn(rawText) {
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = 'act copy-md-btn';
  btn.textContent = t('turn.copyMd');
  btn.title = t('turn.copyMdTip');
  btn.dataset.i18n = 'turn.copyMd';
  btn.dataset.i18nTitle = 'turn.copyMdTip';
  btn.onclick = () => copyText(rawText, btn, t('turn.copiedTick'));
  return btn;
}

// ───────────── 消息与流式回合构建 ─────────────
function appendUserBubble(text, roundId = '', inCtx = true) {
  const wrap = document.createElement('div');
  wrap.className = 'msg user' + (inCtx ? '' : ' out-ctx');
  if (roundId) {
    wrap.dataset.roundId = roundId;
    wrap.dataset.msgRole = 'user';
  }
  const b = document.createElement('div');
  b.className = 'user-bubble';
  b.textContent = text;
  wrap.appendChild(b);

  const meta = document.createElement('div');
  meta.className = 'round-meta';
  if (roundId) meta.appendChild(makeMsgCtxBtn(roundId, 'user', inCtx));
  if (text) meta.appendChild(makeCopyMdBtn(text));
  wrap.appendChild(meta);

  el.stream.appendChild(wrap);
  syncHasMessages();
  enforceDomCap();
  maybeScroll(true);
}

function appendStaticAssistant(text, roundId = '', inCtx = true) {
  const wrap = document.createElement('div');
  wrap.className = 'msg turn' + (inCtx ? '' : ' out-ctx');
  if (roundId) {
    wrap.dataset.roundId = roundId;
    wrap.dataset.msgRole = 'assistant';
  }
  wrap.innerHTML = `<div class="avatar">${ICONS.agent}</div><div class="turn-body"><div class="md">${MD.render(text)}</div></div>`;
  const foot = document.createElement('div');
  foot.className = 'turn-foot';
  if (roundId) foot.appendChild(makeMsgCtxBtn(roundId, 'assistant', inCtx));
  if (text) foot.appendChild(makeCopyMdBtn(text));
  if (foot.childNodes.length) $('.turn-body', wrap).appendChild(foot);
  el.stream.appendChild(wrap);
  syncHasMessages();
}

function ensureTurn(roundId = '', inCtx = true) {
  if (store.curTurn) {
    if (roundId && !store.curTurn.roundId) {
      store.curTurn.roundId = roundId;
      store.curTurn.el.dataset.roundId = roundId;
      store.curTurn.el.dataset.msgRole = 'assistant';
      store.curTurn.el.classList.toggle('out-ctx', !inCtx);
    }
    return store.curTurn;
  }
  const wrap = document.createElement('div');
  wrap.className = 'msg turn' + (inCtx ? '' : ' out-ctx');
  if (roundId) {
    wrap.dataset.roundId = roundId;
    wrap.dataset.msgRole = 'assistant';
  }
  wrap.innerHTML = `<div class="avatar">${ICONS.agent}</div><div class="turn-body"></div>`;
  const body = $('.turn-body', wrap);
  const thinking = document.createElement('div');
  thinking.className = 'thinking';
  thinking.innerHTML = `<span class="dots"><i></i><i></i><i></i></span><span class="t-status">${esc(t('turn.thinking'))}</span>`;
  body.appendChild(thinking);
  el.stream.appendChild(wrap);
  store.curTurn = {
    el: wrap,
    roundId,
    inContext: inCtx,
    body,
    thinking,
    segEl: null,
    segBuf: '',
    dirty: false,
    fullTexts: [],
    toolsBox: null,
    tools: new Map(),
    pojiaShown: false,
    loopCard: null,
    loopSteps: [],
    loopRefinedCount: 0,
    loopAwaitingDraft: false,
  };
  syncHasMessages();
  enforceDomCap();
  maybeScroll();
  return store.curTurn;
}

function ensureTextSeg(turn) {
  if (turn.loopAwaitingDraft) {
    // 进入新一轮打磨输出：移除旧版草稿正文，仅突出展示当前最新打磨版，不堆叠多份长稿
    $$(':scope > .md', turn.body).forEach((n) => n.remove());
    turn.fullTexts = [];
    turn.segEl = null;
    turn.segBuf = '';
    turn.dirty = false;
    turn.loopAwaitingDraft = false;
  }
  if (!turn.segEl) {
    const d = document.createElement('div');
    d.className = 'md streaming';
    turn.body.insertBefore(d, turn.thinking);
    turn.segEl = d;
    turn.segBuf = '';
    turn.toolsBox = null;
  }
  return turn.segEl;
}

function ensureLoopCard(turn) {
  if (turn.loopCard) return turn.loopCard;
  const card = document.createElement('div');
  card.className = 'loop-card';
  card.innerHTML = `
    <div class="loop-card-head">
      <span class="loop-ico">${ICONS.loop}</span>
      <span class="loop-title"></span>
      <span class="loop-stat"><span class="spin"></span></span>
      ${ICONS.chev}
    </div>
    <div class="loop-card-body"></div>
  `;
  $('.loop-card-head', card).onclick = () => card.classList.toggle('open');
  turn.body.insertBefore(card, turn.body.firstChild);
  turn.loopCard = {
    el: card,
    titleEl: $('.loop-title', card),
    statEl: $('.loop-stat', card),
    bodyEl: $('.loop-card-body', card),
  };
  return turn.loopCard;
}

function onLoopProgress(d) {
  const turn = ensureTurn();
  const card = ensureLoopCard(turn);
  const phase = d.phase || '';
  const r = Number(d.round) || 1;
  const m = Number(d.maxRounds) || 3;
  const issues = Array.isArray(d.issues) ? d.issues : [];
  const summary = d.summary || '';

  if (phase === 'reviewing') {
    sealTextSeg(turn);
    card.el.classList.remove('done');
    const txt = t('loop.reviewing', { r, m });
    card.titleEl.textContent = txt;
    card.statEl.innerHTML = '<span class="spin"></span>';
    turn.thinking.querySelector('.t-status').textContent = txt;
    maybeScroll();
    return;
  }

  if (phase === 'revise') {
    turn.loopRefinedCount++;
    turn.loopAwaitingDraft = true;
    turn.loopSteps.push({ phase, r, m, verdict: 'REVISE', summary, issues });
    card.el.classList.remove('done');
    const txt = t('loop.revise', { r, m, n: issues.length });
    card.titleEl.textContent = txt;
    card.statEl.innerHTML = `<span class="warn">${r}/${m}</span><span class="spin"></span>`;
    turn.thinking.querySelector('.t-status').textContent = txt;
  } else if (phase === 'pass') {
    turn.loopSteps.push({ phase, r, m, verdict: 'PASS', summary, issues: [] });
    card.el.classList.add('done');
    card.titleEl.textContent = turn.loopRefinedCount > 0
      ? t('loop.passRefined', { n: turn.loopRefinedCount })
      : t('loop.passFirst', { r });
    card.statEl.innerHTML = '<span class="ok">✓ PASS</span>';
  } else if (phase === 'unknown' || phase === 'blocked') {
    const verdict = d.verdict || phase.toUpperCase();
    turn.loopSteps.push({ phase, r, m, verdict, summary, issues });
    card.el.classList.add('done');
    card.titleEl.textContent = t(phase === 'blocked' ? 'loop.blocked' : 'loop.unknown', { r, m });
    card.statEl.innerHTML = `<span class="warn">${esc(verdict)}</span>`;
  } else if (phase === 'max_rounds') {
    turn.loopSteps.push({ phase, r, m, verdict: d.verdict || 'UNKNOWN', summary, issues: [] });
    card.el.classList.add('done');
    card.titleEl.textContent = t('loop.maxRounds', { n: turn.loopRefinedCount || m });
    card.statEl.innerHTML = `<span class="warn">UNKNOWN ${m}/${m}</span>`;
  } else if (phase === 'timeout' || phase === 'canceled' || phase === 'aborted') {
    turn.loopSteps.push({ phase, r, m, verdict: phase.toUpperCase(), summary, issues: [] });
    card.el.classList.add('done');
    const key = phase === 'timeout' ? 'loop.timeout' : (phase === 'aborted' ? 'loop.aborted' : 'loop.canceled');
    card.titleEl.textContent = t(key, { r, m });
    card.statEl.innerHTML = `<span class="warn">${esc(phase)}</span>`;
  }

  card.bodyEl.innerHTML = turn.loopSteps.map((st) => {
    const cls = st.verdict === 'PASS' ? 'pass' : (st.verdict === 'REVISE' ? 'revise' : 'info');
    const listHtml = st.issues && st.issues.length
      ? `<ul class="loop-issues">${st.issues.map((it) => `<li>${esc(it)}</li>`).join('')}</ul>`
      : '';
    return `<div class="loop-step">
      <div class="loop-step-head">
        <span class="loop-badge ${cls}">${esc(st.verdict || st.phase)}</span>
        <span class="loop-step-summary">${esc(t('loop.stepRound', { r: st.r, m: st.m }))}${st.summary ? ' · ' + esc(st.summary) : ''}</span>
      </div>
      ${listHtml}
    </div>`;
  }).join('');
  maybeScroll();
}

function scheduleStreamFlush() {
  if (store.rafPending) return;
  store.rafPending = true;
  requestAnimationFrame(() => {
    store.rafPending = false;
    const ct = store.curTurn;
    if (!ct || !ct.dirty || !ct.segEl) return;
    ct.dirty = false;
    MD.renderStreaming(ct.segEl, ct.segBuf);
    if (store.streamGenStart > 0 && store.streamGenTokens > 2) {
      const sec = (performance.now() - store.streamGenStart) / 1000;
      if (sec > 0.12) renderSpeed(store.streamGenTokens / sec, true);
    }
    maybeScroll();
  });
}

function sealTextSeg(turn, finalText) {
  if (finalText !== undefined && finalText !== '') {
    ensureTextSeg(turn);
    turn.segBuf = finalText;
  }
  if (turn.segEl) {
    MD.sealStreaming(turn.segEl, turn.segBuf);
    if (turn.segBuf.trim()) turn.fullTexts.push(turn.segBuf);
    turn.segEl = null;
    turn.segBuf = '';
    turn.dirty = false;
  }
}

function startToolTick() {
  if (store.toolTimer) return;
  store.toolTimer = setInterval(() => {
    if (!store.curTurn) { clearInterval(store.toolTimer); store.toolTimer = null; return; }
    let active = 0;
    const now = performance.now();
    for (const info of store.curTurn.tools.values()) {
      if (!info.done && info.timeEl) {
        active++;
        info.timeEl.textContent = ((now - info.t0) / 1000).toFixed(1) + 's';
      }
    }
    if (!active) { clearInterval(store.toolTimer); store.toolTimer = null; }
  }, 120);
}

function renderToolBody(info) {
  if (info.rendered) return;
  info.rendered = true;
  const body = info.bodyEl;
  body.innerHTML = '';
  if (info.summary) {
    const s = document.createElement('div');
    s.className = 'tool-summary';
    s.textContent = info.summary;
    body.appendChild(s);
  }
  if (info.content) {
    const pre = document.createElement('pre');
    pre.className = 'tool-out';
    const isDiff = (info.kind === 'edit' || /^(@@|\+\+\+|---) /m.test(info.content));
    if (isDiff && info.content.length < 48000) {
      pre.innerHTML = MD.highlight(info.content, 'diff');
    } else {
      pre.textContent = info.content;
    }
    body.appendChild(pre);
  }
  if (!info.summary && !info.content) {
    const s = document.createElement('div');
    s.className = 'tool-summary';
    s.textContent = info.done ? t('turn.noOutput') : t('turn.running');
    body.appendChild(s);
    if (!info.done) info.rendered = false;
  }
}

function onToolStart(d) {
  const turn = ensureTurn();
  sealTextSeg(turn);
  store.streamGenStart = 0;
  store.streamGenTokens = 0;
  if (!turn.toolsBox) {
    turn.toolsBox = document.createElement('div');
    turn.toolsBox.className = 'tools';
    turn.body.insertBefore(turn.toolsBox, turn.thinking);
  }
  const kind = toolKind(d.name);
  const card = document.createElement('div');
  card.className = 'tool';
  card.dataset.kind = kind;
  card.innerHTML = `
    <div class="tool-head">
      <span class="tool-ico">${ICONS[kind] || ICONS.tool}</span>
      <span class="tool-name">${esc(d.name || 'Tool')}</span>
      <span class="tool-args" title="${esc(d.args || '')}">${esc(d.args || '')}</span>
      <span class="tool-stat"><span class="t-time">0.0s</span><span class="spin"></span></span>
      ${ICONS.chev}
    </div>
    <div class="tool-body"></div>`;
  const info = {
    id: d.id,
    name: d.name,
    kind,
    card,
    statEl: $('.tool-stat', card),
    timeEl: $('.t-time', card),
    bodyEl: $('.tool-body', card),
    t0: performance.now(),
    done: false,
    summary: '',
    content: '',
    rendered: false,
  };
  $('.tool-head', card).onclick = () => {
    const open = card.classList.toggle('open');
    if (open) renderToolBody(info);
  };
  turn.tools.set(d.id, info);
  turn.toolsBox.appendChild(card);
  turn.thinking.querySelector('.t-status').textContent = t('turn.runningTool', { name: d.name || t('turn.toolFallback') });
  startToolTick();
  maybeScroll();
}

function onToolEnd(d) {
  const turn = ensureTurn();
  const info = turn.tools.get(d.id);
  turn.thinking.querySelector('.t-status').textContent = t('turn.analyzing');
  store.streamGenStart = 0;
  store.streamGenTokens = 0;
  if (!info) return;
  info.done = true;
  info.summary = d.summary || '';
  info.content = d.content || '';
  info.rendered = false;
  const sec = ((performance.now() - info.t0) / 1000).toFixed(1) + 's';
  if (d.isError) {
    info.card.classList.add('err');
    const code = d.exitCode ? ` (exit ${d.exitCode})` : '';
    info.statEl.innerHTML = `<span>${sec}</span><span class="bad">${esc(t('turn.failed'))}${esc(code)}</span>`;
    if ((info.content || info.summary).length < 2400) {
      info.card.classList.add('open');
      renderToolBody(info);
    }
  } else {
    const hint = info.summary ? esc(info.summary.split('\n')[0].slice(0, 36)) : '';
    info.statEl.innerHTML = (hint ? `<span>${hint}</span>` : '') + `<span>${sec}</span><span class="ok">✓</span>`;
    if (info.card.classList.contains('open')) renderToolBody(info);
  }
  maybeScroll();
}

function appendCallout(cls, text, parent) {
  const c = document.createElement('div');
  c.className = 'callout ' + cls;
  c.textContent = text;
  if (parent && parent.thinking) parent.body.insertBefore(c, parent.thinking);
  else (parent ? parent.body : el.stream).appendChild(c);
  maybeScroll();
}

function appendSysDivider(text) {
  const s = document.createElement('div');
  s.className = 'sys';
  s.textContent = text;
  el.stream.appendChild(s);
  maybeScroll();
}

// ───────────── 历史加载与重载 ─────────────
function renderRoundsList(rounds, beforeNode = null) {
  for (const rd of rounds) {
    const uCtx = rd.userInContext !== false;
    const aCtx = rd.assistantInContext !== false;
    if (!beforeNode) {
      if (rd.user) appendUserBubble(rd.user, rd.id, uCtx);
      if (rd.assistant) appendStaticAssistant(rd.assistant, rd.id, aCtx);
    } else {
      if (rd.user) {
        const u = document.createElement('div');
        u.className = 'msg user' + (uCtx ? '' : ' out-ctx');
        if (rd.id) { u.dataset.roundId = rd.id; u.dataset.msgRole = 'user'; }
        const b = document.createElement('div');
        b.className = 'user-bubble';
        b.textContent = rd.user;
        u.appendChild(b);
        const meta = document.createElement('div');
        meta.className = 'round-meta';
        if (rd.id) meta.appendChild(makeMsgCtxBtn(rd.id, 'user', uCtx));
        meta.appendChild(makeCopyMdBtn(rd.user));
        u.appendChild(meta);
        el.stream.insertBefore(u, beforeNode);
      }
      if (rd.assistant) {
        const a = document.createElement('div');
        a.className = 'msg turn' + (aCtx ? '' : ' out-ctx');
        if (rd.id) { a.dataset.roundId = rd.id; a.dataset.msgRole = 'assistant'; }
        a.innerHTML = `<div class="avatar">${ICONS.agent}</div><div class="turn-body"><div class="md">${MD.render(rd.assistant)}</div></div>`;
        const foot = document.createElement('div');
        foot.className = 'turn-foot';
        if (rd.id) foot.appendChild(makeMsgCtxBtn(rd.id, 'assistant', aCtx));
        foot.appendChild(makeCopyMdBtn(rd.assistant));
        $('.turn-body', a).appendChild(foot);
        el.stream.insertBefore(a, beforeNode);
      }
    }
  }
}

export async function loadInitialHistory(serverRunning) {
  if (store.historyLoaded) return;
  store.historyLoaded = true;
  try {
    const h = await bridge.get('/api/history');
    let rounds = Array.isArray(h.rounds) ? h.rounds : [];
    if (!rounds.length && Array.isArray(h.lines) && h.lines.length) {
      for (const ln of h.lines) {
        if (ln.role === 'user') rounds.push({ id: '', user: ln.text, assistant: '', inContext: true });
        else if (rounds.length) rounds[rounds.length - 1].assistant = ln.text;
      }
    }
    if (serverRunning && rounds.length && !rounds[rounds.length - 1].assistant) {
      rounds.pop();
    }
    if (rounds.length && !store.curTurn) {
      clearStream();
      renderRoundsList(rounds, null);
      enforceDomCap();
      maybeScroll(true);
    } else if (rounds.length && store.curTurn) {
      renderRoundsList(rounds, el.stream.firstChild);
      syncHasMessages();
      enforceDomCap();
    }
  } catch (_) {}
}

export async function reloadConversation() {
  clearStream();
  try {
    const h = await bridge.get('/api/history');
    const rounds = Array.isArray(h.rounds) ? h.rounds : [];
    renderRoundsList(rounds, null);
    enforceDomCap();
    maybeScroll(true);
  } catch (e) {
    toast(e.message, 'err');
  }
  refreshProjects();
  refreshTrashCount();
  refreshMcpDot();
}

function finishCurrentTurn(d) {
  store.streamGenStart = 0;
  store.streamGenTokens = 0;
  if (d.tokPerSec > 0) {
    store.appState.tokPerSec = d.tokPerSec;
    renderSpeed(d.tokPerSec, false);
  }
  renderCachePill(false);
  if (store.curTurn) {
    const ct = store.curTurn;
    sealTextSeg(ct);
    ct.thinking.remove();
    if (d.roundId && !ct.roundId) {
      ct.roundId = d.roundId;
      ct.el.dataset.roundId = d.roundId;
      ct.el.dataset.msgRole = 'assistant';
    }
    if (d.bashChanges) appendCallout('warn', d.bashChanges, { body: ct.body });
    if (d.reason && d.reason !== 'completed' && d.reasonText) {
      appendCallout('warn', d.reasonText, { body: ct.body });
    }
    const foot = document.createElement('div');
    foot.className = 'turn-foot';
    const rid = ct.roundId || d.roundId || '';
    if (rid) {
      foot.appendChild(makeMsgCtxBtn(rid, 'assistant', d.assistantInContext !== false));
    }
    const chips = [];
    if (d.turns) chips.push(`<span>${esc(t('turn.steps', { n: d.turns }))}</span>`);
    if (d.in || d.out) chips.push(`<span>↑${formatNum(d.in)} ↓${formatNum(d.out)} tok</span>`);
    if (d.tokPerSec > 0) {
      const tpsDisp = d.tokPerSec >= 100 ? Math.round(d.tokPerSec) : Number(d.tokPerSec).toFixed(1).replace(/\.0$/, '');
      chips.push(`<span class="tps">⚡ ${tpsDisp} tok/s</span>`);
    }
    if (typeof d.cacheHitPct === 'number' && d.cacheHitPct >= 0) {
      chips.push(`<span class="cache-hit${d.cacheHitPct >= 50 ? ' good' : ''}">${esc(t('turn.cacheHit', { pct: d.cacheHitPct }))}</span>`);
    }
    if (d.ms) chips.push(`<span>${(d.ms / 1000).toFixed(1)}s</span>`);
    if (d.reason && d.reason !== 'completed') chips.push(`<span class="chip bad">${esc(d.reason)}</span>`);
    if (chips.length) {
      const statsSpan = document.createElement('span');
      statsSpan.style.display = 'inline-flex';
      statsSpan.style.alignItems = 'center';
      statsSpan.style.gap = '7px';
      statsSpan.innerHTML = chips.join('<span>·</span>');
      foot.appendChild(statsSpan);
    }
    const fullCopy = ct.fullTexts.join('\n\n');
    if (fullCopy) {
      foot.appendChild(makeCopyMdBtn(fullCopy));
    }
    ct.body.appendChild(foot);
    store.curTurn = null;
  }
  maybeScroll();
  refreshProjects();
}

// ───────────── SSE 事件分发（覆盖全部 12 种 core.Event） ─────────────
export function handleEvent(ev) {
  if (!ev || !ev.type) return;
  const d = ev.data || {};
  switch (ev.type) {
    case 'hello':
      setBusy(!!d.running);
      store.approvals = Array.isArray(d.approvals) ? d.approvals : [];
      syncApprovalModal();
      loadInitialHistory(!!d.running);
      reportWebNotifyReady();
      break;
    case 'state':
      applyState(d);
      break;
    case 'busy':
      setBusy(!!d.running);
      break;
    case 'user': {
      store.curTurn = null;
      store.streamGenStart = 0;
      store.streamGenTokens = 0;
      const uCtx = d.userInContext !== false;
      appendUserBubble(d.text || '', d.roundId || '', uCtx);
      ensureTurn(d.roundId || '', true);
      break;
    }
    case 'turn_started': {
      const turnObj = ensureTurn();
      store.streamGenStart = performance.now();
      store.streamGenTokens = 0;
      if (d.turn > 1) turnObj.thinking.querySelector('.t-status').textContent = t('turn.stepReasoning', { n: d.turn });
      break;
    }
    case 'text_delta': {
      const turn = ensureTurn();
      ensureTextSeg(turn);
      const chunk = d.delta || '';
      if (!store.streamGenStart) store.streamGenStart = performance.now();
      store.streamGenTokens += estimateTokens(chunk);
      turn.segBuf += chunk;
      turn.dirty = true;
      scheduleStreamFlush();
      break;
    }
    case 'text_done': {
      const turn = ensureTurn();
      sealTextSeg(turn, d.text);
      maybeScroll();
      break;
    }
    case 'tool_start':
      onToolStart(d);
      break;
    case 'tool_end':
      onToolEnd(d);
      break;
    case 'usage':
      if (d.tokPerSec > 0) {
        store.appState.tokPerSec = d.tokPerSec;
        renderSpeed(d.tokPerSec, true);
      }
      if (typeof d.cacheHitPct === 'number' && d.cacheHitPct >= 0) {
        store.appState.cacheHitPct = d.cacheHitPct;
        store.appState.lastCacheRead = Number(d.cacheRead) || 0;
        store.appState.lastInputTokens = Number(d.in) || 0;
        renderCachePill(true);
      }
      break;
    case 'pojia': {
      const turnObj = ensureTurn();
      if (!turnObj.pojiaShown) {
        turnObj.pojiaShown = true;
        const b = document.createElement('div');
        b.className = 'badge';
        b.textContent = t('turn.pojiaActive');
        turnObj.body.insertBefore(b, turnObj.body.firstChild);
      }
      break;
    }
    case 'compacted':
      appendSysDivider(t('turn.compacted'));
      if (d.summary) appendCallout('info', t('turn.summaryPrefix') + d.summary.slice(0, 600), store.curTurn);
      break;
    case 'goal':
      appendCallout('info', t('turn.goalProgress', { n: d.turn || 1, text: d.text || '' }), store.curTurn);
      break;
    case 'loop':
      onLoopProgress(d);
      break;
    case 'error':
      appendCallout('err', t('turn.errorPrefix') + (d.message || t('turn.unknownErr')), store.curTurn);
      break;
    case 'turn_finished':
      if (store.curTurn) store.curTurn.finished = d;
      break;
    case 'done':
      finishCurrentTurn(d);
      {
        const isErr = d.reason && d.reason !== 'completed' && d.reason !== 'canceled';
        const sec = d.ms ? (d.ms / 1000).toFixed(1) : '0';
        const title = isErr ? t('notify.errTitle') : t('notify.doneTitle');
        const body = isErr ? (d.error || d.reasonText || d.reason) : t('notify.doneBody', { sec });
        if (d.reason !== 'canceled') {
          notifyBrowser(isErr ? 'error' : 'done', title, body, d.ms || 0);
        }
      }
      break;
    case 'approval':
      if (!store.approvals.some((a) => a.id === d.id)) store.approvals.push(d);
      syncApprovalModal();
      notifyBrowser('approval', t('notify.apprTitle'), (d.tool || '') + (d.target ? ': ' + d.target : ''), 0);
      break;
    case 'approval_done':
      store.approvals = store.approvals.filter((a) => a.id !== d.id);
      syncApprovalModal();
      break;
    case 'reset':
      reloadConversation();
      break;
    case 'toast':
      toast(d.text, d.level || 'info');
      break;
  }
}
