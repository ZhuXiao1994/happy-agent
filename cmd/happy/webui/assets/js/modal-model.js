/* happy · 模型与供应商切换弹窗（纯读缓存、点供应商原地预览、跨供应商切换） */
import { $, $$, esc, ICONS, store, t, toast } from './state.js';
import { bridge } from './bridge.js';
import { mountModal, closeModal } from './modals.js';

export async function openModelModal() {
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
    let selectedProv = store.appState.provider || '';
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
      const provLabel = prov ? prov.name : store.appState.provider;
      const cached = prov && Array.isArray(prov.models) ? prov.models : [];
      const models = [];
      const seen = new Set();
      const pushM = (m) => { if (m && !seen.has(m)) { seen.add(m); models.push(m); } };
      if (prov && prov.current && store.appState.model) pushM(store.appState.model);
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
          const isCurModel = (!prov || prov.current) && m === store.appState.model;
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
            if (store.activeModalKind === 'model') render();
          }
        };
      }

      $$('[data-model]', body).forEach((elM) => {
        elM.onclick = async () => {
          const targetModel = elM.dataset.model;
          const targetProv = prov ? prov.name : '';
          try {
            await bridge.post('/api/model', { provider: targetProv, model: targetModel });
            toast(targetProv && targetProv !== store.appState.provider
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
