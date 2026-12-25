/* happy · 离线语法高亮器（支持 Go/JS/TS/Py/Rust/Shell/PS/SQL/C/Java + JSON/YAML/TOML/HTML/CSS/Diff） */

export const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({
  '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
}[c]));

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
  golang: 'go',
  javascript: 'js', jsx: 'js', ts: 'js', tsx: 'js', typescript: 'js', mjs: 'js', cjs: 'js', vue: 'js',
  python: 'py', rs: 'rust',
  bash: 'sh', shell: 'sh', zsh: 'sh', console: 'sh', dockerfile: 'sh', makefile: 'sh',
  powershell: 'ps', pwsh: 'ps', ps1: 'ps',
  cpp: 'c', 'c++': 'c', h: 'c', hpp: 'c', cs: 'c', csharp: 'c',
  kotlin: 'java', kt: 'java', swift: 'java', scala: 'java',
  mysql: 'sql', postgres: 'sql', postgresql: 'sql', sqlite: 'sql',
  jsonc: 'json', json5: 'json',
  yml: 'yaml',
  ini: 'toml', cfg: 'toml', conf: 'toml',
  xml: 'html', svg: 'html', xhtml: 'html',
  scss: 'css', sass: 'css', less: 'css',
};

const kwCache = {};
function kwSet(lang) {
  if (!kwCache[lang]) kwCache[lang] = new Set((KW[lang] || '').split(' '));
  return kwCache[lang];
}

const HASH_COMMENT = new Set(['py', 'sh', 'ps']);

export function highlightDiff(code) {
  return String(code || '').split('\n').map((ln) => {
    let cls = '';
    if (/^(\+\+\+|---)\s/.test(ln) || /^diff --git /.test(ln) || /^index [0-9a-f]+\.\./.test(ln)) cls = 'df-h';
    else if (ln.startsWith('@@')) cls = 'df-at';
    else if (ln.startsWith('+')) cls = 'df-add';
    else if (ln.startsWith('-')) cls = 'df-del';
    return cls ? '<span class="' + cls + '">' + esc(ln) + '</span>' : esc(ln);
  }).join('\n');
}

function highlightJSON(code) {
  const re = /(\/\/[^\n]*|\/\*[\s\S]*?\*\/)|("(?:[^"\\\n]|\\.)*")(\s*:)?|(\b(?:true|false|null)\b)|(-?\b\d+(?:\.\d+)?(?:[eE][+-]?\d+)?\b)/g;
  let out = '', last = 0, m;
  while ((m = re.exec(code))) {
    out += esc(code.slice(last, m.index));
    if (m[1]) out += '<span class="tk-c">' + esc(m[1]) + '</span>';
    else if (m[2]) {
      out += (m[3] ? '<span class="tk-p">' : '<span class="tk-s">') + esc(m[2]) + '</span>' + esc(m[3] || '');
    } else if (m[4]) out += '<span class="tk-k">' + esc(m[4]) + '</span>';
    else if (m[5]) out += '<span class="tk-n">' + esc(m[5]) + '</span>';
    last = re.lastIndex;
  }
  return out + esc(code.slice(last));
}

