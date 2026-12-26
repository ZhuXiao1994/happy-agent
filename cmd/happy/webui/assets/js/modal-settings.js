/* happy · 设置中心弹窗（供应商 CRUD + 费率 / 角色路由与用量账本 / MCP 服务 / 外观与通知） */
import { $, $$, esc, ICONS, I18N, store, t, toast, formatNum, formatUSD, applyTheme } from './state.js';
import { bridge } from './bridge.js';
import { browserNotifyPerm, reportWebNotifyReady, notifyBrowser } from './notify.js';
import { mountModal } from './modals.js';

export async function openSettingsModal(initialTab = 'providers', { applyLangUI, refreshMcpDot } = {}) {
  let curTab = initialTab || 'providers';
  let usageScope = 'session'; // session | today | month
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
        <button data-tab="roles">${esc(t('set.tabRoles'))}</button>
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
        const map = { providers: 'set.tabProviders', roles: 'set.tabRoles', mcp: 'set.tabMcp', prefs: 'set.tabAppearance' };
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
      if (store.activeModalKind !== 'settings' || curTab !== 'providers') return;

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
            <div class="form-grid-3">
              <div class="field">
                <label>${esc(t('set.fPriceIn'))}</label>
                <input name="priceInPerM" type="number" min="0" step="0.001" value="${p.priceInPerM > 0 ? p.priceInPerM : ''}" placeholder="${esc(t('set.fPricePh'))}">
              </div>
              <div class="field">
                <label>${esc(t('set.fPriceOut'))}</label>
                <input name="priceOutPerM" type="number" min="0" step="0.001" value="${p.priceOutPerM > 0 ? p.priceOutPerM : ''}" placeholder="${esc(t('set.fPricePh'))}">
              </div>
              <div class="field">
                <label>${esc(t('set.fPriceCache'))}</label>
                <input name="priceCacheReadPerM" type="number" min="0" step="0.001" value="${p.priceCacheReadPerM > 0 ? p.priceCacheReadPerM : ''}" placeholder="${esc(t('set.fPricePh'))}">
              </div>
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
          if (p.priceInPerM > 0 || p.priceOutPerM > 0) {
            const pTip = t('set.tagPriceCacheTip', {
              in: p.priceInPerM || 0,
              out: p.priceOutPerM || 0,
              cache: p.priceCacheReadPerM || p.priceInPerM || 0,
            });
            tags.push(`<span class="pick-tag muted" title="${esc(pTip)}">${esc(t('set.tagPrice', { in: p.priceInPerM || 0, out: p.priceOutPerM || 0 }))}</span>`);
          }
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
            priceInPerM: parseFloat(form.elements.priceInPerM.value) || 0,
            priceOutPerM: parseFloat(form.elements.priceOutPerM.value) || 0,
            priceCacheReadPerM: parseFloat(form.elements.priceCacheReadPerM.value) || 0,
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

    const renderRoles = async () => {
      body.innerHTML = `<div class="modal-empty">${esc(t('roles.loading'))}</div>`;
      let rolesData = {};
      let providers = [];
      let usage = null;
      try {
        const [rRes, pRes, uRes] = await Promise.all([
          bridge.get('/api/roles'),
          bridge.get('/api/providers'),
          bridge.get('/api/usage?scope=' + encodeURIComponent(usageScope)),
        ]);
        rolesData = (rRes && rRes.roles) || {};
        providers = (pRes && pRes.items) || [];
        usage = uRes || null;
      } catch (e) {
        body.innerHTML = `<div class="modal-empty">${esc(e.message)}</div>`;
        return;
      }
      if (store.activeModalKind !== 'settings' || curTab !== 'roles') return;

      const provMap = new Map();
      for (const p of providers) provMap.set(p.name, p);
      const roleKeys = ['explore', 'summarizer', 'judge'];
      const thinkOpts = [
        { v: '', l: t('roles.defaultThink') },
        { v: 'off', l: 'off' },
        { v: 'low', l: 'low' },
        { v: 'medium', l: 'medium' },
        { v: 'high', l: 'high' },
        { v: 'max', l: 'max' },
      ];

      const modelsForProv = (provName) => {
        const p = provMap.get(provName) || providers.find((x) => x.current) || null;
        if (!p) return [];
        const set = new Set();
        if (p.model) set.add(p.model);
        if (Array.isArray(p.models)) p.models.forEach((m) => set.add(m));
        return Array.from(set);
      };

      let html = `<div class="pref-section-title" style="margin-top:0">${esc(t('roles.secTitle'))}</div>
        <div class="set-bar"><p>${t('roles.hint')}</p></div>`;

      html += roleKeys.map((rk) => {
        const rc = rolesData[rk] || { provider: '', model: '', thinking: '' };
        const configured = !!(rc.provider || rc.model || rc.thinking);
        const dlId = 'role-models-' + rk;
        const mList = modelsForProv(rc.provider);
        const provOptions = [`<option value="">${esc(t('roles.followMain'))}</option>`]
          .concat(providers.map((p) =>
            `<option value="${esc(p.name)}"${rc.provider === p.name ? ' selected' : ''}>${esc(p.name)}${p.model ? ' · ' + esc(p.model) : ''}</option>`
          )).join('');
        const thOptions = thinkOpts.map((o) =>
          `<option value="${esc(o.v)}"${(rc.thinking || '') === o.v ? ' selected' : ''}>${esc(o.l)}</option>`
        ).join('');
        return `<form class="role-card${configured ? ' configured' : ''}" data-role-form="${rk}" autocomplete="off">
          <div class="role-head">
            <div class="role-title">
              <strong>${esc(t('roles.' + rk + '.title'))}</strong>
              <small>${esc(t('roles.' + rk + '.desc'))}</small>
            </div>
            <span class="pick-tag${configured ? '' : ' muted'}">${esc(t(configured ? 'roles.tagCustom' : 'roles.tagMain'))}</span>
          </div>
          <div class="role-grid">
            <div class="field">
              <label>${esc(t('roles.provider'))}</label>
              <select name="provider">${provOptions}</select>
            </div>
            <div class="field">
              <label>${esc(t('roles.model'))}</label>
              <input name="model" list="${dlId}" value="${esc(rc.model || '')}" placeholder="${esc(t('roles.modelPh'))}">
              <datalist id="${dlId}">${mList.slice(0, 60).map((m) => `<option value="${esc(m)}"></option>`).join('')}</datalist>
            </div>
            <div class="field">
              <label>${esc(t('roles.thinking'))}</label>
              <select name="thinking">${thOptions}</select>
            </div>
          </div>
          <div class="role-foot">
            ${configured ? `<button type="button" class="btn sm" data-role-reset="${rk}">${esc(t('roles.reset'))}</button>` : ''}
            <button type="submit" class="btn primary sm">${esc(t('roles.save'))}</button>
          </div>
        </form>`;
      }).join('');

      // UsageLedger section (session / today / month)
      const calls = usage ? Number(usage.calls) || 0 : 0;
      const sessionsCnt = usage ? Number(usage.sessions_count) || 0 : 0;
      const inTok = usage ? Number(usage.input_tokens) || 0 : 0;
      const outTok = usage ? Number(usage.output_tokens) || 0 : 0;
      const cacheTok = usage ? Number(usage.cache_read_tokens) || 0 : 0;
      const actualCost = usage ? Number(usage.actual_cost_usd) || 0 : 0;
      const unkCost = usage ? Number(usage.unknown_cost_calls) || 0 : 0;
      const infraErr = usage ? Number(usage.infra_errors) || 0 : 0;
      const modelErr = usage ? Number(usage.model_failures) || 0 : 0;
      const costMain = (calls > 0 && unkCost === calls) ? t('usage.costUnknown') : formatUSD(actualCost);
      const costSub = unkCost > 0 && unkCost < calls ? t('usage.costPartial', { n: unkCost }) : '';
      const scopeHint = usageScope === 'session'
        ? t('usage.scopeHintSession')
        : t('usage.scopeHintMulti', { n: sessionsCnt });
      const emptyMsg = t('usage.empty.' + usageScope);

      const cachePct = inTok > 0 ? Math.min(100, Math.round((cacheTok / inTok) * 100)) : -1;
      const cacheSub = inTok > 0
        ? (cacheTok > 0 ? t('usage.cachePct', { pct: cachePct, n: formatNum(cacheTok) }) : t('usage.cacheZero'))
        : '';
      html += `<div class="set-bar" style="margin-top:8px">
        <div class="pref-section-title" style="margin:0">${esc(t('usage.secTitle'))}</div>
        <div class="pref-controls">
          <div class="mode-seg" data-usage-scope>
            <button type="button" data-scope="session" class="${usageScope === 'session' ? 'active' : ''}">${esc(t('usage.scope.session'))}</button>
            <button type="button" data-scope="today" class="${usageScope === 'today' ? 'active' : ''}">${esc(t('usage.scope.today'))}</button>
            <button type="button" data-scope="month" class="${usageScope === 'month' ? 'active' : ''}">${esc(t('usage.scope.month'))}</button>
          </div>
          <button type="button" class="btn sm" id="btn-usage-refresh">${esc(t('usage.refresh'))}</button>
        </div>
      </div>
      <div class="set-bar"><p>${esc(scopeHint)}</p></div>
      <div class="usage-kpis">
        <div class="usage-kpi"><span>${esc(t('usage.calls'))}</span><strong>${calls}</strong></div>
        <div class="usage-kpi"><span>${esc(t('usage.tokens'))}</span><strong>${formatNum(inTok)} / ${formatNum(outTok)}</strong>${cacheSub ? `<small>${esc(cacheSub)}</small>` : ''}</div>
        <div class="usage-kpi"><span>${esc(t('usage.cost'))}</span><strong>${esc(costMain)}</strong>${costSub ? `<small>${esc(costSub)}</small>` : ''}</div>
        <div class="usage-kpi"><span>${esc(t('usage.errors'))}</span><strong>${infraErr + modelErr}</strong><small>${esc(t('usage.errorsSub', { infra: infraErr, model: modelErr }))}</small></div>
      </div>`;

      const stages = ['main', 'explore', 'summarizer', 'judge'];
      const byStage = (usage && usage.by_stage) || {};
      const rows = stages.filter((st) => byStage[st] && byStage[st].calls > 0).map((st) => {
        const s = byStage[st];
        const stCost = (s.unknown_cost_calls >= s.calls && !s.actual_cost_usd)
          ? t('usage.costUnknown')
          : formatUSD(s.actual_cost_usd || 0) + (s.unknown_cost_calls > 0 ? '+' : '');
        const stCachePct = (s.cache_read_tokens > 0 && s.input_tokens > 0)
          ? Math.min(100, Math.round((s.cache_read_tokens / s.input_tokens) * 100))
          : 0;
        const tokStr = `${formatNum(s.input_tokens || 0)} / ${formatNum(s.output_tokens || 0)}` +
          (s.cache_read_tokens > 0
            ? (s.input_tokens > 0
              ? ` (${stCachePct}% · ${formatNum(s.cache_read_tokens)})`
              : ` (${formatNum(s.cache_read_tokens)})`)
            : '');
        return `<tr>
          <td>${esc(t('usage.stage.' + st))}</td>
          <td class="num">${s.calls}</td>
          <td class="num">${esc(tokStr)}</td>
          <td class="num">${esc(stCost)}</td>
          <td class="num">${(s.infra_errors || 0)}/${(s.model_failures || 0)}</td>
        </tr>`;
      }).join('');

      if (rows) {
        html += `<table class="usage-table">
          <thead><tr>
            <th>${esc(t('usage.colStage'))}</th>
            <th class="num">${esc(t('usage.colCalls'))}</th>
            <th class="num">${esc(t('usage.colTokens'))}</th>
            <th class="num">${esc(t('usage.colCost'))}</th>
            <th class="num">${esc(t('usage.colErrors'))}</th>
          </tr></thead>
          <tbody>${rows}</tbody>
        </table>`;
      } else {
        html += `<div class="modal-empty" style="padding:14px">${esc(emptyMsg)}</div>`;
      }

      body.innerHTML = html;

      $$('[data-usage-scope] button', body).forEach((b) => {
        b.onclick = () => {
          const next = b.dataset.scope || 'session';
          if (next === usageScope) return;
          usageScope = next;
          renderRoles();
        };
      });
      const refBtn = $('#btn-usage-refresh', body);
      if (refBtn) refBtn.onclick = () => renderRoles();

      $$('[data-role-form]', body).forEach((form) => {
        const rk = form.dataset.roleForm;
        const provSel = form.elements.provider;
        const dl = $('#role-models-' + rk, form);
        if (provSel && dl) {
          provSel.onchange = () => {
            const list = modelsForProv(provSel.value);
            dl.innerHTML = list.slice(0, 60).map((m) => `<option value="${esc(m)}"></option>`).join('');
          };
        }
        form.onsubmit = async (e) => {
          e.preventDefault();
          try {
            await bridge.post('/api/roles', {
              role: rk,
              provider: form.elements.provider.value.trim(),
              model: form.elements.model.value.trim(),
              thinking: form.elements.thinking.value.trim(),
            });
            toast(t('roles.savedToast', { role: rk }));
            renderRoles();
          } catch (err) {
            toast(err.message, 'err');
          }
        };
      });

      $$('[data-role-reset]', body).forEach((btn) => {
        btn.onclick = async () => {
          const rk = btn.dataset.roleReset;
          try {
            await bridge.post('/api/roles', { role: rk, provider: '', model: '', thinking: '' });
            toast(t('roles.resetToast', { role: rk }));
            renderRoles();
          } catch (err) {
            toast(err.message, 'err');
          }
        };
      });
    };

    const renderMcp = async () => {
      body.innerHTML = `<div class="modal-empty">${esc(t('mcp.loading'))}</div>`;
      const draw = (items) => {
        if (store.activeModalKind !== 'settings' || curTab !== 'mcp') return;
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
              if (refreshMcpDot) refreshMcpDot();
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
      const nc = Object.assign(
        { enabled: true, minSeconds: 10, onDone: true, onApproval: true, onError: true, sound: true, channel: 'auto' },
        store.appState.notify || {},
      );
      const perm = browserNotifyPerm();
      const permTagCls = perm === 'granted' ? '' : perm === 'denied' ? 'bad' : 'muted';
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
        </div>

        <div class="pref-section-title">${esc(t('notify.secTitle'))}</div>
        <div class="pref-row">
          <div><strong>${esc(t('notify.enabled'))}</strong><small>${esc(t('notify.enabledDesc'))}</small></div>
          <label class="pref-switch"><input type="checkbox" data-nf="enabled" ${nc.enabled ? 'checked' : ''} /></label>
        </div>
        <div class="pref-row">
          <div><strong>${esc(t('notify.minSec'))}</strong><small>${esc(t('notify.minSecDesc'))}</small></div>
          <input class="pref-num" type="number" min="0" max="3600" step="1" data-nf="minSeconds" value="${Number(nc.minSeconds) || 0}" />
        </div>
        <div class="pref-row">
          <div><strong>${esc(t('notify.events'))}</strong><small>${esc(t('notify.eventsDesc'))}</small></div>
          <div class="pref-controls">
            <label class="pref-check"><input type="checkbox" data-nf="onDone" ${nc.onDone ? 'checked' : ''} />${esc(t('notify.onDone'))}</label>
            <label class="pref-check"><input type="checkbox" data-nf="onApproval" ${nc.onApproval ? 'checked' : ''} />${esc(t('notify.onApproval'))}</label>
            <label class="pref-check"><input type="checkbox" data-nf="onError" ${nc.onError ? 'checked' : ''} />${esc(t('notify.onError'))}</label>
          </div>
        </div>
        <div class="pref-row">
          <div><strong>${esc(t('notify.sound'))}</strong><small>${esc(t('notify.soundDesc'))}</small></div>
          <label class="pref-switch"><input type="checkbox" data-nf="sound" ${nc.sound ? 'checked' : ''} /></label>
        </div>
        <div class="pref-row">
          <div><strong>${esc(t('notify.channel'))}</strong><small>${esc(t('notify.channelDesc'))}</small></div>
          <select class="pref-select" data-nf="channel">
            <option value="auto" ${nc.channel === 'auto' ? 'selected' : ''}>${esc(t('notify.ch.auto'))}</option>
            <option value="os" ${nc.channel === 'os' ? 'selected' : ''}>${esc(t('notify.ch.os'))}</option>
            <option value="flash" ${nc.channel === 'flash' ? 'selected' : ''}>${esc(t('notify.ch.flash'))}</option>
            <option value="web" ${nc.channel === 'web' ? 'selected' : ''}>${esc(t('notify.ch.web'))}</option>
            <option value="off" ${nc.channel === 'off' ? 'selected' : ''}>${esc(t('notify.ch.off'))}</option>
          </select>
        </div>
        <div class="pref-row">
          <div><strong>${esc(t('notify.browserPerm'))}</strong><small>${esc(t('notify.browserPermDesc'))}</small></div>
          <div class="pref-controls">
            <span class="pick-tag ${permTagCls}">${esc(t('notify.perm.' + perm))}</span>
            ${perm === 'default' ? `<button class="btn" data-nf-grant>${esc(t('notify.grantBtn'))}</button>` : ''}
          </div>
        </div>
        <div class="pref-actions">
          <button class="btn" data-nf-test>${esc(t('notify.testBtn'))}</button>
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
            if (applyLangUI) applyLangUI(next);
            syncShellLabels();
            renderPrefs();
            toast(t('pref.langSwitched'));
          } catch (e) { toast(e.message, 'err'); }
        };
      });

      const saveNotify = async () => {
        const next = {
          enabled: $('[data-nf="enabled"]', body).checked,
          minSeconds: Math.max(0, Math.min(3600, parseInt($('[data-nf="minSeconds"]', body).value, 10) || 0)),
          onDone: $('[data-nf="onDone"]', body).checked,
          onApproval: $('[data-nf="onApproval"]', body).checked,
          onError: $('[data-nf="onError"]', body).checked,
          sound: $('[data-nf="sound"]', body).checked,
          channel: $('[data-nf="channel"]', body).value || 'auto',
        };
        try {
          const r = await bridge.post('/api/notify', next);
          store.appState.notify = r.notify || next;
          toast(t('notify.saved'));
        } catch (e) {
          toast(e.message, 'err');
          renderPrefs();
        }
      };
      $$('[data-nf]', body).forEach((nfEl) => { nfEl.onchange = saveNotify; });

      const grantBtn = $('[data-nf-grant]', body);
      if (grantBtn) {
        grantBtn.onclick = async () => {
          try {
            const res = await window.Notification.requestPermission();
            reportWebNotifyReady();
            toast(t(res === 'granted' ? 'notify.permGrantedToast' : 'notify.permDeniedToast'));
          } catch (_) {
            toast(t('notify.permDeniedToast'));
          }
          renderPrefs();
        };
      }

      const testBtn = $('[data-nf-test]', body);
      if (testBtn) {
        testBtn.onclick = async () => {
          testBtn.disabled = true;
          testBtn.textContent = t('notify.testing');
          try {
            const webFired = notifyBrowser('test', t('notify.testTitle'), t('notify.testBody'), 0, true);
            const r = await bridge.post('/api/notify/test', {});
            if (r.ok) {
              const ch = webFired ? `${r.channel} + browser` : (r.channel || 'os');
              toast(t('notify.testOk', { ch }));
            } else if (webFired) {
              toast(t('notify.testOk', { ch: 'browser' }));
            } else {
              toast(t('notify.testFail', { msg: r.error || 'unknown' }), 'err');
            }
          } catch (e) {
            toast(t('notify.testFail', { msg: e.message }), 'err');
          } finally {
            testBtn.disabled = false;
            testBtn.textContent = t('notify.testBtn');
          }
        };
      }
    };

    const loadTab = () => {
      syncShellLabels();
      confirmDelName = '';
      if (curTab === 'providers') renderProviders();
      else if (curTab === 'roles') renderRoles();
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
