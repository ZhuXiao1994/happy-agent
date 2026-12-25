/* happy · Markdown 核心引擎（marked + DOMPurify + KaTeX + 块级流式增量冻结） */
import { Marked } from '../../../vendor/marked.esm.js';
import DOMPurify from '../../../vendor/purify.es.mjs';
import { t } from '../../i18n.js';
import { esc, highlight } from './highlight.js';

const FOLD_LINE_THRESHOLD = 35;

const ALERT_META = {
  NOTE: { cls: 'note', icon: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="9"/><path d="M12 8h.01M11 12h1v4h1"/></svg>' },
  TIP: { cls: 'tip', icon: '<svg viewBox="0 0 24 24"><path d="M9 18h6M10 21h4M12 3a6 6 0 0 0-4 10.5c.8.8 1 1.5 1 2.5h6c0-1 .2-1.7 1-2.5A6 6 0 0 0 12 3z"/></svg>' },
  IMPORTANT: { cls: 'important', icon: '<svg viewBox="0 0 24 24"><path d="M12 3 3 8v8l9 5 9-5V8z"/><path d="M12 8v5M12 16h.01"/></svg>' },
  WARNING: { cls: 'warning', icon: '<svg viewBox="0 0 24 24"><path d="M10.3 3.9 1.8 18.4A2 2 0 0 0 3.5 21h17a2 2 0 0 0 1.7-2.6L13.7 3.9a2 2 0 0 0-3.4 0z"/><path d="M12 9v4M12 17h.01"/></svg>' },
  CAUTION: { cls: 'caution', icon: '<svg viewBox="0 0 24 24"><path d="M7.9 2h8.2L22 7.9v8.2L16.1 22H7.9L2 16.1V7.9z"/><path d="M12 8v4M12 16h.01"/></svg>' },
};

const ICON_COPY = '<svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>';
const ICON_WRAP = '<svg viewBox="0 0 24 24"><path d="M3 6h18M3 12h14a3 3 0 1 1 0 6h-4M15 16l-2 2 2 2M3 18h6"/></svg>';
const ICON_FOLD = '<svg viewBox="0 0 24 24"><path d="m7 15 5 5 5-5M7 9l5-5 5 5"/></svg>';

// ───────────── DOMPurify 安全策略（白名单硬隔离 + 外链强加固） ─────────────
let purifyHookInstalled = false;
function ensurePurifyHooks() {
  if (purifyHookInstalled) return;
  purifyHookInstalled = true;
  DOMPurify.addHook('afterSanitizeAttributes', (node) => {
    if (node.tagName === 'A') {
      const href = (node.getAttribute('href') || '').trim();
      if (!/^(https?:\/\/|mailto:|#)/i.test(href)) {
        node.removeAttribute('href');
      } else {
        node.setAttribute('target', '_blank');
        node.setAttribute('rel', 'noopener noreferrer');
      }
    }
    if (node.tagName === 'IMG') {
      const src = (node.getAttribute('src') || '').trim();
      if (!/^(https?:\/\/|\/|data:image\/(?:png|jpeg|jpg|webp|gif);base64,)/i.test(src)) {
        node.remove();
      }
    }
  });
}

const PURIFY_CFG = {
  USE_PROFILES: { html: true, mathMl: true, svg: true, svgFilters: false },
  ADD_TAGS: ['semantics', 'annotation', 'mrow', 'mi', 'mn', 'mo', 'msup', 'msub', 'msubsup', 'mfrac', 'msqrt', 'mroot', 'mtable', 'mtr', 'mtd', 'mtext', 'mspace', 'mpadded', 'mover', 'munder', 'munderover', 'mstyle', 'menclose'],
  ADD_ATTR: [
    'target', 'rel', 'class', 'style', 'title', 'aria-hidden', 'aria-label', 'role', 'loading', 'align',
    'data-cb-copy', 'data-cb-wrap', 'data-cb-fold', 'data-tbl-copy', 'data-lightbox', 'data-lines',
    'data-i18n', 'data-i18n-title', 'encoding', 'mathvariant', 'stretchy', 'fence', 'separator',
    'lspace', 'rspace', 'accent', 'columnalign', 'rowspacing', 'columnspacing', 'displaystyle',
    'scriptlevel', 'viewBox', 'd', 'x', 'y', 'width', 'height', 'rx', 'ry', 'cx', 'cy', 'r', 'fill', 'stroke',
  ],
  FORBID_TAGS: ['script', 'iframe', 'object', 'embed', 'form', 'input', 'textarea', 'select', 'meta', 'link', 'base', 'style'],
  FORBID_ATTR: ['onerror', 'onload', 'onclick', 'onmouseover', 'onfocus', 'onblur', 'srcdoc', 'formaction'],
};

function sanitizeHTML(html) {
  ensurePurifyHooks();
  return DOMPurify.sanitize(html, PURIFY_CFG);
}

// ───────────── 数学公式保护（先提取后渲染，彻底防止 _ 下划线被拆成 <em>） ─────────────
function protectMath(src) {
  const items = [];
  const push = (expr, display) => {
    const idx = items.length;
    items.push({ expr, display });
    return display ? `@@HPMATHB${idx}@@` : `@@HPMATHI${idx}@@`;
  };

  let out = '';
  let i = 0;
  const n = src.length;
  let inFence = false;
  let fenceChar = '';
  let fenceLen = 0;
  let atLineStart = true;

  while (i < n) {
    // 1) 跟踪围栏代码块（跳过其中全部 $）
    if (atLineStart) {
      let j = i;
      while (j < n && (src[j] === ' ' || src[j] === '\t')) j++;
      const ch = src[j];
      if (ch === '`' || ch === '~') {
        let k = j;
        while (k < n && src[k] === ch) k++;
        const len = k - j;
        if (!inFence && len >= 3) {
          inFence = true;
          fenceChar = ch;
          fenceLen = len;
        } else if (inFence && ch === fenceChar && len >= fenceLen) {
          let rest = k;
          while (rest < n && src[rest] !== '\n') rest++;
          if (/^\s*$/.test(src.slice(k, rest))) {
            inFence = false;
          }
        }
      }
    }

    if (inFence) {
      const ch = src[i];
      out += ch;
      atLineStart = ch === '\n';
      i++;
      continue;
    }

    // 2) 跳过行内代码反引号 `...`
    if (src[i] === '`') {
      let k = i;
      while (k < n && src[k] === '`') k++;
      const ticks = src.slice(i, k);
      const end = src.indexOf(ticks, k);
      if (end !== -1) {
        const seg = src.slice(i, end + ticks.length);
        out += seg;
        atLineStart = seg.endsWith('\n');
        i = end + ticks.length;
        continue;
      }
      out += ticks;
      atLineStart = false;
      i = k;
      continue;
    }

    // 3) 处理转义字符（保留 \$ 为字面量，不触发公式）
    if (src[i] === '\\' && i + 1 < n) {
      const nxt = src[i + 1];
      // 块级 \[ ... \]
      if (nxt === '[') {
        const end = src.indexOf('\\]', i + 2);
        if (end !== -1) {
          const expr = src.slice(i + 2, end).trim();
          if (expr) {
            out += push(expr, true);
            atLineStart = false;
            i = end + 2;
            continue;
          }
        }
      }
      // 行内 \( ... \)
      if (nxt === '(') {
        const end = src.indexOf('\\)', i + 2);
        if (end !== -1 && !src.slice(i + 2, end).includes('\n\n')) {
          const expr = src.slice(i + 2, end).trim();
          if (expr) {
            out += push(expr, false);
            atLineStart = false;
            i = end + 2;
            continue;
          }
        }
      }
      out += src[i] + nxt;
      atLineStart = false;
      i += 2;
      continue;
    }

    // 4) 块级 $$ ... $$
    if (src[i] === '$' && src[i + 1] === '$') {
      const end = findClosingDollars(src, i + 2, true);
      if (end !== -1) {
        const expr = src.slice(i + 2, end).trim();
        if (expr) {
          out += push(expr, true);
          atLineStart = false;
          i = end + 2;
          continue;
        }
      }
      out += '$$';
      atLineStart = false;
      i += 2;
      continue;
    }

    // 5) 行内 $ ... $（起始 $ 后非空白，结束 $ 前非空白且后不跟数字）
    if (src[i] === '$' && src[i + 1] !== '$' && src[i + 1] !== ' ' && src[i + 1] !== '\t' && src[i + 1] !== '\n') {
      const end = findClosingDollars(src, i + 1, false);
      if (end !== -1) {
        const expr = src.slice(i + 1, end);
        const after = src[end + 1] || '';
        if (expr && !/\s$/.test(expr) && !/^\d/.test(after)) {
          out += push(expr, false);
          atLineStart = false;
          i = end + 1;
          continue;
        }
      }
    }

    const ch = src[i];
    out += ch;
    atLineStart = ch === '\n';
    i++;
  }

  return { text: out, mathItems: items };
}

function findClosingDollars(src, start, isBlock) {
  const n = src.length;
  for (let i = start; i < n; i++) {
    if (src[i] === '\\') { i++; continue; }
    if (!isBlock && src[i] === '\n') return -1;
    if (isBlock && src[i] === '$' && src[i + 1] === '$') return i;
    if (!isBlock && src[i] === '$') return i;
  }
  return -1;
}

function renderKatexExpr(expr, displayMode) {
  if (window.katex && typeof window.katex.renderToString === 'function') {
    try {
      const html = window.katex.renderToString(expr, {
        displayMode,
        throwOnError: false,
        strict: 'ignore',
        trust: false,
        maxSize: 500,
        maxExpand: 1000,
      });
      return displayMode
        ? `<div class="md-math-block">${html}</div>`
        : `<span class="md-math-inline">${html}</span>`;
    } catch (_) {
      // 降级为源码展示
    }
  }
  return displayMode
    ? `<pre class="md-math-fallback"><code>$$${esc(expr)}$$</code></pre>`
    : `<code class="ic">$${esc(expr)}$</code>`;
}

function restoreMath(html, mathItems) {
  if (!mathItems.length) return html;
  return html
    .replace(/<p>\s*@@HPMATHB(\d+)@@\s*<\/p>/g, (_, idx) => renderKatexExpr(mathItems[+idx].expr, true))
    .replace(/@@HPMATH([BI])(\d+)@@/g, (_, kind, idx) => renderKatexExpr(mathItems[+idx].expr, kind === 'B'));
}

// ───────────── 代码块围栏元信息解析（如 go:cmd/happy/web_host.go） ─────────────
function parseFenceInfo(langRaw) {
  const raw = String(langRaw || '').trim();
  if (!raw) return { lang: '', file: '' };
  // 形态 1: go:cmd/happy/web_host.go
  const colon = raw.match(/^([\w+#.-]+):([^\s]+)(?:\s|$)/);
  if (colon) return { lang: colon[1], file: colon[2] };
  // 形态 2: go title="cmd/happy/web_host.go" 或 go filename=foo.go
  const parts = raw.split(/\s+/);
  const lang = parts[0] || '';
  const titleM = raw.match(/(?:title|file|filename)=(?:"([^"]+)"|'([^']+)'|(\S+))/i);
  const file = titleM ? (titleM[1] || titleM[2] || titleM[3] || '') : '';
  return { lang, file };
}

// ───────────── 自定义 Marked 实例 ─────────────
function createMarked() {
  const m = new Marked({ gfm: true, breaks: true });
  m.use({
    renderer: {
      code({ text, lang }) {
        const { lang: langName, file } = parseFenceInfo(lang);
        const displayLang = langName || 'text';
        const lines = text ? text.split('\n').length : 0;
        const foldable = lines > FOLD_LINE_THRESHOLD;
        const cpLabel = t('code.copy');
        const cpTip = t('code.copyTip');
        const wrapLabel = t('code.wrap');
        const wrapTip = t('code.wrapTip');
        const foldLabel = t('code.fold');
        const foldTip = t('code.foldTip');
        const isMermaid = langName.toLowerCase() === 'mermaid';

        const metaHtml = file
          ? `<span class="cb-lang">${esc(displayLang)}</span><span class="cb-file" title="${esc(file)}">${esc(file)}</span>`
          : `<span class="cb-lang">${esc(isMermaid ? 'mermaid' : displayLang)}</span>`;

        const foldBtn = foldable
          ? `<button type="button" class="cb-act" data-cb-fold="1" data-lines="${lines}" title="${esc(foldTip)}">${ICON_FOLD}<span>${esc(foldLabel)} (${lines})</span></button>`
          : '';

        return `<div class="codeblock${isMermaid ? ' is-mermaid' : ''}">` +
          `<div class="cb-head">` +
            `<div class="cb-meta">${metaHtml}</div>` +
            `<div class="cb-acts">` +
              `<button type="button" class="cb-act" data-cb-wrap="1" title="${esc(wrapTip)}">${ICON_WRAP}<span>${esc(wrapLabel)}</span></button>` +
              foldBtn +
              `<button type="button" class="cb-copy" data-cb-copy="1" data-i18n-title="code.copyTip" title="${esc(cpTip)}">${ICON_COPY}<span data-i18n="code.copy">${esc(cpLabel)}</span></button>` +
            `</div>` +
          `</div>` +
          `<pre><code>${highlight(text, langName)}</code></pre>` +
        `</div>`;
      },

      codespan({ text }) {
        return `<code class="ic">${esc(text)}</code>`;
      },

      checkbox({ checked }) {
        return `<span class="task${checked ? ' done' : ''}"></span>`;
      },

      listitem(token) {
        const inner = this.parser.parse(token.tokens);
        const cls = token.task ? ' class="task-item"' : '';
        return `<li${cls}>${inner}</li>`;
      },

      blockquote({ tokens }) {
        const inner = this.parser.parse(tokens);
        // 检测 GitHub Callout Alerts: > [!NOTE] / [!TIP] / [!IMPORTANT] / [!WARNING] / [!CAUTION]
        const alertM = inner.match(/^<p>\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?:<br\s*\/?>|\s+)([\s\S]*)$/i)
          || inner.match(/^<p>\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*<\/p>([\s\S]*)$/i);
        if (alertM) {
          const kind = alertM[1].toUpperCase();
          const meta = ALERT_META[kind];
          if (meta) {
            const rest = alertM[0].includes('</p>') && !alertM[2].trim().startsWith('<')
              ? `<p>${alertM[2]}</p>`
              : (alertM[0].startsWith('<p>') && !alertM[2].trim().startsWith('<p>') && alertM[2].includes('</p>')
                ? `<p>${alertM[2]}`
                : alertM[2]);
            const label = t('md.alert.' + meta.cls);
            return `<div class="md-alert md-alert-${meta.cls}">` +
              `<div class="md-alert-head">${meta.icon}<span>${esc(label)}</span></div>` +
              `<div class="md-alert-body">${rest}</div>` +
            `</div>`;
          }
        }
        return `<blockquote>${inner}</blockquote>`;
      },

      table(token) {
        let head = '';
        for (const cell of token.header) head += this.tablecell(cell);
        let body = '';
        for (const row of token.rows) {
          let rowHtml = '';
          for (const cell of row) rowHtml += this.tablecell(cell);
          body += `<tr>${rowHtml}</tr>`;
        }
        const cpLabel = t('md.copyTable');
        const cpTip = t('md.copyTableTip');
        return `<div class="table-wrap">` +
          `<div class="table-bar"><button type="button" class="tbl-copy" data-tbl-copy="1" title="${esc(cpTip)}">${ICON_COPY}<span>${esc(cpLabel)}</span></button></div>` +
          `<div class="table-scroll"><table><thead><tr>${head}</tr></thead>${body ? `<tbody>${body}</tbody>` : ''}</table></div>` +
        `</div>`;
      },

      tablecell(cell) {
        const content = this.parser.parseInline(cell.tokens);
        const tag = cell.header ? 'th' : 'td';
        const align = cell.align ? ` style="text-align:${esc(cell.align)}"` : '';
        return `<${tag}${align}>${content}</${tag}>`;
      },

      image({ href, title, text }) {
        const src = String(href || '').trim();
        if (!/^(https?:\/\/|\/|data:image\/(?:png|jpeg|jpg|webp|gif);base64,)/i.test(src)) {
          return esc(text || src);
        }
        const alt = esc(text || '');
        const tip = title ? ` title="${esc(title)}"` : '';
        const cap = text ? `<figcaption>${alt}</figcaption>` : '';
        return `<figure class="md-img-wrap"><img src="${esc(src)}" alt="${alt}"${tip} loading="lazy" data-lightbox="1">${cap}</figure>`;
      },

      link({ href, title, tokens }) {
        const inner = this.parser.parseInline(tokens);
        const u = String(href || '').trim();
        if (!/^(https?:\/\/|mailto:|#)/i.test(u)) {
          return inner;
        }
        const tip = title ? ` title="${esc(title)}"` : '';
        return `<a href="${esc(u)}"${tip} target="_blank" rel="noopener noreferrer">${inner}</a>`;
      },
    },
  });
  return m;
}

const markedInst = createMarked();

function renderTokensSafe(tokens, mathItems) {
  const rawHtml = markedInst.parser(tokens);
  const cleanHtml = sanitizeHTML(rawHtml);
  return restoreMath(cleanHtml, mathItems);
}

/**
 * 完整静态渲染（用于历史消息与一次性渲染）。
 */
export function render(src) {
  const norm = String(src || '').replace(/\r\n?/g, '\n');
  if (!norm) return '';
  const { text, mathItems } = protectMath(norm);
  const tokens = markedInst.lexer(text);
  return renderTokensSafe(tokens, mathItems);
}

/**
 * 块级流式增量渲染（O(1) 更新末尾活跃块，前置已闭合块 DOM 冻结零闪烁）。
 */
export function renderStreaming(container, src) {
  const norm = String(src || '').replace(/\r\n?/g, '\n');
  if (!norm) {
    container.innerHTML = '';
    container._mdBlocks = [];
    return;
  }

  const { text, mathItems } = protectMath(norm);
  const allTokens = markedInst.lexer(text);
  const links = allTokens.links || {};
  const visible = allTokens.filter((tk) => tk.type !== 'space' && tk.type !== 'def');

  if (!Array.isArray(container._mdBlocks)) {
    container.innerHTML = '';
    container._mdBlocks = [];
  }
  const cache = container._mdBlocks;

  // 若链接引用定义变化（文末新增了 [ref]: url），需要全量刷新一次
  const linksKey = Object.keys(links).sort().join('|');
  const linksChanged = container._mdLinksKey !== undefined && container._mdLinksKey !== linksKey;
  container._mdLinksKey = linksKey;

  for (let i = 0; i < visible.length; i++) {
    const tk = visible[i];
    const isLast = i === visible.length - 1;
    // 用 raw + mathRefs 生成块签名；已闭合的前置块签名一致则彻底跳过 DOM 操作
    const sig = tk.type + '\u0001' + tk.raw;
    const prev = cache[i];
    if (!linksChanged && !isLast && prev && prev.sig === sig && prev.el.parentNode === container) {
      continue;
    }
    if (!linksChanged && isLast && prev && prev.sig === sig && prev.el.parentNode === container) {
      continue;
    }

    const slice = [tk];
    slice.links = links;
    const html = renderTokensSafe(slice, mathItems);

    if (prev && prev.el.parentNode === container) {
      prev.el.innerHTML = html;
      prev.sig = sig;
    } else {
      const blk = document.createElement('div');
      blk.className = 'md-blk';
      blk.innerHTML = html;
      container.appendChild(blk);
      cache[i] = { sig, el: blk };
    }
  }

  // 清理多余尾块（例如两段合并成了一个块）
  while (cache.length > visible.length) {
    const removed = cache.pop();
    if (removed && removed.el && removed.el.parentNode === container) {
      removed.el.remove();
    }
  }
}

/**
 * 流式结束封口：补齐任何末尾引用定义或刚闭合语法，并清除增量缓存。
 */
export function sealStreaming(container, src) {
  renderStreaming(container, src);
  container.classList.remove('streaming');
  delete container._mdBlocks;
  delete container._mdLinksKey;
}

export { esc, highlight };
