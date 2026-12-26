/* happy · Web 前端启动入口（原生 ES Modules，零构建链） */
import {
  $$, I18N, THEMES, store, el, t,
  toast, applyTheme, setSidebarCollapsed, closeAllPopMenus,
} from './state.js';
import { bridge } from './bridge.js';
import { initNotifyListeners } from './notify.js';
import { bindMarkdownEnhancers } from './markdown/enhancers.js';
import { closeModal, sendApproval, openWorkspaceModal, openChangesModal, openHelpModal } from './modals.js';
import { openModelModal } from './modal-model.js';
import { openSettingsModal } from './modal-settings.js';
import { openTrashModal } from './modal-trash.js';
import { refreshProjects, refreshTrashCount, refreshMcpDot, bindSidebarEvents } from './sidebar.js';
import { applyState, applyLangUI, isNearBottom, maybeScroll, handleEvent } from './stream.js';
import {
  COMMANDS, startNewConversation,
  runSlashCommand, triggerExport, autoGrowInput, bindComposerEvents,
} from './composer.js';

function openSettings(tab = 'providers') {
  openSettingsModal(tab, { applyLangUI, refreshMcpDot });
}

function bindGlobalEvents() {
  el.btnCollapse.onclick = () => setSidebarCollapsed(true);
  el.btnSidebar.onclick = () => setSidebarCollapsed(!document.body.classList.contains('sidebar-collapsed'));
  el.btnHelp.onclick = () => openHelpModal(COMMANDS);
  el.btnOpenProj.onclick = () => openWorkspaceModal(refreshProjects);
  el.crumbWs.onclick = () => openWorkspaceModal(refreshProjects);
  el.btnNew.onclick = () => startNewConversation().catch((e) => toast(e.message, 'err'));
  el.btnRefreshProjects.onclick = refreshProjects;
  el.btnSettings.onclick = () => openSettings('providers');
  el.btnMcp.onclick = () => openSettings('mcp');
  el.btnChanges.onclick = openChangesModal;
  if (el.btnTrash) el.btnTrash.onclick = () => openTrashModal(refreshProjects);
  el.modelChip.onclick = openModelModal;
  if (el.cachePill) el.cachePill.onclick = () => openSettings('roles');
  if (el.costPill) el.costPill.onclick = () => openSettings('roles');
  el.ctxRing.onclick = () => runSlashCommand('/compact').catch((e) => toast(e.message, 'err'));
  el.btnExport.onclick = triggerExport;
  el.boundaryBtn.onclick = (e) => {
    e.stopPropagation();
    const willOpen = el.permMenu.classList.contains('hidden');
    closeAllPopMenus();
    if (willOpen) el.permMenu.classList.remove('hidden');
  };

  $$('button[data-theme-opt]', el.themeSwitch).forEach((b) => {
    b.onclick = () => applyTheme(b.dataset.themeOpt);
  });

  // Markdown 交互增强（代码块复制/换行/折叠、表格复制、安全图片灯箱）
  bindMarkdownEnhancers(el.stream);

  // 滚动跟随
  el.scroller.addEventListener('scroll', () => {
    store.autoScroll = isNearBottom();
    if (store.autoScroll) el.jumpBottom.classList.add('hidden');
  }, { passive: true });
  el.jumpBottom.onclick = () => { store.autoScroll = true; maybeScroll(true); };

  bindSidebarEvents();
  bindComposerEvents();

  window.addEventListener('keydown', (e) => {
    if (e.isComposing || e.keyCode === 229) return;
    if (store.activeModalKind === 'approval' && store.approvals.length) {
      const tag = (document.activeElement && document.activeElement.tagName) || '';
      if (tag !== 'INPUT' && tag !== 'TEXTAREA') {
        const k = e.key.toLowerCase();
        const map = { y: 'yes', n: 'no', a: 'always', s: 'stop' };
        if (map[k]) { e.preventDefault(); sendApproval(store.approvals[0].id, map[k]); return; }
      }
    }
    if (e.key === 'Escape') {
      if (!el.thinkMenu.classList.contains('hidden') || !el.permMenu.classList.contains('hidden') || (el.loopMenu && !el.loopMenu.classList.contains('hidden'))) {
        closeAllPopMenus();
        return;
      }
      if (store.activeModalKind && store.activeModalKind !== 'approval') { closeModal(); return; }
      if (store.appState.running) { bridge.post('/api/cancel').catch(() => {}); return; }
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
      openSettings('providers');
    } else if (e.key === '?' && document.activeElement !== el.input && !store.activeModalKind) {
      openHelpModal(COMMANDS);
    }
  });
}

async function boot() {
  initNotifyListeners();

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

  bindGlobalEvents();
  autoGrowInput();

  try {
    const st = await bridge.get('/api/state');
    applyState(st);
  } catch (e) {
    toast(t('toast.initFailed', { msg: e.message }), 'err');
  }

  refreshProjects();
  refreshTrashCount();
  refreshMcpDot();

  bridge.connect(handleEvent, (online) => {
    el.connBanner.classList.toggle('hidden', online);
    if (online) {
      bridge.get('/api/state').then(applyState).catch(() => {});
      refreshProjects();
      refreshTrashCount();
    }
  });

  el.input.focus();
}

boot();
