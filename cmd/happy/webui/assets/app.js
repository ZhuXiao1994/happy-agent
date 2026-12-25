/* happy · Studio Web 前端逻辑（项目树 + 权限范围 + tok/s 速度 + 轮次上下文开关） */
(function () {
  'use strict';

  const $ = (sel, root = document) => root.querySelector(sel);
  const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));
  const esc = window.MD.esc;
  const I18N = window.I18N;
  const t = (key, vars) => I18N.t(key, vars);

  // ───────────── 宿主桥（docs/design/20 §0.3） ─────────────
  const bridge = {
    async req(method, url, body) {
      const opts = { method, headers: {} };
      if (body !== undefined) {
        opts.headers['Content-Type'] = 'application/json';
        opts.body = JSON.stringify(body);
      }
      const res = await fetch(url, opts);
      let data = null;
      const ct = res.headers.get('content-type') || '';
      if (ct.includes('application/json')) data = await res.json();
      else data = { error: await res.text() };
      if (!res.ok) throw new Error((data && data.error) || t('common.reqFailed', { status: res.status }));
      return data;
    },
    get(url) { return this.req('GET', url); },
    post(url, body = {}) { return this.req('POST', url, body); },
    async upload(fileList) {
      const fd = new FormData();
      for (const f of fileList) fd.append('files', f, f.name);
      const res = await fetch('/api/upload', { method: 'POST', body: fd });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error || t('upload.failed', { status: res.status }));
      return data;
    },
    connect(onEvent, onStatus) {
      let es = null;
      let retryTimer = null;
      const open = () => {
        if (es) es.close();
        es = new EventSource('/api/events');
        es.onopen = () => onStatus(true);
        es.onmessage = (m) => {
          try { onEvent(JSON.parse(m.data)); } catch (_) {}
        };
        es.onerror = () => {
          onStatus(false);
          if (es) { es.close(); es = null; }
          clearTimeout(retryTimer);
          retryTimer = setTimeout(open, 1800);
        };
      };
      open();
    },
  };

  // ───────────── 全局状态 ─────────────
  const MAX_DOM_MSGS = 120;
  const archived = [];
  let trimmedEl = null;

  const thinkLabel = (k) => t('think.' + (k || 'off'));
  const permLabel = (k) => t(k === 'global' ? 'perm.global' : 'perm.workspace');

  let appState = {
    mode: 'default',
    boundary: 'workspace',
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
  };

  // 项目树折叠/展开状态（key = 小写路径）
  const expandedProjects = new Set();

  // 流式阶段实时速度估算
  let streamGenStart = 0;
  let streamGenTokens = 0;

  let curTurn = null;
  let rafPending = false;
  let autoScroll = true;
  let approvals = [];
  let historyLoaded = false;
  let toolTimer = null;

  const sentHistory = [];
  let histIdx = -1;
  let draftBeforeHist = '';

  const el = {
    ver: $('#ver'),
    btnCollapse: $('#btn-collapse'),
    btnSidebar: $('#btn-sidebar'),
    btnOpenProj: $('#btn-open-proj'),
    btnNew: $('#btn-new'),
    btnRefreshProjects: $('#btn-refresh-projects'),
    projectTree: $('#project-tree'),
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
    ctxRing: $('#ctx-ring'),
    ctxFill: $('#ctx-fill'),
    ctxText: $('#ctx-text'),
    btnExport: $('#btn-export'),
    themeSwitch: $('#theme-switch'),
    connBanner: $('#conn-banner'),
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
    permBtn: $('#perm-btn'),
    permLabel: $('#perm-label'),
    permMenu: $('#perm-menu'),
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

  // ───────────── SVG 图标 ─────────────
  const ICONS = {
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
    close: '<svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6 6 18"/></svg>',
  };

  function toolKind(name) {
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
  function estimateTokens(s) {
    let n = 0;
    for (let i = 0; i < s.length; i++) {
      n += s.charCodeAt(i) < 128 ? 1 : 6;
    }
    return Math.max(1, Math.round(n / 4));
  }

  // ───────────── Toast ─────────────
  function toast(text, level = 'info', ms = 3200) {
    if (!text) return;
    const d = document.createElement('div');
    d.className = 'toast ' + level;
    d.textContent = text;
    el.toasts.appendChild(d);
    setTimeout(() => {
      d.classList.add('out');
      setTimeout(() => d.remove(), 220);
    }, ms);
  }

  // ───────────── 主题与侧栏 ─────────────
  const THEMES = ['light', 'dark', 'slate'];

  function applyTheme(t) {
    if (!THEMES.includes(t)) t = 'light';
    document.documentElement.dataset.theme = t;
    $$('button[data-theme-opt]', el.themeSwitch).forEach((b) => {
      b.classList.toggle('active', b.dataset.themeOpt === t);
    });
    try { localStorage.setItem('happy_ui_theme', t); } catch (_) {}
  }

  function cycleTheme() {
    const cur = document.documentElement.dataset.theme || 'light';
    applyTheme(THEMES[(THEMES.indexOf(cur) + 1) % THEMES.length]);
  }

  function setSidebarCollapsed(collapsed) {
    document.body.classList.toggle('sidebar-collapsed', collapsed);
    try { localStorage.setItem('happy_sidebar', collapsed ? '1' : '0'); } catch (_) {}
  }

  // ───────────── 状态与速度同步 ─────────────
  let lastSnapErr = '';
  let lastRecErr = '';

  function formatNum(n) {
    n = Number(n) || 0;
    if (n >= 1000000) return (n / 1000000).toFixed(1) + 'M';
    if (n >= 1000) return (n / 1000).toFixed(1) + 'k';
    return String(n);
  }

  function applyLangUI(lang) {
    const normalized = I18N.setLang(lang);
    appState.lang = normalized;
    // 更新已挂载在对话流里的「参与上下文」按钮与折叠条
    $$('[data-ctx-round]', el.stream).forEach((btn) => {
      syncMsgCtxBtnVisual(btn, btn.dataset.ctxTarget, btn.dataset.inCtx === '1');
    });
    if (trimmedEl && archived.length > 0) {
      trimmedEl.textContent = t('turn.trimmed', { n: archived.length });
    }
    applyState(appState);
    refreshProjects();
    return normalized;
  }

  function renderSpeed(tps, isLive = false) {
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
    if (appState.ttftMs > 0) tips.push(t('tb.ttftDetail', { ms: appState.ttftMs }));
    if (appState.turns > 0) tips.push(t('tb.statsDetail', { turns: appState.turns, steps: appState.steps }));
    el.speedPill.title = tips.length ? tips.join(' · ') : t('tb.speedTip');
  }

  function applyState(s) {
    if (!s) return;
    const prevWs = appState.workspace;
    const prevLang = I18N.getLang();
    appState = Object.assign(appState, s);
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
    document.title = (s.workspaceName ? s.workspaceName + ' · ' : '') + 'happy';

    if (s.workspace) {
      expandedProjects.add(s.workspace.toLowerCase());
      if (prevWs && prevWs.toLowerCase() !== s.workspace.toLowerCase()) {
        refreshProjects();
      }
    }

    // 1) 权限显示（顶栏 + 输入框工具栏双同步）
    const bnd = s.boundary === 'global' ? 'global' : 'workspace';
    const isGlobal = bnd === 'global';
    const pName = permLabel(bnd);
    el.boundaryLabel.textContent = t('tb.permPrefix') + pName;
    el.boundaryBtn.classList.toggle('global', isGlobal);
    el.permLabel.textContent = t('perm.prefix') + pName;
    el.permBtn.classList.toggle('warn-pill', isGlobal);
    $$('button[data-perm]', el.permMenu).forEach((b) => {
      b.classList.toggle('active', b.dataset.perm === bnd);
    });

    // 模型与模式
    el.modelProvider.textContent = s.provider || '';
    el.modelName.textContent = s.model || t('input.selectModel');
    $$('button[data-mode]', el.modeSeg).forEach((b) => {
      b.classList.toggle('active', b.dataset.mode === appState.mode);
    });

    // 思考深度
    const th = s.thinking || 'off';
    el.thinkLabel.textContent = t('think.prefix') + thinkLabel(th);
    $$('button[data-think]', el.thinkMenu).forEach((b) => {
      b.classList.toggle('active', b.dataset.think === th);
    });

    // 破甲
    el.pojiaBtn.classList.toggle('active', !!s.pojia);

    setBusy(!!s.running);

    // 2) 速度 (tok/s)
    if (!s.running || s.tokPerSec > 0) {
      renderSpeed(s.tokPerSec, false);
    }

    // 上下文进度条
    updateContextPill(s.contextTokens, s.contextSize);

    if (s.snapshotErr && s.snapshotErr !== lastSnapErr) {
      lastSnapErr = s.snapshotErr;
      toast(t('toast.snapWarn', { msg: s.snapshotErr }), 'warn', 5000);
    }
    if (s.recordErr && s.recordErr !== lastRecErr) {
      lastRecErr = s.recordErr;
      toast(t('toast.recWarn', { msg: s.recordErr }), 'warn', 5000);
    }
  }

  function updateContextPill(tokens, capRaw) {
    const used = Number(tokens) || 0;
    const cap = Number(capRaw !== undefined ? capRaw : appState.contextSize) || 0;
    const pct = cap > 0 ? Math.min(100, Math.round((used / cap) * 100)) : 0;
    el.ctxFill.style.width = (cap > 0 ? Math.max(pct, used > 0 ? 3 : 0) : 0) + '%';
    el.ctxText.textContent = cap > 0 ? `${formatNum(used)} / ${formatNum(cap)}` : `${formatNum(used)} tok`;
    el.ctxRing.classList.toggle('warn', pct >= 70 && pct < 88);
    el.ctxRing.classList.toggle('hot', pct >= 88);
    el.ctxRing.title = cap > 0
      ? t('tb.ctxUsedCap', { used: used.toLocaleString(), cap: cap.toLocaleString(), pct })
      : t('tb.ctxUsed', { used: used.toLocaleString() });
  }

  function setBusy(running) {
    appState.running = running;
    document.body.classList.toggle('busy', running);
    el.btnSend.title = running ? t('input.stopTip') : t('input.sendTip');
    syncSendDisabled();
  }

  function syncSendDisabled() {
    el.btnSend.disabled = appState.running ? false : !el.input.value.trim();
  }

  // ───────────── 滚动与 DOM 节点封顶（§6.1） ─────────────
  function isNearBottom() {
    return el.scroller.scrollHeight - el.scroller.scrollTop - el.scroller.clientHeight < 90;
  }
  function maybeScroll(force = false) {
    if (force || autoScroll) {
      el.scroller.scrollTop = el.scroller.scrollHeight;
      el.jumpBottom.classList.add('hidden');
    } else {
      el.jumpBottom.classList.remove('hidden');
    }
  }

  function syncHasMessages() {
    const has = el.stream.querySelector('.msg') !== null || archived.length > 0;
    document.body.classList.toggle('has-messages', has);
  }

  function enforceDomCap() {
    const msgs = $$(':scope > .msg', el.stream);
    while (msgs.length > MAX_DOM_MSGS) {
      const first = msgs.shift();
      if (curTurn && first === curTurn.el) break;
      first.remove();
      archived.push(first);
    }
    updateTrimmedBanner();
  }

  function updateTrimmedBanner() {
    if (archived.length === 0) {
      if (trimmedEl) { trimmedEl.remove(); trimmedEl = null; }
      return;
    }
    if (!trimmedEl) {
      trimmedEl = document.createElement('div');
      trimmedEl.className = 'trimmed';
      trimmedEl.style.cursor = 'pointer';
      trimmedEl.onclick = () => {
        const take = archived.splice(Math.max(0, archived.length - 30), 30);
        const anchor = trimmedEl.nextSibling;
        const prevH = el.scroller.scrollHeight;
        for (const node of take) el.stream.insertBefore(node, anchor);
        updateTrimmedBanner();
        el.scroller.scrollTop += el.scroller.scrollHeight - prevH;
      };
      el.stream.prepend(trimmedEl);
    }
    trimmedEl.textContent = t('turn.trimmed', { n: archived.length });
  }

  function clearStream() {
    curTurn = null;
    archived.length = 0;
    trimmedEl = null;
    el.stream.innerHTML = '';
    syncHasMessages();
  }

  // ───────────── 对话内「提问 / 回复」独立上下文勾选 ─────────────
  function makeMsgCtxBtn(roundId, target, inCtx) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.dataset.ctxRound = roundId;
    btn.dataset.ctxTarget = target;
    syncMsgCtxBtnVisual(btn, target, inCtx);
    btn.onclick = () => toggleMsgContext(roundId, target);
    return btn;
  }

  function syncMsgCtxBtnVisual(btn, target, inCtx) {
    const role = t(target === 'user' ? 'ctx.roleUser' : 'ctx.roleAsst');
    btn.className = 'round-ctx-btn ' + (inCtx ? 'in' : 'out');
    btn.dataset.inCtx = inCtx ? '1' : '0';
    btn.title = t(inCtx ? 'ctx.tipIn' : 'ctx.tipOut', { role });
    btn.innerHTML = `<span class="rc-box">${ICONS.miniCheck}</span><span>${esc(t(inCtx ? 'ctx.in' : 'ctx.out'))}</span>`;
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
    if (appState.running) {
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
        appState.contextTokens = r.contextTokens;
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

    if (roundId) {
      const meta = document.createElement('div');
      meta.className = 'round-meta';
      meta.appendChild(makeMsgCtxBtn(roundId, 'user', inCtx));
      wrap.appendChild(meta);
    }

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
    wrap.innerHTML = `<div class="avatar">${ICONS.agent}</div><div class="turn-body"><div class="md">${window.MD.render(text)}</div></div>`;
    if (roundId) {
      const foot = document.createElement('div');
      foot.className = 'turn-foot';
      foot.appendChild(makeMsgCtxBtn(roundId, 'assistant', inCtx));
      const cp = document.createElement('button');
      cp.className = 'act';
      cp.textContent = t('turn.copyAll');
      cp.dataset.i18n = 'turn.copyAll';
      cp.onclick = () => copyText(text, cp, t('turn.copiedTick'));
      foot.appendChild(cp);
      $('.turn-body', wrap).appendChild(foot);
    }
    el.stream.appendChild(wrap);
    syncHasMessages();
  }

  function ensureTurn(roundId = '', inCtx = true) {
    if (curTurn) {
      if (roundId && !curTurn.roundId) {
        curTurn.roundId = roundId;
        curTurn.el.dataset.roundId = roundId;
        curTurn.el.dataset.msgRole = 'assistant';
        curTurn.el.classList.toggle('out-ctx', !inCtx);
      }
      return curTurn;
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
    curTurn = {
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
    };
    syncHasMessages();
    enforceDomCap();
    maybeScroll();
    return curTurn;
  }

  function ensureTextSeg(t) {
    if (!t.segEl) {
      const d = document.createElement('div');
      d.className = 'md streaming';
      t.body.insertBefore(d, t.thinking);
      t.segEl = d;
      t.segBuf = '';
      t.toolsBox = null;
    }
    return t.segEl;
  }

  function scheduleStreamFlush() {
    if (rafPending) return;
    rafPending = true;
    requestAnimationFrame(() => {
      rafPending = false;
      if (!curTurn || !curTurn.dirty || !curTurn.segEl) return;
      curTurn.dirty = false;
      curTurn.segEl.innerHTML = window.MD.render(curTurn.segBuf);
      // 流式输出期间更新实时估算速度 (~tok/s)
      if (streamGenStart > 0 && streamGenTokens > 2) {
        const sec = (performance.now() - streamGenStart) / 1000;
        if (sec > 0.12) renderSpeed(streamGenTokens / sec, true);
      }
      maybeScroll();
    });
  }

  function sealTextSeg(t, finalText) {
    if (finalText !== undefined && finalText !== '') {
      ensureTextSeg(t);
      t.segBuf = finalText;
    }
    if (t.segEl) {
      t.segEl.innerHTML = window.MD.render(t.segBuf);
      t.segEl.classList.remove('streaming');
      if (t.segBuf.trim()) t.fullTexts.push(t.segBuf);
      t.segEl = null;
      t.segBuf = '';
      t.dirty = false;
    }
  }

  function startToolTick() {
    if (toolTimer) return;
    toolTimer = setInterval(() => {
      if (!curTurn) { clearInterval(toolTimer); toolTimer = null; return; }
      let active = 0;
      const now = performance.now();
      for (const info of curTurn.tools.values()) {
        if (!info.done && info.timeEl) {
          active++;
          info.timeEl.textContent = ((now - info.t0) / 1000).toFixed(1) + 's';
        }
      }
      if (!active) { clearInterval(toolTimer); toolTimer = null; }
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
        pre.innerHTML = window.MD.highlight(info.content, 'diff');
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
    const t = ensureTurn();
    sealTextSeg(t);
    streamGenStart = 0;
    streamGenTokens = 0;
    if (!t.toolsBox) {
      t.toolsBox = document.createElement('div');
      t.toolsBox.className = 'tools';
      t.body.insertBefore(t.toolsBox, t.thinking);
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
    t.tools.set(d.id, info);
    t.toolsBox.appendChild(card);
    t.thinking.querySelector('.t-status').textContent = t('turn.runningTool', { name: d.name || t('turn.toolFallback') });
    startToolTick();
    maybeScroll();
  }

  function onToolEnd(d) {
    const t0 = ensureTurn();
    const info = t0.tools.get(d.id);
    t0.thinking.querySelector('.t-status').textContent = t('turn.analyzing');
    streamGenStart = 0;
    streamGenTokens = 0;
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

  // ───────────── SSE 事件分发（覆盖全部 11 种 core.Event） ─────────────
  function handleEvent(ev) {
    if (!ev || !ev.type) return;
    const d = ev.data || {};
    switch (ev.type) {
      case 'hello':
        setBusy(!!d.running);
        approvals = Array.isArray(d.approvals) ? d.approvals : [];
        syncApprovalModal();
        loadInitialHistory(!!d.running);
        break;
      case 'state':
        applyState(d);
        break;
      case 'busy':
        setBusy(!!d.running);
        break;
      case 'user': {
        curTurn = null;
        streamGenStart = 0;
        streamGenTokens = 0;
        const uCtx = d.userInContext !== false;
        appendUserBubble(d.text || '', d.roundId || '', uCtx);
        ensureTurn(d.roundId || '', true);
        break;
      }
      case 'turn_started': {
        const turnObj = ensureTurn();
        streamGenStart = performance.now();
        streamGenTokens = 0;
        if (d.turn > 1) turnObj.thinking.querySelector('.t-status').textContent = t('turn.stepReasoning', { n: d.turn });
        break;
      }
      case 'text_delta': {
        const t = ensureTurn();
        ensureTextSeg(t);
        const chunk = d.delta || '';
        if (!streamGenStart) streamGenStart = performance.now();
        streamGenTokens += estimateTokens(chunk);
        t.segBuf += chunk;
        t.dirty = true;
        scheduleStreamFlush();
        break;
      }
      case 'text_done': {
        const t = ensureTurn();
        sealTextSeg(t, d.text);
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
          appState.tokPerSec = d.tokPerSec;
          renderSpeed(d.tokPerSec, true);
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
        if (d.summary) appendCallout('info', t('turn.summaryPrefix') + d.summary.slice(0, 600), curTurn);
        break;
      case 'goal':
        appendCallout('info', t('turn.goalProgress', { n: d.turn || 1, text: d.text || '' }), curTurn);
        break;
      case 'error':
        appendCallout('err', t('turn.errorPrefix') + (d.message || t('turn.unknownErr')), curTurn);
        break;
      case 'turn_finished':
        if (curTurn) curTurn.finished = d;
        break;
      case 'done':
        finishCurrentTurn(d);
        break;
      case 'approval':
        if (!approvals.some((a) => a.id === d.id)) approvals.push(d);
        syncApprovalModal();
        break;
      case 'approval_done':
        approvals = approvals.filter((a) => a.id !== d.id);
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

  function finishCurrentTurn(d) {
    streamGenStart = 0;
    streamGenTokens = 0;
    if (d.tokPerSec > 0) {
      appState.tokPerSec = d.tokPerSec;
      renderSpeed(d.tokPerSec, false);
    }
    if (curTurn) {
      sealTextSeg(curTurn);
      curTurn.thinking.remove();
      if (d.roundId && !curTurn.roundId) {
        curTurn.roundId = d.roundId;
        curTurn.el.dataset.roundId = d.roundId;
        curTurn.el.dataset.msgRole = 'assistant';
      }
      if (d.bashChanges) appendCallout('warn', d.bashChanges, { body: curTurn.body });
      if (d.reason && d.reason !== 'completed' && d.reasonText) {
        appendCallout('warn', d.reasonText, { body: curTurn.body });
      }
      const foot = document.createElement('div');
      foot.className = 'turn-foot';
      const rid = curTurn.roundId || d.roundId || '';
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
      const fullCopy = curTurn.fullTexts.join('\n\n');
      if (fullCopy) {
        const btn = document.createElement('button');
        btn.className = 'act';
        btn.textContent = t('turn.copyAll');
        btn.dataset.i18n = 'turn.copyAll';
        btn.onclick = () => copyText(fullCopy, btn, t('turn.copiedTick'));
        foot.appendChild(btn);
      }
      curTurn.body.appendChild(foot);
      curTurn = null;
    }
    maybeScroll();
    refreshProjects();
  }

  // ───────────── 历史加载与左侧「项目 → 对话」树 ─────────────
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
          if (rd.id) {
            const meta = document.createElement('div');
            meta.className = 'round-meta';
            meta.appendChild(makeMsgCtxBtn(rd.id, 'user', uCtx));
            u.appendChild(meta);
          }
          el.stream.insertBefore(u, beforeNode);
        }
        if (rd.assistant) {
          const a = document.createElement('div');
          a.className = 'msg turn' + (aCtx ? '' : ' out-ctx');
          if (rd.id) { a.dataset.roundId = rd.id; a.dataset.msgRole = 'assistant'; }
          a.innerHTML = `<div class="avatar">${ICONS.agent}</div><div class="turn-body"><div class="md">${window.MD.render(rd.assistant)}</div></div>`;
          if (rd.id) {
            const foot = document.createElement('div');
            foot.className = 'turn-foot';
            foot.appendChild(makeMsgCtxBtn(rd.id, 'assistant', aCtx));
            $('.turn-body', a).appendChild(foot);
          }
          el.stream.insertBefore(a, beforeNode);
        }
      }
    }
  }

  async function loadInitialHistory(serverRunning) {
    if (historyLoaded) return;
    historyLoaded = true;
    try {
      const h = await bridge.get('/api/history');
      let rounds = Array.isArray(h.rounds) ? h.rounds : [];
      if (!rounds.length && Array.isArray(h.lines) && h.lines.length) {
        // 兼容旧格式兜底
        for (const ln of h.lines) {
          if (ln.role === 'user') rounds.push({ id: '', user: ln.text, assistant: '', inContext: true });
          else if (rounds.length) rounds[rounds.length - 1].assistant = ln.text;
        }
      }
      if (serverRunning && rounds.length && !rounds[rounds.length - 1].assistant) {
        rounds.pop();
      }
      if (rounds.length && !curTurn) {
        clearStream();
        renderRoundsList(rounds, null);
        enforceDomCap();
        maybeScroll(true);
      } else if (rounds.length && curTurn) {
        renderRoundsList(rounds, el.stream.firstChild);
        syncHasMessages();
        enforceDomCap();
      }
    } catch (_) {}
  }

  async function reloadConversation() {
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
    refreshMcpDot();
  }

  async function refreshProjects() {
    try {
      const data = await bridge.get('/api/projects');
      const projects = data.projects || [];
      if (!projects.length) {
        el.projectTree.innerHTML = `<div class="session-empty">${esc(t('sb.noProjects'))}</div>`;
        return;
      }
      // 当前活跃项目默认展开
      for (const p of projects) {
        if (p.current && p.path) expandedProjects.add(p.path.toLowerCase());
      }
      el.projectTree.innerHTML = projects.map((p) => {
        const key = (p.path || '').toLowerCase();
        const isOpen = expandedProjects.has(key);
        const sessions = p.sessions || [];
        const tip = p.path + (p.branch ? ` (${p.branch})` : '');
        const sessHtml = sessions.length
          ? sessions.map((s) => {
            const isCur = !!s.current;
            const title = (s.title || t('sb.newChat')).trim();
            const meta = `${s.updated || ''} · ${t('sb.turns', { n: s.turns || 0 })}`;
            return `<div class="session-item${isCur ? ' current' : ''}" data-ws="${esc(p.path)}" data-id="${esc(s.id)}">
              <div class="session-title" title="${esc(title)}">${esc(title)}</div>
              <div class="session-meta">${esc(meta)}</div>
              ${isCur ? '' : `<button class="session-del" data-del-ws="${esc(p.path)}" data-del-id="${esc(s.id)}" title="${esc(t('sb.delChatTip'))}">${ICONS.trash}</button>`}
            </div>`;
          }).join('')
          : `<button class="proj-empty-item" data-new-ws="${esc(p.path)}">${esc(t('sb.newInProj'))}</button>`;

        return `<div class="proj-node${isOpen ? ' open' : ''}${p.current ? ' current' : ''}" data-proj-path="${esc(p.path)}">
          <div class="proj-head" title="${esc(tip)}">
            ${ICONS.projChev}
            ${ICONS.folder}
            <span class="proj-title">${esc(p.name)}</span>
            <span class="proj-count">${sessions.length || ''}</span>
            <button class="proj-add" data-new-ws="${esc(p.path)}" title="${esc(t('sb.newInProjTip'))}">${ICONS.plus}</button>
          </div>
          <div class="proj-children">${sessHtml}</div>
        </div>`;
      }).join('');
    } catch (_) {}
  }

  async function refreshMcpDot() {
    try {
      const data = await bridge.get('/api/mcp');
      const items = data.items || [];
      el.mcpDot.classList.remove('ok', 'err');
      if (items.some((m) => m.Error && !m.Connected)) el.mcpDot.classList.add('err');
      else if (items.some((m) => m.Connected)) el.mcpDot.classList.add('ok');
    } catch (_) {}
  }

  // ───────────── 斜杠命令与补全（Web 仅保留对话内高频快捷动作；其余收口到页面按钮与设置弹窗） ─────────────
  const COMMANDS = [
    { cmd: '/compact', descKey: 'cmd.compact' },
    { cmd: '/undo', descKey: 'cmd.undo' },
    { cmd: '/export', descKey: 'cmd.export' },
  ];

  let cmdMatches = [];
  let cmdSel = 0;

  function updateCmdPop() {
    const val = el.input.value;
    if (!val.startsWith('/') || val.includes('\n') || val.includes(' ')) {
      el.cmdPop.classList.add('hidden');
      cmdMatches = [];
      return;
    }
    const q = val.toLowerCase();
    cmdMatches = COMMANDS.filter((c) => c.cmd.startsWith(q));
    if (!cmdMatches.length) {
      el.cmdPop.classList.add('hidden');
      return;
    }
    if (cmdSel >= cmdMatches.length) cmdSel = 0;
    el.cmdPop.innerHTML = cmdMatches.map((c, i) =>
      `<div class="cmd-item${i === cmdSel ? ' sel' : ''}" data-idx="${i}">
        <span class="cmd-name">${esc(c.cmd)}</span>
        <span class="cmd-desc">${esc(t(c.descKey))}</span>
      </div>`
    ).join('');
    el.cmdPop.classList.remove('hidden');
  }

  async function setPermBoundary(target) {
    let next = (target || '').toLowerCase();
    if (next === 'w') next = 'workspace';
    else if (next === 'g') next = 'global';
    if (!next) next = appState.boundary === 'workspace' ? 'global' : 'workspace';
    await bridge.post('/api/boundary', { boundary: next });
    toast(t('toast.permSwitched', { name: permLabel(next) }));
  }

  async function startNewConversation() {
    await bridge.post('/api/new');
    toast(t('toast.newChat'));
  }

  async function runSlashCommand(raw) {
    const parts = raw.trim().split(/\s+/);
    const cmd = parts[0].toLowerCase();
    const arg = parts.slice(1).join(' ').trim();
    switch (cmd) {
      case '/undo':
        if (arg) {
          const n = parseInt(arg, 10) || 1;
          const r = await bridge.post('/api/undo', { n });
          toast(r.files > 0 ? t('chg.undoneToast', { n: r.files }) : t('chg.noneToast'));
        } else openChangesModal();
        return true;
      case '/compact': {
        toast(t('toast.compacting'));
        const r = await bridge.post('/api/compact');
        toast(r.changed ? t('toast.compacted', { before: r.before, after: r.after }) : t('toast.compactNoop'));
        return true;
      }
      case '/export':
        await triggerExport();
        return true;
      default:
        return false;
    }
  }

  async function triggerExport() {
    try {
      const res = await fetch('/api/export');
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        throw new Error(err.error || t('toast.exportFailed'));
      }
      const blob = await res.blob();
      const cd = res.headers.get('content-disposition') || '';
      const m = cd.match(/filename="([^"]+)"/);
      const name = m ? m[1] : 'happy-export.md';
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = name;
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
      toast(t('toast.exported', { name }));
    } catch (e) {
      toast(e.message, 'err');
    }
  }

  // ───────────── 输入与上传 ─────────────
  function autoGrowInput() {
    if (!el.input.value) {
      el.input.style.height = '';
      syncSendDisabled();
      return;
    }
    el.input.style.height = 'auto';
    if (el.input.clientWidth > 0) {
      el.input.style.height = Math.min(240, el.input.scrollHeight) + 'px';
    }
    syncSendDisabled();
  }

  async function submitInput() {
    if (appState.running) {
      try { await bridge.post('/api/cancel'); } catch (e) { toast(e.message, 'err'); }
      return;
    }
    const text = el.input.value.trim();
    if (!text) return;
    el.cmdPop.classList.add('hidden');

    if (text.startsWith('/') && !text.includes('\n')) {
      try {
        const handled = await runSlashCommand(text);
        if (handled) {
          el.input.value = '';
          autoGrowInput();
          return;
        }
      } catch (e) {
        toast(e.message, 'err');
        return;
      }
    }

    sentHistory.push(text);
    histIdx = -1;
    el.input.value = '';
    try { sessionStorage.removeItem('happy_draft'); } catch (_) {}
    autoGrowInput();
    el.attachBar.innerHTML = '';
    autoScroll = true;

    try {
      await bridge.post('/api/send', { text });
    } catch (e) {
      el.input.value = text;
      autoGrowInput();
      toast(e.message, 'err');
    }
  }

  async function uploadFiles(files) {
    if (!files || !files.length) return;
    if (appState.running) {
      toast(t('upload.busy'), 'warn');
      return;
    }
    const pill = document.createElement('div');
    pill.className = 'att';
    pill.innerHTML = `<span>${esc(t('upload.uploading', { n: files.length }))}</span>`;
    el.attachBar.appendChild(pill);
    try {
      const data = await bridge.upload(files);
      pill.remove();
      for (const item of (data.items || [])) {
        const chip = document.createElement('div');
        const ok = !item.error;
        chip.className = 'att ' + (ok ? 'ok' : 'bad');
        const info = ok
          ? t('upload.added', { name: item.name })
          : `${item.name}: ${item.error}`;
        chip.innerHTML = `<span title="${esc(info)}">${esc(info)}</span><button title="${esc(t('upload.removeTip'))}">${ICONS.close}</button>`;
        $('button', chip).onclick = () => chip.remove();
        el.attachBar.appendChild(chip);
      }
      toast(t('upload.ready'));
      el.input.focus();
    } catch (e) {
      pill.remove();
      toast(e.message, 'err');
    }
  }

  // ───────────── 模态框系统 ─────────────
  let activeModalKind = '';

  function closeModal() {
    if (activeModalKind === 'approval' && approvals.length > 0) return;
    activeModalKind = '';
    el.modalRoot.innerHTML = '';
  }

  function mountModal(kind, html, onMount) {
    if (activeModalKind === 'approval' && approvals.length > 0 && kind !== 'approval') return;
    activeModalKind = kind;
    el.modalRoot.innerHTML = `<div class="modal-mask">${html}</div>`;
    const mask = $('.modal-mask', el.modalRoot);
    mask.addEventListener('click', (e) => {
      if (e.target === mask && kind !== 'approval') closeModal();
    });
    const closeBtn = $('[data-close]', mask);
    if (closeBtn) closeBtn.onclick = closeModal;
    if (onMount) onMount(mask);
  }

  function syncApprovalModal() {
    if (!approvals.length) {
      if (activeModalKind === 'approval') {
        activeModalKind = '';
        el.modalRoot.innerHTML = '';
      }
      return;
    }
    const a = approvals[0];
    const risk = (a.risk || 'medium').toLowerCase();
    const riskText = risk === 'high' ? t('approve.riskHigh') : risk === 'low' ? t('approve.riskLow') : t('approve.riskMed');
    const previewHtml = a.preview
      ? `<pre>${/^(@@|\+\+\+|---|\+|-)/m.test(a.preview) ? window.MD.highlight(a.preview, 'diff') : esc(a.preview)}</pre>`
      : '';
    const more = approvals.length > 1 ? `<span class="queue-note">${esc(t('approve.more', { n: approvals.length - 1 }))}</span>` : '<span class="queue-note"></span>';
    mountModal('approval', `
      <div class="modal approve" role="dialog" aria-modal="true">
        <div class="modal-head">
          <div class="approve-ico">${ICONS.shield}</div>
          <h3>${esc(t('approve.title', { tool: a.tool || t('approve.op') }))}</h3>
          <span class="risk ${esc(risk)}">${esc(riskText)}</span>
        </div>
        <div class="approve-body">
          <dl class="kv">
            <dt>${esc(t('approve.target'))}</dt><dd>${esc(a.target || '—')}</dd>
            ${a.reason ? `<dt>${esc(t('approve.reason'))}</dt><dd>${esc(a.reason)}</dd>` : ''}
          </dl>
          ${previewHtml}
        </div>
        <div class="modal-foot">
          ${more}
          <button class="btn danger" data-choice="stop">${esc(t('approve.stop'))} <kbd>S</kbd></button>
          <button class="btn" data-choice="no">${esc(t('approve.deny'))} <kbd>N</kbd></button>
          <button class="btn" data-choice="always">${esc(t('approve.always'))} <kbd>A</kbd></button>
          <button class="btn primary" data-choice="yes">${esc(t('approve.allow'))} <kbd>Y</kbd></button>
        </div>
      </div>
    `, (mask) => {
      $$('[data-choice]', mask).forEach((b) => {
        b.onclick = () => sendApproval(a.id, b.dataset.choice);
      });
      $('[data-choice="yes"]', mask).focus();
    });
  }

  async function sendApproval(id, choice) {
    try {
      await bridge.post('/api/approve', { id, choice });
      approvals = approvals.filter((x) => x.id !== id);
      syncApprovalModal();
    } catch (e) {
      toast(e.message, 'err');
    }
  }

  async function openModelModal() {
    mountModal('model', `
      <div class="modal" role="dialog">
        <div class="modal-head">
          <h3>${esc(t('model.title'))}</h3>
          <button class="icon-btn" data-close title="${esc(t('common.close'))}">${ICONS.close}</button>
        </div>
        <div class="modal-search">
          ${ICONS.search}
          <input id="m-search" placeholder="${esc(t('model.searchPh'))}" autocomplete="off">
        </div>
        <div class="modal-body" id="m-body"><div class="modal-empty">${esc(t('model.loading'))}</div></div>
      </div>
    `, async (mask) => {
      const input = $('#m-search', mask);
      const body = $('#m-body', mask);
      input.focus();
      let providers = [];
      let selectedProv = appState.provider || '';
      let refreshing = false;
      try {
        const pRes = await bridge.get('/api/providers');
        providers = pRes.items || [];
        if (!selectedProv || !providers.some((p) => p.name === selectedProv)) {
          const cur = providers.find((p) => p.current) || providers[0];
          selectedProv = cur ? cur.name : '';
        }
      } catch (e) {
        body.innerHTML = `<div class="modal-empty">${esc(e.message)}</div>`;
        return;
      }

      const getActiveProv = () => providers.find((p) => p.name === selectedProv) || null;

      const render = () => {
        const q = input.value.trim().toLowerCase();
        let html = '';
        const fp = providers.filter((p) => !q || p.name.toLowerCase().includes(q) || (p.model || '').toLowerCase().includes(q));
        if (fp.length) {
          html += `<div class="modal-group"><span>${esc(t('model.providers'))}</span></div>`;
          html += fp.map((p) => {
            const isSel = p.name === selectedProv;
            return `
            <div class="pick${isSel ? ' sel' : ''}" data-prov="${esc(p.name)}">
              <div class="pick-main">
                <div class="pick-title">${esc(p.name)}</div>
                <div class="pick-sub">${esc(p.model || '')}${p.baseURL ? ' · ' + esc(p.baseURL) : ''}</div>
              </div>
              ${p.disabled ? `<span class="pick-tag muted">${esc(t('model.disabled'))}</span>` : !p.hasKey ? `<span class="pick-tag bad">${esc(t('model.noKey'))}</span>` : ''}
              ${p.current ? ICONS.check : ''}
            </div>`;
          }).join('');
        }

        const prov = getActiveProv();
        const provLabel = prov ? prov.name : appState.provider;
        const cached = prov && Array.isArray(prov.models) ? prov.models : [];
        const models = [];
        const seen = new Set();
        const pushM = (m) => { if (m && !seen.has(m)) { seen.add(m); models.push(m); } };
        if (prov && prov.current && appState.model) pushM(appState.model);
        if (prov && prov.model) pushM(prov.model);
        for (const m of cached) pushM(m);

        html += `<div class="modal-group">
          <span>${esc(t('model.available'))}${provLabel ? ' · ' + esc(provLabel) : ''}</span>
          ${provLabel ? `<button type="button" class="group-act" id="m-refresh" ${refreshing ? 'disabled' : ''}>${esc(refreshing ? t('model.refreshing') : t('model.refresh'))}</button>` : ''}
        </div>`;

        if (q && !models.some((m) => m.toLowerCase() === q)) {
          html += `<div class="pick" data-model="${esc(input.value.trim())}">
            <div class="pick-main"><div class="pick-title">${esc(t('model.useId'))}<b>${esc(input.value.trim())}</b></div></div>
            <span class="pick-tag">${esc(t('model.enterSwitch'))}</span>
          </div>`;
        }
        const fm = models.filter((m) => !q || m.toLowerCase().includes(q));
        if (fm.length) {
          html += fm.slice(0, 120).map((m) => {
            const isCurModel = (!prov || prov.current) && m === appState.model;
            return `
            <div class="pick" data-model="${esc(m)}">
              <div class="pick-main"><div class="pick-title" style="font-family:var(--mono);font-size:12.5px">${esc(m)}</div></div>
              ${isCurModel ? ICONS.check : ''}
            </div>`;
          }).join('');
        } else {
          html += `<div class="modal-empty">${esc(t('model.noMatch'))}</div>`;
        }
        if (prov && !prov.modelsCached) {
          html += `<div class="modal-hint">${esc(t('model.uncachedHint'))}</div>`;
        }

        body.innerHTML = html;

        $$('[data-prov]', body).forEach((elP) => {
          elP.onclick = () => {
            selectedProv = elP.dataset.prov;
            render();
          };
        });

        const refBtn = $('#m-refresh', body);
        if (refBtn && prov) {
          refBtn.onclick = async () => {
            if (refreshing) return;
            refreshing = true;
            render();
            try {
              const r = await bridge.get('/api/models?provider=' + encodeURIComponent(prov.name) + '&refresh=1');
              prov.models = Array.isArray(r.items) ? r.items : [];
              prov.modelsCached = prov.models.length > 0;
              toast(t('model.cachedToast', { name: prov.name, n: prov.models.length }));
            } catch (e) {
              toast(e.message, 'err');
            } finally {
              refreshing = false;
              if (activeModalKind === 'model') render();
            }
          };
        }

        $$('[data-model]', body).forEach((elM) => {
          elM.onclick = async () => {
            const targetModel = elM.dataset.model;
            const targetProv = prov ? prov.name : '';
            try {
              await bridge.post('/api/model', { provider: targetProv, model: targetModel });
              toast(targetProv && targetProv !== appState.provider
                ? t('model.switchedProvModel', { prov: targetProv, model: targetModel })
                : t('model.switchedModel', { model: targetModel }));
              closeModal();
            } catch (e) { toast(e.message, 'err'); }
          };
        });
      };

      render();
      input.oninput = render;
      input.onkeydown = (e) => {
        if (e.isComposing || e.keyCode === 229) return;
        if (e.key === 'Enter' && input.value.trim()) {
          const first = $('[data-model]', body);
          if (first) first.click();
        }
      };
    });
  }

  async function openWorkspaceModal() {
    mountModal('workspace', `
      <div class="modal" role="dialog">
        <div class="modal-head">
          <h3>${esc(t('ws.title'))}</h3>
          <button class="icon-btn" data-close title="${esc(t('common.close'))}">${ICONS.close}</button>
        </div>
        <div class="path-row">
          <input id="ws-input" placeholder="${esc(t('ws.ph'))}">
          <button class="btn primary" id="ws-go">${esc(t('ws.open'))}</button>
        </div>
        <div class="modal-body" id="ws-body"><div class="modal-empty">${esc(t('ws.loading'))}</div></div>
      </div>
    `, async (mask) => {
      const inp = $('#ws-input', mask);
      const body = $('#ws-body', mask);
      const go = async (p) => {
        if (!p) return;
        try {
          const r = await bridge.post('/api/workspace', { path: p });
          if (r.workspace && r.workspace.Root) expandedProjects.add(r.workspace.Root.toLowerCase());
          toast(t('ws.openedToast', { path: r.workspace ? r.workspace.Root : p }));
          closeModal();
          refreshProjects();
        } catch (e) { toast(e.message, 'err'); }
      };
      $('#ws-go', mask).onclick = () => go(inp.value.trim());
      inp.onkeydown = (e) => {
        if (e.isComposing || e.keyCode === 229) return;
        if (e.key === 'Enter') go(inp.value.trim());
      };
      inp.focus();
      try {
        const d = await bridge.get('/api/workspaces');
        inp.value = (d.current && d.current.Root) || '';
        inp.select();
        let html = '';
        if (d.current && d.current.Root) {
          html += `<div class="pick" data-ws="..">
            <div class="pick-main"><div class="pick-title">${esc(t('ws.parent'))}</div><div class="pick-sub">${esc(d.current.Root)}</div></div>
          </div>`;
        }
        if ((d.children || []).length) {
          html += `<div class="modal-group"><span>${esc(t('ws.children'))}</span></div>`;
          html += d.children.map((w) => `
            <div class="pick" data-ws="${esc(w.Path)}">
              <div class="pick-main"><div class="pick-title">${esc(w.Name)}</div><div class="pick-sub">${esc(w.Path)}</div></div>
            </div>`).join('');
        }
        if ((d.recent || []).length) {
          html += `<div class="modal-group"><span>${esc(t('ws.recent'))}</span></div>`;
          html += d.recent.map((w) => `
            <div class="pick" data-ws="${esc(w.Path)}">
              <div class="pick-main"><div class="pick-title">${esc(w.Name || w.Path)}</div><div class="pick-sub">${esc(w.Path)}</div></div>
              ${w.Sessions ? `<span class="pick-tag muted">${esc(t('ws.chatsCount', { n: w.Sessions }))}</span>` : ''}
            </div>`).join('');
        }
        body.innerHTML = html || `<div class="modal-empty">${esc(t('ws.empty'))}</div>`;
        $$('[data-ws]', body).forEach((elW) => { elW.onclick = () => go(elW.dataset.ws); });
      } catch (e) {
        body.innerHTML = `<div class="modal-empty">${esc(e.message)}</div>`;
      }
    });
  }

  async function openChangesModal() {
    mountModal('changes', `
      <div class="modal" role="dialog">
        <div class="modal-head">
          <h3>${esc(t('chg.title'))}</h3>
          <button class="icon-btn" data-close title="${esc(t('common.close'))}">${ICONS.close}</button>
        </div>
        <div class="modal-body" id="chg-body"><div class="modal-empty">${esc(t('chg.loading'))}</div></div>
        <div class="modal-foot">
          <button class="btn" data-close>${esc(t('common.cancel'))}</button>
          <button class="btn primary" id="btn-undo-1">${esc(t('chg.undo1'))}</button>
        </div>
      </div>
    `, async (mask) => {
      const body = $('#chg-body', mask);
      const btn1 = $('#btn-undo-1', mask);
      btn1.onclick = async () => {
        try {
          const r = await bridge.post('/api/undo', { n: 1 });
          toast(r.files > 0 ? t('chg.undoneToast', { n: r.files }) : t('chg.noneToast'));
          closeModal();
        } catch (e) { toast(e.message, 'err'); }
      };
      try {
        const d = await bridge.get('/api/changes');
        const items = d.items || [];
        if (!items.length) {
          body.innerHTML = `<div class="modal-empty">${esc(t('chg.empty'))}</div>`;
          btn1.disabled = true;
          return;
        }
        body.innerHTML = `<div class="modal-group"><span>${esc(t('chg.pending'))}</span></div>` + items.map((c) => `
          <div class="pick">
            <div class="pick-main"><div class="pick-title" style="font-family:var(--mono);font-size:12px">${esc(c.Path)}</div></div>
            <span class="pick-tag ${c.Existed ? 'muted' : ''}">${esc(c.Existed ? t('chg.modified') : t('chg.created'))} · ${esc(t('chg.turnGroup', { n: c.Turn }))}</span>
          </div>`).join('');
      } catch (e) {
        body.innerHTML = `<div class="modal-empty">${esc(e.message)}</div>`;
      }
    });
  }

  async function openSettingsModal(initialTab = 'providers') {
    let curTab = initialTab || 'providers';
    let formMode = null; // null | 'add' | 'edit'
    let editingProv = null;
    let probedModels = [];
    let confirmDelName = '';

    mountModal('settings', `
      <div class="modal settings-modal" role="dialog" aria-modal="true">
        <div class="modal-head">
          <h3 id="set-title">${esc(t('set.title'))}</h3>
          <button class="icon-btn" data-close title="${esc(t('common.close'))}">${ICONS.close}</button>
        </div>
        <div class="settings-tabs" role="tablist">
          <button data-tab="providers">${esc(t('set.tabProviders'))}</button>
          <button data-tab="mcp">${esc(t('set.tabMcp'))}</button>
          <button data-tab="prefs">${esc(t('set.tabAppearance'))}</button>
        </div>
        <div class="settings-body" id="set-body"><div class="modal-empty">${esc(t('common.loading'))}</div></div>
      </div>
    `, (mask) => {
      const body = $('#set-body', mask);
      const titleEl = $('#set-title', mask);
      const closeBtn = $('[data-close]', mask);
      const tabs = $$('[data-tab]', mask);

      const syncShellLabels = () => {
        titleEl.textContent = t('set.title');
        if (closeBtn) closeBtn.title = t('common.close');
        tabs.forEach((b) => {
          const map = { providers: 'set.tabProviders', mcp: 'set.tabMcp', prefs: 'set.tabAppearance' };
          b.textContent = t(map[b.dataset.tab]);
          b.classList.toggle('active', b.dataset.tab === curTab);
        });
      };

      const renderProviders = async () => {
        body.innerHTML = `<div class="modal-empty">${esc(t('set.provLoading'))}</div>`;
        let items = [];
        try {
          const res = await bridge.get('/api/providers');
          items = res.items || [];
        } catch (e) {
          body.innerHTML = `<div class="modal-empty">${esc(e.message)}</div>`;
          return;
        }
        if (activeModalKind !== 'settings' || curTab !== 'providers') return;

        let html = `<div class="set-bar">
          <p>${t('set.provHint')}</p>
          <button class="btn primary sm" id="btn-prov-add">${esc(formMode === 'add' ? t('set.provCollapse') : t('set.provAdd'))}</button>
        </div>`;

        if (formMode) {
          const isEdit = formMode === 'edit' && editingProv;
          const p = isEdit ? editingProv : { name: '', baseURL: '', model: '', keyEnv: '', contextSize: 0 };
          html += `<form class="form-card" id="prov-form" autocomplete="off">
            <h4>${esc(isEdit ? t('set.provEditTitle', { name: p.name }) : t('set.provAddTitle'))}</h4>
            <div class="form-grid">
              <div class="field">
                <label>${esc(t('set.fName'))}</label>
                <input name="name" value="${esc(p.name)}" placeholder="${esc(t('set.fNamePh'))}" ${isEdit ? 'disabled' : 'required'}>
              </div>
              <div class="field">
                <label>${esc(t('set.fCtx'))}</label>
                <input name="contextSize" type="number" min="0" step="1000" value="${p.contextSize || ''}" placeholder="${esc(t('set.fCtxPh'))}">
              </div>
              <div class="field full">
                <label>${esc(t('set.fUrl'))}</label>
                <input name="baseURL" value="${esc(p.baseURL)}" placeholder="https://api.openai.com/v1" required>
              </div>
              <div class="field">
                <label>${esc(isEdit ? t('set.fKeyEdit') : t('set.fKey'))}</label>
                <input name="apiKey" type="password" placeholder="${esc(isEdit ? t('set.fKeyEditPh') : t('set.fKeyPh'))}">
              </div>
              <div class="field">
                <label>${esc(t('set.fKeyEnv'))}</label>
                <input name="keyEnv" value="${esc(p.keyEnv || '')}" placeholder="${esc(t('set.fKeyEnvPh'))}">
              </div>
              <div class="field full">
                <label>${esc(t('set.fModel'))}</label>
                <div class="field-row">
                  <input name="model" value="${esc(p.model)}" placeholder="${esc(t('set.fModelPh'))}" required>
                  <button type="button" class="btn sm" id="btn-probe-models">${esc(t('set.probe'))}</button>
                </div>
                <div class="model-chips" id="probe-chips">${probedModels.slice(0, 40).map((m) => `<button type="button" data-pick-model="${esc(m)}">${esc(m)}</button>`).join('')}</div>
              </div>
            </div>
            <div class="prov-actions" style="justify-content:flex-end">
              <button type="button" class="btn sm" id="btn-prov-cancel">${esc(t('common.cancel'))}</button>
              <button type="submit" class="btn primary sm">${esc(isEdit ? t('set.saveEdit') : t('set.saveAdd'))}</button>
            </div>
          </form>`;
        }

        if (!items.length) {
          html += `<div class="modal-empty">${esc(t('set.provEmpty'))}</div>`;
        } else {
          html += items.map((p) => {
            const tags = [];
            if (p.current) tags.push(`<span class="pick-tag">${esc(t('set.tagCurrent'))}</span>`);
            if (p.disabled) tags.push(`<span class="pick-tag muted">${esc(t('model.disabled'))}</span>`);
            if (!p.hasKey) tags.push(`<span class="pick-tag bad">${esc(t('model.noKey'))}</span>`);
            if (p.keyEnv) tags.push(`<span class="pick-tag muted">ENV: ${esc(p.keyEnv)}</span>`);
            if (p.contextSize > 0) tags.push(`<span class="pick-tag muted">${formatNum(p.contextSize)} ctx</span>`);
            if (p.modelsCached && Array.isArray(p.models) && p.models.length > 0) {
              tags.push(`<span class="pick-tag muted">${esc(t('set.tagCached', { n: p.models.length }))}</span>`);
            }
            const delConfirming = confirmDelName === p.name;
            return `<div class="prov-card${p.current ? ' current' : ''}${p.disabled ? ' disabled' : ''}">
              <div class="prov-top">
                <span class="prov-name">${esc(p.name)}</span>
                ${tags.join('')}
              </div>
              <div class="prov-meta">${esc(p.model || '—')}${p.baseURL ? ' · ' + esc(p.baseURL) : ''}</div>
              <div class="prov-actions">
                ${!p.current && !p.disabled ? `<button class="btn primary sm" data-p-use="${esc(p.name)}">${esc(t('set.actUse'))}</button>` : ''}
                <button class="btn sm" data-p-default="${esc(p.name)}">${esc(t('set.actDefault'))}</button>
                <button class="btn sm" data-p-sync="${esc(p.name)}">${esc(t('set.actSync'))}</button>
                <button class="btn sm" data-p-edit="${esc(p.name)}">${esc(t('set.actEdit'))}</button>
                ${!p.current ? `<button class="btn sm" data-p-toggle="${esc(p.name)}" data-disabled="${p.disabled ? '1' : '0'}">${esc(p.disabled ? t('set.actEnable') : t('set.actDisable'))}</button>` : ''}
                ${!p.current ? `<button class="btn danger sm" data-p-del="${esc(p.name)}">${esc(delConfirming ? t('set.actConfirmDel') : t('set.actDelete'))}</button>` : ''}
              </div>
            </div>`;
          }).join('');
        }

        body.innerHTML = html;

        $('#btn-prov-add', body).onclick = () => {
          confirmDelName = '';
          probedModels = [];
          if (formMode === 'add') { formMode = null; editingProv = null; }
          else { formMode = 'add'; editingProv = null; }
          renderProviders();
        };

        const form = $('#prov-form', body);
        if (form) {
          $('#btn-prov-cancel', form).onclick = () => {
            formMode = null;
            editingProv = null;
            probedModels = [];
            renderProviders();
          };
          const probeBtn = $('#btn-probe-models', form);
          const chipsBox = $('#probe-chips', form);
          const bindChips = () => {
            $$('[data-pick-model]', chipsBox).forEach((b) => {
              b.onclick = () => { form.elements.model.value = b.dataset.pickModel; };
            });
          };
          bindChips();
          probeBtn.onclick = async () => {
            const baseURL = form.elements.baseURL.value.trim();
            if (!baseURL) { toast(t('set.needUrl'), 'warn'); return; }
            probeBtn.disabled = true;
            probeBtn.textContent = t('set.probing');
            try {
              const r = await bridge.post('/api/providers/models', {
                baseURL,
                apiKey: form.elements.apiKey.value.trim(),
                keyEnv: form.elements.keyEnv.value.trim(),
              });
              probedModels = r.items || [];
              if (!probedModels.length) {
                toast(t('set.probeEmpty'), 'warn');
              } else {
                chipsBox.innerHTML = probedModels.slice(0, 40).map((m) => `<button type="button" data-pick-model="${esc(m)}">${esc(m)}</button>`).join('');
                bindChips();
                toast(t('set.probeOk', { n: probedModels.length }));
              }
            } catch (err) {
              toast(err.message, 'err');
            } finally {
              probeBtn.disabled = false;
              probeBtn.textContent = t('set.probe');
            }
          };
          form.onsubmit = async (e) => {
            e.preventDefault();
            const payload = {
              name: formMode === 'edit' ? editingProv.name : form.elements.name.value.trim(),
              baseURL: form.elements.baseURL.value.trim(),
              model: form.elements.model.value.trim(),
              apiKey: form.elements.apiKey.value.trim(),
              keyEnv: form.elements.keyEnv.value.trim(),
              contextSize: parseInt(form.elements.contextSize.value, 10) || 0,
              models: probedModels,
            };
            try {
              if (formMode === 'edit') {
                await bridge.post('/api/providers/update', payload);
                toast(t('set.updatedToast', { name: payload.name }));
              } else {
                await bridge.post('/api/providers/add', payload);
                toast(t('set.addedToast', { name: payload.name }));
              }
              formMode = null;
              editingProv = null;
              probedModels = [];
              renderProviders();
            } catch (err) {
              toast(err.message, 'err');
            }
          };
        }

        $$('[data-p-use]', body).forEach((b) => {
          b.onclick = async () => {
            try {
              await bridge.post('/api/provider', { name: b.dataset.pUse });
              toast(t('set.usedToast', { name: b.dataset.pUse }));
              renderProviders();
            } catch (err) { toast(err.message, 'err'); }
          };
        });
        $$('[data-p-default]', body).forEach((b) => {
          b.onclick = async () => {
            try {
              await bridge.post('/api/providers/default', { name: b.dataset.pDefault });
              toast(t('set.defaultToast', { name: b.dataset.pDefault }));
              renderProviders();
            } catch (err) { toast(err.message, 'err'); }
          };
        });
        $$('[data-p-sync]', body).forEach((b) => {
          b.onclick = async () => {
            const name = b.dataset.pSync;
            b.disabled = true;
            b.textContent = t('set.actSyncing');
            try {
              const r = await bridge.get('/api/models?provider=' + encodeURIComponent(name) + '&refresh=1');
              const cnt = Array.isArray(r.items) ? r.items.length : 0;
              toast(t('model.cachedToast', { name, n: cnt }));
              renderProviders();
            } catch (err) {
              toast(err.message, 'err');
              b.disabled = false;
              b.textContent = t('set.actSync');
            }
          };
        });
        $$('[data-p-edit]', body).forEach((b) => {
          b.onclick = () => {
            confirmDelName = '';
            editingProv = items.find((x) => x.name === b.dataset.pEdit) || null;
            probedModels = editingProv && Array.isArray(editingProv.models) ? editingProv.models.slice() : [];
            formMode = editingProv ? 'edit' : null;
            renderProviders();
          };
        });
        $$('[data-p-toggle]', body).forEach((b) => {
          b.onclick = async () => {
            const nextDisabled = b.dataset.disabled !== '1';
            try {
              await bridge.post('/api/providers/disable', { name: b.dataset.pToggle, disabled: nextDisabled });
              toast(t(nextDisabled ? 'set.disabledToast' : 'set.enabledToast', { name: b.dataset.pToggle }));
              renderProviders();
            } catch (err) { toast(err.message, 'err'); }
          };
        });
        $$('[data-p-del]', body).forEach((b) => {
          b.onclick = async () => {
            const name = b.dataset.pDel;
            if (confirmDelName !== name) {
              confirmDelName = name;
              renderProviders();
              return;
            }
            try {
              await bridge.post('/api/providers/delete', { name });
              confirmDelName = '';
              toast(t('set.deletedToast', { name }));
              renderProviders();
            } catch (err) { toast(err.message, 'err'); }
          };
        });
      };

      const renderMcp = async () => {
        body.innerHTML = `<div class="modal-empty">${esc(t('mcp.loading'))}</div>`;
        const draw = (items) => {
          if (activeModalKind !== 'settings' || curTab !== 'mcp') return;
          if (!items.length) {
            body.innerHTML = `<div class="modal-empty">${esc(t('mcp.empty'))}</div>`;
            return;
          }
          body.innerHTML = items.map((m) => `
            <div class="pick" data-srv="${esc(m.Name)}" data-on="${m.Connected ? '1' : '0'}">
              <div class="pick-main">
                <div class="pick-title">${esc(m.Name)}</div>
                <div class="pick-sub">${m.Connected ? esc(t('mcp.connectedTools', { n: m.ToolCount })) : (m.Error ? esc(m.Error) : esc(t('mcp.disconnected')))}</div>
              </div>
              <span class="pick-tag ${m.Connected ? '' : m.Error ? 'bad' : 'muted'}">${esc(m.Connected ? t('mcp.disconnect') : t('mcp.connect'))}</span>
            </div>`).join('');
          $$('[data-srv]', body).forEach((row) => {
            row.onclick = async () => {
              const srv = row.dataset.srv;
              const next = row.dataset.on !== '1';
              row.querySelector('.pick-tag').textContent = t('mcp.working');
              try {
                const r = await bridge.post('/api/mcp', { server: srv, enabled: next });
                draw(r.items || []);
                refreshMcpDot();
                toast(t(next ? 'mcp.connectedToast' : 'mcp.disconnectedToast', { name: srv }));
              } catch (e) {
                toast(e.message, 'err');
                const d = await bridge.get('/api/mcp').catch(() => ({ items: [] }));
                draw(d.items || []);
              }
            };
          });
        };
        try {
          const d = await bridge.get('/api/mcp');
          draw(d.items || []);
        } catch (e) {
          body.innerHTML = `<div class="modal-empty">${esc(e.message)}</div>`;
        }
      };

      const renderPrefs = () => {
        const curTheme = document.documentElement.dataset.theme || 'light';
        const curLang = I18N.getLang();
        body.innerHTML = `
          <div class="pref-row">
            <div><strong>${esc(t('pref.theme'))}</strong><small>${esc(t('pref.themeDesc'))}</small></div>
            <div class="mode-seg" data-pref-theme>
              <button data-v="light" class="${curTheme === 'light' ? 'active' : ''}">${esc(t('tb.theme.light'))}</button>
              <button data-v="dark" class="${curTheme === 'dark' ? 'active' : ''}">${esc(t('tb.theme.dark'))}</button>
              <button data-v="slate" class="${curTheme === 'slate' ? 'active' : ''}">${esc(t('tb.theme.slate'))}</button>
            </div>
          </div>
          <div class="pref-row">
            <div><strong>${esc(t('pref.lang'))}</strong><small>${esc(t('pref.langDesc'))}</small></div>
            <div class="mode-seg" data-pref-lang>
              <button data-v="zh" class="${curLang === 'zh' ? 'active' : ''}">中文</button>
              <button data-v="en" class="${curLang === 'en' ? 'active' : ''}">English</button>
            </div>
          </div>`;

        $$('[data-pref-theme] button', body).forEach((b) => {
          b.onclick = () => { applyTheme(b.dataset.v); renderPrefs(); };
        });
        $$('[data-pref-lang] button', body).forEach((b) => {
          b.onclick = async () => {
            const next = b.dataset.v;
            if (next === I18N.getLang()) return;
            try {
              await bridge.post('/api/lang', { lang: next });
              applyLangUI(next);
              syncShellLabels();
              renderPrefs();
              toast(t('pref.langSwitched'));
            } catch (e) { toast(e.message, 'err'); }
          };
        });
      };

      const loadTab = () => {
        syncShellLabels();
        confirmDelName = '';
        if (curTab === 'providers') renderProviders();
        else if (curTab === 'mcp') renderMcp();
        else renderPrefs();
      };

      tabs.forEach((b) => {
        b.onclick = () => {
          if (curTab === b.dataset.tab) return;
          curTab = b.dataset.tab;
          formMode = null;
          editingProv = null;
          loadTab();
        };
      });

      loadTab();
    });
  }

  function openHelpModal() {
    mountModal('help', `
      <div class="modal" role="dialog">
        <div class="modal-head">
          <h3>${esc(t('help.title'))}</h3>
          <button class="icon-btn" data-close title="${esc(t('common.close'))}">${ICONS.close}</button>
        </div>
        <div class="modal-body">
          <div class="help-grid">
            <div class="help-sec">${esc(t('help.secShortcuts'))}</div>
            <code>Enter / Shift+Enter</code><span>${esc(t('help.kEnter'))}</span>
            <code>${esc(t('help.kCtxLabel'))}</code><span>${esc(t('help.kCtx'))}</span>
            <code>Ctrl + ,</code><span>${esc(t('help.kSettings'))}</span>
            <code>Ctrl + K</code><span>${esc(t('help.kModel'))}</span>
            <code>Ctrl + B</code><span>${esc(t('help.kSidebar'))}</span>
            <code>Ctrl + Shift + O</code><span>${esc(t('help.kNew'))}</span>
            <code>${esc(t('help.kPasteLabel'))}</code><span>${esc(t('help.kPaste'))}</span>
            <code>Esc</code><span>${esc(t('help.kEsc'))}</span>
            <div class="help-sec">${esc(t('help.secCommands'))}</div>
            ${COMMANDS.map((c) => `<code>${esc(c.cmd)}</code><span>${esc(t(c.descKey))}</span>`).join('')}
          </div>
        </div>
      </div>
    `);
  }

  // ───────────── 复制辅助 ─────────────
  async function copyText(text, btn, okLabel = t('turn.copied')) {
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

  function closeAllPopMenus() {
    el.thinkMenu.classList.add('hidden');
    el.permMenu.classList.add('hidden');
  }

  // ───────────── 事件绑定 ─────────────
  function bindEvents() {
    el.btnCollapse.onclick = () => setSidebarCollapsed(true);
    el.btnSidebar.onclick = () => setSidebarCollapsed(!document.body.classList.contains('sidebar-collapsed'));
    el.btnHelp.onclick = openHelpModal;
    el.btnOpenProj.onclick = openWorkspaceModal;
    el.crumbWs.onclick = openWorkspaceModal;
    el.btnNew.onclick = () => startNewConversation().catch((e) => toast(e.message, 'err'));
    el.btnRefreshProjects.onclick = refreshProjects;
    el.btnSettings.onclick = () => openSettingsModal('providers');
    el.btnMcp.onclick = () => openSettingsModal('mcp');
    el.btnChanges.onclick = openChangesModal;
    el.modelChip.onclick = openModelModal;
    el.ctxRing.onclick = () => runSlashCommand('/compact').catch((e) => toast(e.message, 'err'));
    el.btnExport.onclick = triggerExport;
    el.boundaryBtn.onclick = () => setPermBoundary('').catch((e) => toast(e.message, 'err'));

    // 主题切换器
    $$('button[data-theme-opt]', el.themeSwitch).forEach((b) => {
      b.onclick = () => applyTheme(b.dataset.themeOpt);
    });

    // 模式切换
    $$('button[data-mode]', el.modeSeg).forEach((b) => {
      b.onclick = async () => {
        if (b.dataset.mode === appState.mode) return;
        try {
          await bridge.post('/api/mode', { mode: b.dataset.mode });
        } catch (e) { toast(e.message, 'err'); }
      };
    });

    // 权限范围浮层 (/perm)
    el.permBtn.onclick = (e) => {
      e.stopPropagation();
      const willOpen = el.permMenu.classList.contains('hidden');
      closeAllPopMenus();
      if (willOpen) el.permMenu.classList.remove('hidden');
    };
    $$('button[data-perm]', el.permMenu).forEach((b) => {
      b.onclick = async () => {
        el.permMenu.classList.add('hidden');
        try {
          await setPermBoundary(b.dataset.perm);
        } catch (e) { toast(e.message, 'err'); }
      };
    });

    // 思考深度浮层 (/think)
    el.thinkBtn.onclick = (e) => {
      e.stopPropagation();
      const willOpen = el.thinkMenu.classList.contains('hidden');
      closeAllPopMenus();
      if (willOpen) el.thinkMenu.classList.remove('hidden');
    };
    $$('button[data-think]', el.thinkMenu).forEach((b) => {
      b.onclick = async () => {
        el.thinkMenu.classList.add('hidden');
        try {
          await bridge.post('/api/think', { level: b.dataset.think });
        } catch (e) { toast(e.message, 'err'); }
      };
    });

    document.addEventListener('click', (e) => {
      if (!e.target.closest('.pop-anchor')) closeAllPopMenus();
    });

    // 破甲胶囊
    el.pojiaBtn.onclick = async () => {
      try {
        await bridge.post('/api/pojia', { on: !appState.pojia });
      } catch (e) { toast(e.message, 'err'); }
    };

    // 左侧项目树交互（展开/收起项目、在指定项目新建对话、跨项目切换对话、删除对话）
    el.projectTree.addEventListener('click', async (e) => {
      const addBtn = e.target.closest('[data-new-ws]');
      if (addBtn) {
        e.stopPropagation();
        const ws = addBtn.dataset.newWs;
        expandedProjects.add(ws.toLowerCase());
        try {
          await bridge.post('/api/project/new', { workspace: ws });
          toast(t('toast.newChat'));
        } catch (err) { toast(err.message, 'err'); }
        return;
      }

      const delBtn = e.target.closest('[data-del-id]');
      if (delBtn) {
        e.stopPropagation();
        try {
          await bridge.post('/api/sessions/delete', {
            workspace: delBtn.dataset.delWs,
            id: delBtn.dataset.delId,
          });
          refreshProjects();
          toast(t('toast.chatDeleted'));
        } catch (err) { toast(err.message, 'err'); }
        return;
      }

      const sessItem = e.target.closest('.session-item');
      if (sessItem) {
        if (sessItem.classList.contains('current')) return;
        const ws = sessItem.dataset.ws;
        const id = sessItem.dataset.id;
        expandedProjects.add(ws.toLowerCase());
        try {
          await bridge.post('/api/session/switch', { workspace: ws, id });
        } catch (err) { toast(err.message, 'err'); }
        return;
      }

      const head = e.target.closest('.proj-head');
      if (head) {
        const node = head.closest('.proj-node');
        if (!node) return;
        const path = (node.dataset.projPath || '').toLowerCase();
        const open = node.classList.toggle('open');
        if (open) expandedProjects.add(path);
        else expandedProjects.delete(path);
      }
    });

    // 快捷建议卡片
    el.suggests.addEventListener('click', (e) => {
      const b = e.target.closest('[data-s]');
      if (!b) return;
      el.input.value = b.dataset.s;
      autoGrowInput();
      submitInput();
    });

    // 代码块复制
    el.stream.addEventListener('click', (e) => {
      const cp = e.target.closest('[data-copy]');
      if (!cp) return;
      const codeEl = document.getElementById(cp.dataset.copy);
      if (codeEl) copyText(codeEl.textContent, cp, t('turn.copied'));
    });

    // 滚动跟随
    el.scroller.addEventListener('scroll', () => {
      autoScroll = isNearBottom();
      if (autoScroll) el.jumpBottom.classList.add('hidden');
    }, { passive: true });
    el.jumpBottom.onclick = () => { autoScroll = true; maybeScroll(true); };

    // 斜杠补全
    el.cmdPop.addEventListener('click', (e) => {
      const item = e.target.closest('.cmd-item');
      if (!item) return;
      const picked = cmdMatches[+item.dataset.idx];
      if (!picked) return;
      el.input.value = picked.cmd;
      el.cmdPop.classList.add('hidden');
      autoGrowInput();
      el.input.focus();
    });

    // 输入框（严格避开中文输入法组合态）
    el.input.addEventListener('input', () => {
      autoGrowInput();
      updateCmdPop();
      try { sessionStorage.setItem('happy_draft', el.input.value); } catch (_) {}
    });

    el.input.addEventListener('keydown', (e) => {
      if (e.isComposing || e.keyCode === 229) return;

      if (!el.cmdPop.classList.contains('hidden') && cmdMatches.length) {
        if (e.key === 'ArrowDown') { e.preventDefault(); cmdSel = (cmdSel + 1) % cmdMatches.length; updateCmdPop(); return; }
        if (e.key === 'ArrowUp') { e.preventDefault(); cmdSel = (cmdSel - 1 + cmdMatches.length) % cmdMatches.length; updateCmdPop(); return; }
        if (e.key === 'Tab') {
          e.preventDefault();
          el.input.value = cmdMatches[cmdSel].cmd + ' ';
          el.cmdPop.classList.add('hidden');
          autoGrowInput();
          return;
        }
        if (e.key === 'Escape') { e.preventDefault(); el.cmdPop.classList.add('hidden'); return; }
        if (e.key === 'Enter' && !e.shiftKey && el.input.value.trim() !== cmdMatches[cmdSel].cmd) {
          e.preventDefault();
          el.input.value = cmdMatches[cmdSel].cmd;
          el.cmdPop.classList.add('hidden');
          submitInput();
          return;
        }
      }

      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        submitInput();
        return;
      }

      if (e.key === 'ArrowUp' && !el.input.value.includes('\n') && sentHistory.length) {
        if (histIdx === -1) { draftBeforeHist = el.input.value; histIdx = sentHistory.length - 1; }
        else if (histIdx > 0) histIdx--;
        el.input.value = sentHistory[histIdx];
        autoGrowInput();
        e.preventDefault();
      } else if (e.key === 'ArrowDown' && histIdx !== -1 && !el.input.value.includes('\n')) {
        if (histIdx < sentHistory.length - 1) { histIdx++; el.input.value = sentHistory[histIdx]; }
        else { histIdx = -1; el.input.value = draftBeforeHist; }
        autoGrowInput();
        e.preventDefault();
      }
    });

    el.input.addEventListener('paste', (e) => {
      const files = e.clipboardData && e.clipboardData.files;
      if (files && files.length > 0) {
        e.preventDefault();
        uploadFiles(files);
      }
    });

    el.btnSend.onclick = submitInput;
    el.btnAttach.onclick = () => el.fileInput.click();
    el.fileInput.onchange = () => {
      if (el.fileInput.files.length) uploadFiles(el.fileInput.files);
      el.fileInput.value = '';
    };

    let dragDepth = 0;
    window.addEventListener('dragenter', (e) => {
      if (e.dataTransfer && Array.from(e.dataTransfer.types || []).includes('Files')) {
        e.preventDefault();
        dragDepth++;
        el.dropOverlay.classList.remove('hidden');
      }
    });
    window.addEventListener('dragover', (e) => { e.preventDefault(); });
    window.addEventListener('dragleave', () => {
      dragDepth = Math.max(0, dragDepth - 1);
      if (dragDepth === 0) el.dropOverlay.classList.add('hidden');
    });
    window.addEventListener('drop', (e) => {
      e.preventDefault();
      dragDepth = 0;
      el.dropOverlay.classList.add('hidden');
      if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length) {
        uploadFiles(e.dataTransfer.files);
      }
    });

    window.addEventListener('keydown', (e) => {
      if (e.isComposing || e.keyCode === 229) return;
      if (activeModalKind === 'approval' && approvals.length) {
        const tag = (document.activeElement && document.activeElement.tagName) || '';
        if (tag !== 'INPUT' && tag !== 'TEXTAREA') {
          const k = e.key.toLowerCase();
          const map = { y: 'yes', n: 'no', a: 'always', s: 'stop' };
          if (map[k]) { e.preventDefault(); sendApproval(approvals[0].id, map[k]); return; }
        }
      }
      if (e.key === 'Escape') {
        if (!el.thinkMenu.classList.contains('hidden') || !el.permMenu.classList.contains('hidden')) {
          closeAllPopMenus();
          return;
        }
        if (activeModalKind && activeModalKind !== 'approval') { closeModal(); return; }
        if (appState.running) { bridge.post('/api/cancel').catch(() => {}); return; }
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'b') {
        e.preventDefault();
        setSidebarCollapsed(!document.body.classList.contains('sidebar-collapsed'));
      } else if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === 'o') {
        e.preventDefault();
        startNewConversation().catch((err) => toast(err.message, 'err'));
      } else if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        openModelModal();
      } else if ((e.ctrlKey || e.metaKey) && e.key === ',') {
        e.preventDefault();
        openSettingsModal('providers');
      } else if (e.key === '?' && document.activeElement !== el.input && !activeModalKind) {
        openHelpModal();
      }
    });
  }

  // ───────────── 启动入口 ─────────────
  async function boot() {
    let initTheme = 'light';
    let initLang = 'zh';
    try {
      const savedTheme = localStorage.getItem('happy_ui_theme');
      if (THEMES.includes(savedTheme)) initTheme = savedTheme;
      const savedLang = localStorage.getItem('happy_ui_lang');
      if (savedLang === 'en' || savedLang === 'zh') initLang = savedLang;
      if (localStorage.getItem('happy_sidebar') === '1') document.body.classList.add('sidebar-collapsed');
      const draft = sessionStorage.getItem('happy_draft');
      if (draft) el.input.value = draft;
    } catch (_) {}
    I18N.setLang(initLang);
    applyTheme(initTheme);

    bindEvents();
    autoGrowInput();

    try {
      const st = await bridge.get('/api/state');
      applyState(st);
    } catch (e) {
      toast(t('toast.initFailed', { msg: e.message }), 'err');
    }

    refreshProjects();
    refreshMcpDot();

    bridge.connect(handleEvent, (online) => {
      el.connBanner.classList.toggle('hidden', online);
      if (online) {
        bridge.get('/api/state').then(applyState).catch(() => {});
        refreshProjects();
      }
    });

    el.input.focus();
  }

  boot();
})();
