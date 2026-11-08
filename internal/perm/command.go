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
		{regexp.MustCompile(`(?i)\bformat\s+[a-z]:`), "格式化磁盘"},
		{regexp.MustCompile(`(?i)\b(mkfs|fdisk|diskpart)\b`), "磁盘分区操作"},
		{regexp.MustCompile(`(?i)(curl|wget|iwr|irm)\b[^|]*\|\s*(sh|bash|zsh|pwsh|powershell|iex)\b`), "管道执行远程脚本"},
		{regexp.MustCompile(`(?i)\bInvoke-Expression\b`), "Invoke-Expression 执行动态代码"},
		{regexp.MustCompile(`(?i)\bsudo\b`), "权限提升"},
		{regexp.MustCompile(`(?i)\bSet-ExecutionPolicy\s+(Unrestricted|Bypass)`), "修改执行策略"},
		{regexp.MustCompile(`(?i)\breg\s+add\b`), "修改注册表"},
		{regexp.MustCompile(`(?i)\b(mkswap|shutdown|reboot)\b`), "系统级操作"},
	}

	// 强制确认（不可"记住"）。
	confirmPatterns = []struct {
		re  *regexp.Regexp
		why string
	}{
		{regexp.MustCompile(`(?i)\bgit\s+(reset\s+--hard|clean\s+-[a-z]*f|push\s+.*--force|checkout\s+--\s+\.)`), "git 破坏性操作"},
		{regexp.MustCompile(`(?i)\bgit\s+push\b`), "推送远程"},
		{regexp.MustCompile(`(?i)\b(npm|cargo|pip|gem)\s+publish`), "发布包"},
		{regexp.MustCompile(`(?i)\bdocker\s+(system\s+prune|rm\s+-f)`), "docker 清理"},
		{regexp.MustCompile(`(?i)\bdel\b.*\s/s`), "批量删除"},
	}
)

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
