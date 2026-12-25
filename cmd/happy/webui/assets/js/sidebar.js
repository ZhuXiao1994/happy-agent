/* happy · 左侧边栏：「项目 → 对话」树、回收站角标与 MCP 状态灯 */
import { esc, ICONS, store, el, t, toast } from './state.js';
import { bridge } from './bridge.js';

export async function refreshTrashCount() {
  if (!el.trashBadge) return;
  try {
    const data = await bridge.get('/api/trash');
    const n = (data.items || []).length + (data.projects || []).length;
    el.trashBadge.textContent = String(n);
    el.trashBadge.classList.toggle('hidden', n === 0);
  } catch (_) {}
}

export async function refreshProjects() {
  try {
    const data = await bridge.get('/api/projects');
    const projects = data.projects || [];
    if (!projects.length) {
      el.projectTree.innerHTML = `<div class="session-empty">${esc(t('sb.noProjects'))}</div>`;
      return;
    }
    // 当前活跃项目默认展开
    for (const p of projects) {
      if (p.current && p.path) store.expandedProjects.add(p.path.toLowerCase());
    }
    el.projectTree.innerHTML = projects.map((p) => {
      const key = (p.path || '').toLowerCase();
      const isOpen = store.expandedProjects.has(key);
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

      const canDelProj = !(p.current && projects.length <= 1);
      return `<div class="proj-node${isOpen ? ' open' : ''}${p.current ? ' current' : ''}" data-proj-path="${esc(p.path)}">
        <div class="proj-head" title="${esc(tip)}">
          ${ICONS.projChev}
          ${ICONS.folder}
          <span class="proj-title">${esc(p.name)}</span>
          <span class="proj-count">${sessions.length || ''}</span>
          <button class="proj-add" data-new-ws="${esc(p.path)}" title="${esc(t('sb.newInProjTip'))}">${ICONS.plus}</button>
          ${canDelProj ? `<button class="proj-del" data-del-proj="${esc(p.path)}" title="${esc(t('sb.delProjTip'))}">${ICONS.trash}</button>` : ''}
        </div>
        <div class="proj-children">${sessHtml}</div>
      </div>`;
    }).join('');
  } catch (_) {}
}

export async function refreshMcpDot() {
  try {
    const data = await bridge.get('/api/mcp');
    const items = data.items || [];
    el.mcpDot.classList.remove('ok', 'err');
    if (items.some((m) => m.Error && !m.Connected)) el.mcpDot.classList.add('err');
    else if (items.some((m) => m.Connected)) el.mcpDot.classList.add('ok');
  } catch (_) {}
}

export function bindSidebarEvents() {
  el.projectTree.addEventListener('click', async (e) => {
    const addBtn = e.target.closest('[data-new-ws]');
    if (addBtn) {
      e.stopPropagation();
      const ws = addBtn.dataset.newWs;
      store.expandedProjects.add(ws.toLowerCase());
      try {
        await bridge.post('/api/project/new', { workspace: ws });
        toast(t('toast.newChat'));
      } catch (err) { toast(err.message, 'err'); }
      return;
    }

    const delProjBtn = e.target.closest('[data-del-proj]');
    if (delProjBtn) {
      e.stopPropagation();
      const delWs = delProjBtn.dataset.delProj;
      try {
        const res = await bridge.post('/api/project/delete', { workspace: delWs });
        const trashId = res.deleted && res.deleted.id;
        store.expandedProjects.delete(delWs.toLowerCase());
        refreshProjects();
        refreshTrashCount();
        toast(t('toast.projDeleted', { days: res.retentionDays || 30 }), 'info', 6000, trashId ? {
          label: t('trash.undoBtn'),
          onClick: async () => {
            await bridge.post('/api/trash/restore', { kind: 'project', id: trashId });
            refreshProjects();
            refreshTrashCount();
            toast(t('trash.projRestored'));
          },
        } : null);
      } catch (err) { toast(err.message, 'err'); }
      return;
    }

    const delBtn = e.target.closest('[data-del-id]');
    if (delBtn) {
      e.stopPropagation();
      const delWs = delBtn.dataset.delWs;
      const delId = delBtn.dataset.delId;
      try {
        const res = await bridge.post('/api/sessions/delete', {
          workspace: delWs,
          id: delId,
        });
        refreshProjects();
        refreshTrashCount();
        toast(t('toast.chatDeleted', { days: res.retentionDays || 30 }), 'info', 6000, {
          label: t('trash.undoBtn'),
          onClick: async () => {
            await bridge.post('/api/trash/restore', { workspace: delWs, id: delId });
            refreshProjects();
            refreshTrashCount();
            toast(t('trash.restored'));
          },
        });
      } catch (err) { toast(err.message, 'err'); }
      return;
    }

    const sessItem = e.target.closest('.session-item');
    if (sessItem) {
      if (sessItem.classList.contains('current')) return;
      const ws = sessItem.dataset.ws;
      const id = sessItem.dataset.id;
      store.expandedProjects.add(ws.toLowerCase());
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
      if (open) store.expandedProjects.add(path);
      else store.expandedProjects.delete(path);
    }
  });
}
