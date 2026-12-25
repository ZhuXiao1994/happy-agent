/* happy · 30 天回收站弹窗（统一管理已删项目与对话，支持恢复 / 彻底删除 / 清空） */
import { $, $$, esc, ICONS, store, el, t, toast } from './state.js';
import { bridge } from './bridge.js';
import { mountModal } from './modals.js';

export function openTrashModal(onChanged) {
  let confirmPurgeKey = '';
  let confirmEmpty = false;

  mountModal('trash', `
    <div class="modal trash-modal" role="dialog" aria-modal="true">
      <div class="modal-head">
        <h3>${esc(t('trash.title'))}</h3>
        <button class="icon-btn" data-close title="${esc(t('common.close'))}">${ICONS.close}</button>
      </div>
      <div class="modal-body" id="trash-body"><div class="modal-empty">${esc(t('common.loading'))}</div></div>
    </div>
  `, (mask) => {
    const body = $('#trash-body', mask);

    const render = async () => {
      body.innerHTML = `<div class="modal-empty">${esc(t('common.loading'))}</div>`;
      let sessions = [];
      let projects = [];
      let days = 30;
      try {
        const data = await bridge.get('/api/trash');
        sessions = data.items || [];
        projects = data.projects || [];
        days = data.retentionDays || 30;
      } catch (e) {
        body.innerHTML = `<div class="modal-empty">${esc(e.message)}</div>`;
        return;
      }
      if (store.activeModalKind !== 'trash') return;
      const unified = [
        ...projects.map((p) => ({ kind: 'project', ...p })),
        ...sessions.map((s) => ({ kind: 'session', ...s })),
      ].sort((a, b) => String(b.deletedAt || '').localeCompare(String(a.deletedAt || '')));

      if (el.trashBadge) {
        el.trashBadge.textContent = String(unified.length);
        el.trashBadge.classList.toggle('hidden', unified.length === 0);
      }

      const topBar = `<div class="set-bar">
        <p>${esc(t('trash.hint', { days }))}</p>
        ${unified.length ? `<button class="btn sm danger" id="btn-trash-empty">${esc(confirmEmpty ? t('trash.emptyConfirm') : t('trash.emptyBtn'))}</button>` : ''}
      </div>`;

      if (!unified.length) {
        body.innerHTML = topBar + `<div class="trash-empty-box">
          ${ICONS.trash}
          <strong>${esc(t('trash.empty'))}</strong>
          <small>${esc(t('trash.emptySub'))}</small>
        </div>`;
        return;
      }

      body.innerHTML = topBar + `<div class="trash-list">${unified.map((it) => {
        const key = it.kind + '::' + (it.workspace || '') + '::' + it.id;
        const isConfirm = confirmPurgeKey === key;
        const soon = (it.remainingDays || 0) <= 3;
        if (it.kind === 'project') {
          const title = (it.name || it.workspace || '').trim();
          return `<div class="trash-row">
            <div class="trash-main">
              <div class="trash-title-line">
                <span class="trash-kind proj">${ICONS.folder}${esc(t('trash.kindProject'))}</span>
                <span class="trash-title" title="${esc(it.workspace || title)}">${esc(title)}</span>
              </div>
              <div class="trash-meta">
                <span>${esc(t('trash.projSessions', { n: it.sessionCount || 0 }))}</span>
                ${it.deleted ? `<span>· ${esc(t('trash.deletedAt', { time: it.deleted }))}</span>` : ''}
                <span class="trash-days${soon ? ' soon' : ''}">${esc(t('trash.daysLeft', { days: it.remainingDays ?? 0 }))}</span>
              </div>
            </div>
            <div class="trash-actions">
              <button class="btn sm primary" data-tr-kind="project" data-tr-restore="${esc(it.id)}" data-tr-ws="${esc(it.workspace || '')}">${esc(t('trash.restore'))}</button>
              <button class="btn sm ${isConfirm ? 'danger' : 'ghost'}" data-tr-kind="project" data-tr-purge="${esc(it.id)}" data-tr-ws="${esc(it.workspace || '')}">${esc(isConfirm ? t('trash.purgeConfirm') : t('trash.purge'))}</button>
            </div>
          </div>`;
        }
        const title = (it.title || t('sb.newChat')).trim();
        return `<div class="trash-row">
          <div class="trash-main">
            <div class="trash-title-line">
              <span class="trash-kind chat">${esc(t('trash.kindChat'))}</span>
              <span class="trash-title" title="${esc(title)}">${esc(title)}</span>
            </div>
            <div class="trash-meta">
              ${it.projectName ? `<span class="trash-tag" title="${esc(it.workspace || '')}">${ICONS.folder}${esc(it.projectName)}</span>` : ''}
              <span>${esc(t('sb.turns', { n: it.turns || 0 }))}</span>
              ${it.deleted ? `<span>· ${esc(t('trash.deletedAt', { time: it.deleted }))}</span>` : ''}
              <span class="trash-days${soon ? ' soon' : ''}">${esc(t('trash.daysLeft', { days: it.remainingDays ?? 0 }))}</span>
            </div>
          </div>
          <div class="trash-actions">
            <button class="btn sm primary" data-tr-kind="session" data-tr-restore="${esc(it.id)}" data-tr-ws="${esc(it.workspace || '')}">${esc(t('trash.restore'))}</button>
            <button class="btn sm ${isConfirm ? 'danger' : 'ghost'}" data-tr-kind="session" data-tr-purge="${esc(it.id)}" data-tr-ws="${esc(it.workspace || '')}">${esc(isConfirm ? t('trash.purgeConfirm') : t('trash.purge'))}</button>
          </div>
        </div>`;
      }).join('')}</div>`;

      const emptyBtn = $('#btn-trash-empty', body);
      if (emptyBtn) {
        emptyBtn.onclick = async () => {
          if (!confirmEmpty) {
            confirmEmpty = true;
            confirmPurgeKey = '';
            emptyBtn.textContent = t('trash.emptyConfirm');
            return;
          }
          confirmEmpty = false;
          try {
            const res = await bridge.post('/api/trash/empty', {});
            toast(t('trash.emptied', { n: res.purged || 0 }), 'warn');
            render();
          } catch (err) { toast(err.message, 'err'); }
        };
      }

      $$('[data-tr-restore]', body).forEach((b) => {
        b.onclick = async () => {
          confirmPurgeKey = '';
          confirmEmpty = false;
          const kind = b.dataset.trKind || 'session';
          try {
            await bridge.post('/api/trash/restore', {
              kind,
              workspace: b.dataset.trWs,
              id: b.dataset.trRestore,
            });
            toast(t(kind === 'project' ? 'trash.projRestored' : 'trash.restored'));
            if (onChanged) onChanged();
            render();
          } catch (err) { toast(err.message, 'err'); }
        };
      });

      $$('[data-tr-purge]', body).forEach((b) => {
        b.onclick = async () => {
          const kind = b.dataset.trKind || 'session';
          const key = kind + '::' + (b.dataset.trWs || '') + '::' + b.dataset.trPurge;
          if (confirmPurgeKey !== key) {
            confirmPurgeKey = key;
            confirmEmpty = false;
            render();
            return;
          }
          confirmPurgeKey = '';
          try {
            await bridge.post('/api/trash/purge', {
              kind,
              workspace: b.dataset.trWs,
              id: b.dataset.trPurge,
            });
            toast(t(kind === 'project' ? 'trash.projPurged' : 'trash.purged'), 'warn');
            render();
          } catch (err) { toast(err.message, 'err'); }
        };
      });
    };

    render();
  });
}
