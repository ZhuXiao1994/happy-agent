/* happy · 宿主通信桥（HTTP JSON + SSE 自动重连 + 未来 WebView2 适配点） */
import { t } from './state.js';

export const bridge = {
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