function highlightYamlToml(code) {
  return code.split('\n').map((ln) => {
    const trimmed = ln.trim();
    if (!trimmed) return '';
    if (trimmed.startsWith('#')) return '<span class="tk-c">' + esc(ln) + '</span>';
    if (/^\[+[^\]]+\]+$/.test(trimmed)) return '<span class="tk-t">' + esc(ln) + '</span>';
    const kv = ln.match(/^(\s*(?:-\s+)?)([A-Za-z0-9_.\-"']+)(\s*[:=])(.*)$/);
    if (!kv) return highlightYamlVal(ln);
    return esc(kv[1]) + '<span class="tk-p">' + esc(kv[2]) + '</span>' + esc(kv[3]) + highlightYamlVal(kv[4]);
  }).join('\n');
}

function highlightYamlVal(val) {
  const re = /(#[^\n]*)|("(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*')|(\b(?:true|false|null|yes|no|on|off)\b)|(-?\b\d[\d_]*(?:\.\d+)?\b)/gi;
  let out = '', last = 0, m;
  while ((m = re.exec(val))) {
    out += esc(val.slice(last, m.index));
    if (m[1]) out += '<span class="tk-c">' + esc(m[1]) + '</span>';
    else if (m[2]) out += '<span class="tk-s">' + esc(m[2]) + '</span>';
    else if (m[3]) out += '<span class="tk-k">' + esc(m[3]) + '</span>';
    else if (m[4]) out += '<span class="tk-n">' + esc(m[4]) + '</span>';
    last = re.lastIndex;
  }
  return out + esc(val.slice(last));
}

function highlightHTML(code) {
  const re = /(<!--[\s\S]*?-->)|(<\/?)([A-Za-z][\w:-]*)([\s\S]*?)(\/?>)/g;
  let out = '', last = 0, m;
  while ((m = re.exec(code))) {
    out += esc(code.slice(last, m.index));
    if (m[1]) {
      out += '<span class="tk-c">' + esc(m[1]) + '</span>';
    } else {
      const attrs = m[4].replace(/([A-Za-z_:@][\w:.-]*)(=)("[^"]*"|'[^']*'|[^\s>]+)/g, (_, k, eq, v) =>
        '<span class="tk-p">' + esc(k) + '</span>' + esc(eq) + '<span class="tk-s">' + esc(v) + '</span>'
      );
      out += esc(m[2]) + '<span class="tk-k">' + esc(m[3]) + '</span>' + attrs + esc(m[5]);
    }
    last = re.lastIndex;
  }
  return out + esc(code.slice(last));
}

function highlightCSS(code) {
  const re = /(\/\*[\s\S]*?\*\/|\/\/[^\n]*)|("(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*')|(@[a-z-]+)|([a-z-]+)(\s*:)|(#[0-9a-fA-F]{3,8}\b|-?\b\d+(?:\.\d+)?(?:px|em|rem|%|vh|vw|s|ms|deg|fr)?\b)/gi;
  let out = '', last = 0, m;
  while ((m = re.exec(code))) {
    out += esc(code.slice(last, m.index));
    if (m[1]) out += '<span class="tk-c">' + esc(m[1]) + '</span>';
    else if (m[2]) out += '<span class="tk-s">' + esc(m[2]) + '</span>';
    else if (m[3]) out += '<span class="tk-k">' + esc(m[3]) + '</span>';
    else if (m[4]) out += '<span class="tk-p">' + esc(m[4]) + '</span>' + esc(m[5]);
    else if (m[6]) out += '<span class="tk-n">' + esc(m[6]) + '</span>';
    last = re.lastIndex;
  }
  return out + esc(code.slice(last));
}

export function highlight(code, langRaw) {
  const src = String(code ?? '');
  if (src.length > 120000) return esc(src);
  let lang = (langRaw || '').toLowerCase().trim();
  if (lang === 'diff' || lang === 'patch' || (!lang && /^(@@|\+\+\+|---) /m.test(src) && /^[+-]/m.test(src))) {
    return highlightDiff(src);
  }
  lang = ALIAS[lang] || lang;
  if (lang === 'json') return highlightJSON(src);
  if (lang === 'yaml' || lang === 'toml') return highlightYamlToml(src);
  if (lang === 'html') return highlightHTML(src);
  if (lang === 'css') return highlightCSS(src);
  if (!KW[lang]) {
    if (!lang || lang === 'text' || lang === 'txt' || lang === 'plain' || lang === 'md' || lang === 'markdown' || lang === 'mermaid') {
      return esc(src);
    }
    lang = 'js';
  }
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
  while ((m = re.exec(src))) {
    out += esc(src.slice(last, m.index));
    const tok = m[0];
    if (m[1]) out += '<span class="tk-c">' + esc(tok) + '</span>';
    else if (m[2]) out += '<span class="tk-s">' + esc(tok) + '</span>';
    else if (m[3]) out += '<span class="tk-n">' + esc(tok) + '</span>';
    else {
      const low = lang === 'sql' || lang === 'ps' ? tok.toLowerCase() : tok;
      if (kws.has(low)) out += '<span class="tk-k">' + esc(tok) + '</span>';
      else if (src[re.lastIndex] === '(') out += '<span class="tk-f">' + esc(tok) + '</span>';
      else if (/^[A-Z][a-z0-9]/.test(tok)) out += '<span class="tk-t">' + esc(tok) + '</span>';
      else out += esc(tok);
    }
    last = re.lastIndex;
  }
  return out + esc(src.slice(last));
}
