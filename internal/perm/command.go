package perm

import (
	"regexp"
	"strings"
)

// CommandDecision 是对一条 shell 命令的判定。
type CommandDecision struct {
	Decision Decision
	Reason   string
}

var (
	// 硬 Deny：任何模式（含 yolo）都不可绕过。
	hardDenyPatterns = []struct {
		re  *regexp.Regexp
		why string
	}{
		{regexp.MustCompile(`(?i)\brm\s+(-[a-z]*r[a-z]*f|-[a-z]*f[a-z]*r)\s+(/|~|\*)`), "递归删除根目录/家目录"},
		{regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*f?\s+/(\s|$)`), "递归删除 /"},
		// 里程碑 162：findings——`rm -r -f /*`、`rm --recursive --force /*`、
		// `rm -r --force /` 都只到 ask，而它们同样能删根目录。
		// 前面两条正则要求 -rf 连写或 -r...-f 连写，覆盖不到分开写和长选项。
		{regexp.MustCompile(`(?i)\brm\b[^|;&]*\s(-[a-z]*r|--recursive)\b[^|;&]*\s(-[a-z]*f|--force)\b[^|;&]*\s(/\*?|~)`), "递归删除根目录/家目录"},
		{regexp.MustCompile(`(?i)\brm\b[^|;&]*\s(-[a-z]*f|--force)\b[^|;&]*\s(-[a-z]*r|--recursive)\b[^|;&]*\s(/\*?|~)`), "递归删除根目录/家目录"},
		{regexp.MustCompile(`(?i)\bformat\s+[a-z]:`), "格式化磁盘"},
		{regexp.MustCompile(`(?i)\b(mkfs|fdisk|diskpart)\b`), "磁盘分区操作"},
		{regexp.MustCompile(`(?i)(curl|wget|iwr|irm)\b[^|]*\|\s*(sh|bash|zsh|pwsh|powershell|iex)\b`), "管道执行远程脚本"},
		{regexp.MustCompile(`(?i)\bInvoke-Expression\b`), "Invoke-Expression 执行动态代码"},
		{regexp.MustCompile(`(?i)\bsudo\b`), "权限提升"},
		{regexp.MustCompile(`(?i)\bSet-ExecutionPolicy\s+(Unrestricted|Bypass)`), "修改执行策略"},
		{regexp.MustCompile(`(?i)\breg\s+add\b`), "修改注册表"},
		{regexp.MustCompile(`(?i)\b(mkswap|shutdown|reboot)\b`), "系统级操作"},
		// 里程碑 163：穷举其余类别时发现 8 处只到 ask。
		// 这些都能一次毁掉系统或绕过全部防护，必须硬 Deny。
		{regexp.MustCompile(`(?i)\bformat\b[^|;&]*\s[a-z]:`), "格式化磁盘（含带开关写法）"},
		{regexp.MustCompile(`(?i)\bdd\b[^|;&]*\bof\s*=\s*/dev/(sd|hd|nvme|disk)`), "直接写磁盘设备"},
		{regexp.MustCompile(`(?i)\b(Clear|Initialize|Format|Remove)-(Disk|Volume|Partition)\b`), "Windows 磁盘操作"},
		{regexp.MustCompile(`(?i)\b(iex|Invoke-Expression)\b`), "动态执行代码（别名 iex）"},
		{regexp.MustCompile(`(?i)\brunas\b`), "权限提升"},
		{regexp.MustCompile(`(?i)\breg\s+(add|delete|import)\b`), "修改注册表"},
		{regexp.MustCompile(`(?i)\b(Stop-Computer|Restart-Computer)\b`), "关机/重启"},
		// 里程碑 164：按"一件事 × 全部写法"穷举，又找出一批。
		// 教训：规则要按"这件事"写，不是按记得住的那个词写。

		// 关机/重启的 Unix 家族
		{regexp.MustCompile(`(?i)^\s*(?:[|;&]\s*)?(halt|poweroff)\s*(?:$|[|;&])`), "关机/重启"},

		// 提权的 Unix 家族（sudo 之外）
		{regexp.MustCompile(`(?i)(?:^|\s)(su|doas|pkexec)\s`), "权限提升"},

		// 动态执行的 shell 形式
		{regexp.MustCompile(`(?m)^\s*\.\s+\$\w+`), "source 执行变量内容"},
		{regexp.MustCompile(`(?:^|[\s;(])&\s*\$\w+`), "调用变量内容作为命令"},

		// 注册表的 PowerShell 形式
		{regexp.MustCompile(`(?i)\b(Set|New|Remove)-ItemProperty\b[^|;&]*(HKLM|HKCU|HKCR|HKU|HKCC):`), "修改注册表"},

		// Windows 删除根目录的多种写法
		{regexp.MustCompile(`(?i)\bRemove-Item\b[^|;&]*(?:-Recurse|-Force)[^|;&]*\s[a-z]:\\?\s*(?:$|[|;&])`), "递归删除盘根"},
		{regexp.MustCompile(`(?i)\b(del|rd|rmdir)\b[^|;&]*\s/s\b[^|;&]*\s[a-z]:`), "递归删除盘根"},
		{regexp.MustCompile(`(?i)\bRemove-Item\b[^|;&]*\s[a-z]:\\?\*?`), "删除盘根内容"},
	}

	// 强制确认（不可"记住"，TierMustApprove：Ask 与 Auto 下均必须询问）。
	confirmPatterns = []struct {
		re  *regexp.Regexp
		why string
	}{
		{regexp.MustCompile(`(?i)\bgit\s+(reset\s+--hard|clean\s+-[a-z]*f|push\s+.*--force|checkout\s+--\s+\.)`), "git 破坏性操作"},
		{regexp.MustCompile(`(?i)\bgit\s+push\b`), "推送远程"},
		{regexp.MustCompile(`(?i)\b(npm|cargo|pip|gem)\s+publish`), "发布包"},
		{regexp.MustCompile(`(?i)\bdocker\s+(system\s+prune|rm\s+-f)`), "docker 清理"},
		{regexp.MustCompile(`(?i)\bdel\b.*\s/s`), "批量删除"},
		// 动态执行 / 外部进程启动（副作用无法静态确定）
		{regexp.MustCompile(`(?i)\beval\b`), "动态执行 eval，副作用无法静态确定"},
		{regexp.MustCompile(`(?i)\bStart-Process\b`), "启动外部进程，副作用无法静态确定"},
		// 远程主机与网络写入
		{regexp.MustCompile(`(?i)\b(ssh|scp|sftp|rsync)\b`), "远程主机/文件传输操作"},
		{regexp.MustCompile(`(?i)\bcurl\b[^|;&]*(?:\s-(?:X|-request)\s+(?:POST|PUT|DELETE|PATCH)\b|\s-(?:d|F|T)\b|--(?:data|data-raw|data-binary|form|upload-file)\b)`), "网络写入/上传请求"},
		{regexp.MustCompile(`(?i)\b(?:Invoke-WebRequest|Invoke-RestMethod|iwr|irm)\b[^|;&]*-Method\s+(?:Post|Put|Delete|Patch)\b`), "网络写入请求"},
		// 集群 / 基础设施 / 远程仓库 / 全局包管理变更
		{regexp.MustCompile(`(?i)\b(?:kubectl|helm)\s+(?:apply|delete|patch|replace|rollout|scale)\b`), "集群变更操作"},
		{regexp.MustCompile(`(?i)\bterraform\s+(?:apply|destroy)\b`), "基础设施变更操作"},
		{regexp.MustCompile(`(?i)\bgh\s+(?:pr|issue|release)\s+(?:create|merge|close|delete|edit)\b`), "远程仓库变更操作"},
		{regexp.MustCompile(`(?i)\b(?:winget|choco|scoop|brew|apt|apt-get|yum|dnf|pacman|msiexec)\s+(?:install|uninstall|remove|upgrade)\b`), "系统级包管理变更"},
		{regexp.MustCompile(`(?i)\bnpm\s+(?:i|install|uninstall)\b[^|;&]*(?:\s-g\b|--global\b)`), "全局 npm 包变更"},
	}

	// 非只读命令中的嵌套 shell 执行器（副作用难以静态确定）
	uncertainShellWrapperRe = regexp.MustCompile(`(?i)\b(?:(?:bash|sh|zsh)\s+-[a-z]*c|(?:pwsh|powershell)(?:\.exe)?\s+(?:-[a-z]*c|-command)|cmd(?:\.exe)?\s+/[ck])\b`)
)

// HasUncertainSideEffect 检查非只读命令是否包含嵌套 shell 执行器或命令替换，
// 这类命令无法静态确定副作用，不应在 Auto 档位静默自动批准。
func HasUncertainSideEffect(cmd string) (bool, string) {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return false, ""
	}
	if uncertainShellWrapperRe.MatchString(c) {
		return true, "嵌套 shell 执行命令，副作用无法静态确定"
	}
	// 仅检测引号外的反引号或 $(...) 命令替换（单引号内为字面量）
	inSingle, inDouble := false, false
	for i := 0; i < len(c); i++ {
		ch := c[i]
		switch ch {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '`':
			if !inSingle {
				return true, "命令含反引号替换，副作用无法静态确定"
			}
		case '$':
			if !inSingle && i+1 < len(c) && c[i+1] == '(' {
				return true, "命令含子表达式替换 $(...)，副作用无法静态确定"
			}
		}
	}
	return false, ""
}

// AnalyzeCommand 分析一条命令，返回判定与原因。
func AnalyzeCommand(cmd string) CommandDecision {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return CommandDecision{Decision: Deny, Reason: "空命令"}
	}
	// 第一轮：对整条命令（未拆分）跑硬 Deny，捕获 "curl ... | sh" 这类管道组合
	for _, p := range hardDenyPatterns {
		if p.re.MatchString(c) {
			return CommandDecision{Decision: Deny, Reason: p.why}
		}
	}
	// 第二轮：拆分子命令逐条判定（docs/05 §4.2），捕获 "echo ok && rm -rf ~"
	for _, sub := range splitSubcommands(c) {
		for _, p := range hardDenyPatterns {
			if p.re.MatchString(sub) {
				return CommandDecision{Decision: Deny, Reason: p.why}
			}
		}
	}
	for _, sub := range splitSubcommands(c) {
		for _, p := range confirmPatterns {
			if p.re.MatchString(sub) {
				return CommandDecision{Decision: Ask, Reason: p.why}
			}
		}
	}
	return CommandDecision{Decision: Ask, Reason: "命令执行需确认"}
}

