/* happy · 离线 Markdown / KaTeX / XSS / 块级流式冻结自检脚本（严格遵守 CSP script-src 'self'） */
import I18N from '../i18n.js';
import { render, renderStreaming, sealStreaming } from './markdown/renderer.js';
import { bindMarkdownEnhancers } from './markdown/enhancers.js';

I18N.setLang('zh');

const summaryEl = document.getElementById('test-summary');
const resultsEl = document.getElementById('test-results');
const showcaseEl = document.getElementById('showcase-md');
const streamEl = document.getElementById('stream-md');
const testStream = document.getElementById('test-stream');

bindMarkdownEnhancers(testStream);

document.querySelectorAll('#test-themes button').forEach((btn) => {
  btn.onclick = () => {
    const theme = btn.dataset.themeOpt;
    document.documentElement.dataset.theme = theme;
    document.querySelectorAll('#test-themes button').forEach((b) => {
      b.classList.toggle('active', b.dataset.themeOpt === theme);
    });
  };
});

const checks = [];
function assert(name, ok, detail = '') {
  checks.push({ name, ok: !!ok, detail });
}

// 1) XSS 清洗测试
{
  const xssMd = [
    '<script>window.__xss=1</script>',
    '<img src="x" onerror="window.__xss=2">',
    '[evil](javascript:alert(1))',
    '<a href="javascript:alert(2)" onclick="window.__xss=3">bad</a>',
    '<iframe src="https://evil.example"></iframe>',
  ].join('\n\n');
  const box = document.createElement('div');
  box.innerHTML = render(xssMd);
  const hasScript = box.querySelectorAll('script, iframe').length > 0;
  const hasEventAttr = Array.from(box.querySelectorAll('*')).some((el) =>
    Array.from(el.attributes).some((a) => a.name.toLowerCase().startsWith('on'))
  );
  const hasJsHref = Array.from(box.querySelectorAll('a[href]')).some((a) =>
    (a.getAttribute('href') || '').trim().toLowerCase().startsWith('javascript:')
  );
  assert(
    'XSS Sanitization (DOMPurify)',
    typeof window.__xss === 'undefined' && !hasScript && !hasEventAttr && !hasJsHref,
    `xss=${window.__xss}, scripts=${hasScript}, onAttrs=${hasEventAttr}, jsHref=${hasJsHref}`,
  );
}

// 2) 全功能展示内容渲染（KaTeX + 下划线保护 + 5 Alerts + 42行带文件名 Go 代码 + JSON/YAML/Diff + 表格 + 图片）
const longGoLines = Array.from({ length: 42 }, (_, i) =>
  `	step${i + 1} := fmt.Sprintf("line-%02d: handling request payload with very long content for wrap verification", ${i + 1})`
).join('\n');

const showcaseMd = [
  '## Markdown & KaTeX 渲染验证',
  '',
  '行内公式含下划线保护：$x_1 + x_2 = \\frac{a_1}{b_2}$，价格字面量 \\$100 与 \\$200 保持原样不误触发公式。',
  '',
  '$$',
  '\\int_0^\\infty e^{-x^2}\\,dx = \\frac{\\sqrt{\\pi}}{2}, \\quad \\sum_{i=1}^{n} i = \\frac{n(n+1)}{2}',
  '$$',
  '',
  '> [!NOTE]',
  '> 备注提示块：适配暖白 / 曜石 / 星夜三套主题。',
  '',
  '> [!TIP]',
  '> 提示块：点击代码块顶栏可切换换行、折叠和复制。',
  '',
  '> [!IMPORTANT]',
  '> 重要块：支持围栏文件名解析与扩展高亮。',
  '',
  '> [!WARNING]',
  '> 注意块：所有外链强制 `noopener noreferrer`。',
  '',
  '> [!CAUTION]',
  '> 警告块：所有 HTML 经 DOMPurify 白名单过滤。',
  '',
  '```go:cmd/happy/web_host.go',
  'package main',
  '',
  'import "fmt"',
  '',
  'func demo() {',
  longGoLines,
  '}',
  '```',
  '',
  '```json',
  '{',
  '  "engine": "marked+DOMPurify+KaTeX",',
  '  "offline": true,',
  '  "lines": 42',
  '}',
  '```',
  '',
  '```yaml',
  '# 配置示例',
  'notify_enabled: true',
  'notify_min_seconds: 10',
  '```',
  '',
  '```diff',
  '--- a/web.go',
  '+++ b/web_host.go',
  '@@ -1,2 +1,2 @@',
  '-old := true',
  '+new := true',
  '```',
  '',
  '| 特性 | 状态 | 说明 |',
  '| :--- | :---: | ---: |',
  '| KaTeX | ✅ | 支持行内与块级<br>支持换行 `<br>` |',
  '| 块级流式 | ✅ | 前置块 DOM 冻结 |',
  '',
  '- [x] 已完成任务项',
  '- [ ] 待办任务项',
  '  - 嵌套列表内代码：`fmt.Println("ok")`',
].join('\n');

showcaseEl.innerHTML = render(showcaseMd);

