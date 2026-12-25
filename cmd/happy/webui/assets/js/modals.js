/* happy · 通用模态框骨架、权限审批弹窗、工作区选择、回滚快照与帮助弹窗 */
import { $, $$, esc, MD, ICONS, store, el, t, toast } from './state.js';
import { bridge } from './bridge.js';

export function closeModal() {
  if (store.activeModalKind === 'approval' && store.approvals.length > 0) return;
  store.activeModalKind = '';
  el.modalRoot.innerHTML = '';
}

export function mountModal(kind, html, onMount) {
  if (store.activeModalKind === 'approval' && store.approvals.length > 0 && kind !== 'approval') return;
  store.activeModalKind = kind;
  el.modalRoot.innerHTML = `<div class="modal-mask">${html}</div>`;
  const mask = $('.modal-mask', el.modalRoot);
  mask.addEventListener('click', (e) => {
    if (e.target === mask && kind !== 'approval') closeModal();
  });
  const closeBtn = $('[data-close]', mask);
  if (closeBtn) closeBtn.onclick = closeModal;
  if (onMount) onMount(mask);
}

export function syncApprovalModal() {
  if (!store.approvals.length) {
    if (store.activeModalKind === 'approval') {
      store.activeModalKind = '';
      el.modalRoot.innerHTML = '';
    }
    return;
  }
  const a = store.approvals[0];
  const risk = (a.risk || 'medium').toLowerCase();
  const riskText = risk === 'high' ? t('approve.riskHigh') : risk === 'low' ? t('approve.riskLow') : t('approve.riskMed');
  const previewHtml = a.preview
    ? `<pre>${/^(@@|\+\+\+|---|\+|-)/m.test(a.preview) ? MD.highlight(a.preview, 'diff') : esc(a.preview)}</pre>`
    : '';
  const more = store.approvals.length > 1 ? `<span class="queue-note">${esc(t('approve.more', { n: store.approvals.length - 1 }))}</span>` : '<span class="queue-note"></span>';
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

export async function sendApproval(id, choice) {
  try {
    await bridge.post('/api/approve', { id, choice });
    store.approvals = store.approvals.filter((x) => x.id !== id);
    syncApprovalModal();
  } catch (e) {
    toast(e.message, 'err');
  }
}

export async function openWorkspaceModal(onSwitched) {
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
        if (r.workspace && r.workspace.Root) store.expandedProjects.add(r.workspace.Root.toLowerCase());
        toast(t('ws.openedToast', { path: r.workspace ? r.workspace.Root : p }));
        closeModal();
        if (onSwitched) onSwitched();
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

export async function openChangesModal() {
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

export function openHelpModal(commands = []) {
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
          ${commands.map((c) => `<code>${esc(c.cmd)}</code><span>${esc(t(c.descKey))}</span>`).join('')}
        </div>
      </div>
    </div>
  `);
}