// splitSubcommands 按 shell 分隔符切分子命令，并处理命令替换 $(...) 与反引号。
func splitSubcommands(c string) []string {
	var out []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	runes := []rune(c)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch r {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '`':
			if !inSingle {
				// 反引号内容单独作为子命令
				j := i + 1
				var inner strings.Builder
				for j < len(runes) && runes[j] != '`' {
					inner.WriteRune(runes[j])
					j++
				}
				if inner.Len() > 0 {
					out = append(out, inner.String())
				}
				i = j
				continue
			}
		case '$':
			if !inSingle && i+1 < len(runes) && runes[i+1] == '(' {
				j := i + 2
				depth := 1
				var inner strings.Builder
				for j < len(runes) && depth > 0 {
					if runes[j] == '(' {
						depth++
					} else if runes[j] == ')' {
						depth--
						if depth == 0 {
							break
						}
					}
					inner.WriteRune(runes[j])
					j++
				}
				if inner.Len() > 0 {
					out = append(out, inner.String())
				}
				i = j
				continue
			}
		}
		if !inSingle && !inDouble {
			if r == ';' || r == '\n' || r == '|' || r == '&' {
				// 处理 || 与 &&
				if (r == '|' || r == '&') && i+1 < len(runes) && runes[i+1] == r {
					i++
				}
				if s := strings.TrimSpace(cur.String()); s != "" {
					out = append(out, s)
				}
				cur.Reset()
				continue
			}
		}
		cur.WriteRune(r)
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	if len(out) == 0 {
		out = []string{strings.TrimSpace(c)}
	}
	return out
}

