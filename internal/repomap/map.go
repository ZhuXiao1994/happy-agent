// Package repomap 构建项目符号地图（docs/04 §2）。
// v1 用正则提取顶层符号，不依赖 tree-sitter（避免 CGO 与重依赖）；
// 接口保留，未来可换 tree-sitter 实现而不改调用方。
package repomap

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Symbol 是一个代码符号。
type Symbol struct {
	Name      string
	Kind      string // func | method | type | struct | interface | class | const
	Signature string
	Line      int
}

// FileSyms 是一个文件的符号集合。
type FileSyms struct {
	Path string
	Lang string
	Syms []Symbol
}

// Map 是项目符号地图。
type Map struct {
	Files []FileSyms
	// Truncated 表示扫描因超过上限而提前停止，地图只覆盖了一部分文件。
	// 调用方必须能区分"仓库就这些符号"和"没扫完"——否则会把截断地图当成完整地图用。
	Truncated bool
}

// 语言规则
type langRule struct {
	ext   string
	lang  string
	rules []*regexp.Regexp // 每条 1 组或 2 组：kind + name（或整体签名）
}

var langRules = []langRule{
	{ext: ".go", lang: "go", rules: []*regexp.Regexp{
		regexp.MustCompile(`^func\s+(?:\([^)]*\)\s*)?([A-Za-z_]\w*)\s*\(`),
		regexp.MustCompile(`^type\s+([A-Za-z_]\w*)\s+(struct|interface|func|map|slice|int|string|bool|error|\[\]|\*)`),
	}},
	{ext: ".py", lang: "python", rules: []*regexp.Regexp{
		regexp.MustCompile(`^(?:async\s+)?def\s+([A-Za-z_]\w*)\s*\(`),
		regexp.MustCompile(`^class\s+([A-Za-z_]\w*)`),
	}},
	{ext: ".ts", lang: "typescript", rules: []*regexp.Regexp{
		regexp.MustCompile(`^(?:export\s+)?(?:async\s+)?function\s+([A-Za-z_$][\w$]*)`),
		regexp.MustCompile(`^(?:export\s+)?(?:abstract\s+)?(?:class|interface)\s+([A-Za-z_$][\w$]*)`),
	}},
	{ext: ".js", lang: "javascript", rules: []*regexp.Regexp{
		regexp.MustCompile(`^(?:export\s+)?(?:async\s+)?function\s+([A-Za-z_$][\w$]*)`),
		regexp.MustCompile(`^(?:export\s+)?(?:class)\s+([A-Za-z_$][\w$]*)`),
	}},
	{ext: ".rs", lang: "rust", rules: []*regexp.Regexp{
		regexp.MustCompile(`^(?:pub\s+)?(?:async\s+)?fn\s+([a-z_]\w*)`),
		regexp.MustCompile(`^(?:pub\s+)?(?:struct|enum|trait)\s+([A-Z]\w*)`),
	}},
	{ext: ".java", lang: "java", rules: []*regexp.Regexp{
		regexp.MustCompile(`^\s*(?:public|private|protected)?\s*(?:static\s+)?(?:\w+\s+)*?\w+\s+([a-z]\w*)\s*\([^)]*\)\s*\{`),
		regexp.MustCompile(`^\s*(?:public\s+|private\s+|protected\s+)?(?:class|interface|enum)\s+(\w+)`),
	}},
}

// 忽略目录
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true, "build": true,
	".gocache": true, ".gotmp": true, "target": true, "__pycache__": true, ".venv": true,
	".idea": true, ".vscode": true, "bin": true, "obj": true,
	// 用户主目录里的缓存/依赖树（里程碑 215）：
	// 在 ~ 下启动时这些目录会把"仓库扫描"变成"扫全盘"，实测 169,788 文件 / 3.4M 符号。
	"AppData": true, "Application Data": true, "site-packages": true,
	".cargo": true, ".rustup": true, ".nuget": true, ".dotnet": true, ".gradle": true,
	".m2": true, ".cache": true, ".npm": true, ".pnpm-store": true, ".yarn": true,
	".conda": true, ".next": true, ".nuxt": true, ".terraform": true,
}

// 扫描上限。超限即停并置 Map.Truncated。
//
// 缺陷来源（里程碑 215）：Build 原来没有任何上限，只有一份固定 skipDirs。
// 用户在 C:\Users\94438（主目录）敲 happy，程序把整个用户目录当仓库扫，
// 实测 3 分 49 秒、169,788 文件、3,411,009 符号，且**全程零输出**——
// 表现为"输入 happy 直接卡住，没有下文"。
//
// 两类上限都要有：文件数防内存爆炸（3.4M 符号是 GB 级），
// 时间防"全是小文件但没有符号"的目录（那种连文件数上限都触不到）。
var (
	maxFiles     = 20000
	maxBuildTime = 4 * time.Second
)

