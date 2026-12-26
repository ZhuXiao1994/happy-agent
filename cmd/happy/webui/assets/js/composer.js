/* happy · 底部工作台输入、附件上传、斜杠命令补全与底部工具栏控件 */
import { $, $$, esc, ICONS, store, el, t, permLabel, approvalShortLabel, toast, syncSendDisabled, closeAllPopMenus, closePermInfo } from './state.js';
import { bridge } from './bridge.js';
import { openChangesModal } from './modals.js';

export const COMMANDS = [
  { cmd: '/compact', descKey: 'cmd.compact' },
  { cmd: '/undo', descKey: 'cmd.undo' },
  { cmd: '/export', descKey: 'cmd.export' },
];

let cmdMatches = [];
let cmdSel = 0;

export function updateCmdPop() {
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

export async function setPermBoundary(target) {
  let next = (target || '').toLowerCase();
  if (next === 'w') next = 'workspace';
  else if (next === 'g') next = 'global';
  if (!next) next = store.appState.boundary === 'workspace' ? 'global' : 'workspace';
  await bridge.post('/api/boundary', { boundary: next });
  toast(t('toast.permSwitched', { name: permLabel(next) }));
}

export async function startNewConversation() {
  await bridge.post('/api/new');
  toast(t('toast.newChat'));
}

export async function triggerExport() {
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

export async function runSlashCommand(raw) {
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

export function autoGrowInput() {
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

export async function submitInput() {
  if (store.appState.running) {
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

  store.sentHistory.push(text);
  store.histIdx = -1;
  el.input.value = '';
  try { sessionStorage.removeItem('happy_draft'); } catch (_) {}
  autoGrowInput();
  el.attachBar.innerHTML = '';
  store.autoScroll = true;

  try {
    await bridge.post('/api/send', { text });
  } catch (e) {
    el.input.value = text;
    autoGrowInput();
    toast(e.message, 'err');
  }
}

export async function uploadFiles(files) {
  if (!files || !files.length) return;
  if (store.appState.running) {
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

export function bindComposerEvents() {
  $$('button[data-mode]', el.modeSeg).forEach((b) => {
    b.onclick = async () => {
      if (b.dataset.mode === store.appState.mode) return;
      try {
        await bridge.post('/api/mode', { mode: b.dataset.mode });
      } catch (e) { toast(e.message, 'err'); }
    };
  });

  if (el.loopRoundsBtn && el.loopMenu) {
    el.loopRoundsBtn.onclick = (e) => {
      e.stopPropagation();
      const willOpen = el.loopMenu.classList.contains('hidden');
      closeAllPopMenus();
      if (willOpen) {
        if (el.loopCheckInput) el.loopCheckInput.value = store.appState.loopCheck || '';
        if (el.loopRoundsInput) el.loopRoundsInput.value = String(Number(store.appState.loopRounds) || 5);
        el.loopMenu.classList.remove('hidden');
      }
    };
    const saveLoopRounds = async (raw) => {
      const n = Math.max(1, Math.min(20, Math.round(Number(raw) || 5)));
      try {
        await bridge.post('/api/mode', { mode: 'loop', loopRounds: n });
        toast(t('loop.roundsSwitched', { n }));
      } catch (err) { toast(err.message, 'err'); }
    };
    if (el.loopRoundsSeg) {
      $$('button[data-loop-rounds]', el.loopRoundsSeg).forEach((b) => {
        b.onclick = () => saveLoopRounds(b.dataset.loopRounds);
      });
    }
    if (el.loopRoundsSave && el.loopRoundsInput) {
      el.loopRoundsSave.onclick = () => saveLoopRounds(el.loopRoundsInput.value);
      el.loopRoundsInput.addEventListener('keydown', (e) => {
        if (e.isComposing || e.keyCode === 229) return;
        if (e.key === 'Enter') {
          e.preventDefault();
          saveLoopRounds(el.loopRoundsInput.value);
        }
      });
    }
    const saveLoopCheck = async () => {
      if (!el.loopCheckInput) return;
      const cmd = el.loopCheckInput.value.trim();
      try {
        await bridge.post('/api/mode', { mode: 'loop', loopCheck: cmd });
        el.loopMenu.classList.add('hidden');
        toast(cmd ? t('loop.checkSetToast', { cmd }) : t('loop.checkClearedToast'));
      } catch (err) { toast(err.message, 'err'); }
    };
    if (el.loopCheckSave) el.loopCheckSave.onclick = saveLoopCheck;
    if (el.loopCheckInput) {
      el.loopCheckInput.addEventListener('keydown', (e) => {
        if (e.isComposing || e.keyCode === 229) return;
        if (e.key === 'Enter') {
          e.preventDefault();
          saveLoopCheck();
        }
      });
    }
  }

  el.permBtn.onclick = (e) => {
    e.stopPropagation();
    const willOpen = el.permMenu.classList.contains('hidden');
    closeAllPopMenus();
    if (willOpen) el.permMenu.classList.remove('hidden');
  };
  $$('button[data-perm]', el.permMenu).forEach((b) => {
    b.onclick = async () => {
      el.permMenu.classList.add('hidden');
      closePermInfo();
      try {
        await setPermBoundary(b.dataset.perm);
      } catch (e) { toast(e.message, 'err'); }
    };
  });
  $$('button[data-approval]', el.permMenu).forEach((b) => {
    b.onclick = async () => {
      el.permMenu.classList.add('hidden');
      closePermInfo();
      const level = b.dataset.approval;
      try {
        await bridge.post('/api/approval', { approval: level });
        toast(t('toast.approvalSwitched', { name: approvalShortLabel(level) }));
      } catch (e) { toast(e.message, 'err'); }
    };
  });
  const permInfoMap = {
    workspace: ['perm.wsOpt', 'perm.auditWorkspace'],
    global: ['perm.glOpt', 'perm.auditGlobal'],
    ask: ['perm.askOpt', 'perm.auditAsk'],
    auto: ['perm.autoOpt', 'perm.auditAuto'],
    full: ['perm.fullOpt', 'perm.auditFull'],
  };
  $$('.perm-info-btn', el.permMenu).forEach((btn) => {
    btn.onclick = (e) => {
      e.stopPropagation();
      e.preventDefault();
      if (!el.permInfoPop) return;
      const key = btn.dataset.permInfo;
      const pair = permInfoMap[key];
      if (!pair) return;
      if (!el.permInfoPop.classList.contains('hidden') && el.permInfoPop.dataset.key === key) {
        closePermInfo();
        return;
      }
      if (el.permInfoTitle) el.permInfoTitle.textContent = t(pair[0]);
      if (el.permInfoBody) {
        let body = t(pair[1]);
        if (store.appState.mode === 'plan' && (key === 'ask' || key === 'auto' || key === 'full')) {
          body += '\n\n' + t('perm.auditPlan');
        }
        el.permInfoBody.textContent = body;
      }
      el.permInfoPop.dataset.key = key;
      $$('.perm-info-btn', el.permMenu).forEach((b) => b.classList.toggle('open', b === btn));
      const menuRect = el.permMenu.getBoundingClientRect();
      el.permInfoPop.classList.toggle('flip-left', menuRect.right + 280 > window.innerWidth);
      el.permInfoPop.classList.remove('hidden');
      const row = btn.closest('.perm-opt-row');
      if (row && window.innerWidth > 720) {
        const popH = el.permInfoPop.offsetHeight || 120;
        const maxTop = Math.max(0, el.permMenu.clientHeight - popH);
        const desiredTop = Math.min(maxTop, Math.max(0, row.offsetTop - 4));
        el.permInfoPop.style.top = `${desiredTop}px`;
        el.permInfoPop.style.bottom = 'auto';
      } else {
        el.permInfoPop.style.top = '';
        el.permInfoPop.style.bottom = '';
      }
    };
  });
  if (el.permInfoPop) {
    el.permInfoPop.onclick = (e) => e.stopPropagation();
  }
  if (el.permInfoClose) {
    el.permInfoClose.onclick = (e) => {
      e.stopPropagation();
      closePermInfo();
    };
  }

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

  el.pojiaBtn.onclick = async () => {
    try {
      await bridge.post('/api/pojia', { on: !store.appState.pojia });
    } catch (e) { toast(e.message, 'err'); }
  };

  el.suggests.addEventListener('click', (e) => {
    const b = e.target.closest('[data-s]');
    if (!b) return;
    el.input.value = b.dataset.s;
    autoGrowInput();
    submitInput();
  });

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

    if (e.key === 'ArrowUp' && !el.input.value.includes('\n') && store.sentHistory.length) {
      if (store.histIdx === -1) { store.draftBeforeHist = el.input.value; store.histIdx = store.sentHistory.length - 1; }
      else if (store.histIdx > 0) store.histIdx--;
      el.input.value = store.sentHistory[store.histIdx];
      autoGrowInput();
      e.preventDefault();
    } else if (e.key === 'ArrowDown' && store.histIdx !== -1 && !el.input.value.includes('\n')) {
      if (store.histIdx < store.sentHistory.length - 1) { store.histIdx++; el.input.value = store.sentHistory[store.histIdx]; }
      else { store.histIdx = -1; el.input.value = store.draftBeforeHist; }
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
}
