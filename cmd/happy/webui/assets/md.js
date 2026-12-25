/* happy · 轻量 Markdown 渲染 + 代码高亮（零依赖，离线可用）
 * 支持：标题 / 段落 / 粗斜体删除线 / 行内代码 / 代码块（含未闭合的流式代码块）/ 引用 /
 *       有序无序列表（含嵌套）/ 任务列表 / 表格 / 分割线 / 链接 / 自动链接。
 * 所有文本先转义再拼 HTML，链接只放行 http(s)/mailto。
 */
(function () {
  'use strict';

  const esc = (s) => s.replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  // ───────────── 代码高亮 ─────────────
  const KW = {
    go: 'break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var nil true false iota string int int64 int32 uint byte rune error bool float64 any make new len cap append panic recover',
    js: 'async await break case catch class const continue debugger default delete do else export extends finally for from function if import in instanceof let new of return static super switch this throw try typeof var void while with yield null undefined true false interface type enum implements readonly',
    py: 'and as assert async await break class continue def del elif else except finally for from global if import in is lambda nonlocal not or pass raise return try while with yield None True False self',
    rust: 'as async await break const continue crate else enum extern false fn for if impl in let loop match mod move mut pub ref return self Self static struct super trait true type unsafe use where while Some None Ok Err',
    sh: 'if then else elif fi for while do done case esac in function return local export echo exit set unset cd',
    ps: 'begin break catch class continue data do dynamicparam else elseif end exit filter finally for foreach from function if in param process return switch throw trap try until using var while $true $false $null',
    c: 'auto break case char const continue default do double else enum extern float for goto if inline int long register return short signed sizeof static struct switch typedef union unsigned void volatile while class public private protected virtual template typename namespace using new delete this true false nullptr bool',
    sql: 'select from where insert into values update set delete create table drop alter add join left right inner outer on group by order having limit offset as and or not null is in like distinct union all primary key index',
    java: 'abstract boolean break byte case catch char class const continue default do double else enum extends final finally float for if implements import instanceof int interface long native new package private protected public return short static super switch synchronized this throw throws try void volatile while true false null var val fun when object',
  };
  const ALIAS = {
    golang: 'go', javascript: 'js', jsx: 'js', ts: 'js', tsx: 'js', typescript: 'js', json: 'js', mjs: 'js', vue: 'js',
    python: 'py', rs: 'rust', bash: 'sh', shell: 'sh', zsh: 'sh', console: 'sh', powershell: 'ps', pwsh: 'ps', ps1: 'ps',
    cpp: 'c', 'c++': 'c', h: 'c', hpp: 'c', cs: 'c', csharp: 'c', kotlin: 'java', kt: 'java', swift: 'java', scala: 'java',
    toml: 'sh', yaml: 'sh', yml: 'sh', ini: 'sh', dockerfile: 'sh', makefile: 'sh', mysql: 'sql', postgres: 'sql',
  };
  const kwCache = {};
  function kwSet(lang) {
    if (!kwCache[lang]) kwCache[lang] = new Set((KW[lang] || '').split(' '));
    return kwCache[lang];
  }
  const HASH_COMMENT = new Set(['py', 'sh', 'ps']);

  function highlight(code, langRaw) {
    let lang = (langRaw || '').toLowerCase().trim();
    if (lang === 'diff' || lang === 'patch' || (!lang && /^(@@|\+\+\+|---) /m.test(code) && /^[+-]/m.test(code))) return highlightDiff(code);
    lang = ALIAS[lang] || lang;
    if (!KW[lang]) {
      if (!lang || lang === 'text' || lang === 'txt' || lang === 'plain' || lang === 'md' || lang === 'markdown') return esc(code);
      lang = 'js';
    }
    if (code.length > 120000) return esc(code);
    const kws = kwSet(lang);
    const comment = HASH_COMMENT.has(lang)
      ? (lang === 'ps' ? '<#[\\s\\S]*?#>|#[^\\n]*' : '#[^\\n]*')
      : lang === 'sql' ? '--[^\\n]*|/\\*[\\s\\S]*?\\*/' : '//[^\\n]*|/\\*[\\s\\S]*?\\*/';
    const re = new RegExp(
      '(' + comment + ')' +
      '|("(?:[^"\\\\\\n]|\\\\.)*"|\'(?:[^\'\\\\\\n]|\\\\.)*\'|`[^`]*`)' +
      '|(\\b0[xX][0-9a-fA-F_]+\\b|\\b\\d[\\d_]*(?:\\.\\d+)?(?:[eE][+-]?\\d+)?\\b)' +
      '|(\\$?[A-Za-z_][\\w]*)', 'g');
    let out = '', last = 0, m;
    while ((m = re.exec(code))) {
      out += esc(code.slice(last, m.index));
      const t = m[0];
      if (m[1]) out += '<span class="tk-c">' + esc(t) + '</span>';
      else if (m[2]) out += '<span class="tk-s">' + esc(t) + '</span>';
      else if (m[3]) out += '<span class="tk-n">' + esc(t) + '</span>';
      else {
        const low = lang === 'sql' || lang === 'ps' ? t.toLowerCase() : t;
        if (kws.has(low)) out += '<span class="tk-k">' + esc(t) + '</span>';
        else if (code[re.lastIndex] === '(') out += '<span class="tk-f">' + esc(t) + '</span>';
        else if (/^[A-Z][a-z0-9]/.test(t)) out += '<span class="tk-t">' + esc(t) + '</span>';
        else out += esc(t);
      }
      last = re.lastIndex;
    }
    return out + esc(code.slice(last));
  }

  function highlightDiff(code) {
    return code.split('\n').map((ln) => {
      let cls = '';
      if (/^(\+\+\+|---)\s/.test(ln)) cls = 'df-h';
      else if (ln.startsWith('@@')) cls = 'df-at';
      else if (ln.startsWith('+')) cls = 'df-add';
      else if (ln.startsWith('-')) cls = 'df-del';
      return cls ? '<span class="' + cls + '">' + esc(ln) + '</span>' : esc(ln);
    }).join('\n');
  }

  // ───────────── 行内 ─────────────
  function safeURL(u) {
    u = u.trim();
    return /^(https?:\/\/|mailto:)/i.test(u) ? u : '';
  }

  function inline(src) {
    // 先把行内代码抠出来，避免其内容被当作强调语法。
    const codes = [];
    let s = src.replace(/(`+)([\s\S]*?[^`])\1(?!`)/g, (_, __, c) => {
      codes.push(c);
      return '\u0000' + (codes.length - 1) + '\u0000';
    });
    s = esc(s);
    // 链接 [text](url)
    s = s.replace(/\[([^\]\n]+)\]\(([^)\s]+)(?:\s+&quot;[^&]*&quot;)?\)/g, (all, text, url) => {
      const u = safeURL(url.replace(/&amp;/g, '&'));
      return u ? '<a href="' + esc(u) + '" target="_blank" rel="noopener noreferrer">' + text + '</a>' : all;
    });
    // 自动链接
    s = s.replace(/(^|[\s(（])((?:https?:\/\/)[^\s<>()（）]+[^\s<>()（）.,;:!?，。；：！？'"])/g, (all, pre, url) =>
      pre + '<a href="' + url + '" target="_blank" rel="noopener noreferrer">' + url + '</a>');
    s = s.replace(/\*\*([^*\n]+?)\*\*/g, '<strong>$1</strong>')
      .replace(/__([^_\n]+?)__/g, '<strong>$1</strong>')
      .replace(/(^|[^*\w])\*([^*\s][^*\n]*?)\*(?!\*)/g, '$1<em>$2</em>')
      .replace(/(^|[^_\w])_([^_\s][^_\n]*?)_(?![_\w])/g, '$1<em>$2</em>')
      .replace(/~~([^~\n]+?)~~/g, '<del>$1</del>');
    return s.replace(/\u0000(\d+)\u0000/g, (_, i) => '<code class="ic">' + esc(codes[+i]) + '</code>');
  }

  // ───────────── 块级 ─────────────
  const reFence = /^(\s*)(`{3,}|~{3,})\s*([\w+#.-]*)[^\n]*$/;
  const reHead = /^(#{1,6})\s+(.*?)\s*#*\s*$/;
  const reHr = /^\s*([-*_])(\s*\1){2,}\s*$/;
  const reList = /^(\s*)([-*+]|\d{1,3}[.)])\s+(.*)$/;
  const reTableSep = /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/;

  let codeId = 0;

  function codeBlock(code, lang, open) {
    const id = 'cb' + (++codeId);
    const label = lang || 'text';
    const cpLabel = window.I18N ? window.I18N.t('code.copy') : '复制';
    const cpTip = window.I18N ? window.I18N.t('code.copyTip') : '复制代码';
    return '<div class="codeblock' + (open ? ' streaming' : '') + '"><div class="cb-head"><span class="cb-lang">' + esc(label) +
      '</span><button class="cb-copy" data-copy="' + id + '" data-i18n-title="code.copyTip" title="' + esc(cpTip) + '">' +
      '<svg viewBox="0 0 24 24"><rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>' +
      '<span data-i18n="code.copy">' + esc(cpLabel) + '</span></button></div><pre><code id="' + id + '">' +
      highlight(code, lang) + '</code></pre></div>';
  }

  function splitRow(line) {
    let l = line.trim();
    if (l.startsWith('|')) l = l.slice(1);
    if (l.endsWith('|') && !l.endsWith('\\|')) l = l.slice(0, -1);
    return l.split(/(?<!\\)\|/).map((c) => c.trim().replace(/\\\|/g, '|'));
  }

  function renderList(lines, i) {
    // 以第一项缩进为基准；更深缩进的项递归为子列表。
    const first = lines[i].match(reList);
    const baseIndent = first[1].length;
    const ordered = /\d/.test(first[2]);
    const start = ordered ? parseInt(first[2], 10) : 1;
    let html = ordered ? '<ol' + (start !== 1 ? ' start="' + start + '"' : '') + '>' : '<ul>';
    while (i < lines.length) {
      const m = lines[i].match(reList);
      if (!m) {
        // 列表项的续行（有缩进的普通行）
        if (/^\s{2,}\S/.test(lines[i]) && html.endsWith('</li>')) {
          html = html.slice(0, -5) + '<br>' + inline(lines[i].trim()) + '</li>';
          i++;
          continue;
        }
        break;
      }
      const indent = m[1].length;
      if (indent < baseIndent) break;
      if (indent > baseIndent) {
        const sub = renderList(lines, i);
        html = html.endsWith('</li>') ? html.slice(0, -5) + sub.html + '</li>' : html + sub.html;
        i = sub.i;
        continue;
      }
      if (/\d/.test(m[2]) !== ordered) break;
      let body = m[3];
      let task = '';
      const tm = body.match(/^\[([ xX])\]\s+(.*)$/);
      if (tm) {
        task = '<span class="task' + (tm[1] !== ' ' ? ' done' : '') + '"></span>';
        body = tm[2];
      }
      html += '<li' + (task ? ' class="task-item"' : '') + '>' + task + inline(body) + '</li>';
      i++;
    }
    return { html: html + (ordered ? '</ol>' : '</ul>'), i };
  }

  function render(src) {
    const lines = String(src || '').replace(/\r\n?/g, '\n').split('\n');
    let out = '';
    let i = 0;
    let para = [];
    const flush = () => {
      if (para.length) {
        out += '<p>' + para.map(inline).join('<br>') + '</p>';
        para = [];
      }
    };
    while (i < lines.length) {
      const line = lines[i];
      let m;
      if ((m = line.match(reFence))) {
        flush();
        const fence = m[2];
        const lang = m[3];
        const buf = [];
        i++;
        let closed = false;
        while (i < lines.length) {
          const t = lines[i].trim();
          if (t.startsWith(fence[0].repeat(fence.length)) && /^[`~]+$/.test(t)) { closed = true; i++; break; }
          buf.push(lines[i]);
          i++;
        }
        out += codeBlock(buf.join('\n'), lang, !closed);
        continue;
      }
      if (!line.trim()) { flush(); i++; continue; }
      if ((m = line.match(reHead))) {
        flush();
        const lv = m[1].length;
        out += '<h' + lv + '>' + inline(m[2]) + '</h' + lv + '>';
        i++;
        continue;
      }
      if (reHr.test(line) && !para.length) { flush(); out += '<hr>'; i++; continue; }
      if (/^\s*>/.test(line)) {
        flush();
        const buf = [];
        while (i < lines.length && /^\s*>/.test(lines[i])) { buf.push(lines[i].replace(/^\s*>\s?/, '')); i++; }
        out += '<blockquote>' + render(buf.join('\n')) + '</blockquote>';
        continue;
      }
      if (line.includes('|') && i + 1 < lines.length && reTableSep.test(lines[i + 1])) {
        flush();
        const head = splitRow(line);
        const aligns = splitRow(lines[i + 1]).map((c) => (c.startsWith(':') && c.endsWith(':') ? 'center' : c.endsWith(':') ? 'right' : ''));
        i += 2;
        let t = '<div class="table-wrap"><table><thead><tr>' +
          head.map((c, k) => '<th' + (aligns[k] ? ' style="text-align:' + aligns[k] + '"' : '') + '>' + inline(c) + '</th>').join('') + '</tr></thead><tbody>';
        while (i < lines.length && lines[i].includes('|') && lines[i].trim()) {
          const cells = splitRow(lines[i]);
          t += '<tr>' + head.map((_, k) => '<td' + (aligns[k] ? ' style="text-align:' + aligns[k] + '"' : '') + '>' + inline(cells[k] || '') + '</td>').join('') + '</tr>';
          i++;
        }
        out += t + '</tbody></table></div>';
        continue;
      }
      if (reList.test(line) && (!para.length || /^\s*([-*+]|\d{1,3}[.)])\s/.test(line))) {
        flush();
        const r = renderList(lines, i);
        out += r.html;
        i = r.i;
        continue;
      }
      para.push(line);
      i++;
    }
    flush();
    return out;
  }

  window.MD = { render, highlight, esc };
})();