// Build 扫描 root 构建符号地图。
//
// root 不可达（不存在 / 无权读取 / 不是目录）时返回明确错误。
//
// 缺陷来源（里程碑 103，happy 静态审查时指出）：
// 原来 WalkDir 回调里 `if err != nil { return nil }` 把"根目录打不开"
// 也一并吞掉了，于是 root 传错时返回 `(&Map{}, nil)`——
// **"空仓库"和"读不到"完全无法区分**。调用方 `if err == nil` 拿到空地图，
// 用户看到的是"项目里没有符号"，而不是"你配的路径不对"。
//
// 单文件级的失败仍然吞掉（best-effort：一个文件坏不该毁掉整张地图），
// 但根目录本身不可用必须上报。
func Build(root string) (*Map, error) {
	m := &Map{}
	start := time.Now()
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if info, statErr := os.Stat(absRoot); statErr != nil {
		return nil, fmt.Errorf("扫描仓库地图失败：%w", statErr)
	} else if !info.IsDir() {
		return nil, fmt.Errorf("扫描仓库地图失败：%s 不是目录", absRoot)
	}
	err = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		// 上限检查放在每一条目最前：宁可地图不全，也不能让启动看起来卡死。
		if len(m.Files) >= maxFiles || time.Since(start) > maxBuildTime {
			m.Truncated = true
			return filepath.SkipAll
		}
		rule, ok := ruleFor(path)
		if !ok {
			return nil
		}
		if info, e := d.Info(); e == nil && info.Size() > 1<<20 {
			return nil // 跳过 >1MB
		}
		rel, _ := filepath.Rel(absRoot, path)
		fs, e := parseFile(path, filepath.ToSlash(rel), rule)
		if e == nil && len(fs.Syms) > 0 {
			m.Files = append(m.Files, fs)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

func ruleFor(path string) (langRule, bool) {
	ext := strings.ToLower(filepath.Ext(path))
	for _, r := range langRules {
		if r.ext == ext {
			return r, true
		}
	}
	return langRule{}, false
}

func parseFile(path, rel string, rule langRule) (FileSyms, error) {
	f, err := os.Open(path)
	if err != nil {
		return FileSyms{}, err
	}
	defer f.Close()

	fs := FileSyms{Path: rel, Lang: rule.lang}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		for i, re := range rule.rules {
			m := re.FindStringSubmatch(trimmed)
			if m == nil {
				continue
			}
			kind := "func"
			if i == 1 {
				kind = "type"
			}
			if strings.HasPrefix(trimmed, "func (") || strings.Contains(trimmed, ")") && strings.HasPrefix(trimmed, "func") {
				kind = "method"
			}
			fs.Syms = append(fs.Syms, Symbol{
				Name:      m[1],
				Kind:      kind,
				Signature: truncateLine(trimmed, 100),
				Line:      lineNo,
			})
			break
		}
	}
	return fs, sc.Err()
}

func truncateLine(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Render 把地图渲染成给模型看的文本，受 token 预算限制（docs/04 §2.5）。
func (m *Map) Render(budgetTokens int) string {
	if m == nil || len(m.Files) == 0 {
		return ""
	}
	// 文件按符号数降序（近似重要性）
	files := make([]FileSyms, len(m.Files))
	copy(files, m.Files)
	sort.Slice(files, func(i, j int) bool {
		return len(files[i].Syms) > len(files[j].Syms)
	})

	var b strings.Builder
	b.WriteString("Project map (symbols, most relevant first):\n")
	// 预算换算：约 4 字符/token
	budgetChars := budgetTokens * 4
	for _, f := range files {
		header := "\n" + f.Path + ":\n"
		if b.Len()+len(header) > budgetChars {
			b.WriteString("\n... (更多文件已省略，用 Grep/Glob 查找)\n")
			break
		}
		b.WriteString(header)
		for _, s := range f.Syms {
			line := fmt.Sprintf("  %s\n", s.Signature)
			if b.Len()+len(line) > budgetChars {
				break
			}
			b.WriteString(line)
		}
	}
	if m.Truncated {
		// 有截断必须让模型知道：否则它会把"没有这个符号"当成"这个符号不存在"。
		b.WriteString("\n... (repo map 已截断：目录过大，只索引了一部分，其余用 Grep/Glob 定位)\n")
	}
	return b.String()
}

// Stats 返回统计信息。
func (m *Map) Stats() (files, syms int) {
	if m == nil {
		return 0, 0
	}
	for _, f := range m.Files {
		files++
		syms += len(f.Syms)
	}
	return
}
