package perm

import "strings"

// IsReadOnlyCommand 判断一条命令是否只读（不会改变文件系统或外部状态）。
//
// 用途：plan 模式（docs/14 §1.1③）默认只暴露只读工具，
// 但"统计哪个文件行数最多""这个模式出现几次"这类聚合查询，
// 一条 shell 命令远快于逐个 Read。因此在 plan 模式下放行只读命令。
//
// 判定策略是**保守的白名单**：
//   - 重定向（> / >>）一律拒绝
//   - 管道按段判定，每段都必须只读（`Get-ChildItem | Measure-Object` 是只读的）
//   - 括号/子表达式允许，内部同样逐段判定
//   - 命令串联（; / && / ||）逐段判定
func IsReadOnlyCommand(cmd string) bool {
	if cmd == "" {
		return false
	}
	// 重定向一定改变状态
	if hasRedirect(cmd) {
		return false
	}
	// 脚本块内可能藏写操作（如 ForEach-Object { Remove-Item ... }）
	if hasScriptBlockWrite(cmd) {
		return false
	}
	for _, seg := range splitSegments(cmd) {
		if !isReadOnlySegment(seg) {
			return false
		}
	}
	return true
}

// hasRedirect 检测输出重定向（> 和 >>），但放行不写磁盘的流丢弃/合并重定向
// （如 2>&1、*>&1、2>$null、2>/dev/null、2>NUL）。
//
// 注意排除 PowerShell 的比较运算符 -gt / -ge 等（它们含 'g' 后跟 't'，
// 本身没有 '>'），以及字符串里的 '>'。
func hasRedirect(cmd string) bool {
	inSingle, inDouble := false, false
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch c {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
			continue
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
			continue
		}
		if inSingle || inDouble {
			continue
		}
		if c == '>' {
			// >> 追加重定向一律视为写文件
			if i+1 < len(cmd) && cmd[i+1] == '>' {
				return true
			}
			// 仅放行显式 stderr 抑制/合并（2>&1 / 2>$null / 2>/dev/null / 2>NUL）；
			// stdout 重定向（哪怕 `> $null`）保持保守拒绝（见 TestReadOnly_TrickyWrites）。
			if i > 0 && cmd[i-1] == '2' && (i == 1 || isRedirectBoundary(cmd[i-2])) {
				if skip, ok := harmlessRedirectLen(cmd[i+1:]); ok {
					i += skip
					continue
				}
			}
			return true
		}
	}
	return false
}

// harmlessRedirectLen 判断 `>` 之后是否是不写磁盘的流合并或丢弃目标。
func harmlessRedirectLen(after string) (int, bool) {
	// 跳过可选空白（如 `2> $null`）
	k := 0
	for k < len(after) && (after[k] == ' ' || after[k] == '\t') {
		k++
	}
	rest := after[k:]
	// 1) 流合并：>&1 / >&2 等（单数字句柄，紧跟空白/分隔符/结尾）
	if len(rest) >= 2 && rest[0] == '&' && rest[1] >= '0' && rest[1] <= '9' {
		if len(rest) == 2 || isRedirectBoundary(rest[2]) {
			return k + 2, true
		}
	}
	// 2) 丢弃目标：$null / /dev/null / NUL
	low := toLowerASCII(rest)
	for _, sink := range []string{"$null", "/dev/null", "nul"} {
		if strings.HasPrefix(low, sink) {
			n := len(sink)
			if len(rest) == n || isRedirectBoundary(rest[n]) {
				return k + n, true
			}
		}
	}
	return 0, false
}

func isRedirectBoundary(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '|' || b == ';' || b == '&' || b == ')' || b == '}'
}