var (
	// envVarPathRe 匹配"环境变量引用紧跟路径分隔符"或 cmd `%VAR%.ext` 形态。
	//
	// 精确锚定"变量后紧跟 / 或 \"，避免两类高频 PowerShell 误报：
	//   1) 对象属性访问（$_.Value / $blocks.Count / $_.Exception.GetType().Name）
	//      被误当成"变量 + 文件扩展名"；
	//   2) 赋值/正则表达式（$m=[regex]::Matches($s,'a/b')）里的 $ 与远处的 /
	//      被错误拼接成环境变量路径。
	envVarPathRe = regexp.MustCompile(`(?i)(?:%[A-Za-z_][A-Za-z0-9_]*%(?:[/\\]|\.[A-Za-z0-9]{1,5}\b)|(?:\$env:[A-Za-z_][A-Za-z0-9_]*|\$\{[A-Za-z_][A-Za-z0-9_:]*\}|\$[A-Za-z_][A-Za-z0-9_]*)[/\\])`)
)

// EnvVarPaths 从命令里提取"含环境变量引用、无法静态展开"的路径 token。
//
// 安全缺口（真实发现）：`javac -d "%TEMP%\build"` 里 %TEMP% 会被 shell 展开成
// `C:\Users\...\AppData\Local\Temp`（工作区外），但 ExtractPaths 看到的是字面
// `%TEMP%\build`——无盘符、被当成"工作区内相对路径"，从而绕过 workspace 边界。
// 同类写法：cmd 的 %VAR%，PowerShell 的 $env:VAR / ${VAR}，bash 的 $VAR / ${VAR}。
//
// 这些 token 的真实落点无法在权限判定时确定，必须保守处理（见 pipeline.go）。
func EnvVarPaths(cmd string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, sub := range splitSubcommands(cmd) {
		for _, tok := range splitQuoted(sub) {
			t := strings.Trim(tok, `"'`)
			if t == "" {
				continue
			}
			for _, p := range extractEnvVarPathCandidates(t) {
				if isSafePwdSelfRef(p) {
					continue
				}
				if _, ok := seen[p]; ok {
					continue
				}
				seen[p] = struct{}{}
				out = append(out, p)
			}
		}
	}
	return out
}

