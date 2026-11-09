package tools

import (
	"regexp"
	"strings"
)

// 内容级凭据检测（docs/05 §4 S12 的扩展）。
//
// 动机（里程碑 62）：S12 原本只按**文件名**判断（.env / id_rsa / *.pem）。
// 在真实仓库里实测发现，凭据经常直接写在 README、配置示例、注释里——
// 文件名判断完全覆盖不到。agent 会把它们读进上下文并写入本地会话记录。
//
// 设计原则：**宁可漏报，不要误报**。每次误报都会打断正常读代码，
// 所以只匹配"赋值形态且右侧看起来像真值"的情况。

// credentialPatterns 是「形如 key = value」且 value 像凭据的形态。
var credentialPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	// password = "xxx" / passwd: xxx / 密码：xxx
	{"密码", regexp.MustCompile(`(?i)(password|passwd|pwd|口令|密码)\s*[:=：]\s*["']?([^\s"',;]{6,})`)},
	// api_key / secret / token = xxx
	{"密钥", regexp.MustCompile(`(?i)(api[_-]?key|secret[_-]?key|access[_-]?token|private[_-]?key|密钥)\s*[:=：]\s*["']?([A-Za-z0-9_\-]{16,})`)},
	// 连接串 user:pass@host
	{"连接串", regexp.MustCompile(`(?i)[a-z]+://[^\s:@/]+:[^\s@/]{4,}@`)},
	// 云厂商/平台 token 格式
	{"令牌", regexp.MustCompile(`(?m)(AKIA[0-9A-Z]{12,20}|sk-[A-Za-z0-9]{20,}|ghp_[A-Za-z0-9]{30,}|xox[baprs]-[0-9A-Za-z\-]{10,})`)},
}

// 明确不算凭据的值：占位符、环境变量引用、示例值。
var credentialPlaceholders = []string{
	"xxx", "***", "...", "<", "${", "{{", "your_", "your-",
	"example", "sample", "placeholder", "changeme", "todo",
	"null", "none", "nil", "empty", "redacted", "****",
}

// scanCredentials 返回内容里疑似凭据的种类与出现行号（最多列举若干个）。
// 只报告不改写——内容仍原样返回，用户/模型自行判断。
func scanCredentials(content string) (kinds []string, samples []string) {
	if content == "" {
		return nil, nil
	}
	seen := map[string]bool{}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		lower := strings.ToLower(line)
		for _, p := range credentialPatterns {
			m := p.re.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			// 取最后一组作为"值"做占位符排除
			val := m[len(m)-1]
			if looksLikePlaceholder(val) {
				continue
			}
			if strings.Contains(lower, "example") || strings.Contains(lower, "示例") {
				continue
			}
			if !seen[p.name] {
				seen[p.name] = true
				kinds = append(kinds, p.name)
			}
			if len(samples) < 3 {
				samples = append(samples, "#"+itoa(i+1))
			}
		}
	}
	return kinds, samples
}

func looksLikePlaceholder(v string) bool {
	lv := strings.ToLower(strings.TrimSpace(v))
	if len(lv) < 4 {
		return true
	}
	for _, p := range credentialPlaceholders {
		if strings.Contains(lv, p) {
			return true
		}
	}
	// 纯下划线/星号/连字符
	onlyPunct := true
	for _, r := range lv {
		if r != '_' && r != '*' && r != '-' && r != '.' {
			onlyPunct = false
			break
		}
	}
	return onlyPunct
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// credentialWarning 生成内容级凭据提醒。
func credentialWarning(path, content string) string {
	kinds, samples := scanCredentials(content)
	if len(kinds) == 0 {
		return content
	}
	return "[注意] " + path + " 里疑似含" + strings.Join(kinds, "、") +
		"（行 " + strings.Join(samples, ", ") + "）。" +
		"内容会进入模型上下文并写入本地会话记录，请确认用途。\n" + content
}