// hasScriptBlockWrite 检测花括号脚本块里是否藏了写操作。
// `ForEach-Object { ... }` 本身只读，但块内可以调 Remove-Item，
// 所以块内容必须过一遍写操作黑名单。
func hasScriptBlockWrite(cmd string) bool {
	lower := toLowerASCII(cmd)
	for _, bad := range []string{
		"remove-item", "set-content", "add-content", "out-file", "clear-content",
		"new-item", "copy-item", "move-item", "rename-item",
		"rm ", "rmdir", "del ", "erase ", "mv ", "cp ", "touch", "tee ",
		"new-object", "invoke-expression", "invoke-webrequest", "start-process",
		"git commit", "git push", "npm install", "go install", "go get",
	} {
		if containsASCII(lower, bad) {
			return true
		}
	}
	return false
}

// splitSegments 按管道/序列符把命令切成若干段。
// 注意：花括号和圆括号内部的 `|` 不是管道（如 ForEach-Object { ... | ... }），
// 必须跟踪嵌套深度，否则会把脚本块切断。
func splitSegments(cmd string) []string {
	var out []string
	cur := make([]byte, 0, 64)
	depth := 0 // (){} 嵌套深度
	flush := func() {
		s := string(cur)
		cur = cur[:0]
		if s != "" {
			out = append(out, s)
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch c {
		case '(', '{':
			depth++
			cur = append(cur, c)
			continue
		case ')', '}':
			if depth > 0 {
				depth--
			}
			cur = append(cur, c)
			continue
		}
		if depth > 0 {
			cur = append(cur, c)
			continue
		}
		if c == '|' || c == ';' || c == '\n' {
			flush()
			if c == '|' && i+1 < len(cmd) && cmd[i+1] == '|' {
				i++
			}
			continue
		}
		if c == '&' && i+1 < len(cmd) && cmd[i+1] == '&' {
			flush()
			i++
			continue
		}
		cur = append(cur, c)
	}
	flush()
	return out
}

// segmentVerb 取一段命令的动词（跳过前置的变量赋值如 L=... 和括号）。
func segmentVerb(seg string) string {
	s := trimSpace(seg)
	// 跳过 `VAR=value` 形式的赋值
	for {
		eq := indexByte(s, '=')
		if eq <= 0 {
			break
		}
		// 等号前不能有空格（否则是参数里的 =）
		if containsASCII(s[:eq], " ") {
			break
		}
		// 找到赋值结束后跟着的命令
		rest := trimSpace(s[eq+1:])
		// 值可能是 (Get-Content ...)，跳到闭括号之后
		if len(rest) > 0 && rest[0] == '(' {
			d := 0
			j := 0
			for ; j < len(rest); j++ {
				if rest[j] == '(' {
					d++
				} else if rest[j] == ')' {
					d--
					if d == 0 {
						break
					}
				}
			}
			if j+1 < len(rest) {
				s = trimSpace(rest[j+1:])
				continue
			}
			return ""
		}
		return ""
	}
	return s
}

// isReadOnlySegment 判断一段（可能含括号）是否只读。
func isReadOnlySegment(seg string) bool {
	// 先剥掉外层括号，再判
	s := stripOuterParens(trimSpace(seg))
	if s == "" {
		return true
	}
	// 先判"宿主 + 脚本块"（此时括号属于脚本块内部，不能当子表达式拆）
	if hasScriptBlock(s) && isScriptBlockHost(s) {
		return true
	}
	// `(cmd).Count`：取括号内内容递归判定
	if i := indexByte(s, ')'); i >= 0 {
		if j := indexByte(s, '('); j >= 0 && j < i {
			return IsReadOnlyCommand(s[j+1 : i])
		}
		return IsReadOnlyCommand(s[:i])
	}
	// `L=(Get-Content ...)` 这类赋值前缀
	if v := segmentVerb(s); v != "" && v != s {
		return IsReadOnlyCommand(v)
	}
	// 常规：取第一个字段作为动词判定
	return isReadOnlySubcommand(s)
}

// hasScriptBlock 判断段内是否含脚本块。
func hasScriptBlock(s string) bool {
	return indexByte(s, '{') >= 0 && indexByte(s, '}') >= 0
}

// isScriptBlockHost 判断动词是否是"接受脚本块、本身无副作用"的管道命令。
func isScriptBlockHost(s string) bool {
	fields := fieldsASCII(s)
	if len(fields) == 0 {
		return false
	}
	verb := toLowerASCII(fields[0])
	switch verb {
	case "foreach-object", "foreach", "where-object", "where",
		"select-object", "select", "sort-object", "sort",
		"group-object", "group", "measure-object", "measure",
		"%", "?":
		return true
	}
	return false
}

// stripOuterParens 反复去掉最外层的成对括号。
func stripOuterParens(s string) string {
	for len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' {
		// 确认这对括号是配对的（不是 "(a) and (b)"）
		depth := 0
		ok := true
		for i := 0; i < len(s); i++ {
			if s[i] == '(' {
				depth++
			} else if s[i] == ')' {
				depth--
				if depth == 0 && i != len(s)-1 {
					ok = false
					break
				}
			}
		}
		if !ok {
			break
		}
		s = trimSpace(s[1 : len(s)-1])
	}
	return s
}