// extractEnvVarPathCandidates 从单个 token 中找出所有"环境变量作为路径前缀/片段"的匹配。
// 对类似 `[System.IO.File]::ReadAllBytes("$PWD\happy.exe")` 的复合表达式，
// 只截取引号/括号内的真实路径段（如 `$PWD\happy.exe`），便于准确判断 `$PWD` 安全自引用。
func extractEnvVarPathCandidates(tok string) []string {
	if !envVarPathRe.MatchString(tok) {
		return nil
	}
	// 去掉外围函数调用包裹（例如 ReadAllBytes($PWD\happy.exe) → $PWD\happy.exe）
	locs := envVarPathRe.FindAllStringIndex(tok, -1)
	if len(locs) == 0 {
		return nil
	}
	var out []string
	for _, loc := range locs {
		start := loc[0]
		// 向前吸收已有的相对路径前缀（如 dir\$SUB\file），遇到括号/引号/等号/逗号即停
		for start > 0 && !strings.ContainsRune(`()[]{},;='"`, rune(tok[start-1])) {
			start--
		}
		end := loc[1]
		for end < len(tok) && !strings.ContainsRune(`()[]{},;='"`, rune(tok[end])) {
			end++
		}
		cand := strings.Trim(tok[start:end], `"'`)
		if cand != "" {
			out = append(out, cand)
		}
	}
	return out
}

// isSafePwdSelfRef 判断路径是否为指向当前工作区自身的 `$PWD\...` / `${PWD}/...`（且不含 `..` 逃逸）。
func isSafePwdSelfRef(p string) bool {
	low := strings.ToLower(p)
	var rest string
	switch {
	case strings.HasPrefix(low, "$pwd\\"), strings.HasPrefix(low, "$pwd/"):
		rest = p[len("$pwd")+1:]
	case strings.HasPrefix(low, "${pwd}\\"), strings.HasPrefix(low, "${pwd}/"):
		rest = p[len("${pwd}")+1:]
	default:
		return false
	}
	// 剩余段不能含 ..（如 $PWD\..\secret）或嵌套其他环境变量
	for _, seg := range strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return false
		}
	}
	return !envVarPathRe.MatchString(rest)
}

