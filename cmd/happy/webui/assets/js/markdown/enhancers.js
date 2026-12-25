/* happy · Markdown 交互增强器（代码块复制/换行/折叠、表格复制、安全图片灯箱） */
import { $, esc, t, copyText } from '../state.js';

function tableToMarkdown(tableEl, asTSV = false) {
  const rows = Array.from(tableEl.querySelectorAll('tr')).map((tr) =>
    Array.from(tr.querySelectorAll('th, td')).map((cell) =>
      cell.innerText.replace(/\r?\n/g, ' ').trim()
    )
  );
  if (!rows.length) return '';
  if (asTSV) {
    return rows.map((r) => r.join('\t')).join('\n');
  }
  const cols = Math.max(...rows.map((r) => r.length));
  const pad = (r) => {
    const out = r.slice();
    while (out.length < cols) out.push('');
    return out.map((c) => c.replace(/\|/g, '\\|'));
  };
  const header = pad(rows[0]);
  const lines = [
    '| ' + header.join(' | ') + ' |',
    '| ' + header.map(() => '---').join(' | ') + ' |',
  ];
  for (let i = 1; i < rows.length; i++) {
    lines.push('| ' + pad(rows[i]).join(' | ') + ' |');
  }
  return lines.join('\n');
}

export function openImageLightbox(src, alt = '') {
  if (!src) return;
  const old = document.getElementById('md-lightbox');
  if (old) old.remove();

  const mask = document.createElement('div');
  mask.id = 'md-lightbox';
  mask.className = 'md-lightbox';
  mask.setAttribute('role', 'dialog');
  mask.setAttribute('aria-modal', 'true');
  mask.innerHTML = `
    <div class="md-lb-inner">
      <img src="${esc(src)}" alt="${esc(alt)}">
      ${alt ? `<div class="md-lb-cap">${esc(alt)}</div>` : ''}
      <button type="button" class="md-lb-close" title="${esc(t('common.close'))}">✕</button>
    </div>`;

  const close = () => {
    document.removeEventListener('keydown', onKey);
    mask.remove();
  };
  const onKey = (e) => {
    if (e.key === 'Escape') {
      e.stopPropagation();
      close();
    }
  };
  mask.addEventListener('click', (e) => {
    if (e.target === mask || e.target.closest('.md-lb-close')) close();
  });
  document.addEventListener('keydown', onKey);
  document.body.appendChild(mask);
}

/**
 * 在消息流容器上以单一事件委托绑定所有 Markdown 富交互，流式刷新时零重绑开销。
 */
export function bindMarkdownEnhancers(root) {
  if (!root || root.dataset.mdEnhanced === '1') return;
  root.dataset.mdEnhanced = '1';

  root.addEventListener('click', (e) => {
    // 1) 代码块复制
    const cbCopy = e.target.closest('[data-cb-copy]');
    if (cbCopy) {
      const box = cbCopy.closest('.codeblock');
      const codeEl = box && $('pre code', box);
      if (codeEl) copyText(codeEl.textContent, cbCopy, t('turn.copied'));
      return;
    }

    // 2) 代码块自动换行切换
    const cbWrap = e.target.closest('[data-cb-wrap]');
    if (cbWrap) {
      const box = cbWrap.closest('.codeblock');
      if (box) {
        const wrapped = box.classList.toggle('wrap');
        cbWrap.classList.toggle('active', wrapped);
      }
      return;
    }

    // 3) 超长代码块折叠 / 展开
    const cbFold = e.target.closest('[data-cb-fold]');
    if (cbFold) {
      const box = cbFold.closest('.codeblock');
      if (box) {
        const collapsed = box.classList.toggle('collapsed');
        cbFold.classList.toggle('active', collapsed);
        const lines = cbFold.dataset.lines || '';
        const span = $('span', cbFold);
        if (span) {
          span.textContent = (collapsed ? t('code.expand') : t('code.fold')) + (lines ? ` (${lines})` : '');
        }
      }
      return;
    }

    // 4) 表格复制（默认 Markdown，按住 Shift 复制 TSV）
    const tblCopy = e.target.closest('[data-tbl-copy]');
    if (tblCopy) {
      const wrap = tblCopy.closest('.table-wrap');
      const table = wrap && $('table', wrap);
      if (table) {
        const text = tableToMarkdown(table, e.shiftKey);
        copyText(text, tblCopy, t('turn.copied'));
      }
      return;
    }

    // 5) 安全图片灯箱
    const img = e.target.closest('img[data-lightbox]');
    if (img && img.src) {
      openImageLightbox(img.src, img.alt || '');
    }
  });
}