func indexByte(s string, c byte) int {
	return strings.IndexByte(s, c)
}

func trimSpace(s string) string {
	return strings.TrimSpace(s)
}

// toLowerASCII 转小写（命令名只含 ASCII，用标准库即可）。
func toLowerASCII(s string) string {
	return strings.ToLower(s)
}

func containsASCII(s, sub string) bool {
	return strings.Contains(s, sub)
}

func fieldsASCII(s string) []string {
	return strings.Fields(s)
}

func lastIndexAny(s, chars string) int {
	return strings.LastIndexAny(s, chars)
}

func trimSuffix(s, suffix string) string {
	return strings.TrimSuffix(s, suffix)
}

// isReadOnlySubcommand 判断单条子命令是否是已知的只读命令。
func isReadOnlySubcommand(sub string) bool {
	fields := strings.Fields(sub)
	if len(fields) == 0 {
		return true
	}
	verb := strings.ToLower(fields[0])
	// 去掉路径前缀（如 C:\...\go.exe）
	if i := strings.LastIndexAny(verb, `/\`); i >= 0 {
		verb = verb[i+1:]
	}
	verb = strings.TrimSuffix(verb, ".exe")

	switch verb {
	// —— 只读的查询/统计 ——
	case "ls", "dir", "get-childitem", "gci", "find", "tree",
		"cat", "type", "get-content", "gc", "head", "tail", "more", "less",
		"wc", "measure-object", "measure", "sort", "sort-object",
		"select", "select-object", "where", "where-object", "group", "group-object",
		"foreach", "foreach-object", "%",
		"xargs", "forfiles",
		"uniq", "cut", "awk", "sed", "tr", "column", "nl",
		"grep", "egrep", "fgrep", "findstr", "select-string", "sls", "rg",
		"basename", "dirname", "realpath", "pwd", "printenv", "env",
		"get-location", "gl", "pushd", "popd", "set-location", "cd", "chdir",
		"get-command", "gcm", "get-help", "help", "man",
		"get-host", "get-process", "gps", "get-date", "get-random",
		"write-output", "echo", "write-host", "printf",
		"test-path", "get-item", "gi", "get-itemproperty",
		"stat", "file", "du", "df", "md5sum", "sha256sum", "certutil",
		"which", "command":
		return true

	// —— 多用途命令：必须检查子命令 ——
	case "git":
		return hasAnySub(fields[1:], "status", "log", "diff", "show", "branch",
			"rev-parse", "describe", "blame", "ls-files", "remote")
	case "go":
		return hasAnySub(fields[1:], "env", "list", "doc", "version", "vet")
	case "npm", "node", "python", "py", "gofmt", "goimports":
		// list / ls / view 都是查询，不改状态
		return hasAnySub(fields[1:], "env", "version", "-v", "--version",
			"-l", "--list", "--help", "list", "ls", "view", "outdated", "config")
	}
	return false
}

// hasAnySub 判断参数里第一个非 flag 词是否属于 allowed。
func hasAnySub(args []string, allowed ...string) bool {
	for _, a := range args {
		for _, ok := range allowed {
			if a == ok {
				return true
			}
		}
		if len(a) > 0 && a[0] != '-' {
			return false
		}
	}
	return false
}