// ExtractPaths 从命令里提取可能的文件路径参数（用于边界检查）。
//
// 背景（真实漏洞）：路径边界原本只作用于 Read/Edit/Write 等文件工具，
// Bash 可随意 `Get-Content ../x`、`type C:\Windows\x` 绕过。
// 这里做保守提取：任何看起来像路径的 token 都要过边界判定。
func ExtractPaths(cmd string) []string {
	var out []string
	for _, sub := range splitSubcommands(cmd) {
		for _, tok := range splitQuoted(sub) {
			t := strings.Trim(tok, `"'`)
			if t == "" || strings.HasPrefix(t, "-") {
				continue
			}
			// 里程碑 161：先排除"含斜杠但不是路径"的 token，否则会误拒正常命令。
			//
			// 实测被误判成路径的：
			//   cmd /c dir                 → "/c"        （命令行开关）
			//   ... -notmatch "a\\|b\\"    → 正则模式    （不是文件路径）
			//   https://example.com/x      → URL         （不是本地路径）
			//
			// 这些被判为"工作区外"后整条命令被拒，而用户完全不明白为什么。
			if looksLikeSwitchOrPattern(t) {
				continue
			}
			isPath := strings.ContainsAny(t, `/\`) ||
				strings.HasPrefix(t, "..") ||
				strings.HasPrefix(t, "~") ||
				looksLikeFileName(t)
			if isPath {
				out = append(out, t)
			}
		}
	}
	return out
}

// looksLikeFileName 判断是否像带扩展名的文件名（如 a.txt、main.go）。
func looksLikeFileName(s string) bool {
	i := strings.LastIndexByte(s, '.')
	if i <= 0 || i == len(s)-1 {
		return false
	}
	ext := s[i+1:]
	if len(ext) > 5 {
		return false
	}
	for _, r := range ext {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// splitQuoted 按空白切分，但**尊重引号**。
//
// 缺陷（里程碑 148）：原来用 strings.Fields，它不知道引号是什么。
// 于是 `copy x.txt "C:\Program Files\evil.exe"` 被切成
// `["x.txt", "C:\Program", "Files\evil.exe"]`——
// 边界检查看到的是两条错误路径，而不是真正的目标。
// 更糟的是 UNC：`copy a "\\server\share\out.txt"` 里
// `\\server` 的前导反斜杠会被 Trim 掉，变成相对路径 `server\share\out.txt`，
// 边界判定直接失效。
//
// 这里保留引号内的原样内容（包括 \\ 前缀），交给调用方处理。
func splitQuoted(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := rune(0)
	hadQuote := false
	for _, r := range s {
		switch {
		case inQuote != 0:
			if r == inQuote {
				inQuote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			inQuote = r
			hadQuote = true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if cur.Len() > 0 || hadQuote {
				out = append(out, cur.String())
				cur.Reset()
				hadQuote = false
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 || hadQuote {
		out = append(out, cur.String())
	}
	return out
}

// looksLikeSwitchOrPattern 判断一个 token 是否明显不是文件路径。
//
// 只排除**有把握**的情况（宁可漏排，不可错排）：
//   - 以 / 或 - 开头的单段开关（/c、/Q、--root）
//   - URL（含 "://"）
//   - 正则/通配模式（多个反斜杠且没有盘符或 . 开头）
func looksLikeSwitchOrPattern(t string) bool {
	// URL
	if strings.Contains(t, "://") {
		return true
	}
	// 正则转义序列（单反斜杠 + 元字符/转义字母）：
	// 如 `\w+`、`\d{3}`、`\.git`、`\bword\b`。这些不是文件路径，常出现在
	// grep/rg/Select-String/-match/-notmatch 的模式参数里。
	// 真实路径不会长这样（根路径 `\Windows` 是 `\W` 后接小写普通字母，不命中）。
	if isRegexEscapeToken(t) {
		return true
	}
	// 带值的开关（/out:C:\x、-o:C:\x）：斜杠前是开关名，之后是路径。
	// 这类 token **必须**继续往下当路径检查，不能排除。
	if i := strings.Index(t, ":"); i > 0 && i <= 6 && !isDriveLetter(t) {
		return false
	}
	// 单段开关：/c、/Q —— 以 / 开头、长度 >= 2 且 <= 3、且**没有值**。
	//
	// 长度 >= 2 是关键：`/` 本身是**根目录**，也是最危险的删除目标，
	// 绝不能被当成开关排除。（里程碑 161 回归过：把它排除后
	// `rm -r -f /` 从 deny 退化成 ask。）
	//
	// 带值的开关（/out:"C:\x"）也不算——它后面跟的是路径，必须检查。
	// 开关名必须是**字母**：/c、/Q 是开关，/*、/.. 不是。
	//
	// 里程碑 162：`/*` 长度 2、以 / 开头，被当成开关排除了，
	// 于是 `rm -r -f /*` 的路径提取为空，decide 从 deny 退化成 ask。
	// `/*` 是删除根目录下的所有东西——必须当路径。
	if len(t) >= 2 && len(t) <= 3 && t[0] == '/' &&
		isAlphaOnly(t[1:]) && !strings.Contains(t, ":") {
		return true
	}
	// 正则/转义模式：反斜杠数量 >= 2 且不像路径。
	// 典型：-notmatch "\node_modules\|\.git\" 里的那段模式，
	// 引号已被 splitQuoted 剥掉，剩下 `\\node_modules\\|\\.git\\`。
	//
	// 真正的 Windows 路径满足以下之一，不会命中这里：
	//   - 有盘符（C:\...）
	//   - 以 \ 开头（\server、\\server）
	//   - 以 . 开头（.\x、..\x）
	if strings.Count(t, `\`) >= 2 {
		hasDrive := len(t) >= 2 && t[1] == ':'
		// 正则的最强信号：含 "|" 分隔符。真实路径几乎不会含 |。
		if !hasDrive && strings.Contains(t, "|") {
			return true
		}
		// 真正的 UNC 形如 \\server\share\x —— 段与段之间是单个反斜杠。
		// 正则的 `\\node_modules\\|\\.git\\` 则是**双反斜杠夹着段名**。
		// 判据：出现连续的 `\\` 后紧跟普通字符（不是 . 或 \）。
		if !hasDrive && !strings.HasPrefix(t, `\`) && !strings.HasPrefix(t, ".") {
			return true
		}
	}
	return false
}

// isDriveLetter 判断是否是盘符形式（C:\ 或 C:/）。
func isDriveLetter(t string) bool {
	return len(t) >= 3 && t[1] == ':' && (t[2] == '\\' || t[2] == '/')
}

// isRegexEscapeToken 判断 token 是否是正则表达式片段（而非文件路径）。
//
// 背景（真实误判）：`grep "\w+" repl.go` 里 `\w+` 被 ExtractPaths 当成
// Windows 路径（含反斜杠）抽出，Guard.Write 判越界 → 正常 grep 被"权限拒绝"。
//
// 判据（保守，只认明确的转义形态）：
//   - 不能是盘符路径（C:\...）、不能是 UNC（\\server）、不能以 . 开头（.\x）
//   - 含 `\X` 其中 X 是正则转义字母（w/W/d/D/s/S/b/B/A/Z/z）
//     且该转义后紧跟正则元字符或结尾（如 `\w+`、`\d{3}`、`\b`），
//     这样 `\node_modules`（\n 后是普通字母 o）不会被误判为路径而放行。
func isRegexEscapeToken(t string) bool {
	if t == "" || strings.HasPrefix(t, `\\`) || strings.HasPrefix(t, ".") || isDriveLetter(t) {
		return false
	}
	// 逐字符找 `\X` 形态。
	for i := 0; i+1 < len(t); i++ {
		if t[i] != '\\' {
			continue
		}
		next := t[i+1]
		// 正则转义字母。
		if strings.ContainsRune("wWdDsSbBAZz", rune(next)) {
			// 转义后必须紧跟元字符或结尾，才是正则（排除 \node_modules 这类）。
			after := byte(0)
			if i+2 < len(t) {
				after = t[i+2]
			}
			if after == 0 || strings.ContainsRune(`+*?[]{}().|^$`, rune(after)) {
				return true
			}
			continue
		}
		// `\.` `\+` 这类转义普通元字符，也视为正则。
		if strings.ContainsRune(`.+*?()[]{}|^$`, rune(next)) {
			return true
		}
	}
	return false
}

// isAlphaOnly 判断 s 是否全部是 ASCII 字母（开关名单词部分的判据）。
func isAlphaOnly(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}