// 断言 2: KaTeX 公式与下划线防撕裂
{
  const inlineKatex = showcaseEl.querySelectorAll('.md-math-inline .katex').length;
  const blockKatex = showcaseEl.querySelectorAll('.md-math-block .katex').length;
  const emInsideMath = showcaseEl.querySelectorAll('.md-math-inline em, .md-math-block em').length;
  const hasPrice = showcaseEl.textContent.includes('$100') && showcaseEl.textContent.includes('$200');
  assert(
    'KaTeX Math & Underscore Protection',
    inlineKatex >= 1 && blockKatex >= 1 && emInsideMath === 0 && hasPrice,
    `inline=${inlineKatex}, block=${blockKatex}, emInMath=${emInsideMath}, price=${hasPrice}`,
  );
}

// 断言 3: 5 种 GitHub Alerts
{
  const kinds = ['note', 'tip', 'important', 'warning', 'caution'];
  const found = kinds.filter((k) => showcaseEl.querySelector('.md-alert-' + k));
  assert('GitHub Callout Alerts (5/5)', found.length === 5, `found=${found.join(',')}`);
}

// 断言 4: 代码块文件名、超长折叠按钮、Wrap 按钮、JSON/YAML/Diff 高亮
{
  const fileEl = showcaseEl.querySelector('.cb-file');
  const foldBtn = showcaseEl.querySelector('[data-cb-fold]');
  const wrapBtn = showcaseEl.querySelector('[data-cb-wrap]');
  const tkProp = showcaseEl.querySelectorAll('.tk-p').length;
  const dfAdd = showcaseEl.querySelectorAll('.df-add').length;
  const dfDel = showcaseEl.querySelectorAll('.df-del').length;
  assert(
    'Codeblock Filename + Wrap/Fold + Highlighting',
    fileEl && fileEl.textContent === 'cmd/happy/web_host.go' && !!foldBtn && !!wrapBtn && tkProp >= 3 && dfAdd >= 1 && dfDel >= 1,
    `file=${fileEl?.textContent}, fold=${!!foldBtn}, wrap=${!!wrapBtn}, tk-p=${tkProp}, diff=+${dfAdd}/-${dfDel}`,
  );
}

// 断言 5: GFM 表格 + <br> + 复制表格按钮
{
  const tblWrap = showcaseEl.querySelector('.table-wrap');
  const tblCopy = showcaseEl.querySelector('[data-tbl-copy]');
  const tblBr = showcaseEl.querySelector('td br');
  assert('GFM Table Copy & <br>', !!tblWrap && !!tblCopy && !!tblBr, `wrap=${!!tblWrap}, copy=${!!tblCopy}, br=${!!tblBr}`);
}

// 断言 6: 块级流式增量冻结（严格 DOM 节点引用恒等性）
{
  const part1 = '# 流式标题\n\n第一段已闭合正文。\n\n```js\nconst a = 1;\n```\n\n正在流式输出的尾部';
  renderStreaming(streamEl, part1);
  const b0 = streamEl.children[0];
  const b1 = streamEl.children[1];
  const b2 = streamEl.children[2];

  const part2 = part1 + '……新增的流式增量 token 与公式 $E = mc^2$！';
  renderStreaming(streamEl, part2);
  const same0 = streamEl.children[0] === b0;
  const same1 = streamEl.children[1] === b1;
  const same2 = streamEl.children[2] === b2;
  const tailUpdated = (streamEl.children[3]?.textContent || '').includes('新增的流式增量');

  sealStreaming(streamEl, part2);
  const sealed = !streamEl.classList.contains('streaming');
  assert(
    'Block-Level Streaming DOM Freeze',
    same0 && same1 && same2 && tailUpdated && sealed,
    `b0=${same0}, b1=${same1}, b2=${same2}, tail=${tailUpdated}, sealed=${sealed}`,
  );
}

// 断言 7: 流式未闭合代码块与未闭合公式容错不抛错
{
  const unclosed = '```go\nfunc partial() {\n\n$$\n\\alpha + \\beta';
  const tmp = document.createElement('div');
  let threw = false;
  try {
    renderStreaming(tmp, unclosed);
  } catch (_) {
    threw = true;
  }
  assert('Unclosed Fence & Math Tolerance', !threw && tmp.innerHTML.length > 0, `threw=${threw}`);
}

// 渲染自检结果卡片
const passed = checks.filter((c) => c.ok).length;
summaryEl.textContent = `${passed}/${checks.length} PASSED` + (passed === checks.length ? ' · ALL GREEN' : ' · FAILURES DETECTED');
summaryEl.style.color = passed === checks.length ? 'var(--ok)' : 'var(--danger)';
summaryEl.style.fontWeight = '650';

resultsEl.innerHTML = checks.map((c) => `
  <div data-check="${c.ok ? 'pass' : 'fail'}" style="padding:9px 12px;border-radius:8px;border:1px solid var(--border);background:var(--surface);display:flex;flex-direction:column;gap:3px;">
    <div style="font-size:12.5px;font-weight:600;color:${c.ok ? 'var(--ok)' : 'var(--danger)'};">${c.ok ? '✓ PASS' : '✗ FAIL'} · ${c.name}</div>
    <div style="font-size:11px;font-family:var(--mono);color:var(--text-faint);">${c.detail}</div>
  </div>
`).join('');
